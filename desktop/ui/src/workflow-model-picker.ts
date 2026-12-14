import { t } from "./i18n";
import { catalogModel, createModelDirectory, sameModel, sources, type TurnModel } from "./model-candidates";
import { profileModelLabels, profileUsesAntigravity } from "./profile-types";
import { createProfileReader } from "./profiles";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { CatalogView, WorkflowNode } from "./types";
import { validWorkflowModel } from "./workflow-types";
import "./workflow-model-picker.css";

interface Options {
  node: WorkflowNode;
  view: CatalogView;
  current(): boolean;
  value(): string | undefined;
  change(model: string | undefined): void;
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
  const open = button(t("选择模型", "Choose model"));
  open.setAttribute("aria-haspopup", "dialog");
  const clear = button(t("恢复继承", "Restore inheritance"));
  const retry = button(t("重新核对", "Check again"));
  row.append(element("strong", title), summary, open, clear, retry);
  let epoch = 0;
  let menu: HTMLDialogElement | undefined;
  let inherited = "";
  // Undefined skips default inheritance. Null means the default could not be read.
  let main: TurnModel | null | undefined;
  let lock: string | undefined;
  let busy = false;
  let allowed = () => false;

  function render() {
    const value = options.value();
    const parts = [value !== undefined ? t("指定 ", "Selected · ") + value : inherited, lock].filter(Boolean);
    const text = parts.join(" · ");
    if (summary.textContent !== text) summary.textContent = summary.title = text;
    open.hidden = lock !== undefined || !allowed();
    open.disabled = busy;
    clear.hidden = value === undefined;
    clear.disabled = busy || (!running && !allowed());
    retry.disabled = busy;
  }

  function change(model?: string) {
    if (busy || !options.current() || (model !== undefined && (!allowed() || lock !== undefined))) return;
    options.change(model);
    render();
    if (!open.hidden) open.focus();
    else row.focus();
  }
  clear.onclick = () => { if (!clear.disabled) change(); };

  async function refresh() {
    menu?.close();
    const token = ++epoch;
    const { connection, workspace } = session;
    if (connection.status !== "connected" || !options.current()) return;
    const ack = connection.negotiated;
    const current = () => token === epoch && options.current() && session.connection === connection
      && session.workspace === workspace && connection.negotiated === ack;
    allowed = () => current() && ack.major === 1 && ack.minor === 7
      && ack.capabilities.includes(running ? "workflows_run" : "workflows_manage")
      && ack.capabilities.includes("workflow_model_selection");
    const ref = node.profile_ref;
    main = undefined;
    inherited = running && node.model ? t("继承图中恒星 ", "Inherit the workflow’s star model · ") + node.model : t("继承模板绑定", "Inherit template binding");
    retry.hidden = true;
    lock = !ref ? t("请先绑定模板", "Bind a template first") : !ack.capabilities.includes("agent_profiles_read")
      ? t("缺少模板读取权限，无法核对绑定", "Cannot check the binding without permission to read templates") : t("正在核对模板…", "Checking template…");
    render();
    if (!ref || !ack.capabilities.includes("agent_profiles_read")) return;
    try {
      const { profile } = await createProfileReader(session, current).get(ref, running ? undefined : ref.scope);
      if (!current()) return;
      if (profile.state !== "active" || profile.kind !== node.kind) throw { code: "profile_conflict" };
      if (profile.binding.slot !== "default") {
        inherited = "";
        lock = profileUsesAntigravity(profile) ? t("模板绑定了 Antigravity CLI，不能用于群星系统",
          "This template uses Antigravity CLI, which cannot run workflows")
          : t("模板锁定 · ", "Fixed by template · ") + profileModelLabels(profile).join(" → ");
      } else {
        lock = allowed() ? undefined : t("缺少 workflow_model_selection 权限", "Missing workflow_model_selection permission");
        if (node.kind === "planet") {
          inherited = (profile.role === "web" ? t("网页任务 → ", "Web tasks → ") : "") + t("子任务 → 首次恒星模型", "Subtasks → First star model");
        } else if (!running || !node.model) {
          inherited = t("继承主模型", "Inherit primary model");
          if (ack.capabilities.includes("config_catalog")) {
            const binding = await catalogModel(view, current).catch(() => undefined);
            if (!current()) return;
            main = binding ?? null;
            inherited += binding ? " · " + sources[binding.basis] + " " + binding.driver + " · " + binding.model
              : t(" · 无法读取当前主模型", " · Cannot read the current primary model");
          }
        }
      }
    } catch {
      if (!current()) return;
      lock = t("无法核对模板版本，暂不能换模", "Cannot change the model until the template version is verified");
      retry.hidden = running;
    }
    render();
  }
  retry.onclick = () => void refresh();

