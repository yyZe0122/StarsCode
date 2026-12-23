use std::collections::BTreeMap;
use std::fmt;

use serde::{Deserialize, Deserializer, Serialize, de};

use super::{BridgeError, BridgeResult, CatalogBindings, ProfileId, deserialize_object, present};
use crate::wire::Fields as WireFields;

// Only omitted fields mean "keep". A present field must have its declared
// type, including empty strings used by Core to remove specific keys.
macro_rules! config_object {
    ($name:ident { $( $(#[$attr:meta])* $field:ident: $ty:ty, )* }
        optional { $( $opt:ident: $kind:ty => $key:literal, )* }) => {
        wire_object!(pub struct $name {
            $( $(#[$attr])* $field: $ty, )*
            $( #[serde(rename = $key, default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
               $opt: Option<$kind>, )*
        });
    };
}

// Tauri returns deserialization failures to the caller. Neither that error
// nor Debug should quote any part of a rejected settings request.
macro_rules! config_request {
    ($name:ident { $( $(#[$attr:meta])* $field:ident: $ty:ty, )* }) => {
        #[derive(Clone, Serialize)]
        pub struct $name {
            $( $(#[$attr])* pub $field: $ty, )*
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
                struct Args { $( $(#[$attr])* $field: $ty, )* }
                let Args { $($field),* } = deserialize_object(deserializer)
                    .map_err(|_| <D::Error as de::Error>::custom("invalid configuration parameters"))?;
                Ok(Self { $($field),* })
            }
        }
    };
}

config_request!(ConfigGetParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    provider_id: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    model_key: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    include_budget: Option<bool>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    include_candidates: Option<bool>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    prefixed_key: Option<bool>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    roles: Option<bool>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    mcp: Option<bool>,
});

config_request!(McpProbeParams {
    server_id: String,
    expected_revision: String,
    workspace: String,
});

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum McpTransport {
        Stdio => "stdio",
        Remote => "remote",
        Http => "http",
        Sse => "sse",
    }
);

config_request!(PermissionFields {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    deny: Option<Vec<String>>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    ask: Option<Vec<String>>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    allow: Option<Vec<String>>,
});

config_object!(McpServerFields {} optional {
    enabled: bool => "enabled",
    transport: McpTransport => "type",
    command: String => "command",
    args: Vec<String> => "args",
    env: BTreeMap<String, CredentialRef> => "env",
    url: String => "url",
    headers: BTreeMap<String, CredentialRef> => "headers",
    allow_tools: Vec<String> => "allow_tools",
    deny_tools: Vec<String> => "deny_tools",
});

wire_object!(pub struct McpFields {
    enabled: bool,
});

config_request!(ConfigInitParams {
    expected_revision: String,
    provider: NewProvider,
    main: String,
});

wire_object!(
    pub struct NewProvider {
        id: String,
        fields: ProviderFields,
    }
);

config_request!(ConfigApplyParams {
    expected_revision: String,
    ops: Vec<ConfigOperation>,
});

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(tag = "field", deny_unknown_fields)]
pub enum CredentialTarget {
    #[serde(rename = "apiKey")]
    ApiKey { provider_id: String },
    #[serde(rename = "headers")]
    Headers { provider_id: String, header: String },
}

config_request!(CredentialSetParams {
    expected_revision: String,
    #[serde(deserialize_with = "deserialize_object")]
    target: CredentialTarget,
    key: String,
    value: String,
});

config_request!(CredentialDeleteParams {
    expected_revision: String,
    #[serde(deserialize_with = "deserialize_object")]
    target: CredentialTarget,
    key: String,
});

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum ConfigSlot {
        Main => "main",
        Subagent => "subagent",
        Compact => "compact",
        Web => "web",
        Image => "image",
    }
);

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(tag = "op", rename_all = "snake_case", try_from = "WireFields")]
pub enum ConfigOperation {
    SetPermissions {
        fields: PermissionFields,
    },
    SetMcp {
        fields: McpFields,
    },
    PutMcpServer {
        server_id: String,
        fields: McpServerFields,
    },
    DeleteMcpServer {
        server_id: String,
    },
    AddRole {
        role: ProfileId,
    },
    PutProvider {
        provider_id: String,
        fields: ProviderFields,
    },
    DeleteProvider {
        provider_id: String,
    },
    PutModel {
        provider_id: String,
        model_key: String,
        fields: ModelFields,
    },
    DeleteModel {
        provider_id: String,
        model_key: String,
    },
    SetBinding {
        slot: ConfigSlot,
        #[serde(rename = "ref")]
        reference: String,
    },
}

// Select the exact object shape before decoding fields. In particular, a
// decimal temperature must reach the f64 decoder without untyped buffering.
impl TryFrom<WireFields> for ConfigOperation {
    type Error = BridgeError;

    fn try_from(mut args: WireFields) -> BridgeResult<Self> {
        let op = match args.take::<String>("op")?.as_str() {
            "set_permissions" => Self::SetPermissions {
                fields: args.take("fields")?,
            },
            "set_mcp" => Self::SetMcp {
                fields: args.take("fields")?,
            },
            "put_mcp_server" => Self::PutMcpServer {
                server_id: args.take("server_id")?,
                fields: args.take("fields")?,
            },
            "delete_mcp_server" => Self::DeleteMcpServer {
                server_id: args.take("server_id")?,
            },
            "add_role" => Self::AddRole {
                role: args.take("role")?,
            },
            "put_provider" => Self::PutProvider {
                provider_id: args.take("provider_id")?,
                fields: args.take("fields")?,
            },
            "delete_provider" => Self::DeleteProvider {
                provider_id: args.take("provider_id")?,
            },
            "put_model" => Self::PutModel {
                provider_id: args.take("provider_id")?,
                model_key: args.take("model_key")?,
                fields: args.take("fields")?,
            },
            "delete_model" => Self::DeleteModel {
                provider_id: args.take("provider_id")?,
                model_key: args.take("model_key")?,
            },
            "set_binding" => Self::SetBinding {
                slot: args.take("slot")?,
                reference: args.take("ref")?,
            },
            _ => return Err(BridgeError::invalid("unknown configuration operation")),
        };
        args.finish()?;
        Ok(op)
    }
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum OfficialDriver {
        Codex => "codex",
        Claude => "claude",
        Acp => "acp",
        Antigravity => "antigravity",
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum AuthMode {
        Local => "local",
        Isolated => "isolated",
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum PermissionMode {
        Full => "full",
        Approval => "approval",
    }
);

config_object!(ProviderFields {} optional {
    display_name: String => "display_name",
    enabled: bool => "enabled",
    usage_access: bool => "usage_access",
    driver: OfficialDriver => "driver",
    auth_mode: AuthMode => "auth_mode",
    permission_mode: PermissionMode => "permission_mode",
    model_ids: Vec<String> => "model_ids",
    model_efforts: BTreeMap<String, String> => "model_efforts",
    supported_efforts: BTreeMap<String, Vec<String>> => "supported_efforts",
    executable: String => "executable",
    acp_profile: String => "acp_profile",
    acp_args: Vec<String> => "acp_args",
    acp_mode: String => "acp_mode",
    env: ProviderLocale => "env",
    provider_type: String => "type",
    protocol: String => "protocol",
    options: OptionsFields => "options",
    models: BTreeMap<String, ModelFields> => "models",
});

config_object!(ProviderLocale {} optional {
    lang: String => "LANG",
    lc_all: String => "LC_ALL",
});

config_object!(OptionsFields {} optional {
    base_url: String => "baseURL",
    completion_path: String => "completionPath",
    response_format: String => "responseFormat",
    anthropic_version: String => "anthropicVersion",
    api_key: CredentialRef => "apiKey",
    headers: BTreeMap<String, CredentialRef> => "headers",
});

config_object!(ModelFields {} optional {
    name: String => "name",
    id: String => "id",
    response_format: String => "responseFormat",
    temperature: f64 => "temperature",
    max_tokens: i64 => "maxTokens",
    context_window: i64 => "contextWindow",
    limit: ModelLimit => "limit",
    reasoning_effort: String => "reasoningEffort",
    native_compaction: bool => "nativeCompaction",
    image_input: bool => "imageInput",
    image_output: bool => "imageOutput",
    video_input: bool => "videoInput",
});

config_object!(ModelLimit {} optional {
    context: i64 => "context",
    output: i64 => "output",
});

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(try_from = "String")]
pub struct CredentialRef(String);

fn env_key(key: &str) -> bool {
    let mut bytes = key.bytes();
    bytes
        .next()
        .is_some_and(|b| b.is_ascii_alphabetic() || b == b'_')
        && bytes.all(|b| b.is_ascii_alphanumeric() || b == b'_')
}

impl TryFrom<String> for CredentialRef {
    type Error = BridgeError;

    fn try_from(value: String) -> BridgeResult<Self> {
        if value.is_empty()
            || value
                .strip_prefix("{env:")
                .and_then(|s| s.strip_suffix('}'))
                .is_some_and(env_key)
        {
            return Ok(Self(value));
        }
        Err(BridgeError::invalid(
            "expected an environment reference or empty string",
        ))
    }
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum ConfigState {
        Missing => "missing",
        Editable => "editable",
        Invalid => "invalid",
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum ConfigFile {
        Base => "agent.json",
        Local => "agent.local.json",
    }
);

config_object!(ModelBudget {
    context_window: super::Sequence,
    max_tokens: super::Sequence,
    context_source: String,
    output_source: String,
    catalog_matched: bool,
} optional {
    clipped_by: String => "clipped_by",
});

impl ModelBudget {
    pub(super) fn valid(&self) -> bool {
        let context = match self.context_source.as_str() {
            "explicit" | "limit" => true,
            "catalog" => self.catalog_matched,
            "fallback" => !self.catalog_matched,
            _ => false,
        };
        let clip = self.clipped_by.as_deref();
        let output = match self.output_source.as_str() {
            "explicit" | "limit" => clip.is_none(),
            "catalog" => self.catalog_matched && matches!(clip, None | Some("window")),
            "fallback" => matches!(clip, None | Some("window")),
            _ => false,
        };
        context && output && self.max_tokens > super::Sequence::ZERO && self.max_tokens < self.context_window
    }
}

config_object!(ModelLimitCandidate {
    basis: String,
    model_id: String,
    context_window: super::Sequence,
    max_tokens: super::Sequence,
} optional {
    provider_id: String => "provider_id",
    canonical_id: String => "canonical_id",
});

fn public_catalog_id(id: &str, provider: bool) -> bool {
    let first = if provider { id } else { id.strip_prefix(['@', '~']).unwrap_or(id) };
    if id.len() > if provider { 64 } else { 128 }
        || !first.as_bytes().first().is_some_and(u8::is_ascii_alphanumeric)
        || id.contains("//")
        || !id.bytes().all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b"._-".contains(&b)
            || !provider && (b.is_ascii_uppercase() || b"~:@/".contains(&b)))
    {
        return false;
    }
    let lower = id.to_ascii_lowercase();
    !["sk-", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "xoxb-", "xoxa-", "xoxp-",
        "xoxr-", "xoxs-", "sk_live_", "rk_live_", "authorization:", "cookie:", "apikey:",
        "api-key:", "api_key:", "accesstoken:", "access-token:", "access_token:", "bearer:"]
        .iter().any(|prefix| lower.match_indices(prefix).any(|(i, _)| {
            i == 0 || !(lower.as_bytes()[i - 1].is_ascii_alphanumeric() || lower.as_bytes()[i - 1] == b'_')
        }))
}

impl ModelLimitCandidate {
    fn valid(&self, budget: &ModelBudget) -> bool {
        let shape = match self.basis.as_str() {
            "endpoint" | "alias" => self.provider_id.as_ref().is_some_and(|p| public_catalog_id(p, true))
                && (self.basis == "endpoint" || self.canonical_id.is_some())
                && self.canonical_id.as_ref().is_none_or(|id| public_catalog_id(id, false)),
            "exact" | "segment" | "date" | "folded" | "substring" | "keyword" =>
                self.provider_id.is_none() && self.canonical_id.is_none()
                    && !(self.basis == "keyword" && budget.catalog_matched),
            _ => false,
        };
        shape && public_catalog_id(&self.model_id, false)
            && self.max_tokens > super::Sequence::ZERO && self.max_tokens < self.context_window
            && (self.context_window == budget.context_window
                || !budget.catalog_matched && budget.context_source == "fallback")
            && (self.max_tokens == budget.max_tokens
                || !budget.catalog_matched && budget.output_source == "fallback")
            && (matches!(budget.output_source.as_str(), "explicit" | "limit")
                || self.max_tokens.get() <= (self.context_window.get() / 2).max(1))
    }
}

config_object!(ConfigView {
    state: ConfigState,
    main: String,
    // Core explicitly emits null even before initialization or first load.
    #[serde(deserialize_with = "Option::deserialize")]
    active_file: Option<ConfigFile>,
    saved_revision: String,
    #[serde(deserialize_with = "Option::deserialize")]
    runtime_revision: Option<String>,
    restart_required: bool,
} optional {
    models: CatalogBindings => "models",
    roles: Vec<ProfileId> => "roles",
    permission_rules: super::PermissionRuleSummary => "permission_rules",
    mcp: McpView => "mcp",
    mcp_probe: McpProbeReport => "mcp_probe",
    provider: ProviderView => "provider",
    model: ModelFields => "model",
    budget: ModelBudget => "budget",
    candidates: Vec<ModelLimitCandidate> => "candidates",
    diagnostic: ConfigDiagnostic => "diagnostic",
    failure: super::Failure => "failure",
});

wire_object!(pub struct McpView {
    enabled: bool,
    servers: BTreeMap<String, McpServerView>,
});

config_object!(McpServerView {
    enabled: bool,
    #[serde(rename = "type")]
    transport: String,
    args_set: bool,
    url_redacted: bool,
} optional {
    command: String => "command",
    env: BTreeMap<String, CredentialView> => "env",
    url: String => "url",
    headers: BTreeMap<String, CredentialView> => "headers",
    allow_tools: Vec<String> => "allow_tools",
    deny_tools: Vec<String> => "deny_tools",
});

wire_object!(pub struct McpProbeTool {
    name: String,
    allowed: bool,
});

wire_object!(pub struct McpProbeReport {
    server_id: String,
    workspace: String,
    status: String,
    tools: Vec<McpProbeTool>,
});

config_object!(ProviderView {
    id: String,
} optional {
    display_name: String => "display_name",
    enabled: bool => "enabled",
    usage_access: bool => "usage_access",
    driver: OfficialDriver => "driver",
    auth_mode: AuthMode => "auth_mode",
    permission_mode: PermissionMode => "permission_mode",
    model_ids: Vec<String> => "model_ids",
    model_efforts: BTreeMap<String, String> => "model_efforts",
    supported_efforts: BTreeMap<String, Vec<String>> => "supported_efforts",
    executable: String => "executable",
    acp_profile: String => "acp_profile",
    acp_args: Vec<String> => "acp_args",
    acp_mode: String => "acp_mode",
    env: ProviderLocale => "env",
    provider_type: String => "type",
    protocol: String => "protocol",
    options: OptionsView => "options",
});

config_object!(OptionsView {
    #[serde(rename = "baseURL")]
    base_url: String,
    url_redacted: bool,
    #[serde(rename = "apiKey")]
    api_key: CredentialView,
} optional {
    completion_path: String => "completionPath",
    response_format: String => "responseFormat",
    anthropic_version: String => "anthropicVersion",
    headers: BTreeMap<String, CredentialView> => "headers",
});

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum CredentialSource {
        None => "none",
        Env => "env",
        File => "file",
        Literal => "literal",
    }
);

config_object!(CredentialView {
    source: CredentialSource,
    local_set: bool,
    process_override: bool,
} optional {
    key: String => "key",
});

config_object!(ConfigDiagnostic {
    file: String,
    code: String,
} optional {
    offset: i64 => "offset",
});

wire_object!(
    pub struct ConfigWriteReceipt {
        saved_revision: String,
        restart_required: bool,
    }
);

// Error frames have no method. Include shared Core failures that can also
// serve as a management write receipt.
pub(crate) fn config_receipt_error(code: &str) -> bool {
    matches!(
        code,
        "config_conflict"
            | "config_exists"
            | "config_invalid"
            | "config_in_use"
            | "config_io_error"
            | "config_unsafe"
            | "credential_invalid"
            | "credential_in_use"
            | "core_closing"
            | "unsupported_command"
            | "instance_changed"
            | "protocol_error"
            | "invalid_result"
            | "receipt_too_large"
            | "request_id_conflict"
            | "idempotency_full"
            | "command_failed"
    )
}

impl ConfigGetParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self
            .roles
            .is_some_and(|roles| !roles || self.provider_id.is_some())
            || self.mcp.is_some_and(|mcp| !mcp || self.provider_id.is_some() || self.roles.is_some())
            || self.provider_id.as_deref() == Some("")
            || self.include_budget.is_some() && self.model_key.is_none()
            || self.include_candidates.is_some() && self.include_budget != Some(true)
            || self.prefixed_key.is_some_and(|prefixed| {
                !prefixed || self.include_budget != Some(true)
                    || !self.provider_id.as_deref().is_some_and(provider_id)
                    || !self.model_key.as_deref().is_some_and(selection)
            })
            || self
                .model_key
                .as_ref()
                .is_some_and(|key| key.is_empty() || self.provider_id.is_none())
        {
            return Err(BridgeError::invalid("invalid configuration selection"));
        }
        Ok(())
    }
}

fn selection(value: &str) -> bool {
    !value.is_empty() && value.trim() == value
}

fn provider_id(id: &str) -> bool {
    selection(id) && !id.contains(['/', '\0', '\r', '\n'])
}

fn model_provider(reference: &str) -> Option<&str> {
    let (id, model) = reference.split_once('/')?;
    (provider_id(id) && selection(model)).then_some(id)
}

impl ConfigInitParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.expected_revision.is_empty()
            || model_provider(&self.main) != Some(self.provider.id.as_str())
            || !self.provider.fields.valid(false)
        {
            return Err(BridgeError::invalid("invalid configuration initialization"));
        }
        Ok(())
    }
}

impl ConfigApplyParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.expected_revision.is_empty()
            || self.ops.is_empty()
            || !self.ops.iter().all(|op| op.valid(self.ops.len() == 1))
        {
            return Err(BridgeError::invalid("invalid configuration edit"));
        }
        Ok(())
    }
}

impl CredentialTarget {
    fn validate(&self, revision: &str, key: &str) -> BridgeResult<()> {
        let valid = match self {
            Self::ApiKey { provider_id: id } => provider_id(id),
            Self::Headers {
                provider_id: id,
                header,
            } => provider_id(id) && header_name(header),
        };
        if revision.is_empty() || !env_key(key) || !valid {
            return Err(BridgeError::invalid("invalid credential target"));
        }
        Ok(())
    }
}

impl CredentialSetParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        self.target.validate(&self.expected_revision, &self.key)?;
        if !selection(&self.value) || self.value.contains(['\0', '\r', '\n']) {
            return Err(BridgeError::invalid("invalid credential value"));
        }
        Ok(())
    }
}

