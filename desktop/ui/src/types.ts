import type { CatalogBindings, ProviderMetadata } from "./config-types";
import type { ProfileId, ProfileKind, ProfileRef, ProfileScope } from "./profile-types";
import type { WorkflowDiagnostic, WorkflowRef, WorkflowStartParams as WorkflowStart } from "./workflow-types";
import type { WorkflowNodeState, WorkflowPending, WorkflowRunState } from "./workflow-view-types";

export type * from "./config-types";
export type * from "./diagnostics-types";
export type * from "./inspection-types";
export type * from "./usage-wire";
export type * from "./profile-types";
export type * from "./workflow-types";
export type * from "./workflow-view-types";
export type * from "./workflow-control-types";

export type CoreId = string;
export type WorkspaceKey = string;
export type RequestId = string;
// Tree sequences are canonical decimal strings, including values above Number.MAX_SAFE_INTEGER.
export type Sequence = string;

export interface PromptParams {
  prompt_language?: "zh" | "en";
}

export function validPromptLanguage(params: object) {
  return !("prompt_language" in params) || params.prompt_language === "zh" || params.prompt_language === "en";
}

export type FailureCategory =
  | "config" | "executable" | "version" | "runtime_directory"
  | "network" | "proxy" | "authentication" | "permission"
  | "rate_limit" | "quota" | "upstream" | "invalid_request"
  | "driver" | "unclassified";

export interface Failure {
  category: FailureCategory;
  code: string;
  source: string;
  stage: string;
  retryable: boolean;
  file?: string;
  offset?: number;
  http_status?: number;
  rpc_code?: number;
  exit_code?: number;
  retry_after_seconds?: number;
}

export interface BridgeError {
  code: string;
  failure?: Failure;
  request_id?: RequestId;
  detail?: string;
  supported_major?: number;
  diagnostic?: WorkflowDiagnostic;
}

export type Capability =
  | "agent_profiles_manage"
  | "agent_profiles_read"
  | "agent_profiles_use"
  | "profile_model_candidates"
  | "config_catalog"
  | "config_manage"
  | "model_rules"
  | "human_interactions"
  | "latest_root"
  | "list_roots"
  | "list_workflow_runs"
  | "media_attachments"
  | "media_image_chunked"
  | "media_export"
  | "media_output"
  | "media_read"
  | "media_video_input"
  | "model_metadata_refresh"
  | "official_cli_check"
  | "official_account_read"
  | "official_cli_update_preview"
  | "official_cli_update_apply"
  | "acp_local_command"
  | "acp_inspect"
  | "official_local_auth"
  | "official_models_discover"
  | "model_fallback_notice"
  | "official_setup_check"
  | "preset_models_discover"
  | "profile_usage"
  | "model_usage"
  | "official_quota_read"
  | "provider_models_discover"
  | "provider_probe"
  | "root_history"
  | "root_view"
  | "session_agent_status"
  | "session_manage"
  | "shared_context"
  | "task_cancel"
  | "task_history"
  | "tree"
  | "turn_handoff"
  | "turn_effort"
  | "turn_selection"
  | "turn_steering"
  | "workflow_model_selection"
  | "workflows_control"
  | "workflows_manage"
  | "workflows_read"
  | "workflows_run"
  | "workflows_use"
  | "workflows_view"
  | "workspace_diff"
  | "workspace_git_summary"
  | "workspace_index";

export interface Negotiated {
  major: number;
  minor: number;
  instance_id: CoreId;
  capabilities: Capability[];
}

export type ConnectionState =
  | { status: "disconnected"; error: BridgeError | null }
  | { status: "connecting" }
  | { status: "connected"; negotiated: Negotiated }
  | { status: "closed" };

export interface ListRootsParams {
  workspace: string;
}

export interface RootSummary {
  root_id: CoreId;
  updated_at: string;
}

export interface ListRootsResult {
  roots: RootSummary[];
  truncated: boolean;
  partial: boolean;
}

export interface ListWorkspacesParams {
  after_key?: WorkspaceKey;
  limit?: number;
}

export interface WorkspaceSummary {
  workspace_key: WorkspaceKey;
  workspace: string;
  updated_at: string;
  tree_count: number;
}

