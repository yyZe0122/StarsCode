use std::{collections::HashSet, fmt};

use serde::{Deserialize, Deserializer, Serialize, de};
use serde_json::value::RawValue;

use super::{
    BridgeError, BridgeResult, CatalogCapabilityState, PreflightBasis, ProfileId, ProfileModality,
    ProfileRef, ProfileRevision, ProfileScope, ProfileState, ProfileWriteRevision,
    ProfilesListParams, SeedAttachment, WORKSPACE_INDEX_LIMIT, deserialize_object, present,
    profile_use_error, profile_use_receipt_error,
    profiles::{WorkflowPreset, blocked_reason, profile_object},
    validate_index_page, validate_profile_workspace,
};
use crate::wire::{MAX_PAYLOAD, MAX_RECEIPT, token};

pub(crate) const MAX_WORKFLOW_BYTES: usize = 128 << 10;

// Both template families use the same identifiers, scope order and exclusive cursor.
pub type WorkflowId = ProfileId;
pub type WorkflowRevision = ProfileRevision;
pub type WorkflowWriteRevision = ProfileWriteRevision;
pub type WorkflowState = ProfileState;
pub type WorkflowsListParams = ProfilesListParams;

profile_object!(
    #[derive(PartialEq, Eq)]
    WorkflowRef {
        scope: ProfileScope,
        workflow_id: WorkflowId,
        revision: WorkflowRevision,
    }
);

profile_object!(WorkflowGetParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workspace: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    scope: Option<ProfileScope>,
    workflow_id: WorkflowId,
});

impl WorkflowGetParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(self.workspace.as_deref(), self.scope)
    }
}

profile_object!(WorkflowSaveParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workspace: Option<String>,
    scope: ProfileScope,
    workflow_id: WorkflowId,
    expected_revision: WorkflowWriteRevision,
    #[serde(deserialize_with = "decode_workflow")]
    workflow: WorkflowV1,
});

profile_object!(WorkflowArchiveParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workspace: Option<String>,
    scope: ProfileScope,
    workflow_id: WorkflowId,
    expected_revision: WorkflowRevision,
});

pub type WorkflowDeleteParams = WorkflowArchiveParams;

impl WorkflowSaveParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(self.workspace.as_deref(), Some(self.scope))?;
        // Check the outgoing declaration too, including callers that constructed
        // it directly. Core checks the graph and pinned profiles under its lock.
        if self.workflow.workflow_id != self.workflow_id
            || !serde_json::to_vec(&self.workflow).is_ok_and(|raw| raw.len() <= MAX_WORKFLOW_BYTES)
        {
            return Err(BridgeError::invalid("invalid workflow save"));
        }
        self.workflow.clone().canonical().map(|_| ())
    }
}

impl WorkflowArchiveParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(self.workspace.as_deref(), Some(self.scope))
    }
}

profile_object!(WorkflowPreflightParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    prompt_language: Option<super::PromptLanguage>,
    workspace: String,
    workflow_ref: WorkflowRef,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    main_model: Option<String>,
});

// Match workflow.ValidModel for both template keys and launch overrides.
pub(super) fn valid_model(reference: &str) -> bool {
    reference.split_once('/').is_some_and(|(provider, key)| {
        !provider.is_empty()
            && provider.trim() == provider
            && !key.is_empty()
            && key.trim() == key
            && !key.starts_with('/')
    }) && !reference.contains(['\\', '{', '}'])
        && !reference.contains(":/")
        && !reference.split('/').any(|part| part == "..")
        && !reference.chars().any(char::is_control)
}

fn validate_launch(workspace: &str, main_model: Option<&str>) -> BridgeResult<()> {
    validate_profile_workspace(Some(workspace), None)?;
    if !main_model.is_none_or(valid_model) {
        return Err(BridgeError::invalid("invalid workflow main model"));
    }
    Ok(())
}

impl WorkflowPreflightParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_launch(&self.workspace, self.main_model.as_deref())
    }
}

profile_object!(WorkflowStartParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    prompt_language: Option<super::PromptLanguage>,
    workspace: String,
    workflow_ref: WorkflowRef,
    input: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    main_model: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    seed_attachment: Option<SeedAttachment>,
    // Local guard from the effective graph, never an IPC argument.
    #[serde(skip)]
    requires_image_output: bool,
});

