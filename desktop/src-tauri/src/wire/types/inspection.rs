use std::fmt;

use serde::{Deserialize, Deserializer, Serialize, de};

use super::{
    BridgeError, BridgeResult, Capability, Negotiated, deserialize_object, present, valid_timestamp,
};

// Neither Tauri argument errors nor Debug output may quote a rejected field,
// provider identifier, candidate or version string.
macro_rules! inspection_object {
    ($name:ident { $( $(#[$attr:meta])* $field:ident: $ty:ty, )* }
        optional { $( $opt:ident: $kind:ty, )* }
        $(desktop { $local:ident: $output:ty, })?) => {
        #[derive(Clone, Serialize)]
        pub struct $name {
            $(pub $field: $ty,)*
            $(#[serde(skip_serializing_if = "Option::is_none")]
              pub $opt: Option<$kind>,)*
            // A desktop-only field is absent from the strict peer decoder.
            $(#[serde(skip_serializing_if = "Option::is_none")]
              pub $local: Option<$output>,)?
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
                struct Fields {
                    $($(#[$attr])* $field: $ty,)*
                    $(#[serde(default, deserialize_with = "present")]
                      $opt: Option<$kind>,)*
                }
                let Fields { $($field,)* $($opt,)* } = deserialize_object(deserializer)
                    .map_err(|_| <D::Error as de::Error>::custom("invalid inspection object"))?;
                Ok(Self { $($field,)* $($opt,)* $($local: None,)? })
            }
        }
    };
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum ProbeScope {
        Local => "local",
        Remote => "remote",
    }
);

fn valid_provider(id: &str) -> bool {
    !id.is_empty() && id.trim() == id && !id.contains(['/', '\0', '\r', '\n'])
}

fn validate_timeout(timeout_ms: Option<u16>) -> BridgeResult<()> {
    if timeout_ms.is_some_and(|ms| !(1..=30000).contains(&ms)) {
        return Err(BridgeError::invalid("invalid inspection timeout"));
    }
    Ok(())
}

macro_rules! provider_params {
    ($name:ident { $($field:ident: $ty:ty),* $(,)? }) => {
        inspection_object!($name {
            provider_id: String,
        } optional {
            expected_revision: String,
            timeout_ms: u16,
            $($field: $ty,)*
        });

        impl $name {
            pub(crate) fn validate(&self, ack: Option<&Negotiated>) -> BridgeResult<()> {
                // Only the desktop's main ACK determines whether a revision is
                // mandatory. The wire format itself permits inspection-only clients.
                let managed = ack.is_some_and(|a| a.supports(Capability::Profiles));
                if !valid_provider(&self.provider_id)
                    || self.expected_revision.as_ref().map_or(managed, |r| r.trim().is_empty())
                {
                    return Err(BridgeError::invalid("invalid inspection target"));
                }
                validate_timeout(self.timeout_ms)
            }

            fn matches_target(&self, id: &str, revision: &str) -> bool {
                self.provider_id == id
                    && self.expected_revision.as_deref().is_none_or(|r| r == revision)
            }
        }
    };
}

provider_params!(ProviderProbeParams { scope: ProbeScope });
provider_params!(ProviderModelsDiscoverParams {});

mod management;
pub use management::*;
mod quota;
pub use quota::*;
provider_params!(OfficialCliCheckParams {
    check_upstream: bool,
});

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum OfficialSetupProduct {
        Codex => "codex",
        Antigravity => "antigravity",
    }
);

inspection_object!(OfficialSetupCheckParams {
    product: OfficialSetupProduct,
} optional {
    timeout_ms: u16,
});

impl OfficialSetupCheckParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_timeout(self.timeout_ms)
    }
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum PresetId {
        OpenAiChat => "openai-chat",
        OpenAiResponses => "openai-responses",
        Anthropic => "anthropic",
        Gemini => "gemini",
        DeepSeek => "deepseek",
    }
);

inspection_object!(PresetModelsDiscoverParams {
    preset_id: PresetId,
    api_key: String,
} optional {
    timeout_ms: u16,
});

impl PresetModelsDiscoverParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        let key = self.api_key.as_str();
        if key.is_empty()
            || key.trim() != key
            || key.chars().any(char::is_control)
            || key.contains(['\u{2028}', '\u{2029}'])
            || (key.starts_with("{env:") || key.starts_with("{file:")) && key.ends_with('}')
        {
            return Err(BridgeError::invalid("invalid preset credential"));
        }
        validate_timeout(self.timeout_ms)
    }
}

