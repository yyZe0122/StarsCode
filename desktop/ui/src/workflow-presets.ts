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
    ["按验收条件实现功能，处理反馈并保留已有改动。逐项说明位置、取舍、验证依据和缺口。",
      "Implement the criteria, address feedback and preserve existing work. Map each criterion to edits, trade-offs, evidence and gaps."], ["file_write", "shell"]),
  verification: role("测试验证"),
  backend: role("后端开发"),
  frontend: role("前端开发"),
  research: role("技术调研"),
  document: role("文档编写"),
  approval: undefined,
};
type Stage = keyof typeof stages;

// Exact bilingual text identifies saved built-ins across renames. Keep the
// prior supervisor's shared wording separate from each route's focus.
type Pair = [string, string];
const earlier: Record<"coordinator" | Exclude<Stage, "approval">, Pair> = {
  coordinator: ["按依赖派发任务，核对产物后交付。失败时先查原因，在剩余额度内有针对性地重试。遇到阻塞时说明原因并结束本轮，等待人工决策。",
    "Delegate in dependency order and verify outputs before delivery. Diagnose failures before retrying within the remaining budget. If blocked, explain why and end the turn to await a human decision."],
  findings: ["追踪调用链，给出明确结论，逐项附文件路径、行号和证据，标明未核实之处。",
    "Trace the call chain and state a clear conclusion. Cite file paths, line numbers and evidence for each finding. Flag anything unverified."],
  review: ["明确给出通过或要求修改的结论。按风险列出问题，附文件路径、行号和影响。无问题时说明已核查的范围。",
    "Give a clear verdict to approve or request changes. Rank findings by risk with file paths, line numbers and impact. If none are found, state what you checked."],
  fix: ["定位根因，用最小改动修复同类问题。", "Find the root cause and fix the class of bugs with a minimal change."],
  implementation: ["按需求实现功能，说明改动和待验证项。", "Implement the feature and summarize changes and remaining checks."],
  verification: ["按授权执行验证，报告通过项和失败证据。", "Run authorized checks and report passes and evidence of failures."],
  backend: ["实现业务逻辑，核对输入、权限与错误处理。", "Implement the business logic and check inputs, permissions and error handling."],
  frontend: ["按需求实现界面，兼顾键盘与窄屏操作。", "Build the requested UI with keyboard and narrow-screen support."],
  research: ["查阅一手资料，附上链接和不确定项。", "Consult primary sources, link to them and flag uncertainties."],
  document: ["按当前行为写清使用步骤和限制。", "Document how to use the current features and explain their limits."],
};

