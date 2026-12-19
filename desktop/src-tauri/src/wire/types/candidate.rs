use std::collections::HashSet;
use std::fmt;

use serde::{Deserialize, Deserializer, Serialize, de};

use super::super::Fields;
use super::{
    BridgeError, BridgeResult, CoreId, Sequence, TreeEvent, decode_json, deserialize_object,
    present,
    profiles::profile_object,
    workflows::valid_model,
};

profile_object!(CandidateNotice {
    admission_seq: Sequence,
    source: String,
    steps: Vec<CandidateStep>,
});

profile_object!(
    #[derive(PartialEq, Eq)]
    CandidateStep {
        driver: String,
        model: String,
        effort: String,
        reason: String,
        #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
        duplicate_of: Option<usize>,
    }
);

#[derive(Clone, Copy, PartialEq, Eq)]
pub(super) enum Stage {
    Initial,
    Switched,
    Exhausted,
}

// Only public model references and effective efforts are displayable.
pub(super) fn sensitive(value: &str) -> bool {
    let lower = value.to_ascii_lowercase();
    if lower.contains("-----begin ") && lower.contains("private key")
        || ["data:image/", "data:audio/", "data:video/"]
            .iter()
            .any(|s| lower.split_once(*s).is_some_and(|(_, tail)| tail.contains(',')))
    {
        return true;
    }
    lower.match_indices(':').any(|(i, _)| {
        let name = lower[..i].trim_end().trim_end_matches(['"', '\'']);
        ["authorization", "cookie", "api-key", "apikey", "x-auth", "x-token",
            "auth-token", "access-token", "private-token", "api-token"]
            .iter()
            .any(|header| name.strip_suffix(*header).is_some_and(|prefix| {
                !prefix.ends_with(|c: char| c.is_ascii_alphanumeric() || c == '_')
            }))
    })
}

pub(in crate::wire) fn turn_effort(driver: &str, value: &str) -> bool {
    if driver == "acp" {
        return value.len() <= 64
            && value.as_bytes().first().is_some_and(u8::is_ascii_alphanumeric)
            && value.bytes().all(|b| b.is_ascii_alphanumeric() || b"_.-".contains(&b));
    }
    let allowed = match driver {
        "native" => !value.is_empty() && value.trim() == value,
        "codex" | "claude" => matches!(value, "low" | "medium" | "high" | "xhigh" | "max")
            || driver == "codex" && matches!(value, "none" | "minimal" | "ultra" | "persistent"),
        _ => false,
    };
    allowed
        && !value.contains(['\\', '{', '}'])
        && !value.contains(":/")
        && !value.chars().any(char::is_control)
        && !sensitive(value)
}

impl CandidateStep {
    fn valid_target(&self, child: bool) -> bool {
        let driver = self.driver.as_str();
        (matches!(driver, "native" | "codex" | "claude")
            || !child && matches!(driver, "acp" | "antigravity"))
            && valid_model(&self.model)
            && !sensitive(&self.model)
            && (self.effort.is_empty() || driver != "acp" && turn_effort(driver, &self.effort))
    }

    fn rejected(&self) -> bool {
        matches!(self.reason.as_str(), "rate_limited" | "insufficient_quota")
    }

    fn duplicates(&self, original: &Self) -> bool {
        original.reason != "duplicate" && original.driver == self.driver && original.effort == self.effort
            && (original.model == self.model
                || self.driver == "native"
                    && !matches!(original.reason.as_str(), "model_missing" | "instance_missing")
                    && original.model.split('/').next() == self.model.split('/').next())
    }
}

impl CandidateNotice {
    // Only closed, public fields may reach the window. Core owns the
    // transitions between steps in a turn history projection.
    pub(super) fn public_fields(&self, child: bool) -> bool {
        self.source == "profile" && self.steps.iter().all(|step| {
            step.valid_target(child) && match step.reason.as_str() {
                "selected" | "instance_missing" | "duplicate" => true,
                "model_missing" | "credential_missing" => step.driver == "native",
                "executable_missing" => step.driver != "native",
                _ => step.rejected() && step.driver == "native",
            }
        })
    }