export type ListWorkspacesResult = {
  workspaces: WorkspaceSummary[];
  partial: boolean;
} & (
  | { truncated: true; next_after_key: WorkspaceKey }
  | { truncated: false; next_after_key?: never }
);

export interface ListSessionsParams {
  workspace: string;
  after_id?: CoreId;
  limit?: number;
}

export type ProfileUsageParams = Omit<ListSessionsParams, "workspace">;
export type ListWorkflowRunsParams = ListSessionsParams;

export interface ProfileUsage {
  kind: ProfileKind;
  scope: ProfileScope;
  profile_id: ProfileId;
  workspace_key?: WorkspaceKey;
  calls: string;
  reported_calls: string;
  total_tokens?: string;
}

export interface WorkflowRun {
  tree_id: CoreId;
  head_seq: Sequence;
  state_seq: Sequence;
  updated_at: string;
  workflow_ref: WorkflowRef;
  last_run_id: CoreId;
  state: WorkflowRunState;
  interaction_pending: boolean;
  pending?: WorkflowPending;
  current?: Pick<WorkflowNodeState, "node_id" | "status" | "attempt_no" | "task_id" | "run_id" | "admission_seq">;
}

// Cursors advance by tree, even when none of the scanned trees contributed a row.
export interface UsagePage {
  usage: ProfileUsage[];
  partial: boolean;
  next_after_id?: CoreId;
}

export interface WorkflowRunsPage {
  runs: WorkflowRun[];
  partial: boolean;
  next_after_id?: CoreId;
}

export interface WorkspaceDiffParams {
  workspace: string;
  entry_id?: string;
}

export type DiffEntry = { path: string } & (
  | { status: "A" | "M" | "D"; entry_id?: string }
  | { status: "T" | "U"; entry_id?: never }
);

export type DiffPreview = { entry_id: string } & (
  | { kind: "text"; text: string }
  | { kind: "binary" | "too_large" | "metadata"; text?: never }
);

export interface WorkspaceDiffPage {
  staged: DiffEntry[];
  unstaged: DiffEntry[];
  untracked: string[];
  truncated: boolean;
  preview?: DiffPreview;
}

const sessionAgents = ["native", "codex", "claude", "antigravity", "kimi-code", "local-command", "unknown"] as const;
const sessionStates = ["running", "waiting", "completed", "failed", "cancelled", "unresolved", "unknown"] as const;
export type SessionAgent = typeof sessionAgents[number];
export type SessionState = typeof sessionStates[number];

export interface SessionSummary {
  tree_id: CoreId;
  title: string;
  updated_at: string;
  head_seq: Sequence;
  agent?: SessionAgent;
  state?: SessionState;
}

export function supportsSessionStatus(ack: Negotiated) {
  return ack.major === 1 && ack.minor === 7 && ack.capabilities.includes("workspace_index")
    && ack.capabilities.includes("root_view") && ack.capabilities.includes("session_agent_status");
}

export function validSessionStatus(row: SessionSummary, granted: boolean) {
  if (!granted) return !("agent" in row || "state" in row);
  return row.agent !== undefined && sessionAgents.includes(row.agent)
    && row.state !== undefined && sessionStates.includes(row.state);
}

export type ListSessionsResult = {
  sessions: SessionSummary[];
  partial: boolean;
} & (
  | { truncated: true; next_after_id: CoreId }
  | { truncated: false; next_after_id?: never }
);

export interface RootViewParams {
  workspace: string;
  tree_id: CoreId;
}

export interface RenameRootParams extends RootViewParams {
  base_head_seq: Sequence;
  title: string;
}

export interface DeleteRootParams extends RootViewParams {
  base_head_seq: Sequence;
}

export interface RunParams {
  tree_id: CoreId;
  run_id: CoreId;
}

export interface CancelTaskParams extends RunParams, LineageEntry {
  workspace: string;
}

export function supportsSteering(ack: Negotiated) {
  return ack.major === 1 && ack.minor === 7 && ack.capabilities.includes("turn_steering")
    && ack.capabilities.includes("root_history") && ack.capabilities.includes("task_history");
}

export interface SteerTurnParams extends RunParams {
  workspace: string;
  start_seq: Sequence;
  binding_seq: Sequence;
  input: string;
}

export interface SteerTurnResult {
  steer_id: RequestId;
  queued_seq: Sequence;
}

export interface WithdrawSteerParams extends RunParams {
  workspace: string;
  steer_id: RequestId;
}

