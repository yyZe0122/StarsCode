import { config_get } from "./bridge";
import { cachedOfficial } from "./discovery-cache";
import { officialEffortDriver } from "./effort";
import { t } from "./i18n";
import { readCatalog, reportedLevels, resolveCatalogItem, sameModel, type ModelItem } from "./model-candidates";
import { admission } from "./model-picker";
import { starChoice } from "./profile-picker";
import { createProfileReader, profileProblem, profileRef } from "./profiles";
import { supportsMethod } from "./protocol-helpers";
import { canManageRoles, readRoles } from "./role-choice";
import type { ThreadSession } from "./session";
import { currentProfile, nextTurn, rootRoleError, type Draft } from "./turn";
import { starOrigins, type PresetModel, type TurnPreset } from "./turn-presets";
import type { CatalogPage, Negotiated } from "./types";

type Choices = Omit<TurnPreset, "id" | "name">;
type PresetDraft = Draft & { preset?: Pick<TurnPreset, "star"> };
const noAccess = t("无法核对模型目录或轮次权限，请重连后重试。", "Can’t check the catalog or turn permissions. Reconnect and try again.");
const mainLabel = t("主模型", "Main model");
const childLabel = t("临时子任务模型", "Temporary subtask model");
const roleLabel = t("主任务职责", "Main task role");

function missing(label: string, model: string) {
  return [label, model, t("模型不可用或后端已变化，请重新选择。", "Model unavailable or driver changed. Choose again.")].join(" · ");
}

function reference({ driver, model, configured }: ModelItem): PresetModel {
  return { driver, model, ...(configured === false && { manual: true }) };
}

function resolve(page: CatalogPage, ref: PresetModel) {
  const item = resolveCatalogItem(page, ref.model);
  if (item && sameModel(item, ref) && (item.configured || ref.manual)) return item;
}

// Capture explicit choices only. In particular, never pin a main model or a
// preflight example merely because it is currently displayed in the composer.
export async function capturePreset(session: ThreadSession, draft: PresetDraft, ack: Negotiated, current: () => boolean): Promise<Choices | string> {
  const result: Choices = {};
  const { edits, effort, profile, subagent_model } = draft;
  if (profile) {
    if (!currentProfile(session, profile)) return t("请重新核对并选用恒星。", "Check and select the star again.");
    const problem = draftOriginProblem(session, draft);
    if (problem) return problem;
    const ref = profileRef(profile.ref);
    const [origin] = starOrigins(session, ref.scope);
    result.star = { ref, ...(origin && { origin }) };
  } else if (edits.role) result.role = edits.role.value;
  const model = edits.model?.value ?? effort?.model;
  if (!model && (edits.driver || edits.provider)) return t("请补全主模型引用，或清除后端与实例。",
    "Complete the main model reference or clear the driver and instance.");
  if (!model && !subagent_model) return result;
  if (!supportsMethod(ack, "config_catalog")) return noAccess;
  const page = await readCatalog("running", current).catch(() => undefined);
  if (!page || !current()) return noAccess;
  if (model) {
    const item = resolveCatalogItem(page, model);
    if (!item || edits.driver && item.driver !== edits.driver.value || edits.provider && edits.provider.value !== item.provider_id
      || effort && !sameModel(effort, item)) return missing(mainLabel, model);
    result.main = reference(item);
    if (effort) result.effort = effort.value;
  }
  if (subagent_model) {
    const child = resolveCatalogItem(page, subagent_model);
    if (!child || child.capabilities.child.state === "blocked") return missing(childLabel, subagent_model);
    result.child = reference(child);
  }
  return result;
}

// The normal send path already rechecks the main model, star and effort.
// Verify the remaining references again if they still belong to the preset.
export async function checkPresetExtras(ack: Negotiated, { role, child }: Choices, current: () => boolean, page?: CatalogPage) {
  if (role) {
    const error = rootRoleError(role);
    if (error) return error;
    if (role !== "general" && role !== "explore") {
      const known = canManageRoles(ack) && await readRoles().catch(() => undefined);
      if (!known || !known.roles.includes(role) || known.view.runtime_revision && known.view.runtime_revision !== known.revision) return [roleLabel, role,
        t("无法核实已登记的职责，请重选。", "Can’t verify this registered role. Choose again.")].join(" · ");
    }
  }
  if (child && current()) {
    if (!supportsMethod(ack, "config_catalog")) return noAccess;
    page ??= await readCatalog("running", current).catch(() => undefined);
    const target = page && resolve(page, child);
    if (!target || target.capabilities.child.state === "blocked") return missing(childLabel, child.model);
  }
  return "";
}

export type CheckedPreset = { next: Draft; item?: ModelItem };

