import { pick_workspace, workflow_global_workspace, type WorkflowWorkspace } from "./bridge";
import { t } from "./i18n";
import type { ThreadSession } from "./session";
import { element } from "./turn";

const unavailable = t("无法使用全局目录，请选择项目或刷新重试。",
  "The global folder is unavailable. Choose a project or refresh to retry.");

// Normalize drive letters and separators for comparison. Keep directory
// case, aliases and the original path for display and Core requests.
export function workspaceKey(path: string) {
  const key = path.replaceAll("/", "\\").replace(/^[a-z]:\\/, drive => drive.toUpperCase());
  return /^[A-Z]:\\+$/.test(key) ? key.slice(0, 3) : key.replace(/\\+$/, "");
}

export function sameWorkspace(a: string, b: string) {
  return a === b || workspaceKey(a) === workspaceKey(b);
}

export function createWorkflowWorkspace(session: ThreadSession, openWorkspace: (path: string) => void) {
  let knownPath = "";
  let picking = false;

  async function preview() {
    const global = await workflow_global_workspace({ action: "preview" }).catch(() => undefined);
    if (global) knownPath = global.path;
    return global;
  }

  function globalTarget(path: string) {
    return !path || sameWorkspace(path, knownPath);
  }

  function use(path: string) {
    if (sameWorkspace(path, session.workspace)) return true;
    openWorkspace(path);
    return sameWorkspace(path, session.workspace);
  }

  function controls(global: WorkflowWorkspace | undefined, current: () => boolean, select: (path: string) => void,
    switching?: (pending: boolean) => void) {
    const { workspace, connection } = session;
    const box = element("div", "", "workflow-workspace");
    const label = element("p");
    const actions = element("div", "", "line");
    const error = element("p", global ? "" : unavailable, "workflow-start-warning");
    error.setAttribute("role", "status");
    const isGlobal = globalTarget(workspace);
    label.append(element("strong", isGlobal ? t("全局", "Global") : t("项目", "Project")),
      element("bdi", workspace || global?.path || ""));
    const pick = element("button", t("选择项目…", "Choose project…"));
    actions.append(pick);
    box.append(label, actions, error);
    const create = element("button", t("创建并使用此目录", "Create and use this folder"));
    const switchBack = element("button", isGlobal ? t("使用此目录", "Use this folder") : t("切回全局", "Switch to global"));
    if (global && (!isGlobal || !workspace || !global.exists)) {
      if (!global.exists && isGlobal) actions.append(create);
      else actions.append(switchBack);
    }
    const chooseProject = (event: MouseEvent) => void choose(event, "pick");
    pick.onclick = chooseProject;
    create.onclick = event => void choose(event, "prepare");
    switchBack.onclick = event => {
      if (!current() || !global || !event.isTrusted || event.detail > 1) return;
      if (global.exists) return void choose(event, "preview");
      const prompt = element("div", "", "workflow-global-confirm");
      const cancel = element("button", t("取消", "Cancel"), "quiet");
      prompt.append(element("p", t("全局 · ", "Global · ") + global.path), create, cancel);
      box.append(prompt);
      switching?.(true);
      switchBack.hidden = true;
      create.focus();
      cancel.onclick = () => {
        prompt.remove();
        switching?.(false);
        switchBack.hidden = false;
        switchBack.focus();
      };
    };
    async function choose(event: MouseEvent, action: "pick" | "preview" | "prepare") {
      if (!event.isTrusted || event.detail > 1 || picking || !current()) return;
      if (session.deleteBlocked) {
        error.textContent = t("请先核实删除结果。", "Verify the deletion first.");
        return;
      }
      const { generation } = session;
      const run = session.root?.run_id;
      const valid = () => current() && session.connection === connection && connection.status === "connected"
        && session.generation === generation && session.workspace === workspace && run === session.root?.run_id
        && !session.deleteBlocked && box.isConnected;
      picking = true;
      const trigger = event.currentTarget as HTMLButtonElement;
      box.inert = true;
      let path: string | null;
      try {
        if (action === "pick") {
          path = await pick_workspace();
        } else {
          const result = await workflow_global_workspace({ action });
          if (result.path !== global?.path || !result.exists) throw new Error();
          path = result.path;
        }
      } catch {
        if (valid()) error.textContent = action === "pick"
          ? t("无法选择项目，请重试。", "Could not choose a project. Try again.") : unavailable;
        return;
      } finally {
        box.inert = false;
        picking = false;
        if (valid() && document.activeElement === document.body) trigger.focus();
      }
      if (path && valid() && (action === "prepare" || !sameWorkspace(path, workspace))) select(path);
    }
    return { box, chooseProject };
  }

  return { controls, globalTarget, preview, use, get picking() { return picking; } };
}
