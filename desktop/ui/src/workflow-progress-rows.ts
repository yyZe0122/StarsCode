import { task_history } from "./bridge";
import { taskRows, type Invocation } from "./task-history-rows";
import { element } from "./turn";
import type {
  ExecutionEdge, ExecutionGraph, ExecutionNode, TaskHistoryParams, WorkflowInput, WorkflowNodeState,
  WorkflowOutput, WorkflowPending, WorkflowStatus,
} from "./types";
import type { WorkflowSnapshot } from "./workflow-stream";
import { workflowResumeRejections } from "./workflow-view-types";

const kinds = { star: "恒星", planet: "行星", human_gate: "人工门" };
const modalities = { text: "文本", image: "图片", video: "视频" };
const states: Record<WorkflowStatus, string> = {
  pending: "未开始", running: "执行中", waiting: "待审批", completed: "已完成", failed: "失败",
  cancelled: "已取消", invalidated: "已失效", approved: "已放行", changes_requested: "要求修改",
};
const reasons = {
  ...workflowResumeRejections,
  total_attempts_exhausted: "总尝试次数已用完", node_retries_exhausted: "节点重试次数已用完",
  reworks_exhausted: "返工次数已用完", no_legal_next: "没有可执行的下一步",
  no_progress: "本轮未取得进展", run_cancelled: "本轮已取消",
};
const actions = {
  continue: "继续", terminate: "终止实例", redirect: "重定向", amend: "改参后继续", resolve_run: "裁决失租轮次",
};

function line(text: string) {
  return element("p", text, "progress-note");
}

export function pendingSummary(pending: WorkflowPending) {
  const block = element("section", "", "progress-pending");
  const reason = pending.kind === "lost_run" ? "原轮失租，请先核对外部操作的实际结果" : reasons[pending.reason];
  const location = [pending.node_id && "节点 " + pending.node_id, pending.edge_id && "边 " + pending.edge_id,
    pending.attempt_no && "尝试 #" + pending.attempt_no, pending.review_seq && "审阅 #" + pending.review_seq];
  block.append(element("strong", reason));
  if (pending.kind === "needs_decision" && Object.hasOwn(workflowResumeRejections, pending.reason)) {
    block.append(line("自动续轮未启动，未扣次数。请恢复原配置后手动继续或终止实例。系统不会自动重发。"));
  }
  if (location.some(Boolean)) block.append(element("p", location.filter(Boolean).join(" · ")));
  block.append(element("p", "原轮 "), element("code", pending.run_id), element("p", "待项 "), element("code", pending.pending_id),
    element("p", "允许操作 · " + pending.actions.map(a => actions[a]).join("、")));
  return block;
}

function artifact(label: string, version: WorkflowInput | WorkflowOutput) {
  const item = element("div", "", "progress-version");
  item.append(element("p", label), line(`${version.type_id} · ${modalities[version.modality]} · ${version.bytes} 字节`),
    line("SHA-256"), element("code", version.sha256));
  return item;
}

function declaration(node: ExecutionNode, graph: ExecutionGraph) {
  const body = element("div", "", "progress-definition");
  if (node.profile_ref) {
    const ref = node.profile_ref;
    const profile = graph.profiles.find(p => p.ref.profile_id === ref.profile_id && p.ref.scope === ref.scope
      && p.ref.revision === ref.revision)!;
    const scope = { global: "全局", workspace: "工作区", project: "项目" }[ref.scope];
    const binding = node.model ? "图中指定 " + node.model + (node.kind === "star" ? "（启动时可另选）" : "") : profile.default_slot
      ? node.kind === "star" ? "启动时确定主模型" : "按用途回退到首次恒星模型" : "模板固定模型";
    const directory = profile.worktree === "inherit" ? "继承工作目录" : "独立工作树";
    body.append(line(`${scope} · ${node.kind === "star" ? "恒星" : "行星"} · ${ref.profile_id} · ${profile.role}`), element("code", ref.revision),
      line(`${profile.mode} · 权限上限 ${profile.permission_ceiling} · ${directory} · ${binding}`));
  }
  if (node.kind === "planet") body.append(line(`初始重试上限 ${node.max_retries}`));
  for (const port of node.inputs ?? []) body.append(line(`输入 ${port.port_id} · ${port.type_id} · ${modalities[port.modality]}`));
  for (const port of node.outputs ?? []) body.append(line(`输出 ${port.port_id} · ${port.type_id} · ${modalities[port.modality]}`));
  return body;
}