profile_object!(WorkflowLaunch {
    params: WorkflowStartParams,
    requires_image_output: bool,
});

impl WorkflowStartParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_launch(&self.workspace, self.main_model.as_deref())?;
        // Test Unicode whitespace without changing the submitted bytes.
        if self.input.len() > MAX_PAYLOAD || self.input.trim().is_empty() {
            return Err(BridgeError::invalid("invalid workflow input"));
        }
        Ok(())
    }
}

profile_object!(WorkflowsListResult {
    workflows: Vec<WorkflowSummary>,
    truncated: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    next_after_id: Option<WorkflowId>,
});

profile_object!(WorkflowSummary {
    workflow_id: WorkflowId,
    display_name: String,
    scope: ProfileScope,
    revision: WorkflowRevision,
    state: WorkflowState,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    shadows: Option<Vec<ProfileScope>>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    shadowed_by: Option<ProfileScope>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    diagnostic: Option<WorkflowDiagnostic>,
});

impl WorkflowSummary {
    fn valid_layers(&self) -> bool {
        match (&self.shadows, self.shadowed_by) {
            (None, None) => true,
            (None, Some(winner)) => self.state == WorkflowState::Active && winner > self.scope,
            (Some(lower), None) => {
                self.state == WorkflowState::Active
                    && lower.last().is_some_and(|&scope| scope < self.scope)
                    && lower.windows(2).all(|pair| pair[0] < pair[1])
            }
            (Some(_), Some(_)) => false,
        }
    }
}

