import type { ProfileRef } from "./profile-types";
import type { Failure, PromptParams } from "./types";

export interface ModelRuleTarget {
  scope: "global" | "project";
  workspace?: string;
  model: string;
}

export interface ModelRuleView extends Pick<ModelRuleTarget, "scope" | "model"> {
  driver: "native" | OfficialDriver;
  revision: string;
  text: string;
  mapped: boolean;
  shared: boolean;
}

export interface ModelRuleDraft extends PromptParams {
  target: ModelRuleTarget;
  expected_revision: string;
  text: string;
  profile_ref?: ProfileRef;
}

export type RuleLevel = "global" | "global/provider" | "global/model" | "global/role" | "profile"
  | "project" | "project/provider" | "project/model" | "project/role";

export interface ModelRuleSummary {
  expected_revision: string;
  preview_revision: string;
  role: string;
  sources: { level: RuleLevel; file: string; merged_runes: number; kept_runes: number; profile_ref?: ProfileRef }[];
  overrides: { name: string; from: RuleLevel; to: RuleLevel; cleared: boolean }[];
  truncated: boolean;
  bytes: number;
  sha256: string;
  warning: boolean;
  empty_rules_required: boolean;
  blocked: boolean;
}

export interface ModelRuleSaveParams {
  draft: ModelRuleDraft;
  preview_revision: string;
}

export interface ModelRuleReceipt {
  preview_revision: string;
  revision: string;
}

export type ConfigGetParams =
  | { provider_id?: never; model_key?: never; roles?: true }
  | { provider_id: string; model_key?: string; roles?: never };

export type ConfigSlot = "main" | "subagent" | "compact" | "web" | "image";
export type CatalogBindings = Partial<Record<Exclude<ConfigSlot, "main">, string>>;
export type OfficialDriver = "codex" | "claude" | "acp" | "antigravity";
export type AuthMode = "local" | "isolated";
export type PermissionMode = "full" | "approval";
export type ProviderLocale = { LANG?: string; LC_ALL?: string };

export interface ModelFields {
  name?: string;
  id?: string;
  responseFormat?: string;
  temperature?: number;
  maxTokens?: number;
  contextWindow?: number;
  limit?: { context?: number; output?: number };
  reasoningEffort?: string;
  nativeCompaction?: boolean;
  imageInput?: boolean;
  imageOutput?: boolean;
  videoInput?: boolean;
}

// Keep by omission, remove a reference with "", or bind a named environment key.
export type CredentialRef = "" | `{env:${string}}`;

export interface OptionsFields {
  baseURL?: string;
  completionPath?: string;
  responseFormat?: string;
  anthropicVersion?: string;
  apiKey?: CredentialRef;
  headers?: Record<string, CredentialRef>;
}

export interface ProviderMetadata {
  display_name?: string;
  enabled?: boolean;
  usage_access?: boolean;
}

export interface HttpProviderFields extends ProviderMetadata {
  supported_efforts?: Record<string, string[]>;
  type?: string;
  protocol?: string;
  options?: OptionsFields;
  models?: Record<string, ModelFields>;
  driver?: never;
  auth_mode?: never;
  permission_mode?: never;
  model_ids?: never;
  model_efforts?: never;
  executable?: never;
  acp_profile?: never;
  acp_args?: never;
  acp_mode?: never;
  env?: never;
}

export interface OfficialProviderFields extends ProviderMetadata {
  supported_efforts?: Record<string, string[]>;
  driver?: OfficialDriver;
  auth_mode?: AuthMode;
  permission_mode?: PermissionMode;
  // Replace the local list of raw IDs. Omit to keep it or send [] to clear.
  model_ids?: string[];
  // Replace preferences keyed by raw model ID. Omit to keep them or send {} to clear.
  model_efforts?: Record<string, string>;
  executable?: string;
  acp_profile?: "kimi-code" | "local-command" | "";
  acp_args?: string[];
  acp_mode?: string;
  env?: ProviderLocale;
  type?: never;
  protocol?: never;
  options?: never;
  models?: never;
}

export type ProviderFields = HttpProviderFields | OfficialProviderFields;

export interface ConfigInitParams {
  expected_revision: string;
  provider: { id: string; fields: ProviderFields };
  main: string;
}

export type ConfigOperation =
  | { op: "add_role"; role: string } // Must be the only operation in the request.
  | { op: "put_provider"; provider_id: string; fields: ProviderFields }
  | { op: "delete_provider"; provider_id: string }
  | { op: "put_model"; provider_id: string; model_key: string; fields: ModelFields }
  | { op: "delete_model"; provider_id: string; model_key: string }
  | { op: "set_binding"; slot: ConfigSlot; ref: string };

export interface ConfigApplyParams {
  expected_revision: string;
  ops: ConfigOperation[];
}

export type CredentialTarget =
  | { provider_id: string; field: "apiKey"; header?: never }
  | { provider_id: string; field: "headers"; header: string };

interface CredentialParams {
  expected_revision: string;
  target: CredentialTarget;
  key: string;
}

export type CredentialSetParams = CredentialParams & { value: string };
export type CredentialDeleteParams = CredentialParams & { value?: never };

export interface CredentialView {
  source: "none" | "env" | "file" | "literal";
  key?: string;
  local_set: boolean;
  process_override: boolean;
}

export interface OptionsView {
  baseURL: string;
  completionPath?: string;
  // When true, one or both URLs are display-only projections.
  url_redacted: boolean;
  responseFormat?: string;
  anthropicVersion?: string;
  apiKey: CredentialView;
  headers?: Record<string, CredentialView>;
}

export type ProviderView = ProviderMetadata & { id: string; supported_efforts?: Record<string, string[]> } & (
  | {
      type?: string;
      protocol?: string;
      options: OptionsView;
      driver?: never;
      auth_mode?: never;
      permission_mode?: never;
      model_ids?: never;
      model_efforts?: never;
      executable?: never;
      acp_profile?: never;
      acp_args?: never;
      acp_mode?: never;
      env?: never;
    }
  | {
      driver: OfficialDriver;
      auth_mode?: AuthMode;
      permission_mode?: PermissionMode;
      model_ids?: string[];
      model_efforts?: Record<string, string>;
      executable: string;
      acp_profile?: "kimi-code" | "local-command";
      acp_args?: string[];
      acp_mode?: string;
      env?: ProviderLocale;
      type?: never;
      protocol?: never;
      options?: never;
    }
);

export type ConfigFile = "agent.json" | "agent.local.json";

export interface ConfigDiagnostic {
  file: ConfigFile | "env";
  code: "invalid_fields" | "invalid_json" | "duplicate_key" | "invalid_env";
  offset?: number;
}

export interface ConfigWriteReceipt {
  saved_revision: string;
  restart_required: boolean;
}

export interface ConfigView extends ConfigWriteReceipt {
  state: "missing" | "editable" | "invalid";
  active_file: ConfigFile | null;
  runtime_revision: string | null;
  main: string;
  models?: CatalogBindings;
  roles?: string[]; // Present only on an editable response to { roles: true }.
  provider?: ProviderView;
  model?: ModelFields;
  diagnostic?: ConfigDiagnostic;
  failure?: Failure;
}
