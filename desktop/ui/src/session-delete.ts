import { t } from "./i18n";
import { delete_root, get_command_receipt, root_view } from "./bridge";
import { archiveError, matches, type SessionTarget, type ThreadSession } from "./session";
import { element } from "./turn";
import type { BridgeError, ConnectionState, DeleteRootParams, GetCommandReceiptParams, Sequence } from "./types";

interface Receipt {
  params: DeleteRootParams;
  workspaceKey: string;
  query?: GetCommandReceiptParams;
  paths: Set<string>;
  state: "pending" | "verify" | "incomplete" | "done";
  message: string;
  cleanupNotSubmitted?: boolean;
  row: HTMLElement;
  text: HTMLElement;
  action: HTMLButtonElement;
}

function failure(error: unknown, cleanup: boolean) {
  const problem = error as BridgeError | null;
  const id = problem?.request_id;
  const request = typeof id === "string" && /^[A-Za-z0-9_.:-]{1,64}$/.test(id) ? t(` 请求 ID ${id}`, ` Request ID ${id}`) : "";
  if (problem?.code === "delete_incomplete") return t("会话已移出，清理未完成。", "Conversation removed. Cleanup incomplete.") + request;
  if (cleanup) return t("会话已移出，继续清理的结果未知。请先在其他端核实。",
    "Conversation removed. Further cleanup result unknown. Verify in another client first.") + request;
  if (problem?.code === "run_busy") return t("会话忙碌，未删除。请等待轮次结束后核实。",
    "Conversation busy. Nothing was deleted. Check again after the turn ends.") + request;
  if (problem?.code === "head_conflict") return t("会话已有变更，未删除。请重新核实。", "Conversation changed. Nothing was deleted. Check again.") + request;
  if (problem?.code === "not_found") return t("未找到会话，无法确认删除结果。请先核实。",
    "Conversation not found. Could not confirm deletion. Verify first.") + request;
  return t("删除结果未知，核实前勿重复提交。", "Deletion result unknown. Verify before trying again.") + request;
}

type DeleteTarget = SessionTarget & { current?(): boolean };