export interface GetTurnSteersParams extends RootViewParams {
  run_id?: CoreId;
  steer_id?: RequestId;
}

export type SteerItem = SteerTurnResult & {
  updated_seq: Sequence;
  input?: HistoryInput & { kind: "user" };
} & (
  | { state: "queued" | "sending" | "deferred" | "applied" | "unknown" | "held" | "withdrawn"; target_run_id?: never }
  | { state: "continued"; target_run_id: CoreId }
);

export interface TurnSteersResult {
  head_seq: Sequence;
  run_id: CoreId;
  start_seq: Sequence;
  binding_seq: Sequence;
  mode: "live" | "queue" | "disabled";
  items: SteerItem[];
}

export type RunState = "running" | "completed" | "failed" | "cancelled";

export interface TreeNode {
  task_id: string;
  parent_task_id: string;
  state: string;
}

export interface Pending {
  kind: InteractionKind;
  id: string;
  task_id: string;
}

export interface RootReply {
  text: string;
  truncated: boolean;
}

export interface RootView extends RunParams {
  effort?: string;
  effort_locked?: boolean;
  start_seq: Sequence;
  head_seq: Sequence;
  state: RunState;
  selection: HandoffSelection;
  handoff_state?: HandoffState;
  tree_state: TreeNode[];
  pending: Pending[];
  root_reply: RootReply;
}

type HistoryCursor =
  | { before_seq?: Sequence; after_seq?: never }
  | { before_seq?: never; after_seq?: Sequence };

export type RootHistoryParams = RootViewParams & {
  head_seq: Sequence;
  run_id?: CoreId;
  include_input?: boolean;
  include_media?: boolean;
} & HistoryCursor;

export type TaskHistoryParams = RootViewParams & {
  task_id: CoreId;
  head_seq: Sequence;
  admission_seq?: Sequence;
} & HistoryCursor;

export type HistoryRecordType =
  | "run.started"
  | "steer.applied"
  | "run.finished"
  | "candidate.switched"
  | "delta"
  | "thinking"
  | "assistant_end"
  | "model_fallback"
  | "tool_start"
  | "tool_progress"
  | "tool_end";

// The byte count is for the archived UTF-8 text, including only the retained
// prefix of a truncated delegation. Longer inputs omit the inline text.
export type HistoryInput =
  | { kind: "user" | "delegation"; state: "withheld" | "unrecorded"; bytes?: never; text?: never }
  | { kind: "user" | "delegation"; state: "recorded"; bytes: number; text?: string }
  | { kind: "delegation"; state: "truncated"; bytes: number; text?: string };

export interface HistoryInputReadParams extends RunParams, LineageEntry {
  workspace: string;
  head_seq: Sequence;
  offset: number;
}

export interface HistoryInputReadResult {
  text: string;
  next_offset: number;
  eof: boolean;
}

export type ModelFallback = { type: "model_fallback"; text: "session" | "local"; tool?: never; state?: never };

export type CandidateStep = {
  driver: "native" | "codex" | "claude" | "acp" | "antigravity";
  model: string;
  effort: string;
} & (
  | { reason: "duplicate"; duplicate_of: number }
  | { reason: "selected" | "instance_missing" | "model_missing" | "credential_missing" | "executable_missing"
      | "rate_limited" | "insufficient_quota"; duplicate_of?: never }
);

export interface CandidateNotice {
  admission_seq: Sequence;
  source: "profile";
  steps: CandidateStep[];
}

export type RootHistoryRecord = {
  seq: Sequence;
  at: string;
  run_id: CoreId;
  text?: string;
  tool?: string;
  state?: RunState;
} & (
  | { type: "run.started"; steered?: true; candidate?: CandidateNotice; input?: HistoryInput & { kind: "user" }; media?: never }
  | { type: "steer.applied"; steer_id: RequestId; candidate?: never; input?: HistoryInput & { kind: "user" }; media?: never }
  | { type: "run.finished"; candidate?: CandidateNotice; input?: never; media?: MediaRef; reason?: "official_permission_unavailable"; failure?: Failure }
  | { type: "candidate.switched"; candidate: CandidateNotice; input?: never; media?: never }
  | (ModelFallback & { candidate?: never; input?: never; media?: never })
  | { type: Exclude<HistoryRecordType, "run.started" | "steer.applied" | "run.finished" | "candidate.switched" | "model_fallback">;
      candidate?: never; input?: never; media?: never }
);