function presetOriginProblem(session: ThreadSession, { ref, origin }: NonNullable<TurnPreset["star"]>) {
  if (origin && !starOrigins(session, ref.scope).includes(origin)) {
    return [t("恒星", "Star"), ref.profile_id, t("来自其他项目或工作区。", "Belongs to another project or workspace.")].join(" · ");
  }
}

export function draftOriginProblem(session: ThreadSession, { preset, profile }: PresetDraft) {
  if (preset?.star && preset.star.ref === profile?.ref) return presetOriginProblem(session, preset.star);
}

export async function checkPreset(session: ThreadSession, preset: TurnPreset, draft: Draft, ack: Negotiated,
  profiled: boolean, current: () => boolean, takeover = draft.takeover): Promise<CheckedPreset | string> {
  const { main, effort, role, star, child } = preset;
  const { selectedTree, root, workspace } = session;
  const source = root?.selection;
  const next: Draft = { edits: {}, ...(takeover && main && { takeover: true }) };
  const access = () => supportsMethod(ack, "start_turn") && supportsMethod(ack, "config_catalog");
  if (!access()) return noAccess;
  if (star) {
    const label = t("恒星", "Star") + " · " + star.ref.profile_id + " · ";
    if (selectedTree) return label + t("已有会话不能更换恒星，请在新对话选用。", "Existing conversations keep their star. Start a new chat to use this one.");
    const problem = presetOriginProblem(session, star);
    if (problem) return problem;
    try {
      const checked = await createProfileReader(session, current).preflight(star.ref);
      const choice = starChoice(checked, ack, workspace);
      if (typeof choice === "string") return label + choice;
      next.profile = choice;
    } catch (error) { return label + profileProblem(error); }
  } else if (role) {
    if (profiled && role !== source?.role) return roleLabel + " · " + t("请保留会话的恒星职责。", "Keep the role of the conversation’s star.");
    next.edits.role = { value: role };
  }

  // Resolve main and child from one complete running catalog. An unchanged
  // continuation inherits the original root even if the global main changed.
  const inherited = !main && !star && (!selectedTree || role && role !== source?.role);
  const page = main || child || inherited ? await readCatalog("running", current).catch(() => undefined) : undefined;
  if (!current() || (main || child || inherited) && !page) return noAccess;
  const extra = await checkPresetExtras(ack, preset, current, page);
  if (extra) return extra;
  if (!current()) return noAccess;
  if (child) next.subagent_model = child.model;

  let item: ModelItem | undefined;
  if (main || inherited) {
    const model = main?.model ?? source?.model ?? page!.main;
    item = main ? resolve(page!, main) : resolveCatalogItem(page!, model);
    if (!item || !main && source && !sameModel(source, item)) return missing(mainLabel, model);
    const decision = admission(item, source, next, ack, profiled, next.takeover);
    if (decision.state === "blocked") return [mainLabel, item.model, decision.details || decision.label].join(" · ");
    if (main) {
      next.edits.driver = { value: item.driver };
      next.edits.provider = { value: item.provider_id };
      next.edits.model = { value: item.model };
    }
    if (effort) {
      const label = [t("推理强度", "Effort"), item.model, effort, ""].join(" · ");
      if (selectedTree && root?.effort_locked !== false) return label + t("强度已锁定或未核实。", "Effort locked or unverified.");
      const { driver, model, provider_id } = item;
      if (officialEffortDriver(driver)) {
        const config = await config_get({ params: { provider_id } }).catch(() => undefined);
        if (!current() || config?.state !== "editable" || config.provider?.driver !== driver || config.provider.id !== provider_id
          || config.provider.enabled === false || config.runtime_revision !== (page!.basis === "running" ? config.saved_revision : null)) {
          return label + t("无法核实提供方。", "Couldn’t verify the provider.");
        }
        // Applying a preset only fills the draft. Sending still verifies the selected level.
        const report = cachedOfficial(ack, provider_id, driver, config.saved_revision, page!.basis, true);
        item = reportedLevels(ack, page!.basis, report, config.saved_revision).withLevels(item);
      }
      if (!item.efforts?.includes(effort)) return label + t("档位不可用，请在模型目录核实后重选。",
        "Level unavailable. Check the model catalog and reselect the effort.");
      next.effort = { driver, model, value: effort, ...(item.effortSource && { source: item.effortSource }) };
    }
  }
  if (!access()) return noAccess;
  const originProblem = star && presetOriginProblem(session, star);
  if (originProblem) return originProblem;
  const binding = item && { driver: item.driver, model: item.model, provider: item.provider_id, basis: page!.basis };
  const request = nextTurn(session, { ...next, ...(draft.attachment && { attachment: draft.attachment }) }, profiled, binding);
  if (typeof request === "string") return request;
  return { next, ...(main && item && { item }) };
}
