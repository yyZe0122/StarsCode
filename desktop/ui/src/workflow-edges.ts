import { input, label, select } from "./provider-editor";
import { element } from "./turn";
import type {
  WorkflowDiagnosticField, WorkflowEdge, WorkflowEdgeKind, WorkflowNode, WorkflowPort, WorkflowV1,
} from "./types";
import { workflowId, type WorkflowDraft } from "./workflow-draft";

export const edgeKinds = { delegate: "委派", precedes: "前置", artifact: "产物", rework: "返工" };
export const nodeKinds = { star: "恒星", planet: "行星", human_gate: "人工门" };
const modalities = { text: "文本", image: "图片", video: "视频" };

// References are by ID, but a physical declaration can contain duplicate
// rows. Keep every row editable and resolve only unambiguous references.
export function uniqueNodes(graph: WorkflowV1) {
  const nodes = new Map<string, WorkflowNode>();
  const seen = new Set<string>();
  for (const node of graph.nodes) {
    const id = node.node_id;
    if (!workflowId.test(id)) continue;
    if (seen.has(id)) nodes.delete(id);
    else nodes.set(id, node);
    seen.add(id);
  }
  return nodes;
}

function port(ports: WorkflowPort[] | undefined, id: string | undefined) {
  const matches = ports?.filter(p => p.port_id === id && workflowId.test(p.port_id));
  return matches?.length === 1 ? matches[0] : undefined;
}

interface Issue {
  field: WorkflowDiagnosticField;
  message: string;
  edge?: WorkflowEdge;
  node?: WorkflowNode;
}

// Only dependency edges can establish a predecessor. In particular, when
// converting an edge, its old version cannot justify its replacement.
function successors(edges: WorkflowEdge[], start: string, nodes: Map<string, WorkflowNode>, delegate = false) {
  const seen = new Set<string>();
  const pending = [start];
  while (pending.length) {
    const id = pending.pop();
    for (const e of edges) {
      if (e.from !== id || !nodes.has(e.to) || seen.has(e.to)) continue;
      if (e.kind === "rework" || (!delegate && e.kind === "delegate")) continue;
      seen.add(e.to);
      pending.push(e.to);
    }
  }
  return seen;
}

function checkEdge(graph: WorkflowV1, nodes: Map<string, WorkflowNode>, edge: WorkflowEdge, original?: WorkflowEdge): Issue | undefined {
  const fail = (field: WorkflowDiagnosticField, message: string) => ({ edge, field, message });
  const others = graph.edges.filter(e => e !== original);
  const { edge_id, kind, from, to, output_port, input_port, on, max_reworks } = edge;
  if (!workflowId.test(edge_id)) return fail("edge_id", "ID 须以小写字母开头，只含小写字母、数字、下划线和连字符，最多 64 位。");
  if (others.some(e => e.edge_id === edge_id)) return fail("edge_id", "连线 ID 重复。");
  const source = nodes.get(from);
  const target = nodes.get(to);
  if (!source) return fail("from", "请选择 ID 有效且唯一的起点。");
  if (!target || source === target || target.kind === "star") return fail("to", "请选择不同于起点、ID 唯一的行星或人工门。");
  if (kind !== "artifact" && (output_port !== undefined || input_port !== undefined)) {
    return fail("kind", "仅产物连线可设置端口。");
  }
  if (kind !== "rework" && (on !== undefined || max_reworks !== undefined)) {
    return fail("kind", "仅返工连线可设置触发条件和额度。");
  }
  if (kind === "delegate") {
    if (source.kind !== "star") return fail("from", "委派须从恒星发出。");
    if (target.kind !== "planet" || others.some(e => e.kind === "delegate" && e.to === to)) {
      return fail("to", "只可委派给尚未收到委派的行星。");
    }
    return;
  }
  if (kind === "rework") {
    if (source.kind === "star") return fail("from", "仅行星或人工门可发起返工。");
    if (target.kind !== "planet" || !successors(others, to, nodes).has(from)) {
      return fail("to", "返工须退回沿前置或产物路径的严格前驱行星。");
    }
    if (others.some(e => e.kind === kind && e.from === from && e.to === to)) return fail("to", "同向返工连线重复。");
    if (on !== "changes_requested") return fail("on", "返工须由 changes_requested 触发。");
    const max = graph.limits.max_reworks_per_edge;
    if (!max_reworks || !Number.isInteger(max_reworks) || max_reworks < 1 || max_reworks > max || max_reworks > 8) {
      return fail("max_reworks", max > 0 ? "返工次数须为 1–" + Math.min(8, max) + " 的整数。" : "请先提高单边返工上限。");
    }
    return;
  }
  if (graph.terminal_ids.includes(from)) return fail("from", "起点已是终点，请先移除对应终点。");
  if (successors(others, to, nodes).has(from)) return fail("to", "这条连线会形成环。");
  if (kind === "artifact") {
    const out = port(source.outputs, output_port);
    const into = port(target.inputs, input_port);
    if (source.kind === "human_gate" || !out || !workflowId.test(out.type_id)) return fail("output_port", "请选择有效且唯一的输出端口。");
    if (!into || !workflowId.test(into.type_id)) return fail("input_port", "请选择有效且唯一的输入端口。");
    if (out.type_id !== into.type_id || out.modality !== into.modality) return fail("input_port", "两端的类型 ID 和模态须一致。");
    if (others.some(e => e.kind === kind && e.to === to && e.input_port === input_port)) {
      return fail("input_port", "该输入端口已有生产者。输出端口可连接多个不同输入。");
    }
  }
}