export interface RootHistoryPage {
  tree_id: CoreId;
  head_seq: Sequence;
  run_id?: CoreId;
  records: RootHistoryRecord[];
  has_more: boolean;
  next_before_seq?: Sequence;
  next_after_seq?: Sequence;
}

export type TaskHistoryRecord = {
  seq: Sequence;
  at: string;
  run_id: CoreId;
  // Always the invocation of the page's task. A child link has its own admission.
  admission_seq: Sequence;
} & (
  | { type: "run.started"; steered?: true; input: HistoryInput & { kind: "user" }; candidate?: CandidateNotice }
  | { type: "steer.applied"; steer_id: RequestId; input: HistoryInput & { kind: "user" } }
  | { type: "task.admitted"; input: HistoryInput & { kind: "delegation" }; candidate?: CandidateNotice }
  | { type: "candidate.switched"; candidate: CandidateNotice }
  | { type: "child.admitted"; child: LineageEntry }
  | { type: "task_start" }
  | { type: "task.state"; state: "running" | "waiting" | "cancelled" }
  | {
      type: "task.state";
      state: "failed";
      failure?: Failure;
      reason?: "runtime_directory_error" | "official_permission_unavailable" | "config_error"
        | "rules_error" | "deadline_exceeded" | "task_budget_exceeded" | "binding_mismatch" | "task_start_failed"
        | "worktree_unresolved" | "worktree_checkout_failed" | "worktree_unavailable" | "worktree_invalid_root";
    }
  | {
      type: "task.cancel_requested";
      reason: "cancel_run" | "core_closing" | "cancel_subtree" | "deadline" | "failed" | "backend_interrupted";
    }
  | { type: "run.finished" | "task_end"; state: Exclude<RunState, "running">; candidate?: CandidateNotice; failure?: Failure }
  | { type: "delta" | "thinking" | "assistant_end"; text?: string }
  | ModelFallback
  | { type: "tool_start" | "tool_progress" | "tool_end"; tool?: string; text?: string }
);

export interface TaskHistoryPage {
  tree_id: CoreId;
  task_id: CoreId;
  head_seq: Sequence;
  admission_seq?: Sequence;
  records: TaskHistoryRecord[];
  has_more: boolean;
  next_before_seq?: Sequence;
  next_after_seq?: Sequence;
}

export type CatalogView = "saved" | "running";

export interface ConfigCatalogParams {
  view: CatalogView;
  cursor?: string;
}

export type CatalogPage = {
  main: string;
  models?: CatalogBindings;
  items: CatalogItem[];
  // Opaque to the desktop. Return unchanged with the same view.
  next_cursor?: string;
} & (
  | { view: "saved"; basis: "saved" }
  | { view: "running"; basis: "running" | "prospective" }
);

export interface CatalogItem extends ProviderMetadata {
  efforts?: string[];
  provider_id: string;
  driver: string;
  model?: string;
  name?: string;
  manual: boolean;
  capabilities: CatalogCapabilities;
}

export interface CatalogCapabilities {
  root: CatalogCapability;
  plan: CatalogCapability;
  explore: CatalogCapability;
  child: CatalogCapability;
  host_tasks: CatalogCapability;
  worktree: CatalogCapability;
  web: CatalogCapability;
  resume: CatalogCapability;
  handoff: CatalogCapability;
}

export interface CatalogCapability {
  state: "allowed" | "blocked" | "conditional";
  reason: string;
  conditions?: string[];
}

export interface SubscribeParams {
  tree_id: CoreId;
  after_seq: Sequence;
}

export type SubscriptionMode = "replay" | "snapshot";

export interface SubscriptionBoundary {
  mode: SubscriptionMode;
  head_seq: Sequence;
}

export interface TreeEvent {
  seq: Sequence;
  at: string;
  type: string;
  payload: unknown;
  candidate?: CandidateNotice;
}

export interface PartialText extends RootReply {
  task_id: string;
}

export interface TreeSnapshot {
  tree_id: CoreId;
  snapshot_seq: Sequence;
  tree_state: TreeNode[];
  partial_text: PartialText[];
  pending: Pending[];
}

