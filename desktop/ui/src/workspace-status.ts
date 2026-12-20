import { list_external_editors, open_in_external_editor, open_workspace_folder, workspace_git_summary } from "./bridge";
import { iconButton, iconReason } from "./star-icons";
import { locale, t } from "./i18n";
import { openEdit } from "./edit-queue";
import { bindContextMenu, controlItem, copyItem, copyPath } from "./context-menu";
import type { createInspector } from "./inspector";
import { projectName } from "./navigation";
import { createSessionQuota, meter } from "./official-quotas";
import { cleanedWorktreeHint, type ThreadSession } from "./session";
import { element } from "./turn";
import type { BridgeError, GitStats } from "./types";

const reason = {
  conflicts: t("冲突", "conflicts"), binary: t("二进制文件", "binary files"), truncated: t("截断", "truncated"),
  unreadable: t("不可读", "unreadable"), subrepo_limit: t("子仓数量超限", "subrepository limit"),
};

function headName(data: GitStats) {
  return data.head_state === "branch" ? data.branch! : data.head_state === "detached"
    ? data.short_sha! : t("尚无提交", "Unborn branch");
}

function gitRow(data: GitStats, path: string, repo: string, current: () => boolean,
    review: (button: HTMLButtonElement, repo: string) => void, enabled: boolean) {
  const row = element("button", "", "quiet git-row");
  row.setAttribute("aria-controls", "diff-panel");
  row.disabled = !enabled;
  row.onclick = () => { if (current()) review(row, repo); };
  bindContextMenu(row, () => {
    const items = [controlItem(row, t("查看项目改动", "View project changes")), copyPath(repo)];
    if (data.branch) items.push(copyItem(t("复制分支名", "Copy branch name"), data.branch));
    return { current, items };
  });
  const label = element("span", "", "git-name");
  if (path) label.append(element("bdi", path), " · ");
  label.append(element("bdi", headName(data)));
  label.title = label.textContent!;
  row.append(label, element("span", "+" + data.additions.toLocaleString(locale), "git-add"),
    element("span", "−" + data.deletions.toLocaleString(locale), "git-delete"));
  const count = data.untracked_count.toLocaleString(locale);
  row.append(element("span", count + t(" 未跟踪", " untracked"), "git-untracked"));
  if (data.incomplete) {
    const warning = element("span", t("不完整", "Partial"), "git-incomplete");
    warning.title = data.incomplete_reasons.map(r => reason[r]).join(", ");
    row.append(warning);
  }
  return row;
}

