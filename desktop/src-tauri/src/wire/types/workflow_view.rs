//! Read-only execution metadata. No template names, prompts, layout or media bodies.
use std::collections::HashSet;

use super::profiles::profile_object;
use super::*;

profile_object!(WorkflowViewParams {
    workspace: String,
    tree_id: CoreId,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    head_seq: Option<Sequence>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    after_key: Option<String>,
});

profile_object!(WorkflowSubscribeParams {
    workspace: String,
    tree_id: CoreId,
    after_state_seq: Sequence,
});

fn valid_key(key: &str) -> bool {
    matches!(key, "graph" | "pending" | "state")
        || matches!(key.split_once('/'), Some(("edge" | "node", id)) if id.parse::<WorkflowId>().is_ok())
}

impl WorkflowViewParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(Some(&self.workspace), None)?;
        match (self.head_seq, self.after_key.as_deref()) {
            (None, None) => Ok(()),
            (Some(head), Some(key)) if head != Sequence::ZERO && valid_key(key) => Ok(()),
            _ => Err(BridgeError::invalid("invalid workflow page cursor")),
        }
    }
}

impl WorkflowSubscribeParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(Some(&self.workspace), None)
    }
}

profile_object!(WorkflowPage {
    tree_id: CoreId,
    head_seq: Sequence,
    state_seq: Sequence,
    items: Vec<WorkflowItem>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    next_after_key: Option<String>,
});

profile_object!(WorkflowSubscription {
    subscription_id: RequestId,
    tree_id: CoreId,
    after_state_seq: Sequence,
});

profile_object!(WorkflowDelta {
    tree_id: CoreId,
    prev_state_seq: Sequence,
    state_seq: Sequence,
    changes: Vec<WorkflowItem>,
});

impl WorkflowPage {
    pub(crate) fn matches(&self, params: &WorkflowViewParams) -> bool {
        self.tree_id == params.tree_id
            && params.head_seq.is_none_or(|head| head == self.head_seq)
            && params
                .after_key
                .as_ref()
                .is_none_or(|after| self.items[0].key > *after)
    }

    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.state_seq == Sequence::ZERO
            || self.state_seq > self.head_seq
            || !(1..=64).contains(&self.items.len())
            || self
                .next_after_key
                .as_ref()
                .is_some_and(|key| *key != self.items.last().unwrap().key)
            || !valid_items(&self.items, &self.tree_id, self.state_seq, false)
        {
            return Err(BridgeError::protocol("invalid workflow page"));
        }
        Ok(())
    }
}

impl WorkflowDelta {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.state_seq <= self.prev_state_seq
            || !valid_items(&self.changes, &self.tree_id, self.state_seq, true)
        {
            return Err(BridgeError::protocol("invalid workflow delta"));
        }
        Ok(())
    }
}

profile_object!(WorkflowItem {
    key: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    graph: Option<ExecutionGraph>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    state: Option<WorkflowRunState>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    node: Option<WorkflowNodeState>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    edge: Option<WorkflowEdgeState>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    pending: Option<WorkflowPending>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    deleted: Option<bool>,
});

fn valid_items(items: &[WorkflowItem], tree: &CoreId, seq: Sequence, delta: bool) -> bool {
    // Gates share the root task but have no attempt. A page or delta may omit the star.
    let mut stars = items
        .iter()
        .filter_map(|item| item.node.as_ref())
        .filter(|n| n.task_id.as_ref() == Some(tree) && n.attempt_no > 0);
    let star = stars.next();
    (1..=64 + 256 + 3).contains(&items.len())
        && stars.next().is_none()
        && items.is_sorted_by(|a, b| a.key < b.key)
        && items.iter().all(|item| {
            let key = item.key.as_str();
            match (
                &item.graph,
                &item.state,
                &item.node,
                &item.edge,
                &item.pending,
                item.deleted,
            ) {
                (Some(g), None, None, None, None, None) => key == "graph" && g.valid(),
                (None, Some(s), None, None, None, None) => key == "state" && s.valid(seq, items),
                (None, None, Some(n), None, None, None) => {
                    key.strip_prefix("node/") == Some(n.node_id.as_str()) && n.valid(seq, star)
                }
                (None, None, None, Some(e), None, None) => {
                    key.strip_prefix("edge/") == Some(e.edge_id.as_str())
                        && u16::from(e.reworks) + u16::from(e.remaining_reworks) <= 8
                        && e.review_seq.is_none_or(|s| s <= seq)
                }
                (None, None, None, None, Some(p), None) => key == "pending" && p.valid(seq),
                (None, None, None, None, None, Some(true)) => {
                    delta && !matches!(key, "graph" | "state") && valid_key(key)
                }
                _ => false,
            }
        })
}

