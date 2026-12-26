import { t, locale } from "./i18n";
import { showAgent } from "./agent-mark";
import type { ThreadSession } from "./session";
import { task_history } from "./bridge";
import { taskRows, type Invocation } from "./task-history-rows";
import { taskLabel, thisExecution } from "./task-labels";
import { starIcon } from "./star-icons";
import { element } from "./turn";
import type {
  ExecutionEdge, ExecutionGraph, ExecutionNode, TaskHistoryParams, WorkflowInput, WorkflowNodeState,
  WorkflowOutput, WorkflowPending, WorkflowStatus,
} from "./types";
import type { WorkflowSnapshot } from "./workflow-stream";
import { workflowDecisionReasons, workflowResumeRejections } from "./workflow-view-types";

const kinds = { star: t("恒星", "Star"), planet: t("行星", "Planet"), human_gate: t("人工门", "Human gate") };
const modalities = { text: t("文本", "Text"), image: t("图片", "Image"), video: t("视频", "Video") };
const states: Record<WorkflowStatus, string> = {
  pending: t("未开始", "Not started"), running: t("执行中", "Running"), waiting: t("待审批", "Pending approval"), completed: t("已完成", "Completed"), failed: t("失败", "Failed"),
  cancelled: t("已取消", "Canceled"), invalidated: t("已失效", "Invalidated"), approved: t("已放行", "Approved"), changes_requested: t("要求修改", "Changes requested"),
};
const actions = {
  continue: t("继续", "Continue"), terminate: t("终止实例", "Terminate instance"), redirect: t("重定向", "Redirect"), amend: t("改参后继续", "Apply changes and continue"), resolve_run: t("处理已中断的轮次", "Resolve interrupted turn"),
};

function line(text: string) {
  return element("p", text, "progress-note");
}

export function pendingReason(pending: WorkflowPending) {
  return pending.kind === "lost_run" ? t("原执行进程已不再管理这一轮。请先核对文件和外部操作的实际结果。",
    "The original process no longer owns this turn. Check files and external actions before deciding how to proceed.") : workflowDecisionReasons[pending.reason];
}

export function pendingSummary(pending: WorkflowPending, shortcuts: HTMLElement, failure?: HTMLButtonElement) {
  const block = element("section", "", "progress-pending");
  const reason = pendingReason(pending);
  const location = [pending.node_id && t("节点 ", "Node ") + pending.node_id, pending.edge_id && t("边 ", "Edge ") + pending.edge_id,
    pending.attempt_no && t("节点尝试 #", "Node attempt #") + pending.attempt_no, pending.review_seq && t("审阅 #", "Review #") + pending.review_seq].filter(Boolean).join(" · ");
  block.append(element("strong", reason));
  if (location) block.append(line(location));
  if (pending.reason === "supervisor_request") {
    block.append(line(t("请查看任务记录中的问题、依据和拟改范围。继续运行不会批准新的写入路线，额外调用可能计费。",
      "Review the issue, evidence and proposed scope in the task notebook. Continuing grants no new write path. Additional calls may incur charges.")));
  } else if (pending.reason === "write_unconfirmed") {
    block.append(line(t("请核对原请求回执、文件差异和外部操作。不要重复提交或改投其他模型。",
      "Check the original receipt, file changes and external actions. Do not resubmit or switch models.")));
  } else if (pending.reason === "no_progress" || pending.reason === "node_retries_exhausted") {
    block.append(line(t("请先查看本次执行记录，核对已完成的工作和剩余次数，再决定下一步。",
      "Review this execution, completed work and remaining attempts before deciding what to do next.")));
  }
  if (pending.kind === "needs_decision" && Object.hasOwn(workflowResumeRejections, pending.reason)) {
    block.append(line(t("自动续轮未启动，未扣次数。请恢复原配置后手动继续或终止实例。系统不会自动重发。",
      "The next turn did not start automatically. No attempt was used. Restore the original settings, then continue manually or terminate the instance. There is no automatic retry.")));
  }
  block.append(line(t("允许操作 · ", "Available actions · ") + pending.actions.map(a => actions[a]).join(t("、", ", "))), shortcuts);
  if (failure) block.append(failure);
  const details = element("details");
  details.append(element("summary", t("待处理项详情", "Pending item details")));
  details.append(element("p", t("原轮次 ID ", "Original turn ID ")), element("code", pending.run_id), element("p", t("待处理项 ID ", "Pending item ID ")), element("code", pending.pending_id));
  block.append(details);
  return block;
}