  open.onclick = () => {
    if (!allowed() || lock !== undefined || busy || menu?.open || session.connection.status !== "connected") return;
    const { negotiated: ack } = session.connection;
    const dialog = element("dialog", "", "workflow-model-menu");
    menu = dialog;
    dialog.setAttribute("aria-label", t("选择", "Choose ") + title);
    const header = element("div", "", "line");
    const dismiss = button(t("取消", "Cancel"));
    dismiss.onclick = () => dialog.close();
    header.append(element("h2", title + " · " + node.node_id), dismiss);
    const valid = () => menu === dialog && dialog.open && allowed() && !busy && lock === undefined;
    function select(model: string) {
      if (!valid() || !validWorkflowModel(model)) return;
      dialog.close();
      change(model);
    }
    const directory = createModelDirectory({
      ack, view, current: valid, manual: { valid: validWorkflowModel, select },
      allowDriver: driver => driver !== "antigravity",
      row({ model, name, driver, source, capabilities }, main) {
        const choice = button("");
        const capability = node.kind === "star" ? capabilities.host_tasks : capabilities.child;
        const reason = driver === "antigravity" ? t("仅可用于普通文本对话", "Only available for regular text conversations")
          : capability.state === "blocked" ? t("目录受限 · ", "Catalog restriction · ") + capability.reason : "";
        choice.append(element("bdi", model),
          element("small", [name, driver, source, model === main ? t("主模型", "Primary model") : "", reason].filter(Boolean).join(" · ")));
        choice.disabled = !validWorkflowModel(model);
        if (model === options.value()) choice.setAttribute("aria-current", "true");
        choice.onclick = () => select(model);
        return choice;
      },
    });
    const effect = running ? t("仅影响本次恒星，启动时重新核对。", "Applies only to the star in this run. Core checks again at launch.") : t("仅修改当前节点。", "Changes only this node.");
    dialog.append(header, directory.root, element("div", effect
      + t("新增模型请先在设置保存。已启动的群星系统保留原绑定。",
        " Save new models in Settings first. Running workflows keep their original bindings."), "workflow-model-note"));
    row.closest("dialog")!.append(dialog);
    dialog.onclose = () => {
      directory.close();
      dialog.remove();
      if (menu === dialog) {
        menu = undefined;
        if (document.activeElement === document.body) open.focus();
      }
    };
    dialog.show();
    directory.search.focus();
    void directory.load();
  };

  function close() {
    epoch++;
    menu?.close();
  }
  function setBusy(value: boolean) {
    if (value) menu?.close();
    busy = value;
    render();
  }
  function valid() {
    const value = options.value();
    return value === undefined || allowed() && lock === undefined && validWorkflowModel(value);
  }
  async function confirmMain(current: () => boolean) {
    if (main === undefined || options.value() !== undefined) return true;
    if (!main) return false;
    const checked = await catalogModel("running", current).catch(() => undefined);
    return !!checked && sameModel(checked, main);
  }
  return { row, refresh, setBusy, close, valid, confirmMain };
}
