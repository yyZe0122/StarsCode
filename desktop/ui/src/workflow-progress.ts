import type { createInspector } from "./inspector";
import { t, locale } from "./i18n";
import type { createInteractions } from "./interactions";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { Capability, ConnectionState, WorkflowNodeState, WorkflowRef, WorkflowViewError } from "./types";
import { createProgressRows, invocationHistory, pendingSummary } from "./workflow-progress-rows";
import { WorkflowStream, type WorkflowPhase, type WorkflowSnapshot } from "./workflow-stream";
import "./workflow-progress.css";

export interface WorkflowControls {
  element: HTMLElement;
  shortcuts: HTMLElement;
  updateReceipt(): void;
  update(snapshot: WorkflowSnapshot | undefined, refresh: () => void): void;
}

function outcome({ state, pending }: WorkflowSnapshot) {
  if (state.completed) return t("群星系统已完成", "Workflow completed");
  if (state.terminated) return t("群星系统已终止", "Workflow terminated");
  if (pending) return pending.kind === "lost_run" ? t("执行中断 · 待核实", "Interrupted · Check results") : t("等待人工决策", "Awaiting a human decision");
  if (state.in_flight) return t("正在处理 · ", "Processing · ") + state.in_flight;
  if (state.complete_requested) return t("已请求完成，等待本轮结算", "Completion requested. Waiting for this turn to finish");
  if (state.can_complete) return t("已满足完成条件", "Ready to complete");
  if (state.can_seed) return t("可发布首轮种子", "First turn can publish the seed");
  return state.run_id ? t("恒星监督中", "Star supervising") : t("本轮已结束，群星系统尚未结束", "Turn ended. Workflow still active");
}

function failure(error: WorkflowViewError) {
  const text = error.code === "not_found" ? t("未找到此群星系统，请核对项目与树 ID。普通会话没有执行图。",
    "Workflow not found. Check the project and tree ID. Regular conversations have no execution graph.")
    : error.code === "unsupported_command" ? t("本次连接没有查看群星进度的权限。", "This connection cannot view workflow progress.")
    : error.code === "cursor_expired" ? t("进度记录有缺口，请重新核实。", "Gap in progress history. Check again.")
    : t("无法继续跟随群星系统，请重新核实。", "Live workflow updates stopped. Check again.");
  return [text, error.code, error.request_id && t("请求 ID ", "Request ID ") + error.request_id].filter(Boolean).join(" · ");
}

function setText(target: HTMLElement, value: string) {
  if (target.textContent !== value) target.textContent = value;
}