impl CredentialDeleteParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        self.target.validate(&self.expected_revision, &self.key)
    }
}

fn custom_role(role: &ProfileId) -> bool {
    let name = role.as_str();
    !matches!(name, "general" | "explore" | "web")
        && !["{env:", "{file:"].into_iter().any(|prefix| {
            name.match_indices(prefix).any(|(start, _)| {
                name[start + prefix.len()..]
                    .find('}')
                    .is_some_and(|end| end > 0)
            })
        })
}

impl ConfigOperation {
    fn valid(&self, standalone: bool) -> bool {
        match self {
            Self::SetPermissions { fields } => {
                (fields.deny.is_some() || fields.ask.is_some() || fields.allow.is_some())
                    && fields
                        .deny
                        .iter()
                        .chain(&fields.ask)
                        .chain(&fields.allow)
                        .flatten()
                        .all(|s| !s.trim().is_empty() && !s.chars().any(char::is_control))
            }
            Self::SetMcp { .. } => true,
            Self::PutMcpServer { server_id, fields } => mcp_id(server_id) && fields.valid(),
            Self::DeleteMcpServer { server_id } => mcp_id(server_id),
            Self::AddRole { role } => standalone && custom_role(role),
            Self::PutProvider {
                provider_id: id,
                fields,
            } => provider_id(id) && fields.valid(true),
            Self::DeleteProvider { provider_id: id } => provider_id(id),
            Self::PutModel {
                provider_id: id,
                model_key,
                fields,
            } => provider_id(id) && selection(model_key) && fields.valid(),
            Self::DeleteModel {
                provider_id: id,
                model_key,
            } => provider_id(id) && selection(model_key),
            Self::SetBinding { slot, reference } => {
                (*slot != ConfigSlot::Main && reference.is_empty())
                    || model_provider(reference).is_some()
            }
        }
    }
}

