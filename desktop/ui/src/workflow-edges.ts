import { businessIdHint, setupBusinessIdInput, validBusinessId } from "./business-id";
import { t, locale } from "./i18n";
import { bindContextMenu, controlItem, copyItem } from "./context-menu";
import { input, label, select } from "./provider-editor";
import { element } from "./turn";
import type {
  WorkflowDiagnosticField, WorkflowEdge, WorkflowEdgeKind, WorkflowNode, WorkflowPort, WorkflowV1,
} from "./types";
import type { WorkflowDraft } from "./workflow-draft";
import { nextWorkflowId } from "./workflow-fields";

export const edgeKinds = { delegate: t("委派", "Delegation"), precedes: t("前置", "Prerequisite"), artifact: t("产物", "Artifact"), rework: t("返工", "Rework") };
export const nodeKinds = { star: t("恒星", "Star"), planet: t("行星", "Planet"), human_gate: t("人工门", "Human gate") };
export const modalities = { text: t("文本", "Text"), image: t("图片", "Image"), video: t("视频", "Video") };

export function initialReworks(graph: Pick<WorkflowV1, "limits">) {
  return Math.min(2, graph.limits.max_reworks_per_edge || 2);
}

// References are by ID, but a physical declaration can contain duplicate
// rows. Keep every row editable and resolve only unambiguous references.
export function uniqueNodes(graph: WorkflowV1) {
  const nodes = new Map<string, WorkflowNode>();
  const seen = new Set<string>();
  for (const node of graph.nodes) {
    const id = node.node_id;
    if (!validBusinessId(id)) continue;
    if (seen.has(id)) nodes.delete(id);
    else nodes.set(id, node);
    seen.add(id);
  }
  return nodes;
}

