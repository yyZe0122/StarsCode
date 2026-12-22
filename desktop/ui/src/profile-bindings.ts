import { supportsMethod } from "./protocol-helpers";
import { config_get, type WriteGuard } from "./bridge";
import { t } from "./i18n";
import { readCatalog, resolveCatalogItem, type ModelItem } from "./model-candidates";
import { officialEffortDriver, validThoughtLevel } from "./effort";
import { verifyOfficialEffort, type EffortSource } from "./official-effort";
import { httpProtocol } from "./model-presets";
import type { CatalogCapabilities, Negotiated, ProfileCandidate, ProfileV1 } from "./types";

export type ProfileRequirements = Pick<ProfileV1, "kind" | "role" | "mode" | "permission_ceiling" | "worktree" | "initial_prompt">;

function validPart(value: string) {
  return value !== "" && !/^\p{White_Space}|\p{White_Space}$|\p{Cs}/u.test(value);
}

export function validReference(model: string) {
  const slash = model.indexOf("/");
  return slash > 0 && validPart(model.slice(0, slash)) && validPart(model.slice(slash + 1));
}

export function bindingProblem(p: ProfileRequirements, ack: Negotiated, driver: string, item?: ModelItem) {
  const permissions = p.permission_ceiling;
  const isolated = p.worktree === "isolated";
  const readonly = p.role === "explore" || p.mode === "plan" || !permissions.some(key => key !== "task");
  if (item && "agent" in item && item.agent === "local-command") {
    return t("通用 ACP 仅用于无模板对话。", "Generic ACP supports only chats without a template.");
  }
  if (driver === "antigravity" && !(ack?.mode === "persistent")) {
    return t("本次连接不支持 Antigravity CLI。", "This connection does not support Antigravity CLI.");
  }
  if (driver !== "native") {
    if (readonly || isolated) return t("只读或独立检出需要 Native。", "Read-only mode and isolated worktrees require Native.");
    if (!permissions.includes("file_write") || !permissions.includes("shell") || !permissions.includes("mcp")) {
      return t("此后端无法执行部分写入权限，请选择支持当前上限的模型。",
        "This driver cannot enforce partial write permissions. Choose a model that supports the current limits.");
    }
    if ((driver === "acp" || driver === "antigravity") && (p.kind !== "star" || permissions.includes("task"))) {
      return t("ACP 和 Antigravity 仅支持不分派子任务的恒星对话。", "ACP and Antigravity require a star without host delegation.");
    }
  }
  if (!item) return "";
  const checks: Exclude<keyof CatalogCapabilities, "continuity">[] = [p.kind === "star" ? "root" : "child"];
  if (p.role === "web") checks.push("web");
  if (p.role === "explore") checks.push("explore");
  if (readonly) checks.push("plan");
  if (isolated) checks.push("worktree");
  if (permissions.includes("task")) checks.push("host_tasks");
  const blocked = checks.map(key => item.capabilities[key]).find(check => check.state === "blocked");
  return blocked ? t("目录不允许此组合 · ", "This combination is blocked · ") + blocked.reason : "";
}

export function candidateProblem({ driver, model, effort }: ProfileCandidate) {
  if (!validPart(driver) || !validReference(model)) {
    return t("请选择模型，完整引用须为实例 ID/模型键，两段首尾不能留空白。",
      "Choose a model. Use instance ID/model key without leading or trailing spaces in either part.");
  }
  if (effort !== undefined && !(driver === "native" ? validPart(effort) : officialEffortDriver(driver) && validThoughtLevel(effort))) {
    return t("请清除不支持的强度或改选有效档位。", "Remove the unsupported effort or select a valid level.");
  }
  return "";
}

export type ModelEvidence = { configured: boolean; listedEffort: boolean; effortSource?: EffortSource };

// Read one complete saved view for the entire ordered list, including rows
// retained from disk. A manual reference cannot bypass a closed model table.
export async function verifyProfile(profile: ProfileV1, { ack, current }: WriteGuard, evidence: ModelEvidence[], workflow = false) {
  const manage = supportsMethod(ack, "config_apply");
  const customRole = !["general", "explore", "web"].includes(profile.role);
  if (profile.binding.slot && !customRole) return;
  const config = manage ? await config_get({ params: customRole ? { roles: true } : {} }) : undefined;
  if (!current()) return;
  if (config && customRole && (config.state !== "editable" || !config.roles?.includes(profile.role))) {
    return t("无法确认职责已登记。请重选或先在职责菜单登记。", "Role not verified. Select a registered role or register it in the role menu first.");
  }
  if (profile.binding.slot) return;
  const catalog = ack.capabilities.includes("profiles") ? await readCatalog("saved", current) : undefined;
  if (!current()) return;
  const checked = new Set<string>();
  for (const [index, binding] of [profile.binding, ...(profile.fallbacks ?? [])].entries()) {
    const { driver, model, effort } = binding;
    const prefix = (index ? t("备用 ", "Fallback ") + index : t("首选", "Preferred")) + " · ";
    const item = catalog && resolveCatalogItem(catalog, model);
    if (catalog && (!item || item.driver !== driver || evidence[index].configured && !item.configured)) {
      return prefix + t("已保存目录中的模型或后端已变化，请重新选择。", "The saved model or driver changed. Choose again.");
    }
    // Workflow preflight evaluates these candidates together with the parent
    // and the per-node intent. A regular profile still needs its own grants.
    const problem = workflow && (driver === "codex" || driver === "claude") ? "" : bindingProblem(profile, ack, driver, item);
    if (problem) return prefix + problem;
    const { listedEffort, effortSource } = evidence[index];
    if (effort && (effortSource
      ? !await verifyOfficialEffort({ ack, current }, { driver, model, effort, source: effortSource, basis: "saved", profile: true })
      : (listedEffort || !officialEffortDriver(driver) && item?.efforts?.length) && !item?.efforts?.includes(effort))) {
      return prefix + t("此模型的档位清单已变化，请核对原值并重新选择。", "The effort list changed. Check the original level and choose again.");
    }
    // Catalog capabilities omit the Native protocol and the ACP product.
    // Inspect only the local declaration, without account discovery.
    const provider_id = model.split("/", 1)[0];
    if (!config || checked.has(provider_id) || !(driver === "acp" || driver === "native" && effort)) continue;
    const { provider, saved_revision } = await config_get({ params: { provider_id } });
    if (!current()) return;
    if (saved_revision !== config.saved_revision || !provider || provider.id !== provider_id || (provider.driver ?? "native") !== driver) {
      return prefix + t("无法核实实例，请重新选择。", "Cannot verify this instance. Choose again.");
    }
    checked.add(provider_id);
    if (driver === "acp" && provider.acp_profile === "local-command") {
      return prefix + t("通用 ACP 仅用于无模板对话。", "Generic ACP supports only chats without a template.");
    }
    if (driver === "native" && !["openai-chat", "openai-responses"].includes(httpProtocol(provider))) {
      return prefix + t("仅 OpenAI 兼容协议可指定强度。", "Only OpenAI-compatible protocols support an explicit effort.");
    }
  }
  if (config && (await config_get({ params: {} })).saved_revision !== config.saved_revision) {
    return t("配置已变化，请重选并确认。", "Settings changed. Review your selection and confirm again.");
  }
}
