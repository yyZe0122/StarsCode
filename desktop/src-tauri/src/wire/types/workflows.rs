use std::{collections::HashSet, fmt};

use serde::{Deserialize, Deserializer, Serialize, de};
use serde_json::value::RawValue;

use super::{
    BridgeError, BridgeResult, CatalogCapabilityState, PreflightBasis, ProfileId, ProfileModality,
    ProfileMode, ProfilePermission, ProfileRef, ProfileRevision, ProfileScope, ProfileState,
    ProfileWriteRevision, ProfilesListParams, SeedAttachment, WORKSPACE_INDEX_LIMIT,
    deserialize_object, present, profile_use_error, profile_use_receipt_error,
    profiles::{WorkflowPreset, blocked_reason, profile_object},
    validate_index_page, validate_profile_workspace,
};
use crate::wire::{MAX_RECEIPT, generated::MAX_INPUT_BYTES, token};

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
        if self.workflow.workflow_id != self.workflow_id
            || !self.workflow.valid_shape()
            || !serde_json::to_vec(&self.workflow).is_ok_and(|raw| raw.len() <= MAX_WORKFLOW_BYTES)
        {
            return Err(BridgeError::invalid("invalid workflow save"));
        }
        Ok(())
    }
}

impl WorkflowArchiveParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(self.workspace.as_deref(), Some(self.scope))
    }
}

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorkflowIntent {
        StrictReadOnly => "strict_read_only",
        PreferReadOnly => "prefer_read_only",
        Execute => "execute",
    }
);

profile_object!(WorkflowPermissionIntent {
    node_id: WorkflowId,
    intent: WorkflowIntent,
});

profile_object!(WorkflowPreflightParams {
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    include_budget: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    prompt_language: Option<super::PromptLanguage>,
    workspace: String,
    workflow_ref: WorkflowRef,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    main_model: Option<String>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    permission_intents: Vec<WorkflowPermissionIntent>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    review_sharing: bool,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    share_task_reports: bool,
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

fn validate_launch(
    workspace: &str,
    main_model: Option<&str>,
    intents: &[WorkflowPermissionIntent],
) -> BridgeResult<()> {
    validate_profile_workspace(Some(workspace), None)?;
    if !main_model.is_none_or(valid_model) {
        return Err(BridgeError::invalid("invalid workflow main model"));
    }
    let mut seen = HashSet::new();
    if intents.len() > 64 || intents.iter().any(|i| !seen.insert(&i.node_id)) {
        return Err(BridgeError::invalid("invalid workflow permission intents"));
    }
    Ok(())
}

impl WorkflowPreflightParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_launch(
            &self.workspace,
            self.main_model.as_deref(),
            &self.permission_intents,
        )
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
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    permission_intents: Vec<WorkflowPermissionIntent>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    review_sharing: bool,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    share_task_reports: bool,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    strict_acceptance: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    accepted_permission_digest: Option<ProfileRevision>,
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
        validate_launch(
            &self.workspace,
            self.main_model.as_deref(),
            &self.permission_intents,
        )?;
        // Test Unicode whitespace without changing the submitted bytes.
        if self.input.len() > MAX_INPUT_BYTES || self.input.trim().is_empty() {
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

// Core alone normalizes graphs and assigns revisions. Physical reads may
// include graphs that need repair.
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
    let invalid = || de::Error::custom("invalid workflow declaration");
    let workflow: WorkflowV1 = serde_json::from_str(raw.get()).map_err(|_| invalid())?;
    if !workflow.valid_shape() {
        return Err(invalid());
    }
    Ok(workflow)
}

impl WorkflowV1 {
    fn valid_shape(&self) -> bool {
        self.schema_version == 1
            && !self.display_name.trim().is_empty()
            && self.nodes.len() <= 64
            && self.edges.len() <= 256
    }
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
        self.scope == params.scope
            && self.workflow_id == params.workflow_id
            && self.state == Some(params.workflow.state)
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
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    permission_plan: Option<WorkflowPermissionPlan>,
});

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorkflowReadOnly {
        Enforced => "enforced",
        Instruction => "instruction",
        None => "none",
    }
);

profile_object!(WorkflowPermissionPlan {
    digest: ProfileRevision,
    share_scope: ProfileRevision,
    requires_confirmation: bool,
    share_task_reports: bool,
    nodes: Vec<WorkflowNodePermission>,
});

