import { supportsSteering } from "./protocol-helpers";
import { supportsShared } from "./shared-wire";
import { get_turn_steers, steer_turn, withdraw_steer } from "./bridge";
import { t } from "./i18n";
import { bindContextMenu, disclosureItem, type MenuItem } from "./context-menu";
import type { ProjectedRoot } from "./projection";
import type { ThreadSession } from "./session";
import { recordedSteer, steerLabel, steerText } from "./steer-card";
import { iconButton } from "./star-icons";
import { element, type Draft } from "./turn";
import { type BridgeError, type ConnectionState, type SteerItem, type TreeEvent, type TurnSteersResult } from "./types";
import "./steering.css";

const queued = t("排队引导将在本轮正常结束后合并发送，可能另计费。", "Queued guidance sends together after a successful turn. Extra charges may apply.");
const statuses = {
  queued: t("排队中", "Queued"),
  sending: t("正在投递", "Sending"),
  deferred: t("排队中 · 下一轮", "Queued for next turn"),
  applied: t("已送达本轮", "Delivered this turn"),
  unknown: t("投递结果待核实，不会自动重发", "Delivery unconfirmed. No automatic retry."),
  held: t("已暂停，不会自动发送", "Paused. Won’t send automatically."),
  withdrawn: t("已撤回", "Withdrawn"),
  continued: t("已进入下一轮", "Included in the next turn"),
};

type Edit = { value: string; target: string };
type Write = {
  instance: string;
  shared: boolean;
  run: string;
  start: string;
  edit?: Edit;
  withdraw?: string;
  revise?: string;
  ticket?: string;
  unknown?: boolean;
  checked?: boolean;
};
type Local = {
  editing?: boolean;
  edit?: Edit;
  write?: Write;
  message?: string;
};
type View = {
  connection: Extract<ConnectionState, { status: "connected" }>;
  generation: number;
  workspace: string;
  tree_id: string;
  run: string;
  start: string;
  owner: Local;
  snapshot?: TurnSteersResult;
  past?: TurnSteersResult;
  refreshPast?: boolean;
  pastFailed?: boolean;
  reading?: boolean;
  dirty?: boolean;
  failed?: boolean;
};

function withdrawable(item: SteerItem) {
  return item.state === "queued" || item.state === "deferred" || item.state === "held";
}

function problem(code: string) {
  switch (code) {
    case "steer_stale": return t("轮次或模型已变化，请核对当前轮再引导。", "The turn or model changed. Check the current turn before sending.");
    case "steer_full": return t("已有 16 条待处理引导，请稍后再发。", "16 guidance messages are pending. Wait before sending more.");
    case "steer_not_withdrawable": return t("已无法撤回，请查看最新状态。", "Can no longer withdraw. Check the latest status.");
    case "write_not_submitted": return t("未提交，请核对连接、轮次和文字。", "Not submitted. Check the connection, turn and text.");
    default: return t("引导操作被拒绝", "Guidance request rejected") + " · " + code;
  }
}

