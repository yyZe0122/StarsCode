use serde::{Deserialize, Deserializer, Serialize, de};

use super::{deserialize_object, present};

/// Closed diagnostic fields. Never deserialize into an arbitrary details map.
/// Discovery and runtime evidence are opt-in. Their envelopes also verify
/// the operation, target or terminal event.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
#[serde(transparent)]
pub struct Failure<const MODEL: bool = false, const RUNTIME: bool = false>(Data);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum CodexModelCheck {
        VersionProbe => "version_probe",
        Initialize => "initialize",
        InitializeRpc => "initialize_rpc",
        InitializeResponse => "initialize_response",
        InitializeUserAgent => "initialize_user_agent",
        InitializeCodexHome => "initialize_codex_home",
        InitializeExchange => "initialize_exchange",
        ConfigRead => "config_read",
        ConfigHooks => "config_hooks",
        ConfigRequirements => "config_requirements",
        ModelProvider => "model_provider",
        AccountRead => "account_read",
        ModelList => "model_list",
        ResultValidation => "result_validation",
    }
);

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct Data {
    category: String,
    code: String,
    source: String,
    stage: String,
    retryable: bool,
    #[serde(
        default,
        deserialize_with = "present",
        skip_serializing_if = "Option::is_none"
    )]
    check: Option<CodexModelCheck>,
    #[serde(
        default,
        deserialize_with = "present",
        skip_serializing_if = "Option::is_none"
    )]
    runtime_reason: Option<String>,
    #[serde(
        default,
        deserialize_with = "present",
        skip_serializing_if = "Option::is_none"
    )]
    file: Option<String>,
    #[serde(
        default,
        deserialize_with = "present",
        skip_serializing_if = "Option::is_none"
    )]
    offset: Option<u32>,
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
    rpc_code: Option<i32>,
    #[serde(
        default,
        deserialize_with = "present",
        skip_serializing_if = "Option::is_none"
    )]
    exit_code: Option<i32>,
    #[serde(
        default,
        deserialize_with = "present",
        skip_serializing_if = "Option::is_none"
    )]
    retry_after_seconds: Option<u32>,
}

impl<'de, const MODEL: bool, const RUNTIME: bool> Deserialize<'de> for Failure<MODEL, RUNTIME> {
    fn deserialize<D: Deserializer<'de>>(d: D) -> Result<Self, D::Error> {
        let data: Data =
            deserialize_object(d).map_err(|_| de::Error::custom("invalid failure fields"))?;
        if !data.valid()
            || !MODEL && data.check.is_some()
            || !RUNTIME && data.runtime_reason.is_some()
        {
            return Err(de::Error::custom("invalid failure"));
        }
        Ok(Self(data))
    }
}

impl<const RUNTIME: bool> Failure<true, RUNTIME> {
    pub(crate) fn has_model_check(&self) -> bool {
        self.0.check.is_some()
    }
}

impl<const MODEL: bool> Failure<MODEL, true> {
    pub(super) fn runtime_reason(&self) -> Option<&str> {
        self.0.runtime_reason.as_deref()
    }

    pub(super) fn runtime_for(&self, root: bool, driver: Option<&str>) -> bool {
        match self.runtime_reason() {
            None => true,
            Some("workflow_supervision") => root,
            Some(_) => driver.is_none_or(|id| self.0.source == id),
        }
    }
}

impl<const RUNTIME: bool> Failure<false, RUNTIME> {
    pub(super) fn code(&self) -> &str {
        &self.0.code
    }
}

impl Failure {
    pub(super) fn unsupported_models(&self) -> bool {
        matches!(self.0.http_status, Some(404 | 405 | 501))
    }

    pub(super) fn config_matches(&self, file: &str, code: &str, offset: Option<i64>) -> bool {
        self.0.code == code
            && self.0.file.as_deref() == Some(file)
            && self.0.offset.map(i64::from) == offset
    }
    pub(super) fn credential_missing(&self, file: &str) -> bool {
        self.0.code == "credential_missing" && self.0.file.as_deref() == Some(file)
    }
}

impl Data {
    fn valid_runtime_reason(&self, reason: &str) -> bool {
        if self.check.is_some() {
            return false;
        }
        matches!(
            (self.code.as_str(), self.source.as_str(), reason),
            (
                "protocol_invalid",
                "codex",
                "tool_interface"
                    | "tool_identity"
                    | "tool_permission"
                    | "tool_input"
                    | "tool_completion"
                    | "request_duplicate"
                    | "receipt"
            ) | (
                "driver_unknown",
                "codex" | "claude" | "acp",
                "approval" | "receipt"
            ) | ("driver_unknown", "codex" | "claude", "request_withdrawn")
                | ("driver_unknown", "codex", "request_duplicate")
                | ("turn_unknown", "core", "workflow_supervision")
        )
    }

