use std::{collections::HashMap, fmt};

use serde::{Deserialize, Deserializer, Serialize, de};

use super::{
    BridgeError, BridgeResult, CoreId, Sequence, WorkflowAction, WorkflowId, deserialize_object,
    present, profiles::profile_object, validate_profile_workspace, workflow_start_error,
    workflow_start_receipt_error,
};
use crate::wire::{Fields, MAX_RECEIPT};

profile_object!(WorkflowDecideParams {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    prompt_language: Option<super::PromptLanguage>,
    workspace: String,
    tree_id: CoreId,
    pending_id: CoreId,
    expected_state_seq: Sequence,
    action: WorkflowAction,
    args: WorkflowDecisionArgs,
});

profile_object!(WorkflowDecisionArgs {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    node_id: Option<WorkflowId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    edge_id: Option<WorkflowId>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    review_seq: Option<Sequence>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    max_total_attempts: Option<u16>,
    #[serde(default, deserialize_with = "limits", skip_serializing_if = "Option::is_none")]
    max_retries: Option<HashMap<WorkflowId, u8>>,
    #[serde(default, deserialize_with = "limits", skip_serializing_if = "Option::is_none")]
    max_reworks: Option<HashMap<WorkflowId, u8>>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    model: Option<String>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    input: Option<String>,
});

// Fields checks each decoded key before insertion, including escaped duplicates.
fn limits<'de, D: Deserializer<'de>>(
    deserializer: D,
) -> Result<Option<HashMap<WorkflowId, u8>>, D::Error> {
    let Fields(fields) = Fields::deserialize(deserializer)?;
    let mut limits = HashMap::new();
    for (id, value) in fields {
        let id = WorkflowId::try_from(id).map_err(de::Error::custom)?;
        let n = serde_json::from_str(value.get()).map_err(de::Error::custom)?;
        limits.insert(id, n);
    }
    Ok(Some(limits))
}

impl WorkflowDecideParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(Some(&self.workspace), None)?;
        let a = &self.args;
        let binding = a.input.is_some() || a.model.is_some();
        let changes = binding
            || a.max_total_attempts.is_some()
            || a.max_retries.is_some()
            || a.max_reworks.is_some();
        let node = a.node_id.is_some();
        let edge = a.edge_id.is_some() || a.review_seq.is_some();
        let valid = match self.action {
            WorkflowAction::Continue | WorkflowAction::Terminate => !node && !edge && !changes,
            WorkflowAction::Redirect => {
                !changes
                    && if node {
                        !edge
                    } else {
                        a.edge_id.is_some()
                            && a.review_seq.is_some_and(|seq| {
                                seq > Sequence::ZERO && seq <= self.expected_state_seq
                            })
                    }
            }
            WorkflowAction::Amend => {
                changes
                    && !edge
                    && node == binding
                    && a.max_total_attempts.is_none_or(|n| (1..=1024).contains(&n))
                    && [&a.max_retries, &a.max_reworks]
                        .into_iter()
                        .flatten()
                        .all(|map| !map.is_empty() && map.values().all(|n| (1..=8).contains(n)))
                    && a.input
                        .as_ref()
                        .is_none_or(|s| !s.trim().is_empty() && s.len() <= 128 << 10)
                    && a.model.as_ref().is_none_or(|s| {
                        s.split_once('/').is_some_and(|(provider, model)| {
                            [provider, model]
                                .into_iter()
                                .all(|part| !part.is_empty() && part.trim() == part)
                        })
                    })
            }
            WorkflowAction::ResolveRun => false,
        };
        if self.expected_state_seq == Sequence::ZERO || !valid {
            return Err(BridgeError::invalid("invalid workflow decision"));
        }
        Ok(())
    }
}

wire_enum!(
    #[derive(Clone, Copy, Serialize)]
    pub enum WorkflowResolutionState {
        Failed => "failed",
        Cancelled => "cancelled",
    }
);

profile_object!(WorkflowResolveRunParams {
    workspace: String,
    tree_id: CoreId,
    run_id: CoreId,
    pending_id: CoreId,
    expected_state_seq: Sequence,
    state: WorkflowResolutionState,
    confirmed: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    terminate: Option<bool>,
});

impl WorkflowResolveRunParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(Some(&self.workspace), None)?;
        if self.expected_state_seq == Sequence::ZERO || !self.confirmed {
            return Err(BridgeError::invalid("invalid workflow resolution"));
        }
        Ok(())
    }
}

profile_object!(WorkflowSupplementParams {
    workspace: String,
    tree_id: CoreId,
    expected_state_seq: Sequence,
    input: String,
});

impl WorkflowSupplementParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(Some(&self.workspace), None)?;
        if self.expected_state_seq == Sequence::ZERO
            || self.input.trim().is_empty()
            || self.input.contains('\0')
            || self.input.len() > 128 << 10
        {
            return Err(BridgeError::invalid("invalid workflow supplement"));
        }
        Ok(())
    }
}

pub(crate) fn workflow_control_receipt_error(error: &BridgeError, frame_size: usize) -> bool {
    workflow_start_receipt_error(error, frame_size)
        || (error.code == "workflow_decision_conflict"
            && frame_size <= MAX_RECEIPT
            && error.diagnostic.is_none()
            && error.detail.is_none())
}

pub(crate) fn workflow_control_error(mut error: BridgeError) -> BridgeError {
    if error.code != "workflow_decision_conflict" {
        return workflow_start_error(error);
    }
    error.detail = None;
    error.supported_major = None;
    error.diagnostic = None;
    error
}