inspection_object!(ModelMetadataRefreshParams {} optional {
    full_catalog: bool,
    timeout_ms: u16,
});

impl ModelMetadataRefreshParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_timeout(self.timeout_ms)
    }
}

fn valid_source(id: &str, revision: &str, checked_at: &str) -> bool {
    valid_provider(id) && !revision.trim().is_empty() && valid_timestamp(checked_at).is_some()
}

fn inspection_reason(code: &str) -> bool {
    matches!(
        code,
        "config_invalid"
            | "credential_unavailable"
            | "auth_required"
            | "unsupported"
            | "unsupported_profile"
            | "unsupported_driver"
            | "executable_missing"
            | "executable_unsafe"
            | "executable_unknown"
            | "forbidden"
            | "rate_limited"
            | "remote_unavailable"
            | "redirect_blocked"
            | "response_invalid"
            | "response_too_large"
            | "deadline_exceeded"
    )
}

// Only these peer codes are meaningful for an inspection. In particular, a
// local transport error must not be accepted as a Core refresh receipt.
pub(crate) fn inspection_peer_code(code: &str) -> bool {
    inspection_reason(code)
        || matches!(
            code,
            "version_mismatch"
                | "protocol_error"
                | "unsupported_command"
                | "instance_changed"
                | "run_unresolved"
                | "command_failed"
                | "invalid_result"
                | "receipt_too_large"
                | "inspection_busy"
                | "core_closing"
                | "cancelled"
                | "invalid_workspace"
                | "unknown_provider"
                | "config_conflict"
                | "config_io_error"
                | "config_unsafe"
        )
}

// Same NUL-separated UTF-8 input and 16-byte prefix as localipc.inspectionContext.
// ACP uses the provider_probe log operation but has its own request method.
pub(crate) fn inspection_correlation_id(
    instance: &super::CoreId,
    method: &str,
    ticket: &super::RequestId,
) -> Option<super::CoreId> {
    use sha2::{Digest, Sha256};
    if method != "acp_inspect" && !super::logs::logged_inspection(method) {
        return None;
    }
    let hash = Sha256::digest(format!(
        "starscode/diagnostics/inspection/v1\0{instance}\0{method}\0{ticket}"
    ));
    Some(super::CoreId(super::lower_hex(&hash[..16])))
}

// Discard any peer-supplied ID. The caller can attach its own ticket with with_id.
pub(crate) fn inspection_error(mut error: BridgeError) -> BridgeError {
    error.detail = None;
    error.diagnostic = None;
    error.supported_major = None;
    error.request_id = None;
    error.correlation_id = None;
    if !inspection_peer_code(&error.code)
        && !matches!(
            error.code.as_str(),
            "invalid_argument"
                | "not_connected"
                | "closed"
                | "not_running"
                | "identity_mismatch"
                | "transport_error"
                | "random_failed"
                | "slow_consumer"
                | "request_id_conflict"
        )
    {
        error.code = "command_failed".into();
    }
    error
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum ProbeState {
        Ok => "ok",
        Failed => "failed",
        Unknown => "unknown",
        Unsupported => "unsupported",
    }
);

inspection_object!(ProbeObservation {
    state: ProbeState,
    #[serde(deserialize_with = "Option::deserialize")]
    checked_at: Option<String>,
} optional {
    failure: super::Failure,
    reason: String,
});

impl ProbeObservation {
    fn valid(&self) -> bool {
        (self.state != ProbeState::Ok || self.reason.is_none())
            && (self.failure.is_none() || matches!(self.state, ProbeState::Failed | ProbeState::Unknown) && self.reason.is_some())
            && self.reason.as_deref().is_none_or(inspection_reason)
            && match &self.checked_at {
                Some(at) => valid_timestamp(at).is_some(),
                None => matches!(self.state, ProbeState::Unknown | ProbeState::Unsupported),
            }
    }
}

inspection_object!(ProviderProbeReport {
    provider_id: String,
    saved_revision: String,
    checked_at: String,
    config: ProbeObservation,
    executable: ProbeObservation,
    network: ProbeObservation,
    auth: ProbeObservation,
} optional {});