impl WorkflowsListResult {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        let mut last = "";
        for row in &self.workflows {
            if row.workflow_id.as_str() <= last
                || row.display_name.trim().is_empty()
                || !row.valid_layers()
            {
                return Err(BridgeError::protocol("invalid workflow summary"));
            }
            last = row.workflow_id.as_str();
        }
        validate_index_page(
            self.workflows.len(),
            self.truncated,
            last,
            self.next_after_id.as_ref().map(WorkflowId::as_str),
        )
    }

    pub(crate) fn matches(&self, params: &WorkflowsListParams) -> bool {
        self.workflows.len() <= params.limit.unwrap_or(WORKSPACE_INDEX_LIMIT)
            && self.workflows.iter().all(|row| {
                params
                    .after_id
                    .as_ref()
                    .is_none_or(|id| row.workflow_id.as_str() > id.as_str())
                    && match params.scope {
                        Some(scope) => row.scope == scope,
                        None => row.state == WorkflowState::Active && row.shadowed_by.is_none(),
                    }
            })
    }
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorkflowNodeKind {
        Star => "star",
        Planet => "planet",
        HumanGate => "human_gate",
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorkflowEdgeKind {
        Delegate => "delegate",
        Precedes => "precedes",
        Artifact => "artifact",
        Rework => "rework",
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorkflowTrigger {
        ChangesRequested => "changes_requested",
    }
);

// Field order is part of the Go revision. Physical reads can include a graph
// with invalid budgets, duplicate IDs or missing references for repair.
profile_object!(WorkflowV1 {
    schema_version: u8,
    workflow_id: WorkflowId,
    display_name: String,
    state: WorkflowState,
    nodes: Vec<WorkflowNode>,
    edges: Vec<WorkflowEdge>,
    terminal_ids: Vec<WorkflowId>,
    limits: WorkflowLimits,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    workflow_preset: Option<WorkflowPreset>,
});

profile_object!(WorkflowNode {
    node_id: WorkflowId,
    kind: WorkflowNodeKind,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    profile_ref: Option<ProfileRef>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    model: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    required: Option<bool>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    max_retries: Option<i64>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    inputs: Vec<WorkflowPort>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    outputs: Vec<WorkflowPort>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    layout: Option<WorkflowLayout>,
});

impl WorkflowNode {
    pub(super) fn valid_model(&self) -> bool {
        self.model
            .as_deref()
            .is_none_or(|model| self.kind != WorkflowNodeKind::HumanGate && valid_model(model))
    }
}

profile_object!(WorkflowPort {
    port_id: WorkflowId,
    type_id: WorkflowId,
    modality: ProfileModality,
});

profile_object!(WorkflowLayout {
    // The wire format bounds each coordinate to the full signed 16-bit range.
    x: i16,
    y: i16,
});

profile_object!(WorkflowEdge {
    edge_id: WorkflowId,
    kind: WorkflowEdgeKind,
    from: WorkflowId,
    to: WorkflowId,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    output_port: Option<WorkflowId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    input_port: Option<WorkflowId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    on: Option<WorkflowTrigger>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    max_reworks: Option<i64>,
});

profile_object!(WorkflowLimits {
    default_node_retries: i64,
    max_reworks_per_edge: i64,
    max_total_attempts: i64,
});

// Read and save must measure the original nested object before serde can
// discard whitespace, escapes or repeated fields through a JSON value map.
fn decode_workflow<'de, D: Deserializer<'de>>(deserializer: D) -> Result<WorkflowV1, D::Error> {
    let raw = Box::<RawValue>::deserialize(deserializer)?;
    if raw.get().len() > MAX_WORKFLOW_BYTES {
        return Err(de::Error::custom("workflow exceeds 128 KiB"));
    }
    serde_json::from_str(raw.get()).map_err(|_| de::Error::custom("invalid workflow declaration"))
}

impl WorkflowV1 {
    pub(crate) fn canonical(&mut self) -> BridgeResult<String> {
        let invalid = || BridgeError::invalid("invalid workflow declaration");
        if self.schema_version != 1
            || self.display_name.trim().is_empty()
            || self.nodes.len() > 64
            || self.edges.len() > 256
        {
            return Err(invalid());
        }
        for node in &mut self.nodes {
            if !node.valid_model() {
                return Err(invalid());
            }
            if node.kind != WorkflowNodeKind::Star {
                node.required.get_or_insert(true);
            }
            if node.kind == WorkflowNodeKind::Planet {
                node.max_retries
                    .get_or_insert(self.limits.default_node_retries);
            }
            for ports in [&mut node.inputs, &mut node.outputs] {
                ports.sort_by(|a, b| a.port_id.as_str().cmp(b.port_id.as_str()));
            }
        }
        for edge in &mut self.edges {
            // Go rejects an explicit count on other edge kinds even when
            // zero, then omits a zero rework count from the canonical JSON.
            if edge.max_reworks.is_some() && edge.kind != WorkflowEdgeKind::Rework {
                return Err(invalid());
            }
            if edge.max_reworks == Some(0) {
                edge.max_reworks = None;
            }
        }
        self.nodes
            .sort_by(|a, b| a.node_id.as_str().cmp(b.node_id.as_str()));
        self.edges
            .sort_by(|a, b| a.edge_id.as_str().cmp(b.edge_id.as_str()));
        self.terminal_ids.sort_by(|a, b| a.as_str().cmp(b.as_str()));

        // Match encoding/json's HTML and JavaScript string escaping.
        let mut json = serde_json::to_string(self).map_err(|_| invalid())?;
        for (ch, escape) in [
            ('&', "\\u0026"),
            ('<', "\\u003c"),
            ('>', "\\u003e"),
            ('\u{2028}', "\\u2028"),
            ('\u{2029}', "\\u2029"),
        ] {
            if json.contains(ch) {
                json = json.replace(ch, escape);
            }
        }
        if json.len() > MAX_WORKFLOW_BYTES {
            return Err(invalid());
        }
        Ok(json)
    }
}

#[cfg(windows)]
pub(crate) fn workflow_revision(canonical: &str) -> String {
    use sha2::{Digest, Sha256};
    super::lower_hex(&Sha256::digest(canonical.as_bytes()))
}

profile_object!(WorkflowGetResult {
    scope: ProfileScope,
    revision: WorkflowRevision,
    #[serde(deserialize_with = "decode_workflow")]
    workflow: WorkflowV1,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    diagnostic: Option<WorkflowDiagnostic>,
});

impl WorkflowGetResult {
    pub(crate) fn validate(&mut self) -> BridgeResult<()> {
        let _canonical = self
            .workflow
            .canonical()
            .map_err(|_| BridgeError::protocol("invalid workflow declaration"))?;
        // SHA-256 and the desktop client are Windows-only.
        #[cfg(windows)]
        if workflow_revision(&_canonical) != self.revision.as_str() {
            return Err(BridgeError::protocol("workflow revision mismatch"));
        }
        Ok(())
    }

    pub(crate) fn matches(&self, params: &WorkflowGetParams) -> bool {
        self.workflow.workflow_id == params.workflow_id
            && match params.scope {
                Some(scope) => self.scope == scope,
                None => self.workflow.state == WorkflowState::Active,
            }
    }
}

profile_object!(WorkflowWriteReceipt {
    scope: ProfileScope,
    workflow_id: WorkflowId,
    revision: WorkflowWriteRevision,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    state: Option<WorkflowState>,
});

impl WorkflowWriteReceipt {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if (self.revision.as_str() == "absent") != self.state.is_none() {
            return Err(BridgeError::protocol("invalid workflow write receipt"));
        }
        Ok(())
    }

    pub(crate) fn matches_save(&self, params: &WorkflowSaveParams) -> bool {
        if self.scope != params.scope
            || self.workflow_id != params.workflow_id
            || self.state != Some(params.workflow.state)
        {
            return false;
        }
        // Only the Windows desktop has SHA-256 and can accept a save receipt.
        #[cfg(windows)]
        {
            params
                .workflow
                .clone()
                .canonical()
                .is_ok_and(|json| workflow_revision(&json) == self.revision.as_str())
        }
        #[cfg(not(windows))]
        {
            false
        }
    }

    pub(crate) fn matches_withdrawal(
        &self,
        params: &WorkflowArchiveParams,
        state: Option<WorkflowState>,
    ) -> bool {
        // Decoding ties an absent revision to a missing state. Archive returns
        // the new hash of the archived file, whose contents remain in Core.
        self.scope == params.scope && self.workflow_id == params.workflow_id && self.state == state
    }
}