const previous: Record<Exclude<Stage, "approval">, Pair> = {
  findings: ["只读追踪入口、触发条件、调用链和影响范围。给出文件、行号与关键证据，区分已证实结论和待核实假设。",
    "Trace the entry point, trigger, call path and impact without changes. Cite files, lines and key evidence. Separate confirmed findings from hypotheses to verify."],
  review: ["只读独立核对要求与实际改动。按严重程度列出触发条件、文件行号、影响和修复建议。依据证据给出结论，注明已查范围和未验证项。",
    "Independently check requirements against the changes without editing. Rank findings by severity with triggers, file and line references, impact and suggested fixes. Base the verdict on evidence and state coverage and gaps."],
  fix: ["从触发条件追到根因，检查同类影响并做最小修复。交代改动位置、回归证据和待验证路径。",
    "Trace the trigger to its root cause, assess similar paths and make the smallest complete fix. Identify changes, regression evidence and paths still to check."],
  implementation: ["按验收条件实现功能，处理反馈并保护已有改动。逐项交代实现位置、设计取舍、验证证据和待验项。",
    "Implement each acceptance criterion, address feedback and preserve existing work. Map criteria to changed locations, design decisions, verification evidence and remaining checks."],
  verification: ["按验收条件逐项验证，只执行获准的检查。列出预期、实际结果和证据。失败时指出复现条件及责任侧，未获授权或缺证据的项标为未验证。",
    "Run only authorized checks against each acceptance criterion. Report expected and actual results with evidence. For failures give reproduction steps and the responsible component. Mark unauthorized or unsupported checks as unverified."],
  backend: ["按需求实现业务逻辑，核对输入和权限边界。给出请求、成功响应与异常样例，列明改动位置和验证依据。",
    "Implement the requested behavior and check input and permission boundaries. Provide example requests, successful responses and errors, changed locations and verification evidence."],
  frontend: ["按接口样例实现界面，覆盖加载、空态、异常和键盘操作。交代请求与响应映射、改动位置和按授权验证的结果。",
    "Implement the UI against interface examples, including loading, empty, error and keyboard flows. Report request and response mappings, changed locations and results of authorized checks."],
  research: ["只读核对一手资料。按结论列出出处、适用版本和限制，区分证实、推断与未证实项。",
    "Check primary sources without changes. Give sources, applicable versions and limits for each claim. Distinguish evidence, inference and unverified points."],
  document: ["依据已核实的实现和一手来源编写文档，写清版本、步骤、示例和限制。列出修改位置，标明待核实内容。",
    "Document verified behavior from the implementation and primary sources. Include versions, steps, examples and limits. Identify changed sections and flag unverified claims."],
};
const previousFocus: Record<WorkflowPresetKey, Pair> = {
  quick: ["从入口和触发条件追踪调用，给出定位证据及验证假设的下一步。",
    "trace calls from the entry point and trigger. Report evidence for the location and how to test remaining hypotheses."],
  review: ["将探索依据交给独立审查者。即使发现阻断问题也正常交付分级报告。没有返工边，不发结构化退回。",
    "pass investigation evidence to an independent reviewer. Deliver a severity-ranked report even for blocking findings. There is no rework edge. Do not issue a structured return."],
  fix: ["核对触发条件、根因、同类影响和回归证据。验证发现缺陷时将复现依据退回修复。",
    "check triggers, root cause, related paths and regression evidence. Return verified defects to the fixer with reproduction details."],
  delivery: ["逐项传递验收条件、实现位置、改动和审查证据。审查或验证要求修改时退回开发，复核新结果并列出待验项。",
    "carry each criterion, implementation location, change and review evidence forward. Route review or verification corrections to development. Recheck revised results and list outstanding checks."],
  fullstack: ["传递接口样例和异常约定。按端到端证据区分后端响应与前端处理问题，反馈指明返工对象、复现条件和预期。",
    "pass interface examples and error behavior forward. Use end-to-end evidence to distinguish backend responses from frontend handling. Target feedback to the responsible side with a reproduction and expected behavior."],
  docs: ["将一手来源、适用版本和未证实项交给编写者。保留人工验收，退回时按意见修订后再送审，禁止代替用户放行。",
    "give the writer primary sources, applicable versions and unverified points. Require human approval. Return requested edits to the writer and resubmit for review. Never approve on the user's behalf."],
};

function previousStar(key: WorkflowPresetKey, readOnly: boolean): Pair {
  const base = readOnly ? ["只读组织调查，禁止修改。按依赖分工并核实证据，区分事实、假设和待查项。无进展时停止重试，说明原因。",
    "Coordinate a read-only investigation. Make no changes. Delegate in dependency order, verify evidence and separate facts, hypotheses and open questions. Stop stalled retries and explain the blocker."]
    : ["按依赖传递目标、约束和验收条件，核实最新结果。按反馈定位责任方，在剩余额度内针对原因返工。无进展时停止重试，说明阻塞和待决事项。",
      "Pass goals, constraints and acceptance criteria in dependency order. Check current results. Direct feedback to the responsible party within the remaining budget. If progress stalls, stop retrying and report blockers and decisions needed."];
  const focus = previousFocus[key];
  return [base[0] + "监督此星链时，" + focus[0] + "仅在本轮注册了 task_notebook 时使用它。先读完并处理新增要求，按需更新 plan 的进度、data 的关键证据和 notes 的决策依据。记录不能授权。",
    [base[1], "When supervising this workflow, " + focus[1], "Use task_notebook only when registered this turn. Read and address all new requirements first. As needed, track progress in plan, key evidence in data and decision reasons in notes. Records grant no authority."].join(" ")];
}

const readOnly = preset("star", "只读协调", "Read-only coordinator",
  ["只读分工，禁止修改。核实依据，无进展就停止重试。",
    "Coordinate read-only work. Make no changes. Check claims and stop stalled retries."], ["task"]);