export type SubscriptionFrame = { subscription_id: RequestId } & (
  | { kind: "boundary"; boundary: SubscriptionBoundary }
  | { kind: "event"; tree_id: CoreId; event: TreeEvent }
  | { kind: "snapshot"; snapshot: TreeSnapshot; root_view: RootView }
  | { kind: "ended"; error: BridgeError | null }
);

export interface MediaScope {
  workspace: string;
  tree_id?: CoreId;
}

export type ImageMime = "image/png" | "image/jpeg" | "image/webp";
export type VideoMime = "video/mp4" | "video/webm";

export function supportsImageChunked(ack: Negotiated) {
  return ack.major === 1 && ack.minor === 7 && ack.capabilities.includes("media_attachments")
    && ack.capabilities.includes("media_image_chunked");
}

export function imageMime(mime: unknown): mime is ImageMime {
  return mime === "image/png" || mime === "image/jpeg" || mime === "image/webp";
}

export function supportsVideoInput(ack: Negotiated) {
  return ack.major === 1 && ack.minor === 7 && ack.capabilities.includes("media_attachments")
    && ack.capabilities.includes("media_video_input");
}

export function videoMime(mime: string): mime is VideoMime {
  return mime === "video/mp4" || mime === "video/webm";
}

export const maxInputBytes = 1 << 20;
export const maxHandoffBytes = 5 << 20;
export const maxContextRefs = 2048;
export const maxVideoBytes = 8 * 1024 * 1024;
export const mediaChunkBytes = 256 << 10;
export const inlineImageBytes = 512 << 10;
export const maxImageBytes = 10 << 20;
export const maxImages = 64;

export interface MediaUploadParams extends MediaScope {
  mime: ImageMime;
  data_b64: string;
}

export interface MediaAttachment {
  media_id: CoreId;
}

export interface MediaUploadResult extends MediaAttachment {
  mime: ImageMime;
  bytes: number;
  sha256: string;
  duration_ms?: never;
}

export type MediaMetadata = { mime: ImageMime | VideoMime; bytes: number; sha256: string };
export type MediaUploadBeginParams = MediaScope & MediaMetadata;
export type MediaUploadBeginResult = { upload_id: CoreId; next_offset: 0 };
export type MediaUploadCommitParams = MediaScope & { upload_id: CoreId; mime?: ImageMime };
export type MediaUploadChunkParams = MediaUploadCommitParams & { offset: number; data_b64: string };
export type MediaUploadChunkResult = { next_offset: number };
type VideoReceipt = MediaAttachment & MediaMetadata & { mime: VideoMime; duration_ms: number; upload_id?: never };
export type MediaUploadCommitResult = (MediaUploadResult & { upload_id: CoreId }) | VideoReceipt;
export type MediaReceipt = MediaUploadResult | VideoReceipt;
export type MediaStatParams = MediaScope & MediaAttachment;
export type MediaRef = MediaReceipt & {
  workspace_key: WorkspaceKey;
  tree_id: CoreId;
};

export type MediaReadParams = RootViewParams & MediaAttachment & { offset: number; length: number };
export type MediaReadResult = Omit<MediaReceipt, "duration_ms"> & { offset: number; next_offset: number; eof: boolean; data_b64: string };
export type MediaExportParams = RootViewParams & MediaAttachment & { relative_path: string };
export type MediaExportResult = Pick<MediaRef, "media_id" | "bytes" | "sha256">;
export type MediaStatResult = MediaReceipt & { workspace_key: WorkspaceKey } & (
  | { state: "staged"; tree_id?: CoreId }
  | { state: "bound"; tree_id: CoreId }
);

export interface WorkflowStartParams extends WorkflowStart {
  seed_attachment?: MediaAttachment & { port_id: string };
}

export interface StartTurnParams extends PromptParams {
  effort?: string;
  workspace: string;
  input: string;
  profile_ref?: ProfileRef;
  attachments?: MediaAttachment[];
  session_id?: CoreId;
  driver?: string;
  provider?: string;
  model?: string;
  mode?: string;
  role?: string;
  handoff?: HandoffConfirmation;
}

export type StartTurnResult = RunParams;

export type InteractionKind = "approval" | "question";
export type ApprovalDecision = "allow" | "deny";

export interface InteractionParams {
  tree_id: CoreId;
  task_id: CoreId;
  kind: InteractionKind;
  id: string;
}

