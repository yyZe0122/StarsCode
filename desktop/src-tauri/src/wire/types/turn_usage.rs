use super::model_usage::{model_text, purpose, token_count, valid_costs};
use super::profiles::profile_object;
use super::*;

profile_object!(TurnUsageParams {
    workspace: String,
    tree_id: CoreId,
    run_id: CoreId,
    head_seq: Sequence,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    offset: Option<Sequence>,
});

profile_object!(TurnUsageSelection {
    driver: String,
    provider_id: String,
    model_ref: String,
    role: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    effort: Option<String>,
});

profile_object!(UsageIdentity {
    provider_id: String,
    model_ref: String,
    model_id: String,
    purpose: String,
});

profile_object!(TurnUsageSummary {
    calls: Sequence,
    usage_reported_calls: Sequence,
    cache_sample_calls: Sequence,
    cache_sample_read_tokens: Sequence,
    cache_sample_denominator_tokens: Sequence,
    unsplit_prompt_calls: Sequence,
    #[serde(deserialize_with = "token_count")]
    uncached_input_tokens: Option<Sequence>,
    uncached_input_tokens_calls: Sequence,
    #[serde(deserialize_with = "token_count")]
    cache_read_tokens: Option<Sequence>,
    cache_read_tokens_calls: Sequence,
    #[serde(deserialize_with = "token_count")]
    cache_write_tokens: Option<Sequence>,
    cache_write_tokens_calls: Sequence,
    #[serde(deserialize_with = "token_count")]
    output_tokens: Option<Sequence>,
    output_tokens_calls: Sequence,
    #[serde(deserialize_with = "token_count")]
    reasoning_tokens: Option<Sequence>,
    reasoning_tokens_calls: Sequence,
    #[serde(deserialize_with = "token_count")]
    total_tokens: Option<Sequence>,
    total_tokens_calls: Sequence,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    costs_micros: Option<HashMap<String, Sequence>>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    reported_cost_calls: Option<Sequence>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    estimated_cost_calls: Option<Sequence>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    estimated_usd_micros: Option<Sequence>,
});

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum TurnUsageScope {
        Primary => "primary",
        Official => "official",
        Auxiliary => "auxiliary",
    }
);

profile_object!(TurnUsageRow {
    task_id: CoreId,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    parent_task_id: Option<CoreId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    parent_admission_seq: Option<Sequence>,
    admission_seq: Sequence,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    start_seq: Option<Sequence>,
    scope: TurnUsageScope,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    selection: Option<TurnUsageSelection>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    call: Option<UsageIdentity>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    first_call_seq: Option<Sequence>,
    summary: TurnUsageSummary,
});

profile_object!(TurnUsagePage {
    tree_id: CoreId,
    run_id: CoreId,
    head_seq: Sequence,
    start_seq: Sequence,
    state: RunState,
    selection: TurnUsageSelection,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    handoff_state: Option<HandoffState>,
    summary: TurnUsageSummary,
    rows: Vec<TurnUsageRow>,
    offset: Sequence,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    next_offset: Option<Sequence>,
});

impl TurnUsageParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.workspace.is_empty()
            || self.workspace.contains('\0')
            || self.head_seq == Sequence::ZERO
        {
            return Err(BridgeError::invalid("invalid turn usage request"));
        }
        Ok(())
    }
}

pub(super) fn model_reference(value: &str) -> bool {
    workflows::valid_model(value) && !candidate::sensitive(value)
}

fn identity(provider: &str, model: &str) -> bool {
    model_reference(model) && model.split_once('/').is_some_and(|(id, _)| id == provider)
}

impl TurnUsageSelection {
    fn valid(&self) -> bool {
        shared_context::handoff_driver(&self.driver)
            && identity(&self.provider_id, &self.model_ref)
            && valid_business_id(&self.role)
            && !candidate::sensitive(&self.role)
            && self
                .effort
                .as_ref()
                .is_none_or(|v| valid_turn_effort(&self.driver, v))
    }
}

impl TurnUsageSummary {
    fn valid(&self) -> bool {
        let samples = self.cache_sample_calls;
        let denominator = self.cache_sample_denominator_tokens;
        let estimated = self.estimated_cost_calls.unwrap_or_default();
        self.usage_reported_calls <= self.calls
            && !self.costs_micros.as_ref().is_some_and(HashMap::is_empty)
            && valid_costs(
                self.costs_micros.as_ref(),
                self.reported_cost_calls,
                self.estimated_cost_calls,
                self.estimated_usd_micros,
                self.usage_reported_calls,
            )
            && estimated <= self.output_tokens_calls
            && estimated.get() <= self.uncached_input_tokens_calls.get() + self.unsplit_prompt_calls.get()
            && self.unsplit_prompt_calls.get()
                + self
                    .uncached_input_tokens_calls
                    .max(self.cache_read_tokens_calls)
                    .get()
                <= self.usage_reported_calls.get()
            && samples <= self.uncached_input_tokens_calls
            && samples <= self.cache_read_tokens_calls
            && samples <= denominator
            && (samples == Sequence::ZERO) == (denominator == Sequence::ZERO)
            && self.cache_sample_read_tokens <= denominator
            && self.cache_sample_read_tokens <= self.cache_read_tokens.unwrap_or_default()
            && [
                (self.uncached_input_tokens, self.uncached_input_tokens_calls),
                (self.cache_read_tokens, self.cache_read_tokens_calls),
                (self.cache_write_tokens, self.cache_write_tokens_calls),
                (self.output_tokens, self.output_tokens_calls),
                (self.reasoning_tokens, self.reasoning_tokens_calls),
                (self.total_tokens, self.total_tokens_calls),
            ]
            .iter()
            .all(|(value, count)| {
                *count <= self.usage_reported_calls && value.is_some() == (*count > Sequence::ZERO)
            })
    }
}

