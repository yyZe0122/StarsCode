import { imageMime, supportsImageChunked, supportsSteering, supportsVideoInput, validPromptLanguage, videoMime, supportsMethod } from "./protocol-helpers";
import { invoke, SERIALIZE_TO_IPC_FN, type Channel } from "@tauri-apps/api/core";
import { validBusinessId } from "./business-id";
import { logsErrorCodes } from "./diagnostics-types";
import { language } from "./i18n";
import { validLimitCandidates, validModelBudget } from "./model-budget";
import { isFrozen } from "./edit-queue";
import { officialEffortDriver, validThoughtLevel } from "./effort";
import { codexModelCheck, codexModelFailureReport, inspectionErrorCodes, officialSetupPolicies } from "./inspection-types";
import { officialPrograms } from "./model-presets";
import {
  mediaChunkOrCommitErrorCodes, mediaExportErrorCodes, mediaUploadErrorCodes, profileErrorCodes, profileStartErrorCodes, profileWriteErrorCodes,
  profileUsesAntigravity, usesProfileCandidates,
} from "./profile-types";
import {
  validNodeModel, validWorkflowModel, validWorkflowPreflightNode, workflowDiagnosticFields, workflowDiagnosticReasons, workflowErrorCodes,
} from "./workflow-types";
import { workflowViewErrorCodes } from "./workflow-view-types";
import { validPermissionPlan, validWorkflowPermissions } from "./workflow-permission-wire";
import { questionDigest, supportsContinuity, supportsShared, validHandoffStart, validNotebookPage, validNotebookQuery, validPage, validPermissionTier, validPrepare, validPreview, validRead, validReceipt, validUpdate, validWorkflowSupplement } from "./shared-wire";
import type * as Wire from "./types";
import { methods } from "./types";
import { rulePage, validRuleCursor } from "./turn-rule-wire";
import { sessionModel, validTurnUsage, validTurnUsageParams } from "./turn-usage-wire";
import { editorIds, validFilters, validQuota, validSummary, validUsage } from "./usage-wire";
import { inlineImageBytes, maxHandoffBytes, maxImageBytes, maxImages, maxInputBytes, maxSystemPromptBytes, maxVideoBytes, mediaChunkBytes } from "./types";

export { validThoughtLevel } from "./effort";

type Params<T> = { params: T };

export function connection_state({
  connection_changed,
}: { connection_changed?: Channel<Wire.ConnectionState> } = {}) {
  return invoke<Wire.ConnectionState>("connection_state", { connection_changed });
}

export function pick_workspace() {
  return invoke<string | null>("pick_workspace");
}

export function desktop_notification(kind: "finished" | "attention" | "clear") {
  return invoke<void>("desktop_notification", { kind, language });
}

export type UpdateMode = "auto_download" | "check_only" | "manual";
export type UpdateOffer = { kind: "found" | "available"; ticket: string; current: string; latest: string; summary: string };
export type UpdateEvent =
  | { kind: "state"; lease: string; mode: UpdateMode; checked_at: string | null; retry_at: string | null; unavailable: null }
  | { kind: "state"; lease: null; mode: null; checked_at: null; retry_at: null;
      unavailable: "build" | "installation" | "environment" | "peer" | "storage" }
  | { kind: "checking"; ticket: string }
  | { kind: "hidden" }
  | UpdateOffer
  | { kind: "downloading"; ticket: string; received: number; total: number }
  | { kind: "progress"; phase: "verifying" | "starting" | "waiting" }
  | { kind: "ready"; ticket: string }
  | { kind: "failed"; code: "network" | "rate_limited" | "signature" | "package" | "changed" | "installation" | "busy"
      | "storage" | "environment" | "check_timeout" | "download_timeout" | "setup_timeout" | "ready_timeout" | "core_timeout" | "cancelled" };

type UpdateCommand = { action: "watch"; events: Channel<UpdateEvent> }
  | { action: "set_mode"; lease: string; mode: UpdateMode }
  | { action: "check"; lease: string }
  | { action: "download" | "prepare" | "commit" | "cancel"; ticket: string };

export function desktop_update(command: { action: "version" }): Promise<string | null>;
export function desktop_update(command: UpdateCommand): Promise<void>;
export function desktop_update(command: UpdateCommand | { action: "version" }) {
  let sent = false;
  return invoke<void | string | null>("desktop_update", {
    [SERIALIZE_TO_IPC_FN]() {
      if (sent) return {};
      sent = true;
      const { action } = command;
      switch (action) {
        case "version": return { action };
        case "watch": return { action, events: command.events, language };
        case "set_mode": return { action, lease: command.lease, mode: command.mode };
        case "check": return { action, lease: command.lease };
        default: return { action, ticket: command.ticket };
      }
    },
  });
}

// Cover ticket reservation through acknowledgement, even if the requesting
// panel goes away. Each owner retains responsibility for unknown receipts.
const pendingWrites = new Set<{ method: string }>();
export function writesInProgress() {
  return [...new Set([...pendingWrites].map(item => item.method))];
}
async function trackWrite<T>(method: string, run: () => Promise<T>) {
  if (isFrozen()) throw notSubmitted;
  const item = { method };
  pendingWrites.add(item);
  try { return await run(); }
  finally { pendingWrites.delete(item); }
}

export interface WorkflowWorkspace {
  path: string;
  exists: boolean;
}

export async function workflow_global_workspace({ action }: { action: "preview" | "prepare" }) {
  const send = () => invoke<WorkflowWorkspace>("workflow_global_workspace", { action });
  const result = await (action === "prepare" ? trackWrite("workflow_global_workspace", send) : send());
  if (!result || typeof result.path !== "string" || !/^[a-z]:\\.*\\StarsCode\\Workspaces\\[0-9a-f]{64}$/i.test(result.path)
      || typeof result.exists !== "boolean" || action === "prepare" && !result.exists) {
    throw { code: "protocol_error" } satisfies Wire.BridgeError;
  }
  return result;
}

export type PathKind = "program" | "acp_argument" | "image_export";

export function pick_path({ kind }: { kind: PathKind }) {
  return invoke<string | null>("pick_path", { kind });
}

export function open_project_page(page?: "issues") {
  return invoke<void>("open_project_page", page ? { page } : {});
}

export function get_command_receipt({ params }: Params<Wire.GetCommandReceiptParams>) {
  return invoke<Wire.GetCommandReceiptResult>("get_command_receipt", { params });
}

export function list_roots({ params }: Params<Wire.ListRootsParams>) {
  return invoke<Wire.ListRootsResult>("list_roots", { params });
}

export function list_workspaces({ params }: Params<Wire.ListWorkspacesParams>) {
  return invoke<Wire.ListWorkspacesResult>("list_workspaces", { params });
}

function checkListModels(rows: { model_ref?: string }[], requested?: boolean) {
  if (!Array.isArray(rows) || !rows.every(row => row && typeof row === "object"
    && (!("model_ref" in row) || requested === true && sessionModel(row.model_ref)))) throw { code: "invalid_result" };
}

export async function list_sessions({ params }: Params<Wire.ListSessionsParams>) {
  const { include_model } = params;
  const page = await invoke<Wire.ListSessionsResult>("list_sessions", { params });
  checkListModels(page.sessions, include_model);
  return page;
}

export function profile_usage({ params }: Params<Wire.ProfileUsageParams>): Promise<Wire.UsagePage> {
  return invoke<Wire.UsagePage>("profile_usage", { params });
}

export async function model_usage({ params, ack, current }: WriteParams<Wire.ModelUsageParams>) {
  if (!current() || !supportsMethod(ack, "model_usage")) {
    throw { code: "unsupported_command" } satisfies Wire.BridgeError;
  }
  if (!validFilters(params)) throw { code: "invalid_argument" } satisfies Wire.BridgeError;
  const query = { ...params };
  const page = await invoke<Wire.ModelUsagePage>("model_usage", { params: query });
  if (!current() || !validUsage(page, query)) throw { code: "invalid_result" } satisfies Wire.BridgeError;
  return page;
}

export function list_workflow_runs({ params }: Params<Wire.ListWorkflowRunsParams>): Promise<Wire.WorkflowRunsPage> {
  return invoke<Wire.WorkflowRunsPage>("list_workflow_runs", { params });
}

export function supportsWorkflowSessions(ack: Wire.Negotiated | undefined) {
  return !!ack && supportsMethod(ack, "list_workflow_sessions")
    && ack.capabilities.includes(methods.list_workflow_sessions.conditions.view);
}

export async function list_workflow_sessions({ params }: Params<Wire.ListWorkflowSessionsParams>): Promise<Wire.WorkflowSessionsPage> {
  const { include_model } = params;
  const page = await invoke<Wire.WorkflowSessionsPage>("list_workflow_sessions", { params });
  checkListModels(page.workflow_sessions, include_model);
  return page;
}

export function rename_root(write: WriteParams<Wire.RenameRootParams>): Promise<void> {
  return reservedWrite("rename_root", write);
}

export function delete_root(write: WriteParams<Wire.DeleteRootParams>): Promise<void> {
  return reservedWrite("delete_root", write);
}

export function set_root_archived(write: WriteParams<Wire.SetRootArchivedParams>): Promise<void> {
  return reservedWrite("set_root_archived", write);
}

export function set_root_pinned(write: WriteParams<Wire.SetRootPinnedParams>): Promise<void> {
  return reservedWrite("set_root_pinned", write);
}

export function resolve_root_run(write: WriteParams<Wire.ResolveRootRunParams>): Promise<void> {
  return reservedWrite("resolve_root_run", write);
}

export function root_view({ params }: Params<Wire.RootViewParams>) {
  return invoke<Wire.RootView>("root_view", { params });
}

export async function turn_rules({ params, ack, current }: WriteParams<Wire.TurnRulesParams>) {
  if (!current() || !supportsMethod(ack, "turn_rules")) throw { code: "unsupported_command" };
  if (!validRuleCursor(params.after_seq)) throw { code: "invalid_cursor" };
  const page = await readOnce<Wire.TurnRulesResult>("turn_rules", {
    expected_instance: ack.instance_id, params: JSON.stringify(params),
  });
  if (!current()) throw { code: "instance_changed" };
  return rulePage(page, params);
}

export async function turn_usage({ params, ack, current }: WriteParams<Wire.TurnUsageParams>) {
  if (!current() || !supportsMethod(ack, "turn_usage")
    || !ack.capabilities.includes(methods.turn_usage.conditions.tree_id)) throw { code: "unsupported_command" };
  if (!validTurnUsageParams(params)) throw { code: "invalid_argument" };
  const query = { ...params };
  const page = await readOnce<Wire.TurnUsagePage>("turn_usage", {
    expected_instance: ack.instance_id, params: JSON.stringify(query),
  });
  if (!current()) throw { code: "instance_changed" };
  if (!validTurnUsage(page, query)) throw { code: "invalid_result" };
  return page;
}

type WorktreeMethod = "root_worktree_branches" | "root_worktree_create" | "root_worktree_diff" | "root_worktree_clean";

export async function checkpointCall<M extends keyof Wire.CheckpointResponse>(
  method: M, { params, ack, current }: WriteParams<object>,
) {
  if (!current() || !supportsMethod(ack, method)) {
    throw { code: "unsupported_command" } satisfies Wire.BridgeError;
  }
  const result = await readOnce<Wire.CheckpointResponse[M]>(method, {
    expected_instance: ack.instance_id, params: JSON.stringify(params),
  });
  // A write may change the subscription before its receipt arrives.
  if (method !== "rewind_apply" && method !== "workflow_gate_answer" && !current()) {
    throw { code: "instance_changed" } satisfies Wire.BridgeError;
  }
  return result;
}

function readOnce<T>(method: WorktreeMethod | keyof Wire.CheckpointResponse | "root_history" | "get_interaction" | "media_stat" | "media_read" | "workspace_diff" | "workspace_git_summary"
  | "root_turns" | "root_turn_items" | "turn_rules" | "turn_usage" | "mcp_probe"
  | "model_rule_get" | "model_rule_preview" | "get_turn_steers" | "read_task_notebook" | "read_shared_context" | "prepare_handoff" | "get_turn_handoff",
  payload: { params: string; expected_instance?: Wire.CoreId }) {
  let sent = false;
  const send = () => invoke<T>(method, {
    [SERIALIZE_TO_IPC_FN]() {
      if (sent) return {};
      sent = true;
      return payload;
    },
  });
  return methods[method].access === "write" ? trackWrite(method, send) : send();
}

async function worktreeCall<T>(method: WorktreeMethod, { params, ack, current }: WriteParams<object>) {
  if (!current() || !supportsMethod(ack, method)) {
    throw { code: "unsupported_command" } satisfies Wire.BridgeError;
  }
  const result = await readOnce<T>(method, { expected_instance: ack.instance_id, params: JSON.stringify(params) });
  // Validate a write receipt against its original target even if its dialog
  // expired. Only the caller may publish it into a still-current workspace.
  if (methods[method].access === "read" && !current()) throw { code: "instance_changed" } satisfies Wire.BridgeError;
  return result;
}

export function root_worktree_branches(request: WriteParams<{ project_root: string }>) {
  return worktreeCall<Wire.RootWorktreeListing>("root_worktree_branches", request);
}

export async function root_worktree_create(request: WriteParams<Wire.RootWorktreeCreateParams>) {
  const result = await worktreeCall<Wire.RootWorktreeCreated>("root_worktree_create", request);
  const { worktree_id, project_root } = request.params;
  if (result.worktree_id !== worktree_id || result.workspace === project_root ||
      result.workspace.split(/[\\/]/).pop() !== "root-" + worktree_id) throw { code: "invalid_result" };
  return result;
}