export function createSteering(session: ThreadSession, input: HTMLTextAreaElement, update: () => void, saveDraft: () => void) {
  // Composer owns one draft object per workspace and tree. Guidance keeps
  // its own text, never the regular selection, attachment or upload state.
  const locals = new WeakMap<Draft, Local>();
  let draft: Draft & { readOnlyReason?: string };
  let local: Local;
  let view: View | undefined;
  let editing = false;
  let pinned = "";
  const strip = element("div", "", "steer-strip");
  const mode = element("strong", "", "steer-mode");
  const timing = element("span", "", "steer-timing");
  mode.tabIndex = 0;
  mode.setAttribute("aria-describedby", "steer-hint");
  const reason = element("span", "", "steer-reason");
  reason.setAttribute("role", "status");
  const actions = element("div", "", "steer-line");
  const toggle = element("button", "", "quiet icon steer-toggle");
  toggle.type = "button";
  toggle.setAttribute("aria-controls", input.id);
  const retarget = element("button", t("改为引导当前轮", "Use for current turn"), "quiet");
  const restore = element("button", t("转到下一轮草稿", "Move to next draft"), "quiet");
  const verify = element("button", t("重新核实", "Recheck"), "quiet");
  const unlock = element("button", t("已自行核实", "Verified manually"), "quiet");
  const dismiss = element("button", t("关闭提示", "Dismiss"), "quiet");
  const hint = element("span", "", "steer-hint");
  hint.setAttribute("role", "tooltip");
  const notice = element("p", "", "feedback");
  notice.setAttribute("role", "status");
  hint.id = "steer-hint";
  actions.append(verify, unlock, dismiss);
  const items = element("section", "", "steer-queue");
  const rows = new Map<string, ReturnType<typeof pendingRow>>();
  let stateCounts = { queued: 0, sending: 0, held: 0, unknown: 0 };
  items.hidden = true;
  items.setAttribute("aria-label", t("引导状态", "Guidance status"));
  const panel = document.getElementById("guidance-panel")!;
  const queue = document.getElementById("guidance-trigger")!;
  strip.append(mode, hint, timing, queue, reason, restore, retarget);
  document.getElementById("guidance")!.append(notice, actions, items);

  function current(v: View) {
    return view === v && v.connection === session.connection && v.generation === session.generation
      && v.workspace === session.workspace && v.tree_id === session.selectedTree && local === v.owner
      && v.run === (session.root?.run_id ?? "") && v.start === (session.root?.start_seq ?? "")
      && session.steeringGranted && supportsSteering(v.connection.negotiated)
      && !session.deleteBlocked && !session.workflowTree && !session.isRemoved(v.tree_id)
      && (session.root ? session.caughtUp && session.root.tree_id === v.tree_id : !session.loading);
  }

  function destination() {
    const s = view?.snapshot;
    const root: ProjectedRoot | null = session.root;
    if (!view || !current(view) || !s || s.mode === "disabled" || view.failed
        || root?.state !== "running" || root.cancelRequests?.has(view.tree_id)
        || draft.sending || draft.cancel?.blocked || draft.unresolvedAt !== undefined || draft.readOnlyReason
        || BigInt(s.binding_seq) > BigInt(root.head_seq)) return "";
    return [view.connection.negotiated.instance_id, supportsShared(view.connection.negotiated), s.run_id, s.start_seq, s.binding_seq].join("/");
  }

  function settle(owner: Local, op: Write, withdrawn = false) {
    if (owner.write !== op) return;
    if (op.edit && owner.edit === op.edit) delete owner.edit;
    delete owner.write;
    delete owner.message;
    if (withdrawn && op.revise) moveToDraft(op.revise);
  }

  // A receipt may be lost after commit, or the new turn may already be on
  // screen. Use only the original IDs for verification. Never repeat a write.
  async function reconcile(v: View, snapshot: TurnSteersResult) {
    const op = v.owner.write;
    if (!op?.ticket) return;
    const ack = v.connection.negotiated;
    if (op.instance !== ack.instance_id || op.shared !== supportsShared(ack)) {
      op.checked = false;
      v.owner.message = t("连接或资料授权已变，请在原连接核实引导回执。", "Connection or context access changed. Check the guidance receipt on the original connection.");
      return;
    }
    const steer_id = op.withdraw ?? op.ticket;
    let result = snapshot;
    if (op.unknown && (op.run !== result.run_id || !result.items.some(item => item.steer_id === steer_id))) {
      result = await get_turn_steers({ params: { workspace: v.workspace, tree_id: v.tree_id, run_id: op.run, steer_id } });
    }
    if (!current(v) || op !== v.owner.write || result.run_id !== op.run || result.start_seq !== op.start
      || op.instance !== ack.instance_id || op.shared !== supportsShared(ack)) return;
    const row = result.items.find(item => item.steer_id === steer_id);
    if (row && (!op.withdraw || row.state === "withdrawn" || op.unknown && !withdrawable(row))) {
      settle(v.owner, op, row.state === "withdrawn");
      if (result !== snapshot || op.withdraw) v.owner.message = statuses[row.state] + " · " + steer_id;
    } else if (op.unknown) op.checked = true;
  }

  // Coalesce pushes while a read is in flight. Typing, tool progress and
  // assistant deltas neither invalidate the target nor trigger a query.
  async function refresh(v: View) {
    if (!current(v)) return;
    if (v.reading) {
      v.dirty = true;
      return;
    }
    v.reading = true;
    try {
      do {
        v.dirty = false;
        const { workspace, tree_id, run } = v;
        const minimum = session.root?.head_seq;
        const snapshot = await get_turn_steers({ params: { workspace, tree_id, ...(run && { run_id: run }) } });
        if (!current(v)) return;
        if (run && (snapshot.run_id !== run || snapshot.start_seq !== v.start)
          || minimum && BigInt(snapshot.head_seq) < BigInt(minimum)
          || v.snapshot && BigInt(snapshot.head_seq) < BigInt(v.snapshot.head_seq)) throw new Error();
        if (v.dirty) continue;
        await reconcile(v, snapshot);
        if (!current(v)) return;
        if (v.dirty) continue;
        v.snapshot = snapshot;
        session.confirmBinding(snapshot);
        v.failed = false;
        renderItems(v);
        // Pinned history is read-only. Its unresolved items remain actionable
        // separately, with their own original run ID and live permissions.
        const past = pinned;
        if (past && past !== snapshot.run_id && (!v.past || v.refreshPast)) {
          try {
            delete v.refreshPast;
            const page = await get_turn_steers({ params: { workspace, tree_id, run_id: past } });
            if (!current(v)) return;
            if (pinned === past && !v.dirty) {
              if (page.run_id !== past || BigInt(page.head_seq) < BigInt(snapshot.head_seq)) throw new Error();
              v.past = page;
              v.pastFailed = false;
              renderItems(v);
            } else if (pinned === past) v.refreshPast = true;
          } catch {
            if (current(v) && pinned === past) {
              delete v.past;
              v.pastFailed = true;
              renderItems(v);
            }
          }
        }
      } while (v.dirty);
    } catch {
      if (current(v)) {
        v.failed = true;
        delete v.past;
        delete v.snapshot;
        renderItems(v);
      }
    } finally {
      v.reading = false;
      if (current(v)) {
        if (v.dirty) void refresh(v);
        update();
      }
    }
  }

  function request(v: View) {
    // Send the stream acknowledgement first.
    queueMicrotask(() => void refresh(v));
  }

  function sync(event?: TreeEvent) {
    const { generation, connection, workspace, selectedTree: tree_id, root } = session;
    if (view && !current(view)) {
      if (view.owner.write) delete view.owner.write.checked;
      if (view.owner === local && view.run !== root?.run_id) delete local.message;
      delete view.snapshot;
      delete view.past;
      renderItems(view);
      view = undefined;
    }
    if (!view) {
      if (!tree_id || !workspace || connection.status !== "connected" || !session.steeringGranted || !supportsSteering(connection.negotiated)
          || session.workflowTree || session.deleteBlocked || session.isRemoved(tree_id)
          || (root ? !session.caughtUp || root.tree_id !== tree_id : session.loading)) return;
      view = { generation, connection, workspace, tree_id, run: root?.run_id ?? "", start: root?.start_seq ?? "", owner: local };
      request(view);
      return;
    }
    if (!event) return;
    const row = event.payload as { run_id?: string; task_id?: string };
    if (event.type === "run.finished" || event.type === "handoff.applied"
        || (event.type === "candidate.switched" || event.type === "task.cancel_requested") && row.task_id === tree_id) {
      delete view.snapshot;
      request(view);
    } else if ((event.type === "steer.queued" || event.type === "steer.state")
        && (row.run_id === view.run || row.run_id === local.write?.run || row.run_id === pinned)) {
      if (row.run_id === pinned) view.refreshPast = true;
      request(view);
    }
  }

  function moveToDraft(text: string) {
    delete draft.skip_history_media;
    const prior = draft.edits.input?.value;
    draft.edits.input = { value: prior ? prior + "\n" + text : text };
    draft.revision = (draft.revision ?? 0) + 1;
    local.editing = false;
    saveDraft();
    update();
    if (panel.matches(":popover-open")) panel.hidePopover();
    input.focus();
  }

  function pendingRow(item: SteerItem, snapshot: TurnSteersResult) {
    const row = element("div", "", "steer-row");
    const details = element("details");
    const summary = element("summary");
    const status = element("span");
    const origin = element("code");
    const text = element("p", "", "steer-text");
    const take = element("button", t("取回到草稿", "Copy to draft"), "quiet");
    const withdraw = element("button", t("撤回", "Withdraw"), "danger steer-withdraw");
    const number = " #" + item.queued_seq;
    summary.append(steerLabel(), number, status, origin);
    details.append(summary, text);
    take.setAttribute("aria-label", take.textContent + number);
    withdraw.setAttribute("aria-label", t("撤回引导", "Withdraw guidance") + number);
    row.append(details, take, withdraw);
    const card = { row, summary, status, origin, text, take, withdraw, snapshot };
    bindContextMenu(row, () => {
      const source = card.snapshot;
      const items: MenuItem[] = [disclosureItem(details)];
      const disabled = withdraw.disabled ? t("请先等待引导状态或回执。", "Wait for guidance status or the previous receipt.") : "";
      if (!take.hidden) items.push({ label: take.textContent!, disabled, run: () => take.click() });
      if (!withdraw.hidden) items.push({ label: withdraw.textContent!, disabled, danger: true, run: () => withdraw.click() });
      return { items, current: () => source === card.snapshot && !!view?.snapshot && current(view)
        && (view.snapshot === source || view.past === source) };
    });
    return card;
  }

  // Keep a disclosure and its controls mounted for the lifetime of one
  // pending delivery. An updated snapshot only changes text and authority.
  function renderItems(v: View) {
    const pending = new Map<string, { snapshot: TurnSteersResult; item: SteerItem }>();
    for (const snapshot of [v.snapshot, v.past]) {
      if (!snapshot) continue;
      for (const item of snapshot.items) {
        if (item.state === "applied" || item.state === "continued" || item.state === "withdrawn") continue;
        pending.set(snapshot.run_id + "/" + item.steer_id, { snapshot, item });
      }
    }
    if (!pending.size && !rows.size) return;
    stateCounts = { queued: 0, sending: 0, held: 0, unknown: 0 };
    let restoreFocus = false;
    for (const [id, card] of rows) {
      if (pending.has(id)) continue;
      restoreFocus ||= card.row.contains(document.activeElement);
      card.row.remove();
      rows.delete(id);
    }
    let index = 0;
    for (const [id, { snapshot, item }] of pending) {
      if (item.state === "queued" || item.state === "deferred") stateCounts.queued++;
      else if (item.state === "sending" || item.state === "held" || item.state === "unknown") stateCounts[item.state]++;
      const card = rows.get(id) ?? pendingRow(item, snapshot);
      card.snapshot = snapshot;
      rows.set(id, card);
      const { row, summary, status, origin, text, take, withdraw } = card;
      row.dataset.delivery = item.state;
      if (items.children[index] !== row) items.insertBefore(row, items.children[index] ?? null);
      index++;
      const message = item.state === "queued" && snapshot.mode === "live" ? t("等待投递", "Awaiting delivery")
        : item.state === "queued" && snapshot.mode === "queue" ? statuses.deferred : statuses[item.state];
      if (status.textContent !== message) status.textContent = message;
      status.classList.toggle("steer-warning", item.state === "unknown" || item.state === "held");
      const source = [v.past === snapshot && t("指定轮次 ", "Selected turn ") + snapshot.run_id,
        item.state === "unknown" && item.steer_id].filter(Boolean).join(" · ");
      if (origin.textContent !== source) origin.textContent = source;
      const body = steerText(item.input);
      if (text.textContent !== body) text.textContent = body;
      const valid = () => current(v) && !!v.snapshot && (v.snapshot === snapshot || v.past === snapshot);
      const canEdit = withdrawable(item);
      const recover = (item.state === "held" || canEdit) && recordedSteer(item.input);
      const action = canEdit ? t("撤回并编辑", "Withdraw and edit") : t("取回到草稿", "Copy to draft");
      take.textContent = action;
      take.setAttribute("aria-label", action + " #" + item.queued_seq);
      if ((document.activeElement === take && !recover) || (document.activeElement === withdraw && !withdrawable(item))) {
        summary.focus({ preventScroll: true });
      }
      take.hidden = !recover;
      take.onclick = () => {
        if (!recover || !valid() || local.write) return;
        if (canEdit) void submit(v, snapshot, item, recover);
        else moveToDraft(recover);
      };
      withdraw.hidden = !withdrawable(item);
      withdraw.onclick = () => {
        if (withdrawable(item) && valid() && !local.write) void submit(v, snapshot, item);
      };
    }
    items.hidden = !rows.size;
    if (restoreFocus) (items.querySelector("summary") ?? panel.querySelector("header button") as HTMLElement).focus({ preventScroll: true });
  }

  function validation() {
    const items = view?.snapshot?.items;
    if (items?.length === 16 && items.every(item => item.state === "queued" || item.state === "deferred" || item.state === "sending")) {
      return problem("steer_full");
    }
    const text = local.edit?.value;
    if (!text) return "";
    if (/[\uD800-\uDFFF]/u.test(text)) return t("文字包含无效的 Unicode 字符。", "Invalid Unicode in guidance.");
    if (text.length > 8192 || new TextEncoder().encode(text).length > 8192) {
      return t("每条引导最多 8192 个 UTF-8 字节。", "Limit each message to 8192 UTF-8 bytes.");
    }
    return "";
  }

  function canSend() {
    return editing && !!local.edit && !!local.edit.target && local.edit.target === destination()
      && !local.write && /\P{White_Space}/u.test(local.edit.value) && !validation();
  }

  async function submit(v: View, s: TurnSteersResult, item?: SteerItem, revise?: string) {
    const { workspace, tree_id, connection, owner } = v;
    const { run_id, start_seq, binding_seq } = s;
    const ack = connection.negotiated;
    const op: Write = { run: run_id, start: start_seq, instance: ack.instance_id, shared: supportsShared(ack) };
    if (item) op.withdraw = item.steer_id;
    else op.edit = owner.edit!;
    if (revise) op.revise = revise;
    owner.write = op;
    delete owner.message;
    const remember = (id: string) => { op.ticket = id; };
    const valid = () => current(v) && owner.write === op && !v.failed && (item
      ? v.snapshot === s || v.past === s
      : editing && owner.edit === op.edit && destination() === op.edit!.target && v.snapshot?.mode === s.mode);
    update();
    try {
      if (item) {
        await withdraw_steer({ ack, current: valid, params: { workspace, tree_id, run_id, steer_id: item.steer_id } }, remember);
      } else {
        const params = { workspace, tree_id, run_id, start_seq, binding_seq, input: op.edit!.value };
        await steer_turn({ ack, current: valid, params }, remember);
      }
      if (owner.write !== op) return;
      if (current(v)) {
        settle(owner, op, !!item);
        if (item) owner.message = statuses.withdrawn;
      } else op.unknown = true;
    } catch (error) {
      if (owner.write !== op) return;
      const code = (error as BridgeError | null)?.code;
      if (op.ticket && (code === "run_unresolved" || !code)) op.unknown = true;
      else {
        delete owner.write;
        if (current(v)) owner.message = problem(code ?? "write_not_submitted");
      }
    } finally {
      if (view?.owner === owner) {
        if (op.run === pinned) view.refreshPast = true;
        request(view);
      }
      update();
    }
  }

  toggle.onclick = event => {
    if (event.detail > 1 || toggle.hidden || toggle.disabled) return;
    if (!editing && !local.edit && !destination()) {
      if (draft.edits.input) saveDraft();
      input.focus();
      return;
    }
    if (editing && local.edit && !local.write) {
      const text = local.edit.value;
      delete local.edit;
      moveToDraft(text);
      return;
    }
    if (!editing && !local.edit && destination() && draft.edits.input && !draft.attachment) {
      local.edit = { value: draft.edits.input.value, target: destination() };
      delete draft.edits.input;
      draft.revision = (draft.revision ?? 0) + 1;
      saveDraft();
    }
    local.editing = !editing;
    update();
    if (panel.matches(":popover-open")) panel.hidePopover();
    input.focus();
  };
  restore.onclick = event => {
    if (event.detail > 1 || restore.hidden || !local.edit || local.write || session.deleteBlocked) return;
    const text = local.edit.value;
    delete local.edit;
    moveToDraft(text);
  };
  retarget.onclick = event => {
    if (event.detail > 1 || retarget.hidden || !destination() || !local.edit || local.write) return;
    local.edit = { value: local.edit.value, target: destination() };
    update();
    if (panel.matches(":popover-open")) panel.hidePopover();
    input.focus();
  };
  verify.onclick = () => {
    if (!view) return;
    view.refreshPast = true;
    void refresh(view);
  };
  dismiss.onclick = () => {
    delete local.message;
    update();
  };
  unlock.onclick = event => {
    if (event.detail > 1 || !local.write?.checked || !view || !current(view) || view.reading || view.failed) return;
    delete local.write;
    update();
  };

  function render(owner: Draft, event?: TreeEvent) {
    draft = owner;
    local = locals.get(owner) ?? {};
    locals.set(owner, local);
    sync(event);
    const target = destination();
    const enabled = !!target;
    if (!local.edit && !local.write && (session.root?.state !== "running" || !session.steeringGranted
        || view?.snapshot?.mode === "disabled")) delete local.editing;
    editing = !session.workflowTree && (local.editing ?? (enabled && !owner.edits.input && !owner.attachment));
    const s = view?.snapshot;
    const stale = !!local.edit && (!target || local.edit.target !== target);
    const op = local.write;
    const busy = !!op && !op.unknown;
    const next = enabled && s?.mode === "queue";
    const problemItem = [s, view?.past].some(page => page?.items.some(item => item.state === "unknown"));
    const queuedItems = s?.items.some(item => item.state === "deferred" || item.state === "queued" && s.mode === "queue");
    const hasDraft = !!(owner.edits.input || owner.attachment);
    const toGuidance = !editing && (enabled || !!local.edit);
    const action = editing ? local.edit ? t("移入下一轮草稿", "Move to next draft") : t("切换到下一轮草稿", "Switch to next draft")
      : local.edit ? t("返回引导草稿", "Resume guidance draft")
      : enabled ? next ? t("切换到排队", "Switch to queue") : t("切换到引导", "Switch to guidance")
      : t("编辑草稿", "Edit draft");
    const label = hasDraft ? action + t(" · 有未发送草稿", " · Unsent draft") : action;
    toggle.hidden = session.workflowTree || !(editing || toGuidance || hasDraft);
    toggle.disabled = session.deleteBlocked || !!session.root?.archived_at || !!op || !!owner.sending || owner.unresolvedAt !== undefined;
    toggle.classList.toggle("info-dot", hasDraft);
    if (toggle.title !== label) iconButton(toggle, toGuidance ? "handoff" : "draft", label);
    restore.hidden = !editing || !stale || !!op || session.deleteBlocked;
    retarget.hidden = !editing || !enabled || !stale || !!op;
    verify.hidden = !view || !(view.failed || view.pastFailed || op?.unknown || problemItem);
    verify.disabled = !!view?.reading;
    unlock.hidden = !op?.checked || !view || !!view.failed;
    unlock.disabled = !!view?.reading;
    dismiss.hidden = !local.message;
    actions.hidden = verify.hidden && unlock.hidden && dismiss.hidden;
    const running = session.root?.state === "running";
    const destinationLabel = !editing ? t("草稿", "Draft") : next ? t("排队", "Queue") : t("引导", "Guide");
    if (mode.textContent !== destinationLabel) mode.textContent = destinationLabel;
    const route = !editing ? "draft" : !enabled || stale ? "unavailable" : next ? "queue" : "live";
    if (strip.dataset.route !== route) strip.dataset.route = route;
    const when = !editing ? t("手动发送", "Send manually") : next
      ? t("本轮正常结束后自动续轮", "Auto-send after a successful turn")
      : t("优先送达本轮", "Current turn first");
    if (timing.textContent !== when) timing.textContent = when;
    const explanation = !editing ? t("下一轮草稿不会自动发送。", "Next-turn drafts are not sent automatically.")
      : next ? queued : t("仅发送文字，优先交给当前 Agent。若转为排队，后续轮次可能另计费。",
        "Text goes to the current agent first. If queued for a later turn, extra charges may apply.");
    const description = !editing && queuedItems ? explanation + " " + queued : explanation;
    if (hint.textContent !== description) hint.textContent = description;
    const validationError = editing && validation();
    const message = [
      op?.unknown && [(op.withdraw ? t("撤回结果待核实", "Withdrawal unconfirmed") : t("提交结果待核实", "Submission unconfirmed")),
        op.ticket, op.run, t("请勿重复提交。", "Do not resubmit.")].join(" · "),
      busy && (op.withdraw ? t("正在撤回…", "Withdrawing…") : t("等待受理…", "Awaiting receipt…")),
      editing && (!enabled || stale) && t("原目标已变化或暂不可用", "Original turn changed or unavailable"),
      validationError,
      view?.failed && t("引导状态读取失败。", "Could not load guidance."),
      view?.pastFailed && t("指定轮次的引导读取失败。", "Could not load guidance for the selected turn."),
      local.message,
    ].filter(Boolean).join("\n");
    if (notice.textContent !== message) notice.textContent = message;
    notice.hidden = !message;
    reason.hidden = !message;
    timing.hidden = !!message;
    reason.classList.toggle("sc-busy", busy && !!view);
    verify.classList.toggle("sc-busy", !!view?.reading);
    if (reason.textContent !== message) reason.textContent = reason.title = message;
    queue.hidden = session.workflowTree || items.hidden && notice.hidden && actions.hidden;
    strip.hidden = session.workflowTree || !(running || editing || !queue.hidden);
    const localSend = op && !op.withdraw && !rows.has(op.run + "/" + op.ticket);
    const unknown = stateCounts.unknown + (localSend && op.unknown ? 1 : 0);
    const sending = stateCounts.sending + (localSend && busy ? 1 : 0);
    const total = rows.size + (localSend ? 1 : 0);
    const caption = [t("引导", "Guidance"),
      stateCounts.queued && t("排队 ", "Queued ") + stateCounts.queued,
      sending && t("投递中 ", "Sending ") + sending,
      stateCounts.held && t("暂停 ", "Paused ") + stateCounts.held,
      unknown && t("待核实 ", "Unconfirmed ") + unknown,
      op?.unknown && op.withdraw && t("撤回待核实", "Check withdrawal"),
    ].filter(Boolean).join(" · ");
    const count = total ? String(total) : busy ? "…" : "!";
    if (queue.textContent !== count) queue.textContent = count;
    queue.title = caption;
    queue.setAttribute("aria-label", caption);
    queue.classList.toggle("attention", !notice.hidden || !verify.hidden || !unlock.hidden || !!stateCounts.held);
    if (queue.hidden && panel.matches(":popover-open")) panel.hidePopover();
    for (const { withdraw, take } of rows.values()) {
      take.disabled = withdraw.disabled = !!op || !view?.snapshot;
      withdraw.setAttribute("aria-disabled", String(!!op || !view?.snapshot));
    }
  }

  return {
    toggle, render, strip,
    updateBlocker(owner: Draft) {
      const state = locals.get(owner);
      if (state?.write) return t("请等待引导回执，结果未知时在引导队列中核实。", "Wait for the guidance receipt or verify it in the guidance queue.");
      if (state?.edit) return t("引导仅在本窗口保留。请移入下一轮草稿或处理后再更新。",
        "Guidance is kept in this window only. Move it to the next draft or finish editing before updating.");
    },
    pinHistory(run: string) {
      if (pinned === run) return;
      pinned = run;
      if (!view || !current(view)) return;
      delete view.past;
      delete view.pastFailed;
      renderItems(view);
      if (run && view.run !== run) request(view);
      update();
    },
    get editing() { return editing; },
    get sending() { return !!view && !!local.write?.edit && !local.write.unknown; },
    get value() { return local.edit?.value ?? ""; },
    get disabled() { return !canSend(); },
    get queue() { return view?.snapshot?.mode === "queue"; },
    edit(value: string) {
      local.editing = true;
      if (value) local.edit = { value, target: local.edit?.target ?? destination() };
      else delete local.edit;
      delete local.message;
      update();
    },
    send() {
      if (!view?.snapshot || !canSend() || input.value !== local.edit!.value) return;
      input.focus();
      void submit(view, view.snapshot);
    },
  };
}
