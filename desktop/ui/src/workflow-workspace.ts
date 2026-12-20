import { list_workspaces, pick_workspace, workflow_global_workspace, type WorkflowWorkspace } from "./bridge";
import { t } from "./i18n";
import { workspaceKey } from "./workspace-key";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { ProfileScope, WorkspaceSummary } from "./types";

const unavailable = t("全局目录不可用，请重试或选择其他目录。",
  "The global folder is unavailable. Try again or choose another folder.");

export { workspaceKey } from "./workspace-key";

export function sameWorkspace(a: string, b: string) {
  return a === b || workspaceKey(a) === workspaceKey(b);
}

// Only a global file opened before choosing a project has no project to return to.
export function ownsResource(origin: string, scope: ProfileScope, current: string) {
  return origin === "" && scope === "global" || sameWorkspace(origin, current);
}

export function createWorkflowWorkspace(session: ThreadSession) {
  let knownPath = "";
  const cleaned = new Set<string>();

  function usable(path: string) {
    return !!path && !cleaned.has(workspaceKey(path)) && session.projectFor(path)?.worktree_state !== "cleaned";
  }

  function globalTarget(path: string) {
    return !!knownPath && sameWorkspace(path, knownPath);
  }

  async function preview() {
    const owner = session.connection;
    const global = await workflow_global_workspace({ action: "preview" }).catch(() => undefined);
    if (global && owner === session.connection) knownPath = global.path;
    return global;
  }

  // The selection belongs to one form. It neither opens an Agent project nor
  // advances the navigation sidebar's independently paged workspace list.
  function controls(workspace: string, form: HTMLElement, current: () => boolean, select: (path: string) => void) {
    const { connection, generation } = session;
    form.inert = false;
    const box = element("div", "", "workflow-workspace");
    const label = element("label", t("运行目录", "Run folder"));
    const choice = element("select");
    label.append(choice);
    const pick = element("button", t("导入文件夹…", "Import folder…"), "quiet");
    const useGlobal = element("button", t("使用全局目录", "Use global folder"), "quiet");
    useGlobal.hidden = true;
    const prompt = element("div", "", "workflow-global-confirm");
    prompt.hidden = true;
    const status = element("p", "", "workflow-start-warning");
    const error = element("p", "", "workflow-start-warning");
    status.setAttribute("role", "status");
    error.setAttribute("role", "alert");
    box.append(label, pick, useGlobal, prompt, status, error);
    const valid = () => current() && box.isConnected && connection === session.connection
      && generation === session.generation && connection.status === "connected" && session.allows("workflow_get");
    const folders = new Map<string, WorkspaceSummary>();
    const paths = new Map<string, string>();
    let global: WorkflowWorkspace | undefined;
    let picking = false;
    let confirming = false;
    let partial = false;
    const selected = workspaceKey(workspace);
    function render() {
      paths.clear();
      function offer(path: string) {
        const key = workspaceKey(path);
        if (!paths.has(key) && usable(path)) paths.set(key, path);
      }
      offer(workspace);
      offer(session.workspace);
      for (const row of folders.values()) offer(row.workspace);
      if (global?.exists) offer(global.path);
      choice.replaceChildren();
      if (!usable(workspace)) {
        const empty = new Option(t("请选择运行目录", "Choose a run folder"), "");
        empty.disabled = true;
        choice.append(empty);
      }
      for (const [key, path] of paths) {
        const branch = folders.get(key)?.branch;
        const name = globalTarget(path) ? t("全局", "Global") : branch;
        choice.append(new Option(name ? name + " · " + path : path, key));
      }
      choice.value = usable(workspace) ? selected : "";
      choice.title = workspace;
      choice.disabled = !paths.size;
      useGlobal.hidden = !global || global.exists || confirming;
      status.textContent = partial ? t("目录列表不完整，可直接导入文件夹。", "Folder list incomplete. You can import a folder.") : "";
    }
    choice.onchange = () => {
      if (!valid() || picking) return;
      const key = choice.value;
      const path = paths.get(key);
      if (key !== selected && path && usable(path)) select(path);
    };
    async function choose(event: MouseEvent, action: "pick" | "prepare") {
      if (!event.isTrusted || event.detail > 1 || picking || !valid() || session.deleteBlocked) return;
      form.inert = picking = box.inert = true;
      const trigger = event.currentTarget as HTMLButtonElement;
      try {
        let path: string | null;
        if (action === "pick") path = await pick_workspace();
        else {
          const result = await workflow_global_workspace({ action });
          if (result.path !== global?.path || !result.exists) throw new Error();
          path = sameWorkspace(workspace, result.path) ? workspace : result.path;
        }
        if (!valid() || !path) return;
        if (!usable(path)) {
          error.textContent = t("此 Worktree 已清理，请选择其他目录。", "This worktree was cleaned up. Choose another folder.");
        } else if (action === "prepare" || !sameWorkspace(path, workspace)) select(path);
      } catch {
        if (valid()) error.textContent = action === "pick"
          ? t("无法选择目录，请重试。", "Could not choose a folder. Try again.") : unavailable;
      } finally {
        picking = box.inert = false;
        if (valid()) {
          form.inert = confirming && !!workspace;
          if (document.activeElement === document.body) trigger.focus();
        }
      }
    }
    pick.onclick = event => void choose(event, "pick");
    function confirmGlobal() {
      if (!global || global.exists || !valid()) return;
      const create = element("button", t("创建并使用此目录", "Create and use this folder"));
      const cancel = element("button", t("取消", "Cancel"), "quiet");
      const path = element("bdi", global.path);
      create.onclick = event => void choose(event, "prepare");
      cancel.onclick = () => {
        form.inert = confirming = useGlobal.hidden = false;
        prompt.hidden = true;
        prompt.replaceChildren();
        useGlobal.focus();
      };
      form.inert = !!workspace;
      confirming = useGlobal.hidden = true;
      prompt.hidden = false;
      prompt.replaceChildren(path, create, cancel);
    }
    useGlobal.onclick = () => {
      confirmGlobal();
      prompt.querySelector("button")?.focus();
    };

    async function load() {
      if (session.allows("list_workspaces")) {
        let after = "";
        try {
          do {
            const page = await list_workspaces({ params: after ? { after_key: after } : {} });
            if (!valid() || !session.allows("list_workspaces")) return;
            partial ||= page.partial;
            let last = after;
            for (const row of page.workspaces) {
              if (!row.workspace || row.workspace_key <= last) throw new Error();
              last = row.workspace_key;
              const key = workspaceKey(row.workspace);
              if (row.worktree_state === "cleaned") cleaned.add(key);
              else if (!row.worktree_id || row.worktree_state === "active") folders.set(key, row);
            }
            if (page.truncated ? last === after || page.next_after_key !== last : page.next_after_key !== undefined) throw new Error();
            after = page.next_after_key ?? "";
          } while (after);
        } catch {
          if (!valid()) return;
          partial = true;
        }
      }
      if (!valid()) return;
      render();
      if (workspace && !usable(workspace)) select("");
    }
    render();
    void preview().then(folder => {
      if (!valid()) return;
      global = folder;
      if (!global) error.textContent = unavailable;
      else if (!global.exists && (!workspace || globalTarget(workspace))) confirmGlobal();
      render();
    });
    void load();
    return box;
  }
  return { controls, globalTarget, preview, usable };
}
