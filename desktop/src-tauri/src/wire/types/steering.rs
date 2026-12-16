use std::{collections::HashSet, fmt};

use serde::{Deserialize, Deserializer, Serialize, de};

use super::{
    BridgeError, BridgeResult, Capability, CoreId, HistoryInput, RequestId, Sequence,
    deserialize_object, history::INLINE_BYTES, history_error, present, profiles::profile_object,
};

pub(crate) const STEERING_CAPABILITIES: &[Capability] = &[
    Capability::TurnSteering,
    Capability::RootHistory,
    Capability::TaskHistory,
];

profile_object!(SteerTurnParams {
    workspace: String,
    tree_id: CoreId,
    run_id: CoreId,
    start_seq: Sequence,
    binding_seq: Sequence,
    input: String,
});

impl SteerTurnParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.workspace.trim().is_empty()
            || self.start_seq == Sequence::ZERO
            || self.binding_seq == Sequence::ZERO
            || self.input.trim().is_empty()
            || self.input.len() > INLINE_BYTES
        {
            return Err(BridgeError::invalid("invalid steering request"));
        }
        Ok(())
    }
}

profile_object!(WithdrawSteerParams {
    workspace: String,
    tree_id: CoreId,
    run_id: CoreId,
    steer_id: RequestId,
});
profile_object!(
    GetTurnSteersParams {
        workspace: String,
        tree_id: CoreId,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        run_id: Option<CoreId>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        steer_id: Option<RequestId>,
    }
);

wire_object!(
    pub struct SteerTurnResult {
        steer_id: RequestId,
        queued_seq: Sequence,
    }
);

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum SteerMode {
        Live => "live",
        Queue => "queue",
        Disabled => "disabled",
    }
);
wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum SteerState {
        Queued => "queued",
        Sending => "sending",
        Deferred => "deferred",
        Applied => "applied",
        Unknown => "unknown",
        Held => "held",
        Withdrawn => "withdrawn",
        Continued => "continued",
    }
);

profile_object!(
    SteerItem {
        steer_id: RequestId,
        queued_seq: Sequence,
        updated_seq: Sequence,
        state: SteerState,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        target_run_id: Option<CoreId>,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        input: Option<HistoryInput>,
    }
);
profile_object!(
    TurnSteersResult {
        head_seq: Sequence,
        run_id: CoreId,
        start_seq: Sequence,
        binding_seq: Sequence,
        mode: SteerMode,
        items: Vec<SteerItem>,
    }
);

impl TurnSteersResult {
    pub(crate) fn valid(&self) -> bool {
        let mut ids = HashSet::new();
        let mut previous = self.start_seq;
        self.start_seq > Sequence::ZERO
            && self.start_seq <= self.head_seq
            && self.binding_seq > Sequence::ZERO
            && self.binding_seq <= self.head_seq
            && self.items.len() <= 16
            && self.items.iter().all(|item| {
                let ordered = item.queued_seq > previous;
                previous = item.queued_seq;
                ordered
                    && ids.insert(&item.steer_id)
                    && item.queued_seq <= item.updated_seq
                    && item.updated_seq <= self.head_seq
                    && item.input.as_ref().is_none_or(HistoryInput::valid_steer)
                    && (item.state == SteerState::Continued) == item.target_run_id.is_some()
                    && item.target_run_id.as_ref() != Some(&self.run_id)
            })
    }

    pub(crate) fn matches(&self, params: &GetTurnSteersParams) -> bool {
        params.run_id.as_ref().is_none_or(|id| *id == self.run_id)
            && params.steer_id.as_ref().is_none_or(|id| {
                self.items.is_empty() || self.items.len() == 1 && self.items[0].steer_id == *id
            })
    }
}

pub(crate) fn steer_receipt_error(code: &str) -> bool {
    matches!(
        code,
        "steer_stale"
            | "steer_full"
            | "steer_not_withdrawable"
            | "invalid_input"
            | "request_id_conflict"
            | "not_found"
            | "invalid_workspace"
            | "unsupported_session"
            | "unsupported_command"
            | "core_closing"
    )
}

pub(crate) fn steering_error(mut error: BridgeError) -> BridgeError {
    error.diagnostic = None;
    error.supported_major = None;
    error.detail = None;
    if steer_receipt_error(&error.code) {
        error
    } else {
        history_error(error)
    }
}