const supervision: Pair = [
  "按图分派，禁止直接改文件。无路线请用户决定。逐项核对证据，列出缺口和失败。仅在本轮注册了 task_notebook 时用它处理新增要求，按需更新 plan、data、notes。记录不授权。",
  "Follow the graph. Never edit files directly. Ask the user if no route applies. Check evidence for each requirement. Report gaps and failures. Use task_notebook only when registered this turn. Address new requirements and update plan, data and notes as needed. Records grant no authority.",
];

function workflow(key: WorkflowPresetKey, name: string, purpose: string, focus: Pair, path: Stage[], returns: [Stage, Stage][] = []) {
  const planets = path.flatMap(id => id === "approval" ? [] : [{ ...stages[id], previous: previous[id], earlier: earlier[id] }]);
  const permissions = new Set<ProfilePermission>(["task"]);
  for (const planet of planets) for (const key of planet.permissions) permissions.add(key);
  const base = permissions.size === 1 ? readOnly : role("交付协调");
  const prompts: Pair = [base.prompts[0] + "监督星链时，" + focus[0] + supervision[0],
    [base.prompts[1], "In this workflow, " + focus[1], supervision[1]].join(" ")];
  const star = { ...base, prompt: t(...prompts), prompts, previous: previousStar(key, base === readOnly),
    earlier: earlier.coordinator, permissions: [...permissions] };
  return { key, name, purpose, path, returns, roles: [star, ...planets], limits: workflowLimits(returns.length > 0) };
}

export type WorkflowPreset = ReturnType<typeof workflow>;
export const workflowPresets = [
  workflow("quick", t("快速定位", "Quick investigation"),
    t("追踪调用链，定位关键文件和问题线索。", "Trace a call path and find the files that explain an issue."),
    ["从入口和触发条件追踪调用，给出证据和验证假设的下一步。",
      "trace calls from the entry point and trigger. Cite evidence and how to check hypotheses."], ["findings"]),
  workflow("review", t("独立审查", "Independent review"),
    t("先梳理代码，再由独立审查者列出风险。", "Explore the code, then get an independent review of the risks."),
    ["将探索依据交独立审查。发现阻断问题也正常交付分级报告，保留未通过结论。无回边，不发结构化退回指令。",
      "pass findings to independent review. Deliver a severity-ranked report even for blocking findings. Keep failures visible. There is no rework edge. Do not issue a rework order."], ["findings", "review"]),
  workflow("fix", t("缺陷修复", "Bug fix"),
    t("从定位原因到修复和验证，可按验证结果返工。", "Find the cause, fix it and repeat verification if needed."),
    ["核对根因、同类影响和回归证据。验证退回修复时附触发条件。",
      "check the root cause, related paths and regression evidence. Give the fixer reproduction steps on return."],
    ["findings", "fix", "verification"], [["verification", "fix"]]),
  workflow("delivery", t("完整开发", "Feature delivery"),
    t("完成探索、开发、独立审查和验证。", "Take a feature through exploration, implementation, review and verification."),
    ["按验收条件传递实现位置、改动和审查证据。审查或验证退回开发后，复核新版并列出待验项。",
      "trace each criterion to changes and review evidence. Return requested fixes to development. Recheck revisions and list outstanding checks."],
    ["findings", "implementation", "review", "verification"],
    [["review", "implementation"], ["verification", "implementation"]]),
  workflow("fullstack", t("前后端联调", "Full-stack integration"),
    t("按接口衔接后端与前端，再验证整体行为。", "Connect the backend and frontend, then verify them together."),
    ["传递接口样例和异常约定。按复现证据区分后端响应与前端处理，指明返工对象和预期。",
      "pass interface examples and error cases forward. Compare backend responses with frontend handling. Give the responsible side a reproduction and expected result."],
    ["backend", "frontend", "verification"],
    [["verification", "backend"], ["verification", "frontend"]]),
  workflow("docs", t("调研与文档", "Research and documentation"),
    t("核对一手资料并编写文档，交由你验收。", "Research primary sources and draft documentation for your approval."),
    ["将一手来源、适用版本和未证实项交给编写者。保留人工验收，退回后修订再审，禁止代替用户放行。",
      "give the writer primary sources, versions and unverified points. Resubmit revisions for human approval. Never approve for the user."],
    ["research", "document", "approval"], [["approval", "document"]]),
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