profile_object!(WorkflowPreflightResult {
    workflow_ref: WorkflowRef,
    basis: PreflightBasis,
    nodes: Vec<WorkflowNodePreflight>,
});

profile_object!(WorkflowNodePreflight {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    failure: Option<super::Failure>,
    node_id: WorkflowId,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    driver: Option<String>,
    state: CatalogCapabilityState,
    reason: String,
});

impl WorkflowNodePreflight {
    fn valid(&self) -> bool {
        use CatalogCapabilityState::*;
        if self.failure.is_some() && !matches!(self.state, Blocked)
            || self.driver.as_deref().is_some_and(|id| !token(id))
        {
            return false;
        }
        match (self.state, self.reason.as_str()) {
            (Allowed, "supported") => self.driver.is_some(),
            (Conditional, "human_approval_required") => self.driver.is_none(),
            (
                Conditional,
                "parent_call_required" | "worktree_check_required" | "parent_permission_narrowed",
            ) => true,
            (
                Blocked,
                "profile_conflict"
                | "star_task_missing"
                | "task_disabled"
                | "host_tasks_unsupported"
                | "parent_delegation_blocked",
            ) => true,
            (Blocked, reason) => blocked_reason(reason),
            _ => false,
        }
    }
}

impl WorkflowPreflightResult {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        let mut seen = HashSet::new();
        if !(1..=64).contains(&self.nodes.len())
            || self
                .nodes
                .iter()
                .any(|node| !seen.insert(&node.node_id) || !node.valid())
        {
            return Err(BridgeError::protocol("invalid workflow preflight"));
        }
        Ok(())
    }
}

#[test]
fn workflow_preflight_reasons_are_scoped_to_their_state() {
    let row = |state: &str, reason: &str| {
        let node: WorkflowNodePreflight = serde_json::from_value(serde_json::json!({
            "node_id": "stage", "driver": "native", "state": state, "reason": reason
        }))
        .unwrap();
        node.valid()
    };
    for reason in [
        "star_task_missing",
        "task_disabled",
        "host_tasks_unsupported",
        "parent_delegation_blocked",
        "tree_depth_limit",
        "tree_node_limit",
    ] {
        assert!(row("blocked", reason));
        assert!(!row("conditional", reason));
    }
    assert!(row("conditional", "parent_permission_narrowed"));
    assert!(!row("blocked", "parent_permission_narrowed"));
    assert!(!row("blocked", "unknown_reason"));
    assert!(!blocked_reason("star_task_missing"));
}