profile_object!(WorkflowNodePermission {
    node_id: WorkflowId,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    intent: Option<WorkflowIntent>,
    driver: String,
    model: String,
    mode: ProfileMode,
    permissions: Vec<ProfilePermission>,
    added_permissions: Vec<ProfilePermission>,
    read_only: WorkflowReadOnly,
});

impl WorkflowPermissionPlan {
    fn valid(&self, rows: &[WorkflowNodePreflight]) -> bool {
        use ProfilePermission::{FileWrite, Mcp, Shell, Task};
        let Some(root) = self.nodes.iter().find(|n| n.permissions.contains(&Task)) else {
            return false;
        };
        let effects = [FileWrite, Mcp, Shell, Task];
        let ordered = |v: &[ProfilePermission]| effects.iter().filter(|e| v.contains(e)).eq(v);
        let official_child = self.nodes.iter().any(|n| {
            matches!(n.driver.as_str(), "codex" | "claude") && !n.permissions.contains(&Task)
        });
        let mut nodes = self.nodes.iter();
        let mut roots = 0;
        for row in rows
            .iter()
            .filter(|r| r.reason != "human_approval_required")
        {
            let Some(n) = nodes.next() else { return false };
            let star = row.state == CatalogCapabilityState::Allowed;
            roots += usize::from(star);
            let official = matches!(n.driver.as_str(), "codex" | "claude");
            let parent_grant = star
                && n.driver == "native"
                && n.intent == Some(WorkflowIntent::Execute)
                && official_child;
            if row.state == CatalogCapabilityState::Blocked
                || n.node_id != row.node_id
                || row.driver.as_ref() != Some(&n.driver)
                || !official && n.driver != "native"
                || !valid_model(&n.model)
                || star != n.permissions.contains(&Task)
                || !ordered(&n.permissions)
                || !ordered(&n.added_permissions)
                || n.permissions.iter().any(|e| !root.permissions.contains(e))
                || n.added_permissions
                    .iter()
                    .any(|e| *e == Task || !n.permissions.contains(e))
                || !n.added_permissions.is_empty()
                    && ((!official && !parent_grant)
                        || n.intent.is_none()
                        || n.mode != ProfileMode::Agent)
            {
                return false;
            }
            let read_only = match n.mode {
                ProfileMode::Plan => {
                    if official || n.permissions.iter().any(|e| *e != Task) {
                        return false;
                    }
                    WorkflowReadOnly::Enforced
                }
                ProfileMode::Agent => {
                    if n.intent == Some(WorkflowIntent::StrictReadOnly)
                        || official && !effects[..3].iter().all(|e| n.permissions.contains(e))
                    {
                        return false;
                    }
                    if n.intent == Some(WorkflowIntent::PreferReadOnly) {
                        if !official {
                            return false;
                        }
                        WorkflowReadOnly::Instruction
                    } else {
                        WorkflowReadOnly::None
                    }
                }
            };
            if n.read_only != read_only {
                return false;
            }
        }
        roots == 1
            && nodes.next().is_none()
            && self.requires_confirmation
                == self.nodes.iter().any(|n| !n.added_permissions.is_empty())
    }
}

