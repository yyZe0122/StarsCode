import { t } from "./i18n";
import { preset, presets, type ProfilePreset } from "./profile-presets";
import type { ProfilePermission, ProfileRef, ProfileScope, WorkflowNode, WorkflowPresetKey, WorkflowV1 } from "./types";
import { createWorkflowDraft, workflowLimits } from "./workflow-draft";
import { checkConnections, initialReworks } from "./workflow-edges";
import { connectTaskSummary } from "./workflow-summary";
import { workspaceKey } from "./workflow-workspace";

function role(name: string) {
  return presets.find(item => item.names[0] === name)!;
}

const stages = {
  findings: role("代码探索"),
  review: role("代码审查"),
  fix: role("缺陷修复"),
  implementation: preset("planet", "功能开发", "Feature developer",
    ["按需求实现功能，说明改动和待验证项。", "Implement the feature and summarize changes and remaining checks."], ["file_write", "shell"]),
  verification: role("测试验证"),
  backend: role("后端开发"),
  frontend: role("前端开发"),
  research: role("技术调研"),
  document: role("文档编写"),
  approval: undefined,
};
type Stage = keyof typeof stages;

function workflow(key: WorkflowPresetKey, name: string, purpose: string, path: Stage[], returns: [Stage, Stage][] = []) {
  const planets = path.flatMap(id => stages[id] ?? []);
  const permissions = new Set<ProfilePermission>(["task"]);
  for (const planet of planets) for (const key of planet.permissions) permissions.add(key);
  const star = { ...role("交付协调"), permissions: [...permissions] };
  if (permissions.size === 1) star.name = t("只读协调", "Read-only coordinator");
  return { key, name, purpose, path, returns, roles: [star, ...planets], limits: workflowLimits(returns.length > 0) };
}

export type WorkflowPreset = ReturnType<typeof workflow>;
export const workflowPresets = [
  workflow("quick", t("快速定位", "Quick investigation"),
    t("追踪调用链，定位关键文件和问题线索。", "Trace a call path and find the files that explain an issue."), ["findings"]),
  workflow("review", t("独立审查", "Independent review"),
    t("先梳理代码，再由独立审查者列出风险。", "Explore the code, then get an independent review of the risks."), ["findings", "review"]),
  workflow("fix", t("缺陷修复", "Bug fix"),
    t("从定位原因到修复和验证，可按验证结果返工。", "Find the cause, fix it and repeat verification if needed."), ["findings", "fix", "verification"], [["verification", "fix"]]),
  workflow("delivery", t("完整开发", "Feature delivery"),
    t("完成探索、开发、独立审查和验证。", "Take a feature through exploration, implementation, review and verification."), ["findings", "implementation", "review", "verification"],
    [["review", "implementation"], ["verification", "implementation"]]),
  workflow("fullstack", t("前后端联调", "Full-stack integration"),
    t("按接口衔接后端与前端，再验证整体行为。", "Connect the backend and frontend, then verify them together."), ["backend", "frontend", "verification"],
    [["verification", "backend"], ["verification", "frontend"]]),
  workflow("docs", t("调研与文档", "Research and documentation"),
    t("核对一手资料并编写文档，交由你验收。", "Research primary sources and draft documentation for your approval."), ["research", "document", "approval"], [["approval", "document"]]),
];

export function stageName(stage: Stage) {
  return stages[stage]?.name ?? t("人工验收", "Human approval");
}

export function presetBudget(template: WorkflowPreset, graph?: WorkflowV1) {
  const { default_node_retries: retries, max_reworks_per_edge: cap, max_total_attempts: total } = graph?.limits ?? template.limits;
  const reworks = (from: Stage, to: Stage) => graph?.edges.find(e => e.kind === "rework" && e.from === from && e.to === to)?.max_reworks
    ?? initialReworks(template);
  const summary = [t(`默认重试 ${retries} 次`, `Default retries ${retries}`),
    cap && t(`单边返工上限 ${cap} 次`, `Rework cap per edge ${cap}`), t(`总尝试上限 ${total} 次`, `Total attempt limit ${total}`)];
  return { summary: summary.filter(Boolean).join(" · "), reworks };
}

export function minimumMode(spec: ProfilePreset) {
  return spec.permissions.some(key => key !== "task") ? "agent" : "plan";
}

// Stage keys also name their text artifacts. Only the star's task summary
// fans out. Every stage after the first consumes the preceding result.
export function presetGraph(template: WorkflowPreset, scope: ProfileScope, workflow_id: string, display_name: string,
  refs: ProfileRef[]): WorkflowV1 {
  const star: WorkflowNode = { node_id: "coordinator", kind: "star", profile_ref: refs[0] };
  const graph: WorkflowV1 = {
    schema_version: 1, workflow_id, display_name, state: "active", nodes: [star], edges: [],
    terminal_ids: [template.path.at(-1)!],
    limits: { ...template.limits },
  };
  const port = (id: Stage) => ({ port_id: id, type_id: id, modality: "text" as const });
  for (const [i, node_id] of template.path.entries()) {
    const node: WorkflowNode = node_id === "approval" ? { node_id, kind: "human_gate", required: true }
      : { node_id, kind: "planet", profile_ref: refs[i + 1], required: true, outputs: [port(node_id)] };
    graph.nodes.push(node);
    if (node.kind === "planet") connectTaskSummary(graph, star, node);
    if (!i) continue;
    const from = template.path[i - 1];
    (node.inputs ??= []).push(port(from));
    graph.edges.push({ edge_id: "deliver_" + from, kind: "artifact", from, to: node_id,
      output_port: from, input_port: from });
  }
  for (const [from, to] of template.returns) {
    graph.edges.push({ edge_id: from + "_to_" + to, kind: "rework", from, to, on: "changes_requested", max_reworks: initialReworks(graph) });
  }
  if (createWorkflowDraft(scope, graph).check() || checkConnections(graph)) throw { code: "workflow_invalid" };
  return graph;
}

// Global targets are shared across workspaces, including uncertain writes.
export function presetLockKey(workspace: string, scope: ProfileScope, kind: "profile" | "workflow", id: string) {
  return JSON.stringify([scope === "global" ? "" : workspaceKey(workspace), scope, kind, id]);
}
