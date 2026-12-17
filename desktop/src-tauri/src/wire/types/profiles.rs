use std::{collections::HashSet, fmt, path::Path, str::FromStr};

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
    #[serde(deserialize_with = "save_profile", serialize_with = "emit_profile")]
    profile: ProfileV1,
});

// Measure the nested JSON before decoding can discard whitespace and escapes.
fn save_profile<'de, D: Deserializer<'de>>(deserializer: D) -> Result<ProfileV1, D::Error> {
    let raw = Box::<RawValue>::deserialize(deserializer)?;
    if raw.get().len() > MAX_PROFILE_BYTES {
        return Err(de::Error::custom("profile exceeds 128 KiB"));
    }
    serde_json::from_str(raw.get()).map_err(de::Error::custom)
}

// Send the same normalized bytes used to verify the save receipt, including
// Go's escaping of HTML characters and JavaScript line separators.
fn emit_profile<S: serde::Serializer>(profile: &ProfileV1, serializer: S) -> Result<S::Ok, S::Error> {
    use serde::ser::Error;

    let json = profile
        .clone()
        .canonical()
        .map_err(|_| S::Error::custom("invalid profile declaration"))?;
    RawValue::from_string(json)
        .map_err(S::Error::custom)?
        .serialize(serializer)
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
        if self.profile.profile_id != self.profile_id {
            return Err(BridgeError::invalid("invalid profile save"));
        }
        self.profile.clone().canonical().map(|_| ())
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

// These two sets are sorted by wire name in Core's canonical JSON.
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize)]
    pub enum ProfilePermission {
        FileWrite => "file_write",
        Mcp => "mcp",
        Shell => "shell",
        Task => "task",
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize)]
    pub enum ProfileModality {
        Image => "image",
        Text => "text",
        Video => "video",
    }
);

fn text_modalities() -> Vec<ProfileModality> {
    vec![ProfileModality::Text]
}

fn selection_value(value: &str) -> bool {
    !value.is_empty() && value.trim() == value
}

fn split_model(reference: &str) -> Option<(&str, &str)> {
    reference
        .split_once('/')
        .filter(|(provider, model)| selection_value(provider) && selection_value(model))
}

profile_object!(
    #[derive(PartialEq, Eq, Hash)]
    ProfileCandidate {
        driver: String,
        model: String,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        effort: Option<String>,
    }
);

impl ProfileCandidate {
    fn valid(&self) -> bool {
        selection_value(&self.driver)
            && split_model(&self.model).is_some()
            && self.effort.as_deref().is_none_or(|value| valid_effort(&self.driver, value))
    }
}

pub(super) fn valid_effort(driver: &str, value: &str) -> bool {
    match value {
        _ if driver == "native" => selection_value(value),
        "low" | "medium" | "high" | "xhigh" | "max" => matches!(driver, "codex" | "claude"),
        "none" | "minimal" | "ultra" | "persistent" => driver == "codex",
        _ => false,
    }
}

#[derive(Clone, Serialize, Deserialize)]
#[serde(untagged, deny_unknown_fields)]
pub enum ProfileBinding {
    Explicit(ProfileCandidate),
    Slot { slot: ProfileSlot },
}

// Preserve the Go struct's field order, including the explicit binding.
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
    #[serde(default = "text_modalities")]
    input_modalities: Vec<ProfileModality>,
    #[serde(default = "text_modalities")]
    output_modalities: Vec<ProfileModality>,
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

    fn valid_bindings(&self) -> bool {
        let ProfileBinding::Explicit(first) = &self.binding else {
            return self.fallbacks.is_none();
        };
        let Some(rest) = &self.fallbacks else {
            return first.valid();
        };
        let mut seen = HashSet::from([first]);
        first.valid() && !rest.is_empty() && rest.iter().all(|b| b.valid() && seen.insert(b))
    }

    pub(crate) fn canonical(&mut self) -> BridgeResult<String> {
        let invalid = || BridgeError::invalid("invalid profile declaration");
        self.permission_ceiling.sort_unstable();
        self.input_modalities.sort_unstable();
        self.output_modalities.sort_unstable();
        if self.schema_version != 1
            || self.display_name.trim().is_empty()
            || !valid_business_id(&self.role)
            || !self.valid_bindings()
            || !self.permission_ceiling.is_sorted_by(|a, b| a < b)
            || self.input_modalities.is_empty()
            || !self.input_modalities.is_sorted_by(|a, b| a < b)
            || self.output_modalities.is_empty()
            || !self.output_modalities.is_sorted_by(|a, b| a < b)
        {
            return Err(invalid());
        }
        // Core folds one or more CRs before LF, preserving isolated CRs.
        if self.initial_prompt.contains("\r\n") {
            let mut prompt = String::with_capacity(self.initial_prompt.len());
            for part in self.initial_prompt.split_inclusive('\n') {
                if let Some(line) = part.strip_suffix('\n') {
                    prompt.push_str(line.trim_end_matches('\r'));
                    prompt.push('\n');
                } else {
                    prompt.push_str(part);
                }
            }
            self.initial_prompt = prompt;
        }
        // Match encoding/json's HTML and JavaScript string escaping.
        let mut json = serde_json::to_string(self).map_err(|_| invalid())?;
        for (ch, escape) in [
            ('&', "\\u0026"),
            ('<', "\\u003c"),
            ('>', "\\u003e"),
            ('\u{2028}', "\\u2028"),
            ('\u{2029}', "\\u2029"),
        ] {
            if json.contains(ch) {
                json = json.replace(ch, escape);
            }
        }
        if json.len() > MAX_PROFILE_BYTES {
            return Err(invalid());
        }
        Ok(json)
    }
}