// Run after the node form has checked identifiers, terminal rows and limits.
export function checkConnections(graph: WorkflowV1): Issue | undefined {
  const nodes = uniqueNodes(graph);
  for (const edge of graph.edges) {
    const issue = checkEdge(graph, nodes, edge, edge);
    if (issue) return issue;
  }
  const star = graph.nodes.find(n => n.kind === "star")!;
  const reachable = successors(graph.edges, star.node_id, nodes, true);
  let attempts = 1;
  for (const node of graph.nodes) {
    if (node === star) continue;
    const incoming = graph.edges.filter(e => e.to === node.node_id);
    if (node.kind === "planet" && !incoming.some(e => e.kind === "delegate")) {
      return { node, field: "delegate", message: "此行星缺少来自恒星的委派。" };
    }
    for (const p of node.inputs ?? []) {
      if (!incoming.some(e => e.kind === "artifact" && e.input_port === p.port_id)) {
        return { node, field: "inputs", message: "输入端口 " + p.port_id + " 缺少生产者。" };
      }
    }
    if (!reachable.has(node.node_id)) return { node, field: "edges", message: "恒星无法到达此节点。" };
    const next = successors(graph.edges, node.node_id, nodes);
    const needed = graph.terminal_ids.some(id => id === node.node_id || next.has(id));
    if (node.required !== false && !needed) return { node, field: "required", message: "此必经节点无法到达终点。" };
    if (needed && node.kind === "planet") attempts++;
  }
  if (attempts > graph.limits.max_total_attempts) return { field: "max_total_attempts", message: "总尝试上限至少需要 " + attempts + " 次。" };
}

function description(edge: WorkflowEdge, index: number) {
  const { edge_id, kind, from, to, output_port, input_port, on, max_reworks } = edge;
  const source = from + (output_port === undefined ? "" : "." + output_port);
  const target = to + (input_port === undefined ? "" : "." + input_port);
  const limit = max_reworks === undefined ? "" : " · " + max_reworks + " 次";
  return "#" + (index + 1) + " " + edgeKinds[kind] + " · " + edge_id + " · " + source + " → " + target
    + (on ? " · " + on : "") + limit;
}

function button(text: string, click: () => void, style = "") {
  const control = element("button", text, style);
  control.type = "button";
  control.onclick = event => { if (event.detail <= 1) click(); };
  return control;
}

function choices(field: HTMLSelectElement, rows: [string, string][], value: string) {
  field.replaceChildren(new Option("请选择", ""));
  for (const [id, text] of rows) field.add(new Option(text, id));
  if (value && !rows.some(([id]) => id === value)) {
    const missing = new Option(value + "（缺失或重复）", value);
    missing.disabled = true;
    field.add(missing);
  }
  field.value = value;
}

interface EdgeOptions {
  current(): boolean;
  open(): void;
  highlight(edge?: WorkflowEdge, original?: WorkflowEdge): void;
  reveal(node: WorkflowNode): void;
}