function dependency(edge: ExecutionEdge, view: WorkflowSnapshot) {
  const state = view.edges.get(edge.edge_id)!;
  const source = view.nodes.get(edge.from)!;
  const label = { delegate: "委派", precedes: "前置", artifact: "产物", rework: "返工" }[edge.kind];
  const path = edge.kind === "artifact" ? `${edge.from}.${edge.output_port} → ${edge.to}.${edge.input_port}`
    : `${edge.from} → ${edge.to}`;
  const item = element("li", `${label} · ${path}`);
  const past = state.traversed ? "已走过" : "未走过";
  if (edge.kind === "rework") {
    item.append(line(`${edge.edge_id} · ${past} · 要求修改时返工`),
      line(`初始上限 ${edge.max_reworks} · 已用 ${state.reworks} · 剩余 ${state.remaining_reworks}`));
    if (state.review_seq) item.append(line(`可用审阅 #${state.review_seq}`));
  } else {
    const available = source.valid && (edge.kind !== "artifact" || source.outputs?.some(o => o.port_id === edge.output_port));
    item.append(line(`${edge.edge_id} · ${past} · ${available ? "前置有效" : "前置未满足"}`));
  }
  return item;
}

function attempt(n: WorkflowNodeState, node: ExecutionNode, view: WorkflowSnapshot) {
  const body = element("div");
  if (node.kind !== "human_gate") body.append(line(`尝试次数 ${n.attempt_no}`));
  if (node.kind === "planet") body.append(line(`重试已用 ${n.retries} · 剩余 ${n.remaining_retries}`));
  if (n.review) body.append(line(`审阅 · ${states[n.review]}` + (n.review_seq ? ` #${n.review_seq}` : "")));
  if (n.interaction_id) body.append(line(`审批 #${n.interaction_id}`));
  if (n.admission_seq) {
    body.append(line("轮次 ID"), element("code", n.run_id), line(`任务 ID · 准入 #${n.admission_seq}`), element("code", n.task_id));
  }
  for (const input of n.inputs ?? []) {
    const source = view.nodes.get(input.node_id)!;
    const current = source.valid && source.output_attempt_no === input.attempt_no;
    const version = `${input.node_id} · 尝试 #${input.attempt_no} · ${input.output_port}`;
    body.append(artifact(`输入 ${input.input_port} ← ${version} · ${current ? "来源有效" : "来源版本已失效"}`, input));
  }
  for (const output of n.outputs ?? []) {
    const version = `${node.node_id} · 尝试 #${n.output_attempt_no} · ${output.port_id}`;
    body.append(artifact(`输出 ${version} · ${n.valid ? "有效" : "不可用"}`, output));
  }
  return body;
}

