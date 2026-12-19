import { t } from "./i18n";
import type { WorkflowEdge, WorkflowNode, WorkflowPort, WorkflowV1 } from "./types";
import { checkWorkflowSize } from "./workflow-draft";
import { availablePorts, checkEdge, edgeKinds, initialReworks, modalities, uniqueNodes } from "./workflow-edges";
import { nextWorkflowId } from "./workflow-fields";
import { applyConnection, planTaskSummary, SummaryConflict, summaryLabel, type ConnectionDelta } from "./workflow-summary";

export type ConnectionChoice = { label: string } & ({ delta: ConnectionDelta } | { more(): ConnectionChoice[] });
export interface ConnectionTarget {
  choices: ConnectionChoice[];
  message: string;
  conflict?: SummaryConflict;
}

function single(edge: WorkflowEdge, label: string): ConnectionChoice {
  return { label, delta: { edges: [edge], ports: [] } };
}

// Group by exact type and modality. Keep a large set of equivalent ports
// linear in size until the user has picked one of the outputs.
function artifactChoices(graph: WorkflowV1, source: WorkflowNode, target: WorkflowNode, base: WorkflowEdge): ConnectionChoice[] {
  if (source.kind === "human_gate") return [];
  const used = new Set(graph.edges.filter(e => e.kind === "artifact" && e.to === base.to).map(e => e.input_port));
  const inputs = new Map<string, WorkflowPort[]>();
  const key = (p: WorkflowPort) => JSON.stringify([p.type_id, p.modality]);
  const name = (p: WorkflowPort) => [p.port_id, p.type_id, modalities[p.modality]].join(" · ");
  for (const port of availablePorts(target.inputs)) {
    if (used.has(port.port_id)) continue;
    const type = key(port);
    if (!inputs.has(type)) inputs.set(type, []);
    inputs.get(type)!.push(port);
  }
  const outputs = availablePorts(source.outputs).filter(port => inputs.has(key(port)));
  if (!outputs.length) return [];
  function pairs(out: WorkflowPort) {
    return inputs.get(key(out))!.map(into => single({ ...base, kind: "artifact", output_port: out.port_id, input_port: into.port_id },
      edgeKinds.artifact + " · " + out.port_id + " → " + into.port_id + " · " + out.type_id + " · " + modalities[out.modality]));
  }
  if (outputs.length === 1 && inputs.get(key(outputs[0]))!.length === 1) return pairs(outputs[0]);
  return [{ label: t("产物 · 选择端口…", "Artifact · Choose ports…"), more: () => outputs.length === 1 ? pairs(outputs[0])
    : outputs.map(out => ({ label: t("输出 · ", "Output · ") + name(out), more: () => pairs(out) })) }];
}

