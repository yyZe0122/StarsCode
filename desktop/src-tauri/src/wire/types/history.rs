use serde::{Deserialize, Deserializer, Serialize, de};

use super::super::Fields;
use super::{
    BridgeError, BridgeResult, CandidateNotice, CoreId, LineageEntry, RequestId, Sequence,
    TreeEvent,
    candidate::{CandidateChain, Stage},
    decode_json, deserialize_object, history_bounds, matches_history_cursors, present,
    valid_timestamp,
};

pub(super) const INLINE_BYTES: usize = 8 << 10;
const CHUNK_BYTES: usize = 64 << 10;
const MAX_INPUT_BYTES: usize = 1 << 20;

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum HistoryInputKind {
        User => "user",
        Delegation => "delegation",
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum HistoryInputState {
        Recorded => "recorded",
        Truncated => "truncated",
        Withheld => "withheld",
        Unrecorded => "unrecorded",
    }
);
wire_object!(
    pub struct HistoryInput {
        kind: HistoryInputKind,
        state: HistoryInputState,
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
        bytes: Option<usize>,
    }
);

impl HistoryInput {
    pub(super) fn valid_steer(&self) -> bool {
        self.valid_for(HistoryInputKind::User) && self.bytes.is_none_or(|n| n <= INLINE_BYTES)
    }

    pub(super) fn valid_for(&self, kind: HistoryInputKind) -> bool {
        use HistoryInputState::*;
        if self.kind != kind || kind == HistoryInputKind::User && self.state == Truncated {
            return false;
        }
        match self.state {
            Withheld | Unrecorded => self.bytes.is_none() && self.text.is_none(),
            Recorded | Truncated => match (self.bytes, &self.text) {
                (Some(bytes), Some(text)) => {
                    (1..=INLINE_BYTES).contains(&bytes) && text.len() == bytes
                }
                (Some(bytes), None) => bytes > INLINE_BYTES && bytes <= MAX_INPUT_BYTES,
                _ => false,
            },
        }
    }
}

wire_object!(
    pub struct TaskHistoryParams {
        workspace: String,
        tree_id: CoreId,
        task_id: CoreId,
        head_seq: Sequence,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        admission_seq: Option<Sequence>,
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
        include_planet_failure: bool,
    }
);

impl TaskHistoryParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.workspace.is_empty()
            || self.head_seq == Sequence::ZERO
            || self
                .admission_seq
                .is_some_and(|seq| seq == Sequence::ZERO || seq > self.head_seq)
            || self.before_seq.is_some() && self.after_seq.is_some()
            || self
                .before_seq
                .or(self.after_seq)
                .is_some_and(|seq| seq > self.head_seq)
        {
            return Err(BridgeError::invalid("invalid task history request"));
        }
        Ok(())
    }
}