impl TurnUsageRow {
    fn order(&self) -> (Sequence, Sequence, Option<Sequence>) {
        (
            self.admission_seq,
            self.start_seq.unwrap_or(self.admission_seq),
            self.first_call_seq,
        )
    }

    fn valid(&self, page: &TurnUsagePage) -> bool {
        let root = self.task_id == page.tree_id;
        let admitted = self.admission_seq;
        if root {
            if admitted != page.start_seq
                || self.parent_task_id.is_some()
                || self.parent_admission_seq.is_some()
                || self.start_seq.is_none()
            {
                return false;
            }
        } else {
            let (Some(parent), Some(seq)) = (&self.parent_task_id, self.parent_admission_seq)
            else {
                return false;
            };
            if *parent == self.task_id
                || (*parent == page.tree_id) != (seq == page.start_seq)
                || seq < page.start_seq
                || seq >= admitted
            {
                return false;
            }
        }
        if admitted > page.head_seq
            || self
                .start_seq
                .is_some_and(|s| s < admitted || !root && s == admitted || s > page.head_seq)
            || self.call.is_some() != self.first_call_seq.is_some()
            || self.call.is_some() != (self.summary.calls > Sequence::ZERO)
            || !self.summary.valid()
            || self.summary.calls > page.summary.calls
        {
            return false;
        }
        if let (Some(call), Some(first)) = (&self.call, self.first_call_seq) {
            let Some(start) = self.start_seq else {
                return false;
            };
            let valid_first = if call.purpose == "routing" {
                root && first == page.start_seq && first == start && self.summary.calls.get() == 1
            } else {
                first > start
            };
            if !valid_first
                || self.summary.estimated_cost_calls.is_some()
                    && (self.scope == TurnUsageScope::Official || call.purpose == "drawing")
                || !identity(&call.provider_id, &call.model_ref)
                || !model_text(&call.model_ref)
                || !model_text(&call.model_id)
                || !model_reference(&format!("{}/{}", call.provider_id, call.model_id))
                || !purpose(&call.purpose)
                || first > page.head_seq
            {
                return false;
            }
        }
        if self.scope == TurnUsageScope::Auxiliary {
            return self.selection.is_none()
                && self.call.as_ref().is_some_and(|call| {
                    matches!(
                        call.purpose.as_str(),
                        "compact" | "drawing" | "handoff" | "routing" | "workflow"
                    ) && (root || call.purpose == "compact")
                });
        }
        self.selection.as_ref().is_some_and(|s| {
            s.valid()
                && (s.driver == "native") == (self.scope == TurnUsageScope::Primary)
                && self.call.as_ref().is_none_or(|call| {
                    call.model_ref == s.model_ref
                        && matches!(
                            call.purpose.as_str(),
                            "chat" | "role" | "workflow" | "subtask" | "drawing"
                        )
                })
        })
    }
}

impl TurnUsagePage {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.start_seq == Sequence::ZERO
            || self.start_seq > self.head_seq
            || self.handoff_state == Some(HandoffState::Pending) && self.state != RunState::Running
            || self.handoff_state == Some(HandoffState::Unconfirmed)
                && !matches!(self.state, RunState::Cancelled | RunState::Failed)
            || !self.selection.valid()
            || !self.summary.valid()
            || !(1..=64).contains(&self.rows.len())
            || self.offset == Sequence::ZERO
                && (self.rows[0].task_id != self.tree_id
                    || self.rows[0].start_seq != Some(self.start_seq))
            || self.offset.get() + self.rows.len() as u64 > Sequence::MAX.get()
            || !self.rows.iter().all(|r| r.valid(self))
            || !self.rows.windows(2).all(|p| {
                p[0].order() < p[1].order()
                    && (p[0].admission_seq != p[1].admission_seq || p[0].task_id == p[1].task_id)
            })
            || self
                .next_offset
                .is_some_and(|next| next.get() != self.offset.get() + self.rows.len() as u64)
        {
            return Err(BridgeError::protocol("invalid turn usage page"));
        }
        Ok(())
    }

    pub(crate) fn matches(&self, params: &TurnUsageParams) -> bool {
        self.tree_id == params.tree_id
            && self.run_id == params.run_id
            && self.head_seq == params.head_seq
            && self.offset == params.offset.unwrap_or_default()
    }
}