impl ProviderProbeReport {
    pub(crate) fn valid(&self) -> bool {
        valid_source(&self.provider_id, &self.saved_revision, &self.checked_at)
            && self.config.valid()
            && self.executable.valid()
            && self.network.valid()
            && self.auth.valid()
            && (self.auth.checked_at.is_none() || self.network.state == ProbeState::Ok)
    }

    pub(crate) fn matches(&self, params: &ProviderProbeParams) -> bool {
        params.matches_target(&self.provider_id, &self.saved_revision)
            && (params.scope == Some(ProbeScope::Remote)
                || self.network.checked_at.is_none() && self.auth.checked_at.is_none())
    }
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum DiscoveryState {
        Complete => "complete",
        Truncated => "truncated",
        Unsupported => "unsupported",
    }
);

inspection_object!(ProviderModelsDiscoverReport {
    provider_id: String,
    saved_revision: String,
    checked_at: String,
    state: DiscoveryState,
    ids: Vec<String>,
} optional {
    failure: super::Failure,
    reason: String,
});

impl ProviderModelsDiscoverReport {
    pub(crate) fn valid(&self) -> bool {
        valid_source(&self.provider_id, &self.saved_revision, &self.checked_at)
            && self.failure.as_ref().is_none_or(|failure|
                self.state == DiscoveryState::Unsupported && failure.unsupported_models())
            && valid_discovery(self.state, &self.ids, self.reason.as_deref())
    }

    pub(crate) fn matches(&self, params: &ProviderModelsDiscoverParams) -> bool {
        params.matches_target(&self.provider_id, &self.saved_revision)
    }
}

inspection_object!(PresetModelsDiscoverReport {
    preset_id: PresetId,
    checked_at: String,
    state: DiscoveryState,
    ids: Vec<String>,
} optional {
    failure: super::Failure,
    reason: String,
});

impl PresetModelsDiscoverReport {
    pub(crate) fn valid(&self) -> bool {
        valid_timestamp(&self.checked_at).is_some()
            && self.failure.as_ref().is_none_or(|failure|
                self.state == DiscoveryState::Unsupported && failure.unsupported_models())
            && valid_discovery(self.state, &self.ids, self.reason.as_deref())
    }

    pub(crate) fn matches(&self, params: &PresetModelsDiscoverParams) -> bool {
        self.preset_id == params.preset_id
            && self
                .ids
                .iter()
                .all(|id| !id.contains(params.api_key.as_str()))
    }
}

fn valid_discovery(state: DiscoveryState, ids: &[String], reason: Option<&str>) -> bool {
    reason.is_none_or(inspection_reason)
        && (state != DiscoveryState::Unsupported || ids.is_empty())
        && ids.len() <= 1024
        && ids.windows(2).all(|pair| pair[0] < pair[1])
        && ids.iter().all(|id| valid_model_id(id))
}

fn valid_model_id(id: &str) -> bool {
    if id.is_empty() || id.len() > 256 || id.contains("://") || id.starts_with("//") {
        return false;
    }
    if let Some((scheme, _)) = id.split_once(':') {
        // Match Go's single-codepoint lowercase mapping, including dotted I.
        let scheme: String = scheme
            .chars()
            .map(|c| c.to_lowercase().next().unwrap())
            .collect();
        if matches!(
            scheme.as_str(),
            "http" | "https" | "file" | "ftp" | "mailto" | "data" | "javascript"
        ) {
            return false;
        }
    }
    !id.chars()
        .any(|c| c.is_whitespace() || c.is_control() || format_character(c))
}

// Rust's is_control covers Cc. Core also excludes the Unicode Cf category.
fn format_character(c: char) -> bool {
    matches!(
        c as u32,
        0x00ad | 0x0600..=0x0605 | 0x061c | 0x06dd | 0x070f | 0x0890..=0x0891
            | 0x08e2 | 0x180e | 0x200b..=0x200f | 0x202a..=0x202e | 0x2060..=0x2064
            | 0x2066..=0x206f | 0xfeff | 0xfff9..=0xfffb | 0x110bd | 0x110cd
            | 0x13430..=0x1343f | 0x1bca0..=0x1bca3 | 0x1d173..=0x1d17a
            | 0xe0001 | 0xe0020..=0xe007f
    )
}

inspection_object!(ModelMetadataRefreshReport {
    checked_at: String,
    model_count: i64,
    cache: String,
    effective_for: String,
} optional {
    reason: String,
});

