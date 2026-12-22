use std::{fmt, path::Path, str::FromStr};

use serde::{Deserialize, Deserializer, Serialize, de};
use serde_json::value::RawValue;

use super::{
    BridgeError, BridgeResult, CatalogCapabilityState, WORKSPACE_INDEX_LIMIT, deserialize_object,
    is_lower_hex, present, valid_business_id, validate_index_limit, validate_index_page,
};
use crate::wire::token;

pub(crate) const MAX_PROFILE_BYTES: usize = 128 << 10;

fn revision(value: &str) -> bool {
    is_lower_hex(value, 64)
}

id_type!(ProfileId, valid_business_id, "invalid profile identifier");
id_type!(ProfileRevision, revision, "invalid profile revision");

// Only save preconditions and deletion receipts can name an absent file.
fn write_revision(value: &str) -> bool {
    value == "absent" || revision(value)
}

id_type!(
    ProfileWriteRevision,
    write_revision,
    "invalid profile write revision"
);

// Declaration order is the precedence order, from lowest to highest.
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash, Serialize)]
    pub enum ProfileScope {
        Global => "global",
        Workspace => "workspace",
        Project => "project",
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum ProfileState {
        Active => "active",
        Archived => "archived",
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorkflowPreset {
        Quick => "quick",
        Review => "review",
        Fix => "fix",
        Delivery => "delivery",
        Fullstack => "fullstack",
        Docs => "docs",
    }
);

// Neither WebView argument errors nor Debug may disclose rejected fields,
// workspace paths or the contents of a template.
macro_rules! profile_object {
    ($(#[$doc:meta])* $name:ident { $( $(#[$attr:meta])* $field:ident: $ty:ty ),* $(,)? }) => {
        $(#[$doc])*
        #[derive(Clone, Serialize)]
        pub struct $name {
            $( $(#[$attr])* pub $field: $ty, )*
        }

        impl fmt::Debug for $name {
            fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
                f.debug_struct(stringify!($name)).finish_non_exhaustive()
            }
        }

        impl<'de> Deserialize<'de> for $name {
            fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
                #[derive(Deserialize)]
                #[serde(deny_unknown_fields)]
                struct Fields { $( $(#[$attr])* $field: $ty, )* }
                let Fields { $($field),* } = deserialize_object(deserializer)
                    .map_err(|_| <D::Error as de::Error>::custom("invalid profile object"))?;
                Ok(Self { $($field),* })
            }
        }
    };
}
pub(super) use profile_object;

profile_object!(
    #[derive(PartialEq, Eq)]
    ProfileRef {
        scope: ProfileScope,
        profile_id: ProfileId,
        revision: ProfileRevision,
    }
);

profile_object!(ProfilesListParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workspace: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    scope: Option<ProfileScope>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    after_id: Option<ProfileId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    limit: Option<usize>,
});

profile_object!(ProfileGetParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workspace: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    scope: Option<ProfileScope>,
    profile_id: ProfileId,
});

profile_object!(ProfileSaveParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workspace: Option<String>,
    scope: ProfileScope,
    profile_id: ProfileId,
    expected_revision: ProfileWriteRevision,
    #[serde(deserialize_with = "decode_profile")]
    profile: ProfileV1,
});

// Measure the nested JSON before decoding can discard whitespace and escapes.
fn decode_profile<'de, D: Deserializer<'de>>(deserializer: D) -> Result<ProfileV1, D::Error> {
    let raw = Box::<RawValue>::deserialize(deserializer)?;
    if raw.get().len() > MAX_PROFILE_BYTES {
        return Err(de::Error::custom("profile exceeds 128 KiB"));
    }
    let invalid = || de::Error::custom("invalid profile declaration");
    let profile: ProfileV1 = serde_json::from_str(raw.get()).map_err(|_| invalid())?;
    if !profile.valid_shape() {
        return Err(invalid());
    }
    Ok(profile)
}

profile_object!(ProfileArchiveParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workspace: Option<String>,
    scope: ProfileScope,
    profile_id: ProfileId,
    expected_revision: ProfileRevision,
});

pub type ProfileDeleteParams = ProfileArchiveParams;

profile_object!(ProfilePreflightParams {
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    include_budget: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    prompt_language: Option<super::PromptLanguage>,
    workspace: String,
    #[serde(rename = "ref")]
    profile_ref: ProfileRef,
});

pub(crate) fn validate_profile_workspace(
    workspace: Option<&str>,
    scope: Option<ProfileScope>,
) -> BridgeResult<()> {
    match workspace {
        None if scope == Some(ProfileScope::Global) => Ok(()),
        Some(path) if !path.contains('\0') && Path::new(path).is_absolute() => Ok(()),
        _ => Err(BridgeError::invalid("invalid profile workspace")),
    }
}

impl ProfilesListParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(self.workspace.as_deref(), self.scope)?;
        validate_index_limit(self.limit)
    }
}

