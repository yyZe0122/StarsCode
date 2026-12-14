import type { createInteractions } from "./interactions";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { Capability, ConnectionState, WorkflowNodeState, WorkflowViewError } from "./types";
import { createProgressRows, invocationHistory, pendingSummary } from "./workflow-progress-rows";
import { WorkflowStream, type WorkflowPhase, type WorkflowSnapshot } from "./workflow-stream";
import "./workflow-progress.css";

export interface WorkflowControls {
  element: HTMLElement;
  update(snapshot: WorkflowSnapshot | undefined, refresh: () => void): void;
}

function outcome({ state, pending }: WorkflowSnapshot) {
  if (state.completed) return "工作流已完成";
  if (state.terminated) return "工作流已终止";
  if (pending) return pending.kind === "lost_run" ? "等待失租裁决" : "等待人工决策";
  if (state.in_flight) return "正在处理 · " + state.in_flight;
  if (state.complete_requested) return "已请求完成，等待本轮结算";
  if (state.can_complete) return "已满足完成条件";
  if (state.can_seed) return "可发布首轮种子";
  return state.run_id ? "恒星监督中" : "本轮已结束，工作流尚未结束";
}

function failure(error: WorkflowViewError) {
  const text = error.code === "not_found" ? "未找到此工作流，请核对项目与树 ID。普通会话没有执行图。"
    : error.code === "unsupported_command" ? "本次连接没有查看工作流进度的权限。"
    : error.code === "cursor_expired" ? "进度记录有缺口，请重新核实。"
    : "无法继续跟随工作流，请重新核实。";
  return [text, error.code, error.request_id && "请求 ID " + error.request_id].filter(Boolean).join(" · ");
}

function setText(target: HTMLElement, value: string) {
  if (target.textContent !== value) target.textContent = value;
}