impl ModelMetadataRefreshReport {
    pub(crate) fn valid(&self) -> bool {
        valid_timestamp(&self.checked_at).is_some()
            && self.model_count > 0
            && matches!(
                (
                    self.cache.as_str(),
                    self.effective_for.as_str(),
                    self.reason.as_deref()
                ),
                ("stored", "next_snapshot", None)
                    | (
                        "unchanged",
                        "none",
                        Some("catalog_too_small" | "cache_write_failed")
                    )
            )
    }
}

inspection_object!(LocalCli {
    state: String,
    sha256: String,
} optional {
    version: String,
    verification: String,
});

inspection_object!(UpstreamCli {
    state: String,
    #[serde(deserialize_with = "Option::deserialize")]
    checked_at: Option<String>,
} optional {
    version: String,
    reason: String,
});

// Three canonical numeric components and optional build metadata. Avoid
// integer conversion, since the wire format does not bound each component.
fn cli_version(version: &str) -> bool {
    let core = if let Some((core, build)) = version.split_once('+') {
        if !build.split('.').all(|part| {
            !part.is_empty() && part.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'-')
        }) {
            return false;
        }
        core
    } else {
        version
    };
    core.split('.').count() == 3
        && core.split('.').all(|n| {
            !n.is_empty()
                && (n == "0" || !n.starts_with('0'))
                && n.bytes().all(|b| b.is_ascii_digit())
        })
}

impl LocalCli {
    fn valid(&self) -> bool {
        if (self.state == "detected") != self.version.is_some()
            || !self.version.as_deref().is_none_or(cli_version)
        {
            return false;
        }
        match (
            self.state.as_str(),
            self.sha256.as_str(),
            self.verification.as_deref(),
        ) {
            ("detected", "match", Some("windows_signature")) => cfg!(windows),
            ("detected", "match", Some("known_sha256"))
            | ("detected", "not_applicable", None)
            | ("unknown", "unknown", Some("read_failed"))
            | ("unknown", "mismatch", None)
            | ("missing" | "unsafe" | "unknown", "unknown" | "not_applicable", None)
            | ("unsupported", "unsupported_platform" | "not_applicable", None) => true,
            _ => false,
        }
    }
}

impl UpstreamCli {
    fn valid(&self) -> bool {
        matches!(
            self.state.as_str(),
            "not_checked" | "available" | "unknown" | "unsupported"
        ) && matches!(self.state.as_str(), "available" | "unknown") == self.checked_at.is_some()
            && self
                .checked_at
                .as_deref()
                .is_none_or(|at| valid_timestamp(at).is_some())
            && (self.state == "available") == self.version.is_some()
            && self.version.as_deref().is_none_or(cli_version)
            && self.reason.as_deref().is_none_or(inspection_reason)
    }
}

inspection_object!(OfficialCliCheckReport {
    provider_id: String,
    saved_revision: String,
    checked_at: String,
    product: String,
    local: LocalCli,
    verified_version: String,
    compatibility: String,
    upstream: UpstreamCli,
    #[serde(deserialize_with = "Option::deserialize")]
    update_available: Option<bool>,
} optional {
    failure: super::Failure,
});

impl OfficialCliCheckReport {
    pub(crate) fn valid(&self) -> bool {
        let expected = match self.local.version.as_deref() {
            Some(version) if version != self.verified_version => "unverified",
            Some(_) if self.local.sha256 == "match" => "verified",
            _ => "unknown",
        };
        valid_source(&self.provider_id, &self.saved_revision, &self.checked_at)
            && self.local.valid()
            && self.upstream.valid()
            && self.compatibility == expected
            && (self.failure.is_none() || self.local.state != "detected" || self.compatibility == "unverified" || self.upstream.reason.is_some())
            && self.update_available.is_some()
                == (self.local.version.is_some() && self.upstream.version.is_some())
            && match self.product.as_str() {
                "codex" | "claude" if self.local.sha256 == "not_applicable" => {
                    self.local.state != "unsupported" && cli_version(&self.verified_version)
                }
                "codex" | "claude" | "kimi-code" | "antigravity" => {
                    self.local.sha256 != "not_applicable"
                        && cli_version(&self.verified_version)
                        && (self.product != "kimi-code"
                            || self.local.verification.as_deref() != Some("windows_signature"))
                        && self.compatibility != "unverified"
                }
                "" | "acp" => {
                    self.local.state == "unsupported"
                        && self.local.sha256 == "not_applicable"
                        && self.verified_version.is_empty()
                        && self.upstream.state == "unsupported"
                }
                _ => false,
            }
    }

