use std::collections::HashSet;

use super::super::{Failure, is_lower_hex};
use super::*;

inspection_object!(OfficialAccountReadParams {
    provider_id: String,
    expected_revision: String,
} optional { timeout_ms: u16, });

inspection_object!(OfficialCliUpdatePreviewParams {
    expected_revision: String,
} optional { provider_id: String, timeout_ms: u16, });

inspection_object!(OfficialCliUpdateApplyParams {
    plan_id: String,
    expected_revision: String,
} optional { timeout_ms: u32, });

impl OfficialAccountReadParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if !valid_discovery_target(Some(&self.provider_id), Some(&self.expected_revision)) {
            return Err(BridgeError::invalid("invalid account target"));
        }
        validate_timeout(self.timeout_ms)
    }
    pub(crate) fn matches(&self, r: &OfficialAccountReport) -> bool {
        self.provider_id == r.provider_id && self.expected_revision == r.saved_revision
    }
}

impl OfficialCliUpdatePreviewParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if !is_lower_hex(&self.expected_revision, 64)
            || self
                .provider_id
                .as_deref()
                .is_some_and(|id| !machine_id(id))
        {
            return Err(BridgeError::invalid("invalid update target"));
        }
        validate_timeout(self.timeout_ms)
    }
    pub(crate) fn matches(&self, r: &OfficialCliUpdateReport) -> bool {
        self.provider_id == r.provider_id && self.expected_revision == r.saved_revision
    }
}

impl OfficialCliUpdateApplyParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if !is_lower_hex(&self.expected_revision, 64)
            || !is_lower_hex(&self.plan_id, 64)
            || self
                .timeout_ms
                .is_some_and(|ms| !(1..=180000).contains(&ms))
        {
            return Err(BridgeError::invalid("invalid update confirmation"));
        }
        Ok(())
    }
    pub(crate) fn matches(&self, r: &OfficialCliUpdateReport) -> bool {
        self.plan_id == r.plan_id && self.expected_revision == r.saved_revision
    }
}

fn product(s: &str) -> bool {
    matches!(s, "codex" | "claude" | "antigravity" | "kimi-code" | "acp")
}

fn machine_id(id: &str) -> bool {
    id.len() <= 64 && crate::wire::token(id) && !id.contains('.')
}

inspection_object!(OfficialAccountReport {
    provider_id: String,
    saved_revision: String,
    checked_at: String,
    product: String,
    state: String,
    auth_type: String,
    plan: String,
} optional {
    masked_email: String,
    failure: Failure,
});

fn masked_address(s: &str) -> bool {
    let Some((prefix, domain)) = s.split_once("***@") else {
        return false;
    };
    prefix.len() <= 1
        && prefix.bytes().all(|b| b.is_ascii_alphanumeric())
        && (1..=253).contains(&domain.len())
        && domain
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b".-".contains(&b))
}

impl OfficialAccountReport {
    pub(crate) fn valid(&self) -> bool {
        if !valid_discovery_target(Some(&self.provider_id), Some(&self.saved_revision))
            || valid_timestamp(&self.checked_at).is_none()
            || !product(&self.product)
        {
            return false;
        }
        if self.state != "ok" {
            return matches!(
                self.state.as_str(),
                "unknown" | "unsupported" | "signed_out"
            ) && self.masked_email.is_none()
                && self.auth_type == "unknown"
                && self.plan == "unknown";
        }
        if self.failure.is_some()
            || self
                .masked_email
                .as_deref()
                .is_some_and(|s| !masked_address(s))
        {
            return false;
        }
        match self.product.as_str() {
            "codex" => {
                matches!(
                    self.auth_type.as_str(),
                    "chatgpt" | "apiKey" | "amazonBedrock" | "gcp"
                ) && matches!(
                    self.plan.as_str(),
                    "unknown"
                        | "free"
                        | "go"
                        | "plus"
                        | "pro"
                        | "prolite"
                        | "promax"
                        | "team"
                        | "business"
                        | "enterprise"
                        | "edu"
                        | "k12"
                        | "plus_student"
                        | "enterprise_cbp"
                        | "business_cbp"
                )
            }
            "claude" => {
                matches!(
                    self.auth_type.as_str(),
                    "unknown"
                        | "claude.ai"
                        | "api_key"
                        | "oauth_token"
                        | "bedrock"
                        | "vertex"
                        | "foundry"
                        | "console"
                ) && matches!(
                    self.plan.as_str(),
                    "unknown" | "free" | "pro" | "max" | "team" | "enterprise"
                )
            }
            _ => false,
        }
    }
}

