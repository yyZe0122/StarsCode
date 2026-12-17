import { list_external_editors, open_in_external_editor, workspace_git_summary } from "./bridge";
import { locale, t } from "./i18n";
import type { createInspector } from "./inspector";
import { projectName } from "./navigation";
import { meter, mountQuotas, quotaPercent, type QuotaSnapshot } from "./official-quotas";
import { action, available } from "./panel-home";
import type { ThreadSession } from "./session";
import { starIcon } from "./star-icons";
import { element } from "./turn";
import type { BridgeError, GitStats } from "./types";

const reason = {
  conflicts: t("冲突", "conflicts"), binary: t("二进制文件", "binary files"), truncated: t("截断", "truncated"),
  unreadable: t("不可读", "unreadable"), subrepo_limit: t("子仓数量超限", "subrepository limit"),
};

function headName(data: GitStats) {
  return data.head_state === "branch" ? data.branch : data.head_state === "detached"
    ? "detached · " + data.short_sha : t("尚无提交", "Unborn branch");
}

function gitRow(data: GitStats, path?: string) {
  const row = element("span", "", "git-row");
  const head = headName(data);
  if (path) row.append(element("bdi", path));
  row.append(element("bdi", head), element("span", "+" + data.additions.toLocaleString(locale), "git-add"),
    element("span", "−" + data.deletions.toLocaleString(locale), "git-delete"),
    element("span", data.untracked_count.toLocaleString(locale) + t(" 未跟踪", " untracked")));
  if (data.incomplete) {
    row.append(element("span", t("不完整 · ", "Incomplete · ") + data.incomplete_reasons.map(r => reason[r]).join(", "), "git-incomplete"));
  }
  return row;
}

async function editors(host: HTMLElement, session: ThreadSession, tree_id: string, workspace: string, current: () => boolean, shortcut = false) {
  const open = element("button", t("在外部编辑器中打开", "Open in external editor"), "primary");
  open.disabled = true;
  const status = element("p");
  status.setAttribute("role", "status");
  const choice = element("select");
  choice.setAttribute("aria-label", t("外部编辑器", "External editor"));
  choice.hidden = true;
  host.append(choice, open, status);
  try {
    const options = await list_external_editors(current);
    if (!current()) return;
    if (!options.length) {
      status.textContent = t("未检测到支持的编辑器。", "No supported editors found.");
      return;
    }
    choice.append(...options.map(e => new Option(e.label, e.id)));
    choice.hidden = false;
    open.disabled = false;
    open.onclick = async () => {
      const editor = options.find(e => e.id === choice.value);
      const { connection } = session;
      if (!current() || !editor || open.ariaDisabled === "true" || connection.status !== "connected") return;
      open.ariaDisabled = "true";
      choice.disabled = true;
      status.textContent = "";
      try {
        await open_in_external_editor({ editor_id: editor.id, workspace, tree_id, ack: connection.negotiated, current });
        if (current()) status.textContent = t("已交给 ", "Sent to ") + editor.label;
      } catch {
        if (current()) status.textContent = t("无法打开项目，请核对本机目录和编辑器安装。", "Couldn’t open the project. Check the local path and editor installation.");
      } finally {
        if (current()) {
          open.ariaDisabled = "false";
          choice.disabled = false;
        }
      }
    };
    if (shortcut) {
      if (options.length === 1) open.click();
      else choice.focus();
    }
  } catch {
    if (current()) status.textContent = t("无法读取本机编辑器。", "Couldn’t list local editors.");
  }
}

async function git(session: ThreadSession, host: HTMLElement, current: () => boolean, review: () => void) {
  const { connection, workspace } = session;
  if (connection.status !== "connected" || !available(session, "workspace_git_summary")) {
    host.textContent = t("当前连接不提供 Git 摘要。", "Git summary unavailable on this connection.");
    return;
  }
  host.textContent = t("正在读取 Git 摘要…", "Reading Git status…");
  try {
    const data = await workspace_git_summary({ ack: connection.negotiated, current, params: { workspace } });
    if (!current()) return;
    const view = element("button", "", "quiet status-git");
    view.title = t("查看当前项目改动", "View current project changes");
    view.disabled = !available(session, "workspace_diff");
    view.setAttribute("aria-controls", "diff-panel");
    view.append(gitRow(data), ...data.subrepos.map(sub => gitRow(sub, sub.path)));
    view.onclick = () => { if (current()) review(); };
    host.replaceChildren(view);
    return data;
  } catch (error) {
    if (!current()) return;
    host.textContent = (error as BridgeError)?.code === "not_git_root"
      ? t("当前目录不是 Git 工作树根目录。", "This folder isn’t a Git worktree root.")
      : t("无法读取 Git 摘要，请检查本机 Git 和仓库状态。", "Couldn’t read Git status. Check Git and the repository.");
  }
}