    pub(crate) fn matches(&self, params: &OfficialCliCheckParams) -> bool {
        params.matches_target(&self.provider_id, &self.saved_revision)
            && (self.upstream.state == "unsupported"
                || self.upstream.checked_at.is_some() == params.check_upstream.unwrap_or(false))
    }
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum OfficialSetupPolicy {
        Unchecked => "unchecked",
        Compatible => "compatible",
        ProfileMissing => "profile_missing",
        ProviderConflict => "provider_conflict",
        IntegrationsConflict => "integrations_conflict",
        DefaultModeRequired => "default_mode_required",
        PolicyConflict => "policy_conflict",
    }
);

inspection_object!(OfficialSetupCheckReport {
    product: OfficialSetupProduct,
    checked_at: String,
    local: LocalCli,
    verified_version: String,
    policy: OfficialSetupPolicy,
} optional {
    failure: super::Failure,
});

impl OfficialSetupCheckReport {
    pub(crate) fn valid(&self) -> bool {
        valid_timestamp(&self.checked_at).is_some()
            && self.local.valid()
            && cli_version(&self.verified_version)
            && (self.failure.is_none() || self.policy != OfficialSetupPolicy::Compatible)
            && match (self.local.state.as_str(), self.local.sha256.as_str()) {
                ("detected", "match") => {
                    self.local.version.as_ref() == Some(&self.verified_version)
                        && self.policy != OfficialSetupPolicy::Unchecked
                        && (self.policy != OfficialSetupPolicy::DefaultModeRequired
                            || self.product == OfficialSetupProduct::Antigravity)
                }
                ("missing" | "unsafe" | "unknown", "unknown")
                | ("unknown", "mismatch")
                | ("unsupported", "unsupported_platform") => {
                    self.policy == OfficialSetupPolicy::Unchecked
                }
                _ => false,
            }
    }

    pub(crate) fn matches(&self, params: &OfficialSetupCheckParams) -> bool {
        self.product == params.product
    }
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum OfficialModelsProduct {
        Codex => "codex",
        Claude => "claude",
        Antigravity => "antigravity",
    }
);

inspection_object!(OfficialModelsDiscoverParams {
    product: OfficialModelsProduct,
} optional {
    installation_id: String,
    provider_id: String,
    expected_revision: String,
    timeout_ms: u16,
});

fn valid_discovery_target(id: Option<&str>, revision: Option<&str>) -> bool {
    match (id, revision) {
        (None, None) => true,
        (Some(id), Some(revision)) => {
            id.len() <= 64
                && crate::wire::token(id)
                && !id.contains('.')
                && super::is_lower_hex(revision, 64)
        }
        _ => false,
    }
}

inspection_object!(AcpInspectParams {
    provider_id: String,
    expected_revision: String,
    workspace: String,
} optional {
    timeout_ms: u16,
});

impl AcpInspectParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if !valid_discovery_target(Some(&self.provider_id), Some(&self.expected_revision))
            || !std::path::Path::new(&self.workspace).is_absolute()
            || self.workspace.contains('\0')
        {
            return Err(BridgeError::invalid("invalid ACP inspection target"));
        }
        validate_timeout(self.timeout_ms)
    }
}

inspection_object!(AcpSelectValue {
    value: String,
    name: String,
} optional {});

inspection_object!(AcpSelectOption {
    r#type: String,
    id: String,
    name: String,
    current_value: String,
    values: Vec<AcpSelectValue>,
} optional {
    category: String,
});

inspection_object!(AcpAuthMethod {
    id: String,
    name: String,
    r#type: String,
} optional {});

inspection_object!(AcpCapabilities {
    load: bool,
    resume: bool,
    list: bool,
    close: bool,
    delete: bool,
    options: bool,
    title: bool,
    system_prompt: bool,
    r#override: bool,
    additional_directories: bool,
    image: bool,
    audio: bool,
    embedded_context: bool,
    http: bool,
    sse: bool,
    logout: bool,
} optional {});