    fn valid(&self) -> bool {
        let (category, source, stage, retryable) = match self.code.as_str() {
            "invalid_json" => ("config", "config", "parse", false),
            "duplicate_key" => ("config", "config", "parse", false),
            "invalid_fields" => ("config", "config", "parse", false),
            "invalid_env" => ("config", "config", "parse", false),
            "credential_missing" => ("config", "config", "resolve", false),
            "instance_disabled" => ("config", "config", "admission", false),
            "config_invalid" => ("config", "config", "resolve", false),
            "config_fallback" | "config_policy_conflict" | "config_unverified" => {
                ("config", "codex", "initialize", false)
            }
            "executable_missing" => ("executable", "agentenv", "launch", false),
            "executable_unsafe" => ("executable", "agentenv", "launch", false),
            "verification_unknown" => ("unclassified", "agentenv", "initialize", false),
            "update_plan_invalid" => ("version", "core", "admission", false),
            "installation_busy" => ("executable", "core", "admission", false),
            "installation_changed" => ("version", "agentenv", "admission", false),
            "update_unverified" => ("version", "agentenv", "update", false),
            "update_timeout" => ("executable", "agentenv", "update", false),
            "update_cancelled" => ("executable", "agentenv", "update", false),
            "executable_unavailable" => ("executable", "agentenv", "launch", false),
            "runtime_directory_error" => ("runtime_directory", "agentenv", "launch", false),
            "version_mismatch" => ("version", "official", "initialize", false),
            "digest_mismatch" => ("version", "official", "initialize", false),
            "not_authenticated" => ("authentication", "official", "initialize", false),
            "permission_denied" => ("permission", "official", "admission", false),
            "rpc_authentication" => ("authentication", "acp", "rpc", false),
            "rpc_permission" => ("permission", "codex", "rpc", false),
            "rpc_rejected" => ("driver", "official", "rpc", false),
            "process_exit" => ("driver", "official", "process", false),
            "process_start" => ("driver", "official", "process", false),
            "protocol_invalid" => ("driver", "official", "protocol", false),
            "session_reset" => ("driver", "claude", "protocol", false),
            "tool_deferred" => ("driver", "claude", "turn", false),
            "turn_failed" => ("driver", "official", "turn", false),
            "driver_unknown" => ("unclassified", "official", "turn", false),
            "dns" => ("network", "http", "request", true),
            "connection_refused" => ("network", "http", "request", true),
            "tls" => ("network", "http", "request", false),
            "timeout" => ("network", "http", "request", true),
            "connection_interrupted" => ("network", "http", "request", true),
            "transport_unknown" => ("unclassified", "http", "request", false),
            "proxy_connect" => ("proxy", "http", "request", false),
            "proxy_authentication" => ("proxy", "http", "response", false),
            "http_authentication" => ("authentication", "http", "response", false),
            "http_permission" => ("permission", "http", "response", false),
            "http_rate_limit" => ("rate_limit", "http", "response", true),
            "http_quota" => ("quota", "http", "response", false),
            "http_upstream" => ("upstream", "http", "response", true),
            "http_invalid_request" => ("invalid_request", "http", "response", false),
            "http_unknown" => ("unclassified", "http", "response", false),
            "stream_rate_limit" => ("rate_limit", "http", "stream", true),
            "stream_quota" => ("quota", "http", "stream", false),
            "stream_upstream" => ("upstream", "http", "stream", true),
            "stream_authentication" => ("authentication", "http", "stream", false),
            "stream_permission" => ("permission", "http", "stream", false),
            "stream_invalid_request" => ("invalid_request", "http", "stream", false),
            "stream_unknown" => ("unclassified", "http", "stream", false),
            "invalid_request" => ("invalid_request", "http", "request", false),
            "response_invalid" => ("unclassified", "http", "response", false),
            "command_failed" => ("unclassified", "core", "command", false),
            "turn_unknown" => ("unclassified", "core", "turn", false),
            "admission_denied" => ("permission", "core", "admission", false),
            _ => return false,
        };
        if self.category != category || self.stage != stage || self.retryable != retryable {
            return false;
        }
        if source == "official" {
            if !matches!(
                self.source.as_str(),
                "codex" | "claude" | "antigravity" | "acp"
            ) && !(self.source == "agentenv" && category == "version")
            {
                return false;
            }
        } else if self.source != source {
            return false;
        }
        if self.check.is_some() && (self.source != "codex" || self.code != "protocol_invalid")
            || self
                .runtime_reason
                .as_deref()
                .is_some_and(|r| !self.valid_runtime_reason(r))
            || self.rpc_code.is_some() && self.stage != "rpc"
            || self.code == "rpc_authentication" && self.rpc_code != Some(-32000)
            || self.code == "rpc_rejected" && self.source == "acp" && self.rpc_code == Some(-32000)
            || self.code == "rpc_rejected" && !matches!(self.source.as_str(), "codex" | "acp")
            || self.exit_code.is_some() && self.code != "process_exit"
        {
            return false;
        }
        if stage == "parse" || self.code == "credential_missing" {
            if self.code == "invalid_env" {
                if self.file.as_deref() != Some("env") || self.offset.is_some() {
                    return false;
                }
            } else if !matches!(
                self.file.as_deref(),
                Some("agent.json" | "agent.local.json")
            ) {
                return false;
            }
            if self.offset.is_some_and(|v| !(1..=1048577).contains(&v))
                || matches!(self.code.as_str(), "invalid_json" | "duplicate_key")
                    && self.offset.is_none()
            {
                return false;
            }
        } else if self.offset.is_some() || self.file.is_some() {
            return false;
        }
        if self.retry_after_seconds.is_some_and(|n| {
            !(1..=86400).contains(&n) || !matches!(self.http_status, Some(429 | 503))
        }) {
            return false;
        }
        match self.code.as_str() {
            "http_authentication" => self.http_status == Some(401),
            "http_permission" => self.http_status == Some(403),
            "proxy_authentication" => self.http_status == Some(407),
            "http_rate_limit" | "http_quota" => self.http_status == Some(429),
            "http_upstream" => matches!(self.http_status, Some(500..=599)),
            "http_invalid_request" => matches!(self.http_status, Some(400 | 422)),
            "http_unknown" => {
                matches!(self.http_status, Some(100..=199 | 300..=499))
                    && !matches!(self.http_status, Some(400 | 401 | 403 | 407 | 422))
            }
            _ => self.http_status.is_none(),
        }
    }
}
