use serde::{Deserialize, Deserializer, Serialize, de};
use serde_json::value::RawValue;

use super::{CoreId, RequestId, Sequence, deserialize_object, present, valid_timestamp};

const DEFAULT_LIMIT: usize = 64;
const MAX_SCAN: usize = 256;
const MAX_LINE_BYTES: usize = 4 << 10;

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum LogLevel {
        Debug => "debug",
        Info => "info",
        Warn => "warn",
        Error => "error",
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum LogComponent {
        Core => "core",
        Worktree => "worktree",
        Proctree => "proctree",
        ModelCatalog => "modelcatalog",
        InjectScan => "injectscan",
        Config => "config",
        Inspection => "inspection",
    }
);

// The WebView can supply filters or pagination, never both in a query.
// Do not echo rejected keys or enum values in a Tauri argument error.
macro_rules! logs_params {
    ($name:ident { $($field:ident: $ty:ty,)* }) => {
        #[derive(Clone, Default, Serialize)]
        pub struct $name {
            $(#[serde(skip_serializing_if = "Option::is_none")]
              pub $field: Option<$ty>,)*
        }

        impl<'de> Deserialize<'de> for $name {
            fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
                #[derive(Deserialize)]
                #[serde(deny_unknown_fields)]
                struct Args {
                    $(#[serde(default, deserialize_with = "present")] $field: Option<$ty>,)*
                }
                let Args { $($field),* } = deserialize_object(deserializer)
                    .map_err(|_| <D::Error as de::Error>::custom("invalid diagnostics parameters"))?;
                Ok(Self { $($field),* })
            }
        }
    };
}

logs_params!(LogsFilter {
    level: LogLevel,
    component: LogComponent,
    tree_id: CoreId,
});
logs_params!(LogsQueryParams {
    head_seq: Sequence,
    after_seq: Sequence,
    before_seq: Sequence,
    limit: usize,
});

impl LogsQueryParams {
    pub(crate) fn valid(&self) -> bool {
        !(self.after_seq.is_some() && self.before_seq.is_some())
            && self
                .limit
                .is_none_or(|limit| (1..=MAX_SCAN).contains(&limit))
    }
}

impl LogsFilter {
    fn active(&self) -> bool {
        self.level.is_some() || self.component.is_some() || self.tree_id.is_some()
    }

    fn matches(&self, entry: &Entry) -> bool {
        self.level.is_none_or(|level| level == entry.level)
            && self
                .component
                .is_none_or(|component| component == entry.component)
            && self
                .tree_id
                .as_ref()
                .is_none_or(|id| Some(id) == entry.tree_id.as_ref())
    }
}

wire_object!(
    pub struct LogsSubscription {
        subscription_id: RequestId,
        head_seq: Sequence,
    }
);

wire_object!(
    struct Attrs {
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        count: Option<i64>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        http_status: Option<u16>,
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
        reclaim_scope: Option<String>,
    }
);

impl Attrs {
    fn valid(&self) -> bool {
        self.count.is_none_or(|n| n >= 0)
            && self.http_status.is_none_or(|n| (100..=599).contains(&n))
            && matches!(
                self.driver.as_deref(),
                None | Some("native" | "codex" | "claude" | "acp" | "antigravity")
            )
            && matches!(
                self.reclaim_scope.as_deref(),
                None | Some("tree" | "root_only" | "unconfirmed")
            )
    }
}

wire_object!(
    struct Entry {
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        failure: Option<super::Failure<true, true>>,
        seq: Sequence,
        at: String,
        level: LogLevel,
        component: LogComponent,
        operation: String,
        result: String,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        duration_ms: Option<i64>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        tree_id: Option<CoreId>,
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
        task_id: Option<CoreId>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        provider_id: Option<CoreId>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        instance_id: Option<CoreId>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        correlation_id: Option<CoreId>,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        attrs: Option<Attrs>,
    }
);

impl Entry {
    fn valid(&self) -> bool {
        self.seq > Sequence::ZERO
            && valid_timestamp(&self.at).is_some()
            && self.duration_ms.is_none_or(|n| n >= 0)
            && (self.failure.is_none() || !matches!(self.result.as_str(), "ok" | "cancelled"))
            && self.failure.as_ref().is_none_or(|f| {
                (!f.has_model_check()
                    || self.operation == "official_models_discover"
                        && !matches!(self.result.as_str(), "deadline_exceeded" | "core_closing"))
                    && (f.runtime_reason().is_none()
                        || self.operation == "turn_finish"
                            && self.result == "failed"
                            && f.runtime_for(
                                self.task_id.is_none(),
                                self.attrs.as_ref().and_then(|a| a.driver.as_deref()),
                            ))
            })
            && self.attrs.as_ref().is_none_or(Attrs::valid)
            && (self.result != "unknown_provider" || self.provider_id.is_none())
            && (self.correlation_id.is_none() || self.component == LogComponent::Inspection)
            && self.component.allows(&self.operation, &self.result)
    }
}