function tokenCount(n: bigint) {
  if (n < 10000n) return n.toLocaleString(locale);
  const hundreds = (n + 50n) / 100n;
  return (hundreds / 10n).toString() + (hundreds % 10n ? "." + hundreds % 10n : "") + "k";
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
  if (!value) return;
  const { used, windowSize, at } = value;
  const name = t("上下文", "Context");
  const label = element("div", "", "quota-label");
  label.append(element("span", name), element("strong", tokenCount(used) + " / " + tokenCount(windowSize)));
  label.title = used.toLocaleString(locale) + " / " + windowSize.toLocaleString(locale) + " · " + new Date(at).toLocaleString(locale);
  host.append(label, meter(name, Math.min(100, Number(10000n * used / windowSize) / 100), true));
}

export function createWorkspaceStatus(session: ThreadSession, inspector: ReturnType<typeof createInspector>, quotas: () => void) {
  const trigger = document.getElementById("workspace-status")!;
  const card = document.getElementById("status-card")!;
  const tasks = element("button", "", "quiet status-tasks");
  tasks.setAttribute("aria-controls", "task-card");
  const total = element("span");
  const failed = element("strong");
  tasks.append(total, failed);
  const context = element("div", "", "status-context");
  const quota = element("div");
  const meters = element("section", "", "status-meters");
  const usage = action("usage", t("用量与配额", "Usage & Quotas"), () => {
    card.hidePopover();
    quotas();
  }, "quiet");
  meters.append(quota, context, usage);
  let current: (() => boolean) | undefined;
  let dispose: (() => void) | undefined;
  let previous = session.root;
  const summary = element("section");
  const externalButton = document.getElementById("open-editor")!;
  const editorPicker = element("section", "", "status-panel editor-picker");
  editorPicker.popover = "auto";
  editorPicker.tabIndex = -1;
  editorPicker.setAttribute("aria-label", externalButton.title);
  card.after(editorPicker);
  const name = t("项目与会话状态", "Workspace and session status");
  const branch = element("span", "", "status-branch");
  const remaining = element("span");
  const tokens = element("span");
  const fallback = starIcon("usage");
  let owner = session.selectionGuard();
  let project = "";
  let connection = session.connection;
  let request = 0;
  let expiry: number | undefined;

  function capsule() {
    const value = currentContext(session);
    tokens.textContent = value ? tokenCount(value.used) + "/" + tokenCount(value.windowSize) : "";
    branch.title = Array.from(branch.childNodes, node => node.textContent).join(" ");
    const parts = [branch, remaining, tokens].filter(part => part.textContent);
    const title = [name, ...parts.map(part => part.title || part.textContent)].join(" · ");
    if (title === trigger.title) return;
    trigger.replaceChildren(...(parts.length ? parts : [fallback]));
    trigger.title = title;
    trigger.setAttribute("aria-label", title);
  }

  // Only publish an existing, permission-checked result. Expiry removes the
  // label without reading a provider again.
  const snapshot: QuotaSnapshot = (provider, bucket) => {
    const { root } = session;
    if (provider && provider !== root?.selection.provider) return;
    window.clearTimeout(expiry);
    remaining.textContent = remaining.title = "";
    const percent = bucket?.remaining_percent;
    const until = Date.parse(bucket?.resets_at ?? bucket?.reset_time ?? "") - Date.now();
    if (root && session.caughtUp && owner() && root.handoff_state !== "pending" && root.handoff_state !== "unconfirmed"
        && percent != null && !(until <= 0)) {
      remaining.textContent = quotaPercent(percent);
      remaining.title = t("剩余配额 ", "Quota remaining ") + remaining.textContent;
      if (Number.isFinite(until)) expiry = window.setTimeout(() => snapshot(), Math.min(until, 2147483647));
    }
    capsule();
  };

  function refreshGit() {
    const id = ++request;
    const valid = () => request === id && project === session.workspace && connection === session.connection;
    void git(session, summary, valid, () => {
      if (card.matches(":popover-open")) card.hidePopover();
      inspector.openChanges(trigger);
    }).then(data => {
      if (!valid()) return;
      branch.replaceChildren();
      if (data) {
        branch.append(element("bdi", headName(data)), element("span", "+" + data.additions, "git-add"),
          element("span", "−" + data.deletions, "git-delete"));
        if (data.incomplete) branch.append(t(" 部分", " Partial"));
      }
      capsule();
    });
  }

  function update(finished = false) {
    const { root, workspace } = session;
    trigger.hidden = !workspace || session.connection.status !== "connected";
    externalButton.hidden = trigger.hidden || !session.caughtUp || !root || !/^[a-z]:[\\/]/i.test(workspace);
    if (!owner() || !session.caughtUp) {
      owner = session.selectionGuard();
      if (editorPicker.matches(":popover-open")) editorPicker.hidePopover();
      snapshot();
    }
    if (workspace !== project || connection !== session.connection) {
      project = workspace;
      connection = session.connection;
      request++;
      branch.replaceChildren();
      summary.replaceChildren();
      if (!trigger.hidden) refreshGit();
    } else if (finished && !trigger.hidden) refreshGit();
    capsule();
    if (!current) return;
    if (!current()) {
      card.hidePopover();
      return;
    }
    if (!root || !session.caughtUp) return;
    if (root.tree_state !== previous?.tree_state) {
      const children = new Map(root.tree_state.filter(node => node.task_id !== root.tree_id && node.parent_task_id)
        .map(node => [node.task_id, node.state]));
      const count = [...children.values()].filter(s => s === "failed").length;
      total.textContent = t("本轮子任务 ", "Subtasks this turn · ") + children.size;
      failed.textContent = t("失败 ", "Failed · ") + count;
      failed.classList.toggle("has-failures", count > 0);
    }
    if (root.snapshots !== previous?.snapshots || !previous) contextBar(session, context);
    previous = root;
  }

  function close() {
    current = undefined;
    previous = null;
    dispose?.();
    dispose = undefined;
    card.replaceChildren();
    context.replaceChildren();
    if (document.activeElement === document.body && !trigger.hidden && !document.querySelector("dialog:modal")) {
      trigger.focus({ preventScroll: true });
    }
  }

  tasks.onclick = () => {
    if (!current?.()) return;
    card.hidePopover();
    inspector.showTree(trigger);
  };
  card.onbeforetoggle = event => { if (event.newState === "closed") close(); };
  card.ontoggle = () => {
    if (!card.matches(":popover-open")) return;
    if (trigger.hidden) return card.hidePopover();
    const owns = session.selectionGuard();
    const synced = session.caughtUp;
    const valid = (): boolean => current === valid && owns() && synced === session.caughtUp && card.matches(":popover-open");
    current = valid;
    const { workspace, root } = session;
    const heading = element("section");
    const top = element("div", "", "line");
    const dismiss = element("button", "×", "quiet icon");
    dismiss.setAttribute("aria-label", t("关闭", "Close"));
    dismiss.onclick = () => card.hidePopover();
    top.append(element("h2", projectName(workspace) || workspace), dismiss);
    const external = element("div", "", "status-editor");
    heading.append(top, element("p", workspace), external);
    tasks.hidden = !synced;
    external.hidden = externalButton.hidden;
    card.append(heading, summary, tasks, meters);
    previous = null;
    update();
    card.focus({ preventScroll: true });
    if (root && !external.hidden) void editors(external, session, root.tree_id, workspace, valid);
    refreshGit();
    if (root && synced && root.handoff_state !== "pending" && root.handoff_state !== "unconfirmed") {
      dispose = mountQuotas(session, quota, valid, { provider: root.selection.provider }, snapshot);
    }
  };
  function openEditor() {
    if (!session.caughtUp || externalButton.hidden || !session.root) return;
    const owns = session.selectionGuard();
    const options = element("div", "", "status-editor");
    editorPicker.replaceChildren(options);
    editorPicker.showPopover();
    editorPicker.focus();
    const valid = () => owns() && session.caughtUp && editorPicker.matches(":popover-open") && options.isConnected;
    void editors(options, session, session.root.tree_id, session.workspace, valid, true);
  }
  externalButton.onclick = openEditor;
  return { update, snapshot, openEditor };
}
