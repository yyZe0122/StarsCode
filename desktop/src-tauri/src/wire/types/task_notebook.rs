use std::fmt;

use serde::{Deserialize, Deserializer, Serialize, de};

use super::{
    BridgeError, BridgeResult, CoreId, Sequence, deserialize_object, present,
    profiles::profile_object,
};

const MAX_OFFSET: u64 = (1 << 53) - 1;

fn valid_page_key(workspace: &str, head: Sequence, section: &str, offset: u64) -> bool {
    !workspace.trim().is_empty()
        && head > Sequence::ZERO
        && matches!(
            section,
            "overview" | "requirements" | "progress" | "notes" | "plan" | "data"
        )
        && offset <= MAX_OFFSET
}

profile_object!(ReadTaskNotebookParams {
    workspace: String,
    tree_id: CoreId,
    head_seq: Sequence,
    section: String,
    offset: u64,
});

impl ReadTaskNotebookParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if !valid_page_key(&self.workspace, self.head_seq, &self.section, self.offset) {
            return Err(BridgeError::invalid("invalid task notebook query"));
        }
        Ok(())
    }
}

profile_object!(TaskNotebookItem {
    seq: Sequence,
    kind: String,
    author: String,
    text: String,
    version: Sequence,
});

impl TaskNotebookItem {
    fn belongs(&self, section: &str) -> bool {
        let requirements = matches!(section, "requirements" | "overview");
        let progress = matches!(section, "progress" | "overview");
        match (self.kind.as_str(), self.author.as_str()) {
            ("input" | "steer" | "supplement", "user") => requirements,
            ("decision", "user") => requirements || progress,
            ("run" | "tool" | "child" | "node" | "acceptance", "core")
            | ("report" | "followup" | "decision_request", "model") => progress,
            ("notes" | "plan" | "data", "model") => section == self.kind || section == "overview",
            _ => false,
        }
    }
}

profile_object!(TaskNotebookPage {
    workspace: String,
    tree_id: CoreId,
    head_seq: Sequence,
    section: String,
    offset: u64,
    version: Sequence,
    items: Vec<TaskNotebookItem>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    next_offset: Option<u64>,
});

impl TaskNotebookPage {
    pub(crate) fn matches(&self, q: &ReadTaskNotebookParams) -> bool {
        self.workspace == q.workspace
            && self.tree_id == q.tree_id
            && self.head_seq == q.head_seq
            && self.section == q.section
            && self.offset == q.offset
    }

    pub(crate) fn has_workflow_items(&self) -> bool {
        self.items.iter().any(|i| {
            matches!(
                i.kind.as_str(),
                "node" | "report" | "supplement" | "acceptance" | "followup" | "decision_request"
            )
        })
    }

    pub(crate) fn valid(&self) -> bool {
        let writable = matches!(self.section.as_str(), "notes" | "plan" | "data");
        valid_page_key(&self.workspace, self.head_seq, &self.section, self.offset)
            && self.version <= self.head_seq
            && (writable || self.version == self.head_seq)
            && self.next_offset.is_none_or(|next| {
                next <= MAX_OFFSET
                    && next > self.offset
                    && next - self.offset == self.items.len() as u64
            })
            && self.items.iter().map(|i| i.text.len()).sum::<usize>() <= 10_000
            && self.items.iter().all(|i| {
                i.belongs(&self.section)
                    && i.seq > Sequence::ZERO
                    && i.seq <= self.head_seq
                    && i.version > Sequence::ZERO
                    && i.version <= self.head_seq
                    && (!writable || i.version == self.version)
                    && !i.text.is_empty()
            })
    }
}