async function editors(host: HTMLElement, session: ThreadSession, tree_id: string, workspace: string, current: () => boolean) {
  const status = element("p", t("正在检测编辑器…", "Looking for editors…"));
  status.setAttribute("role", "status");
  host.replaceChildren(status);
  const storage = "starscode.editor.executable";
  const select = element("select");
  select.setAttribute("aria-label", t("切换编辑器", "Choose an editor"));
  const path = element("input");
  path.type = "text";
  path.autocomplete = "off";
  path.spellcheck = false;
  path.placeholder = t("本机 .exe 绝对路径", "Absolute path to a local .exe");
  path.setAttribute("aria-label", path.placeholder);
  const open = element("button", t("打开", "Open"), "primary");
  const edit = openEdit<{ path: string }>({ scope: "global", kind: "editor", id: "executable", workspace: "",
    persistent: false, location: t("自定义编辑器路径", "Custom editor path") }, "");
  const failure = t("无法核实本机编辑器路径，仍可直接打开。", "Could not verify the local editor path. You can still open it.");
  let saved = "", error = "";
  try { saved = localStorage.getItem(storage) ?? ""; } catch { error = failure; }
  path.value = edit.read()?.raw.path ?? saved;
  const options = tree_id ? await list_external_editors(current).catch(() => undefined) : [];
  if (!current()) return;
  for (const editor of options ?? []) select.append(new Option(editor.label, editor.id));
  select.append(new Option(t("自定义编辑器…", "Custom editor…"), "custom"),
    new Option(t("打开文件夹", "Open folder"), "folder"));
  select.value = !tree_id ? "folder" : path.value || !options?.length ? "custom"
    : options.find(item => item.id === "vscode")?.id ?? options[0].id;
  host.classList.add("editor-menu");
  host.replaceChildren(select, open, path, status);
  function update() {
    path.hidden = select.value !== "custom";
    open.disabled = !tree_id && select.value !== "folder";
    status.textContent = !path.hidden && (edit.read()?.reason || error) || (open.disabled ? t("同步会话后即可使用编辑器。", "Sync a conversation to open an editor.")
      : !options ? t("无法读取已安装的编辑器，可输入路径或打开文件夹。", "Could not detect editors. Enter a path or open the folder.") : "");
  }
  function executable(focus = true) {
    const value = path.value.trim();
    if (/^[a-z]:[\\/][^\p{Cc}":?*<>|]+\.exe$/iu.test(value) && !value.split(/[\\/]/).includes("..")) return value;
    status.textContent = t("请输入本机 .exe 的完整路径，不含引号或参数。", "Enter a full path to a local .exe without quotes or arguments.");
    if (focus) path.focus();
    return "";
  }
  path.oninput = event => {
    const raw = path.value;
    const value = raw ? executable(false) : "";
    if (raw && !value || (event as InputEvent)?.isComposing) {
      edit.change({ path: raw }, undefined, { reason: status.textContent || t("输入中…", "Composing…") });
      return;
    }
    edit.change({ path: raw }, undefined, { run: async ctx => {
      try {
        if (localStorage.getItem(storage) !== (saved || null)) throw new Error();
        if (value) localStorage.setItem(storage, value);
        else localStorage.removeItem(storage);
        if (localStorage.getItem(storage) !== (value || null)) throw new Error();
        saved = value;
        error = "";
        ctx.applied("");
        status.textContent = value ? t("已在本机记住此路径。", "Path remembered locally.") : t("已清除路径。", "Path removed.");
      } catch {
        ctx.fail(failure);
        status.textContent = failure;
      }
    } });
  };
  path.addEventListener("compositionend", event => path.oninput?.(event));
  path.onblur = edit.flush;
  select.onchange = update;
  update();
  open.onclick = async event => {
    const { connection } = session;
    if (event.detail > 1 || !current() || open.disabled || connection.status !== "connected") return;
    const custom = select.value === "custom" ? executable() : undefined;
    if (custom === "") return;
    open.disabled = select.disabled = path.disabled = true;
    status.textContent = "";
    try {
      if (select.value === "folder") await open_workspace_folder({ workspace, current });
      else {
        const target = custom ? { executable: custom } : { editor_id: select.value };
        await open_in_external_editor({ ...target, workspace, tree_id, ack: connection.negotiated, current });
      }
      if (current()) status.textContent = t("已提交打开请求。", "Open request sent.");
    } catch {
      if (current()) status.textContent = t("无法打开项目，请核对目录和编辑器路径。", "Couldn’t open the project. Check the folder and editor path.");
    } finally {
      if (current()) open.disabled = select.disabled = path.disabled = false;
    }
  };
}

function tokenCount(n: bigint) {
  if (n < 10000n) return n.toLocaleString(locale);
  const unit = n >= 1000000n ? 1000000n : 1000n;
  const tenths = (10n * n + unit / 2n) / unit;
  return (tenths / 10n).toString() + (tenths % 10n ? "." + tenths % 10n : "") + (unit === 1000n ? "k" : "m");
}

function currentContext(session: ThreadSession) {
  const root = session.root;
  if (!root || !session.caughtUp) return;
  const reading = root.snapshots?.get(root.tree_id)?.context_usage;
  if (!reading || reading.run_id !== root.run_id || reading.binding_seq !== session.bindingSeq || reading.estimated) return;
  const used = BigInt(reading.used_tokens);
  const windowSize = BigInt(reading.window_tokens);
  if (used < 0n || windowSize <= 0n) return;
  return { used, windowSize, at: reading.at };
}

function contextBar(session: ThreadSession, host: HTMLElement) {
  host.replaceChildren();
  const value = currentContext(session);
  if (!value) {
    host.textContent = t("暂无上下文数据", "No context data yet");
    return;
  }
  const { used, windowSize, at } = value;
  const name = t("上下文已用", "Context used");
  const label = element("div", "", "quota-label");
  label.append(element("span", name), element("strong", tokenCount(used) + " / " + tokenCount(windowSize)));
  label.title = used.toLocaleString(locale) + " / " + windowSize.toLocaleString(locale) + " · " + new Date(at).toLocaleString(locale);
  host.append(label, meter(name, Math.min(100, Number(10000n * used / windowSize) / 100), true));
}

export function createWorkspaceStatus(session: ThreadSession, inspector: ReturnType<typeof createInspector>, quotas: () => void) {
  const trigger = document.getElementById("workspace-status")!;
  const folder = document.querySelector<HTMLButtonElement>("#open-folder")!;
  const feedback = document.getElementById("folder-feedback")!;
  const external = document.getElementById("status-editor")!;
  const shortcut = document.getElementById("open-editor")!;
  const path = document.getElementById("status-path")!;
  const refresh = iconButton(document.querySelector("#git-refresh")!, "refresh", t("刷新 Git 摘要", "Refresh Git status"));
  const summary = document.getElementById("git-summary")!;
  const baseline = element("button", t("基线 Diff", "Baseline diff"), "quiet");
  baseline.setAttribute("aria-controls", "diff-panel");
  baseline.onclick = () => inspector.openChanges(baseline, session.workspace, true);
  refresh.before(baseline);
  const tasks = document.getElementById("status-tasks")!;
  const context = document.getElementById("status-context")!;
  const branch = element("span", "", "status-branch");
  const pending = element("span", "", "status-pending");
  const count = element("span", "", "status-count");
  const failure = element("strong", "", "status-failed");
  const remaining = element("span", "", "status-remaining");
  const quota = createSessionQuota(session, remaining);
  trigger.append(element("strong", t("概览 ›", "Overview ›")), branch, count, pending, failure, remaining);
  document.getElementById("all-quotas")!.onclick = quotas;
  const tree = element("button", "", "quiet");
  const failed = element("button", "", "quiet");
  tree.setAttribute("aria-controls", "task-card");
  failed.setAttribute("aria-controls", "task-card");
  tree.onclick = () => inspector.showTree(tree);
  failed.onclick = () => inspector.showFailure(failed);
  tasks.append(tree, failed);

  let project = "";
  let cleaned = false;
  let connection = session.connection;
  let request = 0;
  let ownsEditor: (() => boolean) | undefined;
  let previous = session.root;
  let synced = false;
  let binding = session.bindingSeq;

  function updateTasks() {
    const { root } = session;
    const children = new Map(root?.tree_state.filter(node => node.task_id !== root.tree_id && node.parent_task_id)
      .map(node => [node.task_id, node.state]));
    const states = [...children.values()];
    const running = states.filter(s => s === "running").length;
    const waiting = states.filter(s => s === "waiting" || s === "admitted" || s === "queued").length;
    const errors = states.filter(s => s === "failed").length;
    const prefix = session.caughtUp ? "" : t("上次 · ", "Last · ");
    count.textContent = root ? prefix + t("子任务 ", "Subtasks ") + children.size : "";
    failure.textContent = errors ? t("失败 ", "Failed ") + errors : "";
    tree.disabled = !root;
    tree.textContent = root ? count.textContent + t(` · 运行中 ${running} · 等待 ${waiting} ›`, ` · Running ${running} · Waiting ${waiting} ›`)
      : t("暂无本轮任务", "No current tasks");
    failed.textContent = t("失败 ", "Failed ") + errors;
    failed.disabled = !errors;
    failed.classList.toggle("status-failed", !!errors);
  }

  async function refreshGit() {
    const { workspace, connection } = session;
    const ticket = ++request;
    const current = () => ticket === request && workspace === session.workspace && connection === session.connection;
    const supported = !session.worktreeCleaned && session.allows("workspace_git_summary");
    refresh.disabled = !supported;
    refresh.ariaDisabled = "false";
    branch.replaceChildren();
    if (session.worktreeCleaned) {
      iconReason(refresh, cleanedWorktreeHint);
      summary.textContent = cleanedWorktreeHint;
      branch.textContent = session.workspaceProject?.branch ?? "";
      return;
    }
    if (!workspace || connection.status !== "connected" || !supported) {
      summary.textContent = t("当前连接不提供 Git 摘要。", "Git summary unavailable on this connection.");
      iconReason(refresh, summary.textContent);
      return;
    }
    refresh.ariaDisabled = "true";
    summary.textContent = t("正在读取 Git 摘要…", "Reading Git status…");
    iconReason(refresh, summary.textContent);
    try {
      const data = await workspace_git_summary({ ack: connection.negotiated, current, params: { workspace } });
      if (!current()) return;
      const enabled = session.allows("workspace_git_summary");
      const review = (button: HTMLButtonElement, repo: string) => inspector.openChanges(button, repo);
      summary.replaceChildren(gitRow(data, "", workspace, current, review, enabled));
      // Only direct child names validated by the summary bridge can become
      // review targets. Never derive a repository from a file or an approval.
      const base = workspace.replace(/[\\/]+$/, "") + (workspace.includes("\\") ? "\\" : "/");
      for (const sub of data.subrepos) {
        if (/^[a-z]:/i.test(base) && /[. ]$|:/.test(sub.path)) continue;
        summary.append(gitRow(sub, sub.path, base + sub.path, current, review, enabled));
      }
      branch.append(element("bdi", headName(data)), element("span", "+" + data.additions, "git-add"),
        element("span", "−" + data.deletions, "git-delete"));
      if (data.incomplete) branch.append(t(" 部分", " Partial"));
    } catch (error) {
      if (!current()) return;
      summary.textContent = (error as BridgeError)?.code === "not_git_root"
        ? t("当前目录不是 Git 工作树根目录。", "This folder isn’t a Git worktree root.")
        : t("无法读取 Git 摘要，请检查本机 Git 和仓库状态。", "Couldn’t read Git status. Check Git and the repository.");
    } finally {
      if (current()) {
        refresh.ariaDisabled = "false";
        iconReason(refresh, "");
      }
    }
  }
  refresh.onclick = () => { if (refresh.ariaDisabled !== "true") void refreshGit(); };

  folder.onclick = async () => {
    if (folder.ariaDisabled === "true") return;
    const { workspace, connection } = session;
    const current = () => workspace === session.workspace && connection === session.connection;
    feedback.textContent = "";
    folder.ariaDisabled = "true";
    iconReason(folder, t("正在打开文件夹…", "Opening folder…"));
    try {
      await open_workspace_folder({ workspace, current });
    } catch {
      if (current()) feedback.textContent = t("无法打开文件夹，请核对本机项目路径。", "Couldn’t open the folder. Check the local path.");
    } finally {
      if (current()) {
        folder.ariaDisabled = "false";
        if (!folder.disabled) iconReason(folder, "");
      }
    }
  };
  path.onfocus = () => window.getSelection()?.selectAllChildren(path);
  bindContextMenu(path, () => {
    const { connection, workspace } = session;
    return { items: [copyPath(workspace), controlItem(folder)],
      current: () => connection === session.connection && workspace === session.workspace };
  });

  let menu: HTMLDialogElement | undefined;
  function openEditor() {
    if (shortcut.hidden || menu?.open) return;
    const dialog = element("dialog", "", "editor-dialog");
    const title = t("打开项目", "Open project");
    dialog.setAttribute("aria-label", title);
    const close = iconButton(element("button", "", "quiet"), "close", t("关闭", "Close"));
    const host = element("section");
    const header = element("header", "", "line");
    header.append(element("h2", title), close);
    const { generation, connection, workspace } = session;
    const tree = session.caughtUp ? session.selectedTree : "";
    const current = () => dialog.open && generation === session.generation && connection === session.connection
      && workspace === session.workspace && !session.worktreeCleaned && (!tree || session.caughtUp && tree === session.selectedTree);
    const target = element("p", workspace);
    target.tabIndex = 0;
    bindContextMenu(target, () => ({ current, items: [copyPath(workspace)] }));
    dialog.append(header, target, host);
    close.onclick = () => dialog.close();
    dialog.onclose = () => dialog.remove();
    menu = dialog;
    document.body.append(dialog);
    dialog.showModal();
    void editors(host, session, tree, workspace, current).then(() => {
      if (current()) host.querySelector("select")!.focus();
    });
  }
  shortcut.setAttribute("aria-haspopup", "dialog");
  shortcut.onclick = openEditor;

  function update(finished = false) {
    const { root, workspace } = session;
    const changed = workspace !== project || connection !== session.connection || cleaned !== session.worktreeCleaned;
    cleaned = session.worktreeCleaned;
    baseline.hidden = session.workspaceProject?.worktree_state !== "active" || !session.allows("root_worktree_diff");
    trigger.hidden = !workspace;
    const local = !cleaned && /^[a-z]:[\\/]/i.test(workspace);
    if (changed) {
      project = workspace;
      connection = session.connection;
      document.getElementById("status-project")!.textContent = projectName(session.workspaceProject?.project_root ?? workspace);
      path.textContent = workspace;
      feedback.textContent = "";
      folder.ariaDisabled = "false";
      folder.disabled = !local || connection.status !== "connected";
      iconReason(folder, cleaned ? cleanedWorktreeHint : !local ? t("仅支持本机目录。", "Local folders only.")
        : folder.disabled ? t("请先重新连接本机 Core。", "Reconnect to the local Core first.") : "");
      void refreshGit();
    } else if (finished) void refreshGit();

    if ((changed || synced !== session.caughtUp || root?.tree_id !== previous?.tree_id) && menu?.open) menu.close();
    shortcut.hidden = !local || session.connection.status !== "connected";
    if (changed || !root || !session.caughtUp || !local) {
      ownsEditor = undefined;
      external.textContent = cleaned ? "" : !local ? t("仅支持本机目录。", "Local folders only.")
        : t("同步会话后可用编辑器打开。", "Sync a conversation to open in an editor.");
    }
    if (local && root && session.caughtUp && !ownsEditor?.()) {
      const { tree_id } = root;
      const valid = (): boolean => ownsEditor === valid && session.caughtUp && session.root?.tree_id === tree_id
        && workspace === session.workspace;
      ownsEditor = valid;
      void editors(external, session, tree_id, workspace, valid);
    }
    if (changed || root?.tree_state !== previous?.tree_state || synced !== session.caughtUp) updateTasks();
    const items = session.caughtUp ? root!.pending.length : 0;
    pending.textContent = items ? t("待处理 ", "Pending ") + items : "";
    if (changed || root?.snapshots !== previous?.snapshots || root?.run_id !== previous?.run_id
      || synced !== session.caughtUp || binding !== session.bindingSeq) contextBar(session, context);
    quota.update();
    previous = root;
    synced = session.caughtUp;
    binding = session.bindingSeq;
  }

  return { update, snapshot: quota.snapshot, openEditor };
}
