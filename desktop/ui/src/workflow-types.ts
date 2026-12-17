import { t } from "./i18n";
import type { Failure, PromptParams } from "./types";
import type {
  ProfileBlockedReason, ProfileId, ProfileKind, ProfileModality, ProfileRef, ProfileRevision, ProfileScope, ProfileState,
  ProfilesListParams, WorkflowPresetKey,
} from "./profile-types";

export type WorkflowId = ProfileId;
export type WorkflowRevision = ProfileRevision;
export type WorkflowState = ProfileState;

export interface WorkflowRef {
  scope: ProfileScope;
  workflow_id: WorkflowId;
  revision: WorkflowRevision;
}

export type WorkflowsListParams = ProfilesListParams;

export interface WorkflowSummary extends WorkflowRef {
  display_name: string;
  state: WorkflowState;
  shadows?: ProfileScope[];
  shadowed_by?: ProfileScope;
  diagnostic?: WorkflowDiagnostic;
}

export type WorkflowsListResult = { workflows: WorkflowSummary[] } & (
  | { truncated: true; next_after_id: WorkflowId }
  | { truncated: false; next_after_id?: never }
);

// Omitting scope selects the workspace's effective workflow.
type WorkflowReadTarget =
  | { workspace: string; scope?: ProfileScope }
  | { workspace?: never; scope: "global" };

export type WorkflowGetParams = WorkflowReadTarget & { workflow_id: WorkflowId };

export interface WorkflowGetResult {
  scope: ProfileScope;
  revision: WorkflowRevision;
  workflow: WorkflowV1;
  diagnostic?: WorkflowDiagnostic;
}

type WorkflowWriteTarget = WorkflowReadTarget & {
  scope: ProfileScope;
  workflow_id: WorkflowId;
};

export type WorkflowSaveParams = WorkflowWriteTarget & {
  expected_revision: WorkflowRevision | "absent";
  workflow: WorkflowV1;
};

export type WorkflowArchiveParams = WorkflowWriteTarget & {
  expected_revision: WorkflowRevision;
  workflow?: never;
};

export type WorkflowDeleteParams = WorkflowArchiveParams;

export type WorkflowSaveReceipt = WorkflowRef & { state: WorkflowState };
export type WorkflowArchiveReceipt = WorkflowRef & { state: "archived" };
export type WorkflowDeleteReceipt = {
  scope: ProfileScope;
  workflow_id: WorkflowId;
  revision: "absent";
  state?: never;
};

export type WorkflowWriteReceipt = WorkflowSaveReceipt | WorkflowDeleteReceipt;

export interface WorkflowPreflightParams extends PromptParams {
  workspace: string;
  workflow_ref: WorkflowRef;
  main_model?: string;
}

export interface WorkflowStartParams extends WorkflowPreflightParams {
  input: string;
}

type WorkflowBlockedReason = ProfileBlockedReason | "profile_conflict" | "star_task_missing" | "task_disabled"
  | "host_tasks_unsupported" | "parent_delegation_blocked";

export type WorkflowNodePreflight = { node_id: WorkflowId; failure?: Failure } & (
  | { state: "allowed"; reason: "supported"; driver: string }
  | { state: "conditional"; reason: "human_approval_required"; driver?: never }
  | { state: "conditional"; reason: "parent_call_required" | "worktree_check_required" | "parent_permission_narrowed"; driver?: string }
  | { state: "blocked"; reason: WorkflowBlockedReason; driver?: string }
);

export interface WorkflowPreflightResult {
  workflow_ref: WorkflowRef;
  basis: "running" | "prospective";
  nodes: WorkflowNodePreflight[];
}

