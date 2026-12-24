use std::collections::HashMap;
use std::fmt;
use std::io;
use std::str::FromStr;

use serde::de::{self, DeserializeOwned, MapAccess, Visitor, value::MapAccessDeserializer};
use serde::{Deserialize, Deserializer, Serialize, Serializer};
use serde_json::value::RawValue;
use time::OffsetDateTime;
use time::format_description::well_known::Rfc3339;

pub type BridgeResult<T> = Result<T, BridgeError>;

#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct BridgeError {
    pub code: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub request_id: Option<RequestId>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub correlation_id: Option<CoreId>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub detail: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub supported_major: Option<u32>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub diagnostic: Option<Box<WorkflowDiagnostic>>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub failure: Option<Box<Failure<true>>>,
}

impl BridgeError {
    pub(crate) fn has_model_check(&self) -> bool {
        self.failure.as_ref().is_some_and(|f| f.has_model_check())
    }

    pub(crate) fn local(code: &str, detail: impl Into<String>) -> Self {
        Self {
            code: code.into(),
            request_id: None,
            correlation_id: None,
            detail: Some(detail.into()),
            supported_major: None,
            diagnostic: None,
            failure: None,
        }
    }

    pub(crate) fn invalid(detail: impl Into<String>) -> Self {
        Self::local("invalid_argument", detail)
    }

    pub(crate) fn protocol(detail: impl Into<String>) -> Self {
        Self::local("protocol_error", detail)
    }

    pub(crate) fn transport(error: io::Error) -> Self {
        Self::local("transport_error", error.kind().to_string())
    }

    pub(crate) fn with_id(mut self, id: RequestId) -> Self {
        self.request_id = Some(id);
        self
    }
}

impl fmt::Display for BridgeError {
    fn fmt(&self, out: &mut fmt::Formatter<'_>) -> fmt::Result {
        out.write_str(&self.code)?;
        if let Some(detail) = &self.detail {
            write!(out, ": {detail}")?;
        }
        Ok(())
    }
}

impl std::error::Error for BridgeError {}

/// An IPC cursor, serialized as a decimal string even above JavaScript's safe integer range.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, PartialOrd, Ord, Hash)]
pub struct Sequence(u64);

impl Sequence {
    pub const ZERO: Self = Self(0);
    pub const MAX: Self = Self(i64::MAX as u64);

    pub fn get(self) -> u64 {
        self.0
    }

    pub(crate) fn next(self) -> Option<Self> {
        (self < Self::MAX).then_some(Self(self.0 + 1))
    }
}

impl TryFrom<u64> for Sequence {
    type Error = BridgeError;

    fn try_from(value: u64) -> BridgeResult<Self> {
        if value > Self::MAX.0 {
            return Err(BridgeError::invalid("sequence exceeds the IPC range"));
        }
        Ok(Self(value))
    }
}

impl FromStr for Sequence {
    type Err = BridgeError;

    fn from_str(text: &str) -> BridgeResult<Self> {
        if text.is_empty()
            || (text.len() > 1 && text.starts_with('0'))
            || !text.bytes().all(|byte| byte.is_ascii_digit())
        {
            return Err(BridgeError::invalid(
                "expected a canonical decimal sequence",
            ));
        }
        Self::try_from(
            text.parse::<u64>()
                .map_err(|_| BridgeError::invalid("sequence exceeds the IPC range"))?,
        )
    }
}

impl fmt::Display for Sequence {
    fn fmt(&self, out: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.fmt(out)
    }
}

impl Serialize for Sequence {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.collect_str(self)
    }
}

impl<'de> Deserialize<'de> for Sequence {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        String::deserialize(deserializer)?
            .parse()
            .map_err(de::Error::custom)
    }
}

fn is_lower_hex(text: &str, length: usize) -> bool {
    text.len() == length
        && text
            .bytes()
            .all(|byte| byte.is_ascii_digit() || (b'a'..=b'f').contains(&byte))
}

fn is_hex_id(text: &str) -> bool {
    is_lower_hex(text, 32)
}

fn is_workspace_key(text: &str) -> bool {
    is_lower_hex(text, 64)
}

// A Rust str already excludes invalid Unicode. Preserve the original spelling
// for equality, UTF-8 ordering and references, including surrounding spaces.
fn valid_business_id(text: &str) -> bool {
    text.len() <= 64 * 4
        && text.chars().count() <= 64
        && text.chars().any(|ch| !ch.is_whitespace())
        && !text.chars().any(char::is_control)
}

fn valid_root_role(role: &str) -> bool {
    role != "web" && valid_business_id(role)
}

fn is_request_id(text: &str) -> bool {
    (1..=64).contains(&text.len())
        && text
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || b"_.:-".contains(&byte))
}

macro_rules! id_type {
    ($(#[$doc:meta])* $name:ident, $valid:ident, $description:literal) => {
        $(#[$doc])*
        #[derive(Debug, Clone, PartialEq, Eq, Hash, Serialize, Deserialize)]
        #[serde(try_from = "String")]
        pub struct $name(String);

        impl $name {
            pub fn as_str(&self) -> &str {
                &self.0
            }
        }

        impl TryFrom<String> for $name {
            type Error = BridgeError;

            fn try_from(text: String) -> BridgeResult<Self> {
                if !$valid(&text) {
                    return Err(BridgeError::invalid($description));
                }
                Ok(Self(text))
            }
        }

        impl FromStr for $name {
            type Err = BridgeError;

            fn from_str(text: &str) -> BridgeResult<Self> {
                Self::try_from(text.to_owned())
            }
        }

        impl fmt::Display for $name {
            fn fmt(&self, out: &mut fmt::Formatter<'_>) -> fmt::Result {
                out.write_str(&self.0)
            }
        }
    };
}

id_type!(
    /// A Core instance, tree, task, or run identifier.
    CoreId,
    is_hex_id,
    "invalid Core identifier"
);
id_type!(WorkspaceKey, is_workspace_key, "invalid workspace key");
id_type!(
    /// A request identifier or the identifier of one physical subscription.
    RequestId,
    is_request_id,
    "invalid request identifier"
);

impl RequestId {
    pub(crate) fn new() -> BridgeResult<Self> {
        let mut bytes = [0_u8; 16];
        getrandom::fill(&mut bytes)
            .map_err(|err| BridgeError::local("random_failed", err.to_string()))?;
        Ok(Self(lower_hex(&bytes)))
    }
}

pub(crate) fn lower_hex(bytes: &[u8]) -> String {
    use fmt::Write as _;
    let mut text = String::with_capacity(bytes.len() * 2);
    for byte in bytes {
        write!(text, "{byte:02x}").expect("writing to a String succeeds");
    }
    text
}

pub use super::generated::{Capability, InspectionMethod, MethodSpec, Mode, ipc_method};

#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct Negotiated {
    pub mode: Mode,
    pub major: u32,
    pub minor: u32,
    pub instance_id: CoreId,
    pub capabilities: Vec<Capability>,
    // Desktop-only result of the read on this main pipe. Never a hello grant.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub handoff_continuity: bool,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub tool_call_sequences: bool,
}

impl Negotiated {
    pub fn supports(&self, capability: Capability) -> bool {
        self.major == super::MAJOR && self.minor == super::MINOR && self.capabilities.contains(&capability)
    }

    pub fn allows(&self, method: &str) -> bool {
        ipc_method(method).is_some_and(|m| {
            m.connection != "diagnostics" && self.supports(m.group) && (m.ephemeral || self.mode == Mode::Persistent)
        })
    }

    pub(crate) fn supports_local_command(&self) -> bool {
        self.allows("config_apply")
    }

    pub fn supports_image_chunked(&self) -> bool {
        self.supports(Capability::Media)
    }

    pub fn supports_video_input(&self) -> bool {
        self.supports(Capability::Media)
    }
}

// An optional IPC field may be omitted, but cannot be null unless explicitly nullable.
fn present<'de, D, T>(deserializer: D) -> Result<Option<T>, D::Error>
where
    D: Deserializer<'de>,
    T: Deserialize<'de>,
{
    T::deserialize(deserializer).map(Some)
}

// Serde's struct deserializer also accepts positional arrays. These wire types
// require objects, even when nested inside arrays or other objects.
fn deserialize_object<'de, D, T>(deserializer: D) -> Result<T, D::Error>
where
    D: Deserializer<'de>,
    T: Deserialize<'de>,
{
    struct ObjectVisitor<T>(std::marker::PhantomData<T>);
    impl<'de, T: Deserialize<'de>> Visitor<'de> for ObjectVisitor<T> {
        type Value = T;

        fn expecting(&self, out: &mut fmt::Formatter<'_>) -> fmt::Result {
            out.write_str("a JSON object")
        }

        fn visit_map<A: MapAccess<'de>>(self, map: A) -> Result<T, A::Error> {
            T::deserialize(MapAccessDeserializer::new(map))
        }
    }
    deserializer.deserialize_map(ObjectVisitor(std::marker::PhantomData))
}

