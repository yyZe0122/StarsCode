use super::profiles::profile_object;
use super::*;

profile_object!(TurnRulesParams {
    tree_id: CoreId,
    run_id: CoreId,
    after_seq: Sequence,
});

wire_enum!(
    #[derive(Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum TurnRuleState {
        Unrecorded => "unrecorded",
        Empty => "empty",
        Prepared => "prepared",
        Applied => "applied",
    }
);

wire_enum!(
    #[derive(Clone, Copy, Serialize)]
    pub enum RuleDeliveryMethod {
        Native => "native_system_prompt",
        Driver => "driver_input",
    }
);

profile_object!(RuleDelivery {
    method: RuleDeliveryMethod,
    state: TurnRuleState,
});

profile_object!(TurnRuleSummary {
    sources: Vec<RuleSource>,
    overrides: Vec<RuleOverride>,
    truncated: bool,
    bytes: usize,
    sha256: ProfileRevision,
    delivery: RuleDelivery,
});

profile_object!(TurnRuleRecord {
    task_id: CoreId,
    start_seq: Sequence,
    state: TurnRuleState,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    rules: Option<TurnRuleSummary>,
});

impl TurnRuleRecord {
    pub(crate) fn valid(&self) -> bool {
        use TurnRuleState::*;
        if self.start_seq == Sequence::ZERO {
            return false;
        }
        let Some(summary) = &self.rules else {
            return self.state == Unrecorded;
        };
        // Delivery is frozen at start. Only the top-level state includes receipts.
        let empty = summary.bytes == 0;
        const EMPTY_HASH: &str = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855";
        (summary.sha256.as_str() == EMPTY_HASH) == empty
            && matches!(
                (self.state, summary.delivery.state, empty),
                (Empty, Empty, true) | (Prepared | Applied, Prepared, false)
            )
            && model_rules::valid_rule_summary(
                &summary.sources,
                &summary.overrides,
                summary.truncated,
                summary.bytes,
                true,
            )
    }
}

pub type TurnRulesResult = Vec<TurnRuleRecord>;