profile_object!(ProfileGetResult {
    scope: ProfileScope,
    revision: ProfileRevision,
    profile: ProfileV1,
});

impl ProfileGetResult {
    pub(crate) fn validate(&mut self) -> BridgeResult<()> {
        let _canonical = self
            .profile
            .canonical()
            .map_err(|_| BridgeError::protocol("invalid profile declaration"))?;
        // The desktop bridge and its SHA-256 dependency are Windows-only.
        #[cfg(windows)]
        {
            use sha2::{Digest, Sha256};
            if super::lower_hex(&Sha256::digest(_canonical.as_bytes())) != self.revision.as_str() {
                return Err(BridgeError::protocol("profile revision mismatch"));
            }
        }
        Ok(())
    }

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
        if self.scope != params.scope
            || self.profile_id != params.profile_id
            || self.state != Some(params.profile.state)
        {
            return false;
        }
        // Only the Windows desktop has SHA-256 and can accept a save receipt.
        #[cfg(windows)]
        {
            use sha2::{Digest, Sha256};
            params.profile.clone().canonical().is_ok_and(|json| {
                super::lower_hex(&Sha256::digest(json.as_bytes())) == self.revision.as_str()
            })
        }
        #[cfg(not(windows))]
        {
            false
        }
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
});

impl ProfileSelection {
    fn valid(&self, ceiling: u8) -> bool {
        let Some((provider, model)) = split_model(&self.model) else {
            return false;
        };
        let requires_plan = self.requested_mode == ProfileMode::Plan || self.role == "explore";
        provider == self.provider
            && token(&self.driver)
            && valid_business_id(&self.role)
            && self.effective_permission & !ceiling == 0
            && (!requires_plan || self.effective_mode == ProfileMode::Plan)
            && (self.effective_mode != ProfileMode::Plan || self.effective_permission & 0b0111 == 0)
            && !model.starts_with('/')
            && !self.model.contains(['\\', '{', '}'])
            && !self.model.contains(":/")
            && !self.model.split('/').any(|part| part == "..")
            && !self.model.chars().any(char::is_control)
    }
}

profile_object!(ProfilePreflightResult {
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
    profile_receipt_error(code)
        || code == "media_not_found"
        || blocked_reason(code)
        || matches!(
            code,
            "invalid_handoff"
                | "invalid_shared_context"
                | "handoff_resume_unverified"
                | "context_withdrawn"
                | "handoff_unsupported"
                | "handoff_context_overflow"
                | "handoff_delivery_unconfirmed"
                | "invalid_input"
                | "invalid_timeout"
                | "unsupported_session"
                | "session_binding_missing"
                | "session_connection_changed"
                | "runtime_directory_error"
                | "official_permission_unavailable"
                | "model_route_failed"
                | "workspace_mismatch"
                | "run_busy"
                | "engine_error"
                | "deadline_exceeded"
                | "auth_required"
                | "unknown_session"
        )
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

    // Match the Go canonical fixtures byte for byte, with or without an origin.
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
        let mut profile: ProfileV1 = serde_json::from_str(&input(PROFILE)).unwrap();
        let mut graph: WorkflowV1 = serde_json::from_str(&input(GRAPH)).unwrap();
        let row: ProfileSummary = serde_json::from_str(&input(ROW)).unwrap();
        assert_eq!(profile.canonical().unwrap(), input(PROFILE));
        assert_eq!(graph.canonical().unwrap(), input(GRAPH));
        assert_eq!(serde_json::to_string(&row).unwrap(), input(ROW));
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