export function createWorkflowProgress(session: ThreadSession,
  controls: WorkflowControls, interactions: ReturnType<typeof createInteractions>) {
  const trigger = document.querySelector<HTMLButtonElement>("#inspect-workflow")!;
  const panel = document.getElementById("workflow-progress")!;
  const dismiss = document.querySelector<HTMLButtonElement>("#workflow-close")!;
  const reload = document.querySelector<HTMLButtonElement>("#workflow-refresh")!;
  const body = document.getElementById("workflow-progress-body")!;
  const message = document.getElementById("workflow-follow")!;
  const title = document.getElementById("workflow-outcome")!;
  const budget = document.getElementById("workflow-budget")!;
  const identity = document.querySelector<HTMLDetailsElement>("#workflow-identity")!;
  const blocker = document.getElementById("workflow-blocker")!;
  const execution = document.getElementById("workflow-execution")!;
  const gate = document.getElementById("workflow-gate")!;
  const approval = gate.querySelector("button")!;
  if (controls) document.getElementById("workflow-progress-controls")!.append(controls.element);

  let stream: WorkflowStream | undefined;
  let snapshot: WorkflowSnapshot | undefined;
  let rows: ReturnType<typeof createProgressRows> | undefined;
  let history: ReturnType<typeof invocationHistory> | undefined;
  let connection: ConnectionState | undefined;
  let phase: WorkflowPhase = "reading";
  let error: WorkflowViewError | undefined;
  let writable: WorkflowSnapshot | undefined;
  let canRead = false;

  function allowed(name: Capability) {
    const state = session.connection;
    return state.status === "connected" && state.negotiated.capabilities.includes(name);
  }

  function refresh() {
    stream?.refresh();
  }

  function syncControls(value: WorkflowSnapshot | undefined, force = false) {
    if (!force && writable === value) return;
    writable = value;
    const owner = stream;
    const original = connection;
    const focused = document.activeElement;
    controls?.update(value, () => {
      if (owner === stream && original === connection && value === writable) refresh();
    });
    if (!panel.hidden && focused && !focused.isConnected) dismiss.focus({ preventScroll: true });
  }

  function clearHistory() {
    if (history?.section.contains(document.activeElement)) dismiss.focus({ preventScroll: true });
    history?.section.remove();
    history = undefined;
    body.hidden = !snapshot;
  }

  function visit(node: WorkflowNodeState, button: HTMLButtonElement) {
    if (!snapshot || !canRead || snapshot.nodes.get(node.node_id) !== node || !node.admission_seq) return;
    const position = body.scrollTop;
    history = invocationHistory(snapshot, node, () => {
      clearHistory();
      body.scrollTop = position;
      (button.disabled ? body : button).focus({ preventScroll: true });
    });
    body.hidden = true;
    panel.append(history.section);
    history.open();
    history.section.scrollIntoView({ block: "nearest" });
  }

  // A gate uses its root admission. Only the existing approval card can
  // inspect the full lineage or submit an answer.
  function gateCard(n: WorkflowNodeState) {
    const { root } = session;
    if (!snapshot || phase !== "following" || !allowed("human_interactions") || !session.caughtUp || !root
      || root.state !== "running" || root.tree_id !== snapshot.tree_id || root.run_id !== n.run_id || !n.interaction_id
      || root.start_seq !== n.admission_seq || root.tree_id !== n.task_id || snapshot.pending
      || !root.pending.some(p => p.id === n.interaction_id && p.kind === "approval" && p.task_id === n.task_id)) return;
    return interactions.approval(snapshot, n.interaction_id);
  }

  function syncGate() {
    const n = snapshot?.state.in_flight && snapshot.nodes.get(snapshot.state.in_flight);
    if (document.activeElement === approval && (!n || n.status !== "waiting" || !gateCard(n))) {
      body.focus({ preventScroll: true });
    }
    gate.hidden = !n || n.status !== "waiting";
    if (!n || n.status !== "waiting") return;
    const lost = snapshot?.pending?.kind === "lost_run";
    const card = gateCard(n);
    const tip = lost ? "旧轮已失租，不能应答此审批。"
      : !allowed("human_interactions") ? "请在有审批权限的客户端处理。"
      : card ? "在待处理卡片中选择允许本次以放行，或拒绝以要求修改。" : "等待当前轮与待审批卡片核实。";
    setText(gate.querySelector("p")!, `人工门 ${n.node_id} · 审批 #${n.interaction_id}。 ${tip}`);
    approval.hidden = !card;
    approval.onclick = () => {
      if (snapshot?.nodes.get(n.node_id) !== n) return;
      const open = gateCard(n);
      if (!open) return;
      open();
    };
  }

  function clearGraph() {
    if (body.contains(document.activeElement)) dismiss.focus({ preventScroll: true });
    clearHistory();
    rows = undefined;
    execution.replaceChildren();
    identity.open = false;
    identity.querySelector("div")!.replaceChildren();
    title.textContent = budget.textContent = "";
    blocker.replaceChildren();
    gate.hidden = true;
    gate.querySelector("p")!.textContent = "";
    approval.onclick = null;
    body.scrollTop = 0;
  }

  function render(view: WorkflowSnapshot | undefined, next: WorkflowPhase, problem?: WorkflowViewError) {
    const changed = snapshot !== view;
    const first = !snapshot && !!view;
    const top = body.getBoundingClientRect().top;
    const anchor = changed && view && !first && body.scrollTop > 0
      ? Array.from(execution.querySelectorAll(".progress-nodes > details")).find(row => row.getBoundingClientRect().bottom > top)
      : undefined;
    const offset = anchor?.getBoundingClientRect().top;
    snapshot = view;
    phase = next;
    error = problem;
    if (!view) {
      clearGraph();
    } else if (changed) {
      const { state, graph, head_seq, state_seq } = view;
      const { max_total_attempts, default_node_retries, max_reworks_per_edge } = graph.limits;
      setText(title, outcome(view));
      setText(budget, `总尝试已用 ${state.total_attempts} · 剩余 ${state.remaining_attempts}`);
      const ids = identity.querySelector("div")!;
      ids.replaceChildren(element("p", view.workspace), element("p", "树 ID"), element("code", view.tree_id),
        element("p", "Core 实例 ID"), element("code", view.instance_id),
        element("p", `树头 #${head_seq} · 图版本 #${state_seq}`),
        element("p", `初始总额 ${max_total_attempts} · 默认重试 ${default_node_retries} · 每边返工上限 ${max_reworks_per_edge}`),
        element("p", `终点 · ${graph.terminal_ids.join("、")}`));
      if (state.run_id) ids.append(element("p", "监督轮 ID"), element("code", state.run_id));
      if (state.in_flight) ids.append(element("p", "在途节点 · " + state.in_flight));
      if (state.can_seed) ids.append(element("p", "可发布首轮种子"));
      if (state.can_complete) ids.append(element("p", "可请求完成"));
      if (state.complete_requested) ids.append(element("p", "已请求完成"));
      blocker.replaceChildren(...(view.pending ? [pendingSummary(view.pending)] : []));
      if (!rows) {
        rows = createProgressRows(graph, visit);
        execution.replaceChildren(element("h3", `冻结执行图 · ${graph.nodes.length} 个节点 · ${graph.edges.length} 条边`),
          element("p", "展开节点可查看依赖、尝试和产物版本。取消当前轮不会终止工作流。", "progress-note"), rows.list);
      }
    }
    sync(changed);
    if (first) body.scrollTop = 0;
    if (anchor && offset !== undefined) body.scrollTop += anchor.getBoundingClientRect().top - offset;
    if (changed && view) session.markWorkflowTree(view.tree_id);
  }

  function sync(changed = false) {
    const connected = session.connection.status === "connected";
    const active = connected && phase === "following";
    if (snapshot) setText(trigger, active && snapshot.pending
      ? snapshot.pending.kind === "lost_run" ? "待裁决" : "待决策" : "工作流进度");
    const readable = active && allowed("task_history") && snapshot?.pending?.kind !== "lost_run";
    const disabled = !allowed("workflows_view") || phase === "reading";
    if (disabled && document.activeElement === reload) dismiss.focus({ preventScroll: true });
    reload.disabled = disabled;
    const status = { reading: "正在核实完整执行图…", opening: "正在订阅进度…", following: "跟随中",
      paused: "连接中断，进度暂停。", failed: "进度已停止。" }[phase];
    const lock = !active ? snapshot && "显示上次核实的进度" : session.deleteBlocked ? "删除中，操作已锁定"
      : !controls || !allowed("workflows_control") ? "进度只读" : "";
    const text = [error ? failure(error) : status, lock, snapshot && `图版本 #${snapshot.state_seq}`];
    setText(message, text.filter(Boolean).join(" · "));
    message.dataset.phase = phase;
    if (snapshot && (changed || canRead !== readable)) rows!.update(snapshot, readable);
    canRead = readable;
    identity.hidden = !snapshot;
    interactions.progress(active && allowed("workflows_view") ? snapshot : undefined);
    syncGate();
    syncControls(active && !session.deleteBlocked && allowed("workflows_control") ? snapshot : undefined);
    body.hidden = !!history || (!snapshot && (!controls || controls.element.hidden));
  }

  function close(restore = false) {
    if (!stream) return;
    stream.close();
    stream = undefined;
    snapshot = connection = undefined;
    interactions.progress(undefined);
    syncControls(undefined, true);
    clearGraph();
    trigger.setAttribute("aria-expanded", "false");
    setText(trigger, session.workflowTree ? "工作流进度" : "核实工作流");
    panel.hidden = true;
    if (restore) trigger.focus();
  }

  function update() {
    const { selectedTree, workspace } = session;
    trigger.hidden = !workspace || !selectedTree;
    if (!snapshot) setText(trigger, session.workflowTree ? "工作流进度" : "核实工作流");
    if (!stream) return;
    if (stream.workspace !== workspace || stream.tree_id !== selectedTree || session.isRemoved(selectedTree)
      || session.connection.status === "closed") return close();
    if (connection !== session.connection) {
      connection = session.connection;
      syncControls(undefined, true);
      clearHistory();
      stream.connectionChanged(connection);
    }
    sync();
  }

  trigger.onclick = () => {
    if (stream) {
      panel.scrollIntoView({ block: "start" });
      return dismiss.focus({ preventScroll: true });
    }
    panel.hidden = false;
    stream = new WorkflowStream(session.workspace, session.selectedTree, render);
    update();
    panel.scrollIntoView({ block: "start" });
    trigger.setAttribute("aria-expanded", "true");
    dismiss.focus({ preventScroll: true });
  };
  reload.onclick = () => stream?.refresh(true);
  dismiss.onclick = () => close(true);
  panel.onkeydown = event => {
    if (event.key !== "Escape" || event.defaultPrevented || event.isComposing || event.keyCode === 229
      || (event.target as Element).closest("details[open]")) return;
    event.preventDefault();
    if (!event.repeat) close(true);
  };
  return { update, close, refresh };
}