export function createWorkflowEdges(draft: WorkflowDraft, options: EdgeOptions) {
  const { graph } = draft;
  const fields = element("section", "", "workflow-links");
  fields.setAttribute("aria-label", "群星系统连线");
  const list = element("ul");
  const add = button("添加连线", () => begin());
  const form = element("div", "", "workflow-link-form");
  const directory = element("div");
  directory.append(add, list);
  fields.append(directory, form);
  let active: { pick(node: WorkflowNode): void; focus(field?: WorkflowDiagnosticField): void; cancel(): void } | undefined;

  function update() {
    add.disabled = graph.edges.length >= 256;
    list.replaceChildren();
    for (const [index, edge] of graph.edges.entries()) {
      const row = element("li");
      const edit = button(description(edge, index), () => begin(edge), "quiet");
      edit.title = "定位并编辑此连线";
      edit.onfocus = () => options.highlight(edge);
      row.append(edit);
      list.append(row);
    }
    if (!graph.edges.length) list.append(element("li", "从恒星向每颗行星添加一条委派连线。", "workflow-muted"));
  }

  function begin(original?: WorkflowEdge, field?: WorkflowDiagnosticField) {
    if (active || !options.current() || (!original && add.disabled)) return;
    const nodes = uniqueNodes(graph);
    const index = original ? graph.edges.indexOf(original) : -1;
    if (original && index < 0) return;
    const header = element("h3", original ? "编辑连线 #" + (index + 1) : "添加连线");
    const kind = select(edgeKinds);
    kind.value = original?.kind ?? "delegate";
    const id = input(original?.edge_id);
    id.required = true;
    const from = element("select");
    const to = element("select");
    const rows: [string, string][] = Array.from(nodes, ([key, n]) => [key, nodeKinds[n.kind] + " · " + key]);
    choices(from, rows, original?.from ?? "");
    choices(to, rows, original?.to ?? "");
    const output = element("select");
    const into = element("select");
    const ports = element("div", "", "workflow-edit-row");
    ports.append(label("输出端口", output), label("输入端口", into));
    const limit = input(String(original?.max_reworks ?? 1));
    limit.type = "number";
    limit.min = "1";
    limit.max = String(Math.min(8, graph.limits.max_reworks_per_edge));
    const budget = label("返工次数 · 触发条件 changes_requested", limit);
    const note = element("p", "", "workflow-muted");
    const problem = element("p", "", "workflow-link-warning");
    problem.setAttribute("role", "status");
    const actions = element("div", "", "workflow-edit-actions");
    const accept = button(original ? "确认修改" : "确认添加", commit, "primary");
    actions.append(accept, button("取消", () => finish(original)));
    const controls: Partial<Record<WorkflowDiagnosticField, HTMLElement>> = {
      edge_id: id, kind, from, to, endpoints: from, delegate: from, rework: to,
      ports: output, output_port: output, input_port: into, on: limit, max_reworks: limit,
    };
    const endpoints = element("div", "", "workflow-edit-row");
    endpoints.append(label("起点", from), label("目标", to));
    const line = element("div", "", "workflow-edit-row");
    line.append(label("关系", kind), label("连线 ID", id));
    form.replaceChildren(header);
    if (original) {
      form.append(element("p", description(original, index), "workflow-muted"));
      actions.append(button("删除…", remove, "workflow-link-delete"));
    }
    form.append(note, endpoints, line, ports, budget, problem, actions);
    let picking = from;
    let deletion: HTMLElement | undefined;
    function portOptions(node: WorkflowNode | undefined, side: "inputs" | "outputs", target: HTMLSelectElement, value = "") {
      const items = node?.[side] ?? [];
      const counts = new Map<string, number>();
      for (const p of items) counts.set(p.port_id, (counts.get(p.port_id) ?? 0) + 1);
      const available = items.filter(p => workflowId.test(p.port_id) && counts.get(p.port_id) === 1);
      choices(target, available.map(p => [p.port_id, p.port_id + " · " + p.type_id + " · " + modalities[p.modality]]), value);
    }
    portOptions(nodes.get(from.value), "outputs", output, original?.output_port);
    portOptions(nodes.get(to.value), "inputs", into, original?.input_port);

    // Construct the requested variant once. Never carry stale ports or
    // rework attributes across a kind change or rewrite an untouched row.
    function value(): WorkflowEdge {
      const edge: WorkflowEdge = { edge_id: id.value, kind: kind.value as WorkflowEdgeKind, from: from.value, to: to.value };
      if (edge.kind === "artifact") {
        edge.output_port = output.value;
        edge.input_port = into.value;
      } else if (edge.kind === "rework") {
        edge.on = "changes_requested";
        edge.max_reworks = limit.valueAsNumber;
      }
      return edge;
    }

    function preview(changed = false) {
      // An in-progress edit invalidates a previous save confirmation even
      // when the user types the old value back. Apply only on confirmation.
      if (changed) {
        deletion?.remove();
        actions.hidden = false;
        draft.changed();
      }
      const edge = value();
      ports.hidden = edge.kind !== "artifact";
      budget.hidden = edge.kind !== "rework";
      limit.disabled = budget.hidden;
      note.textContent = "可在画布点选" + (picking === from ? "起点" : "目标") + "，或使用下拉框。Esc 取消。";
      const issue = checkEdge(graph, nodes, edge, original);
      problem.textContent = issue?.message ?? "";
      accept.disabled = !!issue;
      options.highlight(edge, original);
    }

    function endpoint(control: HTMLSelectElement) {
      if (control === from) portOptions(nodes.get(control.value), "outputs", output);
      else portOptions(nodes.get(control.value), "inputs", into);
      picking = control === from ? to : from;
    }

    function pick(node: WorkflowNode) {
      if (nodes.get(node.node_id) !== node) {
        problem.textContent = "请先为该节点设置有效且唯一的 ID。";
        accept.disabled = true;
        return;
      }
      if (picking.value !== node.node_id) {
        picking.value = node.node_id;
        endpoint(picking);
        return preview(true);
      }
      picking = picking === from ? to : from;
      preview();
    }

    function focus(key: WorkflowDiagnosticField = "edge_id") {
      const target = controls[key] ?? id;
      (target.closest("[hidden]") ? kind : target).focus();
    }

    function finish(selected?: WorkflowEdge, changed = false) {
      active = undefined;
      if (changed) draft.changed();
      form.replaceChildren();
      form.hidden = true;
      directory.hidden = false;
      options.highlight(selected);
      const position = selected ? graph.edges.indexOf(selected) : -1;
      (position < 0 ? add : list.children[position].querySelector("button")!).focus();
    }

    function commit() {
      const edge = value();
      if (!options.current() || !form.contains(accept) || checkEdge(graph, nodes, edge, original)) return;
      if (original ? graph.edges[index] !== original : graph.edges.length >= 256) return;
      if (original) graph.edges[index] = edge;
      else graph.edges.push(edge);
      finish(edge, true);
    }

    function remove() {
      const warning = element("p", "确认删除此连线？保留节点、端口和终点。", "workflow-link-warning");
      const cancel = button("保留连线", () => { confirmation.remove(); actions.hidden = false; focus(); });
      const confirmation = element("div", "", "workflow-edit-actions");
      confirmation.append(warning, cancel, button("确认删除", () => {
        if (!options.current() || !form.contains(confirmation) || graph.edges[index] !== original) return;
        graph.edges.splice(index, 1);
        finish(graph.edges[Math.min(index, graph.edges.length - 1)], true);
      }, "workflow-link-delete"));
      actions.hidden = true;
      deletion = confirmation;
      form.append(confirmation);
      cancel.focus();
    }

    active = { focus, pick, cancel: () => finish(original) };
    for (const control of [kind, id, from, to, output, into, limit]) {
      control.oninput = () => {
        if (control === from || control === to) endpoint(control);
        preview(true);
      };
    }
    directory.hidden = true;
    form.hidden = false;
    options.open();
    preview();
    const source = nodes.get(from.value);
    if (source) options.reveal(source);
    focus(field ?? (original ? "edge_id" : "from"));
  }

  update();
  form.hidden = true;
  return { fields, update, begin, focus: () => (add.disabled ? list.querySelector("button")! : add).focus(),
    get active() { return active; } };
}
