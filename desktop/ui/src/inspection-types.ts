import type { Failure } from "./types";

export interface ModelMetadataRefreshParams {
  timeout_ms?: number;
}

export interface ProviderModelsDiscoverParams {
  provider_id: string;
  expected_revision?: string;
  timeout_ms?: number;
}

export type PresetId = "openai-chat" | "openai-responses" | "anthropic" | "gemini" | "deepseek";

export interface PresetModelsDiscoverParams {
  preset_id: PresetId;
  api_key: string;
  timeout_ms?: number;
}

export interface ProviderProbeParams extends ProviderModelsDiscoverParams {
  scope?: "local" | "remote";
}

export interface OfficialCLICheckParams extends ProviderModelsDiscoverParams {
  check_upstream?: boolean;
}

export interface OfficialAccountReadParams {
  provider_id: string;
  expected_revision: string;
  timeout_ms?: number;
}

export interface OfficialCLIUpdatePreviewParams {
  provider_id?: string;
  expected_revision: string;
  timeout_ms?: number;
}

export interface OfficialCLIUpdateApplyParams {
  plan_id: string;
  expected_revision: string;
  timeout_ms?: number;
}

type ManagementProduct = "codex" | "claude" | "antigravity" | "kimi-code" | "acp";

export interface OfficialAccountReport extends InspectionSource {
  product: ManagementProduct;
  state: "ok" | "unknown" | "unsupported" | "signed_out";
  auth_type: string;
  plan: string;
  masked_email?: string;
  failure?: Failure;
}

export interface CLIUpdateItem {
  installation_key: string;
  provider_ids: string[];
  product: ManagementProduct;
  source: "npm" | "desktop" | "configured" | "path" | "unknown";
  version: string;
  sha256: LocalCLI["sha256"];
  target_version: string;
  state: "updatable" | "manual_only" | "up_to_date" | "unsupported" | "disabled"
    | "updated" | "failed" | "skipped" | "cancelled" | "unverified";
  reason: string;
  guidance: "none" | "confirm_npm" | "official_installer" | "desktop_updater" | "review_settings" | "check_again" | "wait_until_idle";
  after_version?: string;
  after_sha256?: LocalCLI["sha256"];
  failure?: Failure;
}

export interface OfficialCLIUpdateReport {
  plan_id: string;
  provider_id?: string;
  saved_revision: string;
  platform: string;
  checked_at: string;
  items: CLIUpdateItem[];
}

export type OfficialSetupProduct = "codex" | "antigravity";

export interface OfficialSetupCheckParams {
  product: OfficialSetupProduct;
  timeout_ms?: number;
}

export interface ACPInspectParams {
  provider_id: string;
  expected_revision: string;
  workspace: string;
  timeout_ms?: number;
}

export interface ACPSelectOption {
  type: "select" | "boolean" | "legacy";
  id: string;
  name: string;
  category?: string;
  current_value: string;
  values: { value: string; name: string }[];
}

export interface ACPCapabilities {
  load: boolean;
  resume: boolean;
  list: boolean;
  close: boolean;
  delete: boolean;
  options: boolean;
  title: boolean;
  system_prompt: boolean;
  override: boolean;
  additional_directories: boolean;
  image: boolean;
  audio: boolean;
  embedded_context: boolean;
  http: boolean;
  sse: boolean;
  logout: boolean;
}

export interface ACPAuthMethod {
  id: string;
  name: string;
  type: string;
}

export interface ACPInspectReport {
  reason?: string;
  capabilities?: ACPCapabilities;
  auth_methods?: ACPAuthMethod[];
  failure?: Failure;
  provider_id: string;
  expected_revision: string;
  state: "ok" | "failed";
  protocol_version: 1 | 0;
  agent_name?: string;
  agent_version?: string;
  resume_method?: "session/resume" | "session/load";
  options: ACPSelectOption[];
}

export type OfficialModelsProduct = OfficialSetupProduct | "claude";

export interface OfficialModelsDiscoverParams {
  product: OfficialModelsProduct;
  installation_id?: string;
  provider_id?: string;
  expected_revision?: string;
  timeout_ms?: number;
}

export type OfficialProgram = {
  id: string;
  source: "path" | "npm" | "desktop" | "standalone" | "configured";
  app_version?: string;
} & (
  | { state: "verified"; version: string; executable: string }
  | { state: "gui_only" | "unverified" | "unsafe"; version?: string; executable?: never }
);

