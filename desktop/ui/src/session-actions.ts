import { t } from "./i18n";
import { rename_root, root_view } from "./bridge";
import { matches, type SessionTarget, type ThreadSession } from "./session";
import { createSessionDelete } from "./session-delete";
import { element } from "./turn";
import type { BridgeError, Sequence } from "./types";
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

export function createSessionActions(session: ThreadSession) {
  const trigger = element("button", "⋯", "quiet icon session-trigger");
  trigger.setAttribute("aria-label", t("会话操作", "Conversation actions"));
  trigger.hidden = true;
  const menu = element("section", "", "session-actions");
  menu.popover = "auto";
  menu.setAttribute("aria-label", t("会话操作", "Conversation actions"));
  trigger.popoverTargetElement = menu;
  const rename = element("button", t("重命名", "Rename"), "quiet");
  rename.setAttribute("aria-haspopup", "dialog");
  rename.autofocus = true;
  const remove = element("button", t("永久删除…", "Delete permanently…"), "danger-outline");
  remove.setAttribute("aria-haspopup", "dialog");
  const reason = element("p");
  reason.setAttribute("role", "status");
  menu.append(rename, remove, reason);
  document.getElementById("inspect")!.before(trigger, menu);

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
  const cancel = element("button", t("取消", "Cancel"));
  const save = element("button", t("确认改名", "Confirm rename"), "primary");
  buttons.append(cancel, save);
  dialog.append(element("h2", t("重命名会话", "Rename conversation")), identity, label, hint, buttons);
  document.body.append(dialog);

  // A write survives a view change. A verified alias of the same workspace
  // must not let the same tree bypass a pending or unresolved request.
  const receipts = new Map<string, SessionWrite>();
  const deletion = createSessionDelete(session, ({ workspace, tree_id }, message) => {
    if (message) receipts.set(tree_id, { workspace, result: { kind: "notice", message } });
    else receipts.delete(tree_id);
  });
  let target: SessionTarget | undefined;
  let review: { target: SessionTarget; state: "checking" | "checked" | "failed" } | undefined;
  let menuGeneration = 0;

  function currentReceipt() {
    const owner = receipts.get(session.selectedTree);
    if (owner && (owner.workspace === session.workspace || session.root?.tree_id === session.selectedTree)) return owner.result;
  }

  function listedTitle({ tree_id, base_head_seq }: SessionTarget) {
    const entry = session.sessions?.items.get(tree_id);
    return entry && "title" in entry && entry.head_seq === base_head_seq ? entry.title : "";
  }

  function close() {
    target = undefined;
    title.value = "";
    dialog.close();
  }

  function update() {
    const current = session.managementTarget();
    deletion.update();
    trigger.hidden = !session.selectedTree;
    if (menuGeneration !== session.generation && menu.matches(":popover-open")) menu.hidePopover();
    if (target && !matches(target, current)) {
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
    const blocked = typeof current === "string" ? current
      : receipt?.kind === "pending" ? receipt.message
      : receipt?.kind === "verify" ? t("请先核实上次改名的结果。", "Verify the last rename result first.")
      : waiting ? t("已改名，等待实时进度同步。", "Renamed. Waiting for live updates.") : "";
    trigger.title = blocked || t("会话操作", "Conversation actions");
    rename.disabled = remove.disabled = !!blocked;
    reason.tabIndex = blocked ? 0 : -1;
    show(reason, blocked);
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

  menu.onbeforetoggle = (event) => {
    if (event.newState === "open") menuGeneration = session.generation;
  };
  function validate(pristine = false) {
    const error = titleError(title.value);
    save.disabled = !!error;
    title.setAttribute("aria-invalid", String(!pristine && !!error));
    show(hint, (!pristine && error) || t("单行，最多 64 个 Unicode 码点、256 个 UTF-8 字节。",
      "One line, up to 64 Unicode code points and 256 UTF-8 bytes."));
  }
  function begin() {
    const current = session.managementTarget();
    if (typeof current === "string" || rename.disabled || menuGeneration !== current.generation
      || !menu.matches(":popover-open")) return;
    menu.hidePopover();
    trigger.focus({ preventScroll: true });
    return current;
  }
  remove.onclick = () => {
    const current = begin();
    if (current) deletion.confirm(current, listedTitle(current));
  };
  rename.onclick = () => {
    const current = begin();
    if (!current) return;
    target = current;
    title.value = listedTitle(current);
    identity.textContent = t(`${current.workspace}\n树 ID ${current.tree_id} · 基准 #${current.base_head_seq}`,
      `${current.workspace}\nTree ID ${current.tree_id} · Base #${current.base_head_seq}`);
    validate(true);
    dialog.showModal();
    title.select();
  };
  title.oninput = () => validate();
  title.onkeydown = (event) => {
    if (event.key !== "Enter" || event.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    if (!event.repeat) save.click();
  };
  cancel.onclick = close;
  dialog.oncancel = (event) => {
    event.preventDefault();
    close();
  };
  save.onclick = async () => {
    if (!dialog.open || !target || !matches(target, session.managementTarget())) return;
    validate();
    if (save.disabled) return;
    const confirmed = target;
    const { connection, generation, workspace, tree_id, base_head_seq } = confirmed;
    const params = { workspace, tree_id, base_head_seq, title: title.value };
    const owner: SessionWrite = { workspace, result: { kind: "pending", message: t("正在等待改名回执…", "Waiting for rename receipt…") } };
    receipts.set(tree_id, owner);
    close();
    update();
    try {
      await rename_root({
        params, ack: connection.negotiated,
        current: () => receipts.get(tree_id) === owner && matches(confirmed, session.managementTarget()),
      });
    } catch (error) {
      owner.result = failure(error);
      update();
      return;
    }
    owner.result = { kind: "saved", base: base_head_seq, message: t("会话已改名。", "Conversation renamed.") };
    update();
    if (session.connection.status === "connected"
      && session.connection.negotiated.instance_id === connection.negotiated.instance_id) {
      if (workspace !== session.workspace && session.root?.tree_id !== tree_id) {
        void session.loadProjects();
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
  return update;
}