// Keep peer codes separate from local connection and argument failures.
pub(crate) fn workflow_peer_code(code: &str) -> bool {
    matches!(
        code,
        "invalid_workspace"
            | "not_found"
            | "storage_error"
            | "core_closing"
            | "workflow_invalid"
            | "workflow_conflict"
            | "workflow_unsafe"
            | "workflow_io_error"
            | "protocol_error"
            | "unsupported_command"
            | "instance_changed"
            | "request_id_conflict"
            | "idempotency_full"
            | "receipt_too_large"
            | "invalid_result"
            | "run_unresolved"
            | "command_failed"
    )
}

// An error frame has no method. Apply the receipt limit only after routing
// the original frame to a pending workflow write, before sanitizing its code.
pub(crate) fn workflow_receipt_error(error: &BridgeError, frame_size: usize) -> bool {
    frame_size <= MAX_RECEIPT
        && error.detail.is_none()
        && error.supported_major.is_none()
        && (error.diagnostic.is_none() || error.code == "workflow_invalid")
        && workflow_peer_code(&error.code)
}

// A start has the admission errors of a profile turn plus workflow errors.
// Template diagnostics are never part of a start receipt.
pub(crate) fn workflow_start_receipt_error(error: &BridgeError, frame_size: usize) -> bool {
    frame_size <= MAX_RECEIPT
        && error.diagnostic.is_none()
        && error.detail.is_none()
        && error.supported_major.is_none()
        && (workflow_peer_code(&error.code)
            || profile_use_receipt_error(&error.code)
            || error.code == "invalid_media")
}

pub(crate) fn workflow_start_error(mut error: BridgeError) -> BridgeError {
    error.diagnostic = None;
    if workflow_peer_code(&error.code) {
        workflow_peer_error(error)
    } else {
        profile_use_error(error)
    }
}

// Only the router can establish ownership of an incoming diagnostic.
pub(crate) fn workflow_peer_error(mut error: BridgeError) -> BridgeError {
    error.detail = None;
    error.supported_major = None;
    if error.code != "workflow_invalid" || error.request_id.is_none() {
        error.diagnostic = None;
    }
    if !workflow_peer_code(&error.code) {
        error.code = "command_failed".into();
    }
    error
}

pub(crate) fn workflow_error(error: BridgeError) -> BridgeError {
    match error.code.as_str() {
        "invalid_argument" | "not_connected" | "closed" | "transport_error" | "slow_consumer"
        | "random_failed" => BridgeError {
            detail: None,
            supported_major: None,
            diagnostic: None,
            ..error
        },
        _ => workflow_peer_error(error),
    }
}

// The same closed diagnostic is accepted on summaries, details and a routed
// workflow_invalid error. Never forward a parser message or the rejected value.
#[derive(Clone, PartialEq, Eq, Serialize)]
pub struct WorkflowDiagnostic {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub node_id: Option<WorkflowId>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub edge_id: Option<WorkflowId>,
    pub field: WorkflowDiagnosticField,
    pub reason: WorkflowDiagnosticReason,
}

impl fmt::Debug for WorkflowDiagnostic {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("WorkflowDiagnostic").finish_non_exhaustive()
    }
}

