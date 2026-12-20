import { businessIdHint, validBusinessId } from "./business-id";
import { t } from "./i18n";
import type {
  ProfileScope, WorkflowDiagnosticField, WorkflowEdge, WorkflowNode, WorkflowPort, WorkflowV1,
} from "./types";
import { validNodeModel } from "./workflow-types";
import type { WorkflowPick } from "./workflow-model-choice";

export type PortDirection = "inputs" | "outputs";
export type PortTarget = { direction: PortDirection; port: WorkflowPort };

const priority = { global: 0, workspace: 1, project: 2 };

// Keep row identity throughout an edit. An ID in a physical declaration may
// have several owners, including two ports on the same side of the same node.
export function workflowReferences(graph: WorkflowV1, node: WorkflowNode, target?: PortTarget) {
  const id = node.node_id;
  const side = target?.direction === "inputs" ? "to" : "from";
  const key = side === "to" ? "input_port" : "output_port";
  const ports = target ? node[target.direction]! : [];
  const original = target ? target.port.port_id : id;
  const ambiguous = graph.nodes.some(n => n !== node && n.node_id === id)
    || !!(target && ports.some(p => p !== target.port && p.port_id === original));
  const edges = graph.edges.filter(e => target
    ? e.kind === "artifact" && e[side] === id && e[key] === original
    : e.from === id || e.to === id);
  const terminals = target ? [] : graph.terminal_ids.flatMap((value, index) => value === id ? [index] : []);

  // Capture these once per input session. Passing through another ID while
  // typing must never pick up that row's edges or a dangling reference.
  const outgoing = edges.filter(e => e.from === id);
  const incoming = edges.filter(e => e.to === id);
  function rename(value: string) {
    if (target) target.port.port_id = value;
    else node.node_id = value;
    if (ambiguous) return;
    const collision = target ? ports.some(p => p !== target.port && p.port_id === value)
      : graph.nodes.some(n => n !== node && n.node_id === value);
    const next = collision ? original : value;
    if (target) {
      for (const edge of edges) edge[key] = next;
    } else {
      for (const edge of outgoing) edge.from = next;
      for (const edge of incoming) edge.to = next;
      for (const index of terminals) graph.terminal_ids[index] = next;
    }
  }

  function remove() {
    if (target) {
      ports.splice(ports.indexOf(target.port), 1);
      if (!ports.length) delete node[target.direction];
    } else {
      graph.nodes.splice(graph.nodes.indexOf(node), 1);
    }
    if (ambiguous) return;
    const deleted = new Set(edges);
    graph.edges = graph.edges.filter(edge => !deleted.has(edge));
    if (!target) graph.terminal_ids = graph.terminal_ids.filter(value => value !== id);
  }
  return { edges, terminals, ambiguous, rename, remove };
}

export interface WorkflowDraftIssue {
  field: WorkflowDiagnosticField;
  message: string;
  node?: WorkflowNode;
  port?: WorkflowPort;
  terminal?: number;
}

function inRange(value: number, min: number, max: number) {
  return Number.isInteger(value) && value >= min && value <= max;
}

