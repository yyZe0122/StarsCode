import { pick_workspace, root_worktree_branches, root_worktree_create, root_worktree_clean } from "./bridge";
import { t } from "./i18n";
import { rememberOperation, unconfirmedWrite } from "./operation-receipts";
import { cleanedWorktreeHint, type ThreadSession } from "./session";
import { element } from "./turn";
import type { BridgeError, RootWorktreeCreateParams } from "./types";

export function createWorkspacePicker(
  session: ThreadSession,
  input: HTMLInputElement,
  open: (path: string) => void,
  showError: () => void,
) {
  let picking = false;
  return async (event: Event) => {
    const { connection, generation } = session;
    if (!event.isTrusted || picking || connection.status !== "connected") return;
    const button = event.currentTarget instanceof HTMLButtonElement ? event.currentTarget : null;
    const run = session.root?.run_id;
    const before = input.value;
    const current = () => input.isConnected && input.value === before
      && session.connection === connection && session.generation === generation && session.root?.run_id === run;

    picking = true;
    document.getElementById("workspace-picker-error")!.hidden = true;
    button?.setAttribute("aria-busy", "true");
    let path: string | null;
    try {
      path = await pick_workspace();
    } catch {
      if (current()) showError();
      return;
    } finally {
      picking = false;
      button?.removeAttribute("aria-busy");
    }
    if (!current()) return;
    if (path === null) {
      if (document.activeElement === document.body) button?.focus({ preventScroll: true });
      return null;
    }
    open(path);
  };
}

export const worktreeLabel = t("独立 Worktree 分支", "New worktree branch");

export function worktreeError(error: unknown) {
  const code = (error as BridgeError | null)?.code;
  switch (code) {
    case "worktree_cleaned": return cleanedWorktreeHint;
    case "worktree_busy": return t("此目录有任务运行或正在准备发轮。请稍后再试。", "A turn is starting or running here. Try again later.");
    case "worktree_dirty": return t("请先处理未提交改动和未被忽略的未跟踪文件。被忽略的文件不阻止清理，但可能随目录删除，需要保留请先移走。",
      "Resolve uncommitted changes and untracked files that Git does not ignore. Ignored files do not block cleanup but may be deleted with the directory. Move any you want to keep first.");
    case "worktree_changed": return t("工作树与 Git 登记不一致。请检查目录和分支。", "The worktree no longer matches Git’s records. Check its directory and branch.");
    case "worktree_base_changed": return t("基准分支已变化，请关闭后重新选择。", "The base branch changed. Close this dialog and select it again.");
    case "worktree_no_branches": return t("请先在本地分支上创建提交。", "Create a commit on a local branch first.");
    case "not_git_root": case "invalid_workspace": case "unsafe_repository":
      return t("请选择可用的 Git 主仓库根目录。", "Choose the root of a valid main Git checkout.");
    case "git_unavailable": return t("本机 Core 无法使用 Git。", "Git is unavailable to the local Core.");
    case "unsupported_command": return t("本次连接不支持独立工作树。", "Worktrees are unavailable on this connection.");
    default: return t("无法确认结果，请刷新项目核实。", "Refresh the project to verify the result.") + (code ? " · " + code : "");
  }
}

function worktreeDialog(title: string, action: string, danger = false) {
  const dialog = element("dialog", "", "worktree-dialog");
  dialog.setAttribute("aria-label", title);
  const body = element("div");
  const status = element("p", "", "hint");
  status.setAttribute("role", "status");
  const actions = element("div", "", "line");
  const cancel = element("button", t("取消", "Cancel"), "quiet");
  const confirm = element("button", action, danger ? "danger" : "primary");
  actions.append(cancel, confirm);
  dialog.append(element("h2", title), body, status, actions);
  dialog.onclose = () => dialog.remove();
  cancel.onclick = () => dialog.close();
  document.body.append(dialog);
  function busy(pending: boolean) {
    cancel.disabled = confirm.disabled = pending;
    dialog.oncancel = pending ? e => e.preventDefault() : null;
  }
  return { dialog, body, status, confirm, busy };
}