function artifact(label: string, version: WorkflowInput | WorkflowOutput) {
  const item = element("div", "", "progress-version");
  const bytes = version.bytes.toLocaleString(locale) + t(" 字节", " bytes");
  item.append(element("p", label), line(`${version.type_id} · ${modalities[version.modality]} · ${bytes}`),
    line("SHA-256"), element("code", version.sha256));
  return item;
}

function declaration(node: ExecutionNode, graph: ExecutionGraph) {
  const body = element("div", "", "progress-definition");
  if (node.profile_ref) {
    const ref = node.profile_ref;
    const profile = graph.profiles.find(p => p.ref.profile_id === ref.profile_id && p.ref.scope === ref.scope
      && p.ref.revision === ref.revision)!;
    const scope = { global: t("全局", "Global"), workspace: t("工作区", "Workspace"), project: t("项目", "Project") }[ref.scope];
    const binding = node.model ? t("图中指定 ", "Set in workflow · ") + node.model + (node.kind === "star" ? t("（启动时可另选）", " (can be changed at launch)") : "") : profile.default_slot
      ? node.kind === "star" ? t("自动分配 · 主模型在启动时选择", "Automatic · Chosen by the main model at launch") : t("自动分配 · 恒星在首次分派时选择", "Automatic · Chosen by the star on first dispatch") : t("模板固定模型", "Model fixed by template");
    const directory = profile.worktree === "inherit" ? t("继承工作目录", "Inherit working directory") : t("独立工作树", "Isolated worktree");
    body.append(line(`${scope} · ${node.kind === "star" ? t("恒星", "Star") : t("行星", "Planet")} · ${ref.profile_id} · ${profile.role}`), element("code", ref.revision),
      line((locale === "zh-CN"
        ? `${profile.mode} · 权限上限 ${profile.permission_ceiling} · ${directory} · ${binding}`
        : `${profile.mode} · Permission limit ${profile.permission_ceiling} · ${directory} · ${binding}`)));
  }
  if (node.kind === "planet") body.append(line((locale === "zh-CN" ? `初始重试上限 ${node.max_retries}` : `Initial retry limit ${node.max_retries}`)));
  for (const port of node.inputs ?? []) body.append(line((locale === "zh-CN"
    ? `输入 ${port.port_id} · ${port.type_id} · ${modalities[port.modality]}`
    : `Input ${port.port_id} · ${port.type_id} · ${modalities[port.modality]}`)));
  for (const port of node.outputs ?? []) body.append(line((locale === "zh-CN"
    ? `输出 ${port.port_id} · ${port.type_id} · ${modalities[port.modality]}`
    : `Output ${port.port_id} · ${port.type_id} · ${modalities[port.modality]}`)));
  return body;
}

function dependency(edge: ExecutionEdge, view: WorkflowSnapshot) {
  const state = view.edges.get(edge.edge_id)!;
  const source = view.nodes.get(edge.from)!;
  const label = { delegate: t("委派", "Delegation"), precedes: t("前置", "Prerequisite"), artifact: t("产物", "Artifact"), rework: t("返工", "Rework") }[edge.kind];
  const path = edge.kind === "artifact" ? `${edge.from}.${edge.output_port} → ${edge.to}.${edge.input_port}`
    : `${edge.from} → ${edge.to}`;
  const item = element("li", `${label} · ${path}`);
  const past = state.traversed ? t("已走过", "Traversed") : t("未走过", "Not traversed");
  if (edge.kind === "rework") {
    const current = state.reworks + state.remaining_reworks;
    const cap = view.graph.limits.max_reworks_per_edge;
    item.append(line((locale === "zh-CN"
      ? `${edge.edge_id} · ${past} · 要求修改时返工`
      : `${edge.edge_id} · ${past} · Rework on change requests`)),
      line((locale === "zh-CN"
        ? `初始上限 ${edge.max_reworks} · 当前上限 ${current} · 已用 ${state.reworks} · 剩余 ${state.remaining_reworks} · 创建时上限 ${cap}（可追加 ${cap - current}）`
        : `Initial limit ${edge.max_reworks} · Current limit ${current} · Used ${state.reworks} · Remaining ${state.remaining_reworks} · Frozen cap ${cap} (${cap - current} more available)`)));
    if (state.review_seq) item.append(line((locale === "zh-CN" ? `可用审阅 #${state.review_seq}` : `Available review #${state.review_seq}`)));
  } else {
    const available = source.valid && (edge.kind !== "artifact" || source.outputs?.some(o => o.port_id === edge.output_port));
    item.append(line(`${edge.edge_id} · ${past} · ${available ? t("前置有效", "Prerequisite met") : t("前置未满足", "Prerequisite unmet")}`));
  }
  return item;
}