export interface ApprovalParams {
  tree_id: CoreId;
  task_id: CoreId;
  approval_id: string;
  decision: ApprovalDecision;
}

export interface QuestionParams {
  tree_id: CoreId;
  task_id: CoreId;
  question_id: string;
  answer: string;
}

export interface LineageEntry {
  task_id: CoreId;
  admission_seq: Sequence;
}

export type InteractionDetail = RunParams & {
  task_id: CoreId;
  id: string;
  lineage: LineageEntry[];
} & (
  | { kind: "approval"; effects: number; summary: string; media?: MediaRef[] }
  | { kind: "question"; question: string; options?: string[]; multiple: boolean }
);

export type HandoffAction = "open" | "resume" | "replace";
export type ReplaceReason = "context_withdrawn" | "resume_unsupported" | "resume_point_missing" | "handoff_resume_unverified";
export type DeliveryReason = "handoff_resume_unverified" | "handoff_context_overflow" | "handoff_delivery_unconfirmed";

export interface SharedContextTarget {
  driver: string;
  model: string;
  action: HandoffAction;
  mode: HandoffSelection["requested_mode"];
}

export interface ReadSharedContextParams extends RootViewParams, PromptParams {
  head_seq: Sequence;
  target?: SharedContextTarget;
  run_id?: CoreId;
  path?: string;
  keyword?: string;
  cursor?: string;
}

export interface SharedContextItem {
  ref: string;
  run_id: CoreId;
  task_id: CoreId;
  admission_seq: Sequence;
  kind: "input" | "steer" | "reply" | "tool" | "child";
  state: "known" | "eligible" | "excluded";
  pinned: boolean;
  confirmed: boolean;
  path?: string;
  excerpt?: string;
}

export interface SharedContextPage {
  head_seq: Sequence;
  items: SharedContextItem[];
  next_cursor?: string;
}

export interface UpdateSharedContextParams extends RootViewParams {
  base_head_seq: Sequence;
  ref: string;
  op: "pin" | "unpin" | "confirm" | "correct" | "withdraw" | "exclude" | "restore";
  text?: string;
}

export interface HandoffContext {
  input_bytes: number;
  input_sha256: string;
  include?: string[];
  exclude?: string[];
  fresh?: boolean;
}

export type ImportReason = "empty" | "unavailable" | "failed" | "invalid" | "overflow";

export interface HandoffImportPlan {
  refs: string[];
  mode: "local" | "model";
  model?: string;
  reason?: "empty" | "unavailable";
}

export interface HandoffImport {
  mode: "local" | "model";
  model?: string;
  result?: {
    mode: "local" | "model";
    attempted: boolean;
    reason?: ImportReason;
    bytes: number;
    sha256: string;
  };
}

export interface HandoffPlan {
  action: HandoffAction;
  reason?: ReplaceReason;
  import?: HandoffImportPlan;
  sent: string[];
  skipped: string[];
  omitted_count: number;
}

export interface PrepareHandoffParams extends RootViewParams, PromptParams {
  context?: HandoffContext;
  effort?: string;
  driver: string;
  model: string;
  provider?: string;
  mode?: string;
  body?: string;
}

export interface HandoffConfirmation {
  context?: HandoffContext;
  action?: HandoffAction;
  confirm_new?: true;
  confirmed: true;
  base_seq: Sequence;
  body: string;
  confirmation_sha256: string;
}

export type HandoffState = "pending" | "applied" | "unconfirmed";

export interface HandoffSelection {
  driver: string;
  provider: string;
  model: string;
  role: string;
  requested_mode: "agent" | "plan";
  effective_mode: string;
  effective_permission: number;
  backend_ref?: string;
}

export interface HandoffBinding {
  seq: Sequence;
  selection: HandoffSelection;
}

export interface HandoffMetadata {
  source: HandoffBinding;
  target: HandoffSelection;
  base_seq: Sequence;
  bytes: number;
  sha256: string;
  confirmation_sha256: string;
}

export interface PreparedHandoff extends HandoffMetadata {
  plan?: HandoffPlan;
  body: string;
}

export interface TurnHandoff extends HandoffMetadata {
  reason?: DeliveryReason;
  import?: HandoffImport;
  state: HandoffState;
  effective_binding: HandoffBinding;
}