pub(super) fn logged_inspection(op: &str) -> bool {
    matches!(
        op,
        "provider_probe"
            | "provider_models_discover"
            | "preset_models_discover"
            | "official_cli_check"
            | "official_models_discover"
            | "official_setup_check"
            | "official_quota_read"
    )
}

impl LogComponent {
    // Keep the operation and outcome pairs aligned with diagnostics/entry.go.
    fn allows(self, op: &str, result: &str) -> bool {
        use LogComponent::*;
        let component = match op {
            "start"
            | "stop"
            | "workspace_open"
            | "snapshot_load"
            | "model_route"
            | "turn_start"
            | "turn_finish"
            | "tree_commit"
            | "interaction_request"
            | "interaction_answer" => Core,
            "git" => Worktree,
            "reclaim" => Proctree,
            "init" | "model_metadata_refresh" => ModelCatalog,
            "scan" => InjectScan,
            "config_catalog" | "config_get" | "config_apply" | "config_init" | "credential_set"
            | "credential_delete" => Config,
            _ if logged_inspection(op) => Inspection,
            _ => return false,
        };
        if self != component {
            return false;
        }
        if matches!(op, "official_models_discover" | "official_quota_read") {
            return matches!(
                result,
                "ok" | "failed"
                    | "cancelled"
                    | "deadline_exceeded"
                    | "unknown_provider"
                    | "core_closing"
                    | "inspection_busy"
                    | "config_conflict"
                    | "config_invalid"
                    | "config_unsafe"
                    | "config_io_error"
                    | "unsupported"
                    | "response_invalid"
                    | "response_too_large"
            ) || op == "official_quota_read"
                && matches!(result, "auth_required" | "forbidden" | "remote_unavailable");
        }
        if op == "official_setup_check" {
            return matches!(
                result,
                "ok" | "failed"
                    | "cancelled"
                    | "deadline_exceeded"
                    | "core_closing"
                    | "inspection_busy"
                    | "unsupported"
                    | "executable_missing"
                    | "executable_unsafe"
                    | "executable_unknown"
            );
        }
        match result {
            "ok" | "failed" | "cancelled" | "deadline_exceeded" => true,
            "marker_detected" | "text_rejected" => op == "scan",
            "reclaim_incomplete" => op == "reclaim",
            "cache_invalid" => op == "init",
            "catalog_too_small" => self == ModelCatalog,
            "cache_write_failed" => op == "model_metadata_refresh",
            "config_invalid" | "config_unsafe" | "config_io_error" => {
                matches!(self, Config | Inspection)
            }
            "config_conflict" => matches!(self, Config | Inspection) && op != "config_get",
            "receipt_too_large" => op == "config_catalog",
            "config_exists" => op == "config_init",
            "config_in_use" => op == "config_apply",
            "credential_invalid" | "credential_in_use" => {
                matches!(op, "credential_set" | "credential_delete")
            }
            "core_closing" => {
                self == Inspection
                    || matches!(
                        op,
                        "config_init"
                            | "config_apply"
                            | "credential_set"
                            | "credential_delete"
                            | "model_metadata_refresh"
                    )
            }
            "inspection_busy" | "remote_unavailable" | "redirect_blocked" | "response_invalid"
            | "response_too_large" => self == Inspection || op == "model_metadata_refresh",
            "unknown_provider"
            | "credential_unavailable"
            | "unsupported"
            | "rate_limited"
            | "forbidden" => self == Inspection,
            "auth_required" => matches!(
                op,
                "provider_probe" | "provider_models_discover" | "preset_models_discover"
            ),
            "invalid_workspace" => op == "provider_probe",
            "unsupported_profile"
            | "unsupported_driver"
            | "executable_missing"
            | "executable_unsafe"
            | "executable_unknown" => matches!(op, "provider_probe" | "official_cli_check"),
            _ => false,
        }
    }
}

// Measure the original JSON, including escapes and internal whitespace. Only
// the checked fields survive, for both a history page and a live push.
#[derive(Debug, Clone, Serialize)]
pub struct LogEntry(Entry);