export interface OfficialModel {
  id: string;
  name?: string;
  hidden?: boolean;
  efforts?: string[];
  default_effort?: string;
}

export interface OfficialModelsDiscoverReport {
  failure?: Failure;
  product: OfficialModelsProduct;
  checked_at: string;
  provider_id?: string;
  expected_revision?: string;
  installation_id?: string;
  programs: OfficialProgram[];
  models: OfficialModel[];
  state: "ok" | "missing" | "unverified" | "signed_out" | "blocked" | "empty" | "failed";
  login?: "chatgpt" | "api_key" | "none" | "unknown";
}

const reasons = [
  "config_invalid", "credential_unavailable", "auth_required", "unsupported", "unsupported_profile",
  "unsupported_driver", "executable_missing", "executable_unsafe", "executable_unknown", "forbidden",
  "rate_limited", "remote_unavailable", "redirect_blocked", "response_invalid", "response_too_large",
  "deadline_exceeded",
] as const;

export type InspectionReason = typeof reasons[number];

export const inspectionErrorCodes = [
  ...reasons, "version_mismatch", "protocol_error", "unsupported_command", "instance_changed",
  "run_unresolved", "command_failed", "invalid_result", "receipt_too_large", "inspection_busy",
  "core_closing", "cancelled", "unknown_provider", "config_conflict", "config_io_error", "config_unsafe",
  "invalid_workspace", "invalid_argument", "not_connected", "closed", "not_running", "identity_mismatch", "transport_error",
  "random_failed", "slow_consumer", "request_id_conflict",
] as const;

export type InspectionErrorCode = typeof inspectionErrorCodes[number];

export interface InspectionSource {
  provider_id: string;
  saved_revision: string;
  checked_at: string;
}

export type ProbeObservation = { reason?: InspectionReason; failure?: Failure } & (
  | { state: "ok" | "failed"; checked_at: string }
  | { state: "unknown" | "unsupported"; checked_at: string | null }
);

export interface ProviderProbeReport extends InspectionSource {
  config: ProbeObservation;
  executable: ProbeObservation;
  network: ProbeObservation;
  auth: ProbeObservation;
}

type DiscoveryReport = { reason?: InspectionReason; failure?: Failure } & (
  | { state: "complete" | "truncated"; ids: string[] }
  | { state: "unsupported"; ids: [] }
);

export type ProviderModelsDiscoverReport = InspectionSource & DiscoveryReport;
export type PresetModelsDiscoverReport = { preset_id: PresetId; checked_at: string } & DiscoveryReport;

export type ModelMetadataRefreshReport = { checked_at: string; model_count: number } & (
  | { cache: "stored"; effective_for: "next_snapshot"; reason?: never }
  | { cache: "unchanged"; effective_for: "none"; reason: "catalog_too_small" | "cache_write_failed" }
);

export type LocalCLI =
  | { state: "detected"; version: string; sha256: "match" | "not_applicable" }
  | { state: "missing" | "unsafe" | "unknown" | "unsupported"; version?: never;
      sha256: "mismatch" | "unsupported_platform" | "unknown" | "not_applicable" };

export type UpstreamCLI = { reason?: InspectionReason } & (
  | { state: "not_checked" | "unsupported"; checked_at: null; version?: never }
  | { state: "unknown"; checked_at: string; version?: never }
  | { state: "available"; checked_at: string; version: string }
);

export interface OfficialCLICheckReport extends InspectionSource {
  failure?: Failure;
  product: "codex" | "claude" | "kimi-code" | "acp" | "antigravity" | "";
  local: LocalCLI;
  verified_version: string;
  compatibility: "verified" | "unverified" | "unknown";
  upstream: UpstreamCLI;
  update_available: boolean | null;
}

export const officialSetupPolicies = [
  "unchecked", "compatible", "profile_missing", "provider_conflict", "integrations_conflict",
  "default_mode_required", "policy_conflict",
] as const;

export type OfficialSetupPolicy = typeof officialSetupPolicies[number];

export interface OfficialSetupCheckReport {
  failure?: Failure;
  product: OfficialSetupProduct;
  checked_at: string;
  local: LocalCLI;
  verified_version: string;
  policy: OfficialSetupPolicy;
}