fn mcp_id(id: &str) -> bool {
    !id.is_empty() && id.bytes().all(|b| b.is_ascii_alphanumeric() || b"_-".contains(&b))
}

impl McpServerFields {
    fn valid(&self) -> bool {
        self.url.as_deref().is_none_or(public_url)
            && self.env.as_ref().is_none_or(|vars| vars.keys().all(|k| env_key(k)))
            && self.headers.as_ref().is_none_or(|headers| headers.keys().all(|k| header_name(k)))
            && self.command.as_ref().is_none_or(|s| !s.trim().is_empty() && !s.contains('\0'))
            && self.args.iter().flatten().all(|s| !s.contains('\0'))
            && self.allow_tools.iter().chain(&self.deny_tools).flatten().all(|p| !p.trim().is_empty())
    }
}

impl McpServerView {
    fn valid(&self, global: bool) -> bool {
        let transport = match self.transport.as_str() {
            "stdio" => self.url.is_none() && !self.url_redacted && self.headers.is_none(),
            "remote" | "http" | "sse" => self.command.is_none() && !self.args_set && self.env.is_none(),
            "" => !global,
            _ => false,
        };
        transport && self.url.as_deref().is_none_or(public_url)
            && self.env.iter().flatten().all(|(k, v)| env_key(k) && v.valid())
            && self.headers.iter().flatten().all(|(k, v)| header_name(k) && v.valid())
    }
}

