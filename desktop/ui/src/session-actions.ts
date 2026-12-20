import { t } from "./i18n";
import { openEdit, unresolvedEdit, type Edit, type EditContext } from "./edit-queue";
import { editReceipt } from "./edit-receipt";
import { sensitiveText } from "./settings-draft";
import { iconButton } from "./star-icons";
import { rename_root, resolve_root_run, root_view, set_root_archived, set_root_pinned, supportsWorkflowSessions } from "./bridge";
import { archiveError, matches, type SessionActionTarget, type SessionTarget, type ThreadSession } from "./session";
import { createArchivedSessions, moveToTrash, retention } from "./archived-sessions";
import { createSessionDelete } from "./session-delete";
import { bindContextMenu, copyItem, menuButton, type MenuItem } from "./context-menu";
import { element } from "./turn";
import type { BridgeError, ResolveRootRunParams, RootViewParams, Sequence, WorkflowSessionSummary } from "./types";
import "./session-actions.css";

type Receipt =
  | { kind: "pending" | "verify" | "notice"; message: string }
  | { kind: "saved"; message: string; base: Sequence };

interface SessionWrite {
  workspace: string;
  result: Receipt;
}

function titleError(title: string) {
  if (/[\p{Cc}\p{Cs}\u2028\u2029]/u.test(title)) return t("请输入单行标题，不能含控制符或无效字符。",
    "Enter a single-line title without control or invalid characters.");
  if (!/\P{White_Space}/u.test(title)) return t("标题不能为空或全是空白。", "The title cannot be empty or all whitespace.");
  if (title.length > 128 || [...title].length > 64 || new TextEncoder().encode(title).length > 256) {
    return t("标题最多 64 个 Unicode 码点、256 个 UTF-8 字节。", "The title can contain up to 64 Unicode code points and 256 UTF-8 bytes.");
  }
  return "";
}

function failure(error: unknown): Receipt {
  const problem = error as BridgeError | null;
  const id = problem?.request_id;
  const request = typeof id === "string" && /^[A-Za-z0-9_.:-]{1,64}$/.test(id) ? t(` 请求 ID ${id}`, ` Request ID ${id}`) : "";
  switch (problem?.code) {
    case "session_archived":
    case "not_archived":
      return { kind: "notice", message: archiveError(problem.code) + request };
    case "write_not_submitted":
      return { kind: "notice", message: t("本次改名未提交，请核对连接和当前会话后重新确认。",
        "Rename not submitted. Check the connection and current conversation before confirming again.") };
    case "invalid_title":
      return { kind: "notice", message: t("Core 拒绝了此标题，请换一个不含敏感信息的标题。",
        "Core rejected this title. Choose one without sensitive information.") + request };
    case "run_busy":
      return { kind: "verify", message: t("会话忙碌，改名未提交。请等待轮次结束后重新核实。",
        "Conversation busy. Rename not submitted. Check again when the turn ends.") + request };
    case "head_conflict":
      return { kind: "verify", message: t("会话已有变更，未覆盖。请重新核实当前会话。",
        "The conversation changed. Nothing was overwritten. Check the current conversation again.") + request };
    case "run_unresolved":
      return { kind: "verify", message: t("改名结果未知，请保留请求 ID，核实前勿重复提交。",
        "Rename result unknown. Keep the request ID and verify before trying again.") + request };
    default:
      return { kind: "verify", message: t("无法确认改名结果，请先核实会话。", "Could not confirm the rename. Check the conversation first.") + request };
  }
}

function show(node: HTMLElement, text: string) {
  if (node.textContent !== text) node.textContent = text;
  node.hidden = !text;
}

// The toolbar and Settings use the same tickets, locks and cleanup receipts.
const controllers = new WeakMap<ThreadSession, ReturnType<typeof initSessionActions>>();
export type OpenTreeOptions = { workspace?: string; preserveSidebar?: boolean };
export type OpenTree = (id: string, options?: OpenTreeOptions) => void;

export function createSessionActions(session: ThreadSession, openTree: OpenTree = (id, options) => {
  if (options?.workspace && options.workspace !== session.workspace) session.openWorkspace(options.workspace, id);
  else void session.openTree(id);
}) {
  let controller = controllers.get(session);
  if (!controller) {
    controller = initSessionActions(session, openTree);
    controllers.set(session, controller);
  }
  return controller;
}

type Change = "pin" | "unpin" | "archive" | "restore" | ResolveRootRunParams["state"];
const pinLabels = { pin: t("置顶", "Pin"), unpin: t("取消置顶", "Unpin"), toggle_pin: t("切换置顶", "Toggle pin") };
const waitToArchive = t("请等待本轮或工作流结束后再归档。", "Wait for this turn or workflow to finish before archiving.");
const waitForReceipt = t("请先等待回执或核实上次操作。", "Wait for a receipt or verify the previous action first.");
const changed = t("会话状态已变化，请刷新后重新核对。", "Conversation changed. Refresh and check again.");