profile_object!(WorkflowNodePreflight {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    budget: Option<super::ModelBudget>,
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
            || self.budget.as_ref().is_some_and(|b| {
                !b.valid() || matches!(self.state, Blocked) || self.driver.as_deref() != Some("native")
            })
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
    pub(crate) fn matches(&self, request: &WorkflowPreflightParams) -> bool {
        if self.workflow_ref != request.workflow_ref
            || !request.include_budget && self.nodes.iter().any(|node| node.budget.is_some())
        {
            return false;
        }
        let requested = request.review_sharing
            || !request.permission_intents.is_empty()
            || request.share_task_reports;
        let Some(plan) = &self.permission_plan else {
            return !requested
                || self
                    .nodes
                    .iter()
                    .any(|n| n.state == CatalogCapabilityState::Blocked);
        };
        requested
            && plan.share_task_reports == request.share_task_reports
            && plan.nodes.iter().filter(|n| n.intent.is_some()).count()
                == request.permission_intents.len()
            && plan.nodes.iter().all(|n| {
                request
                    .permission_intents
                    .iter()
                    .find(|i| i.node_id == n.node_id)
                    .map(|i| i.intent)
                    == n.intent
                    && (!n.permissions.contains(&ProfilePermission::Task)
                        || request
                            .main_model
                            .as_ref()
                            .is_none_or(|model| *model == n.model))
            })
    }

    pub(crate) fn validate(&self) -> BridgeResult<()> {
        let mut seen = HashSet::new();
        if !(1..=64).contains(&self.nodes.len())
            || self
                .permission_plan
                .as_ref()
                .is_some_and(|plan| !plan.valid(&self.nodes))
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
fn workflow_permission_scope_is_strict_and_bound_to_request() {
    use serde_json::{Value, from_value, json};
    let reference = json!({"workflow_id":"chain","scope":"global","revision":"a".repeat(64)});
    let intent = json!({"node_id":"star","intent":"prefer_read_only"});
    let request = json!({
        "workspace":std::env::temp_dir(),"workflow_ref":reference,"permission_intents":[intent],
        "share_task_reports":true,"main_model":"work/model"
    });
    let params: WorkflowPreflightParams = from_value(request.clone()).unwrap();
    params.validate().unwrap();
    let mut duplicate = request.clone();
    duplicate["permission_intents"] = json!([intent, intent]);
    assert!(
        from_value::<WorkflowPreflightParams>(duplicate)
            .unwrap()
            .validate()
            .is_err()
    );
    for invalid in [
        Value::Null,
        json!([{"node_id":"star","intent":"unknown"}]),
        json!([{"node_id":"star","intent":"execute","extra":true}]),
    ] {
        let mut bad = request.clone();
        bad["permission_intents"] = invalid;
        assert!(from_value::<WorkflowPreflightParams>(bad).is_err());
    }
    let mut start = request;
    start["strict_acceptance"] = json!(true);
    assert!(from_value::<WorkflowPreflightParams>(start.clone()).is_err());
    start["input"] = json!("run");
    start["accepted_permission_digest"] = json!("a".repeat(64));
    let launch = from_value::<WorkflowStartParams>(start.clone()).unwrap();
    launch.validate().unwrap();
    assert_eq!(json!(launch)["strict_acceptance"], json!(true));
    start["accepted_permission_digest"] = json!("invalid");
    assert!(from_value::<WorkflowStartParams>(start).is_err());
    let reply = json!({
        "workflow_ref":reference,"basis":"prospective",
        "nodes":[{"node_id":"star","driver":"claude","state":"allowed","reason":"supported"}],
        "permission_plan":{"digest":"b".repeat(64),"share_scope":"c".repeat(64),"requires_confirmation":true,"share_task_reports":true,
            "nodes":[{"node_id":"star","driver":"claude","model":"work/model","intent":"prefer_read_only",
                "mode":"agent","permissions":["file_write","mcp","shell","task"],
                "added_permissions":["mcp"],"read_only":"instruction"}]}
    });
    let accepts = |value| {
        from_value::<WorkflowPreflightResult>(value)
            .is_ok_and(|result| result.validate().is_ok() && result.matches(&params))
    };
    assert!(accepts(reply.clone()));
    let mut unknown = reply.clone();
    unknown["nodes"][0]["driver"] = json!("other");
    unknown["permission_plan"]["nodes"][0]["driver"] = json!("other");
    assert!(!accepts(unknown));
    for (path, value) in [
        ("/permission_plan/requires_confirmation", json!(false)),
        ("/permission_plan/share_task_reports", json!(false)),
        ("/permission_plan/nodes/0/read_only", json!("enforced")),
        ("/permission_plan/nodes/0/model", json!("other/model")),
        (
            "/permission_plan/nodes/0/added_permissions",
            json!(["task"]),
        ),
        ("/permission_plan/nodes/0/intent", json!("execute")),
        (
            "/permission_plan/nodes/0/permissions",
            json!(["task", "task"]),
        ),
        ("/permission_plan/digest", Value::Null),
        ("/permission_plan/share_scope", json!("invalid")),
    ] {
        let mut bad = reply.clone();
        *bad.pointer_mut(path).unwrap() = value;
        assert!(!accepts(bad), "{path}");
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
            | "invalid_selection"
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
