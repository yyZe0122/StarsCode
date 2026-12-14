import { element } from "./turn";
import type {
  WorkflowDiagnostic, WorkflowDiagnosticField, WorkflowEdge, WorkflowGetResult, WorkflowNode,
  WorkflowPort, WorkflowSummary, WorkflowV1,
} from "./types";
import { diagnosticText, resolveWorkflowLocation, type WorkflowLocation } from "./workflow-diagnostics";

const layers = { global: "全局", workspace: "工作区", project: "项目" };
const nodes = { star: "恒星", planet: "行星", human_gate: "人工门" };
const edges = { delegate: "委派", precedes: "前置", artifact: "产物", rework: "返工" };
const modalities = { text: "文本", image: "图片", video: "视频" };

export function workflowSource(row: WorkflowSummary) {
  const parts = [layers[row.scope], row.state === "active" ? "已启用" : "已归档"];
  if (row.shadowed_by) parts.push(`被${layers[row.shadowed_by]}遮蔽`);
  if (row.shadows?.length) parts.push("遮蔽" + row.shadows.map(scope => layers[scope]).join("、"));
  return parts.join(" · ");
}

type Fields = Partial<Record<WorkflowDiagnosticField, HTMLElement>>;

function field(list: HTMLElement, label: string, value: string | HTMLElement) {
  const item = element("dd");
  item.append(value);
  list.append(element("dt", label), item);
  return item;
}

function revision(value: string) {
  const code = element("code", value, "workflow-revision");
  code.tabIndex = 0;
  code.onfocus = () => window.getSelection()?.selectAllChildren(code);
  return code;
}

function ports(items?: WorkflowPort[]) {
  const list = element("ul");
  for (const port of items ?? []) {
    const item = element("li");
    item.append(element("code", port.port_id), " · 类型 ", element("code", port.type_id),
      " · " + modalities[port.modality]);
    list.append(item);
  }
  return items?.length ? list : "未声明";
}

function nodeView(node: WorkflowNode, graph: WorkflowV1) {
  const { node_id, profile_ref, required, max_retries, layout } = node;
  const body = element("details", "", "workflow-node");
  const title = element("summary");
  const id = element("code", node_id);
  const kind = element("span", nodes[node.kind], "workflow-kind");
  title.append(kind, id);
  if (required !== undefined) title.append(element("span", required ? "必经" : "可选", "workflow-muted"));
  const list = element("dl", "", "fields");
  const fields: Fields = { nodes: title, node_id: id, kind, star: kind, human_gate: kind };
  if (profile_ref) {
    const ref = element("div", `${layers[profile_ref.scope]} · ${profile_ref.profile_id}`);
    ref.append(revision(profile_ref.revision));
    fields.profile_ref = field(list, "模板引用", ref);
  } else if (node.kind !== "human_gate") {
    fields.profile_ref = field(list, "模板引用", "未绑定");
  }
  if (node.kind !== "human_gate") {
    fields.model = field(list, "节点模型", node.model ?? (node.kind === "star"
      ? "继承模板绑定或主模型" : "继承模板绑定或按用途回退到首次恒星模型"));
  }
  if (required !== undefined) fields.required = field(list, "必经阶段", required ? "是" : "否");
  if (max_retries !== undefined) fields.max_retries = field(list, "重试上限", String(max_retries));
  fields.inputs = field(list, "输入端口", ports(node.inputs));
  fields.outputs = field(list, "输出端口", ports(node.outputs));
  if (layout) {
    const coords = element("span");
    fields.x = element("code", "x " + layout.x);
    fields.y = element("code", "y " + layout.y);
    coords.append(fields.x, " · ", fields.y);
    fields.layout = field(list, "布局", coords);
  }
  if (resolveWorkflowLocation(graph, { node_id })) {
    const links = graph.edges.filter(e => e.from === node_id || e.to === node_id);
    fields.edges = field(list, "关联连线", links.map(e => e.edge_id).join("、") || "无");
    if (node.kind === "planet") {
      const incoming = links.filter(e => e.kind === "delegate" && e.to === node_id);
      fields.delegate = field(list, "收到委派", incoming.map(e => e.edge_id).join("、") || "无");
    }
    const count = graph.terminal_ids.filter(id => id === node_id).length;
    fields.terminal_ids = field(list, "列为终点", count > 1 ? `重复列出 ${count} 次` : count ? "是" : "否");
  }
  body.append(title, list);
  return { body, title, fields };
}

