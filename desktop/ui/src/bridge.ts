import { invoke, SERIALIZE_TO_IPC_FN, type Channel } from "@tauri-apps/api/core";
import { logsErrorCodes } from "./diagnostics-types";
import { inspectionErrorCodes, officialSetupPolicies } from "./inspection-types";
import {
  mediaChunkOrCommitErrorCodes, mediaExportErrorCodes, mediaUploadErrorCodes, profileErrorCodes, profileStartErrorCodes, profileWriteErrorCodes,
  profileUsesAntigravity, usesProfileCandidates,
} from "./profile-types";
import {
  validNodeModel, validWorkflowModel, validWorkflowPreflightNode, workflowDiagnosticFields, workflowDiagnosticReasons, workflowErrorCodes,
} from "./workflow-types";
import { workflowViewErrorCodes } from "./workflow-view-types";
import type * as Wire from "./types";
import { maxVideoBytes, supportsVideoInput, videoChunkBytes, videoMime } from "./types";

type Params<T> = { params: T };

export function connection_state({
  connection_changed,
}: { connection_changed?: Channel<Wire.ConnectionState> } = {}) {
  return invoke<Wire.ConnectionState>("connection_state", { connection_changed });
}

export function pick_workspace() {
  return invoke<string | null>("pick_workspace");
}

export function open_project_page() {
  return invoke<void>("open_project_page");
}

export function list_roots({ params }: Params<Wire.ListRootsParams>) {
  return invoke<Wire.ListRootsResult>("list_roots", { params });
}

export function list_workspaces({ params }: Params<Wire.ListWorkspacesParams>) {
  return invoke<Wire.ListWorkspacesResult>("list_workspaces", { params });
}

export function list_sessions({ params }: Params<Wire.ListSessionsParams>) {
  return invoke<Wire.ListSessionsResult>("list_sessions", { params });
}

export function rename_root(write: WriteParams<Wire.RenameRootParams>): Promise<void> {
  return reservedWrite("rename_root", write);
}

export function delete_root(write: WriteParams<Wire.DeleteRootParams>): Promise<void> {
  return reservedWrite("delete_root", write);
}

export function root_view({ params }: Params<Wire.RootViewParams>) {
  return invoke<Wire.RootView>("root_view", { params });
}

function readOnce<T>(method: "root_history" | "get_interaction" | "media_stat" | "media_read" | "workspace_diff"
  | "model_rule_get" | "model_rule_preview",
  payload: { params: string; expected_instance?: Wire.CoreId }) {
  let sent = false;
  return invoke<T>(method, {
    [SERIALIZE_TO_IPC_FN]() {
      if (sent) return {};
      sent = true;
      return payload;
    },
  });
}

