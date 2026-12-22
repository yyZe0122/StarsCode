import type { WorkflowBlockedReason, WorkflowNode, WorkflowNodePreflight } from "./types";
export type { WorkflowId, WorkflowRevision, WorkflowState, WorkflowRef, WorkflowsListParams, WorkflowSummary, WorkflowsListResult, WorkflowGetParams, WorkflowGetResult, WorkflowSaveParams, WorkflowArchiveParams, WorkflowDeleteParams, WorkflowSaveReceipt, WorkflowArchiveReceipt, WorkflowDeleteReceipt, WorkflowWriteReceipt, WorkflowPreflightParams, WorkflowStart as WorkflowStartParams, WorkflowNodePreflight, WorkflowPreflightResult, WorkflowV1, WorkflowNodeKind, WorkflowEdgeKind, WorkflowTrigger, WorkflowNode, WorkflowPort, WorkflowLayout, WorkflowEdge, WorkflowLimits, WorkflowDiagnosticField, WorkflowDiagnosticReason, WorkflowDiagnostic } from "./types";
export { workflowDiagnosticFields, workflowDiagnosticReasons, workflowErrorCodes } from "./types";

import { t } from "./i18n";
import { validModelBudget } from "./model-budget";

export const workflowBlockedReasons: Record<WorkflowBlockedReason, string> = {
  profile_conflict: t("模板版本已失效或被遮蔽", "Template version is invalid or overridden"),
  star_task_missing: t("恒星缺少 Task（分派子任务）权限", "The star lacks Task permission (Delegate subtasks)"),
  task_disabled: t("已全局关闭分派子任务，请检查 chat.task.enabled", "Delegation is disabled globally. Check chat.task.enabled"),
  host_tasks_unsupported: t("恒星后端不支持分派子任务，请改选支持此操作的模型", "The star driver cannot host tasks. Choose a model that supports delegation"),
  parent_delegation_blocked: t("恒星无法分派子任务，行星因此被阻断。请先处理恒星的预检项", "The star cannot delegate to this planet. Resolve the star's preflight issue first"),
  invalid_selection: t("模板或模型选择无效", "Invalid template or model selection"),
  unknown_driver: t("后端未注册", "Driver not registered"),
  unknown_provider: t("未找到提供方实例", "Provider instance not found"),
  unknown_model: t("未配置模型", "Model not configured"),
  unknown_role: t("未声明任务职责", "Task role not declared"),
  model_unavailable: t("模型不可用", "Model unavailable"),
  profile_candidates_exhausted: t("角色候选已耗尽，请核对首选和备用模型、连接和凭据",
    "Role candidates exhausted. Check preferred and fallback models, connections and credentials"),
  binding_mismatch: t("绑定不匹配", "Binding mismatch"),
  permission_escalation: t("权限超出上限", "Permission limit exceeded"),
  strict_plan_unsupported: t("后端不支持强制只读", "The driver cannot enforce read-only mode"),
  permission_unsupported: t("后端不支持所需权限", "The driver does not support the required permissions"),
  official_permission_unavailable: t("官方后端无法落实权限策略", "The official driver cannot enforce the permission policy"),
  approval_unavailable: t("审批通道不可用", "Approval channel unavailable"),
  resume_unsupported: t("不支持续轮", "Further turns are unsupported"),
  modality_unsupported: t("不支持所需模态或媒体端口数量", "Unsupported modality or number of media ports"),
  task_parent_mismatch: t("父任务执行记录不匹配", "Parent execution mismatch"),
  tree_depth_limit: t("达到任务深度上限", "Task depth limit reached"),
  tree_node_limit: t("达到任务节点上限", "Task node limit reached"),
  task_budget_exceeded: t("超出任务预算", "Task budget exceeded"),
  rules_error: t("运行规则不可用", "Runtime rules unavailable"),
  worktree_requires_persistent_host: t("独立检出需要持久 Core", "Isolated worktrees require a persistent Core"),
  worktree_nested_forbidden: t("独立检出不可嵌套", "Isolated worktrees cannot be nested"),
  worktree_binding_mismatch: t("工作目录绑定不匹配", "Working directory binding mismatch"),
  worktree_unresolved: t("工作目录待核实", "Working directory needs verification"),
  worktree_invalid_root: t("工作目录根路径无效", "Invalid working directory root"),
  worktree_invalid_repository: t("工作目录仓库无效", "Invalid repository in the working directory"),
  worktree_invalid_base: t("检出基准无效", "Invalid checkout base"),
  worktree_checkout_failed: t("检出失败", "Checkout failed"),
  worktree_unavailable: t("工作目录不可用", "Working directory unavailable"),
  step_limit_unsupported: t("不支持指定步数上限", "The specified step limit is unsupported"),
  config_error: t("无法加载配置", "Cannot load configuration"),
  config_invalid: t("配置无效", "Invalid configuration"),
  config_unsafe: t("配置不符合安全要求", "Unsafe configuration"),
  config_io_error: t("无法读取配置", "Cannot read configuration"),
  credential_unavailable: t("凭据不可用", "Credentials unavailable"),
};

export function validWorkflowPreflightNode(node: WorkflowNodePreflight, includeBudget = false) {
  if (Object.keys(node).some(k => !["node_id", "driver", "state", "reason", "failure", "budget"].includes(k))
      || "budget" in node && (!includeBudget || node.driver !== "native" || node.state === "blocked" || !validModelBudget(node.budget))
      || "failure" in node && node.state !== "blocked"
      || "driver" in node && (typeof node.driver !== "string" || !/^[a-z][a-z0-9_.-]*$/.test(node.driver))) return false;
  switch (node.state) {
    case "allowed": return node.reason === "supported" && !!node.driver;
    case "conditional": return node.reason === "human_approval_required" && !("driver" in node)
      || node.reason === "parent_call_required" || node.reason === "worktree_check_required" || node.reason === "parent_permission_narrowed";
    case "blocked": return typeof node.reason === "string" && Object.hasOwn(workflowBlockedReasons, node.reason);
    default: return false;
  }
}

export function validWorkflowModel(value: unknown): value is string {
  if (typeof value !== "string" || /[\p{Cc}\p{Cs}\\{}]|:\//u.test(value) || value.split("/").includes("..")) return false;
  const slash = value.indexOf("/");
  return slash > 0 && value[slash + 1] !== "/"
    && [value.slice(0, slash), value.slice(slash + 1)].every(part => part && !/^\p{White_Space}|\p{White_Space}$/u.test(part));
}

export function validNodeModel(node: WorkflowNode) {
  if (!node || typeof node !== "object" || Array.isArray(node)) return false;
  return !("model" in node) || (node.kind === "star" || node.kind === "planet") && validWorkflowModel(node.model);
}
