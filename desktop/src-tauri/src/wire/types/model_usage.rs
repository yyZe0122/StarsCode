use super::profiles::profile_object;
use super::*;
use std::collections::HashSet;

profile_object!(ModelUsageParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    date_from: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    date_to: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workspace_id: Option<WorkspaceKey>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    provider_id: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    model_id: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    purpose: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    after_id: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    limit: Option<usize>,
});

// Each counter key is mandatory. Only a literal null denotes an unknown value.
pub(super) fn token_count<'de, D: Deserializer<'de>>(d: D) -> Result<Option<Sequence>, D::Error> {
    Option::<Sequence>::deserialize(d)
}

profile_object!(ModelUsageSummary {
    provider_id: String,
    model_ref: String,
    model_id: String,
    purpose: String,
    calls: Sequence,
    usage_reported_calls: Sequence,
    cache_sample_calls: Sequence,
    cache_sample_read_tokens: Sequence,
    cache_sample_denominator_tokens: Sequence,
    #[serde(deserialize_with = "token_count")]
    uncached_input_tokens: Option<Sequence>,
    #[serde(deserialize_with = "token_count")]
    cache_read_tokens: Option<Sequence>,
    #[serde(deserialize_with = "token_count")]
    cache_write_tokens: Option<Sequence>,
    #[serde(deserialize_with = "token_count")]
    output_tokens: Option<Sequence>,
    #[serde(deserialize_with = "token_count")]
    reasoning_tokens: Option<Sequence>,
    #[serde(deserialize_with = "token_count")]
    total_tokens: Option<Sequence>,
    costs_micros: HashMap<String, Sequence>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    reported_cost_calls: Option<Sequence>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    estimated_cost_calls: Option<Sequence>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    estimated_usd_micros: Option<Sequence>,
});

profile_object!(ModelUsagePage {
    model_usage: Vec<ModelUsageSummary>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workspace_keys: Option<Vec<WorkspaceKey>>,
    partial: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    next_after_id: Option<String>,
});

pub(super) fn model_text(s: &str) -> bool {
    !s.is_empty() && s.len() <= 4096 && s.trim() == s && !s.chars().any(char::is_control)
}

pub(super) fn purpose(s: &str) -> bool {
    matches!(
        s,
        "chat" | "role" | "workflow" | "subtask" | "compact" | "handoff" | "drawing" | "routing"
    )
}

fn cursor(s: &str) -> bool {
    s.strip_prefix(['r', 't']).is_some_and(is_hex_id)
}

pub(super) fn valid_costs(
    costs: Option<&HashMap<String, Sequence>>,
    reported: Option<Sequence>,
    estimated: Option<Sequence>,
    usd: Option<Sequence>,
    usage: Sequence,
) -> bool {
    if costs.is_some_and(|map| {
        map.keys()
            .any(|k| k.len() != 3 || !k.bytes().all(|b| b.is_ascii_uppercase()))
    }) || estimated == Some(Sequence::ZERO)
        || estimated.is_some() != usd.is_some()
    {
        return false;
    }
    let currencies = costs.map_or(0, HashMap::len) as u64;
    if reported.is_none() && currencies > 0 {
        return currencies == usage.get() && estimated.is_none();
    }
    (currencies > 0) == reported.is_some()
        && reported.unwrap_or_default().get() >= currencies
        && reported.unwrap_or_default().get() + estimated.unwrap_or_default().get() <= usage.get()
}

impl ModelUsageParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        let date =
            |s: &String| s.len() == 10 && valid_timestamp(&format!("{s}T00:00:00Z")).is_some();
        if !self.date_from.as_ref().is_none_or(date)
            || !self.date_to.as_ref().is_none_or(date)
            || self
                .date_from
                .as_ref()
                .zip(self.date_to.as_ref())
                .is_some_and(|(a, b)| a > b)
            || !self
                .provider_id
                .as_deref()
                .is_none_or(|s| model_text(s) && !s.contains('/'))
            || !self.model_id.as_deref().is_none_or(model_text)
            || !self.purpose.as_deref().is_none_or(purpose)
            || !self.after_id.as_deref().is_none_or(cursor)
        {
            return Err(BridgeError::invalid("invalid model usage filter"));
        }
        validate_index_limit(self.limit)
    }
}

impl ModelUsagePage {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        let mut seen = HashSet::new();
        if !self.next_after_id.as_deref().is_none_or(cursor) {
            return Err(BridgeError::protocol("invalid model usage cursor"));
        }
        if let Some(keys) = &self.workspace_keys {
            if keys.is_empty() || keys.windows(2).any(|pair| pair[0].as_str() >= pair[1].as_str()) {
                return Err(BridgeError::protocol("invalid model usage workspace keys"));
            }
        }
        for r in &self.model_usage {
            let reported = !r.costs_micros.is_empty()
                || [
                    r.uncached_input_tokens,
                    r.cache_read_tokens,
                    r.cache_write_tokens,
                    r.output_tokens,
                    r.reasoning_tokens,
                    r.total_tokens,
                ]
                .iter()
                .any(Option::is_some);
            if !seen.insert((&r.provider_id, &r.model_ref, &r.model_id, &r.purpose))
                || !model_text(&r.provider_id)
                || !model_text(&r.model_id)
                || !model_text(&r.model_ref)
                || !r
                    .model_ref
                    .split_once('/')
                    .is_some_and(|(p, k)| p == r.provider_id && model_text(k))
                || !purpose(&r.purpose)
                || r.calls == Sequence::ZERO
                || r.usage_reported_calls > r.calls
                || reported && r.usage_reported_calls == Sequence::ZERO
                || r.cache_sample_calls > r.usage_reported_calls
                || r.cache_sample_read_tokens > r.cache_sample_denominator_tokens
                || r.cache_sample_calls > r.cache_sample_denominator_tokens
                || (r.cache_sample_calls == Sequence::ZERO)
                    != (r.cache_sample_denominator_tokens == Sequence::ZERO)
                || r.cache_sample_calls > Sequence::ZERO
                    && (r.uncached_input_tokens.is_none()
                        || !r
                            .cache_read_tokens
                            .is_some_and(|n| n >= r.cache_sample_read_tokens))
                || !valid_costs(
                    Some(&r.costs_micros),
                    r.reported_cost_calls,
                    r.estimated_cost_calls,
                    r.estimated_usd_micros,
                    r.usage_reported_calls,
                )
                || r.estimated_cost_calls.is_some() && (r.purpose == "drawing" || r.output_tokens.is_none())
            {
                return Err(BridgeError::protocol("invalid model usage summary"));
            }
        }
        Ok(())
    }

    pub(crate) fn matches(&self, p: &ModelUsageParams) -> bool {
        self.next_after_id
            .as_ref()
            .zip(p.after_id.as_ref())
            .is_none_or(|(next, after)| next > after)
            && self.model_usage.iter().all(|r| {
                p.provider_id.as_ref().is_none_or(|v| v == &r.provider_id)
                    && p.model_id.as_ref().is_none_or(|v| v == &r.model_id)
                    && p.purpose.as_ref().is_none_or(|v| v == &r.purpose)
            })
            && self.workspace_keys.iter().flatten().all(|k| {
                p.workspace_id.as_ref().is_none_or(|v| v == k)
            })
    }
}