impl<'de> Deserialize<'de> for WorkflowDiagnostic {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        #[derive(Deserialize)]
        #[serde(deny_unknown_fields)]
        struct Fields {
            #[serde(default, deserialize_with = "present")]
            node_id: Option<WorkflowId>,
            #[serde(default, deserialize_with = "present")]
            edge_id: Option<WorkflowId>,
            field: WorkflowDiagnosticField,
            reason: WorkflowDiagnosticReason,
        }
        let invalid = || <D::Error as de::Error>::custom("invalid workflow diagnostic");
        let fields: Fields = deserialize_object(deserializer).map_err(|_| invalid())?;
        if fields.node_id.is_some() && fields.edge_id.is_some() {
            return Err(invalid());
        }
        Ok(Self {
            node_id: fields.node_id,
            edge_id: fields.edge_id,
            field: fields.field,
            reason: fields.reason,
        })
    }
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorkflowDiagnosticField {
        Workflow => "workflow",
        Object => "object",
        SchemaVersion => "schema_version",
        WorkflowId => "workflow_id",
        DisplayName => "display_name",
        State => "state",
        Nodes => "nodes",
        Edges => "edges",
        TerminalIds => "terminal_ids",
        Limits => "limits",
        DefaultNodeRetries => "default_node_retries",
        MaxReworksPerEdge => "max_reworks_per_edge",
        MaxTotalAttempts => "max_total_attempts",
        NodeId => "node_id",
        Kind => "kind",
        ProfileRef => "profile_ref",
        Model => "model",
        Required => "required",
        MaxRetries => "max_retries",
        Inputs => "inputs",
        Outputs => "outputs",
        Layout => "layout",
        X => "x",
        Y => "y",
        Star => "star",
        HumanGate => "human_gate",
        Ports => "ports",
        PortId => "port_id",
        TypeId => "type_id",
        Modality => "modality",
        EdgeId => "edge_id",
        From => "from",
        To => "to",
        Endpoints => "endpoints",
        OutputPort => "output_port",
        InputPort => "input_port",
        On => "on",
        MaxReworks => "max_reworks",
        Delegate => "delegate",
        Rework => "rework",
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorkflowDiagnosticReason {
        ProfileConflict => "profile_conflict",
        ProfileKind => "expected an active profile of the same kind",
        InputModality => "profile does not accept this modality",
        OutputModality => "profile does not produce this modality",
        BudgetOutOfRange => "budget out of range",
        DuplicateNode => "duplicate node",
        ProfileRequirement => "only stars and planets require a profile",
        MultipleStars => "multiple stars",
        StarFields => "cannot declare required, retries or inputs",
        GateFields => "cannot declare retries or outputs",
        DuplicatePort => "duplicate port",
        StarAndPlanets => "expected one star and at least one planet",
        DuplicateEdge => "duplicate edge",
        InvalidEndpoint => "missing or forbidden endpoint",
        ArtifactPorts => "only artifact edges connect ports",
        ReworkFields => "only rework edges have a trigger or budget",
        InvalidDelegation => "expected one delegation from the star per planet",
        InvalidArtifact => "expected matching output and unconnected input",
        InvalidRework => "invalid endpoints or trigger",
        DuplicateRework => "duplicate rework",
        MissingDelegation => "missing delegation",
        MissingProducer => "missing producer",
        MissingTerminal => "missing terminal",
        InvalidTerminal => "expected a distinct non-star sink",
        Cycle => "cycle outside rework edges",
        StrictPredecessor => "expected a strict predecessor",
        Unreachable => "unreachable from star",
        NoTerminalPath => "no path to a terminal",
        InsufficientAttempts => "cannot cover the required stages",
        ProjectGraph => "project changes the host graph",
        ProjectBudget => "project raises a budget",
        ProjectNode => "project changes a node or raises retries",
        ProjectEdge => "project changes an edge or raises reworks",
        InvalidDocument => "expected one UTF-8 object within 128 KiB",
        InvalidUnicode => "invalid Unicode escape",
        ExpectedObject => "expected an object",
        ExpectedField => "expected a field name",
        UnknownOrRepeatedField => "unknown or repeated field",
        EmptyValue => "expected a non-empty value",
        InvalidValue => "invalid value",
        MissingField => "missing field",
        ReworkBudget => "only a rework edge has a budget",
        NormalizedSize => "normalized JSON exceeds 128 KiB",
        ExpectedVersion => "expected version 1",
        InvalidIdentifier => "invalid identifier",
        InvalidName => "invalid name",
        InvalidState => "invalid state",
        NodeLimit => "expected at most 64 nodes",
        EdgeLimit => "expected at most 256 edges",
        InvalidNodeKind => "invalid node kind",
        InvalidReference => "invalid reference",
        CoordinateOutOfRange => "coordinate out of range",
        InvalidPort => "invalid port declaration",
        InvalidEdgeKind => "invalid edge kind",
        InvalidTrigger => "invalid trigger",
    }
);