// Serde also accepts {"variant": null} for unit variants. IPC requires a string.
macro_rules! wire_enum {
    ($(#[$attr:meta])* pub enum $name:ident {
        $($variant:ident => $wire:literal),+ $(,)?
    }) => {
        $(#[$attr])*
        pub enum $name {
            $(#[serde(rename = $wire)] $variant),+
        }

        impl<'de> Deserialize<'de> for $name {
            fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
                let value = String::deserialize(deserializer)?;
                match value.as_str() {
                    $($wire => Ok(Self::$variant),)+
                    _ => Err(de::Error::unknown_variant(&value, &[$($wire),+])),
                }
            }
        }
    };
}

pub(super) use wire_enum;
pub use super::generated::TreeKind;

impl Default for TreeKind {
    fn default() -> Self {
        Self::Agent
    }
}

macro_rules! wire_object {
    ($(#[$doc:meta])* $vis:vis struct $name:ident {
        $($(#[$field_attr:meta])* $field:ident: $type:ty),* $(,)?
    }) => {
        $(#[$doc])*
        #[derive(Debug, Clone, Serialize)]
        $vis struct $name {
            $($(#[$field_attr])* pub $field: $type),*
        }

        impl<'de> Deserialize<'de> for $name {
            fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
                #[derive(Deserialize)]
                #[serde(deny_unknown_fields)]
                struct Fields {
                    $($(#[$field_attr])* $field: $type),*
                }
                let Fields { $($field),* } = deserialize_object(deserializer)?;
                Ok(Self { $($field),* })
            }
        }
    };
}

mod candidate;
pub use candidate::{CandidateNotice, CandidateStep};
pub(super) use candidate::turn_effort as valid_turn_effort;
mod failure;
pub use failure::Failure;
type TurnFailure = Failure<false, true>;
mod config;
pub use config::*;
mod execution_index;
pub use execution_index::*;
mod model_usage;
pub use model_usage::*;
mod history;
pub use history::*;
mod inspection;
pub use inspection::*;
mod logs;
pub use logs::*;
mod media;
pub use media::*;
mod model_rules;
pub use model_rules::*;
mod profiles;
pub use profiles::*;
mod checkpoint;
pub use checkpoint::*;
mod root_turns;
pub use root_turns::*;
mod turn_rules;
pub use turn_rules::*;
mod turn_usage;
pub use turn_usage::*;
mod shared_context;
pub use shared_context::*;
mod task_notebook;
pub use task_notebook::*;
mod steering;
pub use steering::*;
mod workflow_control;
pub use workflow_control::*;
mod workflow_view;
pub use workflow_view::*;
mod workflows;
pub use workflows::*;
mod root_worktree;
pub use root_worktree::*;
mod workspace_diff;
pub use workspace_diff::*;
mod workspace_git_summary;
pub use workspace_git_summary::*;

wire_object!(
    pub struct HandoffCapabilitiesParams {
        version: u32,
    }
);
wire_object!(
    pub struct HandoffCapabilitiesResult {
        version: u32,
    }
);
wire_object!(
    pub struct ToolCallCapabilitiesParams {
        version: u32,
    }
);
// Both probes use the same closed reply shape. The pending request ID
// distinguishes their responses, even when one probe is unsupported.
pub type ToolCallCapabilitiesResult = HandoffCapabilitiesResult;

wire_object!(
    pub struct GetCommandReceiptParams {
        origin_instance: CoreId,
        request_id: RequestId,
        method: String,
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum CommandReceiptState {
        Pending => "pending",
        Done => "done",
        Unknown => "unknown",
    }
);
wire_object!(
    pub struct CommandReceipt {
        state: CommandReceiptState,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        reply: Option<String>,
    }
);
wire_object!(
    pub struct GetCommandReceiptResult {
        command_receipt: CommandReceipt,
    }
);

wire_object!(
    pub struct ListRootsParams {
        workspace: String,
    }
);

const WORKSPACE_INDEX_LIMIT: usize = 50;

wire_object!(
    pub struct ListWorkspacesParams {
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        after_key: Option<WorkspaceKey>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        limit: Option<usize>,
    }
);
wire_object!(
    pub struct ListSessionsParams {
        workspace: String,
        #[serde(default, skip_serializing_if = "std::ops::Not::not")]
        include_model: bool,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        after_id: Option<CoreId>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        limit: Option<usize>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        archived: Option<bool>,
    }
);

pub(super) fn validate_index_limit(limit: Option<usize>) -> BridgeResult<()> {
    if limit.is_some_and(|n| !(1..=WORKSPACE_INDEX_LIMIT).contains(&n)) {
        return Err(BridgeError::invalid("index limit must be in 1..=50"));
    }
    Ok(())
}

wire_object!(
    pub struct RenameRootParams {
        workspace: String,
        tree_id: CoreId,
        base_head_seq: Sequence,
        title: String,
    }
);
wire_object!(
    pub struct DeleteRootParams {
        workspace: String,
        tree_id: CoreId,
        base_head_seq: Sequence,
    }
);
wire_object!(
    pub struct SetRootArchivedParams {
        workspace: String,
        tree_id: CoreId,
        base_head_seq: Sequence,
        archived: bool,
    }
);
wire_object!(
    pub struct SetRootPinnedParams {
        workspace: String,
        tree_id: CoreId,
        base_head_seq: Sequence,
        pinned: bool,
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum RootResolutionState {
        Failed => "failed",
        Cancelled => "cancelled",
    }
);
wire_object!(
    pub struct ResolveRootRunParams {
        workspace: String,
        tree_id: CoreId,
        base_head_seq: Sequence,
        state: RootResolutionState,
        confirmed: bool,
    }
);


fn valid_session_title(title: &str) -> bool {
    title.len() <= 256
        && !title.trim().is_empty()
        && title.chars().count() <= 64
        && !title
            .chars()
            .any(|c| c.is_control() || matches!(c, '\u{2028}' | '\u{2029}'))
}

pub(super) fn validate_session_write(
    workspace: &str,
    base_head_seq: Sequence,
    title: Option<&str>,
) -> BridgeResult<()> {
    if workspace.is_empty()
        || base_head_seq == Sequence::ZERO
        || title.is_some_and(|text| !valid_session_title(text))
    {
        return Err(BridgeError::invalid(
            "invalid session management parameters",
        ));
    }
    Ok(())
}

pub(crate) fn session_receipt_error(code: &str) -> bool {
    task_cancel_receipt_error(code)
        || matches!(
            code,
            "run_busy"
                | "run_unresolved"
                | "head_conflict"
                | "delete_incomplete"
                | "invalid_title"
                | "session_archived"
                | "not_archived"
        )
}

pub(crate) fn task_cancel_receipt_error(code: &str) -> bool {
    matches!(
        code,
        "not_found"
            | "invalid_workspace"
            | "storage_error"
            | "core_closing"
            | "protocol_error"
            | "unsupported_command"
            | "instance_changed"
            | "request_id_conflict"
            | "idempotency_full"
            | "receipt_too_large"
            | "invalid_result"
            | "command_failed"
            | "session_archived"
    )
}

// A rejected field, peer code or transport diagnostic can contain a path or title.
pub(crate) fn session_manage_error(mut error: BridgeError) -> BridgeError {
    error.detail = None;
    error.supported_major = None;
    if !session_receipt_error(&error.code)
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

wire_object!(
    pub struct RootViewParams {
        workspace: String,
        tree_id: CoreId,
    }
);
profiles::profile_object!(
    RootHistoryParams {
        workspace: String,
        tree_id: CoreId,
        head_seq: Sequence,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        run_id: Option<CoreId>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        before_seq: Option<Sequence>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        after_seq: Option<Sequence>,
        #[serde(default, skip_serializing_if = "std::ops::Not::not")]
        include_input: bool,
        #[serde(default, skip_serializing_if = "std::ops::Not::not")]
        include_media: bool,
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum CatalogView {
        Saved => "saved",
        Running => "running",
    }
);

wire_object!(
    pub struct ConfigCatalogParams {
        view: CatalogView,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        cursor: Option<String>,
    }
);


wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum PromptLanguage {
        Zh => "zh",
        En => "en",
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize)]
    pub enum PermissionTier {
        Plan => "plan",
        Work => "work",
        Full => "full",
    }
);

impl PermissionTier {
    fn mode(self) -> &'static str {
        match self {
            Self::Plan => "plan",
            Self::Work | Self::Full => "agent",
        }
    }
}

fn validate_tier(tier: Option<PermissionTier>, mode: Option<&str>) -> BridgeResult<()> {
    if mode.is_some_and(|m| !matches!(m, "agent" | "plan") || tier.is_some_and(|t| t.mode() != m)) {
        return Err(BridgeError::invalid("invalid permission tier or mode"));
    }
    Ok(())
}

wire_object!(
    #[derive(PartialEq, Eq)]
    pub struct PermissionRuleSummary {
        sha256: String,
        restricted: bool,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        denied_tools: Option<String>,
    }
);

impl PermissionRuleSummary {
    pub(super) fn valid(&self) -> bool {
        is_lower_hex(&self.sha256, 64)
            && self.denied_tools.as_deref().is_none_or(|names| {
                self.restricted
                    && names.split(',').is_sorted_by(|a, b| a < b)
                    && names.split(',').all(|name| {
                        matches!(
                            name,
                            "read"
                                | "write"
                                | "edit"
                                | "glob"
                                | "grep"
                                | "shell"
                                | "mcp"
                                | "task"
                                | "list_models"
                                | "ask_user"
                                | "skills_list"
                                | "skill_view"
                                | "web_search"
                                | "web_extract"
                                | "generate_image"
                                | "recall_context"
                                | "task_notebook"
                        )
                    })
            })
    }
}

fn validate_turn_overrides(prompt: Option<&str>, model: Option<&str>) -> BridgeResult<()> {
    if prompt.is_some_and(|s| s.len() > super::generated::MAX_SYSTEM_PROMPT_BYTES)
        || model.is_some_and(|m| !workflows::valid_model(m))
    {
        return Err(BridgeError::invalid("invalid turn overrides"));
    }
    Ok(())
}

profiles::profile_object!(
    StartTurnParams {
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        system_prompt: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        subagent_model: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        skip_history_media: Option<bool>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        permission_tier: Option<PermissionTier>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        prompt_language: Option<PromptLanguage>,
        workspace: String,
        input: String,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        effort: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        session_id: Option<CoreId>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        driver: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        provider: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        model: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        mode: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        role: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        handoff: Option<HandoffConfirmation>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        profile_ref: Option<ProfileRef>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        attachments: Option<Vec<MediaAttachment>>,
    }
);

impl StartTurnParams {
    pub(super) fn validate(&self, media: bool) -> BridgeResult<()> {
        validate_tier(self.permission_tier, self.mode.as_deref())?;
        validate_turn_overrides(self.system_prompt.as_deref(), self.subagent_model.as_deref())?;
        if self.input.len() > super::generated::MAX_INPUT_BYTES {
            return Err(BridgeError::invalid("turn input exceeds 1 MiB"));
        }
        if self
            .role
            .as_deref()
            .is_some_and(|role| !valid_root_role(role))
        {
            return Err(BridgeError::invalid("invalid root role"));
        }
        if self.effort.as_ref().is_some_and(|value| {
            !valid_turn_effort(self.driver.as_deref().unwrap_or("native"), value)
        }) {
            return Err(BridgeError::invalid("invalid turn effort"));
        }
        if media || self.attachments.is_some() || self.handoff.is_some() {
            self.validate_media_turn()?;
        }
        if self.attachments.is_none() && self.input.trim().is_empty() {
            return Err(BridgeError::invalid("turn input is required"));
        }
        if self.profile_ref.is_some() {
            validate_profile_workspace(Some(&self.workspace), None)?;
            if self.handoff.is_some() || self.permission_tier.is_some() {
                return Err(BridgeError::invalid("invalid profile start"));
            }
        } else if self
            .handoff
            .as_ref()
            .is_some_and(|handoff| !handoff.confirmed || !handoff.matches(&self.input))
        {
            return Err(BridgeError::invalid("handoff must be explicitly confirmed"));
        }
        Ok(())
    }
}

wire_object!(
    pub struct HandoffConfirmation {
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        context: Option<HandoffContext>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        action: Option<HandoffAction>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        confirm_new: Option<bool>,
        confirmed: bool,
        base_seq: Sequence,
        body: String,
        confirmation_sha256: String,
    }
);

fn valid_handoff_body(body: &str) -> bool {
    body.len() <= super::MAX_HANDOFF_BODY && !body.trim().is_empty()
}

wire_object!(
    pub struct RunParams {
        tree_id: CoreId,
        run_id: CoreId,
    }
);
wire_object!(
    pub struct CancelTaskParams {
        workspace: String,
        tree_id: CoreId,
        run_id: CoreId,
        task_id: CoreId,
        admission_seq: Sequence,
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum InteractionKind {
        Approval => "approval",
        Question => "question",
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum ApprovalDecision {
        Allow => "allow",
        Deny => "deny",
    }
);

wire_object!(
    pub struct InteractionParams {
        tree_id: CoreId,
        task_id: CoreId,
        kind: InteractionKind,
        id: String,
    }
);
wire_object!(
    pub struct ApprovalParams {
        tree_id: CoreId,
        task_id: CoreId,
        approval_id: String,
        decision: ApprovalDecision,
    }
);
profiles::profile_object!(QuestionAnswer {
    key: String,
    answer: String,
});
profiles::profile_object!(
    QuestionParams {
        tree_id: CoreId,
        task_id: CoreId,
        question_id: String,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        answer: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        answers: Option<Vec<QuestionAnswer>>,
    }
);

fn question_group(id: &str, count: usize) -> bool {
    (2..=4).contains(&count)
        && id
            .parse::<Sequence>()
            .is_ok_and(|seq| seq != Sequence::ZERO)
}

impl QuestionParams {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        let valid = |answer: &str| !answer.is_empty() && answer.len() <= 8192;
        let accepted = match (&self.answer, &self.answers) {
            (Some(text), None) => valid(text),
            (None, Some(group)) => {
                question_group(&self.question_id, group.len())
                    && group.iter().enumerate().all(|(i, item)| {
                        item.key == format!("{}.{}", self.question_id, i + 1) && valid(&item.answer)
                    })
            }
            _ => false,
        };
        if !accepted {
            return Err(BridgeError::invalid("invalid question answer"));
        }
        Ok(())
    }
}

profiles::profile_object!(
    PrepareHandoffParams {
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        system_prompt: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        subagent_model: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        skip_history_media: Option<bool>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        permission_tier: Option<PermissionTier>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        prompt_language: Option<PromptLanguage>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        context: Option<HandoffContext>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        effort: Option<String>,
        workspace: String,
        tree_id: CoreId,
        driver: String,
        model: String,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        provider: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        mode: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        body: Option<String>,
    }
);

impl PrepareHandoffParams {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        validate_tier(self.permission_tier, self.mode.as_deref())?;
        validate_turn_overrides(self.system_prompt.as_deref(), self.subagent_model.as_deref())?;
        if !self.valid_target() || self
            .body
            .as_deref()
            .is_some_and(|body| !valid_handoff_body(body))
        {
            return Err(BridgeError::invalid(
                "handoff body must be nonblank and at most 5 MiB",
            ));
        }
        if self
            .effort
            .as_ref()
            .is_some_and(|v| !valid_turn_effort(&self.driver, v))
        {
            return Err(BridgeError::invalid("invalid handoff effort"));
        }
        Ok(())
    }
}

wire_object!(
    pub struct SubscribeParams {
        tree_id: CoreId,
        after_seq: Sequence,
    }
);
wire_object!(
    pub(crate) struct UnsubscribeParams {
        subscription_id: RequestId,
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum SubscriptionMode {
        Replay => "replay",
        Snapshot => "snapshot",
    }
);

wire_object!(
    pub struct SubscriptionBoundary {
        mode: SubscriptionMode,
        head_seq: Sequence,
    }
);

wire_object!(
    pub struct ListRootsResult {
        roots: Vec<RootSummary>,
        truncated: bool,
        partial: bool,
    }
);
wire_object!(
    pub struct RootSummary {
        root_id: CoreId,
        #[serde(default)]
        tree_kind: TreeKind,
        updated_at: String,
    }
);

wire_object!(
    pub struct ListWorkspacesResult {
        workspaces: Vec<WorkspaceSummary>,
        truncated: bool,
        partial: bool,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        next_after_key: Option<WorkspaceKey>,
    }
);
wire_object!(
    pub struct WorkspaceSummary {
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        project_root: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        project_id: Option<WorkspaceKey>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        branch: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        worktree_id: Option<CoreId>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        worktree_state: Option<WorktreeState>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        base_ref: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        base_oid: Option<String>,
        workspace_key: WorkspaceKey,
        workspace: String,
        updated_at: String,
        tree_count: i64,
    }
);
wire_object!(
    pub struct ListSessionsResult {
        sessions: Vec<SessionSummary>,
        truncated: bool,
        partial: bool,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        next_after_id: Option<CoreId>,
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum SessionAgent {
        Native => "native",
        Codex => "codex",
        Claude => "claude",
        Antigravity => "antigravity",
        KimiCode => "kimi-code",
        LocalCommand => "local-command",
        Unknown => "unknown",
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum SessionState {
        Running => "running",
        Waiting => "waiting",
        Completed => "completed",
        Failed => "failed",
        Cancelled => "cancelled",
        Unresolved => "unresolved",
        Unknown => "unknown",
    }
);

wire_object!(
    pub struct SessionSummary {
        #[serde(default)]
        tree_kind: TreeKind,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        project_root: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        project_id: Option<WorkspaceKey>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        branch: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        worktree_id: Option<CoreId>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        worktree_state: Option<WorktreeState>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        base_ref: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        base_oid: Option<String>,
        tree_id: CoreId,
        title: String,
        updated_at: String,
        head_seq: Sequence,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        model_ref: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        agent: Option<SessionAgent>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        state: Option<SessionState>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        archived_at: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        pinned_at: Option<String>,
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum CatalogBasis {
        Saved => "saved",
        Running => "running",
        Prospective => "prospective",
    }
);

wire_object!(
    pub struct CatalogPage {
        view: CatalogView,
        basis: CatalogBasis,
        main: String,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        models: Option<CatalogBindings>,
        items: Vec<CatalogItem>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        next_cursor: Option<String>,
    }
);

wire_object!(
    pub struct CatalogBindings {
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        subagent: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        compact: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        web: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        image: Option<String>,
    }
);

wire_object!(
    pub struct CatalogItem {
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        display_name: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        enabled: Option<bool>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        usage_access: Option<bool>,
        provider_id: String,
        driver: String,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        model: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        name: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        efforts: Option<Vec<String>>,
        manual: bool,
        capabilities: CatalogCapabilities,
    }
);

wire_object!(
    pub struct CatalogCapabilities {
        root: CatalogCapability,
        plan: CatalogCapability,
        explore: CatalogCapability,
        child: CatalogCapability,
        host_tasks: CatalogCapability,
        worktree: CatalogCapability,
        web: CatalogCapability,
        resume: CatalogCapability,
        handoff: CatalogCapability,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        continuity: Option<HandoffContinuity>,
    }
);

wire_object!(
    pub struct HandoffContinuity {
        resume: CatalogCapability,
        progress_proof: CatalogCapability,
        structured_history: CatalogCapability,
        text_context: CatalogCapability,
        context_recall: CatalogCapability,
        delivery_receipt: CatalogCapability,
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum CatalogCapabilityState {
        Allowed => "allowed",
        Blocked => "blocked",
        Conditional => "conditional",
    }
);

wire_object!(
    #[derive(PartialEq, Eq)]
    pub struct CatalogCapability {
        state: CatalogCapabilityState,
        reason: String,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        conditions: Option<Vec<String>>,
    }
);

impl CatalogCapability {
    fn allowed(&self) -> bool {
        self.state == CatalogCapabilityState::Allowed
            && self.reason == "supported"
            && self.conditions.is_none()
    }

    fn blocked(&self, reason: &str) -> bool {
        self.state == CatalogCapabilityState::Blocked
            && self.reason == reason
            && self.conditions.is_none()
    }

    fn conditional(&self, reason: &str) -> bool {
        self.state == CatalogCapabilityState::Conditional
            && self.reason == reason
            && matches!(self.conditions.as_deref(), Some([condition]) if condition == reason)
    }
}

impl HandoffContinuity {
    fn valid(&self, preview: bool) -> bool {
        let proof = &self.progress_proof;
        let recall = &self.context_recall;
        let acp = |v: &CatalogCapability, reason: &str| {
            v.allowed() || v.blocked(reason) || v.conditional("acp_resume_required")
        };
        acp(&self.resume, "resume_unavailable")
            && acp(&self.text_context, "text_context_unsupported")
            && acp(&self.delivery_receipt, "delivery_receipt_unsupported")
            && (self.structured_history.allowed()
                || self
                    .structured_history
                    .blocked("structured_history_unsupported"))
            && (proof.allowed()
                || proof.blocked("progress_proof_unsupported")
                || preview
                    && (proof.conditional("progress_verification_required")
                        || [
                            "resume_point_missing",
                            "handoff_history_unverified",
                            "handoff_resume_unverified",
                            "context_withdrawn",
                        ]
                        .iter()
                        .any(|reason| proof.blocked(reason))))
            && (recall.blocked("context_recall_unsupported")
                || if preview {
                    recall.allowed() || recall.blocked("recall_registration_required")
                } else {
                    recall.conditional("recall_registration_required")
                })
    }

    fn valid_catalog(&self, caps: &CatalogCapabilities) -> bool {
        use CatalogCapabilityState::*;
        let root = &caps.root;
        if root.state == Blocked {
            return super::token(&root.reason)
                && root.reason != "supported"
                && root.conditions.is_none()
                && [
                    &self.resume,
                    &self.progress_proof,
                    &self.structured_history,
                    &self.text_context,
                    &self.context_recall,
                    &self.delivery_receipt,
                    &caps.resume,
                    &caps.handoff,
                ]
                .into_iter()
                .all(|v| v == root);
        }
        root.allowed()
            && self.valid(false)
            && caps.resume == self.resume
            && match (self.text_context.state, self.delivery_receipt.state) {
                (Blocked, _) | (_, Blocked) => caps.handoff.blocked("handoff_unsupported"),
                (Conditional, _) => caps.handoff == self.text_context,
                _ => caps.handoff == self.delivery_receipt,
            }
    }

    fn permits(&self, plan: Option<&HandoffPlan>) -> bool {
        use CatalogCapabilityState::Blocked;
        self.valid(true)
            && self.text_context.state != Blocked
            && self.delivery_receipt.state != Blocked
            && plan.is_none_or(|p| match (p.action, p.reason.as_deref()) {
                (HandoffAction::Resume, _) => {
                    self.resume.state != Blocked && self.progress_proof.state != Blocked
                }
                (_, Some("resume_unavailable")) => {
                    self.resume.state == Blocked && self.resume.reason == "resume_unavailable"
                }
                (_, Some("resume_unsupported")) => {
                    self.resume.state != Blocked && self.progress_proof.state == Blocked
                }
                _ => true,
            })
    }
}

wire_object!(
    pub struct TreeNode {
        task_id: String,
        parent_task_id: String,
        state: String,
    }
);
wire_object!(
    pub struct PartialText {
        task_id: String,
        text: String,
        truncated: bool,
    }
);
wire_object!(
    pub struct Pending {
        kind: InteractionKind,
        id: String,
        task_id: String,
    }
);
wire_object!(
    pub struct RootReply {
        text: String,
        truncated: bool,
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum RunState {
        Running => "running",
        Completed => "completed",
        Failed => "failed",
        Cancelled => "cancelled",
    }
);

wire_object!(
    pub struct RootView {
        tree_id: CoreId,
        #[serde(default)]
        tree_kind: TreeKind,
        run_id: CoreId,
        start_seq: Sequence,
        head_seq: Sequence,
        state: RunState,
        selection: HandoffSelection,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        handoff_state: Option<HandoffState>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        effort: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        effort_locked: Option<bool>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        archived_at: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        pinned_at: Option<String>,
        tree_state: Vec<TreeNode>,
        pending: Vec<Pending>,
        root_reply: RootReply,
    }
);

wire_object!(
    pub struct StartTurnResult {
        tree_id: CoreId,
        run_id: CoreId,
    }
);

wire_object!(
    pub struct RootHistoryPage {
        tree_id: CoreId,
        head_seq: Sequence,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        run_id: Option<CoreId>,
        records: Vec<RootHistoryRecord>,
        has_more: bool,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        next_before_seq: Option<Sequence>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        next_after_seq: Option<Sequence>,
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, Serialize)]
    pub enum HistoryRecordType {
        RunStarted => "run.started",
        SteerApplied => "steer.applied",
        RunFinished => "run.finished",
        CandidateSwitched => "candidate.switched",
        Delta => "delta",
        Thinking => "thinking",
        AssistantEnd => "assistant_end",
        ModelFallback => "model_fallback",
        ToolStart => "tool_start",
        ToolProgress => "tool_progress",
        ToolEnd => "tool_end",
    }
);

profiles::profile_object!(
    RootHistoryRecord {
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        failure: Option<TurnFailure>,
        seq: Sequence,
        at: String,
        run_id: CoreId,
        #[serde(rename = "type")]
        record_type: HistoryRecordType,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        tool_call_seq: Option<Sequence>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        steer_id: Option<RequestId>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        steered: Option<bool>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        reason: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        candidate: Option<CandidateNotice>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        text: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        tool: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        state: Option<RunState>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        input: Option<HistoryInput>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        media: Option<MediaRef>,
    }
);

profiles::profile_object!(
    InteractionQuestion {
        key: String,
        question: String,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        options: Option<Vec<String>>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        descriptions: Option<Vec<String>>,
        multiple: bool,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        choice_only: Option<bool>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        answer_separator: Option<String>,
    }
);
profiles::profile_object!(
    InteractionDetail {
        tree_id: CoreId,
        task_id: CoreId,
        kind: InteractionKind,
        id: String,
        run_id: CoreId,
        lineage: Vec<LineageEntry>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        effects: Option<u8>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        summary: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        media: Option<Vec<MediaRef>>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        question: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        options: Option<Vec<String>>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        multiple: Option<bool>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        descriptions: Option<Vec<String>>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        choice_only: Option<bool>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        answer_separator: Option<String>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        questions: Option<Vec<InteractionQuestion>>,
    }
);
wire_object!(
    pub struct LineageEntry {
        task_id: CoreId,
        admission_seq: Sequence,
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum HandoffState {
        Pending => "pending",
        Applied => "applied",
        Unconfirmed => "unconfirmed",
    }
);

// Root views, handoff previews and historical handoffs share this wire field.
fn root_role<'de, D: Deserializer<'de>>(deserializer: D) -> Result<String, D::Error> {
    let role = String::deserialize(deserializer)?;
    if !valid_root_role(&role) {
        return Err(de::Error::custom("invalid root role"));
    }
    Ok(role)
}

wire_object!(
    #[derive(PartialEq, Eq)]
    pub struct HandoffSelection {
        driver: String,
        provider: String,
        model: String,
        #[serde(deserialize_with = "root_role")]
        role: String,
        requested_mode: String,
        effective_mode: String,
        effective_permission: u8,
        permission_tier: PermissionTier,
        permission_rules: PermissionRuleSummary,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        backend_ref: Option<String>,
    }
);

wire_object!(
    #[derive(PartialEq, Eq)]
    pub struct HandoffBinding {
        seq: Sequence,
        selection: HandoffSelection,
    }
);
wire_object!(
    pub struct PreparedHandoff {
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        continuity: Option<HandoffContinuity>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        plan: Option<HandoffPlan>,
        source: HandoffBinding,
        target: HandoffSelection,
        base_seq: Sequence,
        bytes: usize,
        sha256: String,
        confirmation_sha256: String,
        body: String,
    }
);

impl PreparedHandoff {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        use sha2::{Digest, Sha256};
        if self.source.seq == Sequence::ZERO || self.source.seq > self.base_seq
            || !self.source.selection.valid_handoff_to(&self.target)
            || self.target.backend_ref.is_some() != self.plan.as_ref().is_some_and(|p| p.action == HandoffAction::Resume)
            || self.plan.as_ref().is_some_and(|p| !p.valid(self))
            || self
                .continuity
                .as_ref()
                .is_some_and(|v| !v.permits(self.plan.as_ref()))
            || !valid_handoff_body(&self.body)
            || self.bytes != self.body.len()
            || self.sha256 != lower_hex(&Sha256::digest(self.body.as_bytes()))
            || !is_lower_hex(&self.confirmation_sha256, 64)
        {
            return Err(BridgeError::protocol("invalid handoff preview"));
        }
        Ok(())
    }
}

wire_object!(
    pub struct TurnHandoff {
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        import: Option<HandoffImport>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        reason: Option<String>,
        source: HandoffBinding,
        target: HandoffSelection,
        base_seq: Sequence,
        bytes: usize,
        sha256: String,
        confirmation_sha256: String,
        state: HandoffState,
        effective_binding: HandoffBinding,
    }
);

wire_object!(
    pub struct TreeEvent {
        seq: Sequence,
        at: String,
        #[serde(rename = "type")]
        event_type: String,
        payload: Box<RawValue>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        candidate: Option<CandidateNotice>,
    }
);

wire_object!(
    pub struct TreeSnapshot {
        tree_id: CoreId,
        snapshot_seq: Sequence,
        tree_state: Vec<TreeNode>,
        partial_text: Vec<PartialText>,
        pending: Vec<Pending>,
    }
);

fn valid_timestamp(text: &str) -> Option<OffsetDateTime> {
    let bytes = text.as_bytes();
    if !matches!(bytes.len(), 20 | 22..=30)
        || bytes[10] != b'T'
        || bytes.last() != Some(&b'Z')
        || bytes[17] >= b'6'
        || (bytes.len() > 20 && bytes[19] != b'.')
    {
        return None;
    }
    OffsetDateTime::parse(text, &Rfc3339).ok()
}

fn valid_session_timestamps(archived_at: Option<&str>, pinned_at: Option<&str>) -> bool {
    match (archived_at, pinned_at) {
        (None, None) => true,
        (Some(at), None) | (None, Some(at)) => valid_timestamp(at).is_some(),
        (Some(_), Some(_)) => false,
    }
}

impl ListRootsResult {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        let count = self.roots.len();
        if count > 50 || self.truncated && count != 50 || self.partial && count == 0 {
            return Err(BridgeError::protocol("invalid list_roots count or flags"));
        }
        let mut ids = std::collections::HashSet::new();
        let mut previous = None;
        for root in &self.roots {
            let at = valid_timestamp(&root.updated_at)
                .ok_or_else(|| BridgeError::protocol("invalid list_roots timestamp"))?;
            if !ids.insert(&root.root_id)
                || previous
                    .is_some_and(|(time, id)| time < at || time == at && id > root.root_id.as_str())
            {
                return Err(BridgeError::protocol(
                    "unordered or duplicate list_roots entry",
                ));
            }
            previous = Some((at, root.root_id.as_str()));
        }
        Ok(())
    }
}

// Escaped paths can exhaust the frame budget before the requested page size.
fn validate_index_page(
    count: usize,
    truncated: bool,
    last: &str,
    next: Option<&str>,
) -> BridgeResult<()> {
    if count > WORKSPACE_INDEX_LIMIT
        || truncated != next.is_some()
        || next.is_some_and(|cursor| cursor != last)
    {
        return Err(BridgeError::protocol("invalid index page size or cursor"));
    }
    Ok(())
}

impl ListWorkspacesResult {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        let mut last = "";
        for entry in &self.workspaces {
            if entry.workspace_key.as_str() <= last
                || entry.workspace.is_empty()
                || valid_timestamp(&entry.updated_at).is_none()
                || !entry.valid_project()
                || entry.tree_count < 0
                || entry.tree_count == 0 && entry.worktree_state != Some(WorktreeState::Active)
                || match &entry.worktree_id {
                    Some(id) => !root_worktree::root_path(&entry.workspace, id)
                        || entry.project_id.as_ref() == Some(&entry.workspace_key),
                    None => entry.project_root.as_ref().is_some_and(|root| *root != entry.workspace)
                        || entry.project_id.as_ref().is_some_and(|id| *id != entry.workspace_key),
                }
            {
                return Err(BridgeError::protocol("invalid list_workspaces entry"));
            }
            last = entry.workspace_key.as_str();
        }
        validate_index_page(
            self.workspaces.len(),
            self.truncated,
            last,
            self.next_after_key.as_ref().map(WorkspaceKey::as_str),
        )
    }

    pub(super) fn matches(&self, params: &ListWorkspacesParams) -> bool {
        self.workspaces.len() <= params.limit.unwrap_or(WORKSPACE_INDEX_LIMIT)
            && (!self.partial || !self.workspaces.is_empty() || params.after_key.is_some())
            && self
                .workspaces
                .first()
                .zip(params.after_key.as_ref())
                .is_none_or(|(first, key)| first.workspace_key.as_str() > key.as_str())
    }
}

impl ListSessionsResult {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        let mut last = "";
        for entry in &self.sessions {
            if entry.tree_id.as_str() <= last
                || valid_timestamp(&entry.updated_at).is_none()
                || entry.head_seq == Sequence::ZERO
                || !entry.valid_project()
                || !valid_session_title(&entry.title)
                || !entry
                    .model_ref
                    .as_deref()
                    .is_none_or(turn_usage::model_reference)
                || entry.agent.is_some() != entry.state.is_some()
                || !valid_session_timestamps(entry.archived_at.as_deref(), entry.pinned_at.as_deref())
            {
                return Err(BridgeError::protocol("invalid list_sessions entry"));
            }
            last = entry.tree_id.as_str();
        }
        validate_index_page(
            self.sessions.len(),
            self.truncated,
            last,
            self.next_after_id.as_ref().map(CoreId::as_str),
        )
    }

    pub(super) fn matches(&self, params: &ListSessionsParams) -> bool {
        // A partial scan can have healthy trees only in other workspaces.
        self.sessions.len() <= params.limit.unwrap_or(WORKSPACE_INDEX_LIMIT)
            && self.sessions.iter().all(|row| {
                row.archived_at.is_some() == params.archived.unwrap_or(false)
                    && (params.include_model || row.model_ref.is_none())
            })
            && self
                .sessions
                .first()
                .zip(params.after_id.as_ref())
                .is_none_or(|(first, id)| first.tree_id.as_str() > id.as_str())
    }
}

impl CatalogPage {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        if !matches!(
            (self.view, self.basis),
            (CatalogView::Saved, CatalogBasis::Saved)
                | (
                    CatalogView::Running,
                    CatalogBasis::Running | CatalogBasis::Prospective
                )
        ) || self.next_cursor.as_deref() == Some("")
        {
            return Err(BridgeError::protocol("invalid catalog source or cursor"));
        }
        for item in &self.items {
            let caps = &item.capabilities;
            if let Some(v) = &caps.continuity
                && !v.valid_catalog(caps)
            {
                return Err(BridgeError::protocol(
                    "invalid catalog handoff capabilities",
                ));
            }
            let model_valid = item.model.as_ref().is_none_or(|reference| {
                reference.split_once('/').is_some_and(|(provider, model)| {
                    provider == item.provider_id && !model.is_empty()
                })
            });
            if item.efforts.as_ref().is_some_and(|levels| {
                item.model.is_none() || !config::valid_levels(&item.driver, levels)
            }) {
                return Err(BridgeError::protocol("invalid catalog efforts"));
            }
            if item.provider_id.is_empty() || item.driver.is_empty() || !model_valid {
                return Err(BridgeError::protocol("invalid catalog item"));
            }
        }
        Ok(())
    }
}

impl RootView {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        if self.start_seq == Sequence::ZERO
            || self.head_seq < self.start_seq
            || !valid_session_timestamps(self.archived_at.as_deref(), self.pinned_at.as_deref())
            || self.archived_at.is_some() && self.state == RunState::Running
            || self.root_reply.text.len() > 8192
            || self.tree_state.len() > 256
            || self.state != RunState::Running && !self.pending.is_empty()
            || self.handoff_state == Some(HandoffState::Pending) && self.state != RunState::Running
            || self.handoff_state == Some(HandoffState::Unconfirmed)
                && !matches!(self.state, RunState::Failed | RunState::Cancelled)
        {
            return Err(BridgeError::protocol("invalid root view state or bounds"));
        }
        self.selection.validate_root_binding()?;
        if self.effort.as_ref().is_some_and(|value| !valid_turn_effort(&self.selection.driver, value)) {
            return Err(BridgeError::protocol("invalid root effort"));
        }
        let mut nodes = HashMap::new();
        for node in &self.tree_state {
            let parent_valid = if node.task_id == self.tree_id.as_str() {
                node.parent_task_id.is_empty()
            } else {
                nodes.contains_key(node.parent_task_id.as_str())
            };
            if !parent_valid
                || !is_hex_id(&node.task_id)
                || !matches!(
                    node.state.as_str(),
                    "admitted"
                        | "queued"
                        | "running"
                        | "waiting"
                        | "completed"
                        | "failed"
                        | "cancelled"
                )
                || nodes.insert(node.task_id.as_str(), false).is_some()
            {
                return Err(BridgeError::protocol("invalid root view tree node"));
            }
        }
        for pending in &self.pending {
            let Some(used) = nodes.get_mut(pending.task_id.as_str()) else {
                return Err(BridgeError::protocol(
                    "pending item refers to an unknown task",
                ));
            };
            if *used || pending.id.is_empty() {
                return Err(BridgeError::protocol("invalid pending item"));
            }
            *used = true;
        }
        Ok(())
    }
}

impl HandoffSelection {
    fn valid_selection(&self) -> bool {
        let selection_value = |value: &str| !value.is_empty() && value.trim() == value;
        let model_valid = self.model.split_once('/').is_some_and(|(provider, model)| {
            selection_value(provider) && selection_value(model) && provider == self.provider
        });
        model_valid
            && selection_value(&self.driver)
            && matches!(self.requested_mode.as_str(), "agent" | "plan")
            && self.effective_mode == self.permission_tier.mode()
            && self.permission_rules.valid()
            && self.effective_permission & !0b1111 == 0
            && (self.effective_mode == "plan"
                || (self.requested_mode != "plan" && self.role != "explore"))
            && (self.effective_mode != "plan" || self.effective_permission & 0b0111 == 0)
            && self
                .backend_ref
                .as_ref()
                .is_none_or(|r| !r.trim().is_empty())
    }

    fn valid_handoff_to(&self, target: &Self) -> bool {
        shared_context::handoff_driver(&self.driver)
            && shared_context::handoff_driver(&target.driver)
            && self.validate_root_binding().is_ok()
            && target.valid_selection()
            && target.permission_rules == self.permission_rules
            && self.role == target.role
    }

    fn validate_root_binding(&self) -> BridgeResult<()> {
        if !self.valid_selection() || self.backend_ref.is_none() {
            return Err(BridgeError::protocol("invalid root view selection"));
        }
        Ok(())
    }
}

fn valid_question(
    question: &str,
    options: Option<&[String]>,
    descriptions: Option<&[String]>,
    multiple: bool,
    choice_only: Option<bool>,
    separator: Option<&str>,
) -> bool {
    let options = options.unwrap_or_default();
    !question.trim().is_empty()
        && question.len() <= 4096
        && options.len() <= 12
        && options.iter().all(|s| s.len() <= 512)
        && descriptions
            .is_none_or(|list| list.len() == options.len() && list.iter().all(|s| s.len() <= 4096))
        && choice_only.is_none_or(|only| {
            only && !multiple && !options.is_empty() && options.iter().all(|s| !s.trim().is_empty())
        })
        && separator.is_none_or(|s| s == ", " && multiple && (2..=4).contains(&options.len()))
}

impl InteractionDetail {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        let no_single = self.question.is_none()
            && self.options.is_none()
            && self.multiple.is_none()
            && self.descriptions.is_none()
            && self.choice_only.is_none()
            && self.answer_separator.is_none();
        let no_approval = self.effects.is_none() && self.summary.is_none() && self.media.is_none();
        let fields_valid = match (self.kind, &self.questions) {
            (InteractionKind::Approval, None) => {
                no_single && self.effects.is_some() && self.summary.is_some()
            }
            (InteractionKind::Approval, Some(_)) => false,
            (InteractionKind::Question, Some(group)) => {
                no_approval
                    && no_single
                    && question_group(&self.id, group.len())
                    && group.iter().enumerate().all(|(i, q)| {
                        q.key == format!("{}.{}", self.id, i + 1)
                            && (!q.multiple || q.answer_separator.is_some())
                            && valid_question(
                                &q.question,
                                q.options.as_deref(),
                                q.descriptions.as_deref(),
                                q.multiple,
                                q.choice_only,
                                q.answer_separator.as_deref(),
                            )
                    })
            }
            (InteractionKind::Question, None) => {
                no_approval
                    && self.question.as_ref().zip(self.multiple).is_some_and(
                        |(question, multiple)| {
                            valid_question(
                                question,
                                self.options.as_deref(),
                                self.descriptions.as_deref(),
                                multiple,
                                self.choice_only,
                                self.answer_separator.as_deref(),
                            )
                        },
                    )
            }
        };
        if !fields_valid
            || self.id.is_empty()
            || self.media.as_ref().is_some_and(|refs| {
                self.kind != InteractionKind::Approval
                    || self.task_id != self.tree_id
                    || self.lineage.len() != 1
                    || refs.is_empty()
                    || refs.iter().any(|r| {
                        !r.valid_for(&self.tree_id) || r.workspace_key != refs[0].workspace_key
                    })
            })
            || self.lineage.first().map(|entry| &entry.task_id) != Some(&self.tree_id)
            || self.lineage.last().map(|entry| &entry.task_id) != Some(&self.task_id)
            || self
                .lineage
                .iter()
                .any(|entry| entry.admission_seq == Sequence::ZERO)
        {
            return Err(BridgeError::protocol("invalid interaction detail"));
        }
        Ok(())
    }
}

impl RootHistoryParams {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        if self.before_seq.is_some() && self.after_seq.is_some() {
            return Err(BridgeError::invalid(
                "before_seq and after_seq are mutually exclusive",
            ));
        }
        if self.include_media {
            validate_profile_workspace(Some(&self.workspace), None)?;
        }
        if (self.include_input || self.include_media)
            && (self.workspace.is_empty()
                || self.head_seq == Sequence::ZERO
                || self
                    .before_seq
                    .or(self.after_seq)
                    .is_some_and(|seq| seq > self.head_seq))
        {
            return Err(BridgeError::invalid("invalid input history range"));
        }
        Ok(())
    }
}

// Both projections cover physical events, even when every record is filtered out.
fn history_bounds(
    head: Sequence,
    first: Option<Sequence>,
    last: Option<Sequence>,
    more: bool,
    count: usize,
) -> BridgeResult<Option<(Sequence, Sequence)>> {
    match (first, last) {
        (None, None) if head > Sequence::ZERO && !more && count == 0 => Ok(None),
        (Some(first), Some(last))
            if first > Sequence::ZERO
                && first <= last
                && last <= head
                && last.get() - first.get() < 64
                && count as u64 <= last.get() - first.get() + 1 =>
        {
            Ok(Some((first, last)))
        }
        _ => Err(BridgeError::protocol("invalid history range")),
    }
}

fn matches_history_cursors(
    head: Sequence,
    before: Option<Sequence>,
    after: Option<Sequence>,
    first: Option<Sequence>,
    last: Option<Sequence>,
    more: bool,
) -> bool {
    let (Some(first), Some(last)) = (first, last) else {
        return before.is_some_and(|seq| seq.get() <= 1) || after == Some(head);
    };
    if let Some(after) = after {
        return after.next() == Some(first) && more == (last < head);
    }
    let ends_at_cursor = match before {
        Some(before) => last.next() == Some(before),
        None => last == head,
    };
    ends_at_cursor && more == (first.get() > 1)
}

// A page may start inside a call. Once it has ended, no later record
// on the page can reference it, even if the tool names are identical.
#[derive(Default)]
struct ToolCallPage<'a>(HashMap<Sequence, (&'a CoreId, &'a str, bool)>);

impl<'a> ToolCallPage<'a> {
    fn accept(
        &mut self,
        run: &'a CoreId,
        tool: Option<&'a str>,
        kind: HistoryRecordType,
        seq: Sequence,
        call: Sequence,
        admission: Sequence,
        first: Sequence,
    ) -> bool {
        use HistoryRecordType::*;
        if tool.is_none_or(str::is_empty)
            || call <= admission
            || !match kind {
                ToolStart => call == seq,
                ToolProgress | ToolEnd => call < seq,
                _ => false,
            }
        {
            return false;
        }
        let name = tool.unwrap_or_default();
        match self.0.insert(call, (run, name, matches!(kind, ToolEnd))) {
            Some((owner, prior, ended)) => {
                !ended && owner == run && prior == name && !matches!(kind, ToolStart)
            }
            None => matches!(kind, ToolStart) || call < first,
        }
    }
}

impl RootHistoryPage {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        let Some((first, last)) = history_bounds(
            self.head_seq,
            self.next_before_seq,
            self.next_after_seq,
            self.has_more,
            self.records.len(),
        )?
        else {
            return Ok(());
        };
        let mut previous = first.get() - 1;
        let mut chain = candidate::CandidateChain::default();
        let mut tools = ToolCallPage::default();
        let mut admission = None;
        for record in &self.records {
            use HistoryRecordType::*;
            if record.failure.is_some()
                && (!matches!(record.record_type, RunFinished) || record.state != Some(RunState::Failed))
            {
                return Err(BridgeError::protocol("invalid root failure"));
            }
            if let Some(reason) = &record.reason {
                if !matches!(record.record_type, RunFinished)
                    || record.state != Some(RunState::Failed)
                    || reason != "official_permission_unavailable"
                {
                    return Err(BridgeError::protocol("invalid root failure reason"));
                }
            }
            // Even an ordinary start without a notice ends the preceding candidate chain.
            if matches!(record.record_type, RunStarted) {
                admission = Some((&record.run_id, record.seq));
            }
            if let Some(call) = record.tool_call_seq {
                if admission.is_some_and(|(owner, _)| owner != &record.run_id)
                    || !tools.accept(
                        &record.run_id,
                        record.tool.as_deref(),
                        record.record_type,
                        record.seq,
                        call,
                        admission.map_or(Sequence::ZERO, |(_, seq)| seq),
                        first,
                    )
                {
                    return Err(BridgeError::protocol("invalid root tool call"));
                }
            }
            if let Some(notice) = &record.candidate {
                let stage = match record.record_type {
                    RunStarted => candidate::Stage::Initial,
                    CandidateSwitched => candidate::Stage::Switched,
                    RunFinished if record.state == Some(RunState::Failed) => candidate::Stage::Exhausted,
                    _ => return Err(BridgeError::protocol("unexpected root candidate")),
                };
                if admission.is_some_and(|start| start != (&record.run_id, notice.admission_seq))
                    || !chain.accept(&record.run_id, record.seq, notice, stage, false, first)
                {
                    return Err(BridgeError::protocol("invalid root candidate"));
                }
            }
            let fields_valid = match record.record_type {
                CandidateSwitched if record.candidate.is_none() => false,
                RunStarted | CandidateSwitched | SteerApplied => {
                    record.text.is_none() && record.tool.is_none() && record.state.is_none()
                }
                RunFinished => {
                    record.text.is_none()
                        && record.tool.is_none()
                        && record.state.is_some_and(|state| state != RunState::Running)
                }
                Delta | Thinking | AssistantEnd => record.tool.is_none() && record.state.is_none(),
                ModelFallback => {
                    record.tool.is_none()
                        && record.state.is_none()
                        && matches!(record.text.as_deref(), Some("session" | "local"))
                }
                ToolStart | ToolProgress | ToolEnd => {
                    record.state.is_none()
                        && (record.tool.as_deref() != Some("ask_user")
                            || record.text.as_deref().unwrap_or_default().is_empty())
                }
            };
            if !fields_valid
                || record.steer_id.is_some() != matches!(record.record_type, SteerApplied)
                || record
                    .steered
                    .is_some_and(|v| !v || !matches!(record.record_type, RunStarted))
                || record.media.as_ref().is_some_and(|media| {
                    !matches!(record.record_type, RunFinished)
                        || record.state != Some(RunState::Completed)
                        || media.mime != MediaMime::Webp
                        || !media.valid_for(&self.tree_id)
                })
                || record
                    .input
                    .as_ref()
                    .is_some_and(|input| match record.record_type {
                        RunStarted => !input.valid_for(HistoryInputKind::User),
                        SteerApplied => !input.valid_steer(),
                        _ => true,
                    })
                || record.seq.get() <= previous
                || record.seq > last
                || self.run_id.as_ref().is_some_and(|id| id != &record.run_id)
                || valid_timestamp(&record.at).is_none()
            {
                return Err(BridgeError::protocol("invalid root history record"));
            }
            previous = record.seq.get();
        }
        Ok(())
    }

    pub(super) fn matches(&self, params: &RootHistoryParams) -> bool {
        if self.tree_id != params.tree_id
            || self.head_seq != params.head_seq
            || self.run_id != params.run_id
            || self.records.iter().any(|record| {
                record.media.is_some() && !params.include_media
                    || record.input.is_some()
                        != (params.include_input
                            && matches!(
                                record.record_type,
                                HistoryRecordType::RunStarted | HistoryRecordType::SteerApplied
                            ))
            })
        {
            return false;
        }
        if !params.include_input && !params.include_media && !self.records.iter().any(|r| r.candidate.is_some()) {
            return true;
        }
        // A selected run can begin or end inside the requested physical range.
        if params.run_id.is_some() {
            return match (params.before_seq, params.after_seq) {
                (Some(before), _) => self.next_after_seq.is_none_or(|last| last < before),
                (_, Some(after)) => self.next_before_seq.is_none_or(|first| first > after),
                _ => self.next_before_seq.is_some(),
            };
        }
        matches_history_cursors(
            self.head_seq,
            params.before_seq,
            params.after_seq,
            self.next_before_seq,
            self.next_after_seq,
            self.has_more,
        )
    }
}

impl TreeEvent {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        if self.seq == Sequence::ZERO
            || valid_timestamp(&self.at).is_none()
            || self.event_type.is_empty()
        {
            return Err(BridgeError::protocol(
                "invalid event sequence, timestamp or type",
            ));
        }
        Ok(())
    }
}

impl TreeSnapshot {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        if self
            .tree_state
            .iter()
            .any(|node| node.task_id.is_empty() || node.state.is_empty())
            || self.partial_text.iter().any(|text| text.task_id.is_empty())
            || self
                .pending
                .iter()
                .any(|item| item.task_id.is_empty() || item.id.is_empty())
        {
            return Err(BridgeError::protocol(
                "invalid snapshot tree or pending item",
            ));
        }
        Ok(())
    }
}

pub(super) fn decode_json<T: DeserializeOwned>(raw: &RawValue) -> BridgeResult<T> {
    serde_json::from_str(raw.get()).map_err(|err| BridgeError::protocol(err.to_string()))
}
