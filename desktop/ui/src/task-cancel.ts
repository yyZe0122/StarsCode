import { t } from "./i18n";
import { failureCapsule } from "./failure";
import { cancel_task, root_view, type WriteGuard } from "./bridge";
import type { ProjectedRoot } from "./projection";
import type { ThreadSession } from "./session";
import { readCall } from "./task-cancel-history";
import { cancelExecution, taskLabel } from "./task-labels";
import { element } from "./turn";
import type { BridgeError, CancelTaskParams, TreeNode } from "./types";
import "./task-cancel.css";

function live(node: TreeNode) {
  return ["admitted", "queued", "running", "waiting"].includes(node.state);
}

function hasActiveDescendants(root: ProjectedRoot, task: string) {
  // The projection is parent-first and includes branches hidden in the UI.
  const branch = new Set([task]);
  for (const node of root.tree_state) {
    if (!branch.has(node.parent_task_id)) continue;
    if (live(node)) return true;
    branch.add(node.task_id);
  }
  return false;
}

function pathTo(root: ProjectedRoot, task: string) {
  if (task === root.tree_id) return;
  const path: string[] = [];
  while (task) {
    const node = root.tree_state.find(item => item.task_id === task);
    if (!node || !live(node) || root.cancelRequests?.has(task)) return;
    path.unshift(task);
    task = node.parent_task_id;
  }
  if (path[0] === root.tree_id) return path.join(" → ");
}

function key({ tree_id, run_id, task_id, admission_seq }: CancelTaskParams) {
  return [tree_id, run_id, task_id, admission_seq].join("/");
}

interface Receipt {
  params: CancelTaskParams;
  generation: number;
  state: "pending" | "requested" | "verify";
  notice?: HTMLElement;
  checked?: boolean;
}

const receiptLabels = {
  pending: t("请求中…", "Requesting…"),
  requested: t("已请求取消", "Cancellation requested"),
  verify: t("请核实", "Check required"),
};
const callLabels = {
  open: t("未见终态", "No final status yet"),
  requested: t("已记录取消请求，等待终态", "Cancellation recorded, waiting for final status"),
  ended: t("已结束", "Ended"),
};