function initSessionActions(session: ThreadSession, openTree: OpenTree) {
  const trigger = menuButton(t("会话操作", "Conversation actions"));
  trigger.classList.add("session-trigger");
  trigger.hidden = true;
  const copyLabel = t("复制树 ID", "Copy tree ID");
  let shared: HTMLButtonElement;
  const banner = element("div", "", "session-banner");
  const summary = element("p");
  summary.setAttribute("role", "status");
  summary.tabIndex = -1;
  const restore = element("button", t("恢复会话", "Restore conversation"), "primary");
  const remove = element("button", t("永久删除…", "Delete permanently…"), "danger-outline");
  const resolve = element("button", t("人工裁决失租轮次…", "Resolve lost turn…"), "primary");
  resolve.setAttribute("aria-haspopup", "dialog");
  remove.setAttribute("aria-haspopup", "dialog");
  banner.append(summary, restore, remove, resolve);
  banner.hidden = true;
  document.getElementById("compose-stage")!.prepend(banner);
  document.getElementById("inspect")!.before(trigger);

  const notice = element("div", "", "session-receipt");
  const message = element("p");
  message.setAttribute("role", "status");
  message.tabIndex = 0;
  const action = element("button", "", "quiet");
  notice.append(message, action);
  notice.hidden = true;
  document.getElementById("notice")!.after(notice);

  const dialog = element("dialog", "", "session-dialog session-rename");
  dialog.setAttribute("aria-label", t("重命名会话", "Rename conversation"));
  const identity = element("p");
  const label = element("label", t("新标题", "New title"));
  // A text input silently strips line breaks from a paste before validation.
  const title = element("textarea");
  title.rows = 1;
  title.autofocus = true;
  title.autocomplete = "off";
  title.spellcheck = false;
  title.placeholder = t("输入 1–64 个字符", "Enter 1–64 characters");
  label.append(title);
  const hint = element("p");
  hint.id = "rename-hint";
  hint.setAttribute("role", "status");
  title.setAttribute("aria-describedby", hint.id);
  const buttons = element("div", "", "line");
  const cancel = element("button", t("关闭", "Close"));
  const discardTitle = element("button", t("放弃草稿", "Discard draft"), "quiet");
  let rename: Edit<{ title: string }> | undefined;
  buttons.append(cancel, discardTitle);
  dialog.append(element("h2", t("重命名会话", "Rename conversation")), identity, label, hint, buttons);
  document.body.append(dialog);

  // A write survives a view change. A verified alias of the same workspace
  // must not let the same tree bypass a pending or unresolved request.
  const receipts = new Map<string, SessionWrite>();
  const changes = new Map<string, HTMLElement>();
  let workflowRefresh: ((target: RootViewParams) => void) | undefined;
  function refresh({ workspace, tree_id }: RootViewParams, reloadArchive = false) {
    if (!session.isRemoved(tree_id)) session.refreshRoots(workspace);
    if (reloadArchive) archived.refreshTarget(workspace);
    if (session.isWorkflow(tree_id) || session.isRemoved(tree_id)) workflowRefresh?.({ workspace, tree_id });
  }
  const flashes = element("div", "", "session-flashes");
  document.body.append(flashes);
  const archived = createArchivedSessions(session, {
    blocked: locked,
    restore: current => void change(current, "restore"),
    remove: (current, title) => deletion.confirm(current, title),
    update,
  });
  const deletion = createSessionDelete(session, ({ tree_id }, message) => {
    if (message) flash(message);
    else receipts.delete(tree_id);
  }, archived, params => refresh(params, true));
  let target: SessionTarget | undefined;
  let inline: HTMLButtonElement | undefined;
  let requested: { row: HTMLButtonElement; generation: number } | undefined;
  const feedback = element("p");
  feedback.setAttribute("role", "status");
  let review: { target: SessionTarget; state: "checking" | "checked" | "failed" } | undefined;

  function locked(id: string) {
    const result = receipts.get(id)?.result;
    return changes.has(id) || session.deletingTree(id) || !!unresolvedEdit("rename:" + id) || result?.kind === "pending" || result?.kind === "verify"
      || target?.tree_id === id || deletion.confirming(id) || resolution?.tree_id === id;
  }

  function flash(text: string, caption?: string, run?: () => void) {
    const row = element("div", "", "session-flash");
    const message = element("p", text);
    message.setAttribute("role", "status");
    row.append(message);
    if (caption && run) {
      const action = element("button", caption, "quiet");
      action.onclick = event => {
        if (event.detail > 1 || !row.isConnected) return;
        row.remove();
        run();
      };
      row.append(action);
    }
    const dismiss = iconButton(element("button", "", "quiet"), "close", t("关闭", "Close"));
    dismiss.onclick = () => row.remove();
    row.append(dismiss);
    flashes.append(row);
    window.setTimeout(() => { if (!row.matches(":hover, :focus-within")) row.remove(); }, run ? 12000 : 5000);
  }

  function selectedTarget(): SessionActionTarget | undefined {
    const current = session.managementTarget();
    if (typeof current !== "string") return { ...current, current: () => matches(current, session.managementTarget()) };
  }

  function resolutionTarget(id: string, workspace = session.workspace): SessionActionTarget | undefined {
    const sessions = session.sessionsFor(workspace);
    const row = sessions?.items.get(id);
    if (!session.canManage(workspace) || !row || !("head_seq" in row)
        || sessions?.stale || session.isWorkflow(id) || !session.unresolvedTree(id, workspace)) return;
    return session.actionTarget(workspace, row, () => {
      const latest = session.sessionsFor(workspace);
      return !latest?.stale && latest?.items.get(id) === row && !session.isWorkflow(id) && session.unresolvedTree(id, workspace);
    });
  }

  const resolveDialog = element("dialog", "", "session-dialog session-delete");
  const resolveTitle = element("h2", t("人工裁决普通会话失租轮次", "Resolve a lost turn in a regular conversation"));
  resolveTitle.id = "resolve-heading";
  resolveDialog.setAttribute("aria-labelledby", resolveTitle.id);
  const facts = element("dl", "", "fields");
  const outcome = element("select");
  outcome.setAttribute("aria-label", t("裁决结果", "Resolution"));
  outcome.add(new Option(t("记为失败（failed，推荐）", "Mark as failed (recommended)"), "failed"));
  outcome.add(new Option(t("记为已取消（cancelled）", "Mark as cancelled"), "cancelled"));
  const verified = element("input");
  verified.type = "checkbox";
  const confirmLabel = element("label");
  confirmLabel.append(verified, t("我已核实原轮次不会再继续执行。", "I verified that the original turn cannot continue running."));
  const back = element("button", t("取消", "Cancel"));
  back.autofocus = true;
  const submit = element("button", t("确认裁决", "Confirm resolution"), "primary");
  const bottom = element("div", "", "line");
  bottom.append(back, submit);
  resolveDialog.append(resolveTitle, facts, element("p", t("请先核实原进程及其启动的外部任务已停止，不会再修改文件。裁决不会停止进程或撤销已有改动。群星系统请使用群星进度。",
    "Verify that the original process and external tasks have stopped and can no longer modify files. Resolving a turn does not stop processes or undo changes. For workflows, use Workflow progress.")),
    outcome, confirmLabel, bottom);
  document.body.append(resolveDialog);
  let resolution: SessionActionTarget | undefined;
  async function resolveLost(id: string, workspace = session.workspace) {
    const workflowHint = t("请从群星进度裁决此工作流的失租轮次。", "Resolve this workflow's lost turn in Workflow progress.");
    if (session.isWorkflow(id)) return flash(workflowHint);
    if (!session.canManage(workspace)) return flash(t("失租待核实。本次连接不支持人工裁决。", "Lost turn. This connection cannot resolve it."));
    if (locked(id)) return flash(waitForReceipt);
    const current = resolutionTarget(id, workspace);
    if (!current) return flash(t("请先刷新会话列表，核实失租轮次的树头。", "Refresh conversations to verify the lost turn's tree head."));
    if (!current.current() || locked(id) || resolveDialog.open || document.querySelector("dialog:modal")) return;
    resolution = current;
    facts.replaceChildren(element("dt", t("项目", "Project")), element("dd", current.workspace),
      element("dt", t("会话", "Conversation")), element("dd", listedTitle(current)),
      element("dt", t("树 ID", "Tree ID")), element("dd", id),
      element("dt", t("基准树头", "Base tree head")), element("dd", "#" + current.base_head_seq));
    outcome.value = "failed";
    verified.checked = false;
    submit.disabled = true;
    resolveDialog.showModal();
  }
  resolve.onclick = () => void resolveLost(session.selectedTree);
  verified.onchange = () => { submit.disabled = !verified.checked; };
  back.onclick = () => resolveDialog.close();
  resolveDialog.onclose = () => { resolution = undefined; };
  submit.onclick = event => {
    if (event.detail > 1 || !resolveDialog.open || !resolution?.current() || !verified.checked) return;
    const confirmed = resolution;
    resolution = undefined;
    resolveDialog.close();
    void change(confirmed, outcome.value === "cancelled" ? "cancelled" : "failed");
  };
  submit.onkeydown = event => {
    if (event.key === "Enter" && (event.repeat || event.isComposing)) event.preventDefault();
  };

  async function undoArchive(original: SessionTarget) {
    const { workspace, tree_id, connection, base_head_seq } = original;
    const generation = session.generation;
    if (connection !== session.connection || !session.canManage(workspace) || session.isRemoved(tree_id)
      || original.workspaceKey !== session.directoryKey(workspace)) return flash(changed);
    if (locked(tree_id)) return flash(waitForReceipt);
    // Never apply an old Undo to a later archive of the same tree.
    const view = await root_view({ params: { workspace, tree_id } }).catch(() => null);
    if (connection !== session.connection || session.generation !== generation || view?.tree_id !== tree_id
      || !view.archived_at || BigInt(view.head_seq) !== BigInt(base_head_seq) + 1n) {
      if (connection === session.connection) refresh(original, true);
      return flash(changed);
    }
    const target = session.actionTarget(workspace, view, () => original.workspaceKey === session.directoryKey(workspace));
    if (target) void change(target, "restore");
  }

  function openRestored({ workspace, tree_id, connection }: SessionTarget) {
    if (session.connection !== connection || session.isRemoved(tree_id)) return flash(changed);
    const settings = document.querySelector<HTMLDialogElement>("#settings-panel")!;
    if (!archived.page.hidden) settings.requestClose();
    if (settings.open) return;
    openTree(tree_id, { workspace });
  }

  async function change(current: SessionActionTarget, operation: Change) {
    const { workspace, tree_id, base_head_seq, connection } = current;
    const pinning = operation === "pin" || operation === "unpin";
    const valid = () => current.archived === (operation === "restore") && current.current() && session.currentTarget(current);
    if (!valid()) return flash(changed);
    if (locked(tree_id)) return flash(waitForReceipt);
    const owner = element("div", "", "session-flash");
    changes.set(tree_id, owner);
    update();
    const guard = { ack: connection.negotiated, current: () => changes.get(tree_id) === owner && valid() };
    const params = { workspace, tree_id, base_head_seq };
    try {
      if (operation === "pin" || operation === "unpin") {
        await set_root_pinned({ ...guard, params: { ...params, pinned: operation === "pin" } });
      } else if (operation === "archive" || operation === "restore") {
        await set_root_archived({ ...guard, params: { ...params, archived: operation === "archive" } });
      } else {
        await resolve_root_run({ ...guard, params: { ...params, state: operation, confirmed: true } });
      }
    } catch (error) {
      const problem = error as BridgeError | null;
      const code = problem?.code;
      const reason = archiveError(code) || (code === "run_busy" ? operation === "archive" ? waitToArchive
        : t("请等待当前轮次结束。", "Wait for this turn to finish.")
        : code === "head_conflict" ? changed
        : code === "write_not_submitted" ? t("操作未提交，请检查连接和会话状态。", "Action not submitted. Check the connection and conversation.")
        : code === "not_found" ? t("未找到匹配的会话。群星系统请从群星进度操作。", "No matching conversation. For workflows, use Workflow progress.") : "");
      if (reason) {
        changes.delete(tree_id);
        flash(reason);
      } else {
        // A read failure or missing row cannot settle a submitted ticket.
        const operationName = operation === "archive" ? t("归档", "Archive") : operation === "restore" ? t("恢复", "Restore")
          : pinning ? pinLabels[operation]
          : t("人工裁决", "Resolve turn") + " · " + operation;
        const text = element("p", [operationName, t("结果未知，请在其他端核实原请求，勿重复提交。", "Outcome unknown. Check the original request in another client before trying again."),
          workspace, tree_id, "#" + base_head_seq, problem?.request_id].filter(Boolean).join(" · "));
        text.setAttribute("role", "alert");
        const unlock = element("button", t("已核实原请求，解除锁定", "I verified the original request · Unlock"), "quiet");
        unlock.onclick = event => {
          if (event.detail > 1 || changes.get(tree_id) !== owner || session.connection.status !== "connected") return;
          changes.delete(tree_id);
          owner.remove();
          refresh(current, true);
          update();
        };
        owner.append(text, unlock);
        flashes.append(owner);
      }
      if (session.connection === connection) refresh(current, !!reason && code !== "write_not_submitted");
      update();
      return;
    }

    changes.delete(tree_id);
    if (session.connection === connection) {
      if (operation === "archive" || operation === "restore") {
        if (!session.archiveChanged(current, operation === "archive")) flash(changed);
        else if (operation === "archive") {
          flash(t("会话已归档，将长期保留。", "Conversation archived and kept indefinitely."), t("撤销", "Undo"), () => void undoArchive(current));
        } else {
          archived.retire(tree_id);
          flash(t("会话已恢复。", "Conversation restored."), t("打开会话", "Open conversation"), () => openRestored(current));
        }
      } else if (!pinning && session.selectedTree === tree_id && session.generation === current.generation) void session.openTree(tree_id);
      refresh(current, operation === "archive");
    }
    update();
  }

  function currentReceipt() {
    const id = session.selectedTree;
    const receipt = id && unresolvedEdit("rename:" + id);
    if (receipt && !receipts.has(id)) {
      receipts.set(id, { workspace: session.workspace, result: { kind: "verify", message: waitForReceipt + " · " + receipt } });
    }
    const owner = receipts.get(session.selectedTree);
    if (owner && (owner.workspace === session.workspace || session.root?.tree_id === session.selectedTree)) return owner.result;
  }

  function managementProblem(current: SessionTarget | string) {
    if (session.root?.archived_at) return archiveError("session_archived");
    if (typeof current === "string") return current;
    if (changes.has(current.tree_id)) return waitForReceipt;
    const receipt = currentReceipt();
    if (receipt?.kind === "pending") return receipt.message;
    if (receipt?.kind === "verify") return t("请先核实上次改名的结果。", "Verify the last rename result first.");
    if (receipt?.kind === "saved" && BigInt(current.base_head_seq) <= BigInt(receipt.base)) {
      return t("已改名，等待实时进度同步。", "Renamed. Waiting for live updates.");
    }
    return "";
  }

  function listedTitle({ workspace, tree_id, base_head_seq }: SessionTarget) {
    const entry = session.sessionsFor(workspace)?.items.get(tree_id);
    return entry && "title" in entry && entry.head_seq === base_head_seq ? entry.title : "";
  }

  function close() {
    target = undefined;
    rename?.pause(titleError(title.value) || t("改名草稿已保留。", "Rename draft retained."));
    rename = undefined;
    title.value = "";
    const row = inline;
    const focused = dialog.contains(document.activeElement);
    inline = undefined;
    dialog.close();
    if (row) {
      document.body.append(dialog);
      if (focused) row.focus({ preventScroll: true });
    }
  }

  function update() {
    const current = session.managementTarget();
    archived.sync();
    const host = archived.page.hidden ? document.body : archived.receipts;
    if (flashes.parentElement !== host) host.append(flashes);
    deletion.update();
    trigger.hidden = !session.selectedTree;
    if (target && (!matches(target, current) || session.root?.archived_at || (inline && !inline.isConnected))) {
      if (target.workspace === session.workspace && target.tree_id === session.selectedTree) {
        receipts.set(target.tree_id, {
          workspace: target.workspace, result: { kind: "notice", message: t("会话状态已变化，本次改名未提交。", "Conversation status changed. Rename not submitted.") },
        });
      }
      close();
    }
    if (review && !matches(review.target, current)) review = undefined;
    const receipt = currentReceipt();
    const waiting = receipt?.kind === "saved" && (!session.root || BigInt(session.root.head_seq) <= BigInt(receipt.base));
    const at = session.root?.archived_at;
    const readOnly = !!at || session.isArchived(session.selectedTree);
    const lost = session.unresolvedTree(session.selectedTree) && !session.loading;
    banner.hidden = !readOnly && !lost;
    banner.classList.toggle("archived", readOnly);
    document.querySelector<HTMLElement>("#compose-stage > .composer")!.inert = readOnly;
    restore.hidden = remove.hidden = !at || !session.canManage();
    restore.disabled = remove.disabled = typeof current === "string" || locked(session.selectedTree);
    resolve.hidden = !lost || readOnly || session.workflowTree || !session.canManage();
    resolve.disabled = resolve.hidden || !resolutionTarget(session.selectedTree) || locked(session.selectedTree);
    if (at) show(summary, t("归档 · 当前只读 · ", "Archive · Read-only · ") + retention(at));
    else if (readOnly) show(summary, t("归档 · 当前只读 · 正在同步…", "Archive · Read-only · Syncing…"));
    else if (lost) show(summary, session.workflowTree ? t("请在群星进度中裁决失租轮次。", "Resolve this lost turn in Workflow progress.")
      : resolve.hidden ? t("失租待核实。本次连接不支持人工裁决。", "Lost turn. This connection cannot resolve it.")
      : resolve.disabled ? t("失租待核实。请刷新会话列表并核实待处理回执。", "Lost turn. Refresh conversations and check pending receipts.")
      : t("失租待核实。群星系统请使用群星进度。", "Turn lease lost. For workflows, use Workflow progress."));
    if (resolution && !resolution.current()) {
      resolution = undefined;
      resolveDialog.close();
    }
    if (requested) {
      const { row, generation } = requested;
      const blocked = managementProblem(current);
      if (generation !== session.generation || row.value !== session.selectedTree || row !== document.activeElement) {
        requested = undefined;
        feedback.remove();
      } else if (typeof current !== "string" && !blocked) {
        requested = undefined;
        feedback.remove();
        edit(current, row);
      } else {
        show(feedback, blocked);
        if (!session.loading && !(session.subscribed && !session.caughtUp)) requested = undefined;
      }
    }
    notice.hidden = !receipt;
    if (!receipt) return;
    notice.dataset.kind = receipt.kind;
    let status = "";
    if (review?.state === "checked") {
      status = t(` 会话空闲，当前树头 #${review.target.base_head_seq}。`,
        ` Conversation idle. Current tree head #${review.target.base_head_seq}. `);
      status += listedTitle(review.target) ? t("请核对列表标题。", "Check the title in the list.") : t("列表无法核实标题，请在其他端确认。",
        "The list cannot verify the title. Check another client.");
    } else if (review?.state === "failed") status = t(" 核实未完成，请稍后重试。", " Verification incomplete. Try again later.");
    show(message, receipt.message + status);
    const checking = review?.state === "checking";
    action.title = receipt.kind === "verify" && typeof current === "string" ? current : "";
    action.setAttribute("aria-disabled", String(receipt.kind === "verify" && (checking || typeof current === "string")));
    show(action, receipt.kind === "pending" || waiting ? "" : receipt.kind !== "verify" ? t("关闭", "Close")
      : checking ? t("核实中…", "Checking…") : review?.state === "checked" ? t("已核实，恢复改名", "Verified, resume renaming") : t("核实会话", "Check conversation"));
  }

  function validate(pristine = false) {
    const error = titleError(title.value);
    discardTitle.hidden = !rename?.read();
    discardTitle.disabled = !!rename?.read()?.receipt;
    title.setAttribute("aria-invalid", String(!pristine && !!error));
    show(hint, (!pristine && error) || t("单行，最多 64 个 Unicode 码点、256 个 UTF-8 字节。",
      "One line, up to 64 Unicode code points and 256 UTF-8 bytes."));
    return error;
  }
  function requestRename(row: HTMLButtonElement, workspace: string) {
    if (!row.isConnected || inline || !session.canManage(workspace) || locked(row.value)
      || !session.sessionsFor(workspace)?.items.has(row.value)) return;
    // Management requires a verified, caught-up root, even for an indexed row.
    if (session.selectedTree !== row.value || session.directoryKey(workspace) !== session.directoryKey(session.workspace)) {
      openTree(row.value, { workspace, preserveSidebar: true });
    }
    if (session.selectedTree !== row.value || !row.isConnected || session.directoryKey(workspace) !== session.directoryKey(session.workspace)) return;
    row.focus({ preventScroll: true });
    requested = { row, generation: session.generation };
    row.after(feedback);
    row.addEventListener("blur", () => {
      requested = undefined;
      feedback.remove();
    }, { once: true });
    update();
  }
  async function quick(id: string, mode: keyof typeof pinLabels | "archive", workspace: string) {
    if (locked(id)) return flash(waitForReceipt);
    if (!session.canManage(workspace)) return flash(changed);
    if (session.unresolvedTree(id, workspace)) return resolveLost(id, workspace);
    const { connection, generation } = session;
    const sessions = session.sessionsFor(workspace);
    if (["running", "waiting"].includes(session.statusFor(id, workspace)?.state ?? "")) {
      return flash(mode === "archive" ? waitToArchive : t("请等待当前轮次结束。", "Wait for this turn to finish."));
    }
    let current: SessionActionTarget;
    let pinned: boolean;
    if (session.selectedTree === id) {
      const selected = selectedTarget();
      if (!selected || selected.archived || selected.workspaceKey !== session.directoryKey(workspace)) return flash(changed);
      current = selected;
      pinned = !!session.pinnedAt(id);
    } else {
      const entry = sessions?.items.get(id);
      if (!entry || !sessions || sessions.stale) return flash(changed);
      const live = () => session.connection === connection && session.generation === generation
        && session.sessionsFor(workspace)?.items.get(id) === entry && !sessions.stale;
      let head: Sequence;
      if ("head_seq" in entry && entry.state && entry.state !== "unknown") {
        head = entry.head_seq;
        pinned = !!entry.pinned_at;
      } else {
        // Recent roots lack a head. Read only on explicit action, without
        // changing selection or subscribing to the other conversation.
        try {
          const view = await root_view({ params: { workspace, tree_id: id } });
          if (!live()) return flash(changed);
          if (view.tree_id !== id || view.archived_at || "head_seq" in entry && view.head_seq !== entry.head_seq) {
            void session.loadDirectory(workspace);
            return flash(changed);
          }
          if (view.state === "running") return flash(mode === "archive" ? waitToArchive : t("请等待当前轮次结束。", "Wait for this turn to finish."));
          pinned = !!view.pinned_at;
          head = view.head_seq;
        } catch (error) {
          if (live() && (error as BridgeError)?.code === "run_unresolved") return resolveLost(id, workspace);
          return flash(changed);
        }
      }
      const target = session.actionTarget(workspace, { tree_id: id, head_seq: head }, live);
      if (!target) return flash(changed);
      current = target;
    }
    if (mode === "toggle_pin") mode = pinned ? "unpin" : "pin";
    else if (mode === "pin" && pinned || mode === "unpin" && !pinned) {
      void session.loadDirectory(workspace);
      return flash(changed);
    }
    await change(current, mode);
  }

  function actionsFor(id: string, workspace: string, row?: HTMLButtonElement) {
    const { connection, generation, selectedTree } = session;
    const key = session.directoryKey(workspace);
    const selected = id === selectedTree && key === session.directoryKey(session.workspace);
    const list = session.sessionsFor(workspace);
    const entry = list?.items.get(id);
    const pinned = !!session.pinnedAt(id, workspace);
    const pin = !selected && entry && "root_id" in entry ? "toggle_pin" : pinned ? "unpin" : "pin";
    const archived = selected && !!session.root?.archived_at;
    const lost = session.unresolvedTree(id, workspace);
    const busy = ["running", "waiting"].includes(session.statusFor(id, workspace)?.state ?? "");
    const writable = session.canManage(workspace);
    const held = locked(id);
    const target = selected ? session.managementTarget() : undefined;
    function sameEntry() {
      const latest = session.sessionsFor(workspace)?.items.get(id);
      if (!entry || !latest || entry.workspace !== latest.workspace || entry.tree_kind !== latest.tree_kind) return false;
      if ("root_id" in entry) return "root_id" in latest && entry.updated_at === latest.updated_at;
      return "tree_id" in latest && latest.head_seq === entry.head_seq && latest.state === entry.state
        && latest.title === entry.title && latest.archived_at === entry.archived_at;
    }
    const current = () => connection === session.connection && generation === session.generation
      && key === session.directoryKey(workspace) && selectedTree === session.selectedTree && !session.isRemoved(id)
      && writable === session.canManage(workspace) && held === locked(id)
      && (!row || row.isConnected && row.value === id && sameEntry())
      && (target === undefined || (typeof target === "string" ? session.managementTarget() === target : matches(target, session.managementTarget())))
      && !!session.pinnedAt(id, workspace) === pinned && session.unresolvedTree(id, workspace) === lost;
    const items: MenuItem[] = [];
    const blocked = inline ? t("请先完成侧栏中的改名。", "Finish renaming in the sidebar first.")
      : target !== undefined ? managementProblem(target) : locked(id) ? waitForReceipt
      : list?.stale ? changed : "";
    if (!archived && !lost && writable) {
      items.push({ label: t("重命名", "Rename"), ...(row && { shortcut: "F2" }),
        disabled: blocked || (busy ? t("请等待当前轮次结束。", "Wait for this turn to finish.") : ""),
        run() {
          if (row) requestRename(row, workspace);
          else if (target && typeof target !== "string" && matches(target, session.managementTarget()) && !locked(id)) edit(target);
        } });
      if (!busy) items.push({ label: pinLabels[pin], disabled: blocked, run: () => void quick(id, pin, workspace) });
    }
    if (selected && !shared.hidden) items.push({ label: shared.textContent!, run: () => shared.click(),
      disabled: shared.disabled ? t("请等待当前会话同步完成。", "Wait for this conversation to sync.") : "" });
    items.push({ label: copyLabel, run: () => void copyTree(id) });
    if (!archived && writable) items.push({ label: moveToTrash, run: () => void quick(id, "archive", workspace),
      disabled: busy ? waitToArchive : lost ? "" : blocked, separator: true });
    return { items, current };
  }
  bindContextMenu(trigger, () => actionsFor(session.selectedTree, session.workspace), trigger);

  // The caller owns the lifetime of its query and supplies the row currently
  // on screen. Never borrow the selected project's path or open a root to write.
  function workflowActions(row: WorkflowSessionSummary, visible: (writing: boolean) => boolean): {
    items: MenuItem[]; current(): boolean; open?: () => void; archive?: () => void;
  } {
    const { workspace, tree_id, status, worktree_state, workspace_key } = row;
    const { connection, generation } = session;
    const allowed = () => connection.status === "connected" && supportsWorkflowSessions(connection.negotiated);
    const live = (writing = false) => visible(writing) && session.connection === connection && session.generation === generation
      && allowed() && !session.isRemoved(tree_id) && session.knownDirectory(workspace, workspace_key);
    const items: MenuItem[] = [];
    if (!live()) return { items, current: () => false };
    const open = () => { if (live()) openTree(tree_id, { workspace }); };
    items.push({ label: t("查看消息", "View messages"), run: open },
      copyItem(t("复制标题", "Copy title"), row.title), { label: copyLabel, run: () => void copyTree(tree_id) });
    // Live progress can outrun the directory. Keep navigation available, but
    // never treat a progress update as a new base for a metadata write.
    if (!live(true)) return { items, current: () => live(), open };
    if (!session.rememberHead(row)) return { items: [], current: () => false };
    session.indexWorkspace(row);
    session.markWorkflowTree(tree_id);
    const target = session.actionTarget(workspace, row, () => live(true))!;
    const writable = worktree_state !== "cleaned" && target.current();
    const held = locked(tree_id);
    const current = () => live(true) && session.matchesHead(target) && held === locked(tree_id)
      && writable === (worktree_state !== "cleaned" && target.current());
    const blocked = held ? waitForReceipt : "";
    if (!writable) return { items, current, open };
    if (target.archived) {
      items.push({ label: t("恢复", "Restore"), disabled: blocked, run: () => void change(target, "restore") },
        { label: t("永久删除…", "Delete permanently…"), disabled: blocked, danger: true, separator: true,
          run: () => { if (current() && !locked(tree_id)) deletion.confirm(target, row.title); } });
      return { items, current, open };
    }
    if (status === "completed" || status === "terminated" || status === "between_turns" || status === "needs_decision") {
      const mode = row.pinned_at ? "unpin" : "pin";
      items.push({ label: pinLabels[mode], disabled: blocked, run: () => void change(target, mode) });
    }
    if (status !== "completed" && status !== "terminated") return { items, current, open };
    const archive = () => { if (current() && !locked(tree_id)) void change(target, "archive"); };
    items.push({ label: moveToTrash, disabled: blocked, separator: true, run: archive });
    return { items, current, open, ...(!held && { archive }) };
  }

  function bindRow(row: HTMLButtonElement, more: HTMLButtonElement, archive: HTMLButtonElement, pin: HTMLButtonElement, workspace: string) {
    bindContextMenu(row.parentElement!, () => ({ ...actionsFor(row.value, workspace, row), titleFrom: row }), more);
    row.onkeydown = event => {
      if (event.key !== "F2" || event.isComposing || event.keyCode === 229 || event.repeat) return;
      event.preventDefault();
      requestRename(row, workspace);
    };
    archive.onclick = event => {
      if (event.detail <= 1 && row.isConnected && !row.closest("[hidden]")) void quick(row.value, "archive", workspace);
    };
    pin.onclick = event => {
      if (event.detail > 1 || !row.isConnected || row.closest("[hidden]")) return;
      const entry = session.sessionsFor(workspace)?.items.get(row.value);
      const recent = entry && "root_id" in entry && session.selectedTree !== row.value;
      void quick(row.value, recent ? "toggle_pin" : pin.getAttribute("aria-pressed") === "true" ? "unpin" : "pin", workspace);
    };
  }
  restore.onclick = event => {
    const current = selectedTarget();
    if (event.detail <= 1 && current && session.root?.archived_at) void change(current, "restore");
  };
  remove.onclick = event => {
    const current = session.managementTarget();
    if (event.detail <= 1 && typeof current !== "string" && session.root?.archived_at && !locked(current.tree_id)) {
      deletion.confirm(current, listedTitle(current));
    }
  };
  async function copyTree(id: string) {
    const { generation, connection } = session;
    try {
      await navigator.clipboard.writeText(id);
      flash(t("已复制树 ID。", "Tree ID copied."));
    } catch {
      if (generation !== session.generation || connection !== session.connection) return;
      const box = element("dialog", "", "session-dialog session-copy");
      box.setAttribute("aria-label", copyLabel);
      const value = element("input");
      value.value = id;
      value.readOnly = true;
      value.setAttribute("aria-label", t("树 ID", "Tree ID"));
      value.onfocus = () => value.select();
      const done = element("button", t("关闭", "Close"));
      done.onclick = () => box.close();
      box.append(element("h2", t("按 Ctrl+C 复制树 ID", "Press Ctrl+C to copy the tree ID")), value, done);
      box.onclose = () => box.remove();
      document.body.append(box);
      box.showModal();
      value.select();
    }
  }
  function edit(current: SessionTarget, row?: HTMLButtonElement) {
    rename = titleEdit(current);
    const prior = rename.read();
    if (prior?.receipt) {
      receipts.set(current.tree_id, { workspace: current.workspace,
        result: { kind: "verify", message: prior.reason + " · " + prior.receipt.request_id } });
      return update();
    }
    target = current;
    title.value = prior?.raw.title ?? listedTitle(current);
    identity.textContent = t(`${current.workspace}\n树 ID ${current.tree_id} · 基准 #${current.base_head_seq}`,
      `${current.workspace}\nTree ID ${current.tree_id} · Base #${current.base_head_seq}`);
    const error = validate(!prior);
    if (prior && prior.base !== current.base_head_seq) {
      show(hint, t("树头已改变，请对照当前标题后放弃旧稿，再重新输入。", "The head changed. Compare the title, discard the stale draft, then edit again.") + " " + listedTitle(current));
    } else if (prior && !error) show(hint, prior.reason);
    if (row) {
      inline = row;
      row.parentElement!.append(dialog);
      dialog.show();
    } else dialog.showModal();
    title.select();
  }
  dialog.onkeydown = event => {
    if (!inline || event.key !== "Escape" || event.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    event.stopPropagation();
    if (!event.repeat) {
      close();
      update();
    }
  };
  function titleEdit(current: SessionTarget) {
    return openEdit<{ title: string }>({ workspace: current.workspace, scope: "project", kind: "rename", id: current.tree_id,
      persistent: current.connection.negotiated.mode === "persistent", resource: "rename:" + current.tree_id,
      location: [t("会话标题", "Conversation title"), current.workspace, current.tree_id].join(" · ") }, current.base_head_seq);
  }
  title.oninput = event => {
    if (!target || !rename) return;
    const value = title.value, confirmed = target;
    const raw = { title: value };
    const error = titleError(value);
    if (!error && value === listedTitle(target) && !rename.read()?.receipt) rename.discard();
    else rename.change(raw, sensitiveText(value) ? undefined : raw, {
      reason: error, ...(!error && !(event as InputEvent)?.isComposing && { run: async (ctx: EditContext) => {
        if (confirmed !== target || title.value !== value || ctx.base !== confirmed.base_head_seq) return ctx.fail(changed);
        await renameTitle(ctx);
      } }),
    });
    validate();
    if (!error && rename?.read()) show(hint, rename.read()!.reason);
  };
  title.addEventListener("compositionend", event => title.oninput?.(event));
  title.onblur = event => {
    if (target && event.relatedTarget !== discardTitle && event.relatedTarget !== cancel) rename?.flush();
  };
  discardTitle.onclick = () => { if (rename?.discard()) { close(); update(); } };
  title.onkeydown = (event) => {
    if (event.key !== "Enter" || event.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    if (!event.repeat) rename?.flush();
  };
  cancel.onclick = () => { close(); update(); };
  dialog.oncancel = (event) => {
    event.preventDefault();
    close();
  };
  async function renameTitle(ctx: EditContext) {
    if (!dialog.open || !target || session.root?.archived_at || changes.has(target.tree_id) || !matches(target, session.managementTarget())) return;
    validate();
    if (titleError(title.value)) return;
    const confirmed = target;
    const { connection, generation, workspace, tree_id, base_head_seq } = confirmed;
    const params = { workspace, tree_id, base_head_seq, title: title.value };
    const owner: SessionWrite = { workspace, result: { kind: "pending", message: t("正在等待改名回执…", "Waiting for rename receipt…") } };
    receipts.set(tree_id, owner);
    rename = undefined;
    close();
    update();
    try {
      await rename_root({
        params, ack: connection.negotiated, remember: ctx.remember,
        current: () => ctx.current() && receipts.get(tree_id) === owner && matches(confirmed, session.managementTarget()),
      });
    } catch (error) {
      owner.result = failure(error);
      const code = (error as BridgeError | null)?.code;
      if (code === "run_unresolved" || !code || code === "storage_error" || code === "protocol_error") ctx.unknown(owner.result.message);
      else ctx.fail(owner.result.message);
      if (session.connection === connection && (code === "head_conflict" || code === "run_busy" || archiveError(code))) {
        refresh(confirmed, true);
      }
      update();
      return;
    }
    const verified = await root_view({ params: { workspace, tree_id } }).catch(() => undefined);
    if (!verified || verified.tree_id !== tree_id || BigInt(verified.head_seq) <= BigInt(base_head_seq)) {
      owner.result = failure({ code: "run_unresolved" });
      ctx.unknown(owner.result.message);
      update();
      return;
    }
    ctx.applied(verified.head_seq);
    owner.result = { kind: "saved", base: base_head_seq, message: t("会话已改名。", "Conversation renamed.") };
    update();
    if (session.connection.status === "connected"
      && session.connection.negotiated.instance_id === connection.negotiated.instance_id) {
      if (workspace !== session.workspace && session.root?.tree_id !== tree_id) {
        refresh(confirmed);
      } else if (session.hasIndex || session.hasRecent) {
        // If the event arrived first, it already started the refresh for this view.
        if (generation !== session.generation || session.root?.head_seq === base_head_seq) session.refreshRoots();
      } else if (generation === session.generation) {
        // With no list at all, re-read the head without resetting history or advancing the stream.
        const view = await root_view({ params: { workspace, tree_id } }).catch(() => null);
        if (generation !== session.generation || connection !== session.connection || receipts.get(tree_id) !== owner) return;
        owner.result.message += view?.tree_id === tree_id && BigInt(view.head_seq) > BigInt(base_head_seq)
          ? t("当前连接不提供标题列表。", "This connection does not list titles.") : t("未能核实新树头，请重新打开会话。", "Could not verify the new tree head. Reopen the conversation.");
        update();
      }
    }
  };

  action.onkeydown = (event) => {
    if (event.key === "Enter" && event.repeat) event.preventDefault();
  };
  action.onclick = async (event) => {
    const receipt = currentReceipt();
    if (!receipt || action.hidden || review?.state === "checking" || event.detail > 1) return;
    const current = session.managementTarget();
    if (receipt.kind !== "verify" || (review?.state === "checked" && matches(review.target, current))) {
      review = undefined;
      receipts.delete(session.selectedTree);
      update();
      trigger.focus({ preventScroll: true });
      return;
    }
    if (typeof current === "string") return;
    review = { target: current, state: "checking" };
    update();
    const { workspace, tree_id } = current;
    const handle = titleEdit(current);
    const prior = handle.read();
    if (prior?.receipt) {
      const key = prior.receipt;
      handle.verify(async ctx => {
        try {
          const result = await editReceipt(key);
          if (result?.error) ctx.fail(failure({ code: result.error }).message);
          else if (result?.renamed) {
            const view = await root_view({ params: { workspace, tree_id } });
            if (view.tree_id === tree_id && BigInt(view.head_seq) > BigInt(prior.base)) ctx.applied(view.head_seq);
          }
        } finally {
          if (review?.target === current) review.state = handle.read()?.receipt ? "failed" : "checked";
          update();
        }
      });
      return;
    }
    void session.loadProjects();
    try {
      const [view] = await Promise.all([root_view({ params: { workspace, tree_id } }), session.loadSessions()]);
      if (review?.target !== current || !matches(current, session.managementTarget())) return;
      review.state = view.tree_id === tree_id && view.head_seq === current.base_head_seq && view.state !== "running"
        ? "checked" : "failed";
    } catch {
      // Keep the original request ID. A failed read cannot settle a write.
      if (review?.target !== current) return;
      review.state = "failed";
    }
    update();
  };
  function addSharedContext(button: HTMLButtonElement) {
    shared = button;
  }
  function updateBlockers() {
    const blockers = deletion.updateBlockers();
    for (const [tree, row] of changes) blockers.push({ location: tree, target: { kind: "archive", row: () => row },
      reason: t("请等待会话操作回执或核实原请求后解锁。", "Wait for the conversation action or verify the original request before unlocking.") });
    return blockers;
  }
  return Object.assign(update, { archived, addSharedContext, bindRow, workflowActions, updateBlockers,
    focusLost() { if (!banner.hidden && !resolve.hidden) summary.focus({ preventScroll: true }); },
    onWorkflowRefresh(callback: (target: RootViewParams) => void) { workflowRefresh = callback; } });
}