profile_object!(ExecutionGraph {
    nodes: Vec<WorkflowNode>,
    profiles: Vec<ExecutionProfile>,
    edges: Vec<WorkflowEdge>,
    terminal_ids: Vec<WorkflowId>,
    limits: WorkflowLimits,
});

profile_object!(ExecutionProfile {
    #[serde(rename = "ref")]
    profile_ref: ProfileRef,
    kind: ProfileKind,
    role: ProfileId,
    mode: ProfileMode,
    permission_ceiling: u8,
    worktree: ProfileWorktree,
    default_slot: bool,
});

impl ExecutionGraph {
    // The frozen representation has canonical IDs, resolved defaults and
    // first-use profile order. The mutable template decoder allows drafts.
    fn valid(&self) -> bool {
        use WorkflowNodeKind::*;
        if !(2..=64).contains(&self.nodes.len())
            || self.edges.len() > 256
            || self.profiles.len() > self.nodes.len()
            || self.terminal_ids.is_empty()
            || self.terminal_ids.len() > self.nodes.len()
            || !self
                .nodes
                .is_sorted_by(|a, b| a.node_id.as_str() < b.node_id.as_str())
            || !self
                .edges
                .is_sorted_by(|a, b| a.edge_id.as_str() < b.edge_id.as_str())
            || !self
                .terminal_ids
                .is_sorted_by(|a, b| a.as_str() < b.as_str())
            || !(0..=8).contains(&self.limits.default_node_retries)
            || !(0..=8).contains(&self.limits.max_reworks_per_edge)
            || !(1..=1024).contains(&self.limits.max_total_attempts)
        {
            return false;
        }
        let mut used: Vec<&ExecutionProfile> = Vec::new();
        let mut stars = 0;
        let mut planets = 0;
        for node in &self.nodes {
            if node.layout.is_some()
                || !node.valid_model()
                || node.required.is_some() != (node.kind != Star)
                || (node.kind == Planet) != node.max_retries.is_some()
                || node.max_retries.is_some_and(|n| !(0..=8).contains(&n))
                || (node.kind == HumanGate) != node.profile_ref.is_none()
            {
                return false;
            }
            for ports in [&node.inputs, &node.outputs] {
                if !ports.is_sorted_by(|a, b| a.port_id.as_str() < b.port_id.as_str())
                    || node.kind != HumanGate
                        && ports
                            .iter()
                            .filter(|p| p.modality != ProfileModality::Text)
                            .count()
                            > 1
                {
                    return false;
                }
            }
            let kind = match node.kind {
                Star if node.inputs.is_empty() => {
                    stars += 1;
                    ProfileKind::Star
                }
                Planet => {
                    if node
                        .outputs
                        .iter()
                        .any(|p| p.modality == ProfileModality::Video)
                        && !node
                            .inputs
                            .iter()
                            .any(|p| p.modality == ProfileModality::Video)
                    {
                        return false;
                    }
                    planets += 1;
                    ProfileKind::Planet
                }
                HumanGate if node.outputs.is_empty() => continue,
                _ => return false,
            };
            let reference = node.profile_ref.as_ref().unwrap();
            let profile = match used.iter().copied().find(|p| p.profile_ref == *reference) {
                Some(p) => p,
                None => {
                    let Some(p) = self.profiles.get(used.len()) else {
                        return false;
                    };
                    if p.profile_ref != *reference
                        || p.permission_ceiling > 15
                        || kind == ProfileKind::Star && p.worktree != ProfileWorktree::Inherit
                    {
                        return false;
                    }
                    used.push(p);
                    p
                }
            };
            if profile.kind != kind || node.model.is_some() && !profile.default_slot {
                return false;
            }
        }
        stars == 1 && planets > 0 && used.len() == self.profiles.len() && self.valid_edges()
    }

