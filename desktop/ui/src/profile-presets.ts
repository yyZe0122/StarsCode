import { t } from "./i18n";
import type { ProfileKind, ProfilePermission, ProfileSummary } from "./types";

export const kindNames = { star: t("恒星", "Star"), planet: t("行星", "Planet") };
export const permissionNames = {
  file_write: t("写文件", "Write files"), shell: "Shell", mcp: "MCP", task: t("派发任务", "Delegate tasks"),
};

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
    ["按依赖安排工作，跟进阻塞，汇总交付结果。", "Sequence work by dependency, track blockers and summarize the results."], ["task", "file_write", "shell"]),
  preset("planet", "代码探索", "Code explorer",
    ["追踪调用链，列出关键文件和证据。", "Trace the call chain and identify key files and supporting evidence."], [], "explore"),
  preset("planet", "技术调研", "Researcher",
    ["查阅一手资料，附上链接和不确定项。", "Consult primary sources, link to them and flag uncertainties."]),
  preset("planet", "前端开发", "Frontend developer",
    ["按需求实现界面，兼顾键盘与窄屏操作。", "Build the requested UI with keyboard and narrow-screen support."], ["file_write"]),
  preset("planet", "后端开发", "Backend developer",
    ["实现业务逻辑，核对输入、权限与错误处理。", "Implement the business logic and check inputs, permissions and error handling."], ["file_write"]),
  preset("planet", "缺陷修复", "Bug fixer",
    ["定位根因，用最小改动修复同类问题。", "Find the root cause and fix the class of bugs with a minimal change."], ["file_write"]),
  preset("planet", "代码审查", "Code reviewer",
    ["按风险列出问题，附文件位置。", "List findings by risk and include file locations."]),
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