function edgeView(edge: WorkflowEdge) {
  const body = element("div", "", "workflow-edge");
  const title = element("div");
  const id = element("code", edge.edge_id);
  const kind = element("span", edges[edge.kind], "workflow-kind");
  title.append(kind, id);
  const endpoints = element("div");
  const from = element("code", edge.from);
  const to = element("code", edge.to);
  const fields: Fields = { edges: title, kind, edge_id: id, endpoints, from, to, delegate: endpoints,
    rework: body, ports: endpoints };
  endpoints.append(from);
  if (edge.output_port !== undefined) {
    fields.output_port = element("code", edge.output_port);
    endpoints.append(".", fields.output_port);
  }
  endpoints.append(" → ", to);
  if (edge.input_port !== undefined) {
    fields.input_port = element("code", edge.input_port);
    endpoints.append(".", fields.input_port);
  }
  body.append(title, endpoints);
  if (edge.on !== undefined || edge.max_reworks !== undefined || edge.kind === "rework") {
    const budget = element("div", "", "workflow-muted");
    fields.on = element("span", "触发 " + (edge.on ?? "未声明"));
    fields.max_reworks = element("span", "返工上限 " + (edge.max_reworks ?? "未声明"));
    budget.append(fields.on, " · ", fields.max_reworks);
    body.append(budget);
  }
  return { body, title, fields };
}

function group(label: string, children: HTMLElement[]) {
  const block = element("details", "", "workflow-group");
  block.open = true;
  block.append(element("summary", label), ...children);
  return block;
}

export function workflowDetail(saved: WorkflowGetResult, row: WorkflowSummary) {
  const graph = saved.workflow;
  const body = element("div");
  const heading = element("div", "", "line workflow-heading");
  const name = element("h3", graph.display_name);
  const source = element("p", workflowSource(row), "workflow-muted");
  const id = element("code", graph.workflow_id);
  const schema = element("span", "格式 v" + graph.schema_version);
  const metadata = element("div", "", "workflow-muted");
  metadata.append(id, " · ", schema, revision(saved.revision));
  const actions = element("div", "", "line");
  heading.append(name, actions);
  const hint = element("p", "", "workflow-muted");
  const output = element("div");
  output.setAttribute("role", "status");
  body.append(heading, source, metadata, hint, output);

  const limits = element("dl", "", "fields");
  const fields: Fields = {
    workflow: name, display_name: name, state: source, schema_version: schema, workflow_id: id, limits,
    terminal_ids: field(limits, "终点", graph.terminal_ids.join("、") || "未指定"),
    default_node_retries: field(limits, "默认重试", String(graph.limits.default_node_retries)),
    max_reworks_per_edge: field(limits, "单边返工上限", String(graph.limits.max_reworks_per_edge)),
    max_total_attempts: field(limits, "总尝试上限", String(graph.limits.max_total_attempts)),
  };
  const nodeRows = graph.nodes.map(n => nodeView(n, graph));
  const edgeRows = graph.edges.map(edgeView);
  const nodeList = group(`节点 · ${nodeRows.length}`, nodeRows.map(n => n.body));
  const edgeList = group(`连线 · ${edgeRows.length}`, edgeRows.map(e => e.body));
  fields.nodes = nodeList.querySelector("summary")!;
  fields.edges = edgeList.querySelector("summary")!;
  body.append(group("终点与预算", [limits]), nodeList, edgeList);

  function anchor(target: WorkflowLocation) {
    const item = resolveWorkflowLocation(graph, target);
    if (!item) return;
    if (item.kind === "graph") return target.field && fields[target.field];
    const row = (item.kind === "node" ? nodeRows : edgeRows)[item.index];
    return target.field ? row.fields[target.field] : row.title;
  }

  function locate(target: WorkflowLocation) {
    const focus = anchor(target);
    if (!focus || !body.isConnected) return false;
    for (let item = focus.parentElement; item && item !== body; item = item.parentElement) {
      if (item instanceof HTMLDetailsElement) item.open = true;
    }
    if (focus.tagName !== "SUMMARY") focus.tabIndex = -1;
    focus.focus({ preventScroll: true });
    focus.scrollIntoView({ block: "center" });
    return true;
  }

  function diagnostic(d: WorkflowDiagnostic) {
    const text = diagnosticText(d);
    if (!anchor(d)) {
      const suffix = resolveWorkflowLocation(graph, d) ? "" : "。标识缺失或重复，无法唯一定位。";
      return element("p", text + suffix, "workflow-issue");
    }
    const button = element("button", text + " · 定位", "workflow-issue");
    button.title = d.reason;
    button.onclick = () => locate(d);
    return button;
  }
  if (saved.diagnostic) output.before(diagnostic(saved.diagnostic));
  return { body, actions, hint, output, locate, diagnostic };
}
