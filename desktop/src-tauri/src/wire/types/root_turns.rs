use super::profiles::profile_object;
use super::*;

const DEFAULT_TURNS: usize = 8;
const MAX_TURNS: usize = 32;
const MAX_SAFE_INTEGER: u64 = (1 << 53) - 1;

profile_object!(RootTurnsParams {
    workspace: String,
    tree_id: CoreId,
    head_seq: Sequence,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    before_start_seq: Option<Sequence>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    run_id: Option<CoreId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    limit: Option<usize>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    include_input: bool,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    include_media: bool,
});

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum TurnSection {
        Body => "body",
        Process => "process",
    }
);

profile_object!(RootTurnItemsParams {
    workspace: String,
    tree_id: CoreId,
    head_seq: Sequence,
    run_id: CoreId,
    section: TurnSection,
    item_index: Sequence,
    offset: Sequence,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    include_input: bool,
});

impl RootTurnsParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.workspace.is_empty()
            || self.head_seq == Sequence::ZERO
            || self.before_start_seq == Some(Sequence::ZERO)
            || self.run_id.is_some() && (self.before_start_seq.is_some() || self.limit.is_some())
            || self.limit.is_some_and(|limit| !(1..=MAX_TURNS).contains(&limit))
        {
            return Err(BridgeError::invalid("invalid root turns request"));
        }
        Ok(())
    }
}

impl RootTurnItemsParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.workspace.is_empty()
            || self.head_seq == Sequence::ZERO
            || self.include_input && self.section != TurnSection::Body
        {
            return Err(BridgeError::invalid("invalid root turn items request"));
        }
        Ok(())
    }
}

profile_object!(RootTurnsPage {
    tree_id: CoreId,
    head_seq: Sequence,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    run_id: Option<CoreId>,
    turns: Vec<ConversationTurn>,
    has_more: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    next_before_start_seq: Option<Sequence>,
});

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum TurnSource {
        User => "user",
        WorkflowFollowup => "workflow_followup",
    }
);

profile_object!(ConversationTurn {
    run_id: CoreId,
    start_seq: Sequence,
    started_at: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    end_seq: Option<Sequence>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    ended_at: Option<String>,
    source: TurnSource,
    state: RunState,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    input: Option<HistoryInput>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    steered: Option<bool>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    failure: Option<TurnFailure>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    reason: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    media: Option<MediaRef>,
    reply: Vec<TurnItem>,
    notices: Vec<TurnItem>,
    body_count: u64,
    body_pending: bool,
    process: TurnProcessSummary,
});

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum TurnIssueKind {
        Failed => "failed",
        Error => "error",
        Truncated => "truncated",
        Unknown => "unknown",
    }
);

wire_object!(
    pub struct TurnProcessIssue {
        kind: TurnIssueKind,
        count: u64,
        first_item_index: Sequence,
        first_seq: Sequence,
    }
);

wire_object!(
    pub struct TurnProcessSummary {
        item_count: u64,
        thinking_blocks: u64,
        tool_calls: u64,
        tool_progress: u64,
        tool_results: u64,
        issues: Vec<TurnProcessIssue>,
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum TurnItemType {
        Delta => "delta",
        ModelFallback => "model_fallback",
        Candidate => "candidate",
        SteerApplied => "steer.applied",
        Thinking => "thinking",
        ToolStart => "tool_start",
        ToolProgress => "tool_progress",
        ToolEnd => "tool_end",
    }
);

profile_object!(TurnItem {
    item_index: Sequence,
    #[serde(rename = "type")]
    item_type: TurnItemType,
    first_seq: Sequence,
    last_seq: Sequence,
    at: String,
    offset: Sequence,
    text_bytes: Sequence,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    text: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    tool: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    tool_call_seq: Option<Sequence>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    issues: Option<Vec<TurnIssueKind>>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    candidate: Option<CandidateNotice>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    steer_id: Option<RequestId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    input: Option<HistoryInput>,
});

wire_object!(
    #[derive(Copy, PartialEq, Eq, PartialOrd, Ord)]
    pub struct TurnItemCursor {
        item_index: Sequence,
        offset: Sequence,
    }
);

profile_object!(RootTurnItemsPage {
    tree_id: CoreId,
    head_seq: Sequence,
    run_id: CoreId,
    start_seq: Sequence,
    section: TurnSection,
    items: Vec<TurnItem>,
    eof: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    next: Option<TurnItemCursor>,
});

impl RootTurnsPage {
    pub(crate) fn items(&self) -> impl Iterator<Item = &TurnItem> {
        self.turns.iter().flat_map(|turn| turn.reply.iter().chain(&turn.notices))
    }

    // Core owns turn state, ordering within the projection and pagination.
    // Check the snapshot boundary and which fields may cross into the window.
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.head_seq == Sequence::ZERO || self.turns.len() > MAX_TURNS {
            return Err(BridgeError::protocol("invalid root turns page"));
        }
        for turn in &self.turns {
            if turn.start_seq == Sequence::ZERO
                || turn.start_seq > self.head_seq
                || turn.end_seq.is_some_and(|seq| seq > self.head_seq)
                || valid_timestamp(&turn.started_at).is_none()
                || turn.ended_at.as_deref().is_some_and(|at| valid_timestamp(at).is_none())
                || turn.failure.is_some() && turn.state != RunState::Failed
                || turn.reason.as_deref().is_some_and(|r| r != "official_permission_unavailable")
                || turn.input.as_ref().is_some_and(|v| !v.valid_for(HistoryInputKind::User))
                || turn.media.as_ref().is_some_and(|m| {
                    m.mime != MediaMime::Webp || !m.valid_for(&self.tree_id)
                })
                || turn.body_count > MAX_SAFE_INTEGER
                || !turn.process.fits_webview()
                || turn.reply.iter().chain(&turn.notices).any(|item| {
                    !item.public_fields(TurnSection::Body, turn.start_seq, self.head_seq)
                })
            {
                return Err(BridgeError::protocol("invalid turn history fields"));
            }
        }
        Ok(())
    }

    pub(crate) fn matches(&self, params: &RootTurnsParams) -> bool {
        self.tree_id == params.tree_id
            && self.head_seq == params.head_seq
            && self.run_id == params.run_id
            && self.turns.len() <= params.limit.unwrap_or(DEFAULT_TURNS)
            && params.run_id.as_ref().is_none_or(|id| {
                matches!(self.turns.as_slice(), [turn] if &turn.run_id == id)
            })
            && self.turns.iter().all(|turn| {
                params.before_start_seq.is_none_or(|before| {
                    turn.start_seq < before && turn.end_seq.is_some_and(|end| end < before)
                }) && turn.input.is_some() == (params.include_input && turn.source == TurnSource::User)
                    && (turn.media.is_none() || params.include_media)
                    && turn.reply.iter().all(|item| item.item_type == TurnItemType::Delta)
                    && turn.notices.iter().all(|item| item.matches_input(params.include_input))
            })
    }
}

