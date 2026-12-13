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
    pub detail: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub supported_major: Option<u32>,
}

impl BridgeError {
    pub(crate) fn local(code: &str, detail: impl Into<String>) -> Self {
        Self {
            code: code.into(),
            request_id: None,
            detail: Some(detail.into()),
            supported_major: None,
        }
    }

    pub(crate) fn invalid(detail: impl Into<String>) -> Self {
        Self::local("invalid_argument", detail)
    }

    pub(crate) fn protocol(detail: impl Into<String>) -> Self {
        Self::local("protocol_error", detail)
    }

    pub(crate) fn transport(error: io::Error) -> Self {
        Self::local("transport_error", error.to_string())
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

fn is_hex_id(text: &str) -> bool {
    text.len() == 32
        && text
            .bytes()
            .all(|byte| byte.is_ascii_digit() || (b'a'..=b'f').contains(&byte))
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

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum Capability {
    HumanInteractions,
    LatestRoot,
    ListRoots,
    RootHistory,
    RootView,
    Tree,
    TurnHandoff,
    TurnSelection,
}

impl Capability {
    pub(crate) const ALL: [Self; 8] = [
        Self::HumanInteractions,
        Self::LatestRoot,
        Self::ListRoots,
        Self::RootHistory,
        Self::RootView,
        Self::Tree,
        Self::TurnHandoff,
        Self::TurnSelection,
    ];

    pub(crate) fn name(self) -> &'static str {
        match self {
            Self::HumanInteractions => "human_interactions",
            Self::LatestRoot => "latest_root",
            Self::ListRoots => "list_roots",
            Self::RootHistory => "root_history",
            Self::RootView => "root_view",
            Self::Tree => "tree",
            Self::TurnHandoff => "turn_handoff",
            Self::TurnSelection => "turn_selection",
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct Negotiated {
    pub major: u32,
    pub minor: u32,
    pub instance_id: CoreId,
    pub capabilities: Vec<Capability>,
}

impl Negotiated {
    pub fn supports(&self, capability: Capability) -> bool {
        self.capabilities.contains(&capability)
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

wire_object!(
    pub struct ListRootsParams {
        workspace: String,
    }
);
wire_object!(
    pub struct RootViewParams {
        workspace: String,
        tree_id: CoreId,
    }
);
wire_object!(
    pub struct RootHistoryParams {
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
    }
);

wire_object!(
    pub struct StartTurnParams {
        workspace: String,
        input: String,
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
    }
);

impl StartTurnParams {
    pub(crate) fn has_selection(&self) -> bool {
        self.driver.is_some()
            || self.provider.is_some()
            || self.model.is_some()
            || self.mode.is_some()
            || self.role.is_some()
    }
}

wire_object!(
    pub struct HandoffConfirmation {
        confirmed: bool,
        base_seq: Sequence,
        body: String,
        confirmation_sha256: String,
    }
);

wire_object!(
    pub struct RunParams {
        tree_id: CoreId,
        run_id: CoreId,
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
wire_object!(
    pub struct QuestionParams {
        tree_id: CoreId,
        task_id: CoreId,
        question_id: String,
        answer: String,
    }
);

wire_object!(
    pub struct PrepareHandoffParams {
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
        updated_at: String,
    }
);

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
        RunFinished => "run.finished",
        Delta => "delta",
        Thinking => "thinking",
        AssistantEnd => "assistant_end",
        ToolStart => "tool_start",
        ToolProgress => "tool_progress",
        ToolEnd => "tool_end",
    }
);

wire_object!(
    pub struct RootHistoryRecord {
        seq: Sequence,
        at: String,
        run_id: CoreId,
        #[serde(rename = "type")]
        record_type: HistoryRecordType,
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
    }
);

wire_object!(
    pub struct InteractionDetail {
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

wire_object!(
    pub struct HandoffSelection {
        driver: String,
        provider: String,
        model: String,
        role: String,
        requested_mode: String,
        effective_mode: String,
        effective_permission: u8,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        backend_ref: Option<String>,
    }
);

wire_object!(
    pub struct HandoffBinding {
        seq: Sequence,
        selection: HandoffSelection,
    }
);
wire_object!(
    pub struct PreparedHandoff {
        source: HandoffBinding,
        target: HandoffSelection,
        base_seq: Sequence,
        bytes: usize,
        sha256: String,
        confirmation_sha256: String,
        body: String,
    }
);
wire_object!(
    pub struct TurnHandoff {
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

impl RootView {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        if self.start_seq == Sequence::ZERO
            || self.head_seq < self.start_seq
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
    fn validate_root_binding(&self) -> BridgeResult<()> {
        let selection_value = |value: &str| !value.is_empty() && value.trim() == value;
        let model_valid = self.model.split_once('/').is_some_and(|(provider, model)| {
            selection_value(provider) && selection_value(model) && provider == self.provider
        });
        let role_valid = self.role.len() <= 64
            && self
                .role
                .as_bytes()
                .first()
                .is_some_and(u8::is_ascii_lowercase)
            && self
                .role
                .bytes()
                .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b"_-".contains(&b));
        if !model_valid
            || !selection_value(&self.driver)
            || !role_valid
            || !matches!(self.requested_mode.as_str(), "agent" | "plan")
            || !matches!(self.effective_mode.as_str(), "agent" | "plan")
            || self.effective_permission & !0b1111 != 0
            || self.requested_mode == "plan" && self.effective_mode != "plan"
            || self.effective_mode == "plan" && self.effective_permission & 0b0111 != 0
            || self.backend_ref.as_deref().unwrap_or_default().is_empty()
        {
            return Err(BridgeError::protocol("invalid root view selection"));
        }
        Ok(())
    }
}

impl InteractionDetail {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        let fields_valid = match self.kind {
            InteractionKind::Approval => {
                self.effects.is_some()
                    && self.summary.is_some()
                    && self.question.is_none()
                    && self.options.is_none()
                    && self.multiple.is_none()
            }
            InteractionKind::Question => {
                self.question.is_some()
                    && self.multiple.is_some()
                    && self.effects.is_none()
                    && self.summary.is_none()
            }
        };
        if !fields_valid
            || self.id.is_empty()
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

impl RootHistoryPage {
    pub(super) fn validate(&self) -> BridgeResult<()> {
        let invalid = || BridgeError::protocol("invalid root history range");
        if self.head_seq == Sequence::ZERO || self.records.len() > 64 {
            return Err(invalid());
        }
        let (first, last) = match (self.next_before_seq, self.next_after_seq) {
            (None, None) if !self.has_more && self.records.is_empty() => return Ok(()),
            (Some(first), Some(last))
                if first > Sequence::ZERO
                    && first <= last
                    && last <= self.head_seq
                    && last.get() - first.get() < 64 =>
            {
                (first, last)
            }
            _ => return Err(invalid()),
        };
        let mut previous = first.get() - 1;
        for record in &self.records {
            use HistoryRecordType::*;
            let fields_valid = match record.record_type {
                RunStarted => {
                    record.text.is_none() && record.tool.is_none() && record.state.is_none()
                }
                RunFinished => {
                    record.text.is_none()
                        && record.tool.is_none()
                        && record.state.is_some_and(|state| state != RunState::Running)
                }
                Delta | Thinking | AssistantEnd => record.tool.is_none() && record.state.is_none(),
                ToolStart | ToolProgress | ToolEnd => {
                    record.state.is_none()
                        && (record.tool.as_deref() != Some("ask_user")
                            || record.text.as_deref().unwrap_or_default().is_empty())
                }
            };
            if !fields_valid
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
