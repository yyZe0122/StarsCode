export type CoreId = string;
export type RequestId = string;
// Cursors are canonical decimal strings, including values above Number.MAX_SAFE_INTEGER.
export type Sequence = string;

export interface BridgeError {
  code: string;
  request_id?: RequestId;
  detail?: string;
  supported_major?: number;
}

export type Capability =
  | "human_interactions"
  | "latest_root"
  | "list_roots"
  | "root_history"
  | "root_view"
  | "tree"
  | "turn_handoff"
  | "turn_selection";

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

export interface RootViewParams {
  workspace: string;
  tree_id: CoreId;
}

export interface RunParams {
  tree_id: CoreId;
  run_id: CoreId;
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
  start_seq: Sequence;
  head_seq: Sequence;
  state: RunState;
  selection: HandoffSelection;
  handoff_state?: HandoffState;
  tree_state: TreeNode[];
  pending: Pending[];
  root_reply: RootReply;
}

export type RootHistoryParams = RootViewParams & {
  head_seq: Sequence;
  run_id?: CoreId;
} & (
  | { before_seq?: Sequence; after_seq?: never }
  | { before_seq?: never; after_seq?: Sequence }
);

export type HistoryRecordType =
  | "run.started"
  | "run.finished"
  | "delta"
  | "thinking"
  | "assistant_end"
  | "tool_start"
  | "tool_progress"
  | "tool_end";

export interface RootHistoryRecord {
  seq: Sequence;
  at: string;
  run_id: CoreId;
  type: HistoryRecordType;
  text?: string;
  tool?: string;
  state?: RunState;
}

export interface RootHistoryPage {
  tree_id: CoreId;
  head_seq: Sequence;
  run_id?: CoreId;
  records: RootHistoryRecord[];
  has_more: boolean;
  next_before_seq?: Sequence;
  next_after_seq?: Sequence;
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

export interface StartTurnParams {
  workspace: string;
  input: string;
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
  | { kind: "approval"; effects: number; summary: string }
  | { kind: "question"; question: string; options?: string[]; multiple: boolean }
);

export interface PrepareHandoffParams extends RootViewParams {
  driver: string;
  model: string;
  provider?: string;
  mode?: string;
  body?: string;
}

export interface HandoffConfirmation {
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
  requested_mode: string;
  effective_mode: string;
  effective_permission: number;
  backend_ref?: string;
}

export interface HandoffBinding {
  seq: Sequence;
  selection: HandoffSelection;
}

interface HandoffMetadata {
  source: HandoffBinding;
  target: HandoffSelection;
  base_seq: Sequence;
  bytes: number;
  sha256: string;
  confirmation_sha256: string;
}

export interface PreparedHandoff extends HandoffMetadata {
  body: string;
}

export interface TurnHandoff extends HandoffMetadata {
  state: HandoffState;
  effective_binding: HandoffBinding;
}
