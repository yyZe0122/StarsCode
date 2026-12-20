use std::{fmt, path::Path};

use serde::{Deserialize, Deserializer, Serialize, de};

use super::{
    BridgeError, BridgeResult, CoreId, DiffEntry, DiffEntryId, DiffPreview, WorkspaceDiffPage,
    WorkspaceGitSummaryParams, WorkspaceKey, deserialize_object, is_lower_hex, present,
    profiles::profile_object,
};

wire_enum!(
    #[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum WorktreeState {
        Active => "active",
        Cleaned => "cleaned",
    }
);

profile_object!(RootWorktreeBranchesParams {
    project_root: String,
});
profile_object!(RootWorktreeCreateParams {
    project_root: String,
    project_token: WorkspaceKey,
    worktree_id: CoreId,
    base_ref: String,
    base_oid: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    name: Option<String>,
});
profile_object!(RootWorktreeDiffParams {
    worktree_id: CoreId,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    offset: Option<u32>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    entry_id: Option<DiffEntryId>,
});
profile_object!(RootWorktreeCleanParams {
    worktree_id: CoreId,
});

profile_object!(RootWorktreeBranch {
    #[serde(rename = "ref")]
    reference: String,
    oid: String,
});
profile_object!(RootWorktreeListing {
    project_root: String,
    project_id: WorkspaceKey,
    project_token: WorkspaceKey,
    default_ref: String,
    head_ref: String,
    head_oid: String,
    branches: Vec<RootWorktreeBranch>,
});
profile_object!(RootWorktreeCreated {
    worktree_id: CoreId,
    workspace: String,
    branch: String,
});
profile_object!(RootWorktreeDiffPage {
    worktree_id: CoreId,
    base_oid: String,
    offset: u32,
    next_offset: u32,
    entries: Vec<DiffEntry>,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    preview: Option<DiffPreview>,
});
profile_object!(RootWorktreeCleaned {
    worktree_id: CoreId,
    worktree_state: WorktreeState,
});

fn git_path(path: &str) -> BridgeResult<()> {
    WorkspaceGitSummaryParams {
        workspace: path.to_owned(),
    }
    .validate()
}

fn oid(text: &str) -> bool {
    is_lower_hex(text, 40) || is_lower_hex(text, 64)
}

fn branch(name: &str) -> bool {
    name.len() <= 1024
        && name != "HEAD"
        && !name.starts_with('-')
        && !name.ends_with('.')
        && !name.contains("..")
        && !name.contains("@{")
        && !name
            .bytes()
            .any(|b| b.is_ascii_control() || b" ~^:?*[\\".contains(&b))
        && name
            .split('/')
            .all(|s| !s.is_empty() && !s.starts_with('.') && !s.ends_with(".lock"))
}
fn local_ref(name: &str) -> bool {
    name.strip_prefix("refs/heads/").is_some_and(branch)
}
fn managed_branch(name: &str) -> bool {
    name.starts_with("starscode/") && branch(name)
}

pub(super) fn root_path(path: &str, id: &CoreId) -> bool {
    git_path(path).is_ok() && Path::new(path).ends_with(format!("root-{id}"))
}

impl RootWorktreeBranchesParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        git_path(&self.project_root)
    }
    pub(crate) fn matches(&self, page: &RootWorktreeListing) -> bool {
        Path::new(&self.project_root) == Path::new(&page.project_root)
            || cfg!(windows)
                && self
                    .project_root
                    .replace('/', "\\")
                    .eq_ignore_ascii_case(&page.project_root)
    }
}

impl RootWorktreeCreateParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        git_path(&self.project_root)?;
        if !local_ref(&self.base_ref)
            || !oid(&self.base_oid)
            || self
                .name
                .as_ref()
                .is_some_and(|s| s.is_empty() || s.len() > 1024)
        {
            return Err(BridgeError::invalid("invalid worktree selection"));
        }
        Ok(())
    }
}

impl RootWorktreeDiffParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        if self.offset.unwrap_or(0) > i32::MAX as u32 {
            return Err(BridgeError::invalid("invalid diff offset"));
        }
        Ok(())
    }
    pub(crate) fn matches(&self, page: &RootWorktreeDiffPage) -> bool {
        self.worktree_id == page.worktree_id
            && self.offset.unwrap_or(0) == page.offset
            && self.entry_id.as_ref() == page.preview.as_ref().map(|p| &p.entry_id)
    }
}

