use std::{fmt, str::FromStr};

use serde::{Deserialize, Deserializer, Serialize, de};
use sha2::{Digest, Sha256};

use super::{
    BridgeError, BridgeResult, ProfileId, ProfileRef, ProfileRevision, ProfileScope,
    deserialize_object, present, profiles::profile_object, validate_profile_workspace,
};

const MAX_RULE_BYTES: usize = 128 << 10;

fn simple_identifier(value: &str) -> bool {
    value.len() <= 64 && crate::wire::token(value) && !value.contains('.')
}

id_type!(RuleBlockName, simple_identifier, "invalid rule block name");

fn matches_profile_file(file: &str, id: &str) -> bool {
    if simple_identifier(id) {
        return file == format!("profile-{id}.json");
    }
    let digest = super::lower_hex(&Sha256::digest(id.as_bytes()));
    file == format!("profile-_{digest}.json")
}

profile_object!(ModelRuleTarget {
    scope: ProfileScope,
    model: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workspace: Option<String>,
});

profile_object!(ModelRuleDraft {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    prompt_language: Option<super::PromptLanguage>,
    target: ModelRuleTarget,
    expected_revision: ProfileRevision,
    text: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    profile_ref: Option<ProfileRef>,
});

profile_object!(ModelRuleSaveParams {
    draft: ModelRuleDraft,
    preview_revision: ProfileRevision,
});

profile_object!(ModelRuleReceipt {
    preview_revision: ProfileRevision,
    revision: ProfileRevision,
});

profile_object!(ModelRuleView {
    scope: ProfileScope,
    model: String,
    driver: String,
    revision: ProfileRevision,
    text: String,
    mapped: bool,
    shared: bool,
});

wire_enum!(
    #[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize)]
    pub enum RuleLevel {
        Global => "global",
        GlobalProvider => "global/provider",
        GlobalModel => "global/model",
        GlobalRole => "global/role",
        Profile => "profile",
        Turn => "turn",
        Project => "project",
        ProjectProvider => "project/provider",
        ProjectModel => "project/model",
        ProjectRole => "project/role",
    }
);

profile_object!(RuleSource {
    level: RuleLevel,
    file: String,
    merged_runes: usize,
    kept_runes: usize,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    profile_ref: Option<ProfileRef>,
});

profile_object!(RuleOverride {
    name: RuleBlockName,
    from: RuleLevel,
    to: RuleLevel,
    cleared: bool,
});

profile_object!(ModelRuleSummary {
    expected_revision: ProfileRevision,
    preview_revision: ProfileRevision,
    role: ProfileId,
    sources: Vec<RuleSource>,
    overrides: Vec<RuleOverride>,
    truncated: bool,
    bytes: usize,
    sha256: ProfileRevision,
    warning: bool,
    empty_rules_required: bool,
    blocked: bool,
});

impl ModelRuleTarget {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.scope == ProfileScope::Workspace
            || !self.model.split_once('/').is_some_and(|(provider, model)| {
                !provider.is_empty()
                    && provider.trim() == provider
                    && !model.is_empty()
                    && model.trim() == model
            })
        {
            return Err(BridgeError::invalid("invalid model rule target"));
        }
        validate_profile_workspace(self.workspace.as_deref(), Some(self.scope))
    }

    pub(crate) fn matches(&self, view: &ModelRuleView) -> bool {
        self.model == view.model
            && self.scope == view.scope
            && view.text.len() <= MAX_RULE_BYTES
            && (view.mapped || !view.shared && view.text.is_empty())
            && matches!(
                view.driver.as_str(),
                "native" | "codex" | "claude" | "acp" | "antigravity"
            )
    }
}