// The bridge and the report use the same closed set of rejection reasons.
export const workflowBlockedReasons: Record<WorkflowBlockedReason, string> = {
  profile_conflict: t("模板版本已失效或被遮蔽", "Template version is invalid or overridden"),
  star_task_missing: t("恒星缺少 Task（派发任务）权限", "The star lacks Task permission (Delegate tasks)"),
  task_disabled: t("全局任务委派已关闭，请检查 chat.task.enabled", "Delegation is disabled globally. Check chat.task.enabled"),
  host_tasks_unsupported: t("恒星后端不支持宿主委派，请改选支持委派的模型", "The star driver cannot host tasks. Choose a model that supports delegation"),
  parent_delegation_blocked: t("恒星无法委派，行星因此被阻断。请先处理恒星的预检项", "The star cannot delegate to this planet. Resolve the star's preflight issue first"),
  invalid_selection: t("模板或模型选择无效", "Invalid template or model selection"),
  unknown_driver: t("后端未注册", "Driver not registered"),
  unknown_provider: t("未找到提供方实例", "Provider instance not found"),
  unknown_model: t("未配置模型", "Model not configured"),
  unknown_role: t("未声明任务职责", "Task role not declared"),
  model_unavailable: t("模型不可用", "Model unavailable"),
  profile_candidates_exhausted: t("模板的首选和备用模型都不可用，请核对模型、连接和凭据",
    "The preferred model and all fallbacks are unavailable. Check models, connections and credentials"),
  binding_mismatch: t("绑定不匹配", "Binding mismatch"),
  permission_escalation: t("权限超出上限", "Permission limit exceeded"),
  strict_plan_unsupported: t("后端不支持强制只读", "The driver cannot enforce read-only mode"),
  permission_unsupported: t("后端不支持所需权限", "The driver does not support the required permissions"),
  approval_unavailable: t("审批通道不可用", "Approval channel unavailable"),
  resume_unsupported: t("不支持续轮", "Further turns are unsupported"),
  modality_unsupported: t("不支持所需模态或媒体端口数量", "Unsupported modality or number of media ports"),
  task_parent_mismatch: t("父调用不匹配", "Parent call mismatch"),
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

export function validWorkflowPreflightNode(node: WorkflowNodePreflight) {
  if (Object.keys(node).some(k => !["node_id", "driver", "state", "reason", "failure"].includes(k))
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

export interface WorkflowV1 {
  schema_version: 1;
  workflow_id: WorkflowId;
  display_name: string;
  state: WorkflowState;
  nodes: WorkflowNode[];
  edges: WorkflowEdge[];
  terminal_ids: WorkflowId[];
  limits: WorkflowLimits;
  workflow_preset?: WorkflowPresetKey;
}

export type WorkflowNodeKind = ProfileKind | "human_gate";
export type WorkflowEdgeKind = "delegate" | "precedes" | "artifact" | "rework";
export type WorkflowTrigger = "changes_requested";

// Physical reads preserve invalid combinations and duplicate IDs for repair.
// Core supplies required on non-stars and max_retries on planets when omitted.
export interface WorkflowNode {
  node_id: WorkflowId;
  kind: WorkflowNodeKind;
  profile_ref?: ProfileRef;
  model?: string;
  required?: boolean;
  max_retries?: number;
  inputs?: WorkflowPort[];
  outputs?: WorkflowPort[];
  layout?: WorkflowLayout;
}

// The key can contain more slashes. Match workflow.ValidModel, including
// Go's whitespace rules and the restrictions on shareable declarations.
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

export interface WorkflowPort {
  port_id: WorkflowId;
  type_id: WorkflowId;
  modality: ProfileModality;
}

export interface WorkflowLayout {
  x: number;
  y: number;
}

export interface WorkflowEdge {
  edge_id: WorkflowId;
  kind: WorkflowEdgeKind;
  from: WorkflowId;
  to: WorkflowId;
  output_port?: WorkflowId;
  input_port?: WorkflowId;
  on?: WorkflowTrigger;
  max_reworks?: number;
}

export interface WorkflowLimits {
  default_node_retries: number;
  max_reworks_per_edge: number;
  max_total_attempts: number;
}

export const workflowDiagnosticFields = [
  "workflow", "object", "schema_version", "workflow_id", "display_name", "state", "nodes", "edges",
  "terminal_ids", "limits", "default_node_retries", "max_reworks_per_edge", "max_total_attempts",
  "node_id", "kind", "profile_ref", "model", "required", "max_retries", "inputs", "outputs", "layout", "x", "y",
  "star", "human_gate", "ports", "port_id", "type_id", "modality", "edge_id", "from", "to", "endpoints",
  "output_port", "input_port", "on", "max_reworks", "delegate", "rework",
] as const;

export const workflowDiagnosticReasons = [
  "profile_conflict", "expected an active profile of the same kind", "profile does not accept this modality",
  "profile does not produce this modality", "budget out of range", "duplicate node",
  "only stars and planets require a profile", "multiple stars", "cannot declare required, retries or inputs",
  "cannot declare retries or outputs", "duplicate port", "expected one star and at least one planet",
  "duplicate edge", "missing or forbidden endpoint", "only artifact edges connect ports",
  "only rework edges have a trigger or budget", "expected one delegation from the star per planet",
  "expected matching output and unconnected input", "invalid endpoints or trigger", "duplicate rework",
  "missing delegation", "missing producer", "missing terminal", "expected a distinct non-star sink",
  "cycle outside rework edges", "expected a strict predecessor", "unreachable from star", "no path to a terminal",
  "cannot cover the required stages", "project changes the host graph", "project raises a budget",
  "project changes a node or raises retries", "project changes an edge or raises reworks",
  "expected one UTF-8 object within 128 KiB", "invalid Unicode escape", "expected an object",
  "expected a field name", "unknown or repeated field", "expected a non-empty value", "invalid value",
  "missing field", "only a rework edge has a budget", "normalized JSON exceeds 128 KiB", "expected version 1",
  "invalid identifier", "invalid name", "invalid state", "expected at most 64 nodes", "expected at most 256 edges",
  "invalid node kind", "invalid reference", "coordinate out of range", "invalid port declaration",
  "invalid edge kind", "invalid trigger",
] as const;

export type WorkflowDiagnosticField = typeof workflowDiagnosticFields[number];
export type WorkflowDiagnosticReason = typeof workflowDiagnosticReasons[number];

export type WorkflowDiagnostic = {
  field: WorkflowDiagnosticField;
  reason: WorkflowDiagnosticReason;
} & (
  | { node_id?: WorkflowId; edge_id?: never }
  | { node_id?: never; edge_id: WorkflowId }
);

export const workflowErrorCodes = [
  "invalid_workspace", "not_found", "storage_error", "core_closing", "workflow_invalid", "workflow_conflict",
  "workflow_unsafe", "workflow_io_error", "protocol_error", "unsupported_command", "instance_changed",
  "request_id_conflict", "idempotency_full", "receipt_too_large", "invalid_result", "run_unresolved",
  "invalid_argument", "not_connected", "closed", "transport_error", "slow_consumer", "random_failed", "command_failed",
] as const;
