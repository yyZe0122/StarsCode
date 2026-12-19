use super::profiles::profile_object;
use super::*;

wire_enum!(
    #[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
    pub enum RewindScope { Code => "code", Conversation => "conversation", Both => "both" }
);

profile_object!(TurnDiffParams {
    workspace: String, tree_id: CoreId, run_id: CoreId, head_seq: Sequence,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    offset: Option<u32>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    entry_id: Option<DiffEntryId>,
});
profile_object!(RewindPreviewParams {
    workspace: String,
    tree_id: CoreId,
    run_id: CoreId,
    head_seq: Sequence,
});
profile_object!(RewindApplyParams {
    workspace: String,
    tree_id: CoreId,
    run_id: CoreId,
    head_seq: Sequence,
    scope: RewindScope,
    token: WorkspaceKey,
});
profile_object!(WorkflowGatePreviewParams {
    workspace: String, tree_id: CoreId, run_id: CoreId, gate_id: WorkflowId,
    approval_id: Sequence, input: WorkflowInput,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    offset: Option<u32>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    entry_id: Option<DiffEntryId>,
});
profile_object!(WorkflowGateAnswerParams {
    workspace: String, tree_id: CoreId, run_id: CoreId, gate_id: WorkflowId,
    approval_id: Sequence, decision: ApprovalDecision,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    feedback: Option<String>,
});

profile_object!(CheckpointEntry {
    path: String, status: DiffStatus,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    entry_id: Option<DiffEntryId>,
    additions: u64, deletions: u64, binary: bool, too_large: bool,
});
profile_object!(CheckpointPage {
    kind: String, offset: u32, next_offset: u32, entries: Vec<CheckpointEntry>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    preview: Option<DiffPreview>,
});
impl CheckpointPage {
    fn valid(&self) -> bool {
        (matches!(self.kind.as_str(), "git" | "native_fallback")
            || self.kind == "unavailable" && self.entries.is_empty() && self.offset == 0)
            && self.offset <= i32::MAX as u32
            && (self.next_offset == 0
                || !self.entries.is_empty()
                    && self.next_offset <= i32::MAX as u32
                    && self.next_offset as usize == self.offset as usize + self.entries.len())
            && WorkspaceDiffPage {
                staged: self
                    .entries
                    .iter()
                    .map(|e| DiffEntry {
                        path: e.path.clone(),
                        status: e.status,
                        entry_id: e.entry_id.clone(),
                    })
                    .collect(),
                unstaged: vec![],
                untracked: vec![],
                truncated: self.next_offset != 0,
                preview: self.preview.clone(),
            }
            .valid()
    }
    fn matches(&self, offset: Option<u32>, entry: &Option<DiffEntryId>) -> bool {
        self.offset == offset.unwrap_or(0)
            && self.preview.as_ref().map(|p| &p.entry_id) == entry.as_ref()
    }
}

profile_object!(TurnDiffPage {
    tree_id: CoreId,
    run_id: CoreId,
    head_seq: Sequence,
    diff: CheckpointPage,
});
profile_object!(RewindPlan {
    tree_id: CoreId, run_id: CoreId, head_seq: Sequence,
    token: WorkspaceKey, turn_count: u32, status: String,
    #[serde(default)] native_only: bool,
    #[serde(default)] paths: Vec<String>,
    #[serde(default)] path_count: u32,
});
profile_object!(RewindReceipt {
    tree_id: CoreId,
    run_id: CoreId,
    head_seq: Sequence,
    scope: RewindScope,
    status: String,
    #[serde(default)]
    applied: u32,
});
profile_object!(GatePreview {
    tree_id: CoreId, run_id: CoreId, gate_id: WorkflowId, approval_id: Sequence,
    input: WorkflowInput, diff: CheckpointPage,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    text: Option<String>,
});
profile_object!(GateReceipt {
    tree_id: CoreId,
    run_id: CoreId,
    gate_id: WorkflowId,
    approval_id: Sequence,
});

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(tag = "method", rename_all = "snake_case")]
pub enum CheckpointReply {
    TurnDiff(TurnDiffPage),
    RewindPreview(RewindPlan),
    RewindApply(RewindReceipt),
    WorkflowGatePreview(GatePreview),
    WorkflowGateAnswer(GateReceipt),
}

