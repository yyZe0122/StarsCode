//! Public execution summaries only. Never deserialize an event, graph or artifact here.
use std::collections::HashSet;

use super::profiles::profile_object;
use super::*;

profile_object!(ProfileUsageParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    after_id: Option<CoreId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    limit: Option<usize>,
});

wire_object!(
    pub struct ListWorkflowRunsParams {
        workspace: String,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        after_id: Option<CoreId>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        limit: Option<usize>,
    }
);

profile_object!(ProfileUsageSummary {
    kind: ProfileKind,
    scope: ProfileScope,
    profile_id: ProfileId,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workspace_key: Option<WorkspaceKey>,
    calls: Sequence,
    reported_calls: Sequence,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    total_tokens: Option<Sequence>,
});

profile_object!(UsagePage {
    usage: Vec<ProfileUsageSummary>,
    partial: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    next_after_id: Option<CoreId>,
});

profile_object!(WorkflowCurrent {
    node_id: WorkflowId,
    status: WorkflowStatus,
    attempt_no: u16,
    task_id: CoreId,
    run_id: CoreId,
    admission_seq: Sequence,
});

profile_object!(WorkflowRun {
    tree_id: CoreId,
    head_seq: Sequence,
    state_seq: Sequence,
    updated_at: String,
    workflow_ref: WorkflowRef,
    last_run_id: CoreId,
    state: WorkflowRunState,
    interaction_pending: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    pending: Option<WorkflowPending>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    current: Option<WorkflowCurrent>,
});

profile_object!(WorkflowRunsPage {
    runs: Vec<WorkflowRun>,
    partial: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    next_after_id: Option<CoreId>,
});

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorkflowSessionView {
        Active => "active",
        Ended => "ended",
        Archived => "archived",
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorkflowSessionStatus {
        Running => "running",
        Waiting => "waiting",
        LostRun => "lost_run",
        Unknown => "unknown",
        NeedsDecision => "needs_decision",
        BetweenTurns => "between_turns",
        Completed => "completed",
        Terminated => "terminated",
    }
);

profile_object!(ListWorkflowSessionsParams {
    view: WorkflowSessionView,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    include_model: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    after_id: Option<CoreId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    limit: Option<usize>,
});

profile_object!(WorkflowSessionSummary {
    workspace: String,
    workspace_key: WorkspaceKey,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    project_root: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    project_id: Option<WorkspaceKey>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    branch: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    worktree_id: Option<CoreId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    worktree_state: Option<WorktreeState>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    base_ref: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    base_oid: Option<String>,
    tree_id: CoreId,
    head_seq: Sequence,
    updated_at: String,
    title: String,
    workflow_name: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    model_ref: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workflow_ref: Option<WorkflowRef>,
    status: WorkflowSessionStatus,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    pinned_at: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    archived_at: Option<String>,
});

profile_object!(WorkflowSessionsPage {
    workflow_sessions: Vec<WorkflowSessionSummary>,
    partial: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    next_after_id: Option<CoreId>,
});

impl WorkflowSessionSummary {
    fn view(&self) -> WorkflowSessionView {
        match self.status {
            WorkflowSessionStatus::Completed | WorkflowSessionStatus::Terminated => {
                if self.archived_at.is_some() {
                    WorkflowSessionView::Archived
                } else {
                    WorkflowSessionView::Ended
                }
            }
            _ => WorkflowSessionView::Active,
        }
    }

    fn valid(&self) -> bool {
        self.head_seq > Sequence::ZERO
            && valid_timestamp(&self.updated_at).is_some()
            && valid_session_timestamps(self.archived_at.as_deref(), self.pinned_at.as_deref())
            && (self.archived_at.is_none() || self.view() == WorkflowSessionView::Archived)
            && valid_session_title(&self.title)
            && valid_session_title(&self.workflow_name)
            && self
                .model_ref
                .as_deref()
                .is_none_or(turn_usage::model_reference)
            && !self.workspace.is_empty()
            && !self.workspace.contains('\0')
            && self.valid_project()
            && match &self.worktree_id {
                Some(id) => {
                    root_worktree::root_path(&self.workspace, id)
                        && self.project_id.as_ref() != Some(&self.workspace_key)
                }
                None => {
                    self.project_root
                        .as_ref()
                        .is_none_or(|root| *root == self.workspace)
                        && self
                            .project_id
                            .as_ref()
                            .is_none_or(|id| *id == self.workspace_key)
                }
            }
    }
}

