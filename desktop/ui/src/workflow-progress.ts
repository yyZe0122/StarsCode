import type { createInspector } from "./inspector";
import { t, locale } from "./i18n";
import type { createInteractions } from "./interactions";
import type { ThreadSession } from "./session";
import { iconButton, starIcon } from "./star-icons";
import { element } from "./turn";
import type { Capability, ConnectionState, WorkflowNodeState, WorkflowRef, WorkflowRunState, WorkflowSessionSummary, WorkflowViewError } from "./types";
import { createProgressRows, invocationHistory, pendingSummary } from "./workflow-progress-rows";
import { workflowDecisionReasons } from "./workflow-view-types";
import { WorkflowStream, type WorkflowPhase, type WorkflowSnapshot } from "./workflow-stream";
import "./workflow-progress.css";

export interface WorkflowControls {
  element: HTMLElement;
  shortcuts: HTMLElement;
  updateReceipt(): void;
  update(snapshot: WorkflowSnapshot | undefined, refresh: () => void): void;
}

const seedAvailable = t("恒星可发布种子", "The star can publish the seed");

function outcome({ state, pending, nodes }: WorkflowSnapshot) {
  if (state.completed) {
    const a = state.acceptance;
    if (!a) return t("群星系统已完成", "Workflow completed");
    if (a.failed) return t("已完成 · 验收未通过", "Completed · Acceptance failed");
    if (a.unverified) return t("已完成 · 有待验证", "Completed · Verification pending");
    return t("已完成 · 已核实", "Completed · Verified");
  }
  if (state.terminated) return t("群星系统已终止", "Workflow terminated");
  if (pending?.reason === "supervisor_request" || pending?.reason === "write_unconfirmed") return workflowDecisionReasons[pending.reason];
  if (pending) return pending.kind === "lost_run" ? t("执行中断 · 待核实", "Interrupted · Check results") : t("等待人工决策", "Awaiting a human decision");
  if (state.in_flight) {
    const current = nodes.get(state.in_flight)!;
    const action = current.status === "waiting" ? t("待审批 · ", "Pending approval · ")
      : current.cancel_requested ? t("正在取消 · ", "Cancelling · ") : t("正在处理 · ", "Processing · ");
    return action + state.in_flight;
  }
  if (state.complete_requested) return t("正在汇总", "Finalizing");
  if (state.can_complete) return t("已满足完成条件", "Ready to complete");
  if (state.can_seed) return seedAvailable;
  return state.run_id ? t("恒星监督中", "Star supervising") : t("本轮已结束，群星系统尚未结束", "Turn ended. Workflow still active");
}