inspection_object!(AcpInspectReport {
    provider_id: String,
    expected_revision: String,
    state: String,
    protocol_version: u8,
    options: Vec<AcpSelectOption>,
} optional {
    reason: String,
    capabilities: AcpCapabilities,
    auth_methods: Vec<AcpAuthMethod>,
    failure: super::Failure,
    agent_name: String,
    agent_version: String,
    resume_method: String,
});

impl AcpInspectReport {
    pub(crate) fn matches(&self, params: &AcpInspectParams) -> bool {
        self.provider_id == params.provider_id && self.expected_revision == params.expected_revision
    }

    pub(crate) fn valid(&self) -> bool {
        if !valid_discovery_target(Some(&self.provider_id), Some(&self.expected_revision)) {
            return false;
        }
        let auth = self.auth_methods.as_deref().unwrap_or_default();
        if self.state == "failed" {
            let (Some(failure), Some(reason)) = (&self.failure, self.reason.as_deref()) else {
                return false;
            };
            if !self.options.is_empty()
                || reason != failure.code()
                    && !(reason == "deadline_exceeded" && failure.code() == "command_failed")
            {
                return false;
            }
            // Only authentication refusal after initialize can retain a handshake.
            if failure.code() != "rpc_authentication" || self.protocol_version == 0 {
                return self.protocol_version == 0
                    && self.agent_name.is_none()
                    && self.agent_version.is_none()
                    && self.resume_method.is_none()
                    && self.capabilities.is_none()
                    && auth.is_empty();
            }
        } else if self.state != "ok"
            || self.failure.is_some()
            || !self.reason.as_deref().unwrap_or("").is_empty()
        {
            return false;
        }
        let Some(caps) = &self.capabilities else {
            return false;
        };
        let resume = if caps.resume {
            Some("session/resume")
        } else if caps.load {
            Some("session/load")
        } else {
            None
        };
        let text = |s: &str| official_text(s) && !super::candidate::sensitive(s);
        let mut methods = std::collections::HashSet::new();
        let mut ids = std::collections::HashSet::new();
        self.protocol_version == 1
            && (!caps.r#override || caps.system_prompt)
            && self.resume_method.as_deref() == resume
            && self.agent_name.as_deref().is_none_or(text)
            && self.agent_version.as_deref().is_none_or(text)
            && auth.len() <= 1024
            && auth.iter().all(|m| {
                methods.insert(&m.id) && text(&m.id) && text(&m.name) && text(&m.r#type)
            })
            && self.options.len() <= 1024
            && self.options.iter().all(|option| {
                match option.r#type.as_str() {
                    "select" => {}
                    "boolean" if matches!(option.values.as_slice(), [a, b]
                        if a.value == "true" && b.value == "false") => {}
                    "legacy" if matches!(option.id.as_str(), "model" | "mode")
                        && option.category.as_ref() == Some(&option.id) => {}
                    _ => return false,
                }
                let mut values = std::collections::HashSet::new();
                text(&option.id)
                    && ids.insert(&option.id)
                    && text(&option.name)
                    && option.category.as_deref().is_none_or(text)
                    && (1..=1024).contains(&option.values.len())
                    && option.values.iter().all(|item| {
                        text(&item.value) && text(&item.name) && values.insert(item.value.as_str())
                    })
                    && values.contains(option.current_value.as_str())
            })
    }
}

impl OfficialModelsDiscoverParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if !valid_discovery_target(
            self.provider_id.as_deref(),
            self.expected_revision.as_deref(),
        ) || self
            .installation_id
            .as_deref()
            .is_some_and(|id| self.provider_id.is_some() || !super::is_lower_hex(id, 64))
        {
            return Err(BridgeError::invalid("invalid official discovery target"));
        }
        validate_timeout(self.timeout_ms)
    }
}

inspection_object!(OfficialProgram {
    id: String,
    source: String,
    state: String,
} optional {
    version: String,
    app_version: String,
    executable: String,
});