impl WorkflowSessionsPage {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        let rows = &self.workflow_sessions;
        if self.partial && rows.is_empty() {
            return Err(BridgeError::protocol("empty partial workflow session page"));
        }
        let mut last = "";
        for row in rows {
            if row.tree_id.as_str() <= last
                || !row.valid()
                || row.view() != rows[0].view()
                || row.project_id.is_some() != rows[0].project_id.is_some()
            {
                return Err(BridgeError::protocol("invalid workflow session summary"));
            }
            last = row.tree_id.as_str();
        }
        validate_index_page(
            rows.len(),
            self.next_after_id.is_some(),
            last,
            self.next_after_id.as_ref().map(CoreId::as_str),
        )
    }

    pub(crate) fn matches(&self, p: &ListWorkflowSessionsParams) -> bool {
        self.workflow_sessions.len() <= p.limit.unwrap_or(WORKSPACE_INDEX_LIMIT)
            && (p.include_model
                || self
                    .workflow_sessions
                    .iter()
                    .all(|row| row.model_ref.is_none()))
            && self.workflow_sessions.first().is_none_or(|row| {
                row.view() == p.view && advances(p.after_id.as_ref(), Some(&row.tree_id))
            })
    }
}

fn advances(after: Option<&CoreId>, next: Option<&CoreId>) -> bool {
    after.zip(next).is_none_or(|(a, b)| a.as_str() < b.as_str())
}

impl UsagePage {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        let mut seen = HashSet::new();
        for u in &self.usage {
            if !seen.insert((u.kind, u.scope, &u.profile_id, &u.workspace_key))
                || (u.scope == ProfileScope::Global) != u.workspace_key.is_none()
                || u.calls == Sequence::ZERO
                || u.reported_calls > u.calls
                || (u.reported_calls == Sequence::ZERO) != u.total_tokens.is_none()
                || u.total_tokens.is_some_and(|n| n < u.reported_calls)
            {
                return Err(BridgeError::protocol("invalid profile usage summary"));
            }
        }
        Ok(())
    }

    pub(crate) fn matches(&self, p: &ProfileUsageParams) -> bool {
        // Each tree has at most 256 nodes, each pinned to at most one profile.
        self.usage.len() <= p.limit.unwrap_or(WORKSPACE_INDEX_LIMIT) * 256
            && advances(p.after_id.as_ref(), self.next_after_id.as_ref())
    }
}

impl WorkflowRun {
    fn valid(&self) -> bool {
        let s = &self.state;
        let active = s.run_id.is_some();
        valid_timestamp(&self.updated_at).is_some()
            && self.state_seq > Sequence::ZERO
            && self.state_seq <= self.head_seq
            && s.total_attempts > 0
            && s.valid_acceptance()
            && s.valid_attempts()
            && !(s.completed && s.terminated)
            && (!(s.completed || s.terminated) || !active && self.pending.is_none())
            && s.run_id.as_ref().is_none_or(|id| *id == self.last_run_id)
            && (active || s.in_flight.is_none())
            && (!self.interaction_pending || active && self.pending.is_none())
            && self.pending.as_ref().is_none_or(|p| {
                p.valid(self.state_seq)
                    && p.run_id == self.last_run_id
                    && (p.kind == WorkflowPendingKind::LostRun) == active
            })
            && active == self.current.is_some()
            && self.current.as_ref().is_none_or(|n| {
                n.run_id == self.last_run_id
                    && n.admission_seq > Sequence::ZERO
                    && n.admission_seq <= self.state_seq
                    && n.attempt_no <= s.total_attempts - s.followup_attempts.unwrap_or(0)
                    && (n.status == WorkflowStatus::Running && n.attempt_no > 0
                        || n.status == WorkflowStatus::Waiting && n.attempt_no == 0)
                    && s.in_flight.as_ref().is_none_or(|id| *id == n.node_id)
                    && (s.in_flight.is_some() || n.status != WorkflowStatus::Waiting)
                    && (s.in_flight.is_none() || n.status == WorkflowStatus::Waiting)
                        == (n.task_id == self.tree_id)
            })
    }
}

impl WorkflowRunsPage {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.runs.len() > WORKSPACE_INDEX_LIMIT
            || !self
                .runs
                .is_sorted_by(|a, b| a.tree_id.as_str() < b.tree_id.as_str())
            || !self.runs.iter().all(WorkflowRun::valid)
            || self
                .runs
                .last()
                .zip(self.next_after_id.as_ref())
                .is_some_and(|(r, next)| r.tree_id.as_str() > next.as_str())
        {
            return Err(BridgeError::protocol("invalid workflow run index"));
        }
        Ok(())
    }

    pub(crate) fn matches(&self, p: &ListWorkflowRunsParams) -> bool {
        self.runs.len() <= p.limit.unwrap_or(WORKSPACE_INDEX_LIMIT)
            && advances(p.after_id.as_ref(), self.next_after_id.as_ref())
            && advances(p.after_id.as_ref(), self.runs.first().map(|r| &r.tree_id))
    }
}