function attempt(n: WorkflowNodeState, node: ExecutionNode, view: WorkflowSnapshot) {
  const body = element("div");
  if (node.kind !== "human_gate") body.append(line((locale === "zh-CN" ? `尝试次数 ${n.attempt_no}` : `Attempts ${n.attempt_no}`)));
  if (node.kind === "planet") body.append(line((locale === "zh-CN"
    ? `重试已用 ${n.retries} · 剩余 ${n.remaining_retries}`
    : `Retries used ${n.retries} · Remaining ${n.remaining_retries}`)));
  if (n.review) body.append(line((locale === "zh-CN" ? `审阅 · ${states[n.review]}` : `Review · ${states[n.review]}`) + (n.review_seq ? ` #${n.review_seq}` : "")));
  if (n.interaction_id) body.append(line((locale === "zh-CN" ? `审批 #${n.interaction_id}` : `Approval #${n.interaction_id}`)));
  if (n.admission_seq) {
    body.append(line(taskLabel(view.tree_id, n.task_id!, n.admission_seq)),
      line(t("轮次 ID", "Turn ID")), element("code", n.run_id), line(t("任务 ID", "Task ID")), element("code", n.task_id));
  }
  for (const input of n.inputs ?? []) {
    const source = view.nodes.get(input.node_id)!;
    const current = source.valid && source.output_attempt_no === input.attempt_no;
    const version = (locale === "zh-CN"
      ? `${input.node_id} · 节点尝试 #${input.attempt_no} · ${input.output_port}`
      : `${input.node_id} · Node attempt #${input.attempt_no} · ${input.output_port}`);
    body.append(artifact((locale === "zh-CN"
      ? `输入 ${input.input_port} ← ${version} · ${current ? "来源有效" : "来源版本已失效"}`
      : `Input ${input.input_port} ← ${version} · ${current ? "Source valid" : "Source version invalidated"}`), input));
  }
  for (const output of n.outputs ?? []) {
    const version = (locale === "zh-CN"
      ? `${node.node_id} · 节点尝试 #${n.output_attempt_no} · ${output.port_id}`
      : `${node.node_id} · Node attempt #${n.output_attempt_no} · ${output.port_id}`);
    body.append(artifact((locale === "zh-CN"
      ? `输出 ${version} · ${n.valid ? "有效" : "不可用"}`
      : `Output ${version} · ${n.valid ? "Valid" : "Unavailable"}`), output));
  }
  return body;
}

// The frozen graph owns the geometry. Only the reported traversal and node
// states change. Row order does not imply that one task ran after another.
function progressMap(nodes: ExecutionNode[], graph: ExecutionGraph) {
  const route = element("div", "", "progress-map");
  route.setAttribute("role", "group");
  route.setAttribute("aria-label", t("节点状态，选择节点查看执行细节", "Node status. Select a node for execution details."));
  const ns = "http://www.w3.org/2000/svg";
  const wires = document.createElementNS(ns, "svg");
  wires.setAttribute("aria-hidden", "true");
  wires.setAttribute("viewBox", `0 0 40 ${nodes.length * 40}`);
  wires.setAttribute("preserveAspectRatio", "none");
  route.append(wires);
  const y = new Map(nodes.map((node, index) => [node.node_id, 20 + index * 40]));
  const paths = graph.edges.map(edge => {
    const start = y.get(edge.from)!;
    const end = y.get(edge.to)!;
    // Route a dashed return outside the dependency between the same nodes.
    const bend = Math.max(0, 24 - Math.abs(start - end) / 8) - (edge.kind === "rework" ? 10 : 0);
    const path = document.createElementNS(ns, "path");
    path.setAttribute("d", `M40 ${start} C${bend} ${start} ${bend} ${end} 40 ${end}`);
    path.dataset.kind = edge.kind;
    wires.append(path);
    return { path, edge };
  });
  function update(view: WorkflowSnapshot) {
    for (const { path, edge } of paths) {
      const state = view.edges.get(edge.edge_id)!;
      path.classList.toggle("traversed", state.traversed);
      path.classList.toggle("current", edge.to === view.state.in_flight && state.traversed && !view.pending
        && !view.nodes.get(edge.to)!.cancel_requested);
    }
  }
  return { route, update };
}

