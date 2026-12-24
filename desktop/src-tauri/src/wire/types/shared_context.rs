use std::{collections::HashSet, fmt};

use serde::{Deserialize, Deserializer, Serialize, de};
use sha2::{Digest, Sha256};

use super::{
    BridgeError, BridgeResult, Capability, CoreId, HandoffConfirmation, HandoffState, Negotiated,
    PrepareHandoffParams, PreparedHandoff, ProfileMode, Sequence, TurnHandoff, deserialize_object,
    is_lower_hex, lower_hex, present, profile_use_error, profile_use_receipt_error,
    profiles::profile_object, workspace_diff::valid_path,
};

impl Negotiated {
    pub fn supports_shared_context(&self) -> bool {
        self.supports(Capability::Core)
    }
}

fn source_seq(reference: &str, head: Sequence) -> Option<Sequence> {
    let mut parts = reference
        .split(':')
        .map(|p| p.parse::<Sequence>().ok().filter(|n| *n > Sequence::ZERO));
    let source = parts.next()??;
    let version = parts.next()??;
    parts.next()??;
    (parts.next().is_none() && source <= version && version <= head).then_some(source)
}

fn valid_refs(head: Sequence, a: &[String], b: &[String]) -> bool {
    let mut seen = HashSet::new();
    a.len() + b.len() <= 2048
        && a.iter()
            .chain(b)
            .all(|r| source_seq(r, head).is_some() && seen.insert(r))
}

fn shared_path(path: &str) -> bool {
    path.len() <= 1024 && !path.chars().any(char::is_control) && valid_path(path)
}

pub(super) fn handoff_driver(driver: &str) -> bool {
    matches!(
        driver,
        "native" | "codex" | "claude" | "acp" | "antigravity"
    )
}

fn target_valid(driver: &str, model: &str, provider: Option<&str>) -> bool {
    handoff_driver(driver)
        && model.split_once('/').is_some_and(|(p, k)| {
            !p.is_empty()
                && p.trim() == p
                && !k.is_empty()
                && k.trim() == k
                && provider.is_none_or(|id| id == p)
        })
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum HandoffAction {
        Open => "open", Resume => "resume", Replace => "replace",
    }
);

profile_object!(SharedContextTarget {
    driver: String,
    model: String,
    action: HandoffAction,
    mode: ProfileMode,
});

profile_object!(ReadSharedContextParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    system_prompt: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    subagent_model: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    skip_history_media: Option<bool>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    prompt_language: Option<super::PromptLanguage>,
    workspace: String,
    tree_id: CoreId,
    head_seq: Sequence,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    target: Option<SharedContextTarget>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    run_id: Option<CoreId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    path: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    keyword: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    cursor: Option<String>,
});

impl ReadSharedContextParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        super::validate_turn_overrides(self.system_prompt.as_deref(), self.subagent_model.as_deref())?;
        if self.workspace.trim().is_empty()
            || self.head_seq == Sequence::ZERO
            || self
                .target
                .as_ref()
                .is_some_and(|t| !target_valid(&t.driver, &t.model, None))
            || self.path.as_deref().is_some_and(|p| !shared_path(p))
            || [&self.keyword, &self.cursor]
                .into_iter()
                .flatten()
                .any(|s| s.trim().is_empty())
        {
            return Err(BridgeError::invalid("invalid shared context query"));
        }
        Ok(())
    }
}

profile_object!(UpdateSharedContextParams {
    workspace: String,
    tree_id: CoreId,
    base_head_seq: Sequence,
    #[serde(rename = "ref")]
    reference: String,
    op: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    text: Option<String>,
});

impl UpdateSharedContextParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        let valid = match self.op.as_str() {
            "correct" => self
                .text
                .as_ref()
                .is_some_and(|s| !s.trim().is_empty() && s.len() <= 4096),
            "pin" | "unpin" | "confirm" | "withdraw" | "exclude" | "restore" => self.text.is_none(),
            _ => false,
        };
        if !valid
            || self.workspace.trim().is_empty()
            || source_seq(&self.reference, self.base_head_seq).is_none()
        {
            return Err(BridgeError::invalid("invalid shared context change"));
        }
        Ok(())
    }
}