impl RuleSource {
    fn valid(&self, allow_turn: bool) -> bool {
        if self.merged_runes > MAX_RULE_BYTES || self.kept_runes > self.merged_runes {
            return false;
        }
        if let Some(reference) = &self.profile_ref {
            return self.level == RuleLevel::Profile
                && matches_profile_file(&self.file, reference.profile_id.as_str());
        }
        if self.level == RuleLevel::Turn {
            return allow_turn && self.file == "system_prompt";
        }
        if matches!(self.level, RuleLevel::Global | RuleLevel::Project) {
            return self.file == "AGENTS.md";
        }
        self.level != RuleLevel::Profile
            && self
                .file
                .strip_prefix("agents/rule-")
                .and_then(|s| s.strip_suffix("/AGENTS.md"))
                .is_some_and(|s| {
                    (1..=48).contains(&s.len())
                        && s.as_bytes()[0].is_ascii_alphanumeric()
                        && s.bytes().all(|b| {
                            b.is_ascii_lowercase() || b.is_ascii_digit() || matches!(b, b'_' | b'-')
                        })
                })
    }
}

impl ModelRuleDraft {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        self.target.validate()?;
        if self.text.len() > MAX_RULE_BYTES
            || self.profile_ref.is_some() && self.target.workspace.is_none()
        {
            return Err(BridgeError::invalid("invalid model rule draft"));
        }
        Ok(())
    }

    pub(crate) fn matches(&self, summary: &ModelRuleSummary) -> bool {
        let sources = &summary.sources;
        let model = if self.target.scope == ProfileScope::Project {
            RuleLevel::ProjectModel
        } else {
            RuleLevel::GlobalModel
        };
        summary.expected_revision == self.expected_revision
            && sources.iter().any(|s| s.level == model)
            && sources.iter().find_map(|s| s.profile_ref.as_ref()) == self.profile_ref.as_ref()
            && valid_rule_summary(
                sources,
                &summary.overrides,
                summary.truncated,
                summary.bytes,
                false,
            )
            && (!summary.blocked || summary.empty_rules_required)
    }
}

pub(super) fn valid_rule_summary(
    sources: &[RuleSource],
    overrides: &[RuleOverride],
    truncated: bool,
    bytes: usize,
    allow_turn: bool,
) -> bool {
    let has = |level| sources.iter().any(|s| s.level == level);
    let mut remaining = 32_000;
    let mut shortened = false;
    for s in sources.iter().rev() {
        if !s.valid(allow_turn) || s.kept_runes != remaining.min(s.merged_runes) {
            return false;
        }
        remaining -= s.kept_runes;
        shortened |= s.merged_runes != s.kept_runes;
    }
    sources.windows(2).all(|s| s[0].level < s[1].level)
        && overrides
            .iter()
            .all(|o| o.from < o.to && has(o.from) && has(o.to))
        && truncated == shortened
        && bytes <= MAX_RULE_BYTES
        && (bytes == 0) == (remaining == 32_000)
}

pub(crate) fn model_rule_receipt_error(code: &str) -> bool {
    matches!(
        code,
        "config_conflict"
            | "config_invalid"
            | "config_unsafe"
            | "config_io_error"
            | "core_closing"
            | "unsupported_command"
            | "instance_changed"
            | "invalid_workspace"
            | "binding_mismatch"
            | "invalid_selection"
            | "invalid_input"
            | "unknown_model"
            | "permission_unsupported"
            | "rules_error"
            | "profile_conflict"
            | "profile_invalid"
            | "profile_unsafe"
            | "profile_io_error"
            | "not_found"
            | "request_id_conflict"
            | "idempotency_full"
    )
}

pub(crate) fn model_rule_error(mut error: BridgeError) -> BridgeError {
    if !model_rule_receipt_error(&error.code)
        && !matches!(
            error.code.as_str(),
            "run_unresolved"
                | "write_not_submitted"
                | "not_connected"
                | "closed"
                | "invalid_argument"
        )
    {
        error.code = "command_failed".into();
    }
    error.detail = None;
    error.diagnostic = None;
    error.supported_major = None;
    error
}