wire_object!(
    pub struct TaskHistoryPage {
        tree_id: CoreId,
        task_id: CoreId,
        head_seq: Sequence,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        admission_seq: Option<Sequence>,
        records: Vec<TaskHistoryRecord>,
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
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum TaskHistoryRecordType {
        RunStarted => "run.started",
        SteerApplied => "steer.applied",
        RunFinished => "run.finished",
        TaskAdmitted => "task.admitted",
        CandidateSwitched => "candidate.switched",
        ChildAdmitted => "child.admitted",
        TaskState => "task.state",
        TaskCancelRequested => "task.cancel_requested",
        TaskStart => "task_start",
        TaskEnd => "task_end",
        Delta => "delta",
        Thinking => "thinking",
        AssistantEnd => "assistant_end",
        ModelFallback => "model_fallback",
        ToolStart => "tool_start",
        ToolProgress => "tool_progress",
        ToolEnd => "tool_end",
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum PlanetFailureReason {
        OutputTruncated => "output_truncated",
        WorkflowOutputInvalid => "workflow_output_invalid",
        TaskBudgetExceeded => "task_budget_exceeded",
    }
);

wire_object!(
    pub struct PlanetFailure {
        version: u8,
        reason: PlanetFailureReason,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        call_seq: Option<Sequence>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        max_output_tokens: Option<Sequence>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        output_tokens: Option<Sequence>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        reasoning_tokens: Option<Sequence>,
        check_tool_effects: bool,
    }
);

impl PlanetFailure {
    fn valid_for(&self, row: &TaskHistoryRecord) -> bool {
        use PlanetFailureReason::*;
        if self.version != 1
            || row.record_type != TaskHistoryRecordType::TaskEnd
            || row.state.as_deref() != Some("failed")
            || row.candidate.is_some()
            || self.call_seq.is_some_and(|seq| seq <= row.admission_seq || seq >= row.seq)
            || self.max_output_tokens == Some(Sequence::ZERO)
        {
            return false;
        }
        let code = row.failure.as_ref().map(super::Failure::code);
        let counts = self.max_output_tokens.is_some()
            || self.output_tokens.is_some()
            || self.reasoning_tokens.is_some();
        match self.reason {
            OutputTruncated => self.call_seq.is_some() && code == Some("response_invalid"),
            WorkflowOutputInvalid => !counts && code == Some("response_invalid"),
            TaskBudgetExceeded => {
                !counts && self.call_seq.is_none() && matches!(code, Some("turn_unknown" | "driver_unknown"))
            }
        }
    }
}

wire_object!(
    pub struct TaskHistoryRecord {
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        failure: Option<super::TurnFailure>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        planet_failure: Option<PlanetFailure>,
        seq: Sequence,
        at: String,
        run_id: CoreId,
        admission_seq: Sequence,
        #[serde(rename = "type")]
        record_type: TaskHistoryRecordType,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        tool_call_seq: Option<Sequence>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        steer_id: Option<RequestId>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        steered: Option<bool>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        candidate: Option<CandidateNotice>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        input: Option<HistoryInput>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        child: Option<LineageEntry>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        state: Option<String>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        reason: Option<String>,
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
    }
);

impl TaskHistoryPage {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self
            .admission_seq
            .is_some_and(|seq| seq == Sequence::ZERO || seq > self.head_seq)
        {
            return Err(BridgeError::protocol("invalid task history admission"));
        }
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
        let mut previous: Option<&TaskHistoryRecord> = None;
        let mut chain = CandidateChain::default();
        let mut tools = super::ToolCallPage::default();
        for record in &self.records {
            if record.seq < first
                || record.seq > last
                || valid_timestamp(&record.at).is_none()
                || record.admission_seq == Sequence::ZERO
                || record.admission_seq > record.seq
                || self
                    .admission_seq
                    .is_some_and(|seq| seq != record.admission_seq)
                || previous.is_some_and(|prev| !record.follows(prev))
                || !record.valid_for(self)
            {
                return Err(BridgeError::protocol("invalid task history record"));
            }
            if let Some(call) = record.tool_call_seq {
                use TaskHistoryRecordType::*;
                let kind = match record.record_type {
                    ToolStart => super::HistoryRecordType::ToolStart,
                    ToolProgress => super::HistoryRecordType::ToolProgress,
                    ToolEnd => super::HistoryRecordType::ToolEnd,
                    _ => return Err(BridgeError::protocol("unexpected tool call sequence")),
                };
                if !tools.accept(
                    &record.run_id,
                    record.tool.as_deref(),
                    kind,
                    record.seq,
                    call,
                    record.admission_seq,
                    first,
                ) {
                    return Err(BridgeError::protocol("invalid task tool call"));
                }
            }
            if let Some(notice) = &record.candidate {
                use TaskHistoryRecordType::*;
                let stage = match record.record_type {
                    RunStarted | TaskAdmitted => Stage::Initial,
                    CandidateSwitched => Stage::Switched,
                    RunFinished | TaskEnd if record.state.as_deref() == Some("failed") => Stage::Exhausted,
                    _ => return Err(BridgeError::protocol("unexpected task candidate")),
                };
                if notice.admission_seq != record.admission_seq
                    || !chain.accept(&record.run_id, record.seq, notice, stage, self.task_id != self.tree_id, first)
                {
                    return Err(BridgeError::protocol("invalid task candidate"));
                }
            }
            previous = Some(record);
        }
        Ok(())
    }

    pub(crate) fn has_planet_failure(&self) -> bool {
        self.records.iter().any(|r| r.planet_failure.is_some())
    }

    pub(crate) fn matches(&self, params: &TaskHistoryParams) -> bool {
        self.tree_id == params.tree_id
            && self.task_id == params.task_id
            && self.head_seq == params.head_seq
            && self.admission_seq == params.admission_seq
            && (params.include_planet_failure || !self.has_planet_failure())
            && matches_history_cursors(
                self.head_seq,
                params.before_seq,
                params.after_seq,
                self.next_before_seq,
                self.next_after_seq,
                self.has_more,
            )
    }
}

fn valid_task_start_reason(code: &str) -> bool {
    matches!(
        code,
        "runtime_directory_error"
            | "official_permission_unavailable"
            | "config_error"
            | "rules_error"
            | "deadline_exceeded"
            | "task_budget_exceeded"
            | "binding_mismatch"
            | "task_start_failed"
            | "worktree_unresolved"
            | "worktree_checkout_failed"
            | "worktree_unavailable"
            | "worktree_invalid_root"
    )
}

// Snapshots travel only in driver.event. Keep them out of the paged
// history enums and check the complete display payload before forwarding.
fn validate_driver_snapshot(kind: &str, mut event: Fields) -> BridgeResult<()> {
    const TYPES: [&str; 4] = ["context_usage", "plan", "commands", "notification"];
    let invalid = || BridgeError::protocol("invalid driver snapshot");
    if !TYPES.contains(&kind) {
        return if TYPES.iter().any(|k| event.0.contains_key(*k)) {
            Err(invalid())
        } else {
            Ok(())
        };
    }
    if event.optional::<CoreId>("task_id")?.is_some() && kind == "context_usage" {
        return Err(invalid());
    }
    let mut data: Fields = event.take(kind)?;
    event.finish()?;
    let text = |s: &str| s.len() <= 4096 && !s.contains('\0');
    match kind {
        "context_usage" => {
            match data.optional::<bool>("cleared")? {
                Some(true) => {}
                Some(false) => return Err(invalid()),
                None => {
                    data.take::<Sequence>("used_tokens")?;
                    if data.take::<Sequence>("window_tokens")? == Sequence::ZERO || data.take::<bool>("estimated")? {
                        return Err(invalid());
                    }
                }
            }
        }
        "notification" => {
            let message = data.take::<String>("message")?;
            if !text(&message) || message.trim().is_empty()
                || !matches!(data.take::<String>("level")?.as_str(), "info" | "warning" | "error")
            {
                return Err(invalid());
            }
        }
        "plan" | "commands" => {
            let rows: Vec<Fields> = data.take(if kind == "plan" { "entries" } else { "commands" })?;
            if rows.len() > 128 {
                return Err(invalid());
            }
            let mut bytes = 0;
            let mut names = std::collections::HashSet::new();
            for mut row in rows {
                if kind == "plan" {
                    let content = row.take::<String>("content")?;
                    if !text(&content) || content.trim().is_empty()
                        || !matches!(row.take::<String>("status")?.as_str(), "pending" | "in_progress" | "completed")
                        || !matches!(row.optional::<String>("priority")?.as_deref(), None | Some("high" | "medium" | "low"))
                    {
                        return Err(invalid());
                    }
                    bytes += content.len();
                } else {
                    let name = row.take::<String>("name")?;
                    let description = row.optional::<String>("description")?.unwrap_or_default();
                    let hint = row.optional::<String>("input_hint")?.unwrap_or_default();
                    bytes += name.len() + description.len() + hint.len();
                    if name.is_empty() || name.len() > 128
                        || name.chars().any(|c| c.is_control() || c.is_whitespace())
                        || !names.insert(name) || !text(&description) || !text(&hint)
                    {
                        return Err(invalid());
                    }
                }
                row.finish()?;
            }
            if bytes > 64 << 10 {
                return Err(invalid());
            }
        }
        _ => return Err(invalid()),
    }
    data.finish()
}

impl TreeEvent {
    pub(crate) fn validate_task_state(&self, tree: &CoreId, numbered: bool) -> BridgeResult<()> {
        if !matches!(self.event_type.as_str(), "task.state" | "run.finished" | "driver.event" | "model.called" | "model.measured")
            && !self.payload.get().trim_start().starts_with('{')
        {
            return Ok(());
        }
        let mut payload: Fields = decode_json(&self.payload)?;
        if matches!(self.event_type.as_str(), "model.called" | "model.measured") {
            return payload.finish();
        }
        let diagnostic = payload.optional::<super::TurnFailure>("failure")?;
        if diagnostic.as_ref().is_some_and(|f| {
            !f.runtime_for(self.event_type == "run.finished", None)
                || self.event_type == "task.state" && f.runtime_reason().is_some()
        }) {
            return Err(BridgeError::protocol("invalid runtime failure"));
        }
        let failure = diagnostic.is_some();
        if self.event_type == "driver.event" {
            let mut event: Fields = payload.take("event")?;
            let kind = event.take::<String>("type")?;
            if numbered {
                payload.take::<CoreId>("run_id")?;
                let admission = payload.optional::<u64>("admission_seq")?;
                payload.finish()?;
                let call = event.take::<Sequence>("tool_call_seq")?;
                let child = event
                    .optional::<CoreId>("task_id")?
                    .is_some_and(|task| task != *tree);
                let tool = event.take::<String>("tool")?;
                let text = event.optional::<String>("text")?;
                event.finish()?;
                if failure
                    || self.candidate.is_some()
                    || child != admission.is_some()
                    || admission == Some(0)
                    || call.get() <= admission.unwrap_or_default()
                    || tool.is_empty()
                    || tool == "ask_user" && !text.unwrap_or_default().is_empty()
                    || !match kind.as_str() {
                        "tool_start" => call == self.seq,
                        "tool_progress" | "tool_end" => call < self.seq,
                        _ => false,
                    }
                {
                    return Err(BridgeError::protocol("invalid tool call event"));
                }
                return Ok(());
            }
            if event.0.contains_key("failure")
                || failure && (kind != "task_end"
                    || event.take::<String>("state")? != "failed")
            {
                return Err(BridgeError::protocol("invalid driver event failure"));
            }
            if kind == "message_preview" {
                payload.take::<CoreId>("run_id")?;
                payload.finish()?;
                if event
                    .optional::<String>("text")?
                    .is_some_and(|s| s.len() > 32 << 10)
                {
                    return Err(BridgeError::protocol("invalid Codex message preview"));
                }
                return event.finish();
            }
            if kind == "context_usage" {
                payload.take::<CoreId>("run_id")?;
                let binding = payload.take::<Sequence>("binding_seq")?;
                if binding == Sequence::ZERO || binding >= self.seq {
                    return Err(BridgeError::protocol("invalid context binding"));
                }
                payload.finish()?;
                return validate_driver_snapshot(&kind, event);
            } else if payload.0.contains_key("binding_seq") {
                return Err(BridgeError::protocol("unexpected context binding"));
            }
            validate_driver_snapshot(&kind, event)?;
        } else if failure && (!matches!(self.event_type.as_str(), "task.state" | "run.finished")
            || payload.0.get("state").map(|raw| decode_json::<String>(raw)).transpose()?.as_deref() != Some("failed"))
        {
            return Err(BridgeError::protocol("failure requires a failed terminal"));
        }
        if self.event_type == "task.state" {
            if let Some(reason) = payload.optional::<String>("reason")? {
                payload.take::<CoreId>("run_id")?;
                let admission = payload.take::<u64>("admission_seq")?;
                if !(1..self.seq.get()).contains(&admission)
                    || !valid_task_start_reason(&reason)
                    || payload.take::<String>("state")? != "failed"
                    || &payload.take::<CoreId>("task_id")? == tree
                {
                    return Err(BridgeError::protocol("invalid task startup failure reason"));
                }
                payload.finish()?;
            }
        }
        Ok(())
    }
}

impl TaskHistoryRecord {
    // A page can start inside a call. Only a new admission may switch calls.
    fn follows(&self, previous: &Self) -> bool {
        self.seq > previous.seq
            && (self.seq == self.admission_seq
                || self.admission_seq == previous.admission_seq && self.run_id == previous.run_id)
    }

    fn valid_for(&self, page: &TaskHistoryPage) -> bool {
        use TaskHistoryRecordType::*;
        let root = page.task_id == page.tree_id;
        let admission = matches!(self.record_type, RunStarted | TaskAdmitted);
        let tool = matches!(self.record_type, ToolStart | ToolProgress | ToolEnd);
        if self.failure.as_ref().is_some_and(|f| {
            !matches!(self.record_type, RunFinished | TaskEnd | TaskState)
                || self.state.as_deref() != Some("failed")
                || !f.runtime_for(matches!(self.record_type, RunFinished), None)
                || matches!(self.record_type, TaskState) && f.runtime_reason().is_some()
        }) || self
            .planet_failure
            .as_ref()
            .is_some_and(|f| !f.valid_for(self))
            || (self.admission_seq == self.seq) != admission
            || !admission && self.record_type != SteerApplied && self.input.is_some()
            || self.steer_id.is_some() != (self.record_type == SteerApplied)
            || self
                .steered
                .is_some_and(|v| !v || self.record_type != RunStarted)
            || self.record_type != ChildAdmitted && self.child.is_some()
            || !matches!(self.record_type, TaskCancelRequested | TaskState) && self.reason.is_some()
            || !matches!(self.record_type, RunFinished | TaskEnd | TaskState)
                && self.state.is_some()
            || !tool && self.tool.is_some()
            || !tool
                && !matches!(
                    self.record_type,
                    Delta | Thinking | AssistantEnd | ModelFallback
                )
                && self.text.is_some()
        {
            return false;
        }
        match self.record_type {
            SteerApplied => root && self.input.as_ref().is_some_and(HistoryInput::valid_steer),
            RunStarted => {
                root && self
                    .input
                    .as_ref()
                    .is_some_and(|input| input.valid_for(HistoryInputKind::User))
            }
            TaskAdmitted => {
                !root
                    && self
                        .input
                        .as_ref()
                        .is_some_and(|input| input.valid_for(HistoryInputKind::Delegation))
            }
            // The outer admission belongs to the parent. The child's own admission is this row.
            ChildAdmitted => self.child.as_ref().is_some_and(|child| {
                child.admission_seq == self.seq
                    && child.task_id != page.task_id
                    && child.task_id != page.tree_id
            }),
            RunFinished | TaskEnd => {
                root == (self.record_type == RunFinished)
                    && matches!(
                        self.state.as_deref(),
                        Some("completed" | "failed" | "cancelled")
                    )
            }
            TaskStart => !root,
            CandidateSwitched => self.candidate.is_some(),
            TaskState => match self.state.as_deref() {
                Some("running" | "waiting") => self.reason.is_none(),
                Some("cancelled") => !root && self.reason.is_none(),
                Some("failed") => {
                    !root && self.reason.as_deref().is_none_or(valid_task_start_reason)
                }
                _ => false,
            },
            TaskCancelRequested => match self.reason.as_deref() {
                Some("cancel_run" | "core_closing") => root,
                Some("cancel_subtree" | "deadline" | "failed" | "backend_interrupted") => true,
                _ => false,
            },
            Delta | Thinking | AssistantEnd => true,
            ModelFallback => matches!(self.text.as_deref(), Some("session" | "local")),
            ToolStart | ToolProgress | ToolEnd => {
                self.tool.as_deref() != Some("ask_user")
                    || self.text.as_deref().unwrap_or_default().is_empty()
            }
        }
    }
}

wire_object!(
    pub struct HistoryInputReadParams {
        workspace: String,
        tree_id: CoreId,
        run_id: CoreId,
        task_id: CoreId,
        admission_seq: Sequence,
        head_seq: Sequence,
        offset: usize,
    }
);
wire_object!(
    pub struct HistoryInputReadResult {
        text: String,
        next_offset: usize,
        eof: bool,
    }
);

impl HistoryInputReadParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.workspace.is_empty()
            || self.admission_seq == Sequence::ZERO
            || self.admission_seq > self.head_seq
            || self.offset > MAX_INPUT_BYTES
        {
            return Err(BridgeError::invalid("invalid history input request"));
        }
        Ok(())
    }
}