impl OfficialProgram {
    fn valid(&self) -> bool {
        super::is_lower_hex(&self.id, 64)
            && matches!(
                self.source.as_str(),
                "path" | "npm" | "desktop" | "standalone" | "configured"
            )
            && self
                .version
                .as_deref()
                .is_none_or(|v| v.len() <= 64 && cli_version(v))
            && self.app_version.as_deref().is_none_or(|v| {
                v.len() <= 64
                    && matches!(v.split('.').count(), 3 | 4)
                    && v.split('.')
                        .all(|n| !n.is_empty() && n.bytes().all(|b| b.is_ascii_digit()))
            })
            && match (self.state.as_str(), self.executable.as_deref()) {
                ("verified", Some(path)) => {
                    self.version.is_some()
                        && std::path::Path::new(path).is_absolute()
                        && !path.chars().any(char::is_control)
                        && !path.split(['/', '\\']).any(|part| part == "..")
                }
                ("gui_only" | "unverified" | "unsafe", None) => true,
                _ => false,
            }
    }
}

inspection_object!(OfficialModel {
    id: String,
} optional {
    name: String,
    hidden: bool,
    efforts: Vec<String>,
    default_effort: String,
});

fn official_text(s: &str) -> bool {
    !s.is_empty()
        && s.len() <= 256
        && s.trim() == s
        && !s.contains(['\\', '{', '}'])
        && !s.starts_with('/')
        && !s.contains(":/")
        && !s.split('/').any(|part| part == "..")
        && !s.chars().any(|c| c.is_control() || format_character(c))
}

impl OfficialModel {
    fn valid(&self, product: OfficialModelsProduct) -> bool {
        let efforts = self.efforts.as_deref().unwrap_or_default();
        official_text(&self.id)
            && valid_model_id(&self.id)
            && self.name.as_deref().is_none_or(official_text)
            && self
                .default_effort
                .as_ref()
                .is_none_or(|d| efforts.contains(d))
            && match product {
                OfficialModelsProduct::Codex | OfficialModelsProduct::Claude => {
                    super::config::valid_official_levels(efforts)
                }
                OfficialModelsProduct::Antigravity => efforts.is_empty(),
            }
    }
}

inspection_object!(OfficialModelsDiscoverReport {
    product: OfficialModelsProduct,
    checked_at: String,
    programs: Vec<OfficialProgram>,
    models: Vec<OfficialModel>,
    state: String,
} optional {
    failure: super::Failure<true>,
    provider_id: String,
    expected_revision: String,
    installation_id: String,
    login: String,
} desktop {
    correlation_id: super::CoreId,
});

impl OfficialModelsDiscoverReport {
    pub(crate) fn valid(&self) -> bool {
        let login = self.login.as_deref();
        if self.failure.as_ref().is_some_and(|f| {
            matches!(self.state.as_str(), "ok" | "empty")
                || f.has_model_check()
                    && (self.product != OfficialModelsProduct::Codex || self.state != "failed")
        }) {
            return false;
        }
        if !valid_discovery_target(
            self.provider_id.as_deref(),
            self.expected_revision.as_deref(),
        ) || valid_timestamp(&self.checked_at).is_none()
            || self
                .installation_id
                .as_deref()
                .is_some_and(|id| !super::is_lower_hex(id, 64))
            || !matches!(
                login,
                None | Some("chatgpt" | "api_key" | "none" | "unknown")
            )
            || self.programs.len() > 32
            || self.models.len() > 1024
            || (self.state == "ok") == self.models.is_empty()
            || login.is_some() && (login == Some("none")) != (self.state == "signed_out")
        {
            return false;
        }
        let mut programs = std::collections::HashSet::new();
        let mut models = std::collections::HashSet::new();
        if !self
            .programs
            .iter()
            .all(|p| p.valid() && programs.insert(&p.id))
            || !self
                .models
                .iter()
                .all(|m| m.valid(self.product) && models.insert(&m.id))
        {
            return false;
        }
        let verified = self
            .programs
            .iter()
            .any(|p| p.state == "verified" && self.installation_id.as_ref() == Some(&p.id));
        match self.state.as_str() {
            "ok" | "empty" | "signed_out" => verified,
            "failed" => login.is_none() || verified,
            "missing" | "unverified" | "blocked" => login.is_none(),
            _ => false,
        }
    }

    pub(crate) fn matches(&self, params: &OfficialModelsDiscoverParams) -> bool {
        self.product == params.product
            && self.provider_id == params.provider_id
            && self.expected_revision == params.expected_revision
            && match &params.installation_id {
                Some(id) => self.installation_id.as_ref() == Some(id),
                None => self
                    .installation_id
                    .as_ref()
                    .is_none_or(|id| self.programs.first().is_some_and(|p| p.id == *id)),
            }
    }
}