    fn valid_edges(&self) -> bool {
        use WorkflowEdgeKind::*;
        use WorkflowNodeKind::*;
        let nodes: HashMap<_, _> = self.nodes.iter().map(|n| (&n.node_id, n)).collect();
        let mut delegated = HashSet::new();
        let mut reworks = HashSet::new();
        let mut inputs = HashMap::new();
        for node in &self.nodes {
            for port in &node.inputs {
                inputs.insert((&node.node_id, &port.port_id), port);
            }
        }
        for edge in &self.edges {
            let (Some(from), Some(to)) = (nodes.get(&edge.from), nodes.get(&edge.to)) else {
                return false;
            };
            if edge.from == edge.to
                || to.kind == Star
                || edge.kind != Artifact
                    && (edge.output_port.is_some() || edge.input_port.is_some())
                || edge.kind != Rework && (edge.on.is_some() || edge.max_reworks.is_some())
            {
                return false;
            }
            match edge.kind {
                Delegate
                    if from.kind == Star && to.kind == Planet && delegated.insert(&edge.to) => {}
                Precedes => {}
                Artifact => {
                    let (Some(output), Some(input)) = (&edge.output_port, &edge.input_port) else {
                        return false;
                    };
                    let Some(port) = inputs.remove(&(&edge.to, input)) else {
                        return false;
                    };
                    if !from.outputs.iter().any(|p| {
                        p.port_id == *output
                            && p.type_id == port.type_id
                            && p.modality == port.modality
                    }) {
                        return false;
                    }
                }
                Rework
                    if from.kind != Star
                        && to.kind == Planet
                        && edge.on.is_some()
                        && reworks.insert((&edge.from, &edge.to))
                        && edge.max_reworks.is_some_and(|n| {
                            (1..=self.limits.max_reworks_per_edge).contains(&n)
                        }) => {}
                _ => return false,
            }
        }
        inputs.is_empty()
            && self
                .nodes
                .iter()
                .all(|n| n.kind != Planet || delegated.contains(&n.node_id))
            && self.terminal_ids.iter().all(|id| {
                nodes.get(id).is_some_and(|n| n.kind != Star)
                    && !self.edges.iter().any(|e| e.kind != Rework && e.from == *id)
            })
    }
}

profile_object!(WorkflowAcceptance {
    verified: u64,
    unverified: u64,
    failed: u64,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    accepted_gaps: bool,
});

profile_object!(WorkflowRunState {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    run_id: Option<CoreId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    in_flight: Option<WorkflowId>,
    total_attempts: u16,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    followup_attempts: Option<u16>,
    remaining_attempts: u16,
    can_seed: bool,
    can_complete: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    can_supplement: Option<bool>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    pending_requirements: Option<u64>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    requirements_seq: Option<Sequence>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    strict_acceptance: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    acceptance: Option<WorkflowAcceptance>,
    complete_requested: bool,
    completed: bool,
    terminated: bool,
});

impl WorkflowRunState {
    pub(super) fn valid_attempts(&self) -> bool {
        u32::from(self.total_attempts) + u32::from(self.remaining_attempts) <= 1024
            && self
                .followup_attempts
                .is_none_or(|n| n > 0 && n < self.total_attempts)
    }

    pub(super) fn valid_acceptance(&self) -> bool {
        self.acceptance.as_ref().is_none_or(|a| {
            let count = u128::from(a.verified) + u128::from(a.unverified) + u128::from(a.failed);
            (self.complete_requested || self.completed)
                && !self.terminated
                && (1..=9_007_199_254_740_991).contains(&count)
                && a.accepted_gaps == (self.strict_acceptance && a.unverified > 0 && a.failed == 0)
        })
    }