impl HistoryInputReadResult {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.text.len() > CHUNK_BYTES
            || !(1..=MAX_INPUT_BYTES).contains(&self.next_offset)
            || self.next_offset < self.text.len()
            || !self.eof && (self.text.is_empty() || self.next_offset == MAX_INPUT_BYTES)
        {
            return Err(BridgeError::protocol("invalid history input chunk"));
        }
        Ok(())
    }

    pub(crate) fn matches(&self, params: &HistoryInputReadParams) -> bool {
        self.next_offset.checked_sub(self.text.len()) == Some(params.offset)
    }
}

// Enhanced history errors may carry rejected input in a diagnostic or a peer code.
pub(crate) fn history_error(mut error: BridgeError) -> BridgeError {
    error.detail = None;
    if !matches!(
        error.code.as_str(),
        "unsupported_command"
            | "instance_changed"
            | "protocol_error"
            | "invalid_workspace"
            | "not_found"
            | "invalid_cursor"
            | "unsupported_session"
            | "session_archived"
            | "not_archived"
            | "run_unresolved"
            | "core_closing"
            | "storage_error"
            | "invalid_result"
            | "receipt_too_large"
            | "invalid_argument"
            | "not_connected"
            | "closed"
            | "transport_error"
            | "slow_consumer"
            | "random_failed"
            | "request_id_conflict"
    ) {
        error.code = "command_failed".into();
    }
    error
}