export async function workspace_diff({ params, ack, current }: WriteParams<Wire.WorkspaceDiffParams>) {
  if (!current() || ack.major !== 1 || ack.minor !== 7 || !ack.capabilities.includes("workspace_diff")) {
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

export function task_history({ params }: Params<Wire.TaskHistoryParams>): Promise<Wire.TaskHistoryPage> {
  return invoke<Wire.TaskHistoryPage>("task_history", { params });
}

export function history_input_read({ params }: Params<Wire.HistoryInputReadParams>) {
  return invoke<Wire.HistoryInputReadResult>("history_input_read", { params });
}

export function config_catalog({ params }: Params<Wire.ConfigCatalogParams>) {
  return invoke<Wire.CatalogPage>("config_catalog", { params });
}

export function config_get({ params }: Params<Wire.ConfigGetParams>) {
  return invoke<Wire.ConfigView>("config_get", { params });
}

function ruleAllowed(ack: Wire.Negotiated, draft?: Wire.ModelRuleDraft) {
  return ack.major === 1 && ack.minor === 7 && ack.capabilities.includes("model_rules")
    && (!draft?.profile_ref || ack.capabilities.includes("agent_profiles_read") && ack.capabilities.includes("agent_profiles_use"));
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
  if (!current() || !ruleAllowed(ack, params)) throw { code: "unsupported_command" };
  const summary = await readOnce<Wire.ModelRuleSummary>("model_rule_preview", {
    expected_instance: ack.instance_id, params: JSON.stringify(params),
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
  config_apply: Wire.ConfigApplyParams;
  credential_set: Wire.CredentialSetParams;
  credential_delete: Wire.CredentialDeleteParams;
};

type ReservedWrites = ConfigWrites & {
  model_rule_save: Wire.ModelRuleSaveParams;
  rename_root: Wire.RenameRootParams;
  delete_root: Wire.DeleteRootParams;
  cancel_task: Wire.CancelTaskParams;
  profile_save: Wire.ProfileSaveParams;
  profile_archive: Wire.ProfileArchiveParams;
  profile_delete: Wire.ProfileDeleteParams;
  workflow_save: Wire.WorkflowSaveParams;
  workflow_archive: Wire.WorkflowArchiveParams;
  workflow_delete: Wire.WorkflowDeleteParams;
  workflow_start: { params: Wire.WorkflowStartParams; requires_image_output: boolean };
  workflow_decide: Wire.WorkflowDecideParams;
  workflow_resolve_run: Wire.WorkflowResolveRunParams;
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
};

export interface WriteGuard {
  ack: Wire.Negotiated;
  current: () => boolean;
}

type WriteParams<T> = Params<T> & WriteGuard;
const notSubmitted = { code: "write_not_submitted" } satisfies Wire.BridgeError;

function startReceipt(value: unknown): value is Wire.StartTurnResult {
  return typeof value === "object" && value !== null && Object.keys(value).length === 2
    && "tree_id" in value && typeof value.tree_id === "string" && /^[0-9a-f]{32}$/.test(value.tree_id)
    && "run_id" in value && typeof value.run_id === "string" && /^[0-9a-f]{32}$/.test(value.run_id);
}

function isWorkflowWrite(method: keyof ReservedWrites) {
  return method === "workflow_save" || method === "workflow_archive" || method === "workflow_delete";
}

function isWorkflowControl(method: keyof ReservedWrites) {
  return method === "workflow_decide" || method === "workflow_resolve_run";
}

function mainModelAllowed(ack: Wire.Negotiated, params: Wire.WorkflowPreflightParams) {
  return !("main_model" in params)
    || ack.capabilities.includes("workflow_model_selection") && validWorkflowModel(params.main_model);
}

function workflowSaveAllowed(ack: Wire.Negotiated, params: ReservedParams) {
  const nodes = "workflow" in params && params.workflow?.nodes;
  const canChoose = ack.capabilities.includes("workflow_model_selection");
  return Array.isArray(nodes) && nodes.every(node => validNodeModel(node) && (canChoose || !("model" in node)));
}

function profileSaveAllowed(ack: Wire.Negotiated, params: ReservedParams) {
  if (!("profile" in params) || !params.profile) return false;
  return ack.capabilities.includes("agent_profiles_manage")
    && (!usesProfileCandidates(params.profile) || ack.capabilities.includes("profile_model_candidates"))
    && (!profileUsesAntigravity(params.profile) || ack.capabilities.includes("official_local_auth"));
}

function videoUpload(method: keyof ReservedWrites) {
  return method === "media_upload_begin" || method === "media_upload_chunk" || method === "media_upload_commit";
}

function mediaWrite(method: keyof ReservedWrites) {
  return videoUpload(method) || method === "media_upload" || method === "media_export";
}

// Drawing is negotiated per connection, including text-only and handoff turns.
export function requiresTurnTicket(ack: Wire.Negotiated, params: Wire.StartTurnParams) {
  return ack.capabilities.includes("media_output") || "profile_ref" in params || "attachments" in params
    || !!params.session_id && !params.handoff && supportsVideoInput(ack);
}

function startAllowed(ack: Wire.Negotiated, params: ReservedParams) {
  if (!("input" in params) || "workflow_ref" in params) return false;
  const has = (cap: Wire.Capability) => ack.capabilities.includes(cap);
  if (params.driver === "antigravity" && !has("official_local_auth")) return false;
  if (params.effort && !has("turn_effort")) return false;
  if (params.attachments && !has("media_attachments")) return false;
  if (params.handoff && (!has("turn_selection") || !has("turn_handoff"))) return false;
  if (params.profile_ref) return has("agent_profiles_use") && has("turn_selection");
  return requiresTurnTicket(ack, params) && (has("turn_selection")
    || !["driver", "model", "provider", "mode", "role", "effort"].some(key => key in params));
}

// Rust checks the canonical save digest. Keep the ticket until the WebView
// has also verified the physical target and the method-specific result.
function workflowReceipt(method: keyof ReservedWrites, params: ReservedParams, value: unknown) {
  if (!("workflow_id" in params) || !value || typeof value !== "object" || Array.isArray(value)
      || !("scope" in value) || value.scope !== params.scope
      || !("workflow_id" in value) || value.workflow_id !== params.workflow_id || !("revision" in value)) return false;
  if (method === "workflow_delete") return Object.keys(value).length === 3 && value.revision === "absent";
  return Object.keys(value).length === 4 && typeof value.revision === "string" && /^[0-9a-f]{64}$/.test(value.revision)
    && "state" in value && (value.state === "active" || value.state === "archived")
    && value.state === (method === "workflow_archive" ? "archived" : params.workflow?.state);
}

function invokeWriteOnce<T>(
  method: keyof ReservedWrites,
  payload: { prepare: Wire.CoreId } | { ticket: Wire.RequestId; params: ReservedParams },
) {
  const request_id = "ticket" in payload ? payload.ticket : undefined;
  const start = method === "start_turn" || method === "workflow_start";
  const control = isWorkflowControl(method);
  const strict = start || control || mediaWrite(method) || method === "model_rule_save";
  let pending: typeof payload | undefined = payload;
  let fallback = false;
  return invoke<T>(method, {
    [SERIALIZE_TO_IPC_FN]() {
      // Tauri serializes the same invocation again on fetch failure. The
      // empty postMessage fallback can neither reserve an ID nor submit.
      const once = pending;
      pending = undefined;
      fallback = once === undefined;
      // Keep graph targets and template references intact until strict Rust decoding.
      if (once && "ticket" in once
          && (method === "profile_save" || isWorkflowWrite(method) || strict)) {
        return { ticket: once.ticket, params: JSON.stringify(once.params) };
      }
      return once ?? {};
    },
  }).then((result) => {
    // An empty Core receipt becomes Rust () and therefore JSON null in Tauri.
    if ((fallback && (strict || isWorkflowWrite(method)))
        || (control && request_id && result !== null)
        || (start && "ticket" in payload && (!startReceipt(result)
          || ("session_id" in payload.params && payload.params.session_id !== result.tree_id)))) {
      if (!request_id) throw notSubmitted;
      throw { code: "run_unresolved", request_id } satisfies Wire.BridgeError;
    }
    return result;
  }, (error: unknown) => {
    // Preparation never carries business parameters or sends a Core frame.
    if (!request_id) throw notSubmitted;
    // Only a structured error from the original command can settle a write.
    if (!fallback && typeof error === "object" && error !== null && "code" in error && typeof error.code === "string") {
      if (strict && Object.keys(error).some(key => key !== "code" && key !== "request_id")) {
        throw { code: "run_unresolved", request_id } satisfies Wire.BridgeError;
      }
      if (isWorkflowWrite(method) && (Object.keys(error).some(key => !["code", "request_id", "diagnostic"].includes(key))
          || "diagnostic" in error && (error.code !== "workflow_invalid"
            || !workflowDiagnostic(error.diagnostic as Wire.WorkflowDiagnostic)))) {
        throw { code: "run_unresolved", request_id } satisfies Wire.BridgeError;
      }
      if (!("request_id" in error) && (error.code === "not_connected" || error.code === "invalid_argument")) throw notSubmitted;
      throw error;
    }
    throw { code: "run_unresolved", request_id } satisfies Wire.BridgeError;
  });
}

async function reservedWrite<M extends keyof ReservedWrites>(
  method: M, write: WriteParams<ReservedWrites[M]>, rememberTicket?: (id: Wire.RequestId) => void,
) {
  const { params, ack, current } = write;
  const instance = ack.instance_id;
  const workflow = isWorkflowWrite(method);
  const starting = method === "workflow_start";
  const control = isWorkflowControl(method);
  const rule = method === "model_rule_save";
  const guarded = rule || workflow || starting || control || method === "profile_save" || method === "profile_archive" || method === "profile_delete"
    || method === "start_turn" || mediaWrite(method);
  const authorized = () => write.ack === ack && ack.instance_id === instance && ack.major === 1 && ack.minor === 7
    && (rule ? "draft" in params && ruleAllowed(ack, params.draft)
      : control ? ack.capabilities.includes("workflows_control")
      : starting ? ack.capabilities.includes("workflows_run") && "requires_image_output" in params
        && mainModelAllowed(ack, params.params)
        && (!params.requires_image_output || ack.capabilities.includes("media_output"))
        && (!params.params.seed_attachment || ack.capabilities.includes("media_attachments"))
      : method === "workflow_save" ? ack.capabilities.includes("workflows_manage") && workflowSaveAllowed(ack, params)
      : method === "profile_save" ? profileSaveAllowed(ack, params)
      : videoUpload(method) ? supportsVideoInput(ack)
      : method === "media_upload" ? ack.capabilities.includes("media_attachments")
      : method === "media_export" ? ack.capabilities.includes("media_export")
      : method === "start_turn" ? startAllowed(ack, params)
      : ack.capabilities.includes(workflow ? "workflows_manage" : "agent_profiles_manage"));
  if (guarded && (!current() || !authorized())) throw notSubmitted;
  // Freeze the confirmation before yielding. The view can expire while
  // Rust reserves a single-use ID on the confirmed Core instance.
  const snapshot = structuredClone(params);
  const ticket = await invokeWriteOnce<Wire.RequestId>(method, { prepare: instance });
  if (!current() || (guarded && (!authorized() || typeof ticket !== "string" || !/^[0-9a-f]{32}$/.test(ticket)))
      || ((rule || workflow || control || starting || method === "profile_save" || method === "start_turn" || mediaWrite(method))
        && JSON.stringify(snapshot) !== JSON.stringify(write.params))) {
    throw notSubmitted;
  }
  type Receipt = M extends keyof ConfigWrites ? Wire.ConfigWriteReceipt
    : M extends keyof TemplateReceipts ? TemplateReceipts[M] : void;
  const result = invokeWriteOnce<Receipt>(method, { ticket, params: snapshot });
  if (!guarded) return result;
  return result.then((receipt) => {
    if (rule && !ruleReceipt(snapshot, receipt) || workflow && !workflowReceipt(method, snapshot, receipt)) {
      throw { code: "run_unresolved", request_id: ticket } satisfies Wire.BridgeError;
    }
    rememberTicket?.(ticket);
    return receipt;
  }, (error: unknown) => {
    const failure = error as Wire.BridgeError | null;
    if (failure?.code === "write_not_submitted" && failure.request_id === undefined) throw notSubmitted;
    const codes = rule ? modelRuleErrors : control ? workflowControlErrors : starting ? workflowStartErrors : workflow ? workflowWriteErrors
      : method === "media_upload_chunk" || method === "media_upload_commit" ? mediaChunkOrCommitErrors
      : method === "media_upload" || method === "media_upload_begin" ? mediaUploadErrors : method === "media_export" ? mediaExportErrors
      : method === "start_turn" ? profileStartErrors : profileWriteErrors;
    if (failure?.request_id === ticket && codes.has(failure.code)) {
      if (workflow) workflowFailure(failure);
      throw { code: failure.code, request_id: ticket } satisfies Wire.BridgeError;
    }
    throw { code: "run_unresolved", request_id: ticket } satisfies Wire.BridgeError;
  });
}

function canManageConfig(ack: Wire.Negotiated) {
  return ack.major === 1 && ack.minor === 7 && ack.capabilities.includes("config_manage");
}

function validOfficialModelId(id: string) {
  return typeof id === "string" && id.length > 0 && !/^\p{White_Space}|\p{White_Space}$|[\p{Cc}\p{Cs}\\{}]|:\/|^\//u.test(id)
    && !id.split("/").includes("..");
}

function providerFieldsAllowed(ack: Wire.Negotiated, fields: Wire.ProviderFields, patch: boolean) {
  const catalog = "model_ids" in fields || "model_efforts" in fields;
  if ((fields.driver === "antigravity" || "auth_mode" in fields || catalog)
    && !ack.capabilities.includes("official_local_auth")) return false;
  if ("supported_efforts" in fields) {
    const levels = fields.supported_efforts;
    if (!ack.capabilities.includes("turn_effort") || !levels || typeof levels !== "object" || Array.isArray(levels)
        || fields.driver === "acp" || fields.driver === "antigravity"
        || Object.entries(levels).some(([id, values]) => !validOfficialModelId(id)
          || fields.model_ids && !fields.model_ids.includes(id)
          || !Array.isArray(values) || new Set(values).size !== values.length
          || !values.every(value => typeof value === "string" && !!value && value === value.trim()))) return false;
  }
  if (!catalog) return true;
  if ((!patch && !fields.driver) || "type" in fields || "protocol" in fields || "options" in fields || "models" in fields) return false;
  const ids = fields.model_ids;
  if ("model_ids" in fields && (!Array.isArray(ids) || ids.length > 128 || new Set(ids).size !== ids.length
    || !ids.every(validOfficialModelId))) return false;
  if (!("model_efforts" in fields)) return true;
  const efforts = fields.model_efforts;
  if (!ack.capabilities.includes("official_models_discover")
    || (fields.driver !== undefined && fields.driver !== "codex" && fields.driver !== "claude")
    || !efforts || typeof efforts !== "object" || Array.isArray(efforts)) return false;
  const prototype = Object.getPrototypeOf(efforts);
  if (prototype !== Object.prototype && prototype !== null) return false;
  const entries = Object.entries(efforts);
  return entries.length <= 128 && entries.every(([id, effort]) =>
    (ids ? ids.includes(id) : patch && validOfficialModelId(id))
    && (["low", "medium", "high", "xhigh", "max"].includes(effort)
      || fields.driver !== "claude" && ["none", "minimal", "ultra", "persistent"].includes(effort)));
}

export async function config_init(write: WriteParams<Wire.ConfigInitParams>) {
  const fields = write.params.provider.fields;
  if (!canManageConfig(write.ack) || !providerFieldsAllowed(write.ack, fields, false)) throw notSubmitted;
  return reservedWrite("config_init", write);
}

export async function config_apply(write: WriteParams<Wire.ConfigApplyParams>) {
  if (!canManageConfig(write.ack)
    || write.params.ops.some(op => op.op === "put_provider" && !providerFieldsAllowed(write.ack, op.fields, true))) throw notSubmitted;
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
  provider_probe: { params: Wire.ProviderProbeParams; report: Wire.ProviderProbeReport };
  provider_models_discover: { params: Wire.ProviderModelsDiscoverParams; report: Wire.ProviderModelsDiscoverReport };
  preset_models_discover: { params: Wire.PresetModelsDiscoverParams; report: Wire.PresetModelsDiscoverReport };
  model_metadata_refresh: { params: Wire.ModelMetadataRefreshParams; report: Wire.ModelMetadataRefreshReport };
  official_cli_check: { params: Wire.OfficialCLICheckParams; report: Wire.OfficialCLICheckReport };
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
  if (method === "model_metadata_refresh") return options;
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
  if (!("provider_id" in params)) throw { code: "invalid_argument" } satisfies Wire.BridgeError;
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
    if (!fallback && (!ticket || (result !== null && typeof result === "object" && "checked_at" in result))) {
      return result;
    }
  } catch (error: unknown) {
    const failure = error as Wire.BridgeError | null;
    if (!fallback && failure && inspectionErrors.has(failure.code) && failure.code !== "run_unresolved" &&
        (failure.request_id === undefined || failure.request_id === ticket)) {
      const code = failure.code;
      throw ticket ? { code, request_id: ticket } : { code };
    }
  }
  if (ticket && method === "model_metadata_refresh") {
    throw { code: "run_unresolved", request_id: ticket } satisfies Wire.BridgeError;
  }
  throw { code: "command_failed" } satisfies Wire.BridgeError;
}

function validOfficialSetup({ product, policy, local, verified_version }: Wire.OfficialSetupCheckReport) {
  if (!officialSetupPolicies.includes(policy) || !verified_version) return false;
  if (policy === "default_mode_required" && product !== "antigravity") return false;
  switch (local?.state) {
    case "detected":
      return local.sha256 === "match" && local.version === verified_version && policy !== "unchecked";
    case "missing":
    case "unsafe":
      return local.sha256 === "unknown" && policy === "unchecked";
    case "unknown":
      return (local.sha256 === "unknown" || local.sha256 === "mismatch") && policy === "unchecked";
    case "unsupported":
      return local.sha256 === "unsupported_platform" && policy === "unchecked";
    default:
      return false;
  }
}

function sameOfficialTarget(a: Wire.OfficialModelsDiscoverParams, b: Wire.OfficialModelsDiscoverParams) {
  return a.product === b.product && a.provider_id === b.provider_id && a.expected_revision === b.expected_revision;
}

function validOfficialModels(params: Wire.OfficialModelsDiscoverParams, report: Wire.OfficialModelsDiscoverReport) {
  if (!sameOfficialTarget(params, report) || !Array.isArray(report.programs) || report.programs.length > 32 ||
      !Array.isArray(report.models) || report.models.length > 1024 ||
      (report.state === "ok") !== (report.models.length > 0)) return false;
  if (params.installation_id !== undefined ? report.installation_id !== params.installation_id :
      report.installation_id !== undefined && report.installation_id !== report.programs[0]?.id) return false;
  switch (report.state) {
    case "ok":
    case "empty":
    case "signed_out":
      return report.programs.some(p => p.id === report.installation_id && p.state === "verified" && !!p.executable);
    case "missing":
    case "unverified":
    case "blocked":
    case "failed":
      return true;
    default:
      return false;
  }
}

function checkInspectionReport(
  method: InspectionMethod,
  params: InspectionParams,
  report: Inspections[InspectionMethod]["report"],
  ticket: Wire.RequestId,
) {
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
  const allowed = () => ack.major === 1 && ack.minor === 7 && ack.capabilities.includes(method) &&
    (method !== "official_models_discover" ||
      (ack.capabilities.includes("config_manage") && ack.capabilities.includes("official_local_auth")));
  if (!allowed()) {
    throw { code: "unsupported_command" } satisfies Wire.BridgeError;
  }
  const params = inspectionParams(method, call.params);
  if ("provider_id" in params && ack.capabilities.includes("config_manage") && !params.expected_revision?.trim()) {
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
    // result even on abort: a refresh may already have published the cache.
    const report = await invokeInspectionOnce<Inspections[M]["report"]>(method, { ticket, params });
    if ((method === "official_setup_check" || method === "official_models_discover") && expired()) {
      throw { code: "cancelled" } satisfies Wire.BridgeError;
    }
    checkInspectionReport(method, params, report, ticket);
    return report;
  } finally {
    signal.removeEventListener("abort", cancel);
  }
}

export function provider_probe(call: InspectionCall<Wire.ProviderProbeParams>) {
  return inspect("provider_probe", call);
}

export function provider_models_discover(call: InspectionCall<Wire.ProviderModelsDiscoverParams>) {
  return inspect("provider_models_discover", call);
}

export function preset_models_discover(call: InspectionCall<Wire.PresetModelsDiscoverParams>) {
  return inspect("preset_models_discover", call);
}

export function model_metadata_refresh(call: InspectionCall<Wire.ModelMetadataRefreshParams>) {
  return inspect("model_metadata_refresh", call);
}

export function official_setup_check(call: InspectionCall<Wire.OfficialSetupCheckParams>): Promise<Wire.OfficialSetupCheckReport> {
  return inspect("official_setup_check", call);
}

export function official_models_discover(call: InspectionCall<Wire.OfficialModelsDiscoverParams>): Promise<Wire.OfficialModelsDiscoverReport> {
  return inspect("official_models_discover", call);
}

export async function official_cli_check(call: InspectionCall<Wire.OfficialCLICheckParams>) {
  const report = await inspect("official_cli_check", call);
  const { product, local, verified_version, compatibility } = report;
  const expected = local.state !== "detected" ? "unknown" : local.version === verified_version ? "verified" : "unverified";
  const validDigest = local.sha256 === "not_applicable"
    ? product !== "kimi-code" && product !== "antigravity"
    : product !== "" && product !== "acp" && expected !== "unverified"
      && (local.state === "detected") === (local.sha256 === "match");
  if (!validDigest || compatibility !== expected) {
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
const mediaUploadErrors = new Set<string>(mediaUploadErrorCodes);
const mediaChunkOrCommitErrors = new Set<string>(mediaChunkOrCommitErrorCodes);
const mediaExportErrors = new Set<string>(mediaExportErrorCodes);

function profileFailure(error: unknown): never {
  const failure = error as Wire.BridgeError | null;
  if (!failure || !profileErrors.has(failure.code)) throw { code: "command_failed" } satisfies Wire.BridgeError;
  const { code, request_id } = failure;
  throw typeof request_id === "string" && /^[0-9a-f]{32}$/.test(request_id) ? { code, request_id } : { code };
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

export function profile_preflight({ params }: Params<Wire.ProfilePreflightParams>) {
  return invoke<Wire.ProfilePreflightResult>("profile_preflight", { params }).catch(profileFailure);
}

const workflowErrors = new Set<string>(workflowErrorCodes);
const workflowWriteErrors = new Set<string>(workflowErrorCodes.filter((code) => !localWriteErrors.has(code)));
const workflowStartErrors = new Set([...profileStartErrors, ...workflowWriteErrors, "invalid_media"]);
const workflowControlErrors = new Set([...workflowStartErrors, "workflow_decision_conflict"]);
const workflowId = /^[a-z][a-z0-9_-]{0,63}$/;

function workflowDiagnostic(value: Wire.WorkflowDiagnostic | undefined): Wire.WorkflowDiagnostic | undefined {
  if (!value || typeof value !== "object" || Array.isArray(value)
      || Object.keys(value).some((key) => !["field", "reason", "node_id", "edge_id"].includes(key))) return;
  const { field, reason, node_id, edge_id } = value;
  if (!workflowDiagnosticFields.includes(field) || !workflowDiagnosticReasons.includes(reason)) return;
  if (node_id !== undefined) {
    if (edge_id !== undefined || typeof node_id !== "string" || !workflowId.test(node_id)) return;
    return { field, reason, node_id };
  }
  if (edge_id !== undefined) {
    if (typeof edge_id !== "string" || !workflowId.test(edge_id)) return;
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
  throw diagnostic ? { code, request_id, diagnostic } : { code, request_id };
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
  if (!write.ack || typeof write.current !== "function" || !params?.workflow_ref
      || Object.keys(params).some(key => !["workspace", "workflow_ref", "input", "main_model", "seed_attachment"].includes(key))
      || ("seed_attachment" in params && (!params.seed_attachment
        || !workflowId.test(params.seed_attachment.port_id) || !mediaId(params.seed_attachment.media_id)))
      || Object.keys(params.workflow_ref).some(key => !["scope", "workflow_id", "revision"].includes(key))) {
    throw notSubmitted;
  }
  // The guard travels only to Rust, which rechecks it on receipt recovery.
  return reservedWrite("workflow_start", {
    ack: write.ack, current: write.current, params: { params, requires_image_output: write.requiresImageOutput },
  }, rememberTicket);
}

export function workflow_decide(write: WriteParams<Wire.WorkflowDecideParams>): Promise<void> {
  return reservedWrite("workflow_decide", write);
}

export function workflow_resolve_run(write: WriteParams<Wire.WorkflowResolveRunParams>): Promise<void> {
  return reservedWrite("workflow_resolve_run", write);
}

export async function workflow_preflight({
  params, expected_node_ids, ack,
}: Params<Wire.WorkflowPreflightParams> & { ack: Wire.Negotiated; expected_node_ids: readonly Wire.WorkflowId[] }) {
  // Snapshot the saved revision and expected IDs before yielding. The IDs stay in the WebView.
  if (ack.major !== 1 || ack.minor !== 7 || !ack.capabilities.includes("workflows_use")
      || "main_model" in params && !ack.capabilities.includes("workflow_model_selection")) {
    throw { code: "unsupported_command" } satisfies Wire.BridgeError;
  }
  if (!mainModelAllowed(ack, params) || Object.keys(params).some(k => !["workspace", "workflow_ref", "main_model"].includes(k))
      || !Array.isArray(expected_node_ids) || expected_node_ids.length < 1 || expected_node_ids.length > 64) {
    throw { code: "invalid_argument" } satisfies Wire.BridgeError;
  }
  const remaining = new Set<Wire.WorkflowId>();
  for (const id of expected_node_ids) {
    if (typeof id !== "string" || !workflowId.test(id) || remaining.has(id)) {
      throw { code: "invalid_argument" } satisfies Wire.BridgeError;
    }
    remaining.add(id);
  }
  const workflow_ref = { ...params.workflow_ref };
  const result = await invoke<Wire.WorkflowPreflightResult>("workflow_preflight", {
    params: { ...params, workflow_ref },
  }).catch(workflowFailure);
  const ref = result?.workflow_ref;
  if (!ref || Object.keys(ref).length !== 3 || ref.scope !== workflow_ref.scope || ref.workflow_id !== workflow_ref.workflow_id
      || result.basis !== "running" && result.basis !== "prospective"
      || Object.keys(result).some(k => !["workflow_ref", "basis", "nodes"].includes(k))
      || ref.revision !== workflow_ref.revision || !Array.isArray(result.nodes)
      || result.nodes.length !== remaining.size) {
    throw { code: "protocol_error" } satisfies Wire.BridgeError;
  }
  for (const node of result.nodes) {
    if (!remaining.delete(node?.node_id) || !validWorkflowPreflightNode(node)) {
      throw { code: "protocol_error" } satisfies Wire.BridgeError;
    }
  }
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

// Only after applying an event or snapshot, use that frame's ID and sequence.
export function subscribe_applied({
  subscription_id,
  seq,
}: { subscription_id: Wire.RequestId; seq: Wire.Sequence }) {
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
  if (!videoMime(mime) || !Number.isInteger(bytes) || bytes < 1 || bytes > maxVideoBytes
      || !/^[0-9a-f]{64}$/.test(sha256)) throw notSubmitted;
  let request_id = "";
  const result = await reservedWrite("media_upload_begin", write, id => { request_id = id; });
  if (!result || Object.keys(result).length !== 2 || !mediaId(result.upload_id) || result.next_offset !== 0) {
    throw { code: "run_unresolved", request_id } satisfies Wire.BridgeError;
  }
  return result;
}

export async function media_upload_chunk(write: WriteParams<Wire.MediaUploadChunkParams>, total: number) {
  const { offset, upload_id, data_b64 } = write.params;
  const end = Math.min(offset + videoChunkBytes, total);
  if (!mediaId(upload_id) || !Number.isInteger(total) || total > maxVideoBytes || !Number.isInteger(offset)
      || offset < 0 || offset >= total || offset % videoChunkBytes || data_b64.length !== Math.ceil((end - offset) / 3) * 4) {
    throw notSubmitted;
  }
  let request_id = "";
  const result = await reservedWrite("media_upload_chunk", write, id => { request_id = id; });
  if (!result || Object.keys(result).length !== 1 || result.next_offset !== end) {
    throw { code: "run_unresolved", request_id } satisfies Wire.BridgeError;
  }
  return result;
}

export async function media_upload_commit(write: WriteParams<Wire.MediaUploadCommitParams>, expected: Wire.VideoMetadata) {
  const { upload_id } = write.params;
  if (!mediaId(upload_id)) throw notSubmitted;
  let request_id = "";
  const result = await reservedWrite("media_upload_commit", write, id => { request_id = id; });
  if (!result || Object.keys(result).length !== 5 || !mediaId(result.media_id) || result.media_id === upload_id
      || result.mime !== expected.mime || result.bytes !== expected.bytes || result.sha256 !== expected.sha256
      || !Number.isInteger(result.duration_ms) || result.duration_ms < 1 || result.duration_ms > 60000) {
    throw { code: "run_unresolved", request_id } satisfies Wire.BridgeError;
  }
  return result;
}

export async function media_stat({ params, ack, current }: WriteParams<Wire.MediaStatParams>, expected: Wire.MediaReceipt) {
  const video = videoMime(expected.mime);
  if (!current() || ack.major !== 1 || ack.minor !== 7 || !ack.capabilities.includes("media_attachments")
      || (video && !supportsVideoInput(ack))) throw notSubmitted;
  const payload = { expected_instance: ack.instance_id, params: JSON.stringify(params) };
  const result = await readOnce<Wire.MediaStatResult>("media_stat", payload).catch(profileFailure);
  if (!current()) throw notSubmitted;
  if (!result || result.media_id !== params.media_id || result.tree_id !== params.tree_id
      || !/^[0-9a-f]{64}$/.test(result.workspace_key) || !["staged", "bound"].includes(result.state)
      || result.mime !== expected.mime || result.duration_ms !== expected.duration_ms
      || (result.state === "bound" && !result.tree_id) || Object.keys(result).length !== (params.tree_id ? 7 : 6) + Number(video)) {
    throw { code: "invalid_result" } satisfies Wire.BridgeError;
  }
  return result;
}

export async function media_read({ params, ack, current }: WriteParams<Wire.MediaReadParams>, ref: Wire.MediaRef) {
  if (!current() || ack.major !== 1 || ack.minor !== 7 || !ack.capabilities.includes("media_read")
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

export async function start_turn(
  write: WriteParams<Wire.StartTurnParams>,
): Promise<Wire.StartTurnResult> {
  const { params } = write;
  if (!params || typeof params !== "object" || "prepare" in write || "ticket" in write
      || !write.ack || typeof write.current !== "function" || !write.current()) throw notSubmitted;
  if ("effort" in params && (!write.ack.capabilities.includes("turn_effort")
    || !write.ack.capabilities.includes("turn_selection") || params.profile_ref || !params.effort)) throw notSubmitted;
  if (params.driver === "antigravity" && (!write.ack.capabilities.includes("official_local_auth")
    || !write.ack.capabilities.includes("turn_selection") || params.handoff || params.attachments)) throw notSubmitted;
  if (requiresTurnTicket(write.ack, params)) {
    if (("handoff" in params && (!!params.attachments || !params.handoff?.confirmed))
        || ("profile_ref" in params && !params.profile_ref)
        || ("attachments" in params && (!Array.isArray(params.attachments) || params.attachments.length !== 1
          || !mediaId(params.attachments[0]?.media_id)))
        || (params.profile_ref && Object.keys(params).some((key) =>
          !["workspace", "input", "profile_ref", "attachments"].includes(key)))) throw notSubmitted;
    return reservedWrite("start_turn", write);
  }
  return invoke<Wire.StartTurnResult>("start_turn", { params });
}

export function cancel_run({ params }: Params<Wire.RunParams>) {
  return invoke<void>("cancel_run", { params });
}

export function cancel_task(write: WriteParams<Wire.CancelTaskParams>): Promise<void> {
  return reservedWrite("cancel_task", write);
}

export function get_interaction({ params }: Params<Wire.InteractionParams>) {
  return readOnce<Wire.InteractionDetail>("get_interaction", { params: JSON.stringify(params) }).catch(profileFailure);
}

export function answer_approval({ params }: Params<Wire.ApprovalParams>) {
  return invoke<void>("answer_approval", { params });
}

export function answer_question({ params }: Params<Wire.QuestionParams>) {
  return invoke<void>("answer_question", { params });
}

export async function prepare_handoff({ params }: Params<Wire.PrepareHandoffParams>) {
  if (params.driver === "antigravity") throw notSubmitted;
  return invoke<Wire.PreparedHandoff>("prepare_handoff", { params });
}

export function get_turn_handoff({ params }: Params<Wire.RunParams>) {
  return invoke<Wire.TurnHandoff | null>("get_turn_handoff", { params });
}
