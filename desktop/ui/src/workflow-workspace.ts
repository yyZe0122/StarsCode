import { list_workspaces, pick_workspace, workflow_global_workspace, type WorkflowWorkspace } from "./bridge";
import { t } from "./i18n";
import { projectName } from "./navigation";
import { workspaceKey } from "./workspace-key";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { ProfileScope, WorkspaceProject } from "./types";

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

type Selection = { path: string; worktree?: string };
type Projects = { folders: Map<string, WorkspaceProject & { workspace: string }>; partial: boolean };
export type RunFolders = Projects & { global: WorkflowWorkspace | undefined; workspace: string; stale: boolean; requested: string };

export function projectLabel(path: string, row?: WorkspaceProject) {
  return [projectName(row?.project_root || path), row?.branch].filter(Boolean).join(" · ");
}

export function createWorkflowWorkspace(session: ThreadSession) {
  let knownPath = "";
  const cleaned = new Set<string>();
  const temporary = new Map<string, Selection>();
  const saved = new Map<string, Selection>();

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

  // The catalog and launch picker page independently of Agent navigation.
  async function projects(current: () => boolean): Promise<Projects> {
    const folders: Projects["folders"] = new Map();
    let partial = false;
    if (session.allows("list_workspaces")) {
      let after = "";
      try {
        do {
          const page = await list_workspaces({ params: after ? { after_key: after } : {} });
          if (!current() || !session.allows("list_workspaces")) return { folders: new Map(), partial: true };
          partial ||= page.partial;
          let last = after;
          for (const row of page.workspaces) {
            if (typeof row.workspace !== "string" || !row.workspace || typeof row.workspace_key !== "string" || row.workspace_key <= last
                || row.project_root !== undefined && typeof row.project_root !== "string"
                || row.branch !== undefined && typeof row.branch !== "string") throw new Error();
            last = row.workspace_key;
            const key = workspaceKey(row.workspace);
            if (row.project_root && !folders.has(workspaceKey(row.project_root))) {
              folders.set(workspaceKey(row.project_root), { workspace: row.project_root });
            }
            if (row.worktree_state === "cleaned") cleaned.add(key);
            else if (!row.worktree_id || row.worktree_state === "active") {
              cleaned.delete(key);
              folders.set(key, row);
            }
          }
          if (page.truncated ? last === after || page.next_after_key !== last : page.next_after_key !== undefined) throw new Error();
          after = page.next_after_key ?? "";
        } while (after);
      } catch {
        partial = true;
      }
    }
    return { folders, partial };
  }

  // The global folder ends in the desktop's stable, per-configuration key.
  // Do not use the transient Core instance ID, or read persistent preferences in ephemeral mode.
  function preference(global: WorkflowWorkspace, choice?: Selection): Selection | null | undefined {
    if (session.connection.status !== "connected") return;
    const key = "starscode.workflow-target." + projectName(global.path);
    const persistent = session.connection.negotiated.mode === "persistent";
    const cache = persistent ? saved : temporary;
    if (choice) cache.set(key, choice);
    if (persistent) {
      try {
        if (choice) localStorage.setItem(key, JSON.stringify(choice));
        else if (!cache.has(key)) {
          const raw = localStorage.getItem(key);
          if (raw == null) return;
          const value = JSON.parse(raw);
          if (value && typeof value.path === "string" && /^(?:[a-z]:[\\/]|[\\/]{2}[^\\/]+[\\/][^\\/]+)/i.test(value.path)
              && (value.worktree === undefined || typeof value.worktree === "string")) cache.set(key, value);
          else return null;
        }
      } catch (error) {
        if (error instanceof SyntaxError) return null;
        // Storage may be disabled. Explicit choices remain usable in this window.
      }
    }
    return cache.get(key);
  }

  async function resolve(current: () => boolean, explicit?: string): Promise<RunFolders | undefined> {
    const [global, { folders, partial }] = await Promise.all([preview(), projects(current)]);
    if (!current()) return;
    const previous = global && preference(global);
    const path = explicit || previous?.path || global?.path || "";
    const tree = previous && sameWorkspace(previous.path, path) && previous.worktree;
    const stale = !explicit && previous === null
      || !!path && (!usable(path) || !!tree && folders.get(workspaceKey(path))?.worktree_id !== tree);
    const workspace = stale || global && !global.exists && sameWorkspace(global.path, path) ? "" : path;
    return { folders, partial, global, workspace, stale, requested: path };
  }

  function controls(data: RunFolders, form: HTMLElement, current: () => boolean, select: (path: string) => void) {
    const { connection, generation } = session;
    const { workspace, folders, global, stale, partial } = data;
    form.inert = false;
    const box = element("div", "", "workflow-workspace");
    const label = element("label", t("项目", "Project"));
    const choice = element("select");
    const path = element("bdi");
    const prompt = element("div", "", "workflow-global-confirm");
    const error = element("p", "", "workflow-start-warning");
    error.setAttribute("role", "alert");
    label.append(choice);
    box.append(label, path, prompt, error);
    if (partial) box.append(element("p", t("项目列表不完整，仍可添加项目。", "Project list incomplete. You can still add a project."), "workflow-start-warning"));
    if (stale) error.textContent = t("上次的项目或工作树已失效，请重新选择。", "The previous project or worktree is unavailable. Choose another.");
    else if (!global) error.textContent = unavailable;
    const valid = () => current() && box.isConnected && connection === session.connection
      && generation === session.generation && connection.status === "connected" && session.allows("workflow_get");
    const paths = new Map<string, string>();
    function offer(value: string) {
      const key = workspaceKey(value);
      if (!paths.has(key) && usable(value)) paths.set(key, value);
    }
    if (global) offer(global.path);
    for (const row of folders.values()) offer(row.workspace);
    offer(session.workspace);
    offer(workspace);
    const selected = workspaceKey(workspace || (!stale && global?.path || ""));
    if (!selected) {
      const empty = new Option(t("请选择项目", "Choose a project"), "");
      empty.disabled = true;
      choice.append(empty);
    }
    const labels = new Map<string, string>();
    const names = new Set<string>();
    const duplicates = new Set<string>();
    for (const [key, value] of paths) {
      const name = global && sameWorkspace(global.path, value) ? t("全局目录", "Global folder") : projectLabel(value, folders.get(key));
      if (names.has(name)) duplicates.add(name);
      names.add(name);
      labels.set(key, name);
    }
    for (const [key, name] of labels) {
      const value = paths.get(key)!;
      const option = new Option(duplicates.has(name) ? name + " · " + value : name, key);
      option.title = value;
      choice.append(option);
    }
    choice.append(new Option(t("＋ 添加项目…", "＋ Add project…"), "add"));
    let picking = false;
    function display(key: string) {
      choice.value = key;
      const value = key === selected && workspace ? workspace : paths.get(key) ?? "";
      path.textContent = choice.title = value;
      const confirm = !!global && !global.exists && sameWorkspace(global.path, value);
      form.inert = confirm && !!workspace;
      prompt.hidden = !confirm;
      prompt.replaceChildren();
      if (!confirm) return;
      const create = element("button", t("创建并使用此目录", "Create and use this folder"));
      create.onclick = event => { if (event.detail <= 1) void choose(event, "prepare"); };
      prompt.append(create);
      if (key !== selected) {
        const cancel = element("button", t("取消", "Cancel"), "quiet");
        cancel.onclick = () => { display(selected); choice.focus(); };
        prompt.append(cancel);
      }
    }
    function apply(value: string) {
      if (!usable(value)) {
        error.textContent = t("此工作树已清理，请重新选择项目。", "This worktree was cleaned up. Choose another project.");
        display(selected);
        return;
      }
      const tree = folders.get(workspaceKey(value))?.worktree_id ?? session.projectFor(value)?.worktree_id;
      if (global) preference(global, { path: value, ...(tree && { worktree: tree }) });
      if (!sameWorkspace(value, workspace)) select(value);
      else display(selected);
    }
    async function choose(event: Event, action: "pick" | "prepare") {
      if (!event.isTrusted || picking || !valid() || session.deleteBlocked) return;
      form.inert = picking = box.inert = true;
      try {
        let value: string | null;
        if (action === "pick") value = await pick_workspace();
        else {
          const result = await workflow_global_workspace({ action });
          if (result.path !== global?.path || !result.exists) throw new Error();
          value = sameWorkspace(data.requested, result.path) ? data.requested : result.path;
        }
        if (valid() && value) {
          if (action === "prepare") global!.exists = true;
          apply(value);
        }
      } catch {
        if (valid()) error.textContent = action === "pick"
          ? t("无法选择项目，请重试。", "Could not choose a project. Try again.") : unavailable;
      } finally {
        picking = box.inert = false;
        if (valid()) {
          display(selected);
          if (document.activeElement === document.body) choice.focus();
        }
      }
    }
    choice.onchange = event => {
      if (!valid() || picking) return;
      const key = choice.value;
      const value = paths.get(key);
      if (key === "add") {
        display(selected);
        void choose(event, "pick");
      } else if (value && global && !global.exists && sameWorkspace(global.path, value)) display(key);
      else if (value) apply(value);
    };
    display(selected);
    return box;
  }
  return { controls, globalTarget, preview, projects, resolve, usable };
}