function port(ports: WorkflowPort[] | undefined, id: string | undefined) {
  const matches = ports?.filter(p => p.port_id === id && validBusinessId(p.port_id));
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

export function checkEdge(graph: WorkflowV1, nodes: Map<string, WorkflowNode>, edge: WorkflowEdge, original?: WorkflowEdge): Issue | undefined {
  const fail = (field: WorkflowDiagnosticField, message: string) => ({ edge, field, message });
  const others = graph.edges.filter(e => e !== original);
  const { edge_id, kind, from, to, output_port, input_port, on, max_reworks } = edge;
  if (!validBusinessId(edge_id)) return fail("edge_id", t("连线 ID · ", "Edge ID · ") + businessIdHint);
  if (others.some(e => e.edge_id === edge_id)) return fail("edge_id", t("连线 ID 重复。", "Duplicate edge ID."));
  const source = nodes.get(from);
  const target = nodes.get(to);
  if (!source) return fail("from", t("请选择 ID 有效且唯一的起点。", "Choose a source with a valid, unique ID."));
  if (!target || source === target || target.kind === "star") return fail("to", t("请选择不同于起点、ID 唯一的行星或人工门。",
    "Choose a planet or human gate with a unique ID, distinct from the source."));
  if (kind !== "artifact" && (output_port !== undefined || input_port !== undefined)) {
    return fail("kind", t("仅产物连线可设置端口。", "Only artifact edges can specify ports."));
  }
  if (kind !== "rework" && (on !== undefined || max_reworks !== undefined)) {
    return fail("kind", t("仅返工连线可设置触发条件和额度。", "Only rework edges can have a trigger and limit."));
  }
  if (kind === "delegate") {
    if (source.kind !== "star") return fail("from", t("委派须从恒星发出。", "Delegation must start at the star."));
    if (target.kind !== "planet" || others.some(e => e.kind === "delegate" && e.to === to)) {
      return fail("to", t("只可委派给尚未收到委派的行星。", "Choose a planet that has not yet received a delegation."));
    }
    return;
  }
  if (kind === "rework") {
    if (source.kind === "star") return fail("from", t("仅行星或人工门可发起返工。", "Only planets and human gates can request rework."));
    if (target.kind !== "planet" || !successors(others, to, nodes).has(from)) {
      return fail("to", t("返工须退回沿前置或产物路径的严格前驱行星。",
        "Rework must go to a planet strictly upstream along prerequisite or artifact edges."));
    }
    if (others.some(e => e.kind === kind && e.from === from && e.to === to)) return fail("to", t("同向返工连线重复。", "A rework edge already connects these nodes in this direction."));
    if (on !== "changes_requested") return fail("on", t("返工须由 changes_requested 触发。", "Rework must be triggered by changes_requested."));
    const max = graph.limits.max_reworks_per_edge;
    if (!max_reworks || !Number.isInteger(max_reworks) || max_reworks < 1 || max_reworks > max || max_reworks > 8) {
      if (max > 0) {
        const ceiling = Math.min(8, max);
        return fail("max_reworks", locale === "zh-CN"
          ? `返工次数须为 1–${ceiling} 的整数。`
          : `The rework limit must be an integer from 1 to ${ceiling}.`);
      }
      return fail("max_reworks", t("请先提高单边返工上限。", "Raise the rework limit per edge first."));
    }
    return;
  }
  if (graph.terminal_ids.includes(from)) return fail("from", t("起点已是终点，请先移除对应终点。", "The source is a terminal node. Remove its terminal designation first."));
  if (successors(others, to, nodes).has(from)) return fail("to", t("这条连线会形成环。", "This edge would create a cycle."));
  if (kind === "artifact") {
    const out = port(source.outputs, output_port);
    const into = port(target.inputs, input_port);
    if (source.kind === "human_gate" || !out || !validBusinessId(out.type_id)) return fail("output_port", t("请选择有效且唯一的输出端口。", "Choose a valid, unique output port."));
    if (!into || !validBusinessId(into.type_id)) return fail("input_port", t("请选择有效且唯一的输入端口。", "Choose a valid, unique input port."));
    if (out.type_id !== into.type_id || out.modality !== into.modality) return fail("input_port", t("两端的类型 ID 和模态须一致。", "Type IDs and modalities must match at both ends."));
    if (others.some(e => e.kind === kind && e.to === to && e.input_port === input_port)) {
      return fail("input_port", t("该输入端口已有生产者。输出端口可连接多个不同输入。",
        "This input port already has a producer. An output port can feed multiple inputs."));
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
      return { node, field: "delegate", message: t("此行星缺少来自恒星的委派。", "The star has not delegated to this planet.") };
    }
    for (const p of node.inputs ?? []) {
      if (!incoming.some(e => e.kind === "artifact" && e.input_port === p.port_id)) {
        return { node, field: "inputs", message: t("输入端口 ", "Input port ") + p.port_id + t(" 缺少生产者。", " has no producer.") };
      }
    }
    if (!reachable.has(node.node_id)) return { node, field: "edges", message: t("恒星无法到达此节点。", "The star cannot reach this node.") };
    const next = successors(graph.edges, node.node_id, nodes);
    const needed = graph.terminal_ids.some(id => id === node.node_id || next.has(id));
    if (node.required !== false && !needed) return { node, field: "required", message: t("此必经节点无法到达终点。", "This required node cannot reach a terminal.") };
    if (needed && node.kind === "planet") attempts++;
  }
  if (attempts > graph.limits.max_total_attempts) return { field: "max_total_attempts", message: t("总尝试上限至少需要 ", "Set the total attempt limit to at least ") + attempts + t(" 次。", ".") };
}

function description(edge: WorkflowEdge, index: number) {
  const { edge_id, kind, from, to, output_port, input_port, on, max_reworks } = edge;
  const source = from + (output_port === undefined ? "" : "." + output_port);
  const target = to + (input_port === undefined ? "" : "." + input_port);
  const limit = max_reworks === undefined ? "" : locale === "zh-CN" ? ` · ${max_reworks} 次` : ` · Limit ${max_reworks}`;
  return "#" + (index + 1) + " " + edgeKinds[kind] + " · " + edge_id + " · " + source + " → " + target
    + (on ? " · " + on : "") + limit;
}

function button(text: string, click: () => void, style = "") {
  const control = element("button", text, style);
  control.type = "button";
  control.onclick = event => { if (event.detail <= 1) click(); };
  return control;
}

// Keep only the removed row and its position. Reusing the object also
// preserves model selection evidence held by the draft's WeakMap.
export function offerDeletionUndo(draft: WorkflowDraft, fields: HTMLElement, current: () => boolean,
  message: string, restore: () => void) {
  const version = draft.generation();
  const editor = fields.closest(".workflow-graph-editor");
  const notice = element("div", "", "workflow-deletion");
  notice.setAttribute("role", "status");
  const clear = draft.onChange(() => {
    notice.remove();
    clear();
  });
  const undo = button(t("撤销", "Undo"), () => {
    if (!notice.isConnected || !fields.isConnected || !current() || !draft.current(version)) return;
    if (editor?.querySelector(".workflow-link-form:not([hidden])")) return;
    restore();
    draft.changed();
  });
  notice.append(element("span", message), undo);
  (editor?.querySelector(".workflow-graph-toolbar") ?? fields).append(notice);
}

function choices(field: HTMLSelectElement, rows: [string, string][], value: string, preserve = false) {
  field.replaceChildren(new Option(t("请选择", "Select"), ""));
  for (const [id, text] of rows) field.add(new Option(text, id));
  if (value && !rows.some(([id]) => id === value) && preserve) {
    const missing = new Option(value + t("（不可用，请重选）", " (unavailable, choose again)"), value);
    missing.disabled = true;
    field.add(missing);
  }
  field.value = preserve || rows.some(([id]) => id === value) ? value : rows.length === 1 ? rows[0][0] : "";
}

export function availablePorts(ports: WorkflowPort[] = []) {
  const seen = new Set<string>();
  const unique = new Map<string, WorkflowPort>();
  for (const p of ports) {
    if (seen.has(p.port_id)) unique.delete(p.port_id);
    else if (validBusinessId(p.port_id) && validBusinessId(p.type_id)) unique.set(p.port_id, p);
    seen.add(p.port_id);
  }
  return Array.from(unique.values());
}

function matches(output: WorkflowPort, input: WorkflowPort) {
  return output.type_id === input.type_id && output.modality === input.modality;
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
  fields.setAttribute("aria-label", t("群星系统连线", "Workflow edges"));
  const list = element("ul");
  const form = element("div", "", "workflow-link-form");
  const directory = element("div");
  const selection = element("section", "", "workflow-edge-selection");
  directory.append(element("h3", t("完整连线列表", "All edges")), list);
  fields.append(directory, selection, form);
  let selected: WorkflowEdge[] = [];
  let active: { pick(node: WorkflowNode): void; focus(field?: WorkflowDiagnosticField): void; collapse(): void } | undefined;

  function show(view: HTMLElement) {
    directory.hidden = view !== directory;
    form.hidden = view !== form;
    selection.hidden = view !== selection;
    if (selection.hidden) {
      selected = [];
      selection.replaceChildren();
    }
    fields.scrollTop = 0;
  }

  function inspect(edge: WorkflowEdge, summary?: WorkflowEdge) {
    if (active || !options.current() || !graph.edges.includes(edge)) return;
    const parts = selected = summary ? [edge, summary] : [edge];
    selection.replaceChildren(element("h3", edge.from + " → " + edge.to));
    for (const part of parts) {
      const name = part === summary ? t("任务摘要", "Task summary") : edgeKinds[part.kind];
      const block = element("section");
      const actions = element("div", "", "workflow-edit-actions");
      actions.append(button(t("编辑", "Edit"), () => begin(part)),
        button(t("删除", "Delete"), () => removeParts([part]), "danger-outline"));
      block.append(element("strong", name), element("p", description(part, graph.edges.indexOf(part)), "workflow-muted"));
      if (summary) {
        block.append(element("p", part === summary
          ? t("删除后不再传递任务摘要。保留端口，需重连或移除行星输入。", "Stops summary delivery. Ports remain. Reconnect or remove the planet input.")
          : t("删除后行星失去委派，须重新委派后才能生效。", "Restore the planet’s assignment before this change can take effect.")));
      }
      block.append(actions);
      selection.append(block);
    }
    if (summary) selection.append(button(t("同时删除两条连线", "Delete both edges"), () => removeParts(parts), "danger-outline"));
    show(selection);
    options.open();
    options.highlight(edge);
    selection.querySelector("button")!.focus({ preventScroll: true });
  }

  function removeParts(parts: WorkflowEdge[]) {
    if (!options.current() || !parts.every(edge => graph.edges.includes(edge))) return;
    const previous = graph.edges;
    graph.edges = previous.filter(edge => !parts.includes(edge));
    active?.collapse();
    show(directory);
    draft.changed();
    focusList();
    offerDeletionUndo(draft, fields, options.current, t("已删除连线 · ", "Edge removed · ") + parts.map(p => p.edge_id).join(" + "),
      () => { graph.edges = previous; });
  }

  function focusList() {
    show(directory);
    const target = list.querySelector("button") ?? directory;
    if (target === directory) target.tabIndex = -1;
    target.focus();
  }

  function update() {
    if (selected.some(edge => !graph.edges.includes(edge))) show(directory);
    list.replaceChildren();
    for (const [index, edge] of graph.edges.entries()) {
      const row = element("li");
      const edit = button(description(edge, index), () => begin(edge), "quiet");
      edit.title = t("定位并编辑此连线", "Locate and edit this edge");
      edit.onfocus = () => options.highlight(edge);
      bindContextMenu(row, () => {
        const version = draft.generation();
        return { current: () => options.current() && draft.current(version) && !active && graph.edges[index] === edge,
          items: [controlItem(edit, edit.title), copyItem(t("复制连线 ID", "Copy edge ID"), edge.edge_id)] };
      });
      row.append(edit);
      list.append(row);
    }
    if (!graph.edges.length) list.append(element("li", t("从恒星向每颗行星添加一条委派连线。", "Add one delegation edge from the star to each planet."), "workflow-muted"));
  }

  function begin(original?: WorkflowEdge, field?: WorkflowDiagnosticField) {
    if (active || !options.current() || (!original && graph.edges.length >= 256)) return;
    const nodes = uniqueNodes(graph);
    const index = original ? graph.edges.indexOf(original) : -1;
    if (original && index < 0) return;
    const header = element("h3", original ? t("编辑连线 #", "Edit edge #") + (index + 1) : t("添加连线", "Add edge"));
    const kind = select(edgeKinds);
    const initial = original ?? draft.edge;
    kind.value = initial?.kind ?? "delegate";
    const id = input(initial?.edge_id ?? nextWorkflowId("edge", graph.edges.map(e => e.edge_id)));
    id.required = true;
    setupBusinessIdInput(id);
    const from = element("select");
    const to = element("select");
    const output = element("select");
    const into = element("select");
    const ports = element("div", "", "workflow-edit-row");
    ports.append(label(t("输出端口", "Output ports"), output), label(t("输入端口", "Input ports"), into));
    const limit = element("select");
    const ceiling = Math.min(8, graph.limits.max_reworks_per_edge);
    const limits: [string, string][] = [];
    for (let n = 1; n <= ceiling; n++) limits.push([String(n), String(n)]);
    choices(limit, limits, String(initial?.max_reworks ?? initialReworks(graph)), true);
    limit.options[0].disabled = true;
    const budget = label(t("返工次数 · 触发条件 changes_requested", "Rework limit · Triggered by changes_requested"), limit);
    const note = element("p", "", "workflow-muted");
    const problem = element("p", "", "workflow-link-warning");
    problem.setAttribute("role", "status");
    const actions = element("div", "", "workflow-edit-actions");
    const accept = button(original ? t("完成", "Done") : t("添加连线", "Add edge"), commit, "primary");
    actions.append(accept);
    if (!original) actions.append(button(t("取消添加", "Cancel addition"), () => {
      draft.edge = undefined;
      finish(undefined, true);
    }));
    const controls: Partial<Record<WorkflowDiagnosticField, HTMLElement>> = {
      edge_id: id, kind, from, to, endpoints: from, delegate: from, rework: to,
      ports: output, output_port: output, input_port: into, on: limit, max_reworks: limit,
    };
    const endpoints = element("div", "", "workflow-edit-row");
    endpoints.append(label(t("起点", "Source"), from), label(t("目标", "Target"), to));
    const line = element("div", "", "workflow-edit-row");
    line.append(label(t("关系", "Relationship"), kind), label(t("连线 ID", "Edge ID"), id));
    form.replaceChildren(header);
    if (original) {
      form.append(element("p", description(original, index), "workflow-muted"));
      actions.append(button(t("删除连线", "Delete edge"), () => removeParts([original!]), "danger-outline workflow-link-delete"));
    }
    form.append(note, line, endpoints, ports, budget, problem, actions);
    let picking = from;
    const others = graph.edges.filter(edge => edge !== original);
    const occupied = new Set(others.filter(e => e.kind === "artifact").map(e => JSON.stringify([e.to, e.input_port])));
    const rows = Array.from(nodes.values());
    const inputs = new Map(rows.map(n => [n, availablePorts(n.inputs).filter(p => !occupied.has(JSON.stringify([n.node_id, p.port_id])))] as const));
    const reversed = others.map(e => ({ ...e, from: e.to, to: e.from }));
    const upstream = new Map(rows.map(n => [n, successors(reversed, n.node_id, nodes)] as const));
    function targetsFor(source: WorkflowNode, relation: string) {
      const incoming = upstream.get(source)!;
      return rows.filter(n => {
        if (n === source || n.kind === "star") return false;
        if (relation === "delegate") return n.kind === "planet" && !others.some(e => e.kind === "delegate" && e.to === n.node_id);
        if (relation === "rework") return n.kind === "planet" && incoming.has(n.node_id)
          && !others.some(e => e.kind === "rework" && e.from === source.node_id && e.to === n.node_id);
        return !incoming.has(n.node_id);
      });
    }
    const outputChoices = new Map(rows.map(source => {
      const targets = targetsFor(source, "artifact");
      return [source, availablePorts(source.outputs).filter(p => targets.some(n => inputs.get(n)!.some(q => matches(p, q))))] as const;
    }));
    const nodeRow = (n: WorkflowNode): [string, string] => [n.node_id, nodeKinds[n.kind] + " · " + n.node_id];
    const portRow = (p: WorkflowPort): [string, string] => [p.port_id, p.port_id + " · " + p.type_id + " · " + modalities[p.modality]];

    function link(control?: HTMLSelectElement) {
      // Preserve an invalid physical edge on open. Only an explicit change
      // can replace it, and a port ID is meaningful only on its owner.
      const saved = control ? undefined : initial;
      const preserve = !!saved;
      const relation = kind.value;
      const sourceRows = rows.filter(n => {
        if (relation === "delegate") return n.kind === "star";
        if (relation === "rework") return n.kind !== "star";
        return !graph.terminal_ids.includes(n.node_id)
          && (relation !== "artifact" || n.kind !== "human_gate" && outputChoices.get(n)!.length > 0);
      });
      const previous = saved?.from ?? from.value;
      if (!control || control === kind) choices(from, sourceRows.map(nodeRow), previous, preserve);
      const source = sourceRows.find(n => n.node_id === from.value);
      const targets = source ? targetsFor(source, relation) : [];
      const artifact = relation === "artifact";
      const out = artifact && source ? outputChoices.get(source)! : [];
      const oldOut = saved ? saved.output_port ?? "" : control === from || previous !== from.value ? "" : output.value;
      choices(output, out.map(portRow), oldOut, preserve);
      const selected = out.find(p => p.port_id === output.value);
      const compatible = (n: WorkflowNode) => inputs.get(n)!.filter(p => selected ? matches(selected, p) : out.some(q => matches(q, p)));
      const candidates = artifact ? targets.filter(n => compatible(n).length) : targets;
      const oldTo = saved?.to ?? to.value;
      choices(to, candidates.map(nodeRow), oldTo, preserve);
      const target = candidates.find(n => n.node_id === to.value);
      const oldIn = saved ? saved.input_port ?? "" : control === to || oldTo !== to.value ? "" : into.value;
      choices(into, artifact && target ? compatible(target).map(portRow) : [], oldIn, preserve);
      if (!preserve && artifact && target && !selected) {
        const match = inputs.get(target)!.find(p => p.port_id === into.value);
        const available = out.filter(p => match ? matches(p, match) : inputs.get(target)!.some(q => matches(p, q)));
        if (available.length === 1) output.value = available[0].port_id;
      }
      picking = source && (!target || control === from) ? to : from;
    }
    link();

    // Construct the requested variant once. Never carry stale ports or
    // rework attributes across a kind change or rewrite an untouched row.
    function value(): WorkflowEdge {
      const edge: WorkflowEdge = { edge_id: id.value, kind: kind.value as WorkflowEdgeKind, from: from.value, to: to.value };
      if (edge.kind === "artifact") {
        edge.output_port = output.value;
        edge.input_port = into.value;
      } else if (edge.kind === "rework") {
        edge.on = "changes_requested";
        edge.max_reworks = Number(limit.value);
      }
      return edge;
    }

    function preview(changed = false, text = false) {
      const edge = value();
      if (changed) {
        if (original) graph.edges[index] = original = edge;
        else draft.edge = edge;
        draft.changed(text ? "text" : "edit");
      }
      ports.hidden = edge.kind !== "artifact";
      budget.hidden = edge.kind !== "rework";
      limit.disabled = budget.hidden;
      note.textContent = picking === from
        ? t("可在画布点选起点，或使用下拉框。Esc 收起。", "Choose the source on the canvas or from the dropdown. Press Esc to collapse.")
        : t("可在画布点选目标，或使用下拉框。Esc 收起。", "Choose the target on the canvas or from the dropdown. Press Esc to collapse.");
      const issue = checkEdge(graph, nodes, edge, original);
      const noPorts = edge.kind === "artifact" && !Array.from(from.options).some(o => o.value && !o.disabled);
      problem.textContent = noPorts ? t("没有可连接的端口。请检查两端的类型 ID、模态、依赖方向及输入端口占用。",
        "No compatible ports. Check type IDs, modalities, dependency direction and whether input ports are already connected.") : issue?.message ?? "";
      accept.disabled = !original && !!issue;
      options.highlight(edge, original);
    }

    function pick(node: WorkflowNode) {
      if (nodes.get(node.node_id) !== node) {
        problem.textContent = t("请先为该节点设置有效且唯一的 ID。", "Give this node a valid, unique ID first.");
        accept.disabled = true;
        return;
      }
      if (!Array.from(picking.options).some(option => !option.disabled && option.value === node.node_id)) {
        problem.textContent = t("当前端点不可用，请核对关系、前置和端口类型。", "This endpoint is unavailable. Check the relationship, prerequisites and port types.");
        accept.disabled = true;
        return;
      }
      if (picking.value !== node.node_id) {
        picking.value = node.node_id;
        link(picking);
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
      else update();
      form.replaceChildren();
      show(directory);
      const position = selected ? graph.edges.indexOf(selected) : -1;
      options.highlight(position < 0 ? undefined : selected);
      if (position < 0) focusList();
      else list.children[position].querySelector("button")!.focus();
    }

    function commit() {
      if (!options.current() || !form.contains(accept)) return;
      if (original) return finish(original);
      const edge = value();
      if (checkEdge(graph, nodes, edge) || graph.edges.length >= 256) return;
      graph.edges.push(edge);
      draft.edge = undefined;
      finish(edge, true);
    }

    active = { focus, pick, collapse: () => finish(original) };
    if (!original && !draft.edge) {
      draft.edge = value();
      draft.changed("preview");
    }
    for (const control of [kind, id, from, to, output, into, limit]) {
      control.oninput = () => {
        if (control === from || control === to || control === kind || control === output || control === into) link(control);
        preview(true, control === id);
      };
    }
    show(form);
    options.open();
    preview();
    const source = nodes.get(from.value);
    if (source) options.reveal(source);
    focus(field ?? (original ? "edge_id" : "from"));
  }

  update();
  show(directory);
  return { fields, update, begin, inspect, focus: focusList,
    get active() { return active; } };
}