// Only local form constraints. Core checks the complete graph, effective
// budgets, project overrides and active profiles on save.
function validate(graph: WorkflowV1, scope: ProfileScope): WorkflowDraftIssue | undefined {
  if (!validBusinessId(graph.workflow_id)) return { field: "workflow_id", message: t("群星系统 ID · ", "Workflow ID · ") + businessIdHint };
  if (!/\P{White_Space}/u.test(graph.display_name)) return { field: "display_name", message: t("请填写显示名。", "Enter a display name.") };
  const { limits, nodes, terminal_ids, edges } = graph;
  if (!inRange(limits.default_node_retries, 0, 8)) return { field: "default_node_retries", message: t("默认重试须为 0–8 的整数。", "Default retries must be an integer from 0 to 8.") };
  if (!inRange(limits.max_reworks_per_edge, 0, 8)) return { field: "max_reworks_per_edge", message: t("单边返工须为 0–8 的整数。", "The rework limit per edge must be an integer from 0 to 8.") };
  if (!inRange(limits.max_total_attempts, 1, 1024)) return { field: "max_total_attempts", message: t("总尝试须为 1–1024 的整数。", "Total attempts must be an integer from 1 to 1,024.") };
  if (nodes.length > 64 || nodes.filter(n => n.kind === "star").length !== 1 || !nodes.some(n => n.kind === "planet")) {
    return { field: "nodes", message: t("须有一颗恒星和至少一颗行星，最多 64 个节点。",
      "Use one star and at least one planet, with up to 64 nodes in total.") };
  }
  const ids = new Set<string>();
  for (const node of nodes) {
    const { node_id, kind, profile_ref: ref, max_retries } = node;
    if (!validBusinessId(node_id)) return { node, field: "node_id", message: t("节点 ID · ", "Node ID · ") + businessIdHint };
    if (ids.has(node_id)) return { node, field: "node_id", message: t("节点 ID 重复，改名不会转移同名引用。",
      "Duplicate node ID. Renaming this node will leave references to the shared ID unchanged.") };
    ids.add(node_id);
    if (!validNodeModel(node)) return { node, field: "model",
      message: kind === "human_gate" ? t("人工门不能指定模型。", "Human gates cannot specify a model.") : t("请使用完整的 实例/模型 引用，或清除节点模型。", "Enter a full instance/model reference or clear the node model.") };
    if (kind === "human_gate") {
      if (ref) return { node, field: "profile_ref", message: t("人工门不能绑定模板。", "Human gates cannot have a template.") };
    } else if (!ref || !validBusinessId(ref.profile_id) || !/^[0-9a-f]{64}$/.test(ref.revision)
        || !(priority[ref.scope] <= priority[scope])) {
      return { node, field: "profile_ref", message: t("请选择本层或更低层的同类模板。", "Choose a template of the same kind in this scope or a lower one.") };
    }
    if (kind === "star" && node.required !== undefined) {
      return { node, field: "required", message: t("恒星不能声明必经属性。", "Stars cannot have a required flag.") };
    }
    if (max_retries !== undefined && (kind !== "planet" || !inRange(max_retries, 0, 8))) {
      return { node, field: "max_retries", message: t("仅行星可设重试，须为 0–8 的整数。", "Only planets can have retries. Enter an integer from 0 to 8.") };
    }
    for (const field of ["inputs", "outputs"] as const) {
      const ports = node[field] ?? [];
      if (ports.length && (field === "inputs" ? kind === "star" : kind === "human_gate")) {
        return { node, field, message: field === "inputs" ? t("恒星不能有输入端口。", "Stars cannot have input ports.") : t("人工门不能有输出端口。", "Human gates cannot have output ports.") };
      }
      const seen = new Set<string>();
      for (const port of ports) {
        if (!validBusinessId(port.port_id)) return { node, port, field: "port_id", message: t("端口 ID · ", "Port ID · ") + businessIdHint };
        if (seen.has(port.port_id)) return { node, port, field: "port_id", message: t("同方向端口 ID 重复，改名不会转移同名引用。",
          "Duplicate port ID in this direction. Renaming this port will leave references to the shared ID unchanged.") };
        if (!validBusinessId(port.type_id)) return { node, port, field: "type_id", message: t("类型 ID · ", "Type ID · ") + businessIdHint };
        seen.add(port.port_id);
      }
    }
  }
  if (!terminal_ids.length) return { field: "terminal_ids", message: t("请至少指定一个终点。", "Choose at least one terminal node.") };
  const sinks = terminalChoices(graph);
  const seen = new Set<string>();
  for (const [terminal, id] of terminal_ids.entries()) {
    if (!sinks.has(id) || seen.has(id)) {
      return { field: "terminal_ids", terminal, message: t("终点须唯一、存在、非恒星且没有前置或产物后继。",
        "Each terminal must be a distinct existing node other than the star, with no outgoing prerequisite or artifact edges.") };
    }
    seen.add(id);
  }
  if (edges.length < 1 || edges.length > 256) return { field: "edges", message: t("请设置 1–256 条连线。", "Add between 1 and 256 edges.") };
  return checkWorkflowSize(graph);
}

