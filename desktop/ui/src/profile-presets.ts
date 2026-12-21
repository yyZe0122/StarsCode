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

export type ProfilePreset = ReturnType<typeof preset>;

// These are starting points for new drafts only. Never merge them into a file.
export const presets = [
  preset("star", "主代理", "Lead agent",
    ["明确目标，按需分派任务，核对结果后交付。", "Clarify the goal, delegate as needed and verify the results before delivery."], ["task", "file_write", "shell"]),
  preset("star", "需求规划", "Requirements planner",
    ["理清需求和约束，列出可验收的步骤。", "Clarify requirements and constraints, then list verifiable steps."]),
  preset("star", "架构设计", "Architect",
    ["梳理模块边界，比较方案并说明取舍。", "Map module boundaries, compare designs and explain the trade-offs."]),
  preset("star", "交付协调", "Delivery coordinator",
    ["按依赖派发任务，核对产物后交付。失败时先查原因，在剩余额度内有针对性地重试。遇到阻塞时说明原因并结束本轮，等待人工决策。",
      "Delegate in dependency order and verify outputs before delivery. Diagnose failures before retrying within the remaining budget. If blocked, explain why and end the turn to await a human decision."], ["task", "file_write", "shell"]),
  preset("planet", "代码探索", "Code explorer",
    ["追踪调用链，给出明确结论，逐项附文件路径、行号和证据，标明未核实之处。",
      "Trace the call chain and state a clear conclusion. Cite file paths, line numbers and evidence for each finding. Flag anything unverified."], [], "explore"),
  preset("planet", "技术调研", "Researcher",
    ["查阅一手资料，附上链接和不确定项。", "Consult primary sources, link to them and flag uncertainties."]),
  preset("planet", "前端开发", "Frontend developer",
    ["按需求实现界面，兼顾键盘与窄屏操作。", "Build the requested UI with keyboard and narrow-screen support."], ["file_write", "shell"]),
  preset("planet", "后端开发", "Backend developer",
    ["实现业务逻辑，核对输入、权限与错误处理。", "Implement the business logic and check inputs, permissions and error handling."], ["file_write", "shell"]),
  preset("planet", "缺陷修复", "Bug fixer",
    ["定位根因，用最小改动修复同类问题。", "Find the root cause and fix the class of bugs with a minimal change."], ["file_write", "shell"]),
  preset("planet", "代码审查", "Code reviewer",
    ["明确给出通过或要求修改的结论。按风险列出问题，附文件路径、行号和影响。无问题时说明已核查的范围。",
      "Give a clear verdict to approve or request changes. Rank findings by risk with file paths, line numbers and impact. If none are found, state what you checked."]),
  preset("planet", "测试验证", "Test engineer",
    ["按授权执行验证，报告通过项和失败证据。", "Run authorized checks and report passes and evidence of failures."], ["shell"]),
  preset("planet", "文档编写", "Technical writer",
    ["按当前行为写清使用步骤和限制。", "Document how to use the current features and explain their limits."], ["file_write"]),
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