impl RootWorktreeListing {
    pub(crate) fn valid(&self) -> bool {
        git_path(&self.project_root).is_ok()
            && (self.head_oid.is_empty() || oid(&self.head_oid))
            && self
                .branches
                .iter()
                .all(|b| local_ref(&b.reference) && oid(&b.oid))
            && self
                .branches
                .windows(2)
                .all(|p| p[0].reference < p[1].reference)
            && self
                .branches
                .iter()
                .any(|b| b.reference == self.default_ref)
            && (self.head_ref.is_empty()
                || self
                    .branches
                    .iter()
                    .any(|b| b.reference == self.head_ref && b.oid == self.head_oid))
    }
}

impl RootWorktreeCreated {
    pub(crate) fn valid(&self) -> bool {
        root_path(&self.workspace, &self.worktree_id) && managed_branch(&self.branch)
    }
}

impl RootWorktreeDiffPage {
    pub(crate) fn valid(&self) -> bool {
        oid(&self.base_oid)
            && self.offset <= i32::MAX as u32
            && (self.next_offset == 0
                || !self.entries.is_empty()
                    && self.next_offset <= i32::MAX as u32
                    && self.next_offset as usize == self.offset as usize + self.entries.len())
            && WorkspaceDiffPage {
                staged: self.entries.clone(),
                unstaged: vec![],
                untracked: vec![],
                truncated: self.next_offset != 0,
                preview: self.preview.clone(),
            }
            .valid()
    }
}

impl RootWorktreeCleaned {
    pub(crate) fn valid(&self) -> bool {
        self.worktree_state == WorktreeState::Cleaned
    }
}

// Each index projection carries one complete group or no project metadata.
macro_rules! validate_project {
    ($ty:ty) => {
        impl $ty {
            pub(super) fn valid_project(&self) -> bool {
                let project = self.project_root.as_deref();
                if project.is_some() != self.project_id.is_some()
                    || project.is_some_and(|s| s.is_empty() || s.contains('\0'))
                {
                    return false;
                }
                if self.worktree_id.is_none() {
                    return self.worktree_state.is_none()
                        && self.base_ref.is_none()
                        && self.base_oid.is_none()
                        && self
                            .branch
                            .as_deref()
                            .is_none_or(|s| project.is_some() && branch(s));
                }
                project.is_some_and(|s| git_path(s).is_ok())
                    && self.worktree_state.is_some()
                    && self.branch.as_deref().is_some_and(managed_branch)
                    && self.base_ref.as_deref().is_some_and(local_ref)
                    && self.base_oid.as_deref().is_some_and(oid)
            }
        }
    };
}
validate_project!(super::WorkspaceSummary);
validate_project!(super::SessionSummary);
validate_project!(super::WorkflowSessionSummary);

pub(crate) fn root_worktree_receipt_error(code: &str) -> bool {
    matches!(
        code,
        "protocol_error"
            | "unsupported_command"
            | "instance_changed"
            | "invalid_workspace"
            | "core_closing"
            | "storage_error"
            | "not_git_root"
            | "unsafe_repository"
            | "git_unavailable"
            | "deadline_exceeded"
            | "git_failed"
            | "command_failed"
            | "request_id_conflict"
            | "idempotency_full"
            | "worktree_cleaned"
            | "worktree_busy"
            | "worktree_dirty"
            | "worktree_changed"
            | "worktree_base_changed"
            | "worktree_no_branches"
    )
}

pub(crate) fn root_worktree_error(mut error: BridgeError) -> BridgeError {
    if !root_worktree_receipt_error(&error.code)
        && !matches!(
            error.code.as_str(),
            "diff_stale"
                | "invalid_result"
                | "receipt_too_large"
                | "run_unresolved"
                | "invalid_argument"
                | "not_connected"
                | "transport_error"
        )
    {
        error.code = "command_failed".into();
    }
    error.detail = None;
    error.diagnostic = None;
    error.supported_major = None;
    error.failure = None;
    error
}