    fn valid(&self, seq: Sequence, items: &[WorkflowItem]) -> bool {
        self.valid_attempts()
            && self.valid_acceptance()
            && !(self.completed && self.terminated)
            && self
                .requirements_seq
                .is_none_or(|s| s > Sequence::ZERO && s <= seq)
            && self.pending_requirements.is_none_or(|n| {
                (1..=9_007_199_254_740_991).contains(&n)
                    && self.requirements_seq.is_some_and(|s| n <= s.get())
                    && !(self.can_complete || self.complete_requested || self.completed)
            })
            && self.can_supplement.is_none_or(|enabled| {
                enabled
                    && !(self.complete_requested || self.completed || self.terminated)
                    && !items.iter().any(|i| {
                        i.pending
                            .as_ref()
                            .is_some_and(|p| p.kind == WorkflowPendingKind::LostRun)
                    })
            })
    }
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorkflowStatus {
        Pending => "pending",
        Running => "running",
        Waiting => "waiting",
        Completed => "completed",
        Failed => "failed",
        Cancelled => "cancelled",
        Invalidated => "invalidated",
        Approved => "approved",
        ChangesRequested => "changes_requested",
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorkflowReview {
        Approved => "approved",
        ChangesRequested => "changes_requested",
    }
);

profile_object!(WorkflowNodeState {
    node_id: WorkflowId,
    status: WorkflowStatus,
    valid: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    run_id: Option<CoreId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    task_id: Option<CoreId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    admission_seq: Option<Sequence>,
    attempt_no: u16,
    retries: u8,
    remaining_retries: u8,
    ready: bool,
    unmet: bool,
    cancel_requested: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    interaction_id: Option<Sequence>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    review: Option<WorkflowReview>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    review_seq: Option<Sequence>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    inputs: Vec<WorkflowInput>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    outputs: Vec<WorkflowOutput>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    output_attempt_no: Option<u16>,
});

profile_object!(#[derive(PartialEq, Eq)] WorkflowInput {
    node_id: WorkflowId,
    attempt_no: u16,
    output_port: WorkflowId,
    input_port: WorkflowId,
    type_id: WorkflowId,
    modality: ProfileModality,
    sha256: WorkflowRevision,
    bytes: u32,
});

profile_object!(WorkflowOutput {
    port_id: WorkflowId,
    type_id: WorkflowId,
    modality: ProfileModality,
    sha256: WorkflowRevision,
    bytes: u32,
});

// Only text shares a byte budget. Each single text port stays within 128 KiB,
// while combined downstream inputs allow 256 KiB. A gate can pin multiple media inputs.
fn valid_ports(ports: impl Iterator<Item = (ProfileModality, u32)>, gate: bool, max_text: u32) -> bool {
    let mut text = max_text;
    let mut media = false;
    for (kind, bytes) in ports {
        match kind {
            ProfileModality::Text if bytes <= (128 << 10) && bytes <= text => text -= bytes,
            ProfileModality::Image if (!media || gate) && (1..=512 << 10).contains(&bytes) => {
                media = true
            }
            ProfileModality::Video if (!media || gate) && (1..=8 << 20).contains(&bytes) => {
                media = true
            }
            _ => return false,
        }
    }
    true
}

impl WorkflowNodeState {
    fn supplies(&self, input: &WorkflowInput) -> bool {
        self.output_attempt_no == Some(input.attempt_no)
            && self.outputs.iter().any(|out| {
                out.port_id == input.output_port
                    && out.type_id == input.type_id
                    && out.modality == input.modality
                    && out.bytes == input.bytes
                    && out.sha256 == input.sha256
            })
    }

    fn valid(&self, seq: Sequence, star: Option<&Self>) -> bool {
        let is_star = star.is_some_and(|s| s.node_id == self.node_id);
        if self.attempt_no > 1024
            || u16::from(self.retries) + u16::from(self.remaining_retries) > 8
            || self.admission_seq.is_some_and(|s| s > seq)
            || self.review_seq.is_some_and(|s| s > seq)
            || self.interaction_id == Some(Sequence::ZERO)
            || is_star && !self.inputs.is_empty()
            || self.inputs.iter().any(|i| {
                !(1..=1024).contains(&i.attempt_no)
                    || star.is_some_and(|s| i.node_id == s.node_id && !s.supplies(i))
            })
            || !valid_ports(
                self.inputs.iter().map(|i| (i.modality, i.bytes)),
                self.attempt_no == 0,
                256 << 10,
            )
            || !valid_ports(
                self.outputs.iter().map(|o| (o.modality, o.bytes)),
                false,
                128 << 10,
            )
        {
            return false;
        }
        if self.outputs.is_empty() {
            return self.output_attempt_no.is_none();
        }
        let Some(attempt) = self.output_attempt_no else {
            return false;
        };
        if attempt == 0 || attempt > self.attempt_no {
            return false;
        }
        if is_star {
            // The seed keeps its producing attempt across supervision turns.
            return true;
        }
        attempt == self.attempt_no
            && self.outputs.iter().all(|out| {
                out.modality != ProfileModality::Video
                    || self.inputs.iter().any(|input| {
                        input.modality == ProfileModality::Video
                            && input.sha256 == out.sha256
                            && input.bytes == out.bytes
                    })
            })
    }
}

