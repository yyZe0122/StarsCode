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
  const title = running ? "本次主模型" : "节点模型";
  const row = element("div", "", "workflow-model");
  row.tabIndex = -1;
  const summary = element("span");
  summary.setAttribute("role", "status");
  const open = button("选择模型");
  open.setAttribute("aria-haspopup", "dialog");
  const clear = button("恢复继承");
  const retry = button("重新核对");
  row.append(element("strong", title), summary, open, clear, retry);
  let epoch = 0;
  let menu: HTMLDialogElement | undefined;
  let inherited = "";
  // Undefined skips default inheritance. Null means the default could not be read.
  let main: TurnModel | null | undefined;
  let lock = "";
  let busy = false;
  let allowed = () => false;

  function render() {
    const value = options.value();
    const parts = [value !== undefined ? "指定 " + value : inherited, lock].filter(Boolean);
    const text = parts.join(" · ");
    if (summary.textContent !== text) summary.textContent = summary.title = text;
    open.hidden = !!lock || !allowed();
    open.disabled = busy;
    clear.hidden = value === undefined;
    clear.disabled = busy || (!running && !allowed());
    retry.disabled = busy;
  }

  function change(model?: string) {
    if (busy || !options.current() || (model !== undefined && (!allowed() || lock))) return;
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
    inherited = running && node.model ? "继承图中恒星 " + node.model : "继承模板绑定";
    retry.hidden = true;
    lock = !ref ? "请先绑定模板" : !ack.capabilities.includes("agent_profiles_read")
      ? "缺少模板读取权限，无法核对绑定" : "正在核对模板…";
    render();
    if (!ref || !ack.capabilities.includes("agent_profiles_read")) return;
    try {
      const { profile } = await createProfileReader(session, current).get(ref, running ? undefined : ref.scope);
      if (!current()) return;
      if (profile.state !== "active" || profile.kind !== node.kind) throw { code: "profile_conflict" };
      if (profile.binding.slot !== "default") {
        inherited = "";
        lock = profileUsesAntigravity(profile) ? "模板绑定了 Antigravity CLI，不能用于群星系统"
          : "模板锁定 · " + profileModelLabels(profile).join(" → ");
      } else {
        lock = allowed() ? "" : "缺少 workflow_model_selection 权限";
        if (node.kind === "planet") {
          inherited = (profile.role === "web" ? "网页任务 → " : "") + "子任务 → 首次恒星模型";
        } else if (!running || !node.model) {
          inherited = "继承主模型";
          if (ack.capabilities.includes("config_catalog")) {
            const binding = await catalogModel(view, current).catch(() => undefined);
            if (!current()) return;
            main = binding ?? null;
            inherited += binding ? " · " + sources[binding.basis] + " " + binding.driver + " · " + binding.model
              : " · 无法读取当前主模型";
          }
        }
      }
    } catch {
      if (!current()) return;
      lock = "无法核对模板版本，暂不能换模";
      retry.hidden = running;
    }
    render();
  }
  retry.onclick = () => void refresh();

  open.onclick = () => {
    if (!allowed() || lock || busy || menu?.open || session.connection.status !== "connected") return;
    const { negotiated: ack } = session.connection;
    const dialog = element("dialog", "", "workflow-model-menu");
    menu = dialog;
    dialog.setAttribute("aria-label", "选择" + title);
    const header = element("div", "", "line");
    const dismiss = button("取消");
    dismiss.onclick = () => dialog.close();
    header.append(element("h2", title + " · " + node.node_id), dismiss);
    const valid = () => menu === dialog && dialog.open && allowed() && !busy && !lock;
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
        const reason = driver === "antigravity" ? "仅可用于普通文本对话"
          : capability.state === "blocked" ? "目录受限 · " + capability.reason : "";
        choice.append(element("bdi", model),
          element("small", [name, driver, source, model === main ? "主模型" : "", reason].filter(Boolean).join(" · ")));
        choice.disabled = !validWorkflowModel(model);
        if (model === options.value()) choice.setAttribute("aria-current", "true");
        choice.onclick = () => select(model);
        return choice;
      },
    });
    const effect = running ? "仅影响本次恒星，启动时重新核对。" : "仅修改当前节点。";
    dialog.append(header, directory.root, element("div", effect
      + "新增模型请先在设置保存。已启动的群星系统保留原绑定。", "workflow-model-note"));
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
    return value === undefined || allowed() && !lock && validWorkflowModel(value);
  }
  async function confirmMain(current: () => boolean) {
    if (main === undefined || options.value() !== undefined) return true;
    if (!main) return false;
    const checked = await catalogModel("running", current).catch(() => undefined);
    return !!checked && sameModel(checked, main);
  }
  return { row, refresh, setBusy, close, valid, confirmMain };
}