impl TurnProcessSummary {
    fn fits_webview(&self) -> bool {
        [self.item_count, self.thinking_blocks, self.tool_calls, self.tool_progress, self.tool_results]
            .into_iter()
            .all(|n| n <= MAX_SAFE_INTEGER)
            && self.issues.iter().all(|issue| issue.count <= MAX_SAFE_INTEGER)
    }
}

impl TurnItem {
    fn matches_input(&self, include: bool) -> bool {
        self.input.is_some() == (include && self.item_type == TurnItemType::SteerApplied)
    }

    fn public_fields(&self, section: TurnSection, start: Sequence, head: Sequence) -> bool {
        use TurnItemType::*;
        use TurnSection::*;
        if self.first_seq < start
            || self.last_seq < self.first_seq
            || self.last_seq > head
            || valid_timestamp(&self.at).is_none()
            || self.offset.get() + self.text.as_ref().map_or(0, String::len) as u64 > self.text_bytes.get()
            || self.item_type != Candidate && self.candidate.is_some()
            || (self.item_type == SteerApplied) != self.steer_id.is_some()
            || self.item_type != SteerApplied && self.input.is_some()
            || !matches!(self.item_type, ToolStart | ToolProgress | ToolEnd)
                && (self.tool.is_some() || self.tool_call_seq.is_some() || self.issues.is_some())
        {
            return false;
        }
        match (section, self.item_type) {
            (Body, Delta) | (Process, Thinking) => true,
            (Body, ModelFallback) => matches!(self.text.as_deref(), Some("session" | "local")),
            (Body, Candidate) => self.text.is_none() && self.candidate.as_ref().is_some_and(|notice| {
                notice.admission_seq == start && notice.public_fields(false)
            }),
            (Body, SteerApplied) => self.text.is_none()
                && self.input.as_ref().is_none_or(HistoryInput::valid_steer),
            (Process, ToolStart) => {
                self.text.is_none() && self.text_bytes == Sequence::ZERO && self.issues.is_none()
            }
            (Process, ToolProgress | ToolEnd) => {
                self.tool.as_deref() != Some("ask_user")
                    || self.text.is_none() && self.text_bytes == Sequence::ZERO
            }
            _ => false,
        }
    }
}

impl RootTurnItemsPage {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.start_seq == Sequence::ZERO
            || self.start_seq > self.head_seq
            || self.items.iter().any(|item| {
                !item.public_fields(self.section, self.start_seq, self.head_seq)
            })
        {
            return Err(BridgeError::protocol("invalid turn item fields"));
        }
        let mut tools = ToolCallPage::default();
        for item in &self.items {
            if let Some(call) = item.tool_call_seq {
                let kind = match item.item_type {
                    TurnItemType::ToolStart => HistoryRecordType::ToolStart,
                    TurnItemType::ToolProgress => HistoryRecordType::ToolProgress,
                    TurnItemType::ToolEnd => HistoryRecordType::ToolEnd,
                    _ => return Err(BridgeError::protocol("unexpected tool call sequence")),
                };
                let first = &self.items[0];
                let floor = if first.item_index == Sequence::ZERO {
                    self.start_seq
                } else {
                    first.first_seq
                };
                if item.first_seq != item.last_seq
                    || !tools.accept(
                        &self.run_id,
                        item.tool.as_deref(),
                        kind,
                        item.first_seq,
                        call,
                        self.start_seq,
                        floor,
                    )
                {
                    return Err(BridgeError::protocol("invalid turn tool call"));
                }
            }
        }
        Ok(())
    }

    pub(crate) fn matches(&self, params: &RootTurnItemsParams) -> bool {
        self.tree_id == params.tree_id
            && self.head_seq == params.head_seq
            && self.run_id == params.run_id
            && self.section == params.section
            && self.items.iter().all(|item| item.matches_input(params.include_input))
            && match self.items.first() {
                Some(item) => item.item_index == params.item_index && item.offset == params.offset,
                None => self.eof && params.item_index == Sequence::ZERO && params.offset == Sequence::ZERO,
            }
    }
}