profile_object!(WorkflowEdgeState {
    edge_id: WorkflowId,
    traversed: bool,
    reworks: u8,
    remaining_reworks: u8,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    review_seq: Option<Sequence>,
});

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorkflowPendingKind {
        LostRun => "lost_run",
        NeedsDecision => "needs_decision",
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize)]
    pub enum WorkflowAction {
        Continue => "continue",
        Redirect => "redirect",
        Amend => "amend",
        Terminate => "terminate",
        ResolveRun => "resolve_run",
    }
);

profile_object!(WorkflowPending {
    kind: WorkflowPendingKind,
    pending_id: CoreId,
    run_id: CoreId,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    reason: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    node_id: Option<WorkflowId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    edge_id: Option<WorkflowId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    attempt_no: Option<u16>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    review_seq: Option<Sequence>,
    actions: Vec<WorkflowAction>,
});

impl WorkflowPending {
    pub(super) fn valid(&self, seq: Sequence) -> bool {
        use WorkflowAction::ResolveRun;
        if self.attempt_no.is_some_and(|n| n > 1024) || self.review_seq.is_some_and(|s| s > seq) {
            return false;
        }
        match self.kind {
            WorkflowPendingKind::LostRun => {
                self.actions == [ResolveRun]
                    && matches!(
                        self.reason.as_deref(),
                        None | Some("" | "lost_run" | "run_unresolved")
                    )
            }
            WorkflowPendingKind::NeedsDecision => {
                if matches!(
                    self.reason.as_deref(),
                    Some(
                        "session_connection_changed"
                            | "runtime_directory_error"
                            | "official_permission_unavailable"
                            | "config_error"
                            | "credential_unavailable"
                            | "model_unavailable"
                            | "unknown_provider"
                            | "unknown_model"
                            | "unknown_role"
                            | "permission_unsupported"
                            | "step_limit_unsupported"
                    )
                ) {
                    return self.node_id.is_some()
                        && self.attempt_no.is_some_and(|n| n > 0)
                        && self.edge_id.is_none()
                        && self.review_seq.is_none()
                        && self.actions == [WorkflowAction::Continue, WorkflowAction::Terminate];
                }
                matches!(
                    self.reason.as_deref(),
                    Some(
                        "total_attempts_exhausted"
                            | "node_retries_exhausted"
                            | "reworks_exhausted"
                            | "no_legal_next"
                            | "no_progress"
                            | "run_cancelled"
                            | "supervisor_request"
                            | "write_unconfirmed"
                    )
                ) && (1..=4).contains(&self.actions.len())
                    && !self.actions.contains(&ResolveRun)
                    && self.actions.iter().collect::<HashSet<_>>().len() == self.actions.len()
            }
        }
    }
}

// Peer errors on this route carry neither template diagnostics nor free text.
// Local transport errors must never be inferred from a peer-provided code.
pub(crate) fn workflow_view_peer_error(mut error: BridgeError) -> BridgeError {
    if !matches!(
        error.code.as_str(),
        "invalid_workspace"
            | "not_found"
            | "cursor_ahead"
            | "cursor_expired"
            | "invalid_cursor"
            | "storage_error"
            | "core_closing"
            | "instance_changed"
            | "receipt_too_large"
            | "invalid_result"
            | "protocol_error"
            | "unsupported_command"
            | "request_id_conflict"
            | "idempotency_full"
    ) {
        error.code = "command_failed".into();
    }
    error.detail = None;
    error.supported_major = None;
    error.diagnostic = None;
    error
}

pub(crate) fn workflow_view_error(error: BridgeError) -> BridgeError {
    match error.code.as_str() {
        "invalid_argument"
        | "not_connected"
        | "closed"
        | "subscription_closed"
        | "transport_error"
        | "slow_consumer"
        | "random_failed" => BridgeError {
            detail: None,
            supported_major: None,
            diagnostic: None,
            ..error
        },
        _ => workflow_view_peer_error(error),
    }
}