export function checkWorkflowSize(graph: WorkflowV1): WorkflowDraftIssue | undefined {
  const { nodes, limits } = graph;
  // Include defaults and Go's string escaping in the normalized size, without
  // changing inherited retry limits in the draft or the submitted declaration.
  const normalized = nodes.map(n => ({
    ...n, required: n.kind === "star" ? undefined : n.required ?? true,
    max_retries: n.kind === "planet" ? n.max_retries ?? limits.default_node_retries : undefined,
  }));
  const raw = JSON.stringify(graph);
  const canonical = JSON.stringify({ ...graph, nodes: normalized }).replace(/[<>&\u2028\u2029]/g, "\\u0000");
  const encoder = new TextEncoder();
  if (encoder.encode(raw).length > 128 * 1024 || encoder.encode(canonical).length > 128 * 1024) {
    return { field: "workflow", message: t("群星系统原文和规范化内容均不能超过 128 KiB。",
      "Both the original and normalized workflows must fit within 128 KiB.") };
  }
}

export function terminalChoices(graph: WorkflowV1) {
  const ids = new Set<string>();
  const choices = new Set<string>();
  for (const { node_id, kind } of graph.nodes) {
    if (ids.has(node_id)) choices.delete(node_id);
    else if (kind !== "star" && validBusinessId(node_id)) choices.add(node_id);
    ids.add(node_id);
  }
  for (const edge of graph.edges) {
    if (edge.kind === "precedes" || edge.kind === "artifact") choices.delete(edge.from);
  }
  return choices;
}

export function workflowLimits(withRework = true) {
  return { default_node_retries: 2, max_reworks_per_edge: withRework ? 4 : 0, max_total_attempts: 128 };
}

export type GraphInput = {
  graph: WorkflowV1;
  attempts: string;
  followName: boolean;
  edge?: WorkflowEdge;
  picks: (WorkflowPick | null)[];
};

// Only graph declarations and the control values the editor can change.
// No catalog rows, prompts, permissions, DOM state or runtime evidence.
export function graphFields(input: GraphInput): GraphInput {
  const { graph, attempts, followName } = input;
  const { workflow_id, display_name, state, terminal_ids, workflow_preset } = graph;
  const { default_node_retries, max_reworks_per_edge, max_total_attempts } = graph.limits;
  const port = ({ port_id, type_id, modality }: WorkflowPort) => ({ port_id, type_id, modality });
  const edge = ({ edge_id, from, to, kind, on, input_port, output_port, max_reworks }: WorkflowEdge): WorkflowEdge => ({
    edge_id, from, to, kind, ...(on !== undefined && { on }), ...(input_port !== undefined && { input_port }),
    ...(output_port !== undefined && { output_port }), ...(max_reworks !== undefined && { max_reworks }),
  });
  return {
    graph: { schema_version: 1, workflow_id, display_name, state, terminal_ids, ...(workflow_preset && { workflow_preset }),
      limits: { default_node_retries, max_reworks_per_edge, max_total_attempts }, edges: graph.edges.map(edge),
      nodes: graph.nodes.map(({ node_id, kind, model, profile_ref: ref, inputs, outputs, required, max_retries, layout }) => ({
        node_id, kind, ...(model !== undefined && { model }), ...(inputs && { inputs: inputs.map(port) }),
        ...(outputs && { outputs: outputs.map(port) }), ...(required !== undefined && { required }),
        ...(max_retries !== undefined && { max_retries }), ...(layout && { layout: { x: layout.x, y: layout.y } }),
        ...(ref && { profile_ref: { scope: ref.scope, profile_id: ref.profile_id, revision: ref.revision } }),
      })),
    },
    followName, attempts, ...(input.edge && { edge: edge(input.edge) }),
    picks: input.picks.map(pick => pick && ({ model: pick.model, ...(pick.driver && { driver: pick.driver }),
      ...(pick.configured !== undefined && { configured: pick.configured }) })),
  };
}

type Change = "edit" | "text" | "preview";

