import { cancel_task, root_view, type WriteGuard } from "./bridge";
import type { ProjectedRoot } from "./projection";
import type { ThreadSession } from "./session";
import { readCall } from "./task-cancel-history";
import { element } from "./turn";
import type { BridgeError, CancelTaskParams, TreeNode } from "./types";
import "./task-cancel.css";

function live(node: TreeNode) {
  return ["admitted", "queued", "running", "waiting"].includes(node.state);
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
  label: "请求中…" | "已请求取消" | "请核实";
  notice?: HTMLElement;
}

export function createTaskCancel(session: ThreadSession): () => void {
  const tasks = document.getElementById("tasks")!;
  const notices = document.getElementById("interaction-receipts")!;
  const tree = document.querySelector<HTMLDetailsElement>("#task-card")!;
  const card = element("section", "", "task-cancel-card");
  const title = element("h2", "取消这次子任务？");
  title.id = "task-cancel-title";
  card.setAttribute("aria-labelledby", title.id);
  const scope = element("div");
  scope.id = "task-cancel-scope";
  card.setAttribute("aria-describedby", scope.id);
  const run = element("code");
  const path = element("code");
  const status = element("p");
  status.setAttribute("role", "status");
  const keep = element("button", "返回任务树");
  const confirm = element("button", "确认取消本次调用");
  const actions = element("div", "", "line");
  actions.append(keep, confirm);
  scope.append(element("p", "轮次 ID"), run, element("p", "任务路径"), path, status,
    element("p", "只取消本次调用及其所有活动后代。父任务和兄弟分支继续运行。"));
  card.append(title, scope, actions);
  let origin: HTMLButtonElement;

  const requests = new Map<string, Receipt>();
  let choice: { current: () => boolean; guard: WriteGuard; params?: CancelTaskParams } | undefined;

  function ready() {
    const { connection, root } = session;
    return !session.deleteBlocked && connection.status === "connected" && connection.negotiated.capabilities.includes("task_cancel")
      && session.caughtUp && root?.tree_id === session.selectedTree && root.state === "running";
  }

  function close() {
    choice = undefined;
    if (card.contains(document.activeElement)) (origin.isConnected ? origin : tree.querySelector("summary")!).focus({ preventScroll: true });
    card.remove();
  }
  keep.onclick = close;
  card.onkeydown = event => {
    if (event.key !== "Escape" || event.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    close();
  };
  tree.addEventListener("toggle", () => { if (!tree.open) close(); });
  tasks.addEventListener("click", event => {
    if (choice && (event.target as Element).closest(".task-history-open")) close();
  });

  async function choose(task_id: string, button: HTMLButtonElement) {
    const { connection, generation, workspace, root } = session;
    if (connection.status !== "connected" || !root || !ready() || !tree.open) return;
    close();
    origin = button;
    const route = pathTo(root, task_id);
    if (!route) return;
    const { tree_id, run_id, head_seq, start_seq } = root;
    const target = { workspace, tree_id, run_id, task_id };
    const known = session.admission.get(task_id);
    if (!known && !connection.negotiated.capabilities.includes("task_history")) return;

    // Updates to unrelated nodes and output may advance the head. A new
    // admission, even on the same node in the same run, invalidates the choice.
    const sameCall = () => ready()
      && session.connection === connection && session.generation === generation && session.workspace === workspace
      && session.root?.tree_id === tree_id && session.root.run_id === run_id
      && session.admission.get(task_id) === known && pathTo(session.root, task_id) === route;
    const current = (): boolean => choice?.current === current && tree.open && card.isConnected && sameCall();
    choice = { current, guard: { ack: connection.negotiated, current: sameCall } };
    run.textContent = run_id;
    path.textContent = route;
    status.textContent = "正在核实本次调用…";
    confirm.disabled = true;
    button.closest(".task")!.after(card);
    keep.focus({ preventScroll: true });
    card.scrollIntoView({ block: "nearest" });

    let admission_seq = known;
    if (!known) {
      const result = await readCall({ ...target, head_seq }, current).catch(() => undefined);
      if (!current()) return;
      if (!result || result.status) {
        status.textContent = result?.status || "无法核实本次调用，请返回任务树重试。";
        return;
      }
      admission_seq = result.admission;
    }
    if (typeof admission_seq !== "string" || !/^[1-9]\d*$/.test(admission_seq)
      || BigInt(admission_seq) <= BigInt(start_seq) || BigInt(admission_seq) > BigInt(head_seq)) {
      status.textContent = "准入序号与当前轮次不符，无法取消。";
      return;
    }
    const params = { ...target, admission_seq };
    const request = requests.get(key(params));
    status.textContent = `本次准入 #${admission_seq}` + (request ? ` · ${request.label}` : "");
    if (request) {
      request.generation = generation;
      update();
      return;
    }
    choice.params = params;
    confirm.disabled = false;
  }

  // A failed or missing receipt can arrive after completion, a new admission,
  // or a view change. Keep it attached to the original call, never the row.
  function problem(receipt: Receipt, error: BridgeError | null) {
    const { params } = receipt;
    const { run_id, task_id, admission_seq } = params;
    const message = error?.code === "not_found" ? "未找到仍开放的调用，请核实任务状态。"
      : error?.code === "run_unresolved" ? "取消结果未知，请勿重复取消。"
      : "未能确认取消请求，请先核实。";
    const note = element("div", "", "task-cancel-notice");
    const result = element("p", message);
    result.setAttribute("role", "status");
    const check = element("button", "核实调用", "quiet");
    const detail = element("details");
    detail.append(element("summary", `子任务 #${admission_seq}`), "轮次 ID", element("code", run_id),
      "任务 ID", element("code", task_id));
    note.append(detail, result);
    const id = error?.request_id;
    if (typeof id === "string" && /^[A-Za-z0-9_.:-]{1,64}$/.test(id)) note.append("请求 ID", element("code", id));
    const progress = element("p");
    progress.setAttribute("role", "status");
    note.append(check, progress);
    receipt.notice = note;
    receipt.label = "请核实";
    notices.append(note);

    if (error?.code === "write_not_submitted") {
      result.textContent = "取消请求未提交。请核对当前连接和任务，再重新确认。";
      check.textContent = "知道了，恢复操作";
      check.onclick = () => {
        note.remove();
        requests.delete(key(params));
        update();
      };
      return;
    }

    check.onclick = async () => {
      const { connection, generation, root } = session;
      if (connection.status !== "connected" || !root || root.tree_id !== params.tree_id || !session.caughtUp) {
        progress.textContent = "请先连接并等待任务树同步。";
        return;
      }
      const current = () => connection === session.connection && generation === session.generation
        && session.root?.run_id === root.run_id && session.caughtUp;
      if (check.ariaBusy === "true") return;
      check.ariaBusy = "true";
      progress.textContent = "正在核实…";
      try {
        if (connection.negotiated.capabilities.includes("task_history")) {
          const call = await readCall({ ...params, head_seq: root.head_seq }, current);
          if (current() && call) progress.textContent = `截至 #${root.head_seq} · ${call.status || "未见终态"}`;
          else progress.textContent = "无法核实原调用。";
        } else {
          const view = await root_view({ params: { workspace: params.workspace, tree_id: params.tree_id } });
          if (current()) progress.textContent = `截至 #${view.head_seq} · ` +
            (view.run_id !== run_id || view.state !== "running"
              ? "原轮次已结束。" : "原轮次仍在运行，当前连接无法读取单次调用历史。");
        }
      } catch {
        progress.textContent = "核实失败，请稍后重试。";
      } finally {
        if (!current()) progress.textContent = "";
        check.ariaBusy = "false";
      }
    };
  }

  confirm.onclick = async () => {
    const params = choice?.params;
    if (!choice?.current() || !params || requests.has(key(params))) return close();
    const { guard } = choice;
    const receipt: Receipt = { params, generation: session.generation, label: "请求中…" };
    requests.set(key(params), receipt);
    close();
    update();
    try {
      await cancel_task({ params, ...guard });
      receipt.label = "已请求取消";
    } catch (error) {
      if (!session.isRemoved(params.tree_id)) problem(receipt, error as BridgeError | null);
    }
    update();
  };

  function update() {
    if (choice && !choice.current()) close();
    const { connection } = session;
    const root: ProjectedRoot | null = session.root;
    const nodes = new Map<string, TreeNode>();
    const known = session.admission;
    const blocked = new Map<string, string>();
    // The projection is in parent-first order, including collapsed branches.
    for (const node of root?.tree_state ?? []) {
      nodes.set(node.task_id, node);
      if (root?.cancelRequests?.has(node.task_id) || blocked.has(node.parent_task_id)) {
        blocked.set(node.task_id, "已请求取消");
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
        if (receipt.label === "已请求取消") requests.delete(id);
      } else if (admission || receipt.generation === session.generation) {
        // A cold view may only know the admission from our history lookup.
        // A subsequent admission always enters the live map first.
        blocked.set(task_id, receipt.label);
      }
    }
    const allowed = ready();
    const history = connection.status === "connected" && connection.negotiated.capabilities.includes("task_history");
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
        button = element("button", "", "quiet task-cancel-open");
        button.onclick = () => void choose(id, button!);
        row.append(button);
      }
      const label = blocked.get(id) ?? "取消调用…";
      if (button.textContent !== label) {
        button.textContent = label;
        button.setAttribute("aria-label", `${label} · 任务 ${id}`);
      }
      if (button.disabled !== disabled) button.disabled = disabled;
      const hint = !allowed ? "需同步当前轮次并获得取消权限"
        : !known.has(id) && !history ? "缺少准入序号及任务历史权限" : `${label} · ${id}`;
      if (button.title !== hint) button.title = hint;
    });
  }
  return update;
}