    fn valid(&self, stage: Stage, seq: Sequence, child: bool) -> bool {
        if !self.public_fields(child) || self.steps.is_empty() || self.admission_seq == Sequence::ZERO
            || self.admission_seq > seq || (self.admission_seq == seq) != (stage == Stage::Initial)
            || stage == Stage::Exhausted && self.steps.len() < 2
        {
            return false;
        }
        let mut seen = HashSet::new();
        let mut rejected = false;
        for (i, step) in self.steps.iter().enumerate() {
            if (step.reason == "selected") != (stage != Stage::Exhausted && i + 1 == self.steps.len())
                || (step.reason == "duplicate") != step.duplicate_of.is_some()
                || step.duplicate_of.is_some_and(|index| {
                    !(1..=i).contains(&index) || !step.duplicates(&self.steps[index - 1])
                })
                || !seen.insert((&step.driver, &step.model, &step.effort)) && step.reason != "duplicate"
            {
                return false;
            }
            rejected |= step.rejected();
        }
        rejected != (stage == Stage::Initial)
    }

    fn follows(&self, prior: &Self) -> bool {
        let i = prior.steps.len() - 1;
        let selected = &prior.steps[i];
        self.admission_seq == prior.admission_seq && selected.reason == "selected"
            && self.steps.get(i).is_some_and(|step| {
                step.rejected() && step.driver == selected.driver && step.model == selected.model
                    && step.effort == selected.effort
            })
            && self.steps[..i] == prior.steps[..i]
            && !self.steps[i + 1..].iter().any(CandidateStep::rejected)
    }
}

// A physical page may begin partway through an invocation. Once a prefix
// is visible, only its selected step can change, and only to one rejection.
#[derive(Default)]
pub(super) struct CandidateChain<'a> {
    last: Option<(&'a CoreId, &'a CandidateNotice)>,
}

impl<'a> CandidateChain<'a> {
    pub(super) fn accept(
        &mut self, run: &'a CoreId, seq: Sequence, notice: &'a CandidateNotice,
        stage: Stage, child: bool, first: Sequence,
    ) -> bool {
        if !notice.valid(stage, seq, child) {
            return false;
        }
        if stage != Stage::Initial {
            match self.last {
                Some((id, prior)) if id == run && notice.follows(prior) => {}
                None if notice.admission_seq < first => {}
                _ => return false,
            }
        }
        self.last = Some((run, notice));
        true
    }
}

impl TreeEvent {
    pub(crate) fn validate_candidate(&self, tree: &CoreId) -> BridgeResult<()> {
        let invalid = || BridgeError::protocol("invalid candidate event");
        let kind = self.event_type.as_str();
        if self.candidate.is_none() && kind != "candidate.switched" {
            return Ok(());
        }
        let mut payload: Fields = decode_json(&self.payload)?;
        payload.take::<CoreId>("run_id")?;
        if payload.0.contains_key("error") {
            return Err(invalid());
        }
        if kind == "candidate.switched" {
            let task = payload.take::<CoreId>("task_id")?;
            payload.finish()?;
            // Without the capability, this still advances the cursor.
            if self.candidate.as_ref().is_some_and(|notice| {
                !notice.valid(Stage::Switched, self.seq, &task != tree)
            }) {
                return Err(invalid());
            }
            return Ok(());
        }
        let notice = self.candidate.as_ref().ok_or_else(invalid)?;
        let (stage, child) = match kind {
            "run.started" | "task.admitted" => {
                let task = payload.optional::<CoreId>("task_id")?;
                let child = kind == "task.admitted";
                let mut selection: Fields = payload.take("selection")?;
                let driver = selection.take::<String>("driver")?;
                let model = selection.take::<String>("model")?;
                if child != task.is_some() || task.as_ref() == Some(tree)
                    || payload.0.contains_key("handoff")
                    || !notice.steps.last().is_some_and(|s| s.driver == driver && s.model == model)
                {
                    return Err(invalid());
                }
                (Stage::Initial, child)
            }
            "run.finished" => {
                if payload.0.contains_key("task_id") || payload.take::<String>("state")? != "failed" {
                    return Err(invalid());
                }
                (Stage::Exhausted, false)
            }
            "driver.event" => {
                let mut event: Fields = payload.take("event")?;
                if event.take::<String>("type")? != "task_end" || event.take::<String>("state")? != "failed"
                    || &event.take::<CoreId>("task_id")? == tree
                    || event.optional::<String>("text")?.is_some_and(|text| {
                        !matches!(text.as_str(), "failed" | "profile_candidates_exhausted")
                    })
                    || payload.take::<u64>("admission_seq")? != notice.admission_seq.get()
                {
                    return Err(invalid());
                }
                event.finish()?;
                (Stage::Exhausted, true)
            }
            _ => return Err(invalid()),
        };
        if !notice.valid(stage, self.seq, child) {
            return Err(invalid());
        }
        Ok(())
    }
}