impl<'de> Deserialize<'de> for LogEntry {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        let raw = <&RawValue>::deserialize(deserializer)?;
        if raw.get().len() + 1 <= MAX_LINE_BYTES
            && let Ok(entry) = serde_json::from_str::<Entry>(raw.get())
            && entry.valid()
        {
            return Ok(Self(entry));
        }
        Err(de::Error::custom("invalid diagnostics entry"))
    }
}

wire_object!(
    pub struct LogGapRange {
        code: String,
        from_seq: Sequence,
        to_seq: Sequence,
    }
);

wire_object!(
    pub struct LogsPage {
        head_seq: Sequence,
        floor_seq: Sequence,
        entries: Vec<LogEntry>,
        has_more: bool,
        #[serde(
            default,
            deserialize_with = "present",
            skip_serializing_if = "Option::is_none"
        )]
        next_after_seq: Option<Sequence>,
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
        gap: Option<LogGapRange>,
        ingress_dropped: u64,
    }
);

impl LogsPage {
    pub(crate) fn matches(&self, filter: &LogsFilter, params: &LogsQueryParams) -> bool {
        if !params.valid()
            || params.head_seq.is_some_and(|head| head != self.head_seq)
            || self.floor_seq > self.head_seq
            || self.entries.len() > params.limit.unwrap_or(DEFAULT_LIMIT)
            || params
                .after_seq
                .or(params.before_seq)
                .is_some_and(|cursor| cursor > self.head_seq)
        {
            return false;
        }

        // Reconstruct the physical scan (start, end], even on a filtered empty page.
        let after = params.after_seq.unwrap_or_default().get();
        let through = params
            .before_seq
            .map_or(self.head_seq.get(), |s| s.get().saturating_sub(1));
        let floor = through.min(self.floor_seq.get());
        let mut start = after.max(floor);
        let mut end = through;
        match (self.next_after_seq, self.next_before_seq) {
            (Some(next), None) if params.after_seq.is_some() => {
                if next.get() <= start || next.get() > end || self.has_more != (next.get() < end) {
                    return false;
                }
                end = next.get();
            }
            (None, Some(next)) if params.after_seq.is_none() => {
                if next.get() <= start
                    || next.get() > end
                    || self.has_more != (next.get() > start + 1)
                {
                    return false;
                }
                start = next.get() - 1;
            }
            (None, None) if !self.has_more => {}
            _ => return false,
        }
        if end - start > MAX_SCAN as u64
            || !filter.active() && end - start != self.entries.len() as u64
        {
            return false;
        }
        let mut previous = start;
        for LogEntry(entry) in &self.entries {
            if entry.seq.get() <= previous || entry.seq.get() > end || !filter.matches(entry) {
                return false;
            }
            previous = entry.seq.get();
        }

        // A backwards scan reaches the evicted prefix only on its last page.
        if after < floor && (params.after_seq.is_some() || !self.has_more) {
            return self.gap.as_ref().is_some_and(|gap| {
                gap.code == "cursor_expired"
                    && gap.from_seq.get() == after + 1
                    && gap.to_seq.get() == floor
            });
        }
        self.gap.is_none()
    }
}

#[derive(Clone, Serialize)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum LogsPush {
    LogEntry {
        subscription_id: RequestId,
        entry: LogEntry,
    },
    LogGap {
        subscription_id: RequestId,
        #[serde(flatten)]
        gap: LogGapRange,
    },
}

impl LogsPush {
    pub fn sequence(&self) -> Sequence {
        match self {
            Self::LogEntry { entry, .. } => entry.0.seq,
            Self::LogGap { gap, .. } => gap.to_seq,
        }
    }

    pub(crate) fn follows(
        &self,
        instance: &CoreId,
        id: &RequestId,
        filter: &LogsFilter,
        previous: Sequence,
    ) -> bool {
        let (owner, first) = match self {
            Self::LogEntry {
                subscription_id,
                entry: LogEntry(entry),
            } => {
                if !filter.matches(entry)
                    || entry.instance_id.as_ref().is_some_and(|v| v != instance)
                {
                    return false;
                }
                (subscription_id, entry.seq)
            }
            Self::LogGap {
                subscription_id,
                gap,
            } => {
                if gap.code != "slow_consumer" || gap.from_seq > gap.to_seq {
                    return false;
                }
                (subscription_id, gap.from_seq)
            }
        };
        owner == id && first > previous && (filter.active() || previous.next() == Some(first))
    }
}