// Keep the disclosure and the history trigger mounted across graph updates.
export function createProgressRows(graph: ExecutionGraph, visit: (n: WorkflowNodeState, button: HTMLButtonElement) => void,
  session: ThreadSession, execution: HTMLDetailsElement) {
  const list = element("div", "", "progress-nodes");
  let previous: WorkflowSnapshot | undefined;
  const ordered = [...graph.nodes].sort((a, b) => Number(b.kind === "star") - Number(a.kind === "star"));
  const map = progressMap(ordered, graph);
  const rows = ordered.map(node => {
    const details = element("details");
    const heading = element("summary");
    const target = element("button", "", "quiet progress-target");
    const marker = element("span", "", "progress-marker");
    marker.append(starIcon(node.kind === "human_gate" ? "question" : node.kind));
    const result = element("span");
    target.append(marker, element("bdi", node.node_id), result);
    target.onclick = () => {
      execution.open = details.open = true;
      heading.focus({ preventScroll: true });
      heading.scrollIntoView({ block: "nearest" });
    };
    map.route.append(target);
    const status = element("span", "", "state");
    const agent = element("span");
    const note = element("span", "", "progress-note");
    const meta = [kinds[node.kind], node.required && t("必需", "Required"), graph.terminal_ids.includes(node.node_id) && t("终点", "Terminal")];
    heading.append(element("strong", node.node_id), status, agent);
    const metadata = element("div", "", "progress-note");
    metadata.append(element("p", meta.filter(Boolean).join(" · ")), note);
    const history = element("button", node.kind === "planet" ? thisExecution : t("查看本轮记录", "View turn history"), "quiet");
    const body = element("div");
    const incoming = graph.edges.filter(e => e.to === node.node_id);
    const sources = new Set(incoming.filter(e => e.kind === "artifact" || e.kind === "precedes").map(e => e.from));
    const rework = incoming.filter(e => e.kind === "rework");
    if (sources.size) metadata.append(line(t("依赖 ", "Depends on ") + [...sources].join(t("、", ", "))));
    if (rework.length) metadata.append(line(t("返工来源 ", "Rework from ") + rework.map(e => e.from).join(t("、", ", "))));
    const links = element("ul", "", "progress-links");
    const definition = element("details");
    definition.append(element("summary", t("冻结的节点声明", "Frozen node definition")), declaration(node, graph));
    details.append(heading, metadata, body, history, links, definition);
    list.append(details);
    let current: WorkflowNodeState;
    history.onclick = () => visit(current, history);
    return (view: WorkflowSnapshot, canRead: boolean) => {
      const n = view.nodes.get(node.node_id)!;
      const currentAction = n.status === "running" && !n.cancel_requested && !view.pending
        && (!view.state.in_flight || view.state.in_flight === n.node_id);
      target.classList.toggle("current", currentAction);
      details.classList.toggle("current", currentAction);
      showAgent(agent, node.kind === "human_gate" ? undefined
        : session.callAgent(view.tree_id, n.run_id, n.task_id, n.admission_seq));
      const sourceChanged = incoming.some(e => view.nodes.get(e.from) !== previous?.nodes.get(e.from));
      if (n !== current || (sourceChanged && n.inputs?.length)) {
        current = n;
        target.dataset.state = n.status;
        const label = n.cancel_requested && n.status === "running" ? t("正在取消", "Cancelling") : states[n.status];
        if (result.textContent !== label) result.textContent = label;
        target.title = [kinds[node.kind], node.node_id, label, n.attempt_no && t("尝试 #", "Attempt #") + n.attempt_no,
          t("查看执行细节", "View execution details")].filter(Boolean).join(" · ");
        target.setAttribute("aria-label", target.title);
        status.dataset.state = n.status;
        status.textContent = label;
        note.textContent = [n.ready && t("已就绪", "Ready"), n.unmet && t("未达成", "Unmet"), n.valid ? t("有效", "Valid") : t("无有效结果", "No valid result"),
          n.cancel_requested && t("已请求取消", "Cancellation requested")].filter(Boolean).join(" · ");
        body.replaceChildren(attempt(n, node, view));
      }
      if (sourceChanged || incoming.some(e => view.edges.get(e.edge_id) !== previous?.edges.get(e.edge_id))) {
        links.replaceChildren(...incoming.map(edge => dependency(edge, view)));
      }
      history.hidden = !n.admission_seq;
      history.disabled = !canRead;
    };
  });
  function update(view: WorkflowSnapshot, canRead: boolean) {
    if (view !== previous) map.update(view);
    rows.forEach(row => row(view, canRead));
    previous = view;
  }
  return { list, route: map.route, update };
}