export async function root_worktree_diff(request: WriteParams<{ worktree_id: string; offset: number; entry_id?: string }>) {
  const page = await worktreeCall<Wire.RootWorktreeDiffPage>("root_worktree_diff", request);
  const { worktree_id, offset, entry_id } = request.params;
  if (page.worktree_id !== worktree_id || page.offset !== offset || page.preview?.entry_id !== entry_id) {
    throw { code: "invalid_result" };
  }
  return page;
}

export async function root_worktree_clean(request: WriteParams<{ worktree_id: string }>) {
  const result = await worktreeCall<Pick<Wire.WorkspaceProject, "worktree_id" | "worktree_state">>("root_worktree_clean", request);
  if (result.worktree_id !== request.params.worktree_id || result.worktree_state !== "cleaned") throw { code: "invalid_result" };
}

export async function workspace_git_summary({ params: { workspace }, ack, current }: WriteParams<{ workspace: string }>) {
  if (!current() || !supportsMethod(ack, "workspace_git_summary")) {
    throw { code: "unsupported_command" } satisfies Wire.BridgeError;
  }
  if (!workspace || workspace.includes("\0")) throw { code: "invalid_argument" } satisfies Wire.BridgeError;
  const page = await readOnce<Wire.GitSummary>("workspace_git_summary", {
    expected_instance: ack.instance_id, params: JSON.stringify({ workspace }),
  });
  if (!current() || !validSummary(page)) throw { code: "invalid_result" } satisfies Wire.BridgeError;
  return page;
}

export async function list_external_editors(current: () => boolean) {
  if (!current()) throw { code: "cancelled" };
  const list = await invoke<Wire.ExternalEditor[]>("list_external_editors", {});
  if (!current() || !Array.isArray(list) || list.length > editorIds.length ||
      !list.every(e => editorIds.includes(e.id) && typeof e.label === "string" && !!e.label && !/\p{Cc}/u.test(e.label)) ||
      new Set(list.map(e => e.id)).size !== list.length) throw { code: "invalid_result" };
  return list;
}

type EditorTarget = { editor_id: string; executable?: never } | { executable: string; editor_id?: never };