impl ProfileGetParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(self.workspace.as_deref(), self.scope)
    }
}

impl ProfileSaveParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(self.workspace.as_deref(), Some(self.scope))?;
        if self.profile.profile_id != self.profile_id
            || !self.profile.valid_shape()
            || !serde_json::to_vec(&self.profile).is_ok_and(|raw| raw.len() <= MAX_PROFILE_BYTES)
        {
            return Err(BridgeError::invalid("invalid profile save"));
        }
        Ok(())
    }
}

impl ProfileArchiveParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(self.workspace.as_deref(), Some(self.scope))
    }
}

impl ProfilePreflightParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(Some(&self.workspace), None)
    }
}

profile_object!(ProfilesListResult {
    profiles: Vec<ProfileSummary>,
    truncated: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    next_after_id: Option<ProfileId>,
});

profile_object!(ProfileSummary {
    profile_id: ProfileId,
    display_name: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    kind: Option<ProfileKind>,
    scope: ProfileScope,
    revision: ProfileRevision,
    state: ProfileState,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    shadows: Option<Vec<ProfileScope>>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    shadowed_by: Option<ProfileScope>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workflow_preset: Option<WorkflowPreset>,
});

impl ProfileSummary {
    fn valid_layers(&self) -> bool {
        match (&self.shadows, self.shadowed_by) {
            (None, None) => true,
            (None, Some(winner)) => self.state == ProfileState::Active && winner > self.scope,
            (Some(lower), None) => {
                self.state == ProfileState::Active
                    && lower.last().is_some_and(|&scope| scope < self.scope)
                    && lower.windows(2).all(|pair| pair[0] < pair[1])
            }
            (Some(_), Some(_)) => false,
        }
    }
}

