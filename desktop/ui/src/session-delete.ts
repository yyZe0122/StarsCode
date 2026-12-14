import { delete_root, root_view } from "./bridge";
import { matches, type SessionTarget, type ThreadSession } from "./session";
import { element } from "./turn";
import type { BridgeError, ConnectionState, DeleteRootParams, Sequence } from "./types";

interface Receipt {
  params: DeleteRootParams;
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
  const request = typeof id === "string" && /^[A-Za-z0-9_.:-]{1,64}$/.test(id) ? ` 请求 ID ${id}` : "";
  if (problem?.code === "delete_incomplete") return "会话已移出，清理未完成。" + request;
  if (cleanup) return "会话已移出，继续清理的结果未知。请先在其他端核实。" + request;
  if (problem?.code === "run_busy") return "会话忙碌，未删除。请等待轮次结束后核实。" + request;
  if (problem?.code === "head_conflict") return "会话已有变更，未删除。请重新核实。" + request;
  if (problem?.code === "not_found") return "未找到会话，无法确认删除结果。请先核实。" + request;
  return "删除结果未知，核实前勿重复提交。" + request;
}

export function createSessionDelete(session: ThreadSession, notice: (params: DeleteRootParams, message?: string) => void) {
  const dialog = element("dialog", "", "session-dialog session-delete");
  const heading = element("h2");
  heading.id = "delete-heading";
  dialog.setAttribute("aria-labelledby", heading.id);
  const identity = element("dl", "", "fields");
  const scope = element("p", "永久删除整棵会话树（含所有轮次和子任务）、归档输入、私有媒体副本和独占的 Native 会话，并清除此树在本窗口的草稿。");
  const keep = element("p", "保留已导出的文件、官方后端会话、worktree 工作副本及 Git 登记。");
  const acknowledge = element("input");
  acknowledge.type = "checkbox";
  const warning = element("span");
  const label = element("label");
  label.append(acknowledge, warning);
  const cancel = element("button", "取消");
  cancel.autofocus = true;
  const submit = element("button", "", "danger");
  const buttons = element("div", "", "line");
  buttons.append(cancel, submit);
  dialog.append(heading, identity, scope, keep, label, buttons);
  document.body.append(dialog);

  // A removed tree has no row to reopen. Keep its cleanup receipt outside
  // the selected view, with the original parameters but no reusable ticket.
  const receipts = new Map<string, Receipt>();
  let target: SessionTarget | undefined;
  let review: {
    receipt: Receipt; connection: ConnectionState; generation: number; head: Sequence | undefined;
    state: "checking" | "checked" | "failed"; hint: string;
  } | undefined;

  function valid(current: SessionTarget, pending?: Receipt) {
    if (!session.isRemoved(current.tree_id)) return matches(current, session.managementTarget(pending?.params.tree_id));
    const receipt = receipts.get(current.tree_id);
    if (!receipt) return false;
    return current.connection === session.connection && current.generation === session.generation
      && current.connection.negotiated.capabilities.includes("session_manage") && !session.selectedTree
      && (pending ? receipt === pending : receipt.state === "incomplete" || receipt.state === "verify")
      && receipt.paths.has(session.workspace) && receipt.params.workspace === current.workspace
      && receipt.params.base_head_seq === current.base_head_seq;
  }

  function close() {
    target = undefined;
    identity.replaceChildren();
    dialog.close();
  }

  function confirm(current: SessionTarget, title = "") {
    if (target || !valid(current)) return;
    target = current;
    const { workspace, tree_id, base_head_seq } = current;
    const cleanup = session.isRemoved(tree_id);
    heading.textContent = cleanup ? "继续清理已移出的会话？" : "永久删除此会话？";
    identity.replaceChildren(element("dt", "项目"), element("dd", workspace));
    if (title) identity.append(element("dt", "会话"), element("dd", title));
    identity.append(element("dt", "树 ID"), element("dd", tree_id),
      element("dt", "基准树头"), element("dd", "#" + base_head_seq));
    const previous = receipts.get(tree_id);
    if (previous) identity.append(element("dt", "上次结果"), element("dd", previous.message));
    warning.textContent = previous?.state === "verify" ? "我已在其他端核实仍需清理，了解此操作不可撤销。"
      : "我已核对项目和会话，了解此操作不可撤销。";
    acknowledge.checked = false;
    submit.textContent = cleanup ? "确认继续清理" : "确认永久删除";
    submit.disabled = true;
    dialog.showModal();
    dialog.scrollTop = 0;
  }

  function update() {
    const { connection, generation, selectedTree, root, workspace } = session;
    if (target && !valid(target)) close();
    if (review && (review.connection !== connection || review.generation !== generation
      || review.head !== root?.head_seq)) review = undefined;
    for (const receipt of receipts.values()) {
      const { params, row, action, text, state, message } = receipt;
      const cleanup = session.isRemoved(params.tree_id);
      if (root?.tree_id === params.tree_id) receipt.paths.add(workspace);
      row.hidden = !receipt.paths.has(workspace) || (!!selectedTree && selectedTree !== params.tree_id);
      if (row.hidden) {
        if (state === "done") {
          row.remove();
          receipts.delete(params.tree_id);
        }
        continue;
      }
      const check = review?.receipt === receipt ? review : undefined;
      const attempt = receipt.cleanupNotSubmitted ? "本次继续清理未提交。" : "";
      const status = `${attempt}${message} 树 ID ${params.tree_id} · 基准 #${params.base_head_seq}${check?.hint ?? ""}`;
      if (text.textContent !== status) text.textContent = status;
      row.dataset.kind = state === "done" ? "saved" : state;
      action.hidden = state === "pending";
      action.disabled = state !== "done" && (connection.status !== "connected"
        || (cleanup && !connection.negotiated.capabilities.includes("session_manage")));
      action.title = action.disabled ? "请先连接支持此操作的本机 Core。" : "";
      action.setAttribute("aria-disabled", String(action.disabled || check?.state === "checking"));
      const caption = state === "done" ? "关闭"
        : cleanup ? (state === "verify" ? "核实清理…" : "继续清理…")
        : check?.state === "checked" ? "已核实，恢复操作" : check?.state === "checking" ? "核实中…" : "核实会话";
      if (action.textContent !== caption) action.textContent = caption;
    }
  }

  function addReceipt(params: DeleteRootParams) {
    const row = element("div", "", "session-receipt");
    const text = element("p");
    text.tabIndex = 0;
    text.setAttribute("role", "status");
    const action = element("button", "", "quiet");
    const receipt: Receipt = {
      params, paths: new Set([params.workspace]), state: "pending", message: "", row, text, action,
    };
    receipts.set(params.tree_id, receipt);
    row.append(text, action);
    document.getElementById("notice")!.after(row);
    action.onkeydown = (event) => {
      if (event.key === "Enter" && event.repeat) event.preventDefault();
    };
    action.onclick = (event) => {
      if (event.detail > 1 || action.disabled || row.hidden || receipt.state === "pending") return;
      if (receipt.state === "done" || (review?.receipt === receipt && review.state === "checked")) {
        receipts.delete(params.tree_id);
        row.remove();
        if (review?.receipt === receipt) review = undefined;
        if (receipt.state !== "done") session.blockForDelete(params.tree_id, false);
        document.getElementById("draft")!.focus();
        return;
      }
      if (session.connection.status !== "connected") return;
      if (session.isRemoved(params.tree_id)) {
        confirm({ ...params, connection: session.connection, generation: session.generation });
      } else if (review?.receipt !== receipt || review.state !== "checking") void verify(receipt);
    };
    return receipt;
  }

  async function verify(receipt: Receipt) {
    const { connection, generation, root } = session;
    const { workspace, tree_id, base_head_seq } = receipt.params;
    review = { receipt, connection, generation, head: root?.head_seq, state: "checking", hint: "" };
    const check = review;
    update();
    session.refreshRoots();
    try {
      const view = await root_view({ params: { workspace, tree_id } });
      if (review !== check) return;
      const verified = view.tree_id === tree_id && view.state !== "running" && BigInt(view.head_seq) >= BigInt(base_head_seq)
        && (!session.selectedTree || (session.caughtUp && view.head_seq === session.root?.head_seq));
      check.state = verified ? "checked" : "failed";
      check.hint = verified ? ` 会话仍在，当前空闲，树头 #${view.head_seq}。恢复操作不会重发。`
        : " 请等待同步或重新打开会话后核实。";
    } catch {
      if (review !== check) return;
      check.state = "failed";
      check.hint = " 无法核实，请在其他端确认。列表缺项不能证明删除成功。";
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
    if (event.detail > 1 || !target || !dialog.open || !acknowledge.checked || !valid(target)) return;
    const confirmed = target;
    const { workspace, tree_id, base_head_seq } = confirmed;
    const cleanup = session.isRemoved(tree_id);
    const receipt = receipts.get(tree_id) ?? addReceipt({ workspace, tree_id, base_head_seq });
    const { state, message } = receipt;
    receipt.cleanupNotSubmitted = false;
    receipt.state = "pending";
    receipt.message = cleanup ? "正在继续清理…" : "正在等待删除回执…";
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
      receipt.message = "会话已永久删除。";
    } catch (error) {
      if ((error as BridgeError | null)?.code === "write_not_submitted") {
        if (cleanup) {
          // Keep the previous receipt, including any unresolved request ID.
          receipt.state = state;
          receipt.message = message;
          receipt.cleanupNotSubmitted = true;
          update();
        } else {
          receipts.delete(tree_id);
          receipt.row.remove();
          notice(receipt.params, "本次删除未提交，请核对连接和当前会话后重新确认。");
          session.blockForDelete(tree_id, false);
        }
        return;
      }
      receipt.message = failure(error, cleanup);
      receipt.state = (error as BridgeError | null)?.code === "delete_incomplete" ? "incomplete" : "verify";
    }
    if (!cleanup && receipt.state !== "verify") {
      const selected = session.selectedTree === tree_id;
      session.removeTree(receipt.params);
      if (selected && (document.activeElement === document.body || document.activeElement?.matches(".session-trigger"))) {
        document.getElementById("draft")!.focus();
      }
    }
    update();
  };
  return { update, confirm };
}