export function createSessionDelete(session: ThreadSession, notice: (params: DeleteRootParams, message?: string) => void,
  archive: { page: HTMLElement; receipts: HTMLElement }, refresh: (params: DeleteRootParams) => void) {
  const dialog = element("dialog", "", "session-dialog session-delete");
  const heading = element("h2");
  heading.id = "delete-heading";
  dialog.setAttribute("aria-labelledby", heading.id);
  const identity = element("dl", "", "fields");
  const scope = element("p", t("永久删除整棵会话树（含所有轮次和子任务）、归档输入、私有媒体副本和独占的 Native 会话，并清除此树在本窗口的草稿和本机保存的文字草稿。",
    "Permanently deletes the entire conversation tree, including every turn and subtask, archived input, private media copies and dedicated Native sessions. Also clears this tree’s drafts in this window and its locally saved text drafts."));
  const keep = element("p", t("保留已导出的文件、官方后端会话、worktree 工作副本及 Git 登记。",
    "Exported files, official driver sessions, worktree copies and Git registrations are kept."));
  const acknowledge = element("input");
  acknowledge.type = "checkbox";
  const warning = element("span");
  const label = element("label");
  label.append(acknowledge, warning);
  const cancel = element("button", t("取消", "Cancel"));
  cancel.autofocus = true;
  const submit = element("button", "", "danger");
  const buttons = element("div", "", "line");
  buttons.append(cancel, submit);
  dialog.append(heading, identity, scope, keep, label, buttons);
  document.body.append(dialog);

  // A removed tree has no row to reopen. Keep its cleanup receipt outside
  // the selected view, with the original parameters but no reusable ticket.
  const receipts = new Map<string, Receipt>();
  let target: DeleteTarget | undefined;
  let review: {
    receipt: Receipt; connection: ConnectionState; generation: number; head: Sequence | undefined;
    state: "checking" | "checked" | "failed"; hint: string;
  } | undefined;

  function valid(current: DeleteTarget, pending?: Receipt) {
    if (!current.archived) return false;
    if (!session.isRemoved(current.tree_id)) {
      if (!session.currentTarget(current) || !pending && session.deletingTree(current.tree_id)) return false;
      if (current.current) return current.current();
      return !!session.root?.archived_at && matches(current, session.managementTarget(pending?.params.tree_id));
    }
    const receipt = receipts.get(current.tree_id);
    // Only the exact original delete receipt can continue cleanup, including
    // after a worktree was cleaned up and acquired a history-only index key.
    if (!receipt || current.workspaceKey !== receipt.workspaceKey) return false;
    return current.connection === session.connection && current.generation === session.generation
      && current.connection.negotiated.capabilities.includes("core")
      && (pending ? receipt === pending : receipt.state === "incomplete" || receipt.state === "verify")
      && (!archive.page.hidden || !session.selectedTree && receipt.paths.has(session.workspace))
      && receipt.params.workspace === current.workspace
      && receipt.params.base_head_seq === current.base_head_seq;
  }

  function close() {
    target = undefined;
    identity.replaceChildren();
    dialog.close();
  }

  function confirm(current: DeleteTarget, title = "") {
    if (target || !valid(current)) return;
    target = current;
    const { workspace, tree_id, base_head_seq } = current;
    const cleanup = session.isRemoved(tree_id);
    heading.textContent = cleanup ? t("继续清理已移出的会话？", "Continue cleaning up the removed conversation?") : t("永久删除此会话？", "Permanently delete this conversation?");
    identity.replaceChildren(element("dt", t("项目", "Project")), element("dd", workspace));
    if (title) identity.append(element("dt", t("会话", "Conversation")), element("dd", title));
    identity.append(element("dt", t("树 ID", "Tree ID")), element("dd", tree_id),
      element("dt", t("基准树头", "Base tree head")), element("dd", "#" + base_head_seq));
    const previous = receipts.get(tree_id);
    label.hidden = !cleanup && previous?.state !== "verify";
    if (previous) identity.append(element("dt", t("上次结果", "Last result")), element("dd", previous.message));
    warning.textContent = previous?.state === "verify" ? t("我已在其他端核实仍需清理，了解此操作不可撤销。",
      "I verified in another client that cleanup is still needed and understand this cannot be undone.")
      : t("我已核对项目和会话，了解此操作不可撤销。", "I checked the project and conversation and understand this cannot be undone.");
    acknowledge.checked = false;
    submit.textContent = cleanup ? t("确认继续清理", "Confirm cleanup") : t("确认永久删除", "Delete permanently");
    submit.disabled = !label.hidden;
    dialog.showModal();
    dialog.scrollTop = 0;
  }

  function update() {
    const { connection, generation, selectedTree, root, workspace } = session;
    if (target && !valid(target)) close();
    if (review && (review.connection !== connection || review.generation !== generation
      || review.head !== (review.receipt.params.tree_id === root?.tree_id ? root.head_seq : undefined))) review = undefined;
    for (const receipt of receipts.values()) {
      const { params, row, action, text, state, message } = receipt;
      const cleanup = session.isRemoved(params.tree_id);
      if (root?.tree_id === params.tree_id) receipt.paths.add(workspace);
      // The last tree may already have disappeared from the project index.
      // Keep outstanding cleanup and verification reachable across filters.
      const settings = !archive.page.hidden;
      if (settings && row.parentElement !== archive.receipts) archive.receipts.append(row);
      else if (!settings && row.parentElement === archive.receipts) document.getElementById("notice")!.after(row);
      row.hidden = !settings && (!receipt.paths.has(workspace) || (!!selectedTree && selectedTree !== params.tree_id));
      if (row.hidden) {
        if (state === "done") {
          row.remove();
          receipts.delete(params.tree_id);
        }
        continue;
      }
      const check = review?.receipt === receipt ? review : undefined;
      const attempt = receipt.cleanupNotSubmitted ? t("本次继续清理未提交。", "Further cleanup was not submitted. ") : "";
      const status = (settings ? params.workspace + " · " : "") + t(`${attempt}${message} 树 ID ${params.tree_id} · 基准 #${params.base_head_seq}${check?.hint ?? ""}`,
        `${attempt}${message} Tree ID ${params.tree_id} · Base #${params.base_head_seq}${check?.hint ?? ""}`);
      if (text.textContent !== status) text.textContent = status;
      row.dataset.kind = state === "done" ? "saved" : state;
      action.hidden = state === "pending";
      action.disabled = state !== "done" && !session.supports("core");
      action.title = action.disabled ? t("请先连接支持此操作的本机 Core。", "Connect to a local Core that supports this action first.") : "";
      action.setAttribute("aria-disabled", String(action.disabled || check?.state === "checking"));
      const caption = state === "done" ? t("关闭", "Close")
        : receipt.query ? check?.state === "checking" ? t("核实中…", "Checking…") : t("核实原回执", "Check original receipt")
        : cleanup ? (state === "verify" ? t("核实清理…", "Verify cleanup…") : t("继续清理…", "Continue cleanup…"))
        : check?.state === "checked" ? t("已核实，恢复操作", "Verified, resume actions") : check?.state === "checking" ? t("核实中…", "Checking…") : t("核实会话", "Check conversation");
      action.className = cleanup && state !== "done" ? "danger-outline" : "quiet";
      if (action.textContent !== caption) action.textContent = caption;
    }
  }

  function addReceipt(params: DeleteRootParams, workspaceKey: string) {
    const row = element("div", "", "session-receipt");
    const text = element("p");
    text.tabIndex = 0;
    text.setAttribute("role", "status");
    const action = element("button", "", "quiet");
    const receipt: Receipt = {
      params, workspaceKey, paths: new Set([params.workspace]), state: "pending", message: "", row, text, action,
    };
    receipts.set(params.tree_id, receipt);
    row.append(text, action);
    document.getElementById("notice")!.after(row);
    action.onkeydown = (event) => {
      if (event.key === "Enter" && event.repeat) event.preventDefault();
    };
    action.onclick = (event) => {
      if (event.detail > 1 || action.disabled || row.hidden || receipt.state === "pending" || receipts.get(params.tree_id) !== receipt) return;
      if (receipt.state === "done" || (review?.receipt === receipt && review.state === "checked")) {
        receipts.delete(params.tree_id);
        row.remove();
        if (review?.receipt === receipt) review = undefined;
        if (receipt.state !== "done") session.blockForDelete(params.tree_id, false);
        document.getElementById(archive.page.hidden ? "draft" : "archive-project")!.focus();
        return;
      }
      if (session.connection.status !== "connected") return;
      if (review?.receipt === receipt && review.state === "checking") return;
      if (session.isRemoved(params.tree_id) && !receipt.query) {
        confirm({ ...params, connection: session.connection, generation: session.generation, workspaceKey, archived: true });
      } else void verify(receipt);
    };
    return receipt;
  }

  function retire(receipt: Receipt) {
    const selected = session.selectedTree === receipt.params.tree_id;
    if (!session.isRemoved(receipt.params.tree_id)) session.removeTree(receipt.params);
    refresh(receipt.params);
    if (selected && (document.activeElement === document.body || document.activeElement?.matches(".session-trigger"))) {
      document.getElementById("draft")!.focus();
    }
  }

  async function verify(receipt: Receipt) {
    const { connection, generation, root } = session;
    const { workspace, tree_id, base_head_seq } = receipt.params;
    review = { receipt, connection, generation, head: root?.tree_id === tree_id ? root.head_seq : undefined, state: "checking", hint: "" };
    const check = review;
    update();
    try {
      // A still-readable tree doesn't settle an in-flight delete. First ask
      // for the original ticket; never reserve a second one to verify it.
      if (receipt.query) {
        const params = receipt.query;
        const { command_receipt: result } = await get_command_receipt({ params });
        if (review !== check || session.connection !== connection || receipt.query !== params) return;
        if (result.state !== "done" || !result.reply) throw new Error();
        const reply = JSON.parse(result.reply);
        if (reply.request_id !== params.request_id) throw new Error();
        if (reply.kind === "result" && reply.value && typeof reply.value === "object"
            && !Array.isArray(reply.value) && !Object.keys(reply.value).length
          || reply.kind === "error" && reply.code === "delete_incomplete") {
          delete receipt.query;
          review = undefined;
          receipt.state = reply.kind === "result" ? "done" : "incomplete";
          receipt.message = receipt.state === "done" ? t("会话已永久删除。", "Conversation permanently deleted.") : failure(reply, false);
          retire(receipt);
          return update();
        }
        if (reply.kind !== "error" || typeof reply.code !== "string") throw new Error();
        delete receipt.query;
        if (session.isRemoved(tree_id)) {
          review = undefined;
          return update();
        }
      }
      session.refreshRoots(workspace);
      const view = await root_view({ params: { workspace, tree_id } });
      if (review !== check || session.connection !== connection) return;
      const verified = view.tree_id === tree_id && view.state !== "running" && BigInt(view.head_seq) >= BigInt(base_head_seq)
        && (session.selectedTree !== tree_id || (session.caughtUp && view.head_seq === session.root?.head_seq));
      check.state = verified ? "checked" : "failed";
      check.hint = verified ? t(` 会话仍在，当前空闲，树头 #${view.head_seq}。恢复操作不会重发。`,
        ` Conversation still present and idle. Tree head #${view.head_seq}. Resuming will not resubmit the request.`)
        : t(" 请等待同步或重新打开会话后核实。", " Wait for sync or reopen the conversation to check.");
    } catch {
      if (review !== check) return;
      check.state = "failed";
      check.hint = t(" 无法核实，请在其他端确认。列表缺项不能证明删除成功。",
        " Could not verify. Check another client. Absence from the list does not prove deletion.");
    }
    update();
  }

  cancel.onclick = close;
  dialog.oncancel = (event) => {
    event.preventDefault();
    close();
  };
  acknowledge.onchange = () => { submit.disabled = !acknowledge.checked; };
  submit.onkeydown = (event) => {
    if (event.key === "Enter" && (event.repeat || event.ctrlKey || event.isComposing)) event.preventDefault();
  };
  submit.onclick = async (event) => {
    if (event.detail > 1 || !target || !dialog.open || !valid(target)) return;
    if ((session.isRemoved(target.tree_id) || receipts.get(target.tree_id)?.state === "verify") && !acknowledge.checked) return;
    const confirmed = target;
    const { workspace, tree_id, base_head_seq } = confirmed;
    const cleanup = session.isRemoved(tree_id);
    const receipt = receipts.get(tree_id) ?? addReceipt({ workspace, tree_id, base_head_seq }, confirmed.workspaceKey);
    const { state, message } = receipt;
    receipt.cleanupNotSubmitted = false;
    receipt.state = "pending";
    receipt.message = cleanup ? t("正在继续清理…", "Continuing cleanup…") : t("正在等待删除回执…", "Waiting for deletion receipt…");
    close();
    if (cleanup) update();
    else {
      notice(receipt.params);
      session.blockForDelete(tree_id, true);
    }
    try {
      await delete_root({
        params: receipt.params, ack: confirmed.connection.negotiated,
        current: () => receipts.get(tree_id) === receipt && receipt.state === "pending" && valid(confirmed, receipt),
      });
      receipt.state = "done";
      receipt.message = t("会话已永久删除。", "Conversation permanently deleted.");
    } catch (error) {
      const code = (error as BridgeError | null)?.code;
      if (code === "write_not_submitted" || !cleanup && (code === "not_archived" || code === "head_conflict"
        || code === "run_busy" || code === "worktree_cleaned")) {
        if (cleanup) {
          // Keep the previous receipt, including any unresolved request ID.
          receipt.state = state;
          receipt.message = message;
          receipt.cleanupNotSubmitted = true;
          update();
        } else {
          receipts.delete(tree_id);
          receipt.row.remove();
          notice(receipt.params, code === "write_not_submitted" ? t("本次删除未提交，请核对连接和当前会话后重新确认。",
            "Deletion not submitted. Check the connection and current conversation before confirming again.")
            : archiveError(code) || failure(error, false));
          session.blockForDelete(tree_id, false);
          if (code !== "write_not_submitted") refresh(receipt.params);
        }
        return;
      }
      receipt.message = failure(error, cleanup);
      receipt.state = code === "delete_incomplete" ? "incomplete" : "verify";
      const request_id = (error as BridgeError | null)?.request_id;
      if (receipt.state === "verify" && request_id && /^[A-Za-z0-9_.:-]{1,64}$/.test(request_id)) {
        receipt.query = { method: "delete_root", request_id, origin_instance: confirmed.connection.negotiated.instance_id };
      }
    }
    if (!cleanup && receipt.state !== "verify") retire(receipt);
    if (receipt.row.hidden) {
      const details = receipt.state === "done" ? "" : t(" · 设置 → 归档可核实原回执。", " · Check the receipt in Settings → Archive.");
      notice(receipt.params, [workspace, tree_id, receipt.message + details].join(" · "));
    }
    update();
  };
  function updateBlockers() {
    return [...receipts.values()].filter(r => r.state === "pending" || r.state === "verify").map(({ params, text }) => ({
      location: params.workspace + " · " + params.tree_id,
      target: { kind: "archive" as const, row: () => text },
      reason: t("请等待删除回执或在设置的归档页核实。", "Wait for the deletion receipt or verify it under Archive in Settings."),
    }));
  }
  return { update, confirm, updateBlockers, confirming: (id: string) => target?.tree_id === id };
}