export async function open_in_external_editor(
  { editor_id, executable, workspace, tree_id, ack, current }: EditorTarget & {
    workspace: string;
    tree_id: string;
    ack: Wire.Negotiated;
    current: () => boolean;
  },
) {
  const validTarget = editor_id === undefined
    ? typeof executable === "string" && /^[a-z]:[\\/].+\.exe$/i.test(executable) && !/[\p{Cc}"]/u.test(executable)
    : executable === undefined && editorIds.includes(editor_id);
  if (!current() || !validTarget || !/^[0-9a-f]{32}$/.test(ack.instance_id)
      || !/^[0-9a-f]{32}$/.test(tree_id) || !/^[a-z]:[\\/]/i.test(workspace) || /[\0\r\n]/.test(workspace)) {
    throw { code: "invalid_argument" };
  }
  let sent = false;
  const result = await invoke<void>("open_in_external_editor", {
    [SERIALIZE_TO_IPC_FN]() {
      if (sent || !current()) return {};
      sent = true;
      const target = editor_id === undefined ? { executable } : { editor_id };
      return { expected_instance: ack.instance_id, tree_id, ...target, workspace };
    },
  });
  if (!current() || result != null) throw { code: "invalid_result" };
}

export async function open_workspace_folder(
  { workspace, current }: { workspace: string; current: () => boolean },
) {
  if (!current() || !/^[a-z]:[\\/]/i.test(workspace) || /[\0\r\n]/.test(workspace)) {
    throw { code: "invalid_argument" };
  }
  let sent = false;
  const result = await invoke<void>("open_workspace_folder", {
    [SERIALIZE_TO_IPC_FN]() {
      if (sent || !current()) return {};
      sent = true;
      return { workspace };
    },
  });
  if (!current() || result != null) throw { code: "invalid_result" };
}

export async function workspace_diff({ params, ack, current }: WriteParams<Wire.WorkspaceDiffParams>) {
  if (!current() || !supportsMethod(ack, "workspace_diff")) {
    throw { code: "unsupported_command" } satisfies Wire.BridgeError;
  }
  const { workspace, entry_id } = params;
  if (!workspace || entry_id !== undefined && !/^[0-9a-f]{64}$/.test(entry_id)) {
    throw { code: "protocol_error" } satisfies Wire.BridgeError;
  }
  const page = await readOnce<Wire.WorkspaceDiffPage>("workspace_diff", {
    expected_instance: ack.instance_id, params: JSON.stringify({ workspace, entry_id }),
  });
  if (!current() || page.preview?.entry_id !== entry_id) {
    throw { code: "invalid_result" } satisfies Wire.BridgeError;
  }
  return page;
}

export function root_history({ params }: Params<Wire.RootHistoryParams>) {
  return readOnce<Wire.RootHistoryPage>("root_history", { params: JSON.stringify(params) });
}

export function root_turns({ params }: Params<Wire.RootTurnsParams>) {
  return readOnce<Wire.RootTurnsPage>("root_turns", { params: JSON.stringify(params) });
}

export function root_turn_items({ params }: Params<Wire.RootTurnItemsParams>) {
  return readOnce<Wire.RootTurnItemsPage>("root_turn_items", { params: JSON.stringify(params) });
}

export function get_turn_steers({ params }: Params<Wire.GetTurnSteersParams>) {
  return readOnce<Wire.TurnSteersResult>("get_turn_steers", { params: JSON.stringify(params) });
}

export function steer_turn(write: WriteParams<Wire.SteerTurnParams>, remember: (id: Wire.RequestId) => void) {
  return reservedWrite("steer_turn", write, remember);
}

export function withdraw_steer(write: WriteParams<Wire.WithdrawSteerParams>, remember: (id: Wire.RequestId) => void) {
  return reservedWrite("withdraw_steer", write, remember);
}

function validPlanetFailure(row: Wire.TaskHistoryRecord, params: Wire.TaskHistoryParams) {
  if (!row || typeof row !== "object") return false;
  if (!("planet_failure" in row)) return true;
  if (!params.include_planet_failure || params.task_id === params.tree_id || row.type !== "task_end"
      || row.state !== "failed" || "candidate" in row || !row.failure || !validRuleCursor(row.seq) || !validRuleCursor(params.head_seq)
      || !validRuleCursor(row.admission_seq) || row.admission_seq === "0"
      || params.admission_seq !== undefined && row.admission_seq !== params.admission_seq
      || BigInt(row.admission_seq) >= BigInt(row.seq) || BigInt(row.seq) > BigInt(params.head_seq)) return false;
  const f = row.planet_failure;
  if (!f || f.version !== 1 || typeof f.check_tool_effects !== "boolean"
      || !Object.keys(f).every(key => ["version", "reason", "check_tool_effects", "call_seq",
        "max_output_tokens", "output_tokens", "reasoning_tokens"].includes(key))
      || "call_seq" in f && (!validRuleCursor(f.call_seq) || BigInt(f.call_seq) <= BigInt(row.admission_seq)
        || BigInt(f.call_seq) >= BigInt(row.seq))) return false;
  if (f.reason === "output_truncated") {
    return row.failure.code === "response_invalid" && !!f.call_seq
      && (!("max_output_tokens" in f) || validRuleCursor(f.max_output_tokens) && f.max_output_tokens !== "0")
      && (!("output_tokens" in f) || validRuleCursor(f.output_tokens))
      && (!("reasoning_tokens" in f) || validRuleCursor(f.reasoning_tokens));
  }
  if ("max_output_tokens" in f || "output_tokens" in f || "reasoning_tokens" in f) return false;
  return f.reason === "workflow_output_invalid" && row.failure.code === "response_invalid"
    || f.reason === "task_budget_exceeded" && !("call_seq" in f) && ["turn_unknown", "driver_unknown"].includes(row.failure.code);
}

export async function task_history({ params }: Params<Wire.TaskHistoryParams>): Promise<Wire.TaskHistoryPage> {
  if ("include_planet_failure" in params && typeof params.include_planet_failure !== "boolean") {
    throw { code: "invalid_argument" } satisfies Wire.BridgeError;
  }
  const page = await invoke<Wire.TaskHistoryPage>("task_history", { params });
  if (!page || page.tree_id !== params.tree_id || page.task_id !== params.task_id || page.head_seq !== params.head_seq
      || page.admission_seq !== params.admission_seq || !Array.isArray(page.records)
      || !page.records.every(row => validPlanetFailure(row, params))) {
    throw { code: "protocol_error" } satisfies Wire.BridgeError;
  }
  return page;
}

export function history_input_read({ params }: Params<Wire.HistoryInputReadParams>) {
  return invoke<Wire.HistoryInputReadResult>("history_input_read", { params });
}

export function config_catalog({ params }: Params<Wire.ConfigCatalogParams>) {
  return invoke<Wire.CatalogPage>("config_catalog", { params });
}

export async function config_get({ params }: Params<Wire.ConfigGetParams | { mcp: true }>) {
  if ("include_budget" in params && (typeof params.include_budget !== "boolean" || !params.provider_id || !params.model_key)
      || "include_candidates" in params && typeof params.include_candidates !== "boolean"
      || ("include_candidates" in params || "prefixed_key" in params) && (params.include_budget !== true
        || typeof params.provider_id !== "string" || typeof params.model_key !== "string"
        || "prefixed_key" in params && (params.prefixed_key !== true || /[/\0\r\n]/.test(params.provider_id)
          || params.provider_id.trim() !== params.provider_id || params.model_key.trim() !== params.model_key)
        || Object.keys(params).some(k => !["provider_id", "model_key", "include_budget", "include_candidates", "prefixed_key"].includes(k)))) {
    throw { code: "invalid_argument" } satisfies Wire.BridgeError;
  }
  const budgetProvider = "include_budget" in params && params.include_budget ? params.provider_id : undefined;
  const candidateKey = "include_candidates" in params && params.include_candidates ? params.model_key : undefined;
  const result = await invoke<Wire.MCPConfigView>("config_get", { params });
  if ("budget" in result && (!budgetProvider || !validModelBudget(result.budget)
      || result.state !== "editable" || result.failure || result.diagnostic || result.restart_required || !result.model || !result.provider?.options
      || result.provider.id !== budgetProvider || !result.provider.enabled || result.provider.driver
      || result.runtime_revision !== null && result.runtime_revision !== result.saved_revision)
      || "candidates" in result && (!candidateKey || "roles" in result || "mcp" in result || "mcp_probe" in result
        || !validLimitCandidates(result, candidateKey))) {
    throw { code: "protocol_error" } satisfies Wire.BridgeError;
  }
  return result;
}

export function canManageMCP(ack?: Wire.Negotiated) {
  return supportsMethod(ack, "config_apply");
}

export async function mcp_probe({ params, ack, current }: WriteParams<Wire.MCPProbeParams>) {
  if (!current() || !canManageMCP(ack) || !supportsMethod(ack, "mcp_probe")) throw { code: "unsupported_command" };
  const { server_id, workspace, expected_revision } = params;
  if (!/^[A-Za-z0-9_-]+$/.test(server_id) || !workspace || !/^[0-9a-f]{64}$/.test(expected_revision)) throw { code: "invalid_argument" };
  const result = await readOnce<Wire.MCPProbeReport>("mcp_probe", {
    expected_instance: ack.instance_id, params: JSON.stringify({ server_id, workspace, expected_revision }),
  });
  if (!current() || result.server_id !== server_id || result.workspace !== workspace) throw { code: "invalid_result" };
  return result;
}

function ruleAllowed(ack: Wire.Negotiated) {
  return supportsMethod(ack, "model_rule_get");
}

export async function model_rule_get({ params, ack, current }: WriteParams<Wire.ModelRuleTarget>) {
  if (!current() || !ruleAllowed(ack)) throw { code: "unsupported_command" };
  const view = await readOnce<Wire.ModelRuleView>("model_rule_get", {
    expected_instance: ack.instance_id, params: JSON.stringify(params),
  });
  if (!current() || view.model !== params.model || view.scope !== params.scope) throw { code: "invalid_result" };
  return view;
}

export async function model_rule_preview({ params, ack, current }: WriteParams<Wire.ModelRuleDraft>) {
  if (!current() || !ruleAllowed(ack)) throw { code: "unsupported_command" };
  const summary = await readOnce<Wire.ModelRuleSummary>("model_rule_preview", {
    expected_instance: ack.instance_id, params: JSON.stringify(withPromptLanguage(params)),
  });
  if (!current() || summary.expected_revision !== params.expected_revision) throw { code: "invalid_result" };
  return summary;
}

export function model_rule_save(write: WriteParams<Wire.ModelRuleSaveParams>) {
  return reservedWrite("model_rule_save", write);
}

function ruleReceipt(params: ReservedParams, value: unknown) {
  return "preview_revision" in params && value !== null && typeof value === "object" && Object.keys(value).length === 2
    && "preview_revision" in value && value.preview_revision === params.preview_revision
    && "revision" in value && typeof value.revision === "string" && /^[0-9a-f]{64}$/.test(value.revision);
}

type ConfigWrites = {
  config_init: Wire.ConfigInitParams;
  config_apply: Wire.ManagedConfigApplyParams;
  credential_set: Wire.CredentialSetParams;
  credential_delete: Wire.CredentialDeleteParams;
};

type ReservedWrites = ConfigWrites & {
  answer_question: Wire.QuestionParams;
  answer_approval: Wire.ApprovalParams;
  cancel_run: Wire.RunParams;
  model_rule_save: Wire.ModelRuleSaveParams;
  rename_root: Wire.RenameRootParams;
  delete_root: Wire.DeleteRootParams;
  set_root_archived: Wire.SetRootArchivedParams;
  set_root_pinned: Wire.SetRootPinnedParams;
  resolve_root_run: Wire.ResolveRootRunParams;
  cancel_task: Wire.CancelTaskParams;
  update_shared_context: Wire.UpdateSharedContextParams;
  steer_turn: Wire.SteerTurnParams;
  withdraw_steer: Wire.WithdrawSteerParams;
  profile_save: Wire.ProfileSaveParams;
  profile_archive: Wire.ProfileArchiveParams;
  profile_delete: Wire.ProfileDeleteParams;
  workflow_save: Wire.WorkflowSaveParams;
  workflow_archive: Wire.WorkflowArchiveParams;
  workflow_delete: Wire.WorkflowDeleteParams;
  workflow_start: { params: Wire.WorkflowStartParams; requires_image_output: boolean };
  workflow_decide: Wire.WorkflowDecideParams;
  workflow_resolve_run: Wire.WorkflowResolveRunParams;
  workflow_supplement: Wire.WorkflowSupplementParams;
  media_upload: Wire.MediaUploadParams;
  media_upload_begin: Wire.MediaUploadBeginParams;
  media_upload_chunk: Wire.MediaUploadChunkParams;
  media_upload_commit: Wire.MediaUploadCommitParams;
  media_export: Wire.MediaExportParams;
  start_turn: Wire.StartTurnParams;
};

type ReservedParams = ReservedWrites[keyof ReservedWrites];

type TemplateReceipts = {
  model_rule_save: Wire.ModelRuleReceipt;
  profile_save: Wire.ProfileSaveReceipt;
  profile_archive: Wire.ProfileArchiveReceipt;
  profile_delete: Wire.ProfileDeleteReceipt;
  workflow_save: Wire.WorkflowSaveReceipt;
  workflow_archive: Wire.WorkflowArchiveReceipt;
  workflow_delete: Wire.WorkflowDeleteReceipt;
  workflow_start: Wire.StartTurnResult;
  media_upload: Wire.MediaUploadResult;
  media_upload_begin: Wire.MediaUploadBeginResult;
  media_upload_chunk: Wire.MediaUploadChunkResult;
  media_upload_commit: Wire.MediaUploadCommitResult;
  media_export: Wire.MediaExportResult;
  start_turn: Wire.StartTurnResult;
  steer_turn: Wire.SteerTurnResult;
};

export interface WriteGuard {
  ack: Wire.Negotiated;
  current: () => boolean;
  remember?: (params: Wire.GetCommandReceiptParams) => void;
  rememberHandoffRun?: (run: Wire.CoreId) => void;
}

type WriteParams<T> = Params<T> & WriteGuard;
const notSubmitted = { code: "write_not_submitted" } satisfies Wire.BridgeError;

// Use the language resolved at window creation, never the live preference or a draft override.
function withPromptLanguage<T extends object>(params: T, failure: Wire.BridgeError = { code: "invalid_argument" }) {
  if (!validPromptLanguage(params)) throw failure;
  return { ...params, prompt_language: language };
}

function writeParams(method: keyof ReservedWrites, params: ReservedParams): ReservedParams {
  if (method === "model_rule_save" && "draft" in params) {
    if ("prompt_language" in params) throw notSubmitted;
    return { ...params, draft: withPromptLanguage(params.draft, notSubmitted) };
  }
  if (method === "workflow_start" && "requires_image_output" in params) {
    return { ...params, params: withPromptLanguage(params.params, notSubmitted) };
  }
  if (method === "start_turn" || method === "workflow_decide") return withPromptLanguage(params, notSubmitted);
  return params;
}

const steeringErrors = new Set(["steer_stale", "steer_full", "steer_not_withdrawable", "invalid_input",
  "request_id_conflict", "not_found", "invalid_workspace", "unsupported_session", "unsupported_command", "core_closing", "session_archived"]);

function steerReceipt(value: unknown, ticket: string, params: ReservedParams) {
  return typeof value === "object" && value !== null && Object.keys(value).length === 2
    && "steer_id" in value && value.steer_id === ticket && "queued_seq" in value
    && typeof value.queued_seq === "string" && /^[1-9]\d{0,18}$/.test(value.queued_seq)
    && BigInt(value.queued_seq) <= 9223372036854775807n && "start_seq" in params
    && BigInt(value.queued_seq) > BigInt(params.start_seq) && BigInt(value.queued_seq) > BigInt(params.binding_seq);
}

function startReceipt(value: unknown): value is Wire.StartTurnResult {
  return typeof value === "object" && value !== null && Object.keys(value).length === 2
    && "tree_id" in value && typeof value.tree_id === "string" && /^[0-9a-f]{32}$/.test(value.tree_id)
    && "run_id" in value && typeof value.run_id === "string" && /^[0-9a-f]{32}$/.test(value.run_id);
}

function configReceipt(value: unknown): value is Wire.ConfigWriteReceipt {
  return typeof value === "object" && value !== null && Object.keys(value).length === 2
    && "saved_revision" in value && typeof value.saved_revision === "string" && !!value.saved_revision
    && "restart_required" in value && typeof value.restart_required === "boolean";
}

function isConfigEdit(method: keyof ReservedWrites) {
  return method === "config_init" || method === "config_apply";
}

function isWorkflowWrite(method: keyof ReservedWrites) {
  return method === "workflow_save" || method === "workflow_archive" || method === "workflow_delete";
}

function isWorkflowControl(method: keyof ReservedWrites) {
  return method === "workflow_decide" || method === "workflow_resolve_run" || method === "workflow_supplement";
}

function isRunWrite(method: keyof ReservedWrites) {
  return method === "answer_question" || method === "answer_approval" || method === "cancel_run";
}

export interface RunReceipt extends Wire.GetCommandReceiptParams {
  method: "answer_question" | "answer_approval" | "cancel_run" | "workflow_supplement";
}

function runRefusal(method: RunReceipt["method"], code: string) {
  if (method === "workflow_supplement") return editRefusal(method, code) && code !== "deadline_exceeded";
  return (methods[method].errors as readonly string[]).includes(code)
    && !["storage_error", "run_unresolved", "not_found", "receipt_too_large", "invalid_result",
      "protocol_error", "request_id_conflict"].includes(code);
}

export function editRefusal(method: string, code: string) {
  const declaration = methods[method as keyof typeof methods];
  return (declaration?.errors as readonly string[] | undefined)?.includes(code) &&
    !["storage_error", "run_unresolved", "receipt_too_large", "invalid_result", "protocol_error", "request_id_conflict"].includes(code);
}

// Only the original, method-specific receipt can settle an uncertain write.
// A still-pending item or an absent receipt says nothing about delivery.
export async function checkRunReceipt(params: RunReceipt) {
  try {
    const { command_receipt } = await get_command_receipt({ params });
    const { state, reply } = command_receipt;
    if (state !== "done" || typeof reply !== "string" || new TextEncoder().encode(reply).length + 4 > 1024) return;
    const frame = JSON.parse(reply);
    if (frame.request_id !== params.request_id || Object.keys(frame).length !== 3) return;
    if (frame.kind === "result" && frame.value && typeof frame.value === "object"
      && !Array.isArray(frame.value) && !Object.keys(frame.value).length) return "accepted";
    if (frame.kind === "error" && runRefusal(params.method, frame.code)) return frame.code as string;
  } catch {
    // Keep the ticket and the lock on query failure or an invalid frame.
  }
}

// A handoff start receipt identifies the run. Its own handoff record must
// still match the material and binding the user confirmed.
export async function checkHandoffStart(params: Wire.GetCommandReceiptParams, tree: string, ack: Wire.Negotiated):
  Promise<Wire.StartTurnResult | { code: string } | undefined> {
  if (params.method !== "start_turn" || params.origin_instance !== ack.instance_id || !mediaId(params.request_id)
    || !supportsMethod(ack, "get_command_receipt") || !supportsMethod(ack, "start_turn")) return;
  const { command_receipt } = await get_command_receipt({ params });
  const { state, reply } = command_receipt;
  if (state !== "done" || typeof reply !== "string" || Object.keys(command_receipt).length !== 2
    || new TextEncoder().encode(reply).length + 4 > 1024) return;
  const frame = JSON.parse(reply);
  if (frame.request_id !== params.request_id || Object.keys(frame).length !== 3) return;
  if (frame.kind === "result" && startReceipt(frame.value) && frame.value.tree_id === tree) return frame.value;
  if (frame.kind === "error" && editRefusal(params.method, frame.code)
    && !["deadline_exceeded", "not_found", "handoff_delivery_unconfirmed", "instance_changed", "resume_unavailable"].includes(frame.code)) {
    return { code: frame.code as string };
  }
}

function mainModelAllowed(ack: Wire.Negotiated, params: Wire.WorkflowPreflightParams) {
  return !("main_model" in params)
    || ack.capabilities.includes("workflows") && validWorkflowModel(params.main_model);
}

function workflowSaveAllowed(ack: Wire.Negotiated, params: ReservedParams) {
  const nodes = "workflow" in params && params.workflow?.nodes;
  const canChoose = ack.capabilities.includes("workflows");
  return Array.isArray(nodes) && nodes.every(node => validNodeModel(node) && (canChoose || !("model" in node)));
}

function profileSaveAllowed(ack: Wire.Negotiated, params: ReservedParams) {
  if (!("profile" in params) || !params.profile) return false;
  return supportsMethod(ack, "profile_save")
    && [params.profile.binding, ...(params.profile.fallbacks ?? [])].every(b =>
      !("effort" in b) || b.driver === "native" || officialEffortDriver(b.driver) && validThoughtLevel(b.effort))
    && (!usesProfileCandidates(params.profile) || ack.capabilities.includes("profiles"))
    && (!profileUsesAntigravity(params.profile) || (ack?.mode === "persistent"));
}

function chunkedUpload(method: keyof ReservedWrites) {
  return method === "media_upload_begin" || method === "media_upload_chunk" || method === "media_upload_commit";
}

function mediaWrite(method: keyof ReservedWrites) {
  return chunkedUpload(method) || method === "media_upload" || method === "media_export";
}

type TurnRequest = Wire.StartTurnParams | Wire.PrepareHandoffParams | Wire.ReadSharedContextParams;

function validTurnOverrides(p: TurnRequest) {
  return !!p && typeof p === "object" && !Array.isArray(p)
    && (!("effort" in p) || !officialEffortDriver(p.driver) || validThoughtLevel(p.effort))
    && (!("system_prompt" in p) || typeof p.system_prompt === "string" && !/\p{Cs}/u.test(p.system_prompt)
      && new TextEncoder().encode(p.system_prompt).length <= maxSystemPromptBytes)
    && (!("subagent_model" in p) || validWorkflowModel(p.subagent_model))
    && (!("skip_history_media" in p) || typeof p.skip_history_media === "boolean");
}

// The shared-context validators check an exact set of recipient and history
// fields. Validate overrides separately and send the complete original request.
function handoffFields<T extends TurnRequest>({ system_prompt, subagent_model, skip_history_media, ...fields }: T) {
  return fields;
}

function startAllowed(ack: Wire.Negotiated, params: ReservedParams) {
  if (!("input" in params) || "workflow_ref" in params || "start_seq" in params || "expected_state_seq" in params) return false;
  if (!supportsMethod(ack, "start_turn") || !validTurnOverrides(params)) return false;
  const fields = methods.start_turn.conditions;
  if (params.driver === "antigravity" && ack.mode !== "persistent") return false;
  if (params.attachments && !ack.capabilities.includes(fields.attachments)) return false;
  if (params.profile_ref && !ack.capabilities.includes(fields.profile_ref)) return false;
  if (!validPermissionTier(params) || params.profile_ref && "permission_tier" in params) return false;
  if ("handoff" in params && !validHandoffStart(handoffFields(params), ack)) return false;
  return true;
}

// Rust checks the canonical save digest. Keep the ticket until the WebView
// has also verified the physical target and the method-specific result.
function templateReceipt(method: keyof ReservedWrites, params: ReservedParams, value: unknown) {
  if (!("scope" in params) || !value || typeof value !== "object" || Array.isArray(value)
      || !("scope" in value) || value.scope !== params.scope || !("revision" in value)) return false;
  let state: Wire.ProfileState | undefined;
  if (method === "profile_save") {
    if (!("profile_id" in params) || !("profile_id" in value) || value.profile_id !== params.profile_id) return false;
    state = params.profile?.state;
  } else {
    if (!("workflow_id" in params) || !("workflow_id" in value) || value.workflow_id !== params.workflow_id) return false;
    state = method === "workflow_archive" ? "archived" : params.workflow?.state;
  }
  if (method === "workflow_delete") return Object.keys(value).length === 3 && value.revision === "absent";
  return Object.keys(value).length === 4 && typeof value.revision === "string" && /^[0-9a-f]{64}$/.test(value.revision)
    && "state" in value && (value.state === "active" || value.state === "archived") && value.state === state;
}

function invokeWriteOnce<T>(
  method: keyof ReservedWrites,
  payload: { prepare: Wire.CoreId } | { ticket: Wire.RequestId; params: ReservedParams } | Params<Wire.StartTurnParams>,
  rememberHandoffRun?: WriteGuard["rememberHandoffRun"],
) {
  const request_id = "ticket" in payload ? payload.ticket : undefined;
  const unresolved: Wire.BridgeError = request_id ? { code: "run_unresolved", request_id } : { code: "run_unresolved" };
  const start = method === "start_turn" || method === "workflow_start";
  const control = isWorkflowControl(method);
  const config = isConfigEdit(method);
  const runWrite = isRunWrite(method);
  const strict = runWrite || config || start || control || mediaWrite(method) || method === "model_rule_save"
    || method === "update_shared_context" || method === "steer_turn" || method === "withdraw_steer";
  let pending: typeof payload | undefined = payload;
  let fallback = false;
  return invoke<T>(method, {
    [SERIALIZE_TO_IPC_FN]() {
      // Tauri serializes the same invocation again on fetch failure. The
      // empty postMessage fallback can neither reserve an ID nor submit.
      const once = pending;
      pending = undefined;
      fallback = once === undefined;
      // Keep the original fields intact until strict Rust decoding.
      if (once && "params" in once
          && (method === "profile_save" || isWorkflowWrite(method) || strict)) {
        return { ...once, params: JSON.stringify(once.params) };
      }
      return once ?? {};
    },
  }).then((result) => {
    // An empty Core receipt becomes Rust () and therefore JSON null in Tauri.
    if ((fallback && (strict || isWorkflowWrite(method) || method === "profile_save" || method === "rename_root"))
        || ((config || method === "credential_set" || method === "credential_delete") && request_id && !configReceipt(result))
        || (method === "rename_root" && request_id && result !== null)
        || ((runWrite || control || method === "withdraw_steer" || method === "update_shared_context") && request_id && result !== null)
        || (method === "steer_turn" && "ticket" in payload && !steerReceipt(result, payload.ticket, payload.params))
        || (start && "params" in payload && (!startReceipt(result)
          || ("session_id" in payload.params && payload.params.session_id !== result.tree_id)))) {
      if ("prepare" in payload) throw notSubmitted;
      throw unresolved;
    }
    return result;
  }, (error: unknown) => {
    // Preparation never carries business parameters or sends a Core frame.
    if ("prepare" in payload) throw notSubmitted;
    // Only a structured error from the original command can settle a write.
    if (!fallback && typeof error === "object" && error !== null && "code" in error && typeof error.code === "string") {
      if (!("ticket" in payload)) throw error;
      // Rust verified the start receipt, but could not verify the delivery.
      // Pin only this ticket's run and keep the write unresolved.
      if (method === "start_turn" && "handoff" in payload.params && error.code === "run_unresolved"
          && "request_id" in error && error.request_id === request_id && Object.keys(error).length === 3
          && "accepted_run_id" in error && mediaId(error.accepted_run_id)) {
        rememberHandoffRun?.(error.accepted_run_id);
        throw unresolved;
      }
      // Rust validates the closed Failure object. It cannot identify or settle a write.
      if ("failure" in error && (!("request_id" in error) || error.request_id !== request_id)
          || strict && Object.keys(error).some(key => !["code", "request_id", "failure"].includes(key))
          || (config || method === "credential_set" || method === "credential_delete" || method === "rename_root")
            && "request_id" in error && error.request_id !== request_id) {
        throw unresolved;
      }
      if (isWorkflowWrite(method) && (Object.keys(error).some(key => !["code", "request_id", "diagnostic", "failure"].includes(key))
          || "diagnostic" in error && (error.code !== "workflow_invalid"
            || !workflowDiagnostic(error.diagnostic as Wire.WorkflowDiagnostic)))) {
        throw unresolved;
      }
      if (!("request_id" in error) && (error.code === "not_connected" || error.code === "invalid_argument")) throw notSubmitted;
      if (config || method === "credential_set" || method === "credential_delete" || method === "rename_root") {
        if (!("request_id" in error) && error.code === "write_not_submitted") throw notSubmitted;
        if (!("request_id" in error) || error.request_id !== request_id || !editRefusal(method, error.code)) throw unresolved;
      }
      throw error;
    }
    throw unresolved;
  });
}

function reservedWrite<M extends keyof ReservedWrites>(
  method: M, write: WriteParams<ReservedWrites[M]>, rememberTicket?: (id: Wire.RequestId) => void,
) {
  return trackWrite(method, () => dispatchWrite(method, write, rememberTicket));
}

async function dispatchWrite<M extends keyof ReservedWrites>(
  method: M, write: WriteParams<ReservedWrites[M]>, rememberTicket?: (id: Wire.RequestId) => void,
) {
  const { params, ack, current } = write;
  const instance = ack.instance_id;
  const workflow = isWorkflowWrite(method);
  const starting = method === "workflow_start";
  const control = isWorkflowControl(method);
  const rule = method === "model_rule_save";
  const config = isConfigEdit(method);
  const steering = method === "steer_turn" || method === "withdraw_steer";
  const runWrite = isRunWrite(method);
  const sharedEdit = method === "update_shared_context";
  const recall = supportsShared(ack);
  const edit = config || method === "credential_set" || method === "credential_delete" || method === "rename_root";
  const guarded = runWrite || sharedEdit || edit || rule || workflow || starting || control || steering || method === "profile_save" || method === "profile_archive" || method === "profile_delete"
    || method === "start_turn" || mediaWrite(method);
  const authorized = () => write.ack === ack && ack.instance_id === instance && supportsMethod(ack, method)
    && (method !== "start_turn" && method !== "steer_turn" || supportsShared(ack) === recall)
    && (sharedEdit ? supportsShared(ack) : config ? configAllowed(ack, params)
      : steering ? supportsSteering(ack)
      : rule ? "draft" in params
      : starting ? "requires_image_output" in params
        && mainModelAllowed(ack, params.params)
        && (!params.requires_image_output || ack.capabilities.includes(methods.workflow_start.conditions.requires_image_output))
        && (!params.params.seed_attachment || ack.capabilities.includes(methods.workflow_start.conditions.seed_attachment))
      : method === "workflow_save" ? workflowSaveAllowed(ack, params)
      : method === "profile_save" ? profileSaveAllowed(ack, params)
      : chunkedUpload(method) ? "mime" in params && imageMime(params.mime) ? supportsImageChunked(ack) : supportsVideoInput(ack)
      : method === "start_turn" ? startAllowed(ack, params)
      : true);
  if (guarded && (!current() || !authorized())) throw notSubmitted;
  // Freeze the confirmation before yielding. The view can expire while
  // Rust reserves a single-use ID on the confirmed Core instance.
  const snapshot = structuredClone(writeParams(method, params));
  const ticket = await invokeWriteOnce<Wire.RequestId>(method, { prepare: instance });
  if (isFrozen() || !current() || (guarded && (!authorized() || typeof ticket !== "string" || !/^[0-9a-f]{32}$/.test(ticket)))
      || ((runWrite || sharedEdit || edit || rule || workflow || control || starting || steering || method === "profile_save" || method === "start_turn" || mediaWrite(method))
        && JSON.stringify(snapshot) !== JSON.stringify(writeParams(method, write.params)))) {
    throw notSubmitted;
  }
  type Receipt = M extends keyof ConfigWrites ? Wire.ConfigWriteReceipt
    : M extends keyof TemplateReceipts ? TemplateReceipts[M] : void;
  // A committed steering event can beat its receipt. Keep the original ID
  // before dispatch so even an interrupted submission can be looked up.
  if (steering) rememberTicket?.(ticket);
  write.remember?.({ origin_instance: instance, request_id: ticket, method });
  const result = invokeWriteOnce<Receipt>(method, { ticket, params: snapshot }, write.rememberHandoffRun);
  if (!guarded || edit) return result;
  return result.then((receipt) => {
    if (rule && !ruleReceipt(snapshot, receipt)
        || (workflow || method === "profile_save") && !templateReceipt(method, snapshot, receipt)) {
      throw { code: "run_unresolved", request_id: ticket } satisfies Wire.BridgeError;
    }
    if (!steering) rememberTicket?.(ticket);
    return receipt;
  }, (error: unknown) => {
    const failure = error as Wire.BridgeError | null;
    if (failure?.code === "write_not_submitted" && failure.request_id === undefined) throw notSubmitted;
    if (isRunWrite(method) || method === "workflow_supplement") {
      const code = failure?.request_id === ticket && runRefusal(method, failure.code) ? failure.code : "run_unresolved";
      throw { code, request_id: ticket } satisfies Wire.BridgeError;
    }
    const codes = sharedEdit ? sharedErrors : steering ? steeringErrors : rule ? modelRuleErrors : control ? workflowControlErrors : starting ? workflowStartErrors : workflow ? workflowWriteErrors
      : method === "media_upload_chunk" || method === "media_upload_commit" ? mediaChunkOrCommitErrors
      : method === "media_upload" || method === "media_upload_begin" ? mediaUploadErrors : method === "media_export" ? mediaExportErrors
      : method === "start_turn" ? profileStartErrors : profileWriteErrors;
    if (failure?.request_id === ticket && codes.has(failure.code)
      && (failure.code !== "resume_unavailable" || method === "start_turn" && supportsContinuity(ack) && Object.keys(failure).length === 2)) {
      if (workflow) workflowFailure(failure);
      throw { code: failure.code, request_id: ticket, ...failureField(failure) } satisfies Wire.BridgeError;
    }
    throw { code: "run_unresolved", request_id: ticket } satisfies Wire.BridgeError;
  });
}

function configAllowed(ack: Wire.Negotiated, params: ReservedParams) {
  if (!supportsMethod(ack, "config_apply")) return false;
  if ("main" in params) return providerFieldsAllowed(ack, params.provider.fields, false);
  return "ops" in params && params.ops.every(op => op.op === "add_role"
    ? params.ops.length === 1 && validBusinessId(op.role) && !["general", "explore", "web"].includes(op.role)
    : op.op === "set_mcp" || op.op === "put_mcp_server" || op.op === "delete_mcp_server" ? canManageMCP(ack)
    : op.op !== "put_provider" || providerFieldsAllowed(ack, op.fields, true));
}

function validOfficialModelId(id: string) {
  return typeof id === "string" && id.length > 0 && !/^\p{White_Space}|\p{White_Space}$|[\p{Cc}\p{Cs}\\{}]|:\/|^\//u.test(id)
    && !id.split("/").includes("..");
}

export function canConfigureACP(ack?: Wire.Negotiated) {
  return supportsMethod(ack, "config_apply");
}

function validOfficialLevels(values: string[]) {
  return Array.isArray(values) && values.length <= 32 && new Set(values).size === values.length
    && values.every(validThoughtLevel);
}

function providerFieldsAllowed(ack: Wire.Negotiated, fields: Wire.ProviderFields, patch: boolean) {
  const command = fields.acp_profile === "local-command" || "acp_args" in fields || "acp_mode" in fields
    || (patch && fields.driver === "acp" && !("acp_profile" in fields) && ("model_efforts" in fields || "supported_efforts" in fields));
  if (command && (!canConfigureACP(ack)
    || ((!patch || "driver" in fields) && fields.driver !== "acp")
    || ((!patch || "acp_profile" in fields) && fields.acp_profile !== "local-command")
    || ((!patch || "auth_mode" in fields) && fields.auth_mode !== "local")
    || ((!patch || "executable" in fields) && (!fields.executable || /[\0\p{Cs}]/u.test(fields.executable)))
    || "permission_mode" in fields
    || ("acp_args" in fields && (!Array.isArray(fields.acp_args)
      || fields.acp_args.some(arg => typeof arg !== "string" || /[\0\p{Cs}]/u.test(arg))))
    || ("acp_mode" in fields && (typeof fields.acp_mode !== "string" || !patch && !fields.acp_mode
      || /^\p{White_Space}|\p{White_Space}$|[\p{Cc}\p{Cs}]/u.test(fields.acp_mode))))) return false;
  if ("model_ids" in fields && (!Array.isArray(fields.model_ids) || fields.model_ids.length > 128
    || new Set(fields.model_ids).size !== fields.model_ids.length || !fields.model_ids.every(validOfficialModelId))) return false;
  const ids = fields.model_ids ?? (command && !patch ? ["@default"] : undefined);
  const official = command || "permission_mode" in fields || "model_ids" in fields || "model_efforts" in fields;
  if ((fields.driver === "antigravity" || "auth_mode" in fields || official)
    && !(ack?.mode === "persistent")) return false;
  if ("permission_mode" in fields && fields.permission_mode !== "full" && fields.permission_mode !== "approval") return false;
  if ("supported_efforts" in fields) {
    const levels = fields.supported_efforts;
    const managed = officialEffortDriver(fields.driver) || !command && !fields.driver
      && (official || "auth_mode" in fields || "executable" in fields);
    if (!levels || typeof levels !== "object" || Array.isArray(levels)
        || !command && fields.driver === "acp" || fields.driver === "antigravity"
        || Object.entries(levels).some(([id, values]) => !validOfficialModelId(id)
          || ids && !ids.includes(id)
          || (managed ? !validOfficialLevels(values) : !Array.isArray(values) || new Set(values).size !== values.length
            || !values.every(value => command ? validThoughtLevel(value) : typeof value === "string" && !!value && value === value.trim())))) return false;
  }
  if (!official) return true;
  if ((!patch || "driver" in fields) && (!fields.driver || !Object.hasOwn(officialPrograms, fields.driver))) return false;
  if ("type" in fields || "protocol" in fields || "options" in fields || "models" in fields) return false;
  if (!("model_efforts" in fields)) return true;
  const efforts = fields.model_efforts;
  const required = patch ? methods.config_apply.conditions["ops.fields.model_efforts"]
    : methods.config_init.conditions["provider.fields.model_efforts"];
  if ((!command && (!ack.capabilities.includes(required)
    || (fields.driver !== undefined && fields.driver !== "codex" && fields.driver !== "claude")))
    || !efforts || typeof efforts !== "object" || Array.isArray(efforts)) return false;
  const prototype = Object.getPrototypeOf(efforts);
  if (prototype !== Object.prototype && prototype !== null) return false;
  const entries = Object.entries(efforts);
  return entries.length <= 128 && entries.every(([id, effort]) =>
    (ids ? ids.includes(id) : patch && validOfficialModelId(id))
    && validThoughtLevel(effort) && (!command || (fields.supported_efforts
      ? Object.hasOwn(fields.supported_efforts, id) && fields.supported_efforts[id].includes(effort) : patch)));
}

export function config_init(write: WriteParams<Wire.ConfigInitParams>) {
  return reservedWrite("config_init", write);
}

export function config_apply(write: WriteParams<Wire.ManagedConfigApplyParams>) {
  return reservedWrite("config_apply", write);
}

export function credential_set(write: WriteParams<Wire.CredentialSetParams>) {
  return reservedWrite("credential_set", write);
}

export function credential_delete(write: WriteParams<Wire.CredentialDeleteParams>) {
  return reservedWrite("credential_delete", write);
}

export type { OfficialModelsDiscoverParams, OfficialModelsDiscoverReport, OfficialProgram, OfficialModel } from "./inspection-types";

type Inspections = {
  official_quota_read: { params: Wire.OfficialQuotaParams; report: Wire.QuotaReport };
  acp_inspect: { params: Wire.ACPInspectParams; report: Wire.ACPInspectReport };
  provider_probe: { params: Wire.ProviderProbeParams; report: Wire.ProviderProbeReport };
  provider_models_discover: { params: Wire.ProviderModelsDiscoverParams; report: Wire.ProviderModelsDiscoverReport };
  preset_models_discover: { params: Wire.PresetModelsDiscoverParams; report: Wire.PresetModelsDiscoverReport };
  model_metadata_refresh: { params: Wire.ModelMetadataRefreshParams; report: Wire.ModelMetadataRefreshReport };
  official_cli_check: { params: Wire.OfficialCLICheckParams; report: Wire.OfficialCLICheckReport };
  official_account_read: { params: Wire.OfficialAccountReadParams; report: Wire.OfficialAccountReport };
  official_cli_update_preview: { params: Wire.OfficialCLIUpdatePreviewParams; report: Wire.OfficialCLIUpdateReport };
  official_cli_update_apply: { params: Wire.OfficialCLIUpdateApplyParams; report: Wire.OfficialCLIUpdateReport };
  official_setup_check: { params: Wire.OfficialSetupCheckParams; report: Wire.OfficialSetupCheckReport };
  official_models_discover: { params: Wire.OfficialModelsDiscoverParams; report: Wire.OfficialModelsDiscoverReport };
};

type InspectionMethod = keyof Inspections;
type InspectionParams = Inspections[InspectionMethod]["params"];
export type InspectionCall<P> = Params<P> & {
  ack: Wire.Negotiated;
  // Bind the panel generation and selected target. Check again before
  // rendering, since even an expired panel can receive a final receipt.
  current: () => boolean;
  signal: AbortSignal;
};

const inspectionErrors = new Set<string>(inspectionErrorCodes);
const management = new Set<InspectionMethod>(["official_account_read", "official_quota_read", "official_cli_update_preview", "official_cli_update_apply"]);
// Mirror the read-only methods in localipc.inspectionContext and the desktop bridge.
const loggedInspections = new Set<InspectionMethod>([
  "provider_probe", "provider_models_discover", "preset_models_discover", "official_cli_check",
  "official_setup_check", "official_models_discover", "official_quota_read", "acp_inspect",
]);

function officialModelsParams(params: Wire.OfficialModelsDiscoverParams): Wire.OfficialModelsDiscoverParams {
  const { product, provider_id, expected_revision, installation_id, timeout_ms } = params;
  const digest = (id: string) => typeof id === "string" && /^[0-9a-f]{64}$/.test(id);
  if ((product !== "codex" && product !== "claude" && product !== "antigravity") ||
      Object.keys(params).some(key => !["product", "installation_id", "provider_id", "expected_revision", "timeout_ms"].includes(key)) ||
      (timeout_ms !== undefined && (!Number.isInteger(timeout_ms) || timeout_ms < 1 || timeout_ms > 10000)) ||
      (installation_id !== undefined && (!digest(installation_id) || provider_id !== undefined)) ||
      (provider_id === undefined) !== (expected_revision === undefined) ||
      (provider_id !== undefined && (typeof provider_id !== "string" || !/^[a-z][a-z0-9_-]{0,63}$/.test(provider_id))) ||
      (expected_revision !== undefined && !digest(expected_revision))) {
    throw { code: "invalid_argument" } satisfies Wire.BridgeError;
  }
  const copy: Wire.OfficialModelsDiscoverParams = { product };
  if (timeout_ms !== undefined) copy.timeout_ms = timeout_ms;
  if (installation_id !== undefined) copy.installation_id = installation_id;
  if (provider_id !== undefined && expected_revision !== undefined) {
    copy.provider_id = provider_id;
    copy.expected_revision = expected_revision;
  }
  return copy;
}

// Copy only the fields of this action before yielding to the ticket request.
function inspectionParams(method: InspectionMethod, params: InspectionParams): InspectionParams {
  if (method === "official_models_discover") {
    if (!("product" in params)) throw { code: "invalid_argument" } satisfies Wire.BridgeError;
    return officialModelsParams(params);
  }
  const options: Wire.ModelMetadataRefreshParams = {};
  if (params.timeout_ms !== undefined) options.timeout_ms = params.timeout_ms;
  if (method === "model_metadata_refresh") {
    if ("full_catalog" in params) options.full_catalog = params.full_catalog;
    return options;
  }
  if (management.has(method)) {
    const apply = method === "official_cli_update_apply";
    const fields = ["expected_revision", "timeout_ms", apply ? "plan_id" : "provider_id"];
    if (method === "official_quota_read") {
      if (!("refresh" in params) || typeof params.refresh !== "boolean") throw { code: "invalid_argument" } satisfies Wire.BridgeError;
      fields.push("refresh");
    }
    const digest = (value: unknown) => typeof value === "string" && /^[0-9a-f]{64}$/.test(value);
    const timeout = options.timeout_ms;
    if (Object.keys(params).some(key => !fields.includes(key)) || !("expected_revision" in params)
        || !digest(params.expected_revision) || timeout !== undefined && (!Number.isInteger(timeout) || timeout < 1 || timeout > (apply ? 180000 : 10000))
        || (apply ? !("plan_id" in params && digest(params.plan_id))
          : "provider_id" in params ? typeof params.provider_id !== "string" || !/^[a-z][a-z0-9_-]{0,63}$/.test(params.provider_id)
          : method !== "official_cli_update_preview")) {
      throw { code: "invalid_argument" } satisfies Wire.BridgeError;
    }
    return { ...params };
  }
  if (method === "acp_inspect") {
    if (!("workspace" in params) || Object.keys(params).some(k => !["workspace", "provider_id", "expected_revision", "timeout_ms"].includes(k))
        || typeof params.provider_id !== "string" || !/^[a-z][a-z0-9_-]{0,63}$/.test(params.provider_id)
        || typeof params.expected_revision !== "string" || !/^[0-9a-f]{64}$/.test(params.expected_revision)
        || typeof params.workspace !== "string" || !/^(?:[a-zA-Z]:[\\/]|[\\/]{2}[^\\/]+[\\/][^\\/]+)/.test(params.workspace)
        || /[\0\p{Cs}]/u.test(params.workspace) || (params.timeout_ms !== undefined
          && (!Number.isInteger(params.timeout_ms) || params.timeout_ms < 1 || params.timeout_ms > 10000))) {
      throw { code: "invalid_argument" } satisfies Wire.BridgeError;
    }
    return { ...options, provider_id: params.provider_id, expected_revision: params.expected_revision, workspace: params.workspace };
  }
  if (method === "official_setup_check") {
    const timeout = options.timeout_ms;
    if (!("product" in params) || (params.product !== "codex" && params.product !== "antigravity") ||
        Object.keys(params).some(key => key !== "product" && key !== "timeout_ms") ||
        (timeout !== undefined && (!Number.isInteger(timeout) || timeout < 1 || timeout > 10000))) {
      throw { code: "invalid_argument" } satisfies Wire.BridgeError;
    }
    return { ...options, product: params.product };
  }
  if (method === "preset_models_discover") {
    if (!("preset_id" in params) ||
        Object.keys(params).some(key => !["preset_id", "api_key", "timeout_ms"].includes(key))) {
      throw { code: "invalid_argument" } satisfies Wire.BridgeError;
    }
    return { ...options, preset_id: params.preset_id, api_key: params.api_key };
  }
  if (!("provider_id" in params) || !params.provider_id) throw { code: "invalid_argument" } satisfies Wire.BridgeError;
  const target: Wire.ProviderProbeParams & Wire.OfficialCLICheckParams = { ...options, provider_id: params.provider_id };
  if (params.expected_revision !== undefined) target.expected_revision = params.expected_revision;
  if (method === "provider_probe" && "scope" in params) target.scope = params.scope;
  if (method === "official_cli_check" && "check_upstream" in params) target.check_upstream = params.check_upstream;
  return target;
}

async function invokeInspectionOnce<T>(
  method: InspectionMethod,
  payload: { prepare: Wire.CoreId } | { ticket: Wire.RequestId; params: InspectionParams } | { cancel: Wire.RequestId },
): Promise<T> {
  const ticket = "ticket" in payload ? payload.ticket : undefined;
  let pending: typeof payload | undefined = payload;
  let fallback = false;
  try {
    const result = await invoke<T>(method, {
      [SERIALIZE_TO_IPC_FN]() {
        // A second serialization is Tauri's postMessage fallback. Its empty
        // envelope cannot prepare, submit or cancel another operation.
        const once = pending;
        pending = undefined;
        fallback = once === undefined;
        return once ?? {};
      },
    });
    if (!fallback && (!ticket || (result !== null && typeof result === "object"
        && (method === "acp_inspect" ? "protocol_version" in result : "checked_at" in result)))) {
      return result;
    }
  } catch (error: unknown) {
    const failure = error as Wire.BridgeError | null;
    if (!fallback && failure && inspectionErrors.has(failure.code) && (failure.code !== "run_unresolved" || method === "official_cli_update_apply" && ticket) &&
        (failure.request_id === undefined || failure.request_id === ticket)) {
      const code = failure.code;
      const { correlation_id } = failure;
      if (failure.failure?.check !== undefined && (method !== "official_models_discover"
          || !("ticket" in payload) || failure.request_id !== payload.ticket
          || !("product" in payload.params) || payload.params.product !== "codex"
          || ["cancelled", "deadline_exceeded", "core_closing", "instance_changed"].includes(code)
          || !codexModelCheck(failure.failure))) {
        throw { code: "protocol_error" } satisfies Wire.BridgeError;
      }
      const correlated = loggedInspections.has(method)
        && failure.request_id === ticket && typeof correlation_id === "string" && /^[0-9a-f]{32}$/.test(correlation_id);
      throw ticket ? { code, request_id: ticket, ...failureField(failure), ...(correlated && { correlation_id }) } : { code };
    }
  }
  if (ticket && (method === "model_metadata_refresh" || method === "official_cli_update_apply")) {
    throw { code: "run_unresolved", request_id: ticket } satisfies Wire.BridgeError;
  }
  throw { code: "command_failed" } satisfies Wire.BridgeError;
}

const cliVersion = /^(?:0|[1-9]\d*)(?:\.(?:0|[1-9]\d*)){2}(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$/;

function validLocalCLI(product: Wire.OfficialCLICheckReport["product"], local: Wire.LocalCLI, reference: string) {
  if (!local || typeof reference !== "string" || Object.keys(local).some(key =>
      !["state", "version", "sha256", "verification"].includes(key))) return false;
  const { state, sha256, version, verification } = local;
  if (state !== "detected" && version !== undefined) return false;
  if (product === "" || product === "acp") {
    return state === "unsupported" && sha256 === "not_applicable" && verification === undefined && !reference;
  }
  if (!["codex", "claude", "antigravity", "kimi-code"].includes(product) || !cliVersion.test(reference)) return false;
  const metadata = sha256 === "not_applicable" && (product === "codex" || product === "claude");
  switch (state) {
    case "detected":
      if (metadata) return verification === undefined && typeof version === "string" && cliVersion.test(version);
      return sha256 === "match" && version === reference && (verification === "known_sha256"
        || verification === "windows_signature" && product !== "kimi-code");
    case "missing":
    case "unsafe":
      return (metadata || sha256 === "unknown") && verification === undefined;
    case "unknown":
      if (verification !== undefined) return verification === "read_failed" && sha256 === "unknown";
      return metadata || sha256 === "unknown" || sha256 === "mismatch";
    case "unsupported":
      return sha256 === "unsupported_platform" && verification === undefined;
    default:
      return false;
  }
}

function validOfficialSetup({ product, policy, local, verified_version }: Wire.OfficialSetupCheckReport) {
  return officialSetupPolicies.includes(policy) && validLocalCLI(product, local, verified_version)
    && local.sha256 !== "not_applicable" && (local.state === "detected") === (policy !== "unchecked")
    && (policy !== "default_mode_required" || product === "antigravity");
}

function sameOfficialTarget(a: Wire.OfficialModelsDiscoverParams, b: Wire.OfficialModelsDiscoverParams) {
  return a.product === b.product && a.provider_id === b.provider_id && a.expected_revision === b.expected_revision;
}

function validOfficialModels(params: Wire.OfficialModelsDiscoverParams, report: Wire.OfficialModelsDiscoverReport) {
  if (!sameOfficialTarget(params, report) || !Array.isArray(report.programs) || report.programs.length > 32 ||
      !Array.isArray(report.models) || report.models.length > 1024 ||
      (report.state === "ok") !== (report.models.length > 0)) return false;
  if ("request_id" in report || "code" in report
      || report.failure?.check !== undefined && (report.product !== "codex" || report.state !== "failed" || !codexModelCheck(report.failure))
      || report.correlation_id !== undefined && (!codexModelFailureReport(report)
        || typeof report.correlation_id !== "string" || !/^[0-9a-f]{32}$/.test(report.correlation_id))) return false;
  if (params.installation_id !== undefined ? report.installation_id !== params.installation_id :
      report.installation_id !== undefined && report.installation_id !== report.programs[0]?.id) return false;
  const ids = new Set<string>();
  const encoder = new TextEncoder();
  const text = (s: string) => validOfficialModelId(s) && !/\p{Cf}/u.test(s) && encoder.encode(s).length <= 256;
  for (const model of report.models) {
    if (!model || !text(model.id) || /\p{White_Space}/u.test(model.id) || ids.has(model.id)
        || model.name !== undefined && !text(model.name)) return false;
    ids.add(model.id);
    const { efforts = [], default_effort } = model;
    if (!validOfficialLevels(efforts) || efforts.length && !officialEffortDriver(report.product)
        || default_effort !== undefined && !efforts.includes(default_effort)) return false;
  }
  switch (report.state) {
    case "ok":
    case "empty":
    case "signed_out":
      return !!report.installation_id && (report.state === "signed_out" || !report.failure && report.login !== "none")
        && report.programs.some(p => p.id === report.installation_id && p.state === "verified" && !!p.executable);
    case "missing":
    case "unverified":
    case "blocked":
    case "failed":
      return true;
    default:
      return false;
  }
}

// Rust checks the strict object shape and filters private data before crossing into the WebView.
function validACPReport(params: Wire.ACPInspectParams, report: Wire.ACPInspectReport) {
  if (params.provider_id !== report.provider_id || params.expected_revision !== report.expected_revision
      || !Array.isArray(report.options) || report.options.length > 1024) return false;
  const { capabilities: caps, auth_methods: auth = [], failure, reason } = report;
  if (!Array.isArray(auth) || auth.length > 1024) return false;
  if (report.state === "failed") {
    if (!failure || report.options.length || reason !== failure.code
        && !(reason === "deadline_exceeded" && failure.code === "command_failed")) return false;
    if (report.protocol_version === 0) return caps === undefined && !auth.length
      && report.agent_name === undefined && report.agent_version === undefined && report.resume_method === undefined;
    if (failure.code !== "rpc_authentication") return false;
  } else if (report.state !== "ok" || failure !== undefined || !!reason) return false;
  if (report.protocol_version !== 1 || !caps || caps.override && !caps.system_prompt
      || report.resume_method !== (caps.resume ? "session/resume" : caps.load ? "session/load" : undefined)) return false;
  const encoder = new TextEncoder();
  const text = (s: string) => validOfficialModelId(s) && !/\p{Cf}/u.test(s) && encoder.encode(s).length <= 256;
  const methods = new Set<string>();
  for (const method of auth) {
    if (!method || !text(method.id) || methods.has(method.id) || !text(method.name) || !text(method.type)) return false;
    methods.add(method.id);
  }
  const ids = new Set<string>();
  return (report.agent_name === undefined || text(report.agent_name))
    && (report.agent_version === undefined || text(report.agent_version))
    && report.options.every(option => {
      if (!option || !text(option.id) || ids.has(option.id) || !text(option.name)
          || option.category !== undefined && !text(option.category)
          || !Array.isArray(option.values) || !option.values.length || option.values.length > 1024) return false;
      if (option.type === "boolean") {
        if (option.values.length !== 2 || option.values[0]?.value !== "true" || option.values[1]?.value !== "false") return false;
      } else if (option.type === "legacy") {
        if (option.id !== option.category || option.id !== "model" && option.id !== "mode") return false;
      } else if (option.type !== "select") return false;
      ids.add(option.id);
      const values = new Set<string>();
      for (const v of option.values) {
        if (!v || !text(v.value) || values.has(v.value) || !text(v.name)) return false;
        values.add(v.value);
      }
      return values.has(option.current_value);
    });
}

function checkInspectionReport(
  method: InspectionMethod,
  params: InspectionParams,
  report: Inspections[InspectionMethod]["report"],
  ticket: Wire.RequestId,
) {
  if (management.has(method)) {
    // Rust validates the closed report shape. Match the exact submitted target,
    // including an omitted ID for a batch and the single-use plan for apply.
    if ("saved_revision" in report && "expected_revision" in params && report.saved_revision === params.expected_revision) {
      if (method === "official_quota_read") {
        if ("refresh" in params && "groups" in report && validQuota(report, params)) return;
      } else if (method === "official_cli_update_apply") {
        if ("plan_id" in report && "plan_id" in params && params.plan_id === report.plan_id) return;
      } else if (report.provider_id === ("provider_id" in params ? params.provider_id : undefined) &&
          (method === "official_account_read" ? "auth_type" in report : "plan_id" in report)) return;
    }
    throw { code: method === "official_cli_update_apply" ? "run_unresolved" : "protocol_error", request_id: ticket } satisfies Wire.BridgeError;
  }
  if (method === "acp_inspect") {
    if (!("workspace" in params) || !("protocol_version" in report) || !validACPReport(params, report)) {
      throw { code: "protocol_error" } satisfies Wire.BridgeError;
    }
    return;
  }
  if (method === "official_models_discover") {
    if (!("product" in params) || !("programs" in report) || !validOfficialModels(params, report)) {
      throw { code: "protocol_error" } satisfies Wire.BridgeError;
    }
    return;
  }
  if ("product" in params) {
    if (!("policy" in report) || report.product !== params.product || !validOfficialSetup(report)) {
      throw { code: "protocol_error" } satisfies Wire.BridgeError;
    }
    return;
  }
  if ("preset_id" in params) {
    if (!("preset_id" in report) || report.preset_id !== params.preset_id ||
        report.ids.some(id => id.includes(params.api_key))) {
      throw { code: "protocol_error" } satisfies Wire.BridgeError;
    }
    return;
  }
  if ("provider_id" in params) {
    if (!("saved_revision" in report) || report.provider_id !== params.provider_id ||
        (params.expected_revision !== undefined && report.saved_revision !== params.expected_revision)) {
      throw { code: "protocol_error" } satisfies Wire.BridgeError;
    }
    return;
  }
  // Only a definite cache outcome can settle a submitted refresh.
  if ("cache" in report && Number.isSafeInteger(report.model_count) && report.model_count > 0) {
    if (report.cache === "stored" && report.effective_for === "next_snapshot" && report.reason === undefined) return;
    if (report.cache === "unchanged" && report.effective_for === "none" &&
        (report.reason === "catalog_too_small" || report.reason === "cache_write_failed")) return;
  }
  throw { code: "run_unresolved", request_id: ticket } satisfies Wire.BridgeError;
}

async function inspect<M extends InspectionMethod>(
  method: M,
  call: InspectionCall<Inspections[M]["params"]>,
): Promise<Inspections[M]["report"]> {
  const { ack, current, signal } = call;
  const instance = ack.instance_id;
  if (signal.aborted || !current()) throw { code: "cancelled" } satisfies Wire.BridgeError;
  const allowed = () => supportsMethod(ack, method) &&
    (method !== "acp_inspect" || canConfigureACP(ack)) &&
    (method !== "official_models_discover" && !management.has(method) ||
      (supportsMethod(ack, "config_apply")));
  if (!allowed()) {
    throw { code: "unsupported_command" } satisfies Wire.BridgeError;
  }
  const params = inspectionParams(method, call.params);
  if ("provider_id" in params && supportsMethod(ack, "config_apply") && !params.expected_revision?.trim()) {
    throw { code: "invalid_argument" } satisfies Wire.BridgeError;
  }
  const ticket = await invokeInspectionOnce<Wire.RequestId>(method, { prepare: instance });
  if (typeof ticket !== "string" || !/^[A-Za-z0-9_.:-]{1,64}$/.test(ticket)) {
    throw { code: "protocol_error" } satisfies Wire.BridgeError;
  }
  const cancel = () => {
    void invokeInspectionOnce<void>(method, { cancel: ticket }).catch(() => {});
  };
  const expired = () => {
    if (signal.aborted || call.ack !== ack || ack.instance_id !== instance || !allowed() || !current()) return true;
    const selected: InspectionParams = call.params;
    if (management.has(method)) {
      if ("refresh" in params && (!("refresh" in selected) || params.refresh !== selected.refresh)) return true;
      return !("expected_revision" in params && "expected_revision" in selected) || params.expected_revision !== selected.expected_revision
        || ("plan_id" in params ? !("plan_id" in selected) || params.plan_id !== selected.plan_id
          : ("provider_id" in params ? params.provider_id : undefined) !== ("provider_id" in selected ? selected.provider_id : undefined));
    }
    if ("workspace" in params && (!("workspace" in selected) || selected.workspace !== params.workspace)) return true;
    if ("product" in params) {
      if (!("product" in selected) || !sameOfficialTarget(params, selected)) return true;
      return ("installation_id" in selected ? selected.installation_id : undefined) !==
        ("installation_id" in params ? params.installation_id : undefined);
    }
    if ("preset_id" in params) {
      return !("preset_id" in selected) || selected.preset_id !== params.preset_id || selected.api_key !== params.api_key;
    }
    return "provider_id" in params && (!("provider_id" in selected) ||
      selected.provider_id !== params.provider_id || selected.expected_revision !== params.expected_revision);
  };
  if (expired()) {
    cancel();
    throw { code: "cancelled" } satisfies Wire.BridgeError;
  }
  signal.addEventListener("abort", cancel, { once: true });
  try {
    // Cancellation only closes this ticket's connection. Await the original
    // result even on abort: a refresh or installation may have completed.
    const report = await invokeInspectionOnce<Inspections[M]["report"]>(method, { ticket, params });
    if (method !== "model_metadata_refresh" && method !== "official_cli_update_apply" && expired()) {
      throw { code: "cancelled" } satisfies Wire.BridgeError;
    }
    checkInspectionReport(method, params, report, ticket);
    return report;
  } catch (error) {
    // A command error can arrive after a change of target just like a report.
    if (method === "official_models_discover" && "product" in params && params.product === "codex" && expired()) {
      throw { code: "cancelled" } satisfies Wire.BridgeError;
    }
    throw error;
  } finally {
    signal.removeEventListener("abort", cancel);
  }
}

export function provider_probe(call: InspectionCall<Wire.ProviderProbeParams>) {
  return inspect("provider_probe", call);
}

export function official_account_read(call: InspectionCall<Wire.OfficialAccountReadParams>) {
  return inspect("official_account_read", call);
}

export function official_quota_read(call: InspectionCall<Wire.OfficialQuotaParams>) {
  return inspect("official_quota_read", call);
}

export function official_cli_update_preview(call: InspectionCall<Wire.OfficialCLIUpdatePreviewParams>) {
  return inspect("official_cli_update_preview", call);
}

export function official_cli_update_apply(call: InspectionCall<Wire.OfficialCLIUpdateApplyParams>) {
  return trackWrite("official_cli_update_apply", () => inspect("official_cli_update_apply", call));
}

export function provider_models_discover(call: InspectionCall<Wire.ProviderModelsDiscoverParams>) {
  return inspect("provider_models_discover", call);
}

export function preset_models_discover(call: InspectionCall<Wire.PresetModelsDiscoverParams>) {
  return inspect("preset_models_discover", call);
}

export function model_metadata_refresh(call: InspectionCall<Wire.ModelMetadataRefreshParams>) {
  return trackWrite("model_metadata_refresh", () => inspect("model_metadata_refresh", call));
}

export function official_setup_check(call: InspectionCall<Wire.OfficialSetupCheckParams>): Promise<Wire.OfficialSetupCheckReport> {
  return inspect("official_setup_check", call);
}

// Reuse only explicit, checked observations. Never start an ACP process
// to inspect a draft. The live session negotiates its own capabilities.
const acpImages = new WeakMap<Wire.Negotiated, Map<string, { revision: string; image: boolean }>>();

export function observedImageInput(ack: Wire.Negotiated, workspace: string, provider: string, revision: string) {
  const observation = acpImages.get(ack)?.get(JSON.stringify([workspace, provider]));
  return observation?.revision === revision ? observation.image : undefined;
}

export function observeACPImages(ack: Wire.Negotiated, workspace: string, report: Wire.ACPInspectReport) {
  const key = JSON.stringify([workspace, report.provider_id]);
  const byTarget = acpImages.get(ack) ?? new Map();
  const image = report.capabilities?.image;
  if (image === undefined) byTarget.delete(key);
  else byTarget.set(key, { revision: report.expected_revision, image });
  acpImages.set(ack, byTarget);
}

export function acp_inspect(call: InspectionCall<Wire.ACPInspectParams>) {
  return inspect("acp_inspect", call);
}

export function official_models_discover(call: InspectionCall<Wire.OfficialModelsDiscoverParams>): Promise<Wire.OfficialModelsDiscoverReport> {
  return inspect("official_models_discover", call);
}

export async function official_cli_check(call: InspectionCall<Wire.OfficialCLICheckParams>) {
  const report = await inspect("official_cli_check", call);
  const { product, local, verified_version, compatibility } = report;
  const expected = local?.state !== "detected" ? "unknown" : local.version !== verified_version ? "unverified"
    : local.sha256 === "match" ? "verified" : "unknown";
  if (!validLocalCLI(product, local, verified_version) || compatibility !== expected) {
    throw { code: "protocol_error" } satisfies Wire.BridgeError;
  }
  return report;
}

const profileErrors = new Set<string>(profileErrorCodes);
// Local connection and argument failures cannot settle a submitted write.
const localWriteErrors = new Set([
  "invalid_argument", "not_connected", "closed", "transport_error", "slow_consumer", "random_failed",
]);
const profileWriteErrors = new Set<string>(profileWriteErrorCodes);
const modelRuleErrors = new Set<string>([...profileStartErrorCodes, "config_conflict"]);
const profileStartErrors = new Set<string>(profileStartErrorCodes);
const sharedErrors = new Set([...profileStartErrors, "invalid_cursor", "invalid_path", "head_conflict", "permission_denied"]);
const mediaUploadErrors = new Set<string>(mediaUploadErrorCodes);
const mediaChunkOrCommitErrors = new Set<string>(mediaChunkOrCommitErrorCodes);
const mediaExportErrors = new Set<string>(mediaExportErrorCodes);

function failureField(error: Wire.BridgeError) {
  return error.failure && { failure: error.failure };
}

function profileFailure(error: unknown): never {
  const failure = error as Wire.BridgeError | null;
  if (!failure || !profileErrors.has(failure.code)) throw { code: "command_failed" } satisfies Wire.BridgeError;
  const { code, request_id } = failure;
  throw typeof request_id === "string" && /^[0-9a-f]{32}$/.test(request_id) ? { code, request_id, ...failureField(failure) } : { code };
}

export function profiles_list({ params }: Params<Wire.ProfilesListParams>) {
  return invoke<Wire.ProfilesListResult>("profiles_list", { params }).catch(profileFailure);
}

export function profile_get({ params }: Params<Wire.ProfileGetParams>) {
  return invoke<Wire.ProfileGetResult>("profile_get", { params }).catch(profileFailure);
}

export function profile_save(write: WriteParams<Wire.ProfileSaveParams>) {
  return reservedWrite("profile_save", write);
}

export function profile_archive(write: WriteParams<Wire.ProfileArchiveParams>) {
  return reservedWrite("profile_archive", write);
}

export function profile_delete(write: WriteParams<Wire.ProfileDeleteParams>) {
  return reservedWrite("profile_delete", write);
}

export async function profile_preflight({ params }: Params<Wire.ProfilePreflightParams>) {
  if ("include_budget" in params && typeof params.include_budget !== "boolean") throw { code: "invalid_argument" };
  const includeBudget = params.include_budget;
  const result = await invoke<Wire.ProfilePreflightResult>("profile_preflight", {
    params: JSON.stringify(withPromptLanguage(params)),
  }).catch(profileFailure);
  if ("budget" in result && (!includeBudget || !validModelBudget(result.budget) || result.state === "blocked"
      || (result.selection ? result.selection.driver !== "native" : result.reason !== "parent_required"))) {
    throw { code: "protocol_error" } satisfies Wire.BridgeError;
  }
  return result;
}

const workflowErrors = new Set<string>(workflowErrorCodes);
const workflowWriteErrors = new Set<string>(workflowErrorCodes.filter((code) => !localWriteErrors.has(code)));
const workflowStartErrors = new Set([...profileStartErrors, ...workflowWriteErrors, "invalid_media"]);
const workflowControlErrors = new Set([...workflowStartErrors, "workflow_decision_conflict"]);

function workflowDiagnostic(value: Wire.WorkflowDiagnostic | undefined): Wire.WorkflowDiagnostic | undefined {
  if (!value || typeof value !== "object" || Array.isArray(value)
      || Object.keys(value).some((key) => !["field", "reason", "node_id", "edge_id"].includes(key))) return;
  const { field, reason, node_id, edge_id } = value;
  if (!workflowDiagnosticFields.includes(field) || !workflowDiagnosticReasons.includes(reason)) return;
  if (node_id !== undefined) {
    if (edge_id !== undefined || !validBusinessId(node_id)) return;
    return { field, reason, node_id };
  }
  if (edge_id !== undefined) {
    if (!validBusinessId(edge_id)) return;
    return { field, reason, edge_id };
  }
  return { field, reason };
}

function workflowFailure(error: unknown): never {
  const failure = error as Wire.BridgeError | null;
  if (!failure || !workflowErrors.has(failure.code)) throw { code: "command_failed" } satisfies Wire.BridgeError;
  const { code, request_id } = failure;
  // Rust routes the reply to this call and supplies the locally generated ID.
  if (typeof request_id !== "string" || !/^[0-9a-f]{32}$/.test(request_id)) throw { code };
  const diagnostic = code === "workflow_invalid" ? workflowDiagnostic(failure.diagnostic) : undefined;
  throw { code, request_id, ...(diagnostic && { diagnostic }), ...failureField(failure) };
}

export function workflows_list({ params }: Params<Wire.WorkflowsListParams>) {
  return invoke<Wire.WorkflowsListResult>("workflows_list", { params }).catch(workflowFailure);
}

export async function workflow_get({ params }: Params<Wire.WorkflowGetParams>) {
  const result = await invoke<Wire.WorkflowGetResult>("workflow_get", { params }).catch(workflowFailure);
  if (!Array.isArray(result?.workflow?.nodes) || !result.workflow.nodes.every(validNodeModel)) {
    throw { code: "protocol_error" } satisfies Wire.BridgeError;
  }
  return result;
}

export function workflow_save(write: WriteParams<Wire.WorkflowSaveParams>): Promise<Wire.WorkflowSaveReceipt> {
  return reservedWrite("workflow_save", write);
}

export function workflow_archive(write: WriteParams<Wire.WorkflowArchiveParams>): Promise<Wire.WorkflowArchiveReceipt> {
  return reservedWrite("workflow_archive", write);
}

export function workflow_delete(write: WriteParams<Wire.WorkflowDeleteParams>): Promise<Wire.WorkflowDeleteReceipt> {
  return reservedWrite("workflow_delete", write);
}

export async function workflow_start(
  write: WriteParams<Wire.WorkflowStartParams> & { requiresImageOutput: boolean }, rememberTicket?: (id: Wire.RequestId) => void,
): Promise<Wire.StartTurnResult> {
  const { params } = write;
  if (!write.ack || typeof write.current !== "function" || !params?.workflow_ref || !validBusinessId(params.workflow_ref.workflow_id)
      || Object.keys(params).some(key => !["workspace", "workflow_ref", "input", "main_model", "seed_attachment", "prompt_language",
        "permission_intents", "share_task_reports", "review_sharing", "accepted_permission_digest", "strict_acceptance"].includes(key))
      || ("strict_acceptance" in params && typeof params.strict_acceptance !== "boolean")
      || !validWorkflowPermissions(params)
      || !!params.accepted_permission_digest !== !!(params.share_task_reports || params.review_sharing || params.permission_intents?.length)
      || ("seed_attachment" in params && (!params.seed_attachment
        || !validBusinessId(params.seed_attachment.port_id) || !mediaId(params.seed_attachment.media_id)))
      || Object.keys(params.workflow_ref).some(key => !["scope", "workflow_id", "revision"].includes(key))) {
    throw notSubmitted;
  }
  // The guard travels only to Rust, which rechecks it on receipt recovery.
  return reservedWrite("workflow_start", {
    ack: write.ack, current: write.current, params: { params, requires_image_output: write.requiresImageOutput },
    ...(write.remember && { remember: write.remember }),
  }, rememberTicket);
}

export function workflow_decide(write: WriteParams<Wire.WorkflowDecideParams>): Promise<void> {
  return reservedWrite("workflow_decide", write);
}

export function workflow_resolve_run(write: WriteParams<Wire.WorkflowResolveRunParams>): Promise<void> {
  return reservedWrite("workflow_resolve_run", write);
}

export async function workflow_supplement(write: WriteParams<Wire.WorkflowSupplementParams>): Promise<void> {
  if (!validWorkflowSupplement(write.params)) throw notSubmitted;
  return reservedWrite("workflow_supplement", write);
}

export async function workflow_preflight({
  params, expected_node_ids, ack,
}: Params<Wire.WorkflowPreflightParams> & { ack: Wire.Negotiated; expected_node_ids: readonly Wire.WorkflowId[] }) {
  // Snapshot the saved revision and expected IDs before yielding. The IDs stay in the WebView.
  if (!supportsMethod(ack, "workflow_preflight")) {
    throw { code: "unsupported_command" } satisfies Wire.BridgeError;
  }
  if (!mainModelAllowed(ack, params) || !params.workflow_ref || !validBusinessId(params.workflow_ref.workflow_id)
      || "include_budget" in params && typeof params.include_budget !== "boolean"
      || Object.keys(params).some(k => !["workspace", "workflow_ref", "main_model", "prompt_language", "permission_intents", "share_task_reports", "review_sharing", "include_budget"].includes(k))
      || !Array.isArray(expected_node_ids) || expected_node_ids.length < 1 || expected_node_ids.length > 64) {
    throw { code: "invalid_argument" } satisfies Wire.BridgeError;
  }
  const remaining = new Set<Wire.WorkflowId>();
  for (const id of expected_node_ids) {
    if (!validBusinessId(id) || remaining.has(id)) {
      throw { code: "invalid_argument" } satisfies Wire.BridgeError;
    }
    remaining.add(id);
  }
  if (!validWorkflowPermissions(params, remaining)) throw { code: "invalid_argument" } satisfies Wire.BridgeError;
  const request = structuredClone(withPromptLanguage(params));
  const { workflow_ref } = request;
  const result = await invoke<Wire.WorkflowPreflightResult>("workflow_preflight", {
    params: JSON.stringify(request),
  }).catch(workflowFailure);
  const ref = result?.workflow_ref;
  if (!ref || Object.keys(ref).length !== 3 || ref.scope !== workflow_ref.scope || ref.workflow_id !== workflow_ref.workflow_id
      || result.basis !== "running" && result.basis !== "prospective"
      || Object.keys(result).some(k => !["workflow_ref", "basis", "nodes", "permission_plan"].includes(k))
      || ref.revision !== workflow_ref.revision || !Array.isArray(result.nodes)
      || result.nodes.length !== remaining.size) {
    throw { code: "protocol_error" } satisfies Wire.BridgeError;
  }
  for (const node of result.nodes) {
    if (!remaining.delete(node?.node_id) || !validWorkflowPreflightNode(node, request.include_budget)) {
      throw { code: "protocol_error" } satisfies Wire.BridgeError;
    }
  }
  if (!validPermissionPlan(request, result)) throw { code: "protocol_error" } satisfies Wire.BridgeError;
  return result;
}

const workflowViewErrors = new Set<string>(workflowViewErrorCodes);
let workflowPage: string | undefined;
let workflowOrder = 0;

function workflowViewFailure(error: unknown): never {
  const failure = error as Wire.BridgeError | null;
  if (!failure || !workflowViewErrors.has(failure.code)) throw { code: "command_failed" } satisfies Wire.WorkflowViewError;
  const { code, request_id } = failure;
  throw typeof request_id === "string" && /^[0-9a-f]{32}$/.test(request_id) ? { code, request_id } : { code };
}

// Read one page at a time. The caller publishes only a complete graph for
// this view generation and instance, including every declared node and edge.
export async function workflow_view({
  expected_instance, params,
}: Params<Wire.WorkflowViewParams> & { expected_instance: Wire.CoreId }) {
  const order = ++workflowOrder;
  const payload = streamOnce({ expected_instance, params: { ...params } });
  workflowPage ??= await invoke<string>("workflow_view", {}, {
    headers: { "x-starscode-workflow-open": "prepare" },
  }).catch(workflowViewFailure);
  if (order !== workflowOrder) throw { code: "subscription_closed" } satisfies Wire.WorkflowViewError;
  return invoke<Wire.WorkflowPage>("workflow_view", payload, {
    headers: { "x-starscode-workflow-open": `${workflowPage}:${order}` },
  }).catch(workflowViewFailure);
}

// Bind a fresh Channel before opening. Keep the returned logical ID for
// unsubscribe, including a late open. Boundaries and deltas can arrive first.
// After a gap, carry ended.reconnect_available through the replacement read.
export async function workflow_subscribe({
  expected_instance, params, frames, allow_reconnect = true,
}: Params<Wire.WorkflowSubscribeParams> & {
  expected_instance: Wire.CoreId;
  frames: Channel<Wire.WorkflowFrame>;
  allow_reconnect?: boolean;
}) {
  if (!workflowPage) throw { code: "invalid_cursor" } satisfies Wire.WorkflowViewError;
  const order = ++workflowOrder;
  const payload = streamOnce({ expected_instance, params: { ...params }, frames, allow_reconnect });
  return invoke<Wire.RequestId>("workflow_subscribe", payload, {
    headers: { "x-starscode-workflow-open": `${workflowPage}:${order}` },
  }).catch(workflowViewFailure);
}

// Confirm a complete delta only, with its own physical ID and graph cursor.
export function workflow_applied({
  subscription_id, state_seq,
}: { subscription_id: Wire.RequestId; state_seq: Wire.Sequence }) {
  return invoke<void>("workflow_applied", streamOnce({ subscription_id, state_seq })).catch(workflowViewFailure);
}

// Install the handler on a fresh channel before opening. Keep the returned ID
// for unsubscribe even if a reconnect changes the ID carried by later frames.
export function subscribe_open({
  params,
  subscription_frame,
}: Params<Wire.SubscribeParams> & { subscription_frame: Channel<Wire.SubscriptionFrame> }) {
  return invoke<Wire.RequestId>("subscribe_open", { params, subscription_frame });
}

// Only confirm a fully applied batch or snapshot on its originating wire.
export function subscribe_applied({
  subscription_id,
  seq,
}: Wire.SubscribeApplied) {
  return invoke<void>("subscribe_applied", { subscription_id, seq });
}

export function unsubscribe({ subscription_id }: { subscription_id: Wire.RequestId }) {
  return invoke<void>("unsubscribe", { subscription_id });
}

const logsErrors = new Set<string>(logsErrorCodes);
let logsPage: string | undefined;
let logsOpenOrder = 0;

function logsFailure(error: unknown): never {
  if (typeof error === "object" && error !== null && "code" in error &&
      typeof error.code === "string" && logsErrors.has(error.code)) {
    throw { code: error.code };
  }
  throw { code: "command_failed" } satisfies Wire.LogsError;
}

function streamOnce(payload: object) {
  let sent = false;
  return {
    [SERIALIZE_TO_IPC_FN]() {
      if (sent) return {};
      sent = true;
      return payload;
    },
  };
}

// Use a fresh Channel with its handler installed. A push can beat the receipt.
export async function logs_subscribe({
  expected_instance, filter, frames,
}: { expected_instance: Wire.CoreId; filter: Wire.LogsFilter; frames: Channel<Wire.LogsFrame> }) {
  // Assign the order before yielding. Both the fetch and its empty fallback
  // must identify the same Rust page, even across a reload on the same Core.
  const order = ++logsOpenOrder;
  const payload = streamOnce({ expected_instance, filter: { ...filter }, frames });
  logsPage ??= await invoke<string>("logs_subscribe", {}, {
    headers: { "x-starscode-logs-open": "prepare" },
  }).catch(logsFailure);
  return invoke<Wire.LogsSubscription>("logs_subscribe", payload, {
    headers: { "x-starscode-logs-open": `${logsPage}:${order}` },
  }).catch(logsFailure);
}

type LogsOwner = { subscription_id: Wire.RequestId };

export function logs_query({ subscription_id, params }: LogsOwner & Params<Wire.LogsQueryParams>) {
  return invoke<Wire.LogsPage>("logs_query", streamOnce({ subscription_id, params })).catch(logsFailure);
}

// Confirm only an applied push, using entry.seq or the gap's inclusive to_seq.
export function logs_applied({ subscription_id, seq }: LogsOwner & { seq: Wire.Sequence }) {
  return invoke<void>("logs_applied", streamOnce({ subscription_id, seq })).catch(logsFailure);
}

export function logs_unsubscribe({ subscription_id }: LogsOwner) {
  // Retiring the same ID twice is safe, including on a transport fallback.
  return invoke<void>("logs_unsubscribe", { subscription_id }).catch(logsFailure);
}

function mediaId(id: unknown): id is Wire.CoreId {
  return typeof id === "string" && /^[0-9a-f]{32}$/.test(id);
}

export async function media_upload(
  write: WriteParams<Wire.MediaUploadParams>, expected: Pick<Wire.MediaUploadResult, "mime" | "bytes" | "sha256">,
) {
  if (!imageMime(expected.mime) || write.params.mime !== expected.mime || !Number.isInteger(expected.bytes)
      || expected.bytes < 1 || expected.bytes > inlineImageBytes) throw notSubmitted;
  let request_id = "";
  const result = await reservedWrite("media_upload", write, id => { request_id = id; });
  if (!result || !mediaId(result.media_id) || Object.keys(result).length !== 4
      || result.mime !== expected.mime || result.bytes !== expected.bytes || result.sha256 !== expected.sha256) {
    throw { code: "run_unresolved", request_id } satisfies Wire.BridgeError;
  }
  return result;
}

export async function media_upload_begin(write: WriteParams<Wire.MediaUploadBeginParams>) {
  const { bytes, mime, sha256 } = write.params;
  if (!Number.isInteger(bytes) || bytes < 1 || bytes > (imageMime(mime) ? maxImageBytes : videoMime(mime) ? maxVideoBytes : 0)
      || !/^[0-9a-f]{64}$/.test(sha256)) throw notSubmitted;
  let request_id = "";
  const result = await reservedWrite("media_upload_begin", write, id => { request_id = id; });
  if (!result || Object.keys(result).length !== 2 || !mediaId(result.upload_id) || result.next_offset !== 0) {
    throw { code: "run_unresolved", request_id } satisfies Wire.BridgeError;
  }
  return result;
}

export async function media_upload_chunk(write: WriteParams<Wire.MediaUploadChunkParams>, total: number) {
  const { offset, upload_id, data_b64, mime } = write.params;
  const size = data_b64.length / 4 * 3 - (data_b64.endsWith("==") ? 2 : data_b64.endsWith("=") ? 1 : 0);
  const end = offset + size;
  if (!mediaId(upload_id) || !Number.isInteger(total) || total > (mime ? maxImageBytes : maxVideoBytes)
      || "mime" in write.params && !imageMime(mime) || !Number.isInteger(offset)
      || !Number.isInteger(size) || size < 1 || size > mediaChunkBytes || offset < 0 || end > total
      || !mime && (offset % mediaChunkBytes || size !== Math.min(mediaChunkBytes, total - offset))) {
    throw notSubmitted;
  }
  let request_id = "";
  const result = await reservedWrite("media_upload_chunk", write, id => { request_id = id; });
  if (!result || Object.keys(result).length !== 1 || result.next_offset !== end) {
    throw { code: "run_unresolved", request_id } satisfies Wire.BridgeError;
  }
  return result;
}

export async function media_upload_commit(write: WriteParams<Wire.MediaUploadCommitParams>, expected: Wire.MediaMetadata) {
  const { upload_id } = write.params;
  const video = videoMime(expected.mime);
  if (!mediaId(upload_id) || (video ? "mime" in write.params : write.params.mime !== expected.mime)) throw notSubmitted;
  let request_id = "";
  const result = await reservedWrite("media_upload_commit", write, id => { request_id = id; });
  if (!result || Object.keys(result).length !== 5 || !mediaId(result.media_id) || result.media_id === upload_id
      || result.mime !== expected.mime || result.bytes !== expected.bytes || result.sha256 !== expected.sha256
      || (video ? !result.duration_ms || !Number.isInteger(result.duration_ms) || result.duration_ms < 1 || result.duration_ms > 60000
        : result.upload_id !== upload_id)) {
    throw { code: "run_unresolved", request_id } satisfies Wire.BridgeError;
  }
  return result;
}

export async function media_stat({ params, ack, current }: WriteParams<Wire.MediaStatParams>, expected: Wire.MediaReceipt) {
  const video = videoMime(expected.mime);
  if (!current() || !supportsMethod(ack, "media_stat")
      || (video && !supportsVideoInput(ack))) throw notSubmitted;
  const payload = { expected_instance: ack.instance_id, params: JSON.stringify(params) };
  const result = await readOnce<Wire.MediaStatResult>("media_stat", payload).catch(profileFailure);
  if (!current()) throw notSubmitted;
  const treeMatches = result?.tree_id === params.tree_id
    || result?.state === "staged" && result.tree_id === undefined;
  if (!result || result.media_id !== params.media_id || !treeMatches
      || !/^[0-9a-f]{64}$/.test(result.workspace_key) || !["staged", "bound"].includes(result.state)
      || result.mime !== expected.mime || result.duration_ms !== expected.duration_ms
      || (result.state === "bound" && !result.tree_id)
      || Object.keys(result).length !== (result.tree_id ? 7 : 6) + Number(video)) {
    throw { code: "invalid_result" } satisfies Wire.BridgeError;
  }
  return result;
}

export async function media_read({ params, ack, current }: WriteParams<Wire.MediaReadParams>, ref: Wire.MediaRef) {
  if (!current() || !supportsMethod(ack, "media_read")
      || params.media_id !== ref.media_id || params.tree_id !== ref.tree_id || videoMime(ref.mime) && !supportsVideoInput(ack)) throw notSubmitted;
  const payload = { expected_instance: ack.instance_id, params: JSON.stringify(params) };
  const result = await readOnce<Wire.MediaReadResult>("media_read", payload).catch(profileFailure);
  if (!current()) throw notSubmitted;
  return result;
}

export async function media_export(write: WriteParams<Wire.MediaExportParams>, ref: Wire.MediaRef) {
  if (videoMime(ref.mime) || write.params.tree_id !== ref.tree_id || write.params.media_id !== ref.media_id) throw notSubmitted;
  let request_id = "";
  const result = await reservedWrite("media_export", write, id => { request_id = id; });
  if (!result || Object.keys(result).length !== 3 || result.media_id !== ref.media_id
      || result.bytes !== ref.bytes || result.sha256 !== ref.sha256) {
    throw { code: "run_unresolved", request_id } satisfies Wire.BridgeError;
  }
  return request_id;
}

function validAttachments(items: Wire.MediaAttachment[] | undefined) {
  if (!Array.isArray(items) || items.length < 1 || items.length > maxImages) return false;
  const seen = new Set<Wire.CoreId>();
  for (const item of items) {
    if (!mediaId(item?.media_id) || Object.keys(item).length !== 1 || seen.has(item.media_id)) return false;
    seen.add(item.media_id);
  }
  return true;
}

export async function start_turn(
  write: WriteParams<Wire.StartTurnParams>,
): Promise<Wire.StartTurnResult> {
  const { params } = write;
  if (!params || typeof params !== "object" || "prepare" in write || "ticket" in write
      || !write.ack || typeof write.current !== "function" || !write.current()) throw notSubmitted;
  if (!startAllowed(write.ack, params)) throw notSubmitted;
  if (typeof params.input !== "string" || new TextEncoder().encode(params.input).length > maxInputBytes) throw notSubmitted;
  if ("role" in params && (params.role === "web" || !validBusinessId(params.role))) throw notSubmitted;
  if ("effort" in params && !params.effort) throw notSubmitted;
  if (params.driver === "antigravity" && params.attachments) throw notSubmitted;
  if ("handoff" in params) {
    const h = params.handoff;
    if (h.context) {
      const digest = await questionDigest(params.input);
      if (h.context.input_bytes !== digest.input_bytes || h.context.input_sha256 !== digest.input_sha256 || !write.current()) throw notSubmitted;
    }
  }
  if (("profile_ref" in params && (!params.profile_ref || params.handoff))
    || ("attachments" in params && (!validAttachments(params.attachments) || params.handoff))) throw notSubmitted;
  return reservedWrite("start_turn", write);
}

export function cancel_run(write: WriteParams<Wire.RunParams>): Promise<void> {
  return reservedWrite("cancel_run", write);
}

export function cancel_task(write: WriteParams<Wire.CancelTaskParams>): Promise<void> {
  return reservedWrite("cancel_task", write);
}

export function get_interaction({ params }: Params<Wire.InteractionParams>) {
  return readOnce<Wire.InteractionDetail>("get_interaction", { params: JSON.stringify(params) }).catch(profileFailure);
}

export function answer_approval(write: WriteParams<Wire.ApprovalParams>): Promise<void> {
  return reservedWrite("answer_approval", write);
}

export function answer_question(write: WriteParams<Wire.QuestionParams>): Promise<void> {
  return reservedWrite("answer_question", write);
}

async function handoffRead<T>(method: "read_shared_context" | "prepare_handoff" | "get_turn_handoff", params: object, ack: Wire.Negotiated) {
  try {
    return await readOnce<T>(method, { expected_instance: ack.instance_id, params: JSON.stringify(params) });
  } catch (error) {
    const problem = error as Wire.BridgeError | null;
    if (problem && (sharedErrors.has(problem.code) || profileErrors.has(problem.code))) {
      throw { code: problem.code, ...failureField(problem) } satisfies Wire.BridgeError;
    }
    throw { code: "command_failed" } satisfies Wire.BridgeError;
  }
}

export async function read_task_notebook({ params, ack, current }: WriteParams<Wire.ReadTaskNotebookParams>) {
  if (!current() || !supportsMethod(ack, "read_task_notebook")) throw { code: "unsupported_command" };
  const query = { ...params };
  if (!validNotebookQuery(query)) throw { code: "invalid_argument" };
  const page = await readOnce<Wire.TaskNotebookPage>("read_task_notebook", {
    expected_instance: ack.instance_id, params: JSON.stringify(query),
  }).catch((problem: Wire.BridgeError | null) => {
    const errors: readonly string[] = methods.read_task_notebook.errors;
    throw { code: problem && errors.includes(problem.code) ? problem.code : "command_failed" };
  });
  if (!current()) throw { code: "instance_changed" };
  if (!validNotebookPage(page, query, ack)) throw { code: "invalid_result" };
  return page;
}

export async function read_shared_context({ params, ack, current }: WriteParams<Wire.ReadSharedContextParams>) {
  const valid = () => current() && validTurnOverrides(params) && validRead(handoffFields(params), ack);
  if (!valid()) throw { code: "invalid_shared_context" };
  const page = await handoffRead<Wire.SharedContextPage>("read_shared_context", params.target ? withPromptLanguage(params) : params, ack);
  if (!valid() || !validPage(page, params)) throw { code: "invalid_result" };
  return page;
}

export function update_shared_context(write: WriteParams<Wire.UpdateSharedContextParams>) {
  if (!validUpdate(write.params)) throw notSubmitted;
  return reservedWrite("update_shared_context", write);
}

export async function prepare_handoff({ params, ack, current }: WriteParams<Wire.PrepareHandoffParams>) {
  const valid = () => current() && validTurnOverrides(params) && validPrepare(handoffFields(params), ack);
  if (!valid()) throw { code: "invalid_handoff" };
  const instance = ack.instance_id;
  const record = await handoffRead<Wire.PreparedHandoff>("prepare_handoff", withPromptLanguage(params), ack);
  const permission_tier = params.permission_tier ?? (params.mode === "plan" ? "plan" : "full");
  if (!valid() || !validPreview(record, { ...params, permission_tier }, ack)
    || (await questionDigest(record.body, maxHandoffBytes)).input_sha256 !== record.sha256
    || !current() || ack.instance_id !== instance) throw { code: "invalid_result" };
  return record;
}

export async function get_turn_handoff({ params, ack, current }: WriteParams<Wire.RunParams>) {
  if (!current() || !ack.capabilities.includes("core") || Object.keys(params).length !== 2
    || !mediaId(params.tree_id) || !mediaId(params.run_id)) throw { code: "invalid_handoff" };
  const { tree_id, run_id } = params;
  const instance = ack.instance_id;
  const record = await handoffRead<Wire.TurnHandoff | null>("get_turn_handoff", params, ack);
  if (!current() || ack.instance_id !== instance || params.tree_id !== tree_id || params.run_id !== run_id || !ack.capabilities.includes("core")
    || record !== null && !validReceipt(record, ack)) throw { code: "invalid_result" };
  return record;
}