impl McpProbeParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if !mcp_id(&self.server_id) || !super::is_lower_hex(&self.expected_revision, 64) {
            return Err(BridgeError::invalid("invalid MCP selection"));
        }
        super::workspace_diff::validate_workspace(&self.workspace)
    }

    pub(crate) fn matches(&self, view: &ConfigView) -> bool {
        self.expected_revision == view.saved_revision && view.mcp_probe.as_ref().is_some_and(|r| {
            self.server_id == r.server_id && self.workspace == r.workspace
        })
    }
}

impl McpProbeReport {
    fn valid(&self) -> bool {
        let mut names = std::collections::HashSet::new();
        mcp_id(&self.server_id)
            && super::workspace_diff::validate_workspace(&self.workspace).is_ok()
            && match self.status.as_str() {
                "ok" => self.tools.iter().all(|t| !t.name.is_empty()
                    && !t.name.contains(['@', '?', '#']) && !t.name.contains("://")
                    && !t.name.chars().any(|c| c.is_control() || c.is_whitespace())
                    && names.insert(&t.name)),
                "disabled" | "credential_unavailable" | "failed" | "invalid_response" => self.tools.is_empty(),
                _ => false,
            }
    }
}

fn header_name(name: &str) -> bool {
    !name.is_empty()
        && name
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b"!#$%&'*+.^_`|~-".contains(&b))
}