// Canvas and forms mutate the same graph and call changed() once per edit.
// Only an independent, validated snapshot may leave the editor for a write.
export function createWorkflowDraft(scope: ProfileScope, saved?: WorkflowV1, input?: GraphInput, draftId = "") {
  const graph: WorkflowV1 = saved ? structuredClone(saved) : {
    schema_version: 1, workflow_id: "", display_name: "", state: "active",
    nodes: [], edges: [], terminal_ids: [],
    limits: workflowLimits(),
  };
  let original = JSON.stringify(graph);
  if (input) Object.assign(graph, input.graph);
  let fixedId = saved?.workflow_id;
  let followName = input?.followName ?? !saved;
  let edge = input?.edge;
  let attempts = input?.attempts ?? String(graph.limits.max_total_attempts);
  function setAttempts(text: string) {
    attempts = text;
    graph.limits.max_total_attempts = /^\d+$/.test(text) ? Number(text) : NaN;
  }
  if (input) setAttempts(attempts);
  function snapshot(): GraphInput {
    return { graph: structuredClone(graph), attempts, followName, ...(edge && { edge: { ...edge } }),
      picks: graph.nodes.map(node => model(node) ?? null) };
  }

  function rename(name: string) {
    graph.display_name = name;
    if (followName) graph.workflow_id = validBusinessId(name) ? name : "";
    changed("text");
  }
  function setId(id: string) {
    if (fixedId !== undefined) return;
    followName = false;
    graph.workflow_id = id;
    changed("text");
  }
  // Only a confirmed write fixes the identity of a newly created graph.
  // Retain the live node objects, selection, model evidence and viewport.
  function savedVersion(snapshot: WorkflowV1) {
    fixedId = snapshot.workflow_id;
    followName = false;
    original = JSON.stringify(snapshot);
  }
  const picks = new WeakMap<WorkflowNode, WorkflowPick>();
  function model(node: WorkflowNode): WorkflowPick | undefined {
    if (node.model === undefined) return;
    const pick = picks.get(node);
    return pick?.model === node.model ? pick : { model: node.model };
  }
  function setModel(node: WorkflowNode, value: WorkflowPick | undefined) {
    if (value) {
      picks.set(node, value);
      node.model = value.model;
    } else {
      picks.delete(node);
      delete node.model;
    }
  }
  input?.picks.forEach((pick, i) => {
    if (pick && graph.nodes[i]?.model === pick.model) picks.set(graph.nodes[i], pick);
  });
  const listeners = new Set<(change: Change) => void>();
  let generation = 0;
  let closed = false;
  function changed(change: Change = "edit") {
    generation++;
    listeners.forEach(listener => listener(change));
  }
  function setScope(next: ProfileScope) {
    if (closed || fixedId !== undefined || next === scope) return;
    scope = next;
    changed();
  }
  function onChange(listener: (change: Change) => void) {
    listeners.add(listener);
    return () => listeners.delete(listener);
  }
  function check(): WorkflowDraftIssue | undefined {
    if (fixedId !== undefined && graph.workflow_id !== fixedId) return { field: "workflow_id", message: t("不能更改已有群星系统的 ID。", "The ID of an existing workflow cannot change.") };
    return validate(graph, scope);
  }
  function read(show?: (issue: WorkflowDraftIssue) => void) {
    if (closed) return;
    const issue = check();
    if (issue) {
      show?.(issue);
      return;
    }
    return structuredClone(graph);
  }
  function close() {
    closed = true;
    generation++;
    listeners.clear();
  }
  return {
    graph, draftId, snapshot, get attempts() { return attempts; }, setAttempts,
    get edge() { return edge; }, set edge(next: WorkflowEdge | undefined) { edge = next; },
    get scope() { return scope; }, get creating() { return fixedId === undefined; },
    setScope, rename, setId, savedVersion, changed, onChange, check, read, close, model, setModel,
    generation: () => generation, dirty: () => JSON.stringify(graph) !== original,
    current: (version: number) => !closed && generation === version,
  };
}

export type WorkflowDraft = ReturnType<typeof createWorkflowDraft>;
