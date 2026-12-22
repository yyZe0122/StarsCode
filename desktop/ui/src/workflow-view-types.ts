export type { WorkflowKey, WorkflowViewParams, WorkflowSubscribeParams, ExecutionProfile, ExecutionNode, ExecutionEdge, ExecutionGraph, WorkflowRunState, WorkflowInput, WorkflowOutput, WorkflowReview, WorkflowStatus, WorkflowNodeState, WorkflowEdgeState, WorkflowDecisionReason, WorkflowDecisionAction, WorkflowPending, WorkflowItem, WorkflowChange, WorkflowPage, WorkflowSubscription, WorkflowDelta, WorkflowViewError, WorkflowFrame } from "./types";
export { workflowViewErrorCodes } from "./types";

import { t } from "./i18n";
import type { WorkflowDecisionReason } from "./types";

export const workflowResumeRejections = {
  runtime_directory_error: t("无法使用本机 Codex 运行目录，请检查目录和访问权限",
    "Cannot use the local Codex runtime directories. Check their location and permissions"),
  official_permission_unavailable: t("官方程序未确认所选权限，请核对连接的权限模式和官方策略",
    "The official agent did not confirm the requested permissions. Check the connection’s permission mode and the official policy"),
  session_connection_changed: t("原连接已删除，或服务地址、实际模型、认证范围已变化",
    "The original connection was removed, or the endpoint, actual model or authentication scope changed"),
  config_error: t("配置检查未通过，请核对连接、密钥和已启用的功能",
    "Configuration check failed. Check the connection, keys and enabled features"),
  credential_unavailable: t("原连接的凭据不可用", "Credentials for the original connection are unavailable"),
  model_unavailable: t("原模型不可用，请核对模型和凭据", "The original model is unavailable. Check the model and credentials"),
  unknown_provider: t("未找到原连接", "Original connection not found"),
  unknown_model: t("未找到原模型", "Original model not found"),
  unknown_role: t("未找到原任务职责", "Original task role not found"),
  permission_unsupported: t("当前权限设置无法满足群星系统要求", "Current permissions do not meet the workflow requirements"),
  step_limit_unsupported: t("后端不支持当前步数上限", "The driver does not support the current step limit"),
};

export const workflowDecisionReasons: Record<WorkflowDecisionReason, string> = {
  ...workflowResumeRejections,
  total_attempts_exhausted: t("总尝试次数已用完", "No attempts left"), node_retries_exhausted: t("节点重试次数已用完", "No node retries left"),
  reworks_exhausted: t("返工次数已用完", "Rework limit reached"), no_legal_next: t("没有可执行的下一步", "No valid next step"),
  no_progress: t("本轮未取得进展", "No progress this turn"), run_cancelled: t("本轮已取消", "Turn canceled"),
  supervisor_request: t("恒星请求人工决定", "The star requests a decision"),
  write_unconfirmed: t("写入结果待核对", "Write outcome unconfirmed"),
};