profile_object!(SharedContextItem {
    #[serde(rename = "ref")]
    reference: String,
    run_id: CoreId,
    task_id: CoreId,
    admission_seq: Sequence,
    kind: String,
    state: String,
    pinned: bool,
    confirmed: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    path: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    excerpt: Option<String>,
});

profile_object!(SharedContextPage {
    head_seq: Sequence,
    items: Vec<SharedContextItem>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    next_cursor: Option<String>,
});

impl SharedContextPage {
    pub(crate) fn valid(&self) -> bool {
        let mut seen = HashSet::new();
        self.head_seq > Sequence::ZERO
            && self
                .next_cursor
                .as_ref()
                .is_none_or(|c| !c.trim().is_empty() && !self.items.is_empty())
            && self.items.iter().all(|i| {
                i.admission_seq > Sequence::ZERO
                    && seen.insert(&i.reference)
                    && source_seq(&i.reference, self.head_seq).is_some_and(|s| i.admission_seq <= s)
                    && matches!(
                        i.kind.as_str(),
                        "input" | "reply" | "steer" | "tool" | "child"
                    )
                    && match i.state.as_str() {
                        "excluded" => {
                            !i.pinned && !i.confirmed && i.path.is_none() && i.excerpt.is_none()
                        }
                        "eligible" | "known" => {
                            i.path
                                .as_deref()
                                .is_none_or(|p| i.kind == "tool" && shared_path(p))
                                && i.excerpt
                                    .as_ref()
                                    .is_none_or(|s| !s.is_empty() && s.len() <= 4096)
                        }
                        _ => false,
                    }
            })
    }

    pub(crate) fn matches(&self, q: &ReadSharedContextParams) -> bool {
        self.head_seq == q.head_seq
            && (q.cursor.is_none() || q.cursor != self.next_cursor)
            && self.items.iter().all(|i| {
                (i.kind == "child") == (i.task_id != q.tree_id)
                    && q.run_id.as_ref().is_none_or(|run| *run == i.run_id)
                    && (q.path.is_none() || i.path == q.path)
                    && (i.state != "excluded" || q.path.is_none() && q.keyword.is_none())
                    && (i.state != "known"
                        || q.target
                            .as_ref()
                            .is_some_and(|t| t.action == HandoffAction::Resume))
            })
    }
}

profile_object!(HandoffContext {
    input_bytes: usize,
    input_sha256: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    include: Option<Vec<String>>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    exclude: Option<Vec<String>>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    fresh: Option<bool>,
});

impl HandoffContext {
    fn valid(&self, head: Sequence) -> bool {
        (1..=crate::wire::generated::MAX_INPUT_BYTES).contains(&self.input_bytes)
            && is_lower_hex(&self.input_sha256, 64)
            && valid_refs(
                head,
                self.include.as_deref().unwrap_or_default(),
                self.exclude.as_deref().unwrap_or_default(),
            )
    }
}

profile_object!(HandoffImportPlan {
    refs: Vec<String>,
    mode: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    model: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    reason: Option<String>,
});

profile_object!(HandoffImport {
    mode: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    model: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    result: Option<HandoffImportResult>,
});

profile_object!(HandoffImportResult {
    mode: String,
    attempted: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    reason: Option<String>,
    bytes: usize,
    sha256: String,
});

fn valid_route(mode: &str, model: Option<&str>) -> bool {
    match (mode, model) {
        ("local", None) => true,
        ("model", Some(name)) => target_valid("native", name, None),
        _ => false,
    }
}

impl HandoffImportPlan {
    fn valid(&self) -> bool {
        valid_route(&self.mode, self.model.as_deref())
            && if self.mode == "model" {
                !self.refs.is_empty() && self.reason.is_none()
            } else {
                matches!(self.reason.as_deref(), None | Some("unavailable"))
                    || self.reason.as_deref() == Some("empty") && self.refs.is_empty()
            }
    }
}