// Never send or display a URL containing userinfo, a query value, a
// fragment or a file reference. Core owns URL parsing and final validation.
fn public_url(raw: &str) -> bool {
    let path = raw.strip_suffix('#').unwrap_or(raw);
    let path = path.strip_suffix('?').unwrap_or(path);
    if path.contains(['?', '#']) || path.contains("{file:") {
        return false;
    }
    let path = match path.split_once(':') {
        Some((prefix, rest)) if !prefix.contains('/') => {
            if !rest.is_empty() && !rest.starts_with('/') {
                return false;
            }
            rest
        }
        _ => path,
    };
    path.strip_prefix("//")
        .is_none_or(|rest| !rest.split('/').next().unwrap().contains('@'))
}

fn no_file(fields: &[&Option<String>]) -> bool {
    fields
        .iter()
        .all(|s| s.as_ref().is_none_or(|s| !s.contains("{file:")))
}

fn valid_raw_id(id: &str) -> bool {
    selection(id)
        && !id.chars().any(char::is_control)
        && !id.contains(['\\', '{', '}'])
        && !id.contains(":/")
        && !id.starts_with('/')
        && !id.split('/').any(|part| part == "..")
}

pub(super) fn valid_levels(driver: &str, levels: &[String]) -> bool {
    if matches!(driver, "codex" | "claude") {
        return valid_official_levels(levels);
    }
    let mut seen = std::collections::HashSet::new();
    matches!(driver, "native" | "acp")
        && levels
            .iter()
            .all(|value| seen.insert(value) && super::valid_turn_effort(driver, value))
}