export function createWorkflowProgress(session: ThreadSession,
  controls: WorkflowControls, interactions: ReturnType<typeof createInteractions>,
  onFollow: (snapshot: WorkflowSnapshot) => void, drawer: ReturnType<typeof createInspector>,
  reference: (tree: string) => WorkflowRef | undefined, useChain: (ref: WorkflowRef) => void) {
  const trigger = document.querySelector<HTMLButtonElement>("#inspect-workflow")!;
  function triggerLabel(label: string) {
    setText(trigger, label + " ›");
  }
  const panel = document.getElementById("workflow-progress")!;
  const dismiss = document.getElementById("runs-title")!;
  const changes = document.querySelector<HTMLButtonElement>("#workflow-diff")!;
  const actionStatus = document.getElementById("workflow-action-status")!;
  const repeat = document.querySelector<HTMLButtonElement>("#workflow-repeat")!;
  changes.onclick = () => drawer.openChanges(changes);
  repeat.onclick = () => {
    const ref = reference(session.selectedTree);
    if (ref && snapshot && (snapshot.state.completed || snapshot.state.terminated) && !repeat.disabled) useChain(ref);
  };
  const reload = document.querySelector<HTMLButtonElement>("#workflow-refresh")!;
  const body = document.getElementById("workflow-progress-body")!;
  const message = document.getElementById("workflow-follow")!;
  const title = document.getElementById("workflow-outcome")!;
  const budget = document.getElementById("workflow-budget")!;
  const identity = document.querySelector<HTMLDetailsElement>("#workflow-identity")!;
  const blocker = document.getElementById("workflow-blocker")!;
  const failureDetails = element("button", t("查看失败详情", "View failure details"), "quiet");
  const execution = document.getElementById("workflow-execution")!;
  const gate = document.getElementById("workflow-gate")!;
  const approval = gate.querySelector("button")!;
  if (controls) document.getElementById("workflow-progress-controls")!.append(controls.element);

  let stream: WorkflowStream | undefined;
  let snapshot: WorkflowSnapshot | undefined;
  let followed: WorkflowSnapshot | undefined;
  let rows: ReturnType<typeof createProgressRows> | undefined;
  let history: ReturnType<typeof invocationHistory> | undefined;
  let connection: ConnectionState | undefined;
  let phase: WorkflowPhase = "reading";
  let error: WorkflowViewError | undefined;
  let writable: WorkflowSnapshot | undefined;
  let canRead = false;
  let displayedDrivers = session.root?.taskDrivers;
  let displayedAgent = session.currentAgent;
  let displayedRun = session.root?.run_id;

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
    const focused = panel.contains(document.activeElement) && document.activeElement;
    controls?.update(value, () => {
      if (owner === stream && original === connection && value === writable) refresh();
    });
    if (!panel.hidden && focused && !focused.isConnected && document.activeElement === document.body) dismiss.focus({ preventScroll: true });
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
      (button.disabled || !button.isConnected ? body : button).focus({ preventScroll: true });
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
    if (!snapshot || phase !== "following" || !allowed("core") || !session.caughtUp || !root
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
    const tip = lost ? t("原执行进程已断开，此审批无法继续。", "The original process disconnected. This approval is no longer available.")
      : !allowed("core") ? t("请在有审批权限的客户端处理。", "Use a client with approval permission.")
      : card ? t("在待处理卡片中选择允许本次以放行，或拒绝以要求修改。",
        "On the Pending card, choose “Allow once” to proceed or “Deny” to request changes.") : t("等待当前轮与待审批卡片核实。", "Waiting for the current turn and approval card to sync.");
    setText(gate.querySelector("p")!, (locale === "zh-CN"
      ? `人工门 ${n.node_id} · 审批 #${n.interaction_id}。 ${tip}`
      : `Human gate ${n.node_id} · Approval #${n.interaction_id}. ${tip}`));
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
      const used = state.total_attempts.toLocaleString(locale);
      const remaining = state.remaining_attempts.toLocaleString(locale);
      setText(budget, locale === "zh-CN" ? `总尝试已用 ${used} · 剩余 ${remaining}` : `Attempts used ${used} · Remaining ${remaining}`);
      const total = max_total_attempts.toLocaleString(locale);
      const ids = identity.querySelector("div")!;
      ids.replaceChildren(element("p", view.workspace), element("p", t("树 ID", "Tree ID")), element("code", view.tree_id),
        element("p", t("Core 实例 ID", "Core instance ID")), element("code", view.instance_id),
        element("p", (locale === "zh-CN"
          ? `树头 #${head_seq} · 图版本 #${state_seq}`
          : `Tree head #${head_seq} · Graph version #${state_seq}`)),
        element("p", (locale === "zh-CN"
          ? `初始总额 ${total} · 默认重试 ${default_node_retries} · 每边返工上限 ${max_reworks_per_edge}`
          : `Initial total ${total} · Default retries ${default_node_retries} · Rework limit per edge ${max_reworks_per_edge}`)),
        element("p", (locale === "zh-CN"
          ? `终点 · ${graph.terminal_ids.join("、")}`
          : `Terminals · ${graph.terminal_ids.join(", ")}`)));
      const ref = reference(view.tree_id);
      if (ref) ids.append(element("p", t("群星 ID", "Workflow ID")), element("code", ref.workflow_id),
        element("p", t("模板版本", "Template revision")), element("code", ref.revision));
      if (state.run_id) ids.append(element("p", t("监督轮 ID", "Supervision turn ID")), element("code", state.run_id));
      if (state.in_flight) ids.append(element("p", t("在途节点 · ", "Active node · ") + state.in_flight));
      if (state.can_seed) ids.append(element("p", t("可发布首轮种子", "First turn can publish the seed")));
      if (state.can_complete) ids.append(element("p", t("可请求完成", "Can request completion")));
      if (state.complete_requested) ids.append(element("p", t("已请求完成", "Completion requested")));
      const pending = view.pending;
      const failed = pending?.kind === "needs_decision" && pending.reason === "node_retries_exhausted" && pending.node_id
        ? view.nodes.get(pending.node_id) : undefined;
      failureDetails.onclick = failed ? () => visit(failed, failureDetails) : null;
      blocker.replaceChildren(...(pending ? [pendingSummary(pending, controls.shortcuts, failed?.admission_seq ? failureDetails : undefined)] : []));
      if (!rows) {
        rows = createProgressRows(graph, visit, session);
        execution.replaceChildren(element("h3", (locale === "zh-CN"
          ? `冻结执行图 · ${graph.nodes.length} 个节点 · ${graph.edges.length} 条边`
          : `Frozen execution graph · Nodes ${graph.nodes.length} · Edges ${graph.edges.length}`)),
          element("p", t("展开节点可查看依赖、尝试和产物版本。取消当前轮不会终止群星系统。",
            "Expand a node to see dependencies, attempts and artifact versions. Canceling this turn leaves the workflow active."), "progress-note"), rows.list);
      }
    }
    sync(changed);
    if (first) body.scrollTop = 0;
    if (anchor && offset !== undefined) body.scrollTop += anchor.getBoundingClientRect().top - offset;
    if (changed && view) session.markWorkflowTree(view.tree_id);
    if (view && next === "following" && view !== followed) {
      followed = view;
      onFollow(view);
    }
  }

  function sync(changed = false) {
    const entry = session.sessions?.items.get(session.selectedTree);
    const chain = reference(session.selectedTree);
    const label = entry && "title" in entry ? entry.title : session.selectedTree.slice(0, 8);
    setText(dismiss, [label, chain?.workflow_id].filter(Boolean).join(" · "));
    dismiss.title = dismiss.textContent!;
    changes.disabled = !session.allows("workspace_diff");
    repeat.hidden = !snapshot || !snapshot.state.completed && !snapshot.state.terminated;
    repeat.disabled = !chain || !session.allows("workflow_start");
    repeat.title = !chain ? t("请刷新项目核对原星链。", "Refresh the project to verify the original chain.") : chain.workflow_id;
    const connected = session.connection.status === "connected";
    const active = connected && phase === "following";
    actionStatus.hidden = !active || !snapshot || !repeat.hidden;
    setText(actionStatus, actionStatus.hidden ? "" : session.caughtUp && session.root!.pending.length
      ? t("等待审批或回答", "Waiting for approval or a reply") : outcome(snapshot!));
    triggerLabel(active && snapshot?.pending
      ? snapshot.pending.kind === "lost_run" ? t("待裁决", "Resolution pending") : t("待决策", "Decision pending") : t("群星进度", "Workflow progress"));
    const readable = active && allowed("core") && snapshot?.pending?.kind !== "lost_run";
    const disabled = !allowed("workflows") || phase === "reading";
    if (disabled && document.activeElement === reload) dismiss.focus({ preventScroll: true });
    reload.disabled = disabled;
    const status = { reading: t("正在核实完整执行图…", "Checking the full execution graph…"), opening: t("正在订阅进度…", "Subscribing to progress updates…"), following: t("跟随中", "Following"),
      paused: t("连接中断，进度暂停。", "Disconnected. Progress updates paused."), failed: t("进度已停止。", "Progress updates stopped.") }[phase];
    const lock = !active ? snapshot && t("显示上次核实的进度", "Showing last verified progress") : session.deleteBlocked ? t("删除中，操作已锁定", "Deletion in progress. Actions locked")
      : !controls || !allowed("workflows") ? t("进度只读", "Read-only progress") : "";
    const text = [error ? failure(error) : status, lock, snapshot && (locale === "zh-CN" ? `图版本 #${snapshot.state_seq}` : `Graph version #${snapshot.state_seq}`)];
    setText(message, text.filter(Boolean).join(" · "));
    message.dataset.phase = phase;
    const drivers = session.root?.taskDrivers;
    const agent = session.currentAgent;
    if (snapshot && (changed || canRead !== readable || displayedDrivers !== drivers
      || displayedAgent !== agent || displayedRun !== session.root?.run_id)) {
      rows!.update(snapshot, readable);
      displayedDrivers = drivers;
      displayedAgent = agent;
      displayedRun = session.root?.run_id;
    }
    canRead = readable;
    failureDetails.disabled = !readable;
    identity.hidden = !snapshot;
    interactions.progress(active && allowed("workflows") ? snapshot : undefined);
    syncGate();
    syncControls(active && !session.deleteBlocked && allowed("workflows") ? snapshot : undefined);
    body.hidden = !!history || (!snapshot && (!controls || controls.element.hidden));
  }

  function release() {
    if (!stream) return;
    stream.close();
    stream = undefined;
    followed = snapshot = connection = undefined;
    interactions.progress(undefined);
    syncControls(undefined, true);
    clearGraph();
    actionStatus.hidden = repeat.hidden = true;
  }

  function update() {
    const { selectedTree, workspace } = session;
    controls.updateReceipt();
    const selected = !!workspace && !!selectedTree && session.workflowTree && !session.isRemoved(selectedTree);
    trigger.hidden = !selected || !allowed("workflows");
    panel.hidden = !selected;
    if (stream && (!selected || !stream.owns(workspace, selectedTree) || session.connection.status === "closed"
      || session.connection.status === "connected" && (!allowed("workflows")
        || snapshot && snapshot.instance_id !== session.connection.negotiated.instance_id))) release();
    if (!selected) return;
    if (!stream && allowed("workflows")) stream = new WorkflowStream(workspace, selectedTree, render);
    if (!stream) {
      message.textContent = t("连接具备工作流权限的 Core 后可查看进度。", "Connect with workflow access to see progress.");
      dismiss.textContent = selectedTree;
      body.hidden = true;
      reload.disabled = changes.disabled = true;
      return;
    }
    if (connection !== session.connection) {
      connection = session.connection;
      syncControls(undefined, true);
      clearHistory();
      stream.connectionChanged(connection);
    }
    sync();
  }

  function open() {
    update();
    if (!stream) return;
    if (phase === "failed") stream.refresh(true);
    drawer.hide(false, false);
    dismiss.focus({ preventScroll: true });
  }

  trigger.onclick = () => open();
  reload.onclick = () => stream?.refresh(true);
  return { update, refresh, open };
}
