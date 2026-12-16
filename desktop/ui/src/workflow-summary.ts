import { t } from "./i18n";
import type { WorkflowDiagnosticField, WorkflowEdge, WorkflowNode, WorkflowPort, WorkflowV1 } from "./types";
import { checkWorkflowSize, type PortDirection } from "./workflow-draft";
import { checkEdge, uniqueNodes } from "./workflow-edges";
import { nextWorkflowId } from "./workflow-fields";

const summary = "task_summary";
export const summaryLabel = t("委派 · 任务摘要", "Delegate · Task summary");

function exact(port: WorkflowPort) {
  return port.port_id === summary && port.type_id === summary && port.modality === "text";
}

function summaryPorts(node: WorkflowNode, side: PortDirection) {
  return (node[side] ?? []).filter(p => p.port_id === summary);
}

function incoming(graph: WorkflowV1, planet: WorkflowNode) {
  const edges = graph.edges.filter(e => e.to === planet.node_id);
  return {
    delegates: edges.filter(e => e.kind === "delegate"),
    producers: edges.filter(e => e.kind === "artifact" && e.input_port === summary),
  };
}

export function hasTaskSummary(graph: WorkflowV1, star: WorkflowNode, planet: WorkflowNode): boolean {
  if (star.kind !== "star" || planet.kind !== "planet") return false;
  const outputs = summaryPorts(star, "outputs");
  const inputs = summaryPorts(planet, "inputs");
  if (outputs.length !== 1 || !exact(outputs[0]) || inputs.length !== 1 || !exact(inputs[0])) return false;
  const { delegates, producers } = incoming(graph, planet);
  if (delegates.length !== 1 || delegates[0].from !== star.node_id || producers.length !== 1
      || producers[0].from !== star.node_id || producers[0].output_port !== summary) return false;
  const nodes = uniqueNodes(graph);
  return nodes.get(star.node_id) === star && nodes.get(planet.node_id) === planet
    && graph.nodes.filter(n => n.kind === "star").length === 1
    && !checkEdge(graph, nodes, delegates[0], delegates[0]) && !checkEdge(graph, nodes, producers[0], producers[0]);
}

export class SummaryConflict extends Error {
  constructor(message: string, readonly node: WorkflowNode, readonly field: WorkflowDiagnosticField) {
    super(message);
  }
}

export interface ConnectionDelta {
  edges: WorkflowEdge[];
  ports: { node: WorkflowNode; side: PortDirection; port: WorkflowPort }[];
}

// Validate both existing and proposed rows against the same prospective graph.
// The original objects remain owned by the editor, including its role picks.
export function planTaskSummary(graph: WorkflowV1, star: WorkflowNode, planet: WorkflowNode,
    checkProfile?: (node: WorkflowNode) => string | undefined): ConnectionDelta {
  const nodes = uniqueNodes(graph);
  const invalidStar = star.kind !== "star" || nodes.get(star.node_id) !== star
    || graph.nodes.filter(n => n.kind === "star").length !== 1;
  if (invalidStar || planet.kind !== "planet" || nodes.get(planet.node_id) !== planet) {
    throw new SummaryConflict(t("请核对唯一恒星、目标行星和节点 ID。", "Check the single star, target planet and unique node IDs."),
      invalidStar ? star : planet, "node_id");
  }
  const { delegates, producers } = incoming(graph, planet);
  const from = star.node_id;
  const to = planet.node_id;
  if (delegates.length > 1 || delegates.some(e => e.from !== from)) {
    throw new SummaryConflict(t("行星的委派冲突，请核对连线。", "Check conflicting delegations to this planet."), planet, "edges");
  }
  if (producers.length > 1 || producers.some(e => e.from !== from || e.output_port !== summary)) {
    throw new SummaryConflict(t("行星输入 task_summary 已有其他生产者。", "Another producer owns the planet's task_summary input."), planet, "inputs");
  }
  const ports: ConnectionDelta["ports"] = [];
  function prepare(node: WorkflowNode, side: PortDirection) {
    const existing = summaryPorts(node, side);
    if (existing.length > 1 || existing.some(p => !exact(p))) {
      throw new SummaryConflict(side === "outputs"
        ? t("请核对恒星输出 task_summary 的唯一性、同名类型与文本模态。", "Check the star output. Use one task_summary port with type task_summary and text modality.")
        : t("请核对行星输入 task_summary 的唯一性、同名类型与文本模态。", "Check the planet input. Use one task_summary port with type task_summary and text modality."), node, side);
    }
    if (existing.length) return;
    if (side === "outputs" && graph.edges.some(e => e.kind === "artifact" && e.from === from
        && e.output_port === summary && e !== producers[0])) {
      throw new SummaryConflict(t("其他连线引用了缺失的恒星输出 task_summary，请先修正。",
        "Fix other edges referring to the missing task_summary star output first."), node, side);
    }
    const port: WorkflowPort = { port_id: summary, type_id: summary, modality: "text" };
    ports.push({ node, side, port });
    nodes.set(node.node_id, { ...node, [side]: [...node[side] ?? [], port] });
  }
  prepare(star, "outputs");
  prepare(planet, "inputs");
  for (const node of [star, planet]) {
    const problem = checkProfile?.(nodes.get(node.node_id)!);
    if (problem) throw new SummaryConflict(problem, node, "profile_ref");
  }
  const edges: WorkflowEdge[] = [];
  const reserved = graph.edges.map(e => e.edge_id);
  if (!delegates.length) edges.push({ edge_id: nextWorkflowId("delegate", reserved), kind: "delegate", from, to });
  if (!producers.length) edges.push({ edge_id: nextWorkflowId(summary, reserved), kind: "artifact", from, to,
    output_port: summary, input_port: summary });
  const next = { ...graph, nodes: graph.nodes.map(n => nodes.get(n.node_id) ?? n), edges: [...graph.edges, ...edges] };
  if (next.edges.length > 256 || graph.nodes.length > 64) {
    throw new SummaryConflict(t("补齐后将超过 256 条连线或 64 个节点。", "This would exceed 256 edges or 64 nodes."), planet, "edges");
  }
  for (const edge of [...delegates, ...producers, ...edges]) {
    const issue = checkEdge(next, nodes, edge, edge);
    if (issue) throw new SummaryConflict(issue.message, planet, "edges");
  }
  const issue = checkWorkflowSize(next);
  if (issue) throw new SummaryConflict(issue.message, planet, "edges");
  return { edges, ports };
}

export function applyConnection(graph: WorkflowV1, delta: ConnectionDelta) {
  for (const { node, side, port } of delta.ports) (node[side] ??= []).push(port);
  graph.edges.push(...delta.edges);
}

export function connectTaskSummary(graph: WorkflowV1, star: WorkflowNode, planet: WorkflowNode): void {
  applyConnection(graph, planTaskSummary(graph, star, planet));
}