pub(super) fn valid_official_levels(levels: &[String]) -> bool {
    let mut seen = std::collections::HashSet::new();
    levels.len() <= 32
        && levels
            .iter()
            .all(|value| seen.insert(value) && super::candidate::effort_token(value))
}

fn valid_supported_efforts(
    driver: Option<OfficialDriver>,
    ids: Option<&[String]>,
    levels: Option<&BTreeMap<String, Vec<String>>>,
    patch: bool,
    official: bool,
) -> bool {
    let Some(levels) = levels else { return true };
    // Sparse edits may omit the saved driver. Local commands have already
    // been resolved to Acp, while HTTP cannot set official model fields.
    if official && driver.is_none() {
        return patch
            && levels.iter().all(|(id, list)| {
                valid_raw_id(id)
                    && ids.is_none_or(|ids| ids.contains(id))
                    && valid_official_levels(list)
            });
    }
    let name = match driver {
        None => "native",
        Some(OfficialDriver::Codex) => "codex",
        Some(OfficialDriver::Claude) => "claude",
        Some(OfficialDriver::Acp) => "acp",
        _ => return false,
    };
    levels.iter().all(|(id, values)| {
        valid_raw_id(id)
            && (driver.is_none()
                || ids.map_or(patch || name == "acp" && id == "@default", |ids| {
                    ids.contains(id)
                }))
            && valid_levels(name, values)
    })
}

fn valid_official_models(
    driver: Option<OfficialDriver>,
    ids: Option<&[String]>,
    efforts: Option<&BTreeMap<String, String>>,
    levels: Option<&BTreeMap<String, Vec<String>>>,
    patch: bool,
) -> bool {
    if !patch && driver.is_none() && (ids.is_some() || efforts.is_some()) {
        return false;
    }
    let mut seen = std::collections::HashSet::new();
    if let Some(ids) = ids {
        if ids.len() > 128 || !ids.iter().all(|id| valid_raw_id(id) && seen.insert(id)) {
            return false;
        }
    }
    let Some(efforts) = efforts else {
        return true;
    };
    let acp = driver == Some(OfficialDriver::Acp);
    driver != Some(OfficialDriver::Antigravity)
        && efforts.len() <= 128
        && efforts.iter().all(|(id, effort)| {
            let inherited = ids.is_none() && (patch && valid_raw_id(id) || acp && id == "@default");
            if !seen.contains(id) && !inherited {
                return false;
            }
            match driver {
                Some(OfficialDriver::Acp) => {
                    super::valid_turn_effort("acp", effort)
                        && levels.map_or(patch, |map| {
                            map.get(id).is_some_and(|list| list.contains(effort))
                        })
                }
                Some(OfficialDriver::Codex | OfficialDriver::Claude) | None => {
                    super::candidate::effort_token(effort)
                }
                _ => false,
            }
        })
}

fn valid_local_command(
    program: Option<&str>,
    args: Option<&[String]>,
    mode: Option<&str>,
    patch: bool,
) -> bool {
    program.map_or(patch, |path| {
        std::path::Path::new(path).is_absolute()
            && !path.contains('\0')
            && !path.split(std::path::is_separator).any(|s| s == "..")
    }) && args.is_none_or(|args| args.iter().all(|arg| !arg.contains('\0')))
        && mode.is_none_or(|mode| {
            patch && mode.is_empty() || selection(mode) && !mode.chars().any(char::is_control)
        })
}

impl ProviderFields {
    pub(crate) fn uses_local_command(&self) -> bool {
        self.acp_profile.as_deref() == Some("local-command")
            || self.acp_args.is_some()
            || self.acp_mode.is_some()
            || self.driver == Some(OfficialDriver::Acp)
                && self.acp_profile.is_none()
                && (self.supported_efforts.is_some() || self.model_efforts.is_some())
    }

    pub(crate) fn requires_discovery(&self, local_allowed: bool) -> bool {
        self.model_efforts.is_some()
            && !self.uses_local_command()
            && (self.driver.is_some() || !local_allowed)
    }

    pub(crate) fn uses_official_auth(&self) -> bool {
        self.auth_mode.is_some()
            || self.permission_mode.is_some()
            || self.model_ids.is_some()
            || self.model_efforts.is_some()
            || self.driver == Some(OfficialDriver::Antigravity)
    }