inspection_object!(OfficialCliUpdateReport {
    plan_id: String,
    saved_revision: String,
    platform: String,
    checked_at: String,
    items: Vec<CliUpdateItem>,
} optional {
    provider_id: String,
});

inspection_object!(CliUpdateItem {
    installation_key: String,
    provider_ids: Vec<String>,
    product: String,
    source: String,
    version: String,
    sha256: String,
    target_version: String,
    state: String,
    reason: String,
    guidance: String,
} optional {
    after_version: String,
    after_sha256: String,
    failure: Failure,
});

impl OfficialCliUpdateReport {
    pub(crate) fn valid_preview(&self) -> bool {
        self.valid(false)
    }
    pub(crate) fn valid_apply(&self) -> bool {
        self.valid(true)
    }
    fn valid(&self, apply: bool) -> bool {
        let mut keys = HashSet::new();
        let mut ids = HashSet::new();
        is_lower_hex(&self.plan_id, 64)
            && is_lower_hex(&self.saved_revision, 64)
            && valid_timestamp(&self.checked_at).is_some()
            && self.platform.split('/').count() == 2
            && self.platform.split('/').all(|s| {
                (1..=16).contains(&s.len())
                    && s.bytes()
                        .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit())
            })
            && self.items.len() <= 256
            && self
                .provider_id
                .as_ref()
                .is_none_or(|id| self.items.len() == 1 && self.items[0].provider_ids.contains(id))
            && self.items.iter().all(|v| {
                is_lower_hex(&v.installation_key, 64)
                    && keys.insert(&v.installation_key)
                    && !v.provider_ids.is_empty()
                    && v.provider_ids
                        .iter()
                        .all(|id| machine_id(id) && ids.insert(id))
                    && v.valid(apply, &self.platform)
            })
            && ids.len() <= 256
    }
}

impl CliUpdateItem {
    fn valid(&self, apply: bool, platform: &str) -> bool {
        if !product(&self.product)
            || !matches!(
                self.source.as_str(),
                "npm" | "desktop" | "configured" | "path" | "unknown"
            )
            || !matches!(
                self.sha256.as_str(),
                "match" | "mismatch" | "unknown" | "not_applicable" | "unsupported_platform"
            )
            || !matches!(
                self.after_sha256.as_deref(),
                None | Some("match" | "mismatch" | "unknown" | "unsupported_platform")
            )
            || !matches!(
                self.guidance.as_str(),
                "none"
                    | "confirm_npm"
                    | "official_installer"
                    | "desktop_updater"
                    | "review_settings"
                    | "check_again"
                    | "wait_until_idle"
            )
            || !matches!(
                self.reason.as_str(),
                "supported_target"
                    | "current"
                    | "disabled"
                    | "unsupported"
                    | "missing"
                    | "unsafe"
                    | "digest_mismatch"
                    | "unverified"
                    | "desktop_bundle"
                    | "unconfirmed_source"
                    | "fixed_version"
                    | "npm_unavailable"
                    | "installation_busy"
                    | "installation_changed"
                    | "process_start"
                    | "process_exit"
                    | "deadline_exceeded"
                    | "cancelled"
                    | "verified"
            )
            || ![&self.version, &self.target_version]
                .iter()
                .all(|s| s.is_empty() || s.len() <= 64 && cli_version(s))
            || !self
                .after_version
                .as_deref()
                .is_none_or(|s| s.len() <= 64 && cli_version(s))
            || (!self.version.is_empty()) != (self.sha256 == "match")
            || self.after_version.is_some() != (self.after_sha256.as_deref() == Some("match"))
        {
            return false;
        }
        if matches!(self.state.as_str(), "updatable" | "updated")
            && (self.failure.is_some()
                || platform != "windows/amd64"
                || self.product != "codex"
                || self.source != "npm"
                || self.version.is_empty()
                || self.target_version.is_empty()
                || self.version == self.target_version)
        {
            return false;
        }
        if !apply {
            return self.after_sha256.is_none()
                && matches!(
                    self.state.as_str(),
                    "updatable" | "manual_only" | "up_to_date" | "unsupported" | "disabled"
                );
        }
        match self.state.as_str() {
            "updated" => {
                self.after_version.as_ref() == Some(&self.target_version)
                    && self.reason == "verified"
            }
            "failed" | "unverified" | "cancelled" => self.failure.is_some(),
            "skipped" => true,
            _ => false,
        }
    }
}