export function connectionTarget(graph: WorkflowV1, source: WorkflowNode, target: WorkflowNode,
    checkProfile?: (node: WorkflowNode) => string | undefined): ConnectionTarget {
  const blocked = (message: string) => ({ choices: [], message });
  if (source.kind === "star" && target.kind === "planet") {
    try {
      const delta = planTaskSummary(graph, source, target, checkProfile);
      if (!delta.edges.length && !delta.ports.length) return blocked(t("委派和任务摘要已连接。", "Delegation and task summary are already connected."));
      return { choices: [{ label: summaryLabel, delta }], message: summaryLabel };
    } catch (error) {
      if (!(error instanceof SummaryConflict)) throw error;
      return { ...blocked(error.message), conflict: error };
    }
  }
  if (graph.edges.length >= 256) return blocked(t("已达 256 条连线上限。", "The 256-edge limit has been reached."));
  const nodes = uniqueNodes(graph);
  const from = source.node_id;
  const to = target.node_id;
  if (nodes.get(from) !== source || nodes.get(to) !== target) {
    return blocked(t("请核对两端的节点 ID，须有效且唯一。", "Use valid, unique node IDs at both ends."));
  }
  const edge_id = nextWorkflowId("edge", graph.edges.map(e => e.edge_id));
  const stage: WorkflowEdge = { edge_id, kind: "precedes", from, to };
  const issue = checkEdge(graph, nodes, stage);
  const choices: ConnectionChoice[] = [];
  if (!issue) {
    if (!graph.edges.some(e => e.kind === "precedes" && e.from === from && e.to === to)) {
      choices.push(single(stage, edgeKinds.precedes));
    }
    choices.push(...artifactChoices(graph, source, target, stage));
    if (!choices.length) return blocked(t("已有前置关系，且没有可连接的端口。", "Already a prerequisite. No available port pairs."));
  } else {
    const max_reworks = initialReworks(graph);
    const rework: WorkflowEdge = { ...stage, kind: "rework", on: "changes_requested", max_reworks };
    const problem = checkEdge(graph, nodes, rework);
    if (problem) return blocked(problem.field === "max_reworks" || graph.edges.some(e => e.kind === "rework" && e.from === from && e.to === to)
      ? problem.message : issue.message);
    choices.push(single(rework, t(`返工 · 最多退回 ${max_reworks} 次`, `Rework · Return limit ${max_reworks}`)));
  }
  return { choices, message: choices.map(choice => choice.label).join(" / ") };
}

// The UI holds a choice only for the current edit generation. Recheck a
// concrete port pair here, after resolving any ambiguity in the picker.
export function commitConnection(graph: WorkflowV1, delta: ConnectionDelta) {
  const { edges, ports } = delta;
  if (!ports.length) {
    const next = { ...graph, edges: graph.edges.concat(edges) };
    if (next.edges.length > 256) throw new Error(t("最多 256 条连线。", "Use at most 256 edges."));
    const nodes = uniqueNodes(next);
    for (const edge of edges) {
      const issue = checkEdge(next, nodes, edge, edge);
      if (issue) throw new Error(issue.message);
    }
    const issue = checkWorkflowSize(next);
    if (issue) throw new Error(issue.message);
  }
  const created = edges.map(edge => ({ edge, original: JSON.stringify(edge) }));
  const added = ports.map(({ node, side, port }) => {
    const uses = (e: WorkflowEdge) => e.kind === "artifact" && (side === "outputs"
      ? e.from === node.node_id && e.output_port === port.port_id
      : e.to === node.node_id && e.input_port === port.port_id);
    // A pre-existing summary edge can itself be missing this port. Only
    // that unchanged reference may be restored to its original state.
    const prior = graph.edges.find(uses);
    const before = JSON.stringify(prior);
    const reused = (e: WorkflowEdge) => uses(e) && (e !== prior || JSON.stringify(e) !== before);
    return { node, side, port, absent: !node[side], original: JSON.stringify(port), reused };
  });
  applyConnection(graph, delta);

  // Undo only rows still owned by this action. Form edits replace edge
  // objects, whereas node and port renames mutate references in place.
  return function undo() {
    const remove = created.filter(({ edge, original }) => graph.edges.includes(edge) && JSON.stringify(edge) === original)
      .map(item => item.edge);
    let changed = false;
    if (remove.length) {
      const next = { ...graph, edges: graph.edges.filter(edge => !remove.includes(edge)) };
      const nodes = uniqueNodes(graph);
      const needed = next.edges.some(e => e.kind === "rework" && !checkEdge(graph, nodes, e, e) && checkEdge(next, nodes, e, e));
      if (!needed) {
        graph.edges = next.edges;
        changed = true;
      }
    }
    for (const { node, side, port, original, absent, reused } of added) {
      const items = node[side];
      if (!graph.nodes.includes(node) || !items?.includes(port) || JSON.stringify(port) !== original) continue;
      if (graph.edges.some(reused)) continue;
      items.splice(items.indexOf(port), 1);
      if (!items.length && absent) delete node[side];
      changed = true;
    }
    return changed;
  };
}