function acceptanceSummary({ strict_acceptance, acceptance: a }: WorkflowRunState) {
  const items: string[] = [];
  if (strict_acceptance) items.push(t("严格验收", "Strict acceptance"));
  if (a) {
    items.push(t(`已核实 ${a.verified}`, `Verified ${a.verified}`), t(`有待验证 ${a.unverified}`, `Unverified ${a.unverified}`),
      t(`未通过 ${a.failed}`, `Failed ${a.failed}`));
    if (a.accepted_gaps) items.push(t("已接受缺口", "Gaps accepted"));
  }
  return items.join(" · ");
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
  reference: (tree: string) => WorkflowRef | undefined, useChain: (ref: WorkflowRef, workspace: string, name?: string) => void,
  summary?: (tree: string) => WorkflowSessionSummary | undefined, showTasks?: (view?: WorkflowSnapshot) => void) {
  const trigger = document.querySelector<HTMLButtonElement>("#inspect-workflow")!;
  function triggerLabel(label: string) {
    setText(trigger, label + " ›");
  }
  const panel = document.getElementById("workflow-progress")!;
  const toggle = document.querySelector<HTMLButtonElement>("#workflow-toggle")!;
  const caption = element("span");
  toggle.append(starIcon("chevron"), caption);
  function expand(open: boolean) {
    panel.hidden = !open;
    toggle.setAttribute("aria-expanded", String(open));
    trigger.setAttribute("aria-expanded", String(open));
    toggle.title = open ? t("收起工作流进度", "Collapse workflow progress") : t("展开工作流进度", "Expand workflow progress");
    toggle.setAttribute("aria-label", toggle.title);
  }
  expand(false);
  toggle.onclick = () => expand(panel.hidden);
  const dismiss = document.getElementById("runs-title")!;
  const changes = iconButton(document.querySelector("#workflow-diff")!, "diff", t("文件差异", "File changes"));
  const actionStatus = document.querySelector<HTMLButtonElement>("#workflow-action-status")!;
  actionStatus.onclick = () => {
    const pending = document.getElementById("pending-view")!;
    if (pending.hidden) document.getElementById("inspect-pending")!.click();
    else pending.focus();
  };
  const repeat = document.querySelector<HTMLButtonElement>("#workflow-repeat")!;
  changes.onclick = () => drawer.openChanges(changes);
  repeat.onclick = () => {
    const ref = reference(session.selectedTree);
    if (ref && snapshot && (snapshot.state.completed || snapshot.state.terminated) && !repeat.disabled) {
      useChain(ref, session.workspace, summary?.(session.selectedTree)?.workflow_name);
    }
  };
  const reload = iconButton(document.querySelector("#workflow-refresh")!, "refresh", t("重新核实进度", "Check progress again"));
  const body = document.getElementById("workflow-progress-body")!;
  const message = document.getElementById("workflow-follow")!;
  const title = document.getElementById("workflow-outcome")!;
  const brief = document.getElementById("workflow-summary")!;
  const acceptance = document.getElementById("workflow-acceptance")!;
  const budget = document.getElementById("workflow-budget")!;
  const identity = document.querySelector<HTMLDetailsElement>("#workflow-identity")!;
  const blocker = document.getElementById("workflow-blocker")!;
  const failureDetails = element("button", t("查看失败详情", "View failure details"), "quiet");
  const execution = document.getElementById("workflow-execution")!;
  const details = document.querySelector<HTMLDetailsElement>("#workflow-execution-details")!;
  const executionTitle = document.getElementById("workflow-execution-title")!;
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
    expand(true);
    if (history) clearHistory();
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
    gate.hidden = !n || n.status !== "waiting" || !!snapshot?.pending;
    if (!n || gate.hidden) return;
    const card = gateCard(n);
    const tip = !allowed("core") ? t("请在有审批权限的客户端处理。", "Use a client with approval permission.")
      : card ? t("待审批", "Pending approval") : t("等待当前轮与待审批卡片核实。", "Waiting for the current turn and approval card to sync.");
    setText(gate.querySelector("p")!, n.node_id + " · " + tip);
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
    rows?.route.remove();
    rows = undefined;
    execution.replaceChildren();
    details.open = false;
    brief.hidden = acceptance.hidden = true;
    delete brief.dataset.result;
    delete title.dataset.result;
    brief.textContent = acceptance.textContent = executionTitle.textContent = "";
    identity.open = false;
    identity.querySelector("div")!.replaceChildren();
    title.textContent = budget.textContent = "";
    blocker.replaceChildren();
    blocker.hidden = true;
    gate.hidden = true;
    gate.querySelector("p")!.textContent = "";
    approval.onclick = null;
    body.scrollTop = 0;
  }

  function render(view: WorkflowSnapshot | undefined, next: WorkflowPhase, problem?: WorkflowViewError) {
    const changed = snapshot !== view;
    session.notifications?.graph(next === "following" ? view : undefined, changed && phase === "following");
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
      const a = state.acceptance;
      const current = state.in_flight ? view.nodes.get(state.in_flight) : undefined;
      const warning = a?.unverified || view.pending || current?.status === "waiting" || current?.cancel_requested;
      title.dataset.result = brief.dataset.result = a?.failed ? "failed" : warning
        ? "warning" : state.completed ? "done" : state.terminated ? "stopped" : state.run_id ? "running" : "";
      setText(brief, outcome(view) + (a?.accepted_gaps ? t(" · 已接受缺口", " · Gaps accepted") : ""));
      setText(acceptance, acceptanceSummary(state));
      acceptance.hidden = !acceptance.textContent;
      const planets = graph.nodes.filter(n => n.kind === "planet");
      const valid = planets.filter(n => view.nodes.get(n.node_id)!.valid).length;
      setText(executionTitle, t(`执行细节 · ${valid}/${planets.length} 个行星结果有效`,
        `Execution details · ${valid}/${planets.length} valid planet results`));
      const used = state.total_attempts.toLocaleString(locale);
      const remaining = state.remaining_attempts.toLocaleString(locale);
      const followup = state.followup_attempts?.toLocaleString(locale);
      const spent = t(`总尝试已用 ${used}`, `Attempts used ${used}`);
      const detail = followup ? t(`（含只读补查 ${followup}）`, ` (read-only follow-ups · ${followup})`) : "";
      setText(budget, spent + detail + t(` · 剩余 ${remaining}`, ` · Remaining ${remaining}`));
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
      if (state.can_seed) ids.append(element("p", seedAvailable));
      if (state.can_complete) ids.append(element("p", t("可请求完成", "Can request completion")));
      if (state.complete_requested) ids.append(element("p", t("已请求完成", "Completion requested")));
      const pending = view.pending;
      blocker.hidden = !pending;
      const failed = pending?.kind === "needs_decision" && pending.node_id
        && ["node_retries_exhausted", "write_unconfirmed", "no_progress"].includes(pending.reason)
        ? view.nodes.get(pending.node_id) : undefined;
      setText(failureDetails, failed?.status === "failed" ? t("查看失败详情", "View failure details") : t("查看本次执行记录", "View execution history"));
      failureDetails.onclick = failed ? () => visit(failed, failureDetails) : null;
      blocker.replaceChildren(...(pending ? [pendingSummary(pending, controls.shortcuts, failed?.admission_seq ? failureDetails : undefined)] : []));
      if (!rows) {
        rows = createProgressRows(graph, visit, session, details);
        details.before(rows.route);
        execution.replaceChildren(rows.list);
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
    const row = summary?.(session.selectedTree);
    const label = row?.title ?? (entry && "title" in entry ? entry.title : t("群星会话", "Stars conversation"));
    setText(dismiss, label);
    dismiss.title = [label, row?.workflow_name, session.workspace].filter(Boolean).join(" · ");
    changes.disabled = !session.allows("workspace_diff");
    repeat.hidden = !snapshot || !snapshot.state.completed && !snapshot.state.terminated;
    repeat.disabled = !chain || !session.allows("workflow_start") || session.worktreeCleaned;
    repeat.title = !chain ? t("请刷新项目核对原星链。", "Refresh the project to verify the original chain.")
      : session.worktreeCleaned ? t("工作树已清理，只能查看。", "Cleaned worktree. Read-only.")
      : !session.allows("workflow_start") ? t("需要启动权限。", "Launch permission required.")
      : row?.workflow_name ?? t("准备同类任务", "Prepare a similar task");
    const connected = session.connection.status === "connected";
    const active = connected && phase === "following";
    const root = session.root;
    panel.classList.toggle("following", active);
    panel.classList.toggle("executing", active && !snapshot?.pending && !!snapshot?.state.run_id && session.caughtUp
      && !!root && root.run_id === snapshot.state.run_id && root.state === "running" && !root.pending.length);
    reload.setAttribute("aria-busy", String(connected && (phase === "reading" || phase === "opening")));
    brief.hidden = !active || !snapshot;
    setText(caption, error ? t("进度中断", "Progress paused") : t("进度", "Progress"));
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
    const text = [error ? failure(error) : status, lock];
    message.hidden = active && !error && !lock;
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
    const current = active && allowed("workflows") ? snapshot : undefined;
    interactions.progress(current);
    showTasks?.(current);
    syncGate();
    actionStatus.hidden = !active || !snapshot || !!snapshot.pending || !repeat.hidden || !gate.hidden
      || !session.caughtUp || !session.root?.pending.length;
    syncControls(active && !session.deleteBlocked && !session.worktreeCleaned && !session.root?.archived_at
      && allowed("workflows") ? snapshot : undefined);
    body.hidden = !!history || (!snapshot && (!controls || controls.element.hidden));
  }

  function release() {
    if (!stream) return;
    stream.close();
    expand(false);
    panel.classList.remove("following");
    panel.classList.remove("executing");
    reload.setAttribute("aria-busy", "false");
    stream = undefined;
    followed = snapshot = connection = undefined;
    interactions.progress(undefined);
    showTasks?.();
    syncControls(undefined, true);
    clearGraph();
    actionStatus.hidden = repeat.hidden = true;
  }

  function update() {
    const { selectedTree, workspace } = session;
    controls.updateReceipt();
    const selected = !!workspace && !!selectedTree && session.workflowTree && !session.isRemoved(selectedTree);
    trigger.hidden = !selected || !allowed("workflows");
    toggle.disabled = !selected || !allowed("workflows");
    if (stream && (!selected || !stream.owns(workspace, selectedTree) || session.connection.status === "closed"
      || session.connection.status === "connected" && (!allowed("workflows")
        || snapshot && snapshot.instance_id !== session.connection.negotiated.instance_id))) release();
    if (!selected) return;
    if (!stream && allowed("workflows")) stream = new WorkflowStream(workspace, selectedTree, render);
    if (!stream) {
      setText(caption, t("进度不可用", "Progress unavailable"));
      toggle.title = t("需要工作流权限", "Workflow access required");
      message.hidden = false;
      message.textContent = t("连接具备工作流权限的 Core 后可查看进度。", "Connect with workflow access to see progress.");
      dismiss.textContent = dismiss.title = t("群星会话", "Stars conversation");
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

  function showProgress() {
    expand(true);
    drawer.hide(false, false);
    toggle.focus({ preventScroll: true });
  }

  function reveal(showGraph = false) {
    if (history && (showGraph || snapshot?.pending)) clearHistory();
    showProgress();
  }

  function open() {
    update();
    if (!stream) return;
    if (phase === "failed") stream.refresh(true);
    showProgress();
  }

  trigger.onclick = () => open();
  reload.onclick = () => stream?.refresh(true);
  return { update, refresh, open, reveal,
    get current() {
      return phase === "following" && connection === session.connection && stream?.owns(session.workspace, session.selectedTree)
        ? snapshot : undefined;
    } };
}