// Begin at this admission, including when the task belongs to a previous run.
// The caller keeps the graph mounted underneath this independent read-only page.
export function invocationHistory(view: WorkflowSnapshot, node: WorkflowNodeState, leave: () => void) {
  const { workspace, tree_id, head_seq } = view;
  const section = element("section", "", "progress-history");
  const back = element("button", t("返回进度", "Back to progress"), "quiet");
  const previous = element("button", t("更早", "Earlier"), "quiet");
  const next = element("button", t("更晚", "Later"), "quiet");
  const parent = element("button", t("上级调用", "Parent call"), "quiet");
  const heading = element("div", "", "line");
  const identity = element("details");
  const status = element("p", "", "progress-note");
  const page = element("div", "", "task-history-scroll");
  type Cursor = { after_seq: string } | { before_seq: string };
  const trail: { call: Invocation; cursor: Cursor; scroll: number }[] = [];
  status.setAttribute("role", "status");
  page.tabIndex = 0;
  heading.append(back, parent, previous, next);
  section.append(heading, identity, status, page);
  back.onclick = leave;
  section.onkeydown = event => {
    if (event.key !== "Escape" || event.defaultPrevented || event.isComposing || event.keyCode === 229
      || (event.target as Element).closest("details[open], dialog, :popover-open")) return;
    event.preventDefault();
    leave();
  };
  parent.onclick = () => {
    const entry = trail.pop()!;
    void read(entry.call, entry.cursor, entry.scroll);
  };
  let request = 0;
  async function read(call: Invocation, cursor: Cursor = { after_seq: String(BigInt(call.admission_seq) - 1n) }, scroll = 0) {
    const { task_id, run_id, admission_seq } = call;
    const params: TaskHistoryParams = { workspace, tree_id, head_seq, task_id, admission_seq, ...cursor };
    const planet = view.graph.nodes.some(n => n.kind === "planet" && view.nodes.get(n.node_id)!.task_id === task_id);
    if (planet) params.include_planet_failure = true;
    const id = ++request;
    const current = () => section.isConnected && request === id;
    parent.hidden = !trail.length;
    previous.disabled = next.disabled = true;
    identity.replaceChildren(element("summary", [t("只读", "Read-only"), taskLabel(tree_id, task_id, admission_seq),
      t("截至 #", "As of #") + head_seq].join(" · ")),
      line(t("轮次 ID", "Turn ID")), element("code", run_id), line(t("任务 ID", "Task ID")), element("code", task_id));
    status.textContent = t("正在读取…", "Loading…");
    status.classList.add("sc-busy");
    status.setAttribute("aria-busy", "true");
    page.replaceChildren();
    page.focus({ preventScroll: true });
    try {
      const result = await task_history({ params });
      if (!current()) return;
      const { next_before_seq: first, next_after_seq: last } = result;
      if (!first || !last || tree_id !== result.tree_id || task_id !== result.task_id || head_seq !== result.head_seq
        || admission_seq !== result.admission_seq || result.records.some(r => r.run_id !== run_id || r.admission_seq !== admission_seq)) {
        status.textContent = t("记录与本次执行不符，请返回进度重新核实。",
          "The records do not match this execution. Return to progress and check again.");
        return;
      }
      const rows = taskRows(workspace, result, current, change => change(), child => {
        if (!current()) return;
        trail.push({ call, cursor, scroll: page.scrollTop });
        void read(child);
      });
      if (planet && result.records.some(r => r.type === "task_end" && r.state === "failed"
          && !r.planet_failure && r.failure?.code === "response_invalid")) {
        rows.append(line(t("行星输出可能被截断或格式无效。请核对模型输出上限和交付端口。",
          "The planet output may be truncated or malformed. Check the model’s output limit and required output ports.")));
      }
      status.textContent = `#${first} – #${last}` + (result.records.length ? "" : t(" · 本页无匹配记录", " · No matching records on this page"));
      previous.disabled = BigInt(first) <= BigInt(admission_seq);
      next.disabled = last === head_seq;
      previous.onclick = () => void read(call, { before_seq: first });
      next.onclick = () => void read(call, { after_seq: last });
      page.replaceChildren(rows);
      page.scrollTop = scroll;
    } catch {
      if (current()) status.textContent = t("读取失败，请返回进度重试。", "Could not load records. Return to progress and retry.");
    } finally {
      if (current()) {
        status.classList.remove("sc-busy");
        status.setAttribute("aria-busy", "false");
      }
    }
  }
  return {
    section,
    open: () => void read({ task_id: node.task_id!, run_id: node.run_id!, admission_seq: node.admission_seq! }),
  };
}
