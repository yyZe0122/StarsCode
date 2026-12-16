import { t } from "./i18n";
import type { CoreId, RequestId, Sequence } from "./types";
import type { ProfileKind, ProfileModality, ProfileMode, ProfileRef, ProfileWorktree } from "./profile-types";
import type { WorkflowId, WorkflowLimits, WorkflowPort, WorkflowTrigger } from "./workflow-types";

export type WorkflowKey = "graph" | "state" | "pending" | `node/${WorkflowId}` | `edge/${WorkflowId}`;

interface WorkflowTarget {
  workspace: string;
  tree_id: CoreId;
}

export type WorkflowViewParams = WorkflowTarget & (
  | { head_seq?: never; after_key?: never }
  | { head_seq: Sequence; after_key: WorkflowKey }
);

export interface WorkflowSubscribeParams extends WorkflowTarget {
  after_state_seq: Sequence;
}

export interface ExecutionProfile {
  ref: ProfileRef;
  kind: ProfileKind;
  role: string;
  mode: ProfileMode;
  permission_ceiling: number;
  worktree: ProfileWorktree;
  default_slot: boolean;
}

export type ExecutionNode = { node_id: WorkflowId } & (
  | { kind: "star"; profile_ref: ProfileRef; model?: string; outputs?: WorkflowPort[]; inputs?: never;
      required?: never; max_retries?: never }
  | { kind: "planet"; profile_ref: ProfileRef; model?: string; inputs?: WorkflowPort[]; outputs?: WorkflowPort[];
      required: boolean; max_retries: number }
  | { kind: "human_gate"; required: boolean; inputs?: WorkflowPort[]; outputs?: never;
      profile_ref?: never; model?: never; max_retries?: never }
);

export type ExecutionEdge = { edge_id: WorkflowId; from: WorkflowId; to: WorkflowId } & (
  | { kind: "delegate" | "precedes"; output_port?: never; input_port?: never; on?: never; max_reworks?: never }
  | { kind: "artifact"; output_port: WorkflowId; input_port: WorkflowId; on?: never; max_reworks?: never }
  | { kind: "rework"; on: WorkflowTrigger; max_reworks: number; output_port?: never; input_port?: never }
);

export interface ExecutionGraph {
  nodes: ExecutionNode[];
  profiles: ExecutionProfile[];
  edges: ExecutionEdge[];
  terminal_ids: WorkflowId[];
  limits: WorkflowLimits;
}

export interface WorkflowRunState {
  run_id?: CoreId;
  in_flight?: WorkflowId;
  total_attempts: number;
  remaining_attempts: number;
  can_seed: boolean;
  can_complete: boolean;
  complete_requested: boolean;
  completed: boolean;
  terminated: boolean;
}

interface ArtifactVersion {
  type_id: WorkflowId;
  modality: ProfileModality;
  sha256: string;
  bytes: number;
}

export interface WorkflowInput extends ArtifactVersion {
  node_id: WorkflowId;
  attempt_no: number;
  output_port: WorkflowId;
  input_port: WorkflowId;
}

export interface WorkflowOutput extends ArtifactVersion {
  port_id: WorkflowId;
}

export type WorkflowReview = "approved" | "changes_requested";
export type WorkflowStatus = "pending" | "running" | "waiting" | "completed" | "failed"
  | "cancelled" | "invalidated" | WorkflowReview;

export interface WorkflowNodeState {
  node_id: WorkflowId;
  status: WorkflowStatus;
  valid: boolean;
  run_id?: CoreId;
  task_id?: CoreId;
  admission_seq?: Sequence;
  attempt_no: number;
  retries: number;
  remaining_retries: number;
  ready: boolean;
  unmet: boolean;
  cancel_requested: boolean;
  interaction_id?: Sequence;
  review?: WorkflowReview;
  review_seq?: Sequence;
  inputs?: WorkflowInput[];
  outputs?: WorkflowOutput[];
  // The original seed survives subsequent star attempts.
  output_attempt_no?: number;
}

export interface WorkflowEdgeState {
  edge_id: WorkflowId;
  traversed: boolean;
  reworks: number;
  remaining_reworks: number;
  review_seq?: Sequence;
}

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

export type WorkflowDecisionReason = keyof typeof workflowResumeRejections | "total_attempts_exhausted" | "node_retries_exhausted"
  | "reworks_exhausted" | "no_legal_next" | "no_progress" | "run_cancelled";
export type WorkflowDecisionAction = "continue" | "redirect" | "amend" | "terminate";

export type WorkflowPending = {
  pending_id: CoreId;
  run_id: CoreId;
  node_id?: WorkflowId;
  edge_id?: WorkflowId;
  attempt_no?: number;
  review_seq?: Sequence;
} & (
  | { kind: "needs_decision"; reason: WorkflowDecisionReason; actions: WorkflowDecisionAction[] }
  | { kind: "lost_run"; reason?: "" | "lost_run" | "run_unresolved"; actions: ["resolve_run"] }
);

export type WorkflowItem = { deleted?: never } & (
  | { key: "graph"; graph: ExecutionGraph }
  | { key: "state"; state: WorkflowRunState }
  | { key: "pending"; pending: WorkflowPending }
  | { key: `node/${WorkflowId}`; node: WorkflowNodeState }
  | { key: `edge/${WorkflowId}`; edge: WorkflowEdgeState }
);

export type WorkflowChange = WorkflowItem | { key: Exclude<WorkflowKey, "graph" | "state">; deleted: true };

export interface WorkflowPage {
  tree_id: CoreId;
  head_seq: Sequence;
  state_seq: Sequence;
  items: WorkflowItem[];
  next_after_key?: WorkflowKey;
}

export interface WorkflowSubscription {
  subscription_id: RequestId;
  tree_id: CoreId;
  after_state_seq: Sequence;
}

export interface WorkflowDelta {
  tree_id: CoreId;
  prev_state_seq: Sequence;
  state_seq: Sequence;
  changes: WorkflowChange[];
}

export const workflowViewErrorCodes = [
  "invalid_workspace", "not_found", "cursor_ahead", "cursor_expired", "invalid_cursor", "storage_error",
  "core_closing", "instance_changed", "receipt_too_large", "invalid_result", "protocol_error",
  "unsupported_command", "request_id_conflict", "idempotency_full", "command_failed", "invalid_argument",
  "not_connected", "closed", "subscription_closed", "transport_error", "slow_consumer", "random_failed",
] as const;

export interface WorkflowViewError {
  code: typeof workflowViewErrorCodes[number];
  request_id?: RequestId;
}

// Each new physical boundary echoes the requested cursor, even during replay.
export type WorkflowFrame =
  | ({ kind: "boundary" } & WorkflowSubscription)
  | ({ kind: "workflow_delta"; subscription_id: RequestId } & WorkflowDelta)
  | { kind: "ended"; subscription_id: RequestId; error: WorkflowViewError | null; reconnect_available: boolean };
