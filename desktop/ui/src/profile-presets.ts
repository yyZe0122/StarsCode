import { t } from "./i18n";
import type { ProfileKind, ProfilePermission, ProfileSummary } from "./types";

export const kindNames = { star: t("恒星", "Star"), planet: t("行星", "Planet") };
export const permissionNames = {
  file_write: t("写文件", "Write files"), shell: "Shell", mcp: "MCP", task: t("分派子任务", "Delegate subtasks"),
};

export const permissionPlans = {
  defaults: t("保持模板默认", "Use template defaults"),
  native: t("Native 开发（写入 + Shell）", "Native development (write + Shell)"),
  official: t("官方 CLI 完整执行（写入 + Shell + MCP）", "Official CLI full execution (write + Shell + MCP)"),
  custom: t("自定义权限", "Custom permissions"),
};
export const officialAccessHint = t("官方 CLI 不提供严格只读沙箱。完整执行允许写文件、运行命令和调用 MCP，恒星还可分派子任务。",
  "Official CLIs do not provide a strict read-only sandbox. Full execution allows file writes, commands and MCP. Stars can also delegate subtasks.");
export const permissionCheckHint = t("已按当前权限在本地检查模型绑定，Core 预检以保存后的有效版本为准。",
  "Local permission check updated for the current model bindings. Core preflight uses the saved, effective version.");

export function developmentPermissions(kind: ProfileKind, official: boolean) {
  const permissions: ProfilePermission[] = kind === "star" ? ["task"] : [];
  permissions.push("file_write", "shell");
  if (official) permissions.push("mcp");
  return permissions;
}

export function preset(kind: ProfileKind, zh: string, en: string, prompts: [string, string], permissions: ProfilePermission[] = [], role = "general") {
  return { kind, names: [zh, en], name: t(zh, en), prompt: t(...prompts), prompts, permissions, role };
}

export type ProfilePreset = ReturnType<typeof preset> & { previous?: [string, string]; earlier?: [string, string] };

// These are starting points for new drafts only. Never merge them into a file.
export const presets = [
  preset("star", "主代理", "Lead agent",
    ["按用户目标和约束分工，核实关键结论。汇总方案取舍、实际结果、证据和未验证项。",
      "Delegate within the user's constraints and check key claims. Summarize choices, results, evidence and open checks."], ["task", "file_write", "shell"]),
  preset("star", "需求规划", "Requirements planner",
    ["只读梳理范围、约束和疑问。区分需求与建议，逐项给出验收条件和验证方法。",
      "Clarify scope, constraints and questions without edits. Separate requests from suggestions. Give acceptance criteria and checks for each request."]),
  preset("star", "架构设计", "Architect",
    ["只读核对接口和依赖。说明模块边界、取舍、风险和实施顺序，附依据。",
      "Inspect interfaces and dependencies without edits. Explain module boundaries, trade-offs, risks and implementation order with evidence."]),
  preset("star", "交付协调", "Delivery coordinator",
    ["按依赖分工，核实交付。根据反馈和剩余额度安排返工，无进展就停止重试。",
      "Delegate in dependency order and check results. Route feedback within budget and stop retrying if stalled."], ["task", "file_write", "shell"]),
  preset("planet", "代码探索", "Code explorer",
    ["只读追踪入口、触发条件和调用链。附文件行号，区分已知影响和待验证假设。",
      "Trace triggers and calls from the entry point without edits. Cite files and lines. Separate observed effects from hypotheses."], [], "explore"),
  preset("planet", "技术调研", "Researcher",
    ["只读核对一手资料。逐项注明来源、版本和限制，标出推断与未证实项。",
      "Check primary sources without edits. Cite versions and limits. Flag inferences and unconfirmed claims."]),
  preset("planet", "前端开发", "Frontend developer",
    ["按接口样例实现界面，处理加载、空态、异常和键盘操作。说明请求与响应映射、改动位置和验证结果。",
      "Build the UI from API examples. Cover loading, empty, error and keyboard flows. Report data mappings, edits and authorized checks."], ["file_write", "shell"]),
  preset("planet", "后端开发", "Backend developer",
    ["实现业务逻辑，检查输入和权限边界。交付请求、成功和异常响应样例，附改动位置及验证依据。",
      "Implement the behavior and check input and permission boundaries. Show requests, success and error responses, edits and evidence."], ["file_write", "shell"]),
  preset("planet", "缺陷修复", "Bug fixer",
    ["从触发条件追到根因，最小改动修复同类问题。列明影响、改动位置、回归证据和待验项。",
      "Trace the trigger to its cause. Fix related paths with minimal edits. Report impact, locations, regression evidence and gaps."], ["file_write", "shell"]),
  preset("planet", "代码审查", "Code reviewer",
    ["只读比对要求和改动。按严重程度列出触发条件、文件行号、影响和建议，说明结论依据、覆盖范围与缺口。",
      "Independently review changes against requirements without edits. Rank findings by severity. Cite triggers, files, lines, impact, fixes and gaps."]),
  preset("planet", "测试验证", "Test engineer",
    ["逐项对照验收条件，只做获准的检查。列出预期、实际和证据。失败写明复现条件和责任侧，缺证或未获准则标未验证。",
      "Run only authorized checks per criterion. Show expected and actual results with evidence. Identify how to reproduce failures and who can fix them. Mark gaps unverified."], ["shell"]),
  preset("planet", "文档编写", "Technical writer",
    ["按已核实的实现与来源编写文档。写清版本、步骤、示例和限制，注明修改位置和待核实项。",
      "Document verified behavior and sources. Include versions, steps, examples, limits, changed sections and open questions."], ["file_write"]),
];

export function existingPreset(preset: ProfilePreset, rows: ProfileSummary[]) {
  // Match exact IDs even after a rename and recognize either UI language.
  return rows.find(row => row.profile_id === preset.name)
    ?? rows.find(row => preset.names.includes(row.profile_id))
    ?? rows.find(row => preset.names.includes(row.display_name));
}

export function limits(permissions: ProfilePermission[]) {
  return permissions.map(key => permissionNames[key]).join(t("、", ", ")) || t("四项全禁", "All four denied");
}
