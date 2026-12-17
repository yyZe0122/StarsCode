use super::*;
use std::collections::HashSet;

inspection_object!(OfficialQuotaReadParams {
    provider_id: String,
    expected_revision: String,
    refresh: bool,
} optional { timeout_ms: u16, });

impl OfficialQuotaReadParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if !valid_discovery_target(Some(&self.provider_id), Some(&self.expected_revision)) {
            return Err(BridgeError::invalid("invalid quota target"));
        }
        validate_timeout(self.timeout_ms)
    }

    pub(crate) fn matches(&self, r: &OfficialQuotaReport) -> bool {
        self.provider_id == r.provider_id && self.expected_revision == r.saved_revision
    }
}

inspection_object!(OfficialQuotaReport {
    provider_id: String,
    saved_revision: String,
    checked_at: String,
    product: String,
    state: String,
    groups: Vec<QuotaGroup>,
} optional {});

inspection_object!(QuotaGroup {
    group_name: String,
    buckets: Vec<QuotaBucket>,
} optional {});

inspection_object!(QuotaBucket {
    bucket_id: String,
    label: String,
    window: String,
    #[serde(deserialize_with = "Option::deserialize")]
    remaining_percent: Option<f64>,
} optional { window_duration_mins: i32, reset_time: String, resets_at: String, });

fn key(s: &str) -> bool {
    s.len() <= 64
        && s.as_bytes().first().is_some_and(u8::is_ascii_alphanumeric)
        && s.bytes()
            .all(|b| b.is_ascii_alphanumeric() || b"._-".contains(&b))
}

fn label(s: &str) -> bool {
    s.chars().count() <= 128
        && s.chars().next().is_some_and(char::is_alphanumeric)
        && s.chars()
            .all(|c| c.is_alphanumeric() || " ._()&+/-".contains(c))
}

impl OfficialQuotaReport {
    pub(crate) fn valid(&self) -> bool {
        if !valid_discovery_target(Some(&self.provider_id), Some(&self.saved_revision))
            || valid_timestamp(&self.checked_at).is_none()
            || self.groups.len() > 256
        {
            return false;
        }
        let codex = self.product == "codex";
        if !codex && self.product != "antigravity" {
            return matches!(
                self.product.as_str(),
                "claude" | "acp" | "kimi-code" | "http"
            ) && self.state == "unsupported"
                && self.groups.is_empty();
        }
        let mut seen = HashSet::new();
        self.state == "ok"
            && self.groups.iter().all(|g| {
                label(&g.group_name)
                    && g.buckets.len() <= 256
                    && g.buckets.iter().all(|b| {
                        key(&b.bucket_id)
                            && label(&b.label)
                            && key(&b.window)
                            && b.remaining_percent
                                .is_none_or(|p| (0.0..=100.0).contains(&p))
                            && b.window_duration_mins.is_none_or(|n| n > 0)
                            && (if codex {
                                b.reset_time.is_none()
                            } else {
                                b.resets_at.is_none()
                            })
                            && b.reset_time
                                .as_ref()
                                .or(b.resets_at.as_ref())
                                .is_none_or(|at| {
                                    valid_timestamp(at).is_some_and(|t| t.unix_timestamp() > 0)
                                })
                            && (!codex
                                || matches!(b.window.as_str(), "primary" | "secondary")
                                    && seen.insert((&b.bucket_id, &b.window)))
                    })
            })
    }
}
