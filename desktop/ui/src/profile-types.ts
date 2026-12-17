import { t } from "./i18n";
import type { Failure, PromptParams } from "./types";
export type ProfileId = string;
export type ProfileRevision = string;
export type ProfileScope = "global" | "workspace" | "project";
export type ProfileState = "active" | "archived";
export type ProfileKind = "star" | "planet";
export type ProfileMode = "plan" | "agent";
export type ProfileWorktree = "inherit" | "isolated";
export type ProfilePermission = "file_write" | "mcp" | "shell" | "task";
export type ProfileModality = "image" | "text" | "video";
export type WorkflowPresetKey = "quick" | "review" | "fix" | "delivery" | "fullstack" | "docs";

export interface ProfileRef {
  scope: ProfileScope;
  profile_id: ProfileId;
  revision: ProfileRevision;
}

// Omitting scope selects the workspace's effective profiles.
type ProfileReadTarget =
  | { workspace: string; scope?: ProfileScope }
  | { workspace?: never; scope: "global" };

export type ProfilesListParams = ProfileReadTarget & {
  after_id?: ProfileId;
  limit?: number;
};

export interface ProfileSummary extends ProfileRef {
  display_name: string;
  kind?: ProfileKind;
  state: ProfileState;
  shadows?: ProfileScope[];
  shadowed_by?: ProfileScope;
  workflow_preset?: WorkflowPresetKey;
}

export type ProfilesListResult = { profiles: ProfileSummary[] } & (
  | { truncated: true; next_after_id: ProfileId }
  | { truncated: false; next_after_id?: never }
);

export type ProfileGetParams = ProfileReadTarget & { profile_id: ProfileId };

export interface ProfileCandidate {
  driver: string;
  model: string;
  effort?: string;
  slot?: never;
}

export type ProfileBinding =
  | { slot: "default"; driver?: never; model?: never; effort?: never }
  | ProfileCandidate;

export interface ProfileV1 {
  schema_version: 1;
  profile_id: ProfileId;
  display_name: string;
  state: ProfileState;
  kind: ProfileKind;
  role: string;
  initial_prompt: string;
  binding: ProfileBinding;
  fallbacks?: ProfileCandidate[];
  mode: ProfileMode;
  permission_ceiling: ProfilePermission[];
  worktree: ProfileWorktree;
  // The bridge expands omitted modalities to the text default.
  input_modalities: ProfileModality[];
  output_modalities: ProfileModality[];
  workflow_preset?: WorkflowPresetKey;
}

type ProfileModels = Pick<ProfileV1, "binding" | "fallbacks">;

export function usesProfileCandidates(profile: ProfileModels) {
  return "fallbacks" in profile || "effort" in profile.binding;
}

export function profileUsesAntigravity(profile: ProfileModels) {
  return profile.binding.driver === "antigravity" || !!profile.fallbacks?.some(b => b.driver === "antigravity");
}

export function candidateLabel({ driver, model, effort }: ProfileCandidate, index: number) {
  return (index ? t("备用 ", "Fallback ") + index : t("首选", "Preferred")) + " · " + driver + " · " + model + t(" · 强度 ", " · Effort ") + (effort || t("继承", "Inherited"));
}

export function profileModelLabels(profile: ProfileModels, showEffort = false) {
  if (profile.binding.slot === "default") return [];
  const first = profile.binding;
  if (!showEffort && !usesProfileCandidates(profile)) return [first.driver + " · " + first.model];
  return [first, ...(profile.fallbacks ?? [])].map(candidateLabel);
}

export interface ProfileGetResult {
  scope: ProfileScope;
  revision: ProfileRevision;
  profile: ProfileV1;
}

type ProfileWriteTarget = ProfileReadTarget & {
  scope: ProfileScope;
  profile_id: ProfileId;
};

export type ProfileSaveParams = ProfileWriteTarget & {
  expected_revision: ProfileRevision | "absent";
  profile: ProfileV1;
};

export type ProfileArchiveParams = ProfileWriteTarget & {
  expected_revision: ProfileRevision;
  profile?: never;
};

export type ProfileDeleteParams = ProfileArchiveParams;