    fn valid(&self, patch: bool) -> bool {
        let local = self.uses_local_command();
        if local
            && (self.driver.map_or(!patch, |d| d != OfficialDriver::Acp)
                || self
                    .acp_profile
                    .as_deref()
                    .map_or(!patch, |s| s != "local-command")
                || self
                    .auth_mode
                    .map_or(!patch, |mode| mode != AuthMode::Local)
                || self.permission_mode.is_some()
                || !valid_local_command(
                    self.executable.as_deref(),
                    self.acp_args.as_deref(),
                    self.acp_mode.as_deref(),
                    patch,
                ))
        {
            return false;
        }
        let driver = if local {
            Some(OfficialDriver::Acp)
        } else {
            self.driver
        };
        let ids = self.model_ids.as_deref();
        if !local {
            match self.acp_profile.as_deref() {
                None => {}
                Some("") if patch => {}
                Some("kimi-code")
                    if driver.map_or(patch, |d| d == OfficialDriver::Acp)
                        && self.supported_efforts.is_none()
                        && self.model_efforts.is_none() => {}
                _ => return false,
            }
        }
        let official = local
            || self.driver.is_some()
            || self.uses_official_auth()
            || self.executable.is_some()
            || self.acp_profile.is_some()
            || self.env.is_some();
        let http = self.provider_type.is_some()
            || self.protocol.is_some()
            || self.options.is_some()
            || self.models.is_some();
        !(official && http)
            && (patch || self.permission_mode.is_none() || self.driver.is_some())
            && valid_supported_efforts(
                driver,
                ids,
                self.supported_efforts.as_ref(),
                patch,
                official,
            )
            && valid_official_models(
                driver,
                ids,
                self.model_efforts.as_ref(),
                self.supported_efforts.as_ref(),
                patch,
            )
            && (self.driver != Some(OfficialDriver::Antigravity)
                || self.auth_mode != Some(AuthMode::Isolated)
                    && self.acp_profile.as_deref().is_none_or(str::is_empty))
            && no_file(&[
                &self.executable,
                &self.acp_profile,
                &self.provider_type,
                &self.protocol,
            ])
            && self.env.as_ref().is_none_or(ProviderLocale::valid)
            && self.options.as_ref().is_none_or(OptionsFields::valid)
            && self.models.as_ref().is_none_or(|models| {
                models
                    .iter()
                    .all(|(key, model)| selection(key) && model.valid())
            })
    }
}

impl ProviderLocale {
    fn valid(&self) -> bool {
        let locale = |value: &str, reference: &str| {
            value == reference
                || !value.contains('\0') && !value.contains("{file:") && !value.contains("{env:")
        };
        self.lang.as_ref().is_none_or(|s| locale(s, "{env:LANG}"))
            && self
                .lc_all
                .as_ref()
                .is_none_or(|s| locale(s, "{env:LC_ALL}"))
    }
}

impl OptionsFields {
    fn valid(&self) -> bool {
        self.base_url.as_deref().is_none_or(public_url)
            && self.completion_path.as_deref().is_none_or(public_url)
            && no_file(&[&self.response_format, &self.anthropic_version])
            && self.headers.as_ref().is_none_or(|headers| {
                let mut seen = std::collections::HashSet::new();
                headers.iter().all(|(name, value)| {
                    header_name(name)
                        && (value.0.is_empty() || seen.insert(name.to_ascii_lowercase()))
                })
            })
    }
}

impl ModelFields {
    fn valid(&self) -> bool {
        no_file(&[
            &self.name,
            &self.id,
            &self.response_format,
            &self.reasoning_effort,
        ]) && self.temperature.is_none_or(f64::is_finite)
    }
}

impl ConfigView {
    pub(crate) fn matches(&self, params: &ConfigGetParams) -> bool {
        // A missing provider or model is a valid result. Model.id is a wire
        // override, not the selected catalog key.
        self.provider
            .as_ref()
            .is_none_or(|p| params.provider_id.as_ref() == Some(&p.id))
            && (self.model.is_none() || params.model_key.is_some())
            && (self.budget.is_none() || params.include_budget == Some(true))
            && self.candidates.as_ref().is_none_or(|rows| {
                let wire = self.model.as_ref().and_then(|m| m.id.as_deref())
                    .map(str::trim).filter(|s| !s.is_empty()).or(params.model_key.as_deref());
                params.include_candidates == Some(true) && rows.iter().all(|row| {
                    row.provider_id.is_none() || Some(row.model_id.as_str()) == wire
                })
            })
            && self.mcp_probe.is_none()
            && self.mcp.is_some() == (params.mcp == Some(true) && self.state == ConfigState::Editable)
            && self.roles.is_some()
                == (params.roles == Some(true) && self.state == ConfigState::Editable)
    }