impl HandoffImport {
    fn valid(&self, applied: bool) -> bool {
        if !valid_route(&self.mode, self.model.as_deref()) {
            return false;
        }
        let Some(r) = &self.result else {
            return !applied;
        };
        (1..=crate::wire::MAX_HANDOFF_BODY).contains(&r.bytes)
            && is_lower_hex(&r.sha256, 64)
            && matches!(
                (
                    self.mode.as_str(),
                    r.mode.as_str(),
                    r.attempted,
                    r.reason.as_deref()
                ),
                ("model", "model", true, None)
                    | (
                        "local",
                        "local",
                        false,
                        None | Some("empty" | "unavailable")
                    )
                    | ("model", "local", false, Some("unavailable"))
                    | ("model", "local", true, Some("failed" | "invalid"))
                    | ("model", "local", _, Some("overflow"))
            )
    }
}

profile_object!(HandoffPlan {
    action: HandoffAction,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    import: Option<HandoffImportPlan>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    reason: Option<String>,
    sent: Vec<String>,
    skipped: Vec<String>,
    omitted_count: i64,
});

impl HandoffPlan {
    fn selected(&self) -> &[String] {
        self.import.as_ref().map_or(&self.sent, |p| &p.refs)
    }

    pub(super) fn valid(&self, v: &PreparedHandoff) -> bool {
        if self.omitted_count < 0 || !valid_refs(v.base_seq, self.selected(), &self.skipped) {
            return false;
        }
        if self.action != HandoffAction::Replace {
            return self.reason.is_none() && self.import.is_none();
        }
        let source = &v.source.selection;
        let reason = self.reason.as_deref();
        let unverified = reason == Some("handoff_history_unverified");
        let unavailable = reason == Some("resume_unavailable");
        if unavailable && v.continuity.is_none() {
            return false;
        }
        if unverified && v.target.driver != "codex" {
            return false;
        }
        if source.driver == v.target.driver
            && (source.model == v.target.model
                && reason != Some("context_withdrawn")
                && !unavailable
                && !unverified
                || source.driver == "native" && reason == Some("resume_unsupported"))
        {
            return false;
        }
        self.sent.is_empty()
            && self.import.as_ref().is_some_and(HandoffImportPlan::valid)
            && matches!(
                reason,
                Some(
                    "handoff_resume_unverified"
                        | "handoff_history_unverified"
                        | "context_withdrawn"
                        | "resume_unavailable"
                        | "resume_unsupported"
                        | "resume_point_missing"
                )
            )
    }
}

impl PrepareHandoffParams {
    pub(super) fn valid_target(&self) -> bool {
        !self.workspace.trim().is_empty()
            && matches!(self.mode.as_deref(), None | Some("plan" | "agent"))
            && target_valid(&self.driver, &self.model, self.provider.as_deref())
            && self.context.as_ref().is_none_or(|c| c.valid(Sequence::MAX))
    }

    pub(crate) fn matches(&self, v: &PreparedHandoff) -> bool {
        let target = &v.target;
        target.driver == self.driver
            && target.model == self.model
            && target.permission_tier <= self.permission_tier.unwrap_or(super::PermissionTier::Full)
            && target.role == v.source.selection.role
            && self
                .mode
                .as_ref()
                .is_none_or(|m| *m == target.requested_mode)
            && match (&self.context, &v.plan) {
                (None, _) => v.plan.is_none(),
                // Only a plain probe may return a frozen template's restricted draft.
                (Some(c), None) => {
                    c.fresh != Some(true)
                        && c.include.as_ref().is_none_or(Vec::is_empty)
                        && c.exclude.as_ref().is_none_or(Vec::is_empty)
                }
                (Some(c), Some(plan)) => {
                    c.valid(v.base_seq)
                        && (c.fresh == Some(true))
                            == (plan.reason.as_deref() == Some("handoff_resume_unverified"))
                        && c.exclude.iter().flatten().all(|r| plan.skipped.contains(r))
                        && c.include.iter().flatten().all(|r| {
                            plan.selected().contains(r)
                                || self.body.is_some() && plan.skipped.contains(r)
                        })
                }
            }
    }
}