export function createTaskCancel(session: ThreadSession) {
  const tasks = document.getElementById("tasks")!;
  const notices = document.getElementById("interaction-receipts")!;
  const tree = document.querySelector<HTMLDetailsElement>("#task-card")!;
  const card = element("div", "", "task-cancel-card");
  card.setAttribute("role", "group");
  const scope = element("p", t("将取消本次执行及所有活跃后代。父任务和兄弟分支继续运行。",
    "Cancels this execution and all active descendants. The parent and sibling branches keep running."));
  scope.id = "task-cancel-scope";
  const status = element("p");
  status.setAttribute("role", "status");
  const keep = element("button", t("返回 · Esc", "Back · Esc"), "quiet");
  const confirm = element("button", t("确认取消", "Confirm cancellation"), "danger");
  confirm.setAttribute("aria-describedby", scope.id);
  const actions = element("div", "", "line");
  actions.append(keep, confirm);
  card.append(status, scope, actions);

  const requests = new Map<string, Receipt>();
  let choice: { trigger: HTMLButtonElement; current: () => boolean; guard: WriteGuard; params?: CancelTaskParams } | undefined;
  let missed: Receipt | undefined;

  function ready() {
    const { connection, root } = session;
    return !session.deleteBlocked && connection.status === "connected" && connection.negotiated.capabilities.includes("core")
      && session.caughtUp && root?.tree_id === session.selectedTree && root.state === "running";
  }

  function close() {
    const focused = card.contains(document.activeElement);
    const trigger = choice?.trigger;
    choice = undefined;
    card.remove();
    if (focused && document.activeElement === document.body) {
      const fallback = tree.open ? tree.querySelector("summary")! : document.getElementById("activity-trigger")!;
      (tree.open && trigger?.isConnected && !trigger.disabled ? trigger : fallback).focus({ preventScroll: true });
    }
  }
  keep.onclick = close;
  tasks.addEventListener("keydown", event => {
    if (!choice || event.key !== "Escape" || event.defaultPrevented || event.isComposing) return;
    event.preventDefault();
    event.stopPropagation();
    close();
  });
  tree.addEventListener("toggle", () => { if (!tree.open) close(); });
  tasks.addEventListener("click", event => {
    if (choice && (event.target as Element).closest(".task-history-open")) close();
  });

  async function choose(task_id: string, button: HTMLButtonElement) {
    const { connection, generation, workspace, root } = session;
    if (connection.status !== "connected" || !root || !ready() || !tree.open) return;
    close();
    if (!button.isConnected) return;
    const route = pathTo(root, task_id);
    if (!route) return;
    const { tree_id, run_id, head_seq, start_seq } = root;
    const target = { workspace, tree_id, run_id, task_id };
    const known = session.admission.get(task_id);
    if (!known && !connection.negotiated.capabilities.includes("core")) return;

    // Updates to unrelated nodes and output may advance the head. A new
    // admission, even on the same node in the same run, invalidates the choice.
    const sameCall = () => ready()
      && session.connection === connection && session.generation === generation && session.workspace === workspace
      && session.root?.tree_id === tree_id && session.root.run_id === run_id
      && session.admission.get(task_id) === known && pathTo(session.root, task_id) === route;
    const current = (): boolean => choice?.current === current && tree.open && card.isConnected && sameCall();
    choice = { trigger: button, current, guard: { ack: connection.negotiated, current: sameCall } };
    card.setAttribute("aria-label", cancelExecution + " · " + route);
    status.textContent = t("正在核实本次执行…", "Checking this execution…");
    scope.hidden = confirm.hidden = true;
    button.after(card);

    let admission_seq = known;
    if (!known) {
      keep.focus();
      const result = await readCall({ ...target, head_seq }, current).catch(() => undefined);
      if (!current()) return;
      if (!result || result.state !== "open") {
        status.textContent = result ? callLabels[result.state] : t("无法核实本次执行，请返回任务树重试。",
          "Could not verify this execution. Go back to the task tree and try again.");
        return;
      }
      admission_seq = result.admission;
    }
    if (typeof admission_seq !== "string" || !/^[1-9]\d*$/.test(admission_seq)
      || BigInt(admission_seq) <= BigInt(start_seq) || BigInt(admission_seq) > BigInt(head_seq)) {
      status.textContent = t("执行号与当前轮次不符，无法取消。", "The execution number does not match this turn. Cannot cancel.");
      return;
    }
    const params = { ...target, admission_seq };
    const request = requests.get(key(params));
    status.textContent = taskLabel(tree_id, task_id, admission_seq) + (request ? ` · ${receiptLabels[request.state]}` : "");
    if (request) {
      request.generation = generation;
      update();
      return;
    }
    choice.params = params;
    if (!hasActiveDescendants(session.root!, task_id)) {
      // Recheck after the asynchronous ticket reservation as well.
      choice.guard.current = () => sameCall() && !hasActiveDescendants(session.root!, task_id);
      return submit();
    }
    scope.hidden = confirm.hidden = false;
    keep.focus();
  }

  // A failed or missing receipt can arrive after completion, a new admission,
  // or a view change. Keep it attached to the original call, never the row.
  function problem(receipt: Receipt, error: BridgeError | null) {
    const { params } = receipt;
    const { run_id, task_id, admission_seq } = params;
    const message = error?.code === "not_found" ? t("未找到正在执行的任务，请核实任务状态。", "No active execution found. Check task status.")
      : error?.code === "run_unresolved" ? t("取消结果未知，请勿重复取消。", "Cancellation result unknown. Do not cancel again.")
      : t("未能确认取消请求，请先核实。", "Could not confirm the cancellation request. Verify first.");
    const note = element("div", "", "task-cancel-notice");
    const result = element("p", message);
    result.setAttribute("role", "status");
    const check = element("button", t("核实本次执行", "Verify this execution"), "quiet");
    const detail = element("details");
    detail.append(element("summary", taskLabel(params.tree_id, task_id, admission_seq)), t("轮次 ID", "Turn ID"), element("code", run_id),
      t("任务 ID", "Task ID"), element("code", task_id));
    note.append(detail, result);
    if (error?.failure) note.append(failureCapsule(error.failure));
    const id = error?.request_id;
    if (typeof id === "string" && /^[A-Za-z0-9_.:-]{1,64}$/.test(id)) note.append(t("请求 ID", "Request ID"), element("code", id));
    const progress = element("p");
    progress.setAttribute("role", "status");
    note.append(check, progress);
    receipt.notice = note;
    notices.append(note);

    if (error?.code === "write_not_submitted") {
      requests.delete(key(params));
      missed?.notice?.remove();
      missed = receipt;
      result.textContent = t("取消请求未提交。请核对当前连接、任务及活跃后代后重试。",
        "Cancellation was not submitted. Check the connection, task and active descendants before retrying.");
      check.textContent = t("关闭", "Dismiss");
      check.onclick = () => { note.remove(); missed = undefined; };
      return;
    }

    receipt.state = "verify";
    check.onclick = async () => {
      const { connection, generation, root } = session;
      if (connection.status !== "connected" || !root || root.tree_id !== params.tree_id || !session.caughtUp) {
        progress.textContent = t("请先连接并等待任务树同步。", "Connect and wait for the task tree to sync.");
        return;
      }
      const current = () => connection === session.connection && generation === session.generation
        && session.root?.run_id === root.run_id && session.caughtUp;
      if (check.ariaBusy === "true") return;
      check.ariaBusy = "true";
      progress.textContent = t("正在核实…", "Checking…");
      try {
        if (connection.negotiated.capabilities.includes("core")) {
          const call = await readCall({ ...params, head_seq: root.head_seq }, current);
          if (current() && call) {
            receipt.checked = call.state !== "open";
            progress.textContent = t(`截至 #${root.head_seq} · `, `As of #${root.head_seq} · `) + callLabels[call.state];
          }
          else progress.textContent = t("无法核实原执行。", "Could not verify the original execution.");
        } else {
          const view = await root_view({ params: { workspace: params.workspace, tree_id: params.tree_id } });
          if (current()) {
            receipt.checked = view.run_id !== run_id || view.state !== "running";
            progress.textContent = t(`截至 #${view.head_seq} · `, `As of #${view.head_seq} · `) + (receipt.checked
              ? t("原轮次已结束。", "Original turn ended.") : t("原轮次仍在运行，当前连接无法读取单次执行记录。",
                "Original turn still active. This connection cannot read individual execution records."));
          }
        }
      } catch {
        progress.textContent = t("核实失败，请稍后重试。", "Could not verify. Try again later.");
      } finally {
        if (!current()) progress.textContent = "";
        check.ariaBusy = "false";
      }
    };
  }

  confirm.onclick = event => { if (event.detail <= 1 && !confirm.hidden) void submit(); };
  async function submit() {
    const params = choice?.params;
    if (!choice?.current() || !params || requests.has(key(params))) return close();
    const { guard } = choice;
    if (missed && key(missed.params) === key(params)) {
      missed.notice?.remove();
      missed = undefined;
    }
    const receipt: Receipt = { params, generation: session.generation, state: "pending" };
    requests.set(key(params), receipt);
    close();
    update();
    try {
      await cancel_task({ params, ...guard });
      receipt.state = "requested";
    } catch (error) {
      if (!session.isRemoved(params.tree_id)) problem(receipt, error as BridgeError | null);
    }
    update();
  }

  function update() {
    if (choice && !choice.current()) close();
    if (missed?.notice) {
      const { tree_id, workspace } = missed.params;
      if (session.isRemoved(tree_id)) {
        missed.notice.remove();
        missed = undefined;
      } else {
        missed.notice.hidden = session.selectedTree !== tree_id || workspace !== session.workspace;
        const { run_id, task_id, admission_seq } = missed.params;
        const known = session.admission.get(task_id);
        const same = session.root?.run_id === run_id && (known ? known === admission_seq : missed.generation === session.generation);
        const row = same && !missed.notice.hidden && tasks.querySelector<HTMLElement>(`.task-actions[data-task-id="${task_id}"]`);
        const host = row || notices;
        if (missed.notice.parentElement !== host) host.append(missed.notice);
      }
    }
    const { connection } = session;
    const root: ProjectedRoot | null = session.root;
    const nodes = new Map<string, TreeNode>();
    const known = session.admission;
    const blocked = new Map<string, string>();
    // The projection is in parent-first order, including collapsed branches.
    for (const node of root?.tree_state ?? []) {
      nodes.set(node.task_id, node);
      if (root?.cancelRequests?.has(node.task_id) || blocked.has(node.parent_task_id)) {
        blocked.set(node.task_id, receiptLabels.requested);
      }
    }
    for (const [id, receipt] of requests) {
      const { tree_id, run_id, task_id, admission_seq } = receipt.params;
      if (session.isRemoved(tree_id)) {
        receipt.notice?.remove();
        requests.delete(id);
        continue;
      }
      if (receipt.notice) receipt.notice.hidden = session.selectedTree !== tree_id || receipt.params.workspace !== session.workspace;
      if (root?.tree_id !== tree_id) continue;
      const node = nodes.get(task_id);
      const admission = known.get(task_id);
      if (root.run_id !== run_id || root.state !== "running" || !node || !live(node)
        || (admission && admission !== admission_seq)) {
        // A terminal frame can beat a missing receipt, which still needs its ID.
        if (receipt.state === "requested") requests.delete(id);
      } else if (admission || receipt.generation === session.generation) {
        // A cold view may only know the admission from our history lookup.
        // A subsequent admission always enters the live map first.
        blocked.set(task_id, receiptLabels[receipt.state]);
      }
    }
    const allowed = ready();
    const history = connection.status === "connected" && connection.negotiated.capabilities.includes("core");
    tasks.querySelectorAll<HTMLElement>(".task-actions[data-task-id]").forEach(row => {
      const id = row.dataset.taskId!;
      const node = nodes.get(id);
      let button = row.querySelector<HTMLButtonElement>(".task-cancel-open");
      const visible = node?.parent_task_id && live(node) && root?.state === "running";
      const disabled = !allowed || blocked.has(id) || (!known.has(id) && !history);
      if (button && button === document.activeElement && (!visible || disabled)) {
        const fallback = tasks.classList.contains("history-enabled") && row.querySelector<HTMLButtonElement>(".task-history-open");
        (fallback || tree.querySelector("summary")!).focus({ preventScroll: true });
      }
      if (!visible) {
        button?.remove();
        return;
      }
      if (!button) {
        button = element("button", "", "danger-outline task-cancel-open");
        button.onclick = event => {
          if (event.detail > 1 || button!.disabled) return;
          if (choice?.trigger === button) close();
          else void choose(id, button!);
        };
        row.append(button);
      }
      const label = blocked.get(id) ?? cancelExecution;
      const target = [label, taskLabel(root.tree_id, id, known.get(id)), id].join(" · ");
      if (button.textContent !== label) button.textContent = label;
      if (button.getAttribute("aria-label") !== target) button.setAttribute("aria-label", target);
      if (button.disabled !== disabled) button.disabled = disabled;
      const hint = !allowed ? t("需同步当前轮次并获得取消权限", "Sync the current turn and obtain cancellation permission")
        : !known.has(id) && !history ? t("缺少执行号及任务历史权限", "Missing execution number and task history permission") : target;
      if (button.title !== hint) button.title = hint;
    });
  }
  function updateBlockers() {
    return [...requests.values()].filter(r => r.state === "pending" || r.state === "verify" && !r.checked).map(({ params, notice }) => ({
      location: params.workspace + " · " + params.tree_id,
      target: { kind: "receipts" as const, workspace: params.workspace, tree: params.tree_id, row: () => notice },
      reason: t("请等待取消回执或在原会话的「通知与回执」中核实本次执行。",
        "Wait for the cancellation receipt or verify this execution in the original conversation’s Notifications and receipts."),
    }));
  }
  return Object.assign(update, { updateBlockers });
}