    pub(crate) fn validate(&self) -> BridgeResult<()> {
        let state_valid = match self.state {
            ConfigState::Missing => {
                self.active_file.is_none()
                    && self.main.is_empty()
                    && self.models.is_none()
                    && self.provider.is_none()
                    && self.diagnostic.is_none()
            }
            ConfigState::Editable => {
                self.active_file.is_some()
                    && model_provider(&self.main).is_some()
                    && self.diagnostic.is_none()
            }
            ConfigState::Invalid => self
                .active_file
                .zip(self.diagnostic.as_ref())
                .is_some_and(|(file, diagnostic)| diagnostic.valid(file)),
        };
        if !state_valid
            || self.candidates.as_ref().is_some_and(|rows| {
                let Some(budget) = &self.budget else { return true };
                let mut seen = std::collections::BTreeSet::new();
                rows.is_empty() || rows.len() > 8 || budget.catalog_matched && rows.len() != 1
                    || rows.iter().any(|row| !row.valid(budget)
                        || !seen.insert((&row.provider_id, &row.model_id)))
            })
            || self.budget.as_ref().is_some_and(|b| {
                !b.valid() || self.state != ConfigState::Editable || self.model.is_none()
                    || self.failure.is_some() || self.restart_required
                    || !self.provider.as_ref().is_some_and(|p| p.driver.is_none() && p.enabled == Some(true))
            })
            || self
                .permission_rules
                .as_ref()
                .is_some_and(|rules| self.state != ConfigState::Editable || !rules.valid())
            || (self.mcp.is_some() || self.mcp_probe.is_some())
                && (self.state != ConfigState::Editable || self.provider.is_some() || self.model.is_some()
                    || self.roles.is_some() || self.failure.is_some())
            || self.mcp.as_ref().is_some_and(|m| self.mcp_probe.is_some()
                || !m.servers.iter().all(|(id, server)| mcp_id(id) && server.valid(m.enabled)))
            || self.mcp_probe.as_ref().is_some_and(|p| !p.valid())
            || self.failure.as_ref().is_some_and(|f| match &self.diagnostic {
                Some(d) => !f.config_matches(&d.file, &d.code, d.offset),
                None => self.state != ConfigState::Editable
                    || !self.active_file.is_some_and(|file| f.credential_missing(file.name())),
            })
            || self.saved_revision.is_empty()
            || self.roles.as_ref().is_some_and(|roles| {
                self.state != ConfigState::Editable
                    || self.provider.is_some()
                    || self.model.is_some()
                    || !roles.iter().all(custom_role)
                    || !roles
                        .windows(2)
                        .all(|pair| pair[0].as_str() < pair[1].as_str())
            })
            || self.runtime_revision.as_deref() == Some("")
            || self.restart_required
                != self
                    .runtime_revision
                    .as_ref()
                    .is_some_and(|r| r != &self.saved_revision)
            || self.provider.as_ref().is_some_and(|p| !p.valid())
            || self.model.is_some() && !self.provider.as_ref().is_some_and(|p| p.options.is_some())
        {
            return Err(BridgeError::protocol("invalid configuration view"));
        }
        Ok(())
    }
}

impl ConfigFile {
    fn name(self) -> &'static str {
        match self {
            Self::Base => "agent.json",
            Self::Local => "agent.local.json",
        }
    }
}

impl ConfigDiagnostic {
    fn valid(&self, active: ConfigFile) -> bool {
        if self.code == "invalid_env" {
            return self.file == "env";
        }
        self.file == active.name()
            && matches!(
                self.code.as_str(),
                "invalid_fields" | "invalid_json" | "duplicate_key"
            )
            && self.offset.is_none_or(|n| n > 0)
    }
}

impl ProviderView {
    pub(crate) fn local_command(&self) -> bool {
        self.acp_profile.as_deref() == Some("local-command")
    }

    fn valid(&self) -> bool {
        if self.local_command() {
            if self.driver != Some(OfficialDriver::Acp)
                || self.auth_mode != Some(AuthMode::Local)
                || self.id.len() > 64
                || self.id.contains('.')
                || !crate::wire::token(&self.id)
                || self.permission_mode.is_some()
                || !valid_local_command(
                    self.executable.as_deref(),
                    self.acp_args.as_deref(),
                    self.acp_mode.as_deref(),
                    false,
                )
            {
                return false;
            }
        } else if self.acp_args.is_some()
            || self.acp_mode.is_some()
            || self.driver == Some(OfficialDriver::Acp)
                && (self.model_efforts.is_some() || self.supported_efforts.is_some())
        {
            return false;
        }
        if !valid_supported_efforts(
            self.driver,
            self.model_ids.as_deref(),
            self.supported_efforts.as_ref(),
            false,
            self.driver.is_some(),
        ) {
            return false;
        }
        match (self.driver, &self.options) {
            (Some(driver), None) => {
                self.provider_type.is_none()
                    && self.protocol.is_none()
                    && self.executable.is_some()
                    && valid_official_models(
                        self.driver,
                        self.model_ids.as_deref(),
                        self.model_efforts.as_ref(),
                        self.supported_efforts.as_ref(),
                        false,
                    )
                    && (driver != OfficialDriver::Antigravity
                        || self.auth_mode != Some(AuthMode::Isolated))
                    && self.env.as_ref().is_none_or(ProviderLocale::valid)
                    && self.acp_profile.as_ref().is_none_or(|p| {
                        driver == OfficialDriver::Acp && (p == "kimi-code" || self.local_command())
                    })
            }
            (None, Some(opts)) => {
                self.executable.is_none()
                    && self.auth_mode.is_none()
                    && self.permission_mode.is_none()
                    && self.model_ids.is_none()
                    && self.model_efforts.is_none()
                    && self.env.is_none()
                    && self.acp_profile.is_none()
                    && public_url(&opts.base_url)
                    && opts.completion_path.as_deref().is_none_or(public_url)
                    && opts.api_key.valid()
                    && opts
                        .headers
                        .as_ref()
                        .is_none_or(|h| h.iter().all(|(name, v)| header_name(name) && v.valid()))
            }
            _ => false,
        }
    }
}

impl CredentialView {
    fn valid(&self) -> bool {
        match &self.key {
            Some(key) => self.source == CredentialSource::Env && env_key(key),
            None => !self.local_set && !self.process_override,
        }
    }
}