impl HandoffConfirmation {
    pub(super) fn matches(&self, input: &str) -> bool {
        match (&self.context, self.action) {
            (None, None) => self.confirm_new.is_none(),
            (Some(c), Some(action)) => {
                c.valid(self.base_seq)
                    && c.input_bytes == input.len()
                    && c.input_sha256 == lower_hex(&Sha256::digest(input.as_bytes()))
                    && if action == HandoffAction::Replace {
                        self.confirm_new == Some(true)
                    } else {
                        self.confirm_new.is_none() && c.fresh != Some(true)
                    }
            }
            _ => false,
        }
    }
}

impl TurnHandoff {
    pub(crate) fn matches_start(
        &self,
        params: &super::StartTurnParams,
        h: &HandoffConfirmation,
    ) -> bool {
        self.base_seq == h.base_seq
            && self.confirmation_sha256 == h.confirmation_sha256
            && self.bytes == h.body.len()
            && self.sha256 == lower_hex(&Sha256::digest(h.body.as_bytes()))
            && Some(&self.target.driver) == params.driver.as_ref()
            && Some(&self.target.model) == params.model.as_ref()
            && (self.target.driver != self.source.selection.driver
                || self.target.model != self.source.selection.model
                || self.target.backend_ref != self.source.selection.backend_ref)
            && params
                .mode
                .as_ref()
                .is_none_or(|mode| mode == &self.target.requested_mode)
            && self.target.permission_tier
                <= params
                    .permission_tier
                    .unwrap_or(super::PermissionTier::Full)
            && self.import.is_some() == (h.action == Some(HandoffAction::Replace))
            && (self.reason.as_deref() != Some("handoff_history_unverified")
                || h.action == Some(HandoffAction::Resume))
            && (self.state == HandoffState::Applied
                || self.state == HandoffState::Unconfirmed
                    && (matches!(
                        self.reason.as_deref(),
                        Some("handoff_context_overflow" | "handoff_not_sent")
                    ) || h.action == Some(HandoffAction::Resume)
                        && self.reason.as_deref() == Some("handoff_resume_unverified")
                        || self
                            .import
                            .as_ref()
                            .is_some_and(|route| route.result.is_none())
                            && self.reason.is_none()))
    }

    pub(crate) fn valid(&self) -> bool {
        self.source.seq > Sequence::ZERO
            && self.source.seq <= self.base_seq
            && (1..=crate::wire::MAX_HANDOFF_BODY).contains(&self.bytes)
            && is_lower_hex(&self.sha256, 64)
            && is_lower_hex(&self.confirmation_sha256, 64)
            && self.source.selection.valid_handoff_to(&self.target)
            && self.import.as_ref().is_none_or(|p| {
                self.reason.as_deref() != Some("handoff_resume_unverified")
                    && p.valid(self.state == HandoffState::Applied)
            })
            && self.reason.as_deref().is_none_or(|code| {
                if code == "handoff_not_sent" {
                    return self.state == HandoffState::Unconfirmed
                        && self.import.is_none()
                        && self.target.backend_ref.is_some()
                        && (self.source.selection.driver != self.target.driver
                            || self.source.selection.model != self.target.model);
                }
                if code == "handoff_history_unverified" {
                    return self.state == HandoffState::Applied
                        && self.import.is_none()
                        && self.target.driver == "codex"
                        && (self.source.selection.driver != self.target.driver
                            || self.source.selection.model != self.target.model);
                }
                self.state == HandoffState::Unconfirmed
                    && matches!(
                        code,
                        "handoff_resume_unverified"
                            | "handoff_context_overflow"
                            | "handoff_delivery_unconfirmed"
                    )
            })
            && if self.state == HandoffState::Applied {
                self.base_seq
                    .next()
                    .is_some_and(|start| self.effective_binding.seq > start)
                    && self.effective_binding.selection == self.target
                    && self.target.backend_ref.is_some()
            } else {
                self.effective_binding == self.source
            }
    }
}

pub(crate) fn shared_receipt_error(code: &str) -> bool {
    profile_use_receipt_error(code)
        || matches!(
            code,
            "head_conflict" | "invalid_cursor" | "invalid_path" | "permission_denied"
        )
}

pub(crate) fn shared_error(mut error: BridgeError) -> BridgeError {
    error.detail = None;
    error.supported_major = None;
    error.diagnostic = None;
    if shared_receipt_error(&error.code) {
        error
    } else {
        profile_use_error(error)
    }
}