impl ProfilesListResult {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        let mut last = "";
        for row in &self.profiles {
            if row.profile_id.as_str() <= last
                || row.display_name.trim().is_empty()
                || !row.valid_layers()
            {
                return Err(BridgeError::protocol("invalid profile summary"));
            }
            last = row.profile_id.as_str();
        }
        validate_index_page(
            self.profiles.len(),
            self.truncated,
            last,
            self.next_after_id.as_ref().map(ProfileId::as_str),
        )
    }

    pub(crate) fn matches(&self, params: &ProfilesListParams) -> bool {
        self.profiles.len() <= params.limit.unwrap_or(WORKSPACE_INDEX_LIMIT)
            && self
                .profiles
                .first()
                .zip(params.after_id.as_ref())
                .is_none_or(|(first, id)| first.profile_id.as_str() > id.as_str())
            && self.profiles.iter().all(|row| match params.scope {
                Some(scope) => row.scope == scope,
                None => row.state == ProfileState::Active && row.shadowed_by.is_none(),
            })
    }
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize)]
    pub enum ProfileKind {
        Star => "star",
        Planet => "planet",
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum ProfileWorktree {
        Inherit => "inherit",
        Isolated => "isolated",
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum ProfileMode {
        Plan => "plan",
        Agent => "agent",
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum ProfileSlot {
        Default => "default",
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum ProfilePermission {
        FileWrite => "file_write",
        Mcp => "mcp",
        Shell => "shell",
        Task => "task",
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum ProfileModality {
        Image => "image",
        Text => "text",
        Video => "video",
    }
);

profile_object!(ProfileCandidate {
    driver: String,
    model: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    effort: Option<String>,
});

#[derive(Clone, Serialize, Deserialize)]
#[serde(untagged, deny_unknown_fields)]
pub enum ProfileBinding {
    Explicit(ProfileCandidate),
    Slot { slot: ProfileSlot },
}

// Preserve omitted modalities, declaration order and prompt bytes for Core.
profile_object!(ProfileV1 {
    schema_version: u8,
    profile_id: ProfileId,
    display_name: String,
    state: ProfileState,
    kind: ProfileKind,
    role: String,
    initial_prompt: String,
    #[serde(deserialize_with = "deserialize_object")]
    binding: ProfileBinding,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    fallbacks: Option<Vec<ProfileCandidate>>,
    mode: ProfileMode,
    permission_ceiling: Vec<ProfilePermission>,
    worktree: ProfileWorktree,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    input_modalities: Option<Vec<ProfileModality>>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    output_modalities: Option<Vec<ProfileModality>>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workflow_preset: Option<WorkflowPreset>,
});

impl ProfileV1 {
    pub(crate) fn uses_candidates(&self) -> bool {
        self.fallbacks.is_some()
            || matches!(&self.binding, ProfileBinding::Explicit(b) if b.effort.is_some())
    }

    pub(crate) fn uses_antigravity(&self) -> bool {
        matches!(&self.binding, ProfileBinding::Explicit(b) if b.driver == "antigravity")
            || self
                .fallbacks
                .iter()
                .flatten()
                .any(|b| b.driver == "antigravity")
    }

    fn valid_shape(&self) -> bool {
        let valid_effort = |b: &ProfileCandidate| {
            b.effort
                .as_deref()
                .is_none_or(|level| match b.driver.as_str() {
                    "codex" | "claude" => super::valid_turn_effort(&b.driver, level),
                    "native" => !level.is_empty() && level.trim() == level,
                    _ => false,
                })
        };
        self.schema_version == 1
            && !self.display_name.trim().is_empty()
            && valid_business_id(&self.role)
            && !matches!(&self.binding, ProfileBinding::Explicit(b) if !valid_effort(b))
            && self.fallbacks.iter().flatten().all(valid_effort)
    }
}

profile_object!(ProfileGetResult {
    scope: ProfileScope,
    revision: ProfileRevision,
    #[serde(deserialize_with = "decode_profile")]
    profile: ProfileV1,
});

impl ProfileGetResult {
    pub(crate) fn matches(&self, params: &ProfileGetParams) -> bool {
        self.profile.profile_id == params.profile_id
            && match params.scope {
                Some(scope) => self.scope == scope,
                None => self.profile.state == ProfileState::Active,
            }
    }
}

profile_object!(ProfileWriteReceipt {
    scope: ProfileScope,
    profile_id: ProfileId,
    revision: ProfileWriteRevision,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    state: Option<ProfileState>,
});

impl ProfileWriteReceipt {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if (self.revision.as_str() == "absent") != self.state.is_none() {
            return Err(BridgeError::protocol("invalid profile write receipt"));
        }
        Ok(())
    }

    pub(crate) fn matches_save(&self, params: &ProfileSaveParams) -> bool {
        self.scope == params.scope
            && self.profile_id == params.profile_id
            && self.state == Some(params.profile.state)
    }

    pub(crate) fn matches_withdrawal(
        &self,
        params: &ProfileArchiveParams,
        state: Option<ProfileState>,
    ) -> bool {
        self.scope == params.scope && self.profile_id == params.profile_id && self.state == state
    }
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum PreflightBasis {
        Running => "running",
        Prospective => "prospective",
    }
);

// A preflight has no backend session, even when its selection is resolved.
profile_object!(ProfileSelection {
    driver: String,
    provider: String,
    model: String,
    role: String,
    requested_mode: ProfileMode,
    effective_mode: ProfileMode,
    effective_permission: u8,
    permission_tier: super::PermissionTier,
    permission_rules: super::PermissionRuleSummary,
});

impl ProfileSelection {
    fn valid(&self, ceiling: u8) -> bool {
        let requires_plan = self.requested_mode == ProfileMode::Plan || self.role == "explore";
        super::workflows::valid_model(&self.model)
            && self.model.split_once('/').is_some_and(|(provider, _)| provider == self.provider)
            && token(&self.driver)
            && valid_business_id(&self.role)
            && self.effective_permission & !ceiling == 0
            && (self.permission_tier == super::PermissionTier::Plan)
                == (self.effective_mode == ProfileMode::Plan)
            && self.permission_rules.valid()
            && (!requires_plan || self.effective_mode == ProfileMode::Plan)
            && (self.effective_mode != ProfileMode::Plan || self.effective_permission & 0b0111 == 0)
    }
}

profile_object!(ProfilePreflightResult {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    budget: Option<super::ModelBudget>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    failure: Option<super::Failure>,
    #[serde(rename = "ref")]
    profile_ref: ProfileRef,
    basis: PreflightBasis,
    state: CatalogCapabilityState,
    reason: String,
    permission_ceiling: u8,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    selection: Option<ProfileSelection>,
});

impl ProfilePreflightResult {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        use CatalogCapabilityState::*;
        let valid_reason = match (self.state, self.reason.as_str()) {
            (Allowed, "supported") | (Conditional, "worktree_checkout_required") => {
                self.selection.is_some()
            }
            (Conditional, "parent_required") => true,
            (Blocked, reason) => blocked_reason(reason),
            _ => false,
        };
        if !valid_reason
            || self.budget.as_ref().is_some_and(|b| {
                !b.valid() || matches!(self.state, Blocked)
                    || self.selection.as_ref().is_some_and(|s| s.driver != "native")
            })
            || self.failure.is_some() && !matches!(self.state, Blocked)
            || self.permission_ceiling & !0b1111 != 0
            || self
                .selection
                .as_ref()
                .is_some_and(|s| !s.valid(self.permission_ceiling))
        {
            return Err(BridgeError::protocol("invalid profile preflight"));
        }
        Ok(())
    }
}

pub(super) fn blocked_reason(reason: &str) -> bool {
    matches!(
        reason,
        "invalid_selection"
            | "unknown_driver"
            | "unknown_provider"
            | "unknown_model"
            | "unknown_role"
            | "model_unavailable"
            | "profile_candidates_exhausted"
            | "binding_mismatch"
            | "permission_escalation"
            | "official_permission_unavailable"
            | "strict_plan_unsupported"
            | "permission_unsupported"
            | "approval_unavailable"
            | "resume_unsupported"
            | "modality_unsupported"
            | "task_parent_mismatch"
            | "tree_depth_limit"
            | "tree_node_limit"
            | "task_budget_exceeded"
            | "rules_error"
            | "worktree_requires_persistent_host"
            | "worktree_nested_forbidden"
            | "worktree_binding_mismatch"
            | "worktree_unresolved"
            | "worktree_invalid_root"
            | "worktree_invalid_repository"
            | "worktree_invalid_base"
            | "worktree_checkout_failed"
            | "worktree_unavailable"
            | "step_limit_unsupported"
            | "config_error"
            | "config_invalid"
            | "config_unsafe"
            | "config_io_error"
            | "credential_unavailable"
    )
}

// Errors common to admission, template management and scoped media writes.
fn common_receipt_error(code: &str) -> bool {
    matches!(
        code,
        "invalid_workspace"
            | "storage_error"
            | "core_closing"
            | "protocol_error"
            | "unsupported_command"
            | "instance_changed"
            | "request_id_conflict"
            | "idempotency_full"
            | "receipt_too_large"
            | "invalid_result"
            | "run_unresolved"
            | "command_failed"
    )
}

pub(crate) fn profile_receipt_error(code: &str) -> bool {
    common_receipt_error(code)
        || matches!(
            code,
            "not_found"
                | "profile_invalid"
                | "profile_conflict"
                | "profile_unsafe"
                | "profile_io_error"
                | "binding_mismatch"
                | "permission_escalation"
                | "rules_error"
        )
}

pub(crate) fn media_upload_receipt_error(code: &str) -> bool {
    media_chunk_or_commit_error(code) || code == "media_quota_exceeded"
}

// Only the initial upload reserves space. A bad offset or tail is invalid_media.
pub(crate) fn media_chunk_or_commit_error(code: &str) -> bool {
    common_receipt_error(code) || matches!(code, "media_not_found" | "invalid_media")
}

pub(crate) fn media_export_receipt_error(code: &str) -> bool {
    common_receipt_error(code)
        || matches!(
            code,
            "media_not_found" | "export_conflict" | "invalid_path" | "permission_denied"
        )
}

// Apply after routing by the local request ID. Neither a peer detail nor an
// arbitrary token supplied as an error code is a user-facing diagnostic.
pub(crate) fn profile_error(mut error: BridgeError) -> BridgeError {
    error.detail = None;
    error.supported_major = None;
    if !profile_receipt_error(&error.code)
        && !matches!(
            error.code.as_str(),
            "invalid_argument"
                | "not_connected"
                | "closed"
                | "transport_error"
                | "slow_consumer"
                | "random_failed"
        )
    {
        error.code = "command_failed".into();
    }
    error
}

// A start_turn with a profile may also fail during root admission.
pub(crate) fn profile_use_receipt_error(code: &str) -> bool {
    super::ipc_method("start_turn").unwrap().errors.contains(&code)
}

pub(crate) fn profile_use_error(mut error: BridgeError) -> BridgeError {
    if profile_use_receipt_error(&error.code)
        || media_upload_receipt_error(&error.code)
        || media_export_receipt_error(&error.code)
        || matches!(
            error.code.as_str(),
            "invalid_offset" | "interaction_not_pending"
        )
    {
        error.detail = None;
        error.supported_major = None;
        return error;
    }
    profile_error(error)
}

#[test]
fn workflow_preset_wire() {
    use super::WorkflowV1;

    // The preset is optional and uses the same closed vocabulary in all three objects.
    const PROFILE: &str = r#"{"schema_version":1,"profile_id":"role","display_name":"Role","state":"active","kind":"planet","role":"general","initial_prompt":"","binding":{"slot":"default"},"mode":"plan","permission_ceiling":[],"worktree":"inherit","input_modalities":["text"],"output_modalities":["text"]}"#;
    const GRAPH: &str = r#"{"schema_version":1,"workflow_id":"flow","display_name":"Flow","state":"active","nodes":[],"edges":[],"terminal_ids":[],"limits":{"default_node_retries":0,"max_reworks_per_edge":0,"max_total_attempts":8}}"#;
    const ROW: &str = r#"{"profile_id":"role","display_name":"Role","kind":"planet","scope":"global","revision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","state":"active"}"#;
    let append = |base: &str, value: &str| {
        format!(r#"{},"workflow_preset":{}}}"#, &base[..base.len() - 1], value)
    };
    for key in ["", "quick", "review", "fix", "delivery", "fullstack", "docs"] {
        let input = |base: &str| match key {
            "" => base.to_owned(),
            _ => append(base, &format!(r#""{key}""#)),
        };
        let profile: ProfileV1 = serde_json::from_str(&input(PROFILE)).unwrap();
        let graph: WorkflowV1 = serde_json::from_str(&input(GRAPH)).unwrap();
        let row: ProfileSummary = serde_json::from_str(&input(ROW)).unwrap();
        let expected = (!key.is_empty()).then_some(key);
        for object in [
            serde_json::to_value(profile).unwrap(),
            serde_json::to_value(graph).unwrap(),
            serde_json::to_value(row).unwrap(),
        ] {
            assert_eq!(object.get("workflow_preset").map(|v| v.as_str().unwrap()), expected);
        }
    }
    for value in [
        r#""""#,
        "null",
        "false",
        "42",
        "[]",
        r#"{"quick":null}"#,
        r#""Review""#,
        r#"" docs""#,
        r#""other""#,
        r#""docs","workflow_\u0070reset":"review""#,
    ] {
        assert!(serde_json::from_str::<ProfileV1>(&append(PROFILE, value)).is_err());
        assert!(serde_json::from_str::<WorkflowV1>(&append(GRAPH, value)).is_err());
        assert!(serde_json::from_str::<ProfileSummary>(&append(ROW, value)).is_err());
    }
}