// Keep the disclosure and the history trigger mounted across graph updates.
export function createProgressRows(graph: ExecutionGraph, visit: (n: WorkflowNodeState, button: HTMLButtonElement) => void) {
  const list = element("div", "", "progress-nodes");
  let previous: WorkflowSnapshot | undefined;
  const ordered = [...graph.nodes].sort((a, b) => Number(b.kind === "star") - Number(a.kind === "star"));
  const rows = ordered.map(node => {
    const details = element("details");
    const heading = element("summary");
    const status = element("span", "", "state");
    const note = element("span", "", "progress-note");
    const meta = [kinds[node.kind], node.required && "必需", graph.terminal_ids.includes(node.node_id) && "终点"];
    heading.append(element("strong", node.node_id), status, element("span", meta.filter(Boolean).join(" · ")), note);
    const history = element("button", node.kind === "planet" ? "查看本次调用" : "查看本轮记录", "quiet");
    const body = element("div");
    const incoming = graph.edges.filter(e => e.to === node.node_id);
    const sources = new Set(incoming.filter(e => e.kind === "artifact" || e.kind === "precedes").map(e => e.from));
    const rework = incoming.filter(e => e.kind === "rework");
    if (sources.size) heading.append(element("span", "依赖 " + [...sources].join("、"), "progress-note"));
    if (rework.length) heading.append(element("span", "返工来源 " + rework.map(e => e.from).join("、"), "progress-note"));
    const links = element("ul", "", "progress-links");
    const definition = element("details");
    definition.append(element("summary", "冻结的节点声明"), declaration(node, graph));
    details.append(heading, body, history, links, definition);
    list.append(details);
    let current: WorkflowNodeState;
    history.onclick = () => visit(current, history);
    return (view: WorkflowSnapshot, canRead: boolean) => {
      const n = view.nodes.get(node.node_id)!;
      const sourceChanged = incoming.some(e => view.nodes.get(e.from) !== previous?.nodes.get(e.from));
      if (n !== current || (sourceChanged && n.inputs?.length)) {
        current = n;
        status.dataset.state = n.status;
        status.textContent = states[n.status];
        note.textContent = [n.ready && "已就绪", n.unmet && "未达成", n.valid ? "有效" : "无有效结果",
          n.cancel_requested && "已请求取消"].filter(Boolean).join(" · ");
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
    rows.forEach(row => row(view, canRead));
    previous = view;
  }
  return { list, update };
}

// Begin at this admission, including when the task belongs to a previous run.
// The caller keeps the graph mounted underneath this independent read-only page.
export function invocationHistory(view: WorkflowSnapshot, node: WorkflowNodeState, leave: () => void) {
  const { workspace, tree_id, head_seq } = view;
  const section = element("section", "", "progress-history");
  const back = element("button", "返回进度", "quiet");
  const previous = element("button", "更早", "quiet");
  const next = element("button", "更晚", "quiet");
  const parent = element("button", "上级调用", "quiet");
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
  parent.onclick = () => {
    const entry = trail.pop()!;
    void read(entry.call, entry.cursor, entry.scroll);
  };
  let request = 0;
  async function read(call: Invocation, cursor: Cursor = { after_seq: String(BigInt(call.admission_seq) - 1n) }, scroll = 0) {
    const { task_id, run_id, admission_seq } = call;
    const params: TaskHistoryParams = { workspace, tree_id, head_seq, task_id, admission_seq, ...cursor };
    const id = ++request;
    const current = () => section.isConnected && request === id;
    parent.hidden = !trail.length;
    previous.disabled = next.disabled = true;
    identity.replaceChildren(element("summary", `只读 · 准入 #${admission_seq} · 截至 #${head_seq}`),
      line("轮次 ID"), element("code", run_id), line("任务 ID"), element("code", task_id));
    status.textContent = "正在读取…";
    page.replaceChildren();
    page.focus({ preventScroll: true });
    try {
      const result = await task_history({ params });
      if (!current()) return;
      const { next_before_seq: first, next_after_seq: last } = result;
      if (!first || !last || tree_id !== result.tree_id || task_id !== result.task_id || head_seq !== result.head_seq
        || admission_seq !== result.admission_seq || result.records.some(r => r.run_id !== run_id || r.admission_seq !== admission_seq)) {
        status.textContent = "记录与本次调用不符，请返回进度重新核实。";
        return;
      }
      const rows = taskRows(workspace, result, current, change => change(), child => {
        if (!current()) return;
        trail.push({ call, cursor, scroll: page.scrollTop });
        void read(child);
      });
      status.textContent = `#${first} – #${last}` + (result.records.length ? "" : " · 本页无匹配记录");
      previous.disabled = BigInt(first) <= BigInt(admission_seq);
      next.disabled = last === head_seq;
      previous.onclick = () => void read(call, { before_seq: first });
      next.onclick = () => void read(call, { after_seq: last });
      page.replaceChildren(rows);
      page.scrollTop = scroll;
    } catch {
      if (current()) status.textContent = "读取失败，请返回进度重试。";
    }
  }
  return {
    section,
    open: () => void read({ task_id: node.task_id!, run_id: node.run_id!, admission_seq: node.admission_seq! }),
  };
}