impl CheckpointReply {
    pub(crate) fn valid(&self) -> bool {
        match self {
            Self::TurnDiff(p) => p.head_seq != Sequence::ZERO && p.diff.valid(),
            Self::RewindPreview(p) => {
                p.head_seq != Sequence::ZERO
                    && p.turn_count > 0
                    && matches!(p.status.as_str(), "ready" | "conflict" | "unavailable")
                    && p.paths.len() <= super::workspace_diff::MAX_ENTRIES
                    && p.paths.len() <= p.path_count as usize
                    && p.paths.iter().map(String::len).sum::<usize>() <= 64 << 10
                    && p.paths.iter().all(|name| workspace_diff::valid_path(name))
            }
            Self::RewindApply(p) => {
                p.head_seq != Sequence::ZERO
                    && (p.scope != RewindScope::Conversation || p.applied == 0)
                    && (p.status == "applied"
                        || p.scope != RewindScope::Conversation
                            && (p.status == "code_partial" && p.applied > 0
                                || p.status == "code_applied_only"
                                || p.status == "code_applied_log_unknown"))
            }
            Self::WorkflowGatePreview(p) => {
                p.approval_id != Sequence::ZERO
                    && p.input.attempt_no > 0
                    && p.diff.valid()
                    && p.text.as_ref().is_none_or(|t| {
                        p.input.modality == ProfileModality::Text
                            && t.len() == p.input.bytes as usize
                            && t.len() <= 128 << 10
                    })
            }
            Self::WorkflowGateAnswer(p) => p.approval_id != Sequence::ZERO,
        }
    }
    pub(crate) fn matches(&self, cmd: &super::super::Command) -> bool {
        use super::super::Command;
        match (cmd, self) {
            (Command::TurnDiff(p), Self::TurnDiff(r)) => {
                p.tree_id == r.tree_id
                    && p.run_id == r.run_id
                    && p.head_seq == r.head_seq
                    && r.diff.matches(p.offset, &p.entry_id)
            }
            (Command::RewindPreview(p), Self::RewindPreview(r)) => {
                p.tree_id == r.tree_id && p.run_id == r.run_id && p.head_seq == r.head_seq
            }
            (Command::RewindApply(p), Self::RewindApply(r)) => {
                p.tree_id == r.tree_id
                    && p.run_id == r.run_id
                    && p.head_seq == r.head_seq
                    && p.scope == r.scope
            }
            (Command::WorkflowGatePreview(p), Self::WorkflowGatePreview(r)) => {
                p.tree_id == r.tree_id
                    && p.run_id == r.run_id
                    && p.gate_id == r.gate_id
                    && p.approval_id == r.approval_id
                    && p.input == r.input
                    && r.diff.matches(p.offset, &p.entry_id)
                    && (r.text.is_some()
                        == (p.input.modality == ProfileModality::Text
                            && p.offset.unwrap_or(0) == 0
                            && p.entry_id.is_none()))
            }
            (Command::WorkflowGateAnswer(p), Self::WorkflowGateAnswer(r)) => {
                p.tree_id == r.tree_id
                    && p.run_id == r.run_id
                    && p.gate_id == r.gate_id
                    && p.approval_id == r.approval_id
            }
            _ => false,
        }
    }
}

pub(crate) fn checkpoint_target(
    path: &str,
    seq: Sequence,
    offset: Option<u32>,
) -> BridgeResult<()> {
    workspace_diff::validate_workspace(path)?;
    if seq == Sequence::ZERO || offset.unwrap_or(0) > i32::MAX as u32 {
        return Err(BridgeError::invalid("invalid checkpoint target"));
    }
    Ok(())
}
impl WorkflowGateAnswerParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        checkpoint_target(&self.workspace, self.approval_id, None)?;
        if self.feedback.as_ref().is_some_and(|text| {
            self.decision != ApprovalDecision::Deny || text.trim().is_empty() || text.len() > 8192
        }) {
            return Err(BridgeError::invalid("invalid gate feedback"));
        }
        Ok(())
    }
}