export type ProfileSaveReceipt = ProfileRef & { state: ProfileState };
export type ProfileArchiveReceipt = ProfileRef & { state: "archived" };
export type ProfileDeleteReceipt = {
  scope: ProfileScope;
  profile_id: ProfileId;
  revision: "absent";
  state?: never;
};

export type ProfileWriteReceipt = ProfileSaveReceipt | ProfileDeleteReceipt;

export interface ProfilePreflightParams extends PromptParams {
  workspace: string;
  ref: ProfileRef;
}

export interface ProfileSelection {
  driver: string;
  provider: string;
  model: string;
  role: string;
  requested_mode: ProfileMode;
  effective_mode: ProfileMode;
  effective_permission: number;
}

const blockedReasons = [
  "invalid_selection", "unknown_driver", "unknown_provider", "unknown_model", "unknown_role",
  "model_unavailable", "binding_mismatch", "permission_escalation", "strict_plan_unsupported",
  "permission_unsupported", "approval_unavailable", "resume_unsupported", "modality_unsupported",
  "task_parent_mismatch", "tree_depth_limit", "tree_node_limit", "task_budget_exceeded", "rules_error",
  "worktree_requires_persistent_host", "worktree_nested_forbidden", "worktree_binding_mismatch",
  "worktree_unresolved", "worktree_invalid_root", "worktree_invalid_repository", "worktree_invalid_base",
  "worktree_checkout_failed", "worktree_unavailable", "step_limit_unsupported", "config_error",
  "config_invalid", "config_unsafe", "config_io_error", "credential_unavailable", "profile_candidates_exhausted",
] as const;

export type ProfileBlockedReason = typeof blockedReasons[number];

export type ProfilePreflightResult = {
  failure?: Failure;
  ref: ProfileRef;
  basis: "running" | "prospective";
  // Declared permission mask before admission narrows it.
  permission_ceiling: number;
} & (
  | { state: "allowed"; reason: "supported"; selection: ProfileSelection }
  | { state: "conditional"; reason: "parent_required"; selection?: ProfileSelection }
  | { state: "conditional"; reason: "worktree_checkout_required"; selection: ProfileSelection }
  | { state: "blocked"; reason: ProfileBlockedReason; selection?: ProfileSelection }
);

const commonReceiptCodes = [
  "invalid_workspace", "storage_error", "core_closing", "protocol_error", "unsupported_command",
  "instance_changed", "request_id_conflict", "idempotency_full", "receipt_too_large", "invalid_result",
  "run_unresolved", "command_failed",
] as const;

export const mediaChunkOrCommitErrorCodes = [
  ...commonReceiptCodes, "media_not_found", "invalid_media",
] as const;
export const mediaUploadErrorCodes = [...mediaChunkOrCommitErrorCodes, "media_quota_exceeded"] as const;
export const mediaExportErrorCodes = [
  ...commonReceiptCodes, "media_not_found", "export_conflict", "invalid_path", "permission_denied",
] as const;
export const profileWriteErrorCodes = [
  ...commonReceiptCodes, "not_found", "profile_invalid", "profile_conflict", "profile_unsafe",
  "profile_io_error", "binding_mismatch", "permission_escalation", "rules_error",
] as const;
export const profileStartErrorCodes = [
  ...profileWriteErrorCodes, "media_not_found", ...blockedReasons,
  "invalid_shared_context", "context_withdrawn", "handoff_resume_unverified",
  "invalid_handoff", "handoff_unsupported", "handoff_context_overflow", "handoff_delivery_unconfirmed",
  "invalid_input", "invalid_timeout", "unsupported_session", "workspace_mismatch", "run_busy",
  "session_binding_missing", "session_connection_changed", "runtime_directory_error", "official_permission_unavailable",
  "engine_error", "deadline_exceeded", "auth_required", "unknown_session", "model_route_failed",
] as const;

export const profileErrorCodes = [
  ...profileStartErrorCodes, ...mediaUploadErrorCodes, ...mediaExportErrorCodes, "invalid_offset", "interaction_not_pending",
  "invalid_argument", "not_connected", "closed", "transport_error", "slow_consumer", "random_failed",
] as const;