export async function openWorktreePicker(session: ThreadSession, open: (path: string) => void) {
  const { connection, generation, workspace, workspaceProject } = session;
  if (!workspace || connection.status !== "connected" || !session.allows("root_worktree_create")) return;
  const project_root = workspaceProject?.project_root ?? workspace;
  const { dialog, body, status, confirm, busy } = worktreeDialog(worktreeLabel, t("创建并打开新对话", "Create and open chat"));
  const current = () => dialog.open && session.connection === connection && session.generation === generation;
  const ack = connection.negotiated;
  const branch = element("select");
  const base = element("label", t("基准分支", "Base branch"));
  base.append(branch);
  const name = element("input");
  name.maxLength = 100;
  name.placeholder = t("可选，自动添加 starscode/ 前缀", "Optional, prefixed with starscode/");
  const label = element("label", t("新分支名", "New branch name"));
  label.append(name);
  body.append(element("p", project_root), base, label, element("p", t(
    "从所选提交创建独立目录。当前草稿和附件留在原对话，请在新目录中发起任务。",
    "Create a separate directory at this commit. Start your task there. The current draft and attachments stay here.")));
  confirm.disabled = true;
  status.textContent = t("正在读取本地分支…", "Reading local branches…");
  dialog.showModal();
  try {
    const refs = await root_worktree_branches({ params: { project_root }, ack, current });
    if (!current()) return;
    if (workspaceProject?.project_id && refs.project_id !== workspaceProject.project_id) throw { code: "worktree_changed" };
    for (const item of refs.branches) {
      const option = element("option", item.ref.slice("refs/heads/".length) + " · " + item.oid.slice(0, 12));
      option.value = item.ref;
      branch.append(option);
    }
    branch.value = refs.default_ref;
    status.textContent = "";
    confirm.disabled = false;
    let params: RootWorktreeCreateParams | undefined;
    confirm.onclick = async () => {
      if (!current() || confirm.disabled) return;
      const selected = refs.branches[branch.selectedIndex];
      params ??= {
        worktree_id: crypto.randomUUID().replaceAll("-", ""), project_root: refs.project_root, project_token: refs.project_token,
        base_ref: selected.ref, base_oid: selected.oid, ...(name.value.trim() && { name: name.value.trim() }),
      };
      // Retrying a lost receipt always reuses the original ID and selection.
      branch.disabled = name.disabled = true;
      busy(true);
      status.textContent = t("正在创建工作树…", "Creating worktree…");
      let created;
      try {
        created = await root_worktree_create({ params, ack, current });
      } catch (error) {
        if (unconfirmedWrite(error)) rememberOperation(
          [t("创建工作树", "Create worktree"), params.project_root, "root-" + params.worktree_id].join(" · "),
          t("结果未确认。请核对 Git 登记、分支和新目录，勿重复创建。",
            "Outcome unknown. Check the Git worktree registration, branch and new folder before creating another."),
          (error as BridgeError)?.request_id,
          { session, origin_instance: ack.instance_id,
            target: { method: "root_worktree_create", worktree_id: params.worktree_id, project_root: params.project_root } });
        status.textContent = worktreeError(error);
        confirm.textContent = t("重试同一请求", "Retry this request");
        return;
      } finally {
        busy(false);
        confirm.disabled = !current();
      }
      if (!current()) return;
      session.rememberProject(created.workspace, {
        project_id: refs.project_id, project_root: refs.project_root, worktree_id: created.worktree_id,
        branch: created.branch, worktree_state: "active", base_ref: params.base_ref, base_oid: params.base_oid,
      });
      dialog.close();
      open(created.workspace);
      void session.loadProjects();
    };
  } catch (error) {
    status.textContent = worktreeError(error);
  }
}

export function confirmWorktreeCleanup(session: ThreadSession) {
  const { connection, generation, workspace, workspaceProject: project } = session;
  if (connection.status !== "connected" || !session.allows("root_worktree_clean") || project?.worktree_state !== "active" || !project.worktree_id) return;
  const worktree_id = project.worktree_id;
  const { dialog, body, status, confirm, busy } = worktreeDialog(t("安全清理 Worktree", "Clean up worktree"), t("移除工作树目录", "Remove worktree directory"), true);
  const current = () => dialog.open && session.connection === connection && session.generation === generation
    && session.workspaceProject?.worktree_id === worktree_id;
  body.append(element("strong", project.branch), element("p", workspace), element("p", t(
    "请先保存编辑器中的文件。清理将移除上方目录，保留 Git 分支和会话历史。清理后只能查阅历史，不能续聊。",
    "Save open files first. Cleanup removes this directory and keeps the Git branch and chat history. Chats become read-only.")),
    element("p", t("活动任务、未提交改动和未被忽略的未跟踪文件会阻止清理。被忽略的文件不阻止清理，但可能随目录删除，需要保留请先移走。",
      "Active tasks, uncommitted changes and untracked files that Git does not ignore block cleanup. Ignored files may be deleted with the directory. Move any you want to keep first.")));
  dialog.showModal();
  confirm.onclick = async () => {
    if (!current() || confirm.disabled) return;
    busy(true);
    status.textContent = t("正在核实并清理…", "Checking and cleaning up…");
    try {
      await root_worktree_clean({ ack: connection.negotiated, current, params: { worktree_id } });
    } catch (error) {
      if (unconfirmedWrite(error)) rememberOperation(
        [t("清理工作树", "Clean up worktree"), project.project_root, workspace, project.branch].filter(Boolean).join(" · "),
        t("结果未确认。请核对 Git 登记和原目录是否已移除，勿重复清理。",
          "Outcome unknown. Check whether the Git worktree registration and folder were removed. Do not repeat cleanup."),
        (error as BridgeError)?.request_id,
        { session, origin_instance: connection.negotiated.instance_id, target: { method: "root_worktree_clean", worktree_id } });
      status.textContent = worktreeError(error);
      if (current() && (error as BridgeError)?.code === "worktree_cleaned") session.markWorktreeCleaned();
      return;
    } finally {
      busy(false);
      confirm.disabled = !current() || session.worktreeCleaned;
    }
    if (current()) {
      dialog.close();
      session.markWorktreeCleaned();
    }
  };
}
