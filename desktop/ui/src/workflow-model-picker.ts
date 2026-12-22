import { supportsMethod } from "./protocol-helpers";
import { t } from "./i18n";
import { catalogModel, sameModel, sources, type TurnModel } from "./model-candidates";
import { verifyOfficialEffort } from "./official-effort";
import { verifyWorkflowModels, workflowModelChoice, type WorkflowPick } from "./workflow-model-choice";
import { profileModelLabels, profileUsesAntigravity } from "./profile-types";
import { createProfileReader } from "./profiles";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { CatalogView, ProfileV1, WorkflowNode } from "./types";
import { validWorkflowModel } from "./workflow-types";
import "./workflow-model-picker.css";

interface Options {
  node: WorkflowNode;
  view: CatalogView;
  workspace?: string;
  current(): boolean;
  generation(): number;
  value(): WorkflowPick | undefined;
  change(pick: WorkflowPick | undefined): void;
  profile?(value?: ProfileV1): void;
}

function button(text: string) {
  const control = element("button", text, "quiet");
  control.type = "button";
  return control;
}

export function createWorkflowModelPicker(session: ThreadSession, options: Options) {
  const { node, view } = options;
  const running = view === "running";
  const title = running ? t("本次主模型", "Primary model for this run") : t("节点模型", "Node model");
  const row = element("div", "", "workflow-model");
  row.tabIndex = -1;
  const summary = element("span");
  summary.setAttribute("role", "status");
  const field = element("div", "", "workflow-model-choice");
  const clear = button(running && node.model ? t("恢复图中模型", "Use workflow model") : t("自动分配", "Automatic"));
  const retry = button(t("重新核对", "Check again"));
  row.append(element("strong", title), summary, field, clear, retry);
  let epoch = 0;
  let picker: ReturnType<typeof workflowModelChoice> | undefined;
  let inherited = "";
  // Undefined skips default inheritance. Null means the default could not be read.
  let main: TurnModel | null | undefined;
  let fixed: ProfileV1["binding"] | undefined;
  let lock: string | undefined;
  let busy = false;
  let allowed = () => false;

  function render() {
    const value = options.value();
    const locked = lock !== undefined || !allowed();
    const parts = [value ? locked ? t("指定 ", "Selected · ") + value.model : "" : inherited, lock].filter(Boolean);
    const text = parts.join(" · ");
    const description = !running && !value && !locked ? t("自动", "Automatic")
      : !running && locked && !value ? lock ?? text : text;
    summary.textContent = description;
    summary.title = text;
    summary.hidden = !description;
    field.hidden = locked;
    if (picker) {
      picker.trigger.disabled = busy || locked;
      picker.refresh();
      if (running && !locked && !value) {
        const text = node.model ?? t("自动分配", "Automatic");
        picker.trigger.textContent = text;
        picker.trigger.setAttribute("aria-label", title + " · " + text);
      }
    }
    clear.hidden = value === undefined;
    clear.disabled = busy || (!running && !allowed());
    retry.disabled = busy;
  }

  function change(pick?: WorkflowPick) {
    if (busy || !options.current() || (pick && (!allowed() || lock !== undefined))) return;
    options.change(pick);
    render();
    if (picker && !field.hidden) picker.focus();
    else row.focus();
  }
  clear.onclick = () => { if (!clear.disabled) change(); };

  async function refresh() {
    picker?.close();
    picker = undefined;
    field.replaceChildren();
    const token = ++epoch;
    const { connection, workspace } = session;
    if (connection.status !== "connected" || !options.current()) return;
    const ack = connection.negotiated;
    const current = () => token === epoch && options.current() && session.connection === connection
      && session.workspace === workspace && connection.negotiated === ack;
    allowed = () => current() && supportsMethod(ack, running ? "workflow_start" : "workflow_save");
    const ref = node.profile_ref;
    picker = workflowModelChoice({
      ack, view, kind: node.kind, label: title, value: options.value, generation: options.generation,
      current: () => allowed() && !busy && lock === undefined && ref === node.profile_ref, change,
    });
    field.append(picker.root);
    main = undefined;
    fixed = undefined;
    inherited = running && node.model ? t("沿用星链指定模型", "Using the chain’s model") : t("继承模板绑定", "Inherit template binding");
    retry.hidden = true;
    lock = !ref ? t("请先绑定模板", "Bind a template first") : !ack.capabilities.includes("profiles")
      ? t("缺少模板读取权限，无法核对绑定", "Cannot check the binding without permission to read templates") : t("正在核对模板…", "Checking template…");
    render();
    if (!ref || !ack.capabilities.includes("profiles")) {
      options.profile?.();
      return;
    }
    try {
      const { profile } = await createProfileReader(session, current, undefined, options.workspace).get(ref, running ? undefined : ref.scope);
      if (!current()) return;
      if (profile.state !== "active" || profile.kind !== node.kind) throw { code: "profile_conflict" };
      options.profile?.(profile);
      if (profile.binding.slot !== "default") {
        if (!profile.fallbacks?.length) fixed = profile.binding;
        inherited = "";
        lock = profileUsesAntigravity(profile) ? t("模板绑定了 Antigravity CLI，不能用于群星系统",
          "This template uses Antigravity CLI, which cannot run workflows")
          : t("角色锁定 · ", "Locked by role · ") + profileModelLabels(profile).join(" → ");
      } else {
        lock = allowed() ? undefined : t("缺少 workflows 权限", "Missing workflows permission");
        if (node.kind === "planet") {
          inherited = t("自动分配 · 恒星在首次分派时选择", "Automatic · Chosen by the star on first dispatch");
        } else if (!running || !node.model) {
          inherited = running ? t("启动时由主模型选择", "Chosen by the main model at launch")
            : t("自动分配 · 主模型在启动时选择", "Automatic · Chosen by the main model at launch");
          if (ack.capabilities.includes("profiles")) {
            const binding = await catalogModel(view, current).catch(() => undefined);
            if (!current()) return;
            main = binding ?? null;
            const mainLabel = binding ? sources[binding.basis] + " " + binding.driver + " · " + binding.model
              : t("无法读取当前主模型", "Cannot read the current primary model");
            inherited = running ? mainLabel : inherited + " · " + mainLabel;
          }
        }
      }
    } catch {
      if (!current()) return;
      options.profile?.();
      lock = t("无法核对模板版本，暂不能换模", "Cannot change the model until the template version is verified");
      retry.hidden = running;
    }
    render();
  }
  retry.onclick = () => void refresh();

  function close() {
    epoch++;
    picker?.close();
  }
  function setBusy(value: boolean) {
    if (value && !busy) picker?.close();
    busy = value;
    render();
  }
  function valid() {
    const value = options.value();
    return value === undefined || allowed() && lock === undefined && validWorkflowModel(value.model);
  }
  async function confirmMain(current: () => boolean) {
    const { connection } = session;
    if (connection.status !== "connected" || !valid() || !current()) return false;
    const pick = options.value();
    if (pick) return verifyWorkflowModels(connection.negotiated, "running", current, [{ kind: node.kind, pick }]);
    if (running && node.kind === "star") {
      if (fixed && !fixed.slot) return verifyOfficialEffort({ ack: connection.negotiated, current }, { ...fixed, profile: true });
      if (node.model && !lock) return verifyWorkflowModels(connection.negotiated, "running", current, [{ kind: node.kind, pick: { model: node.model } }]);
    }
    if (main === undefined) return true;
    if (!main) return false;
    const checked = await catalogModel("running", current).catch(() => undefined);
    return !!checked && sameModel(checked, main) && verifyOfficialEffort({ ack: connection.negotiated, current }, checked);
  }
  return { row, refresh, setBusy, close, valid, confirmMain };
}
