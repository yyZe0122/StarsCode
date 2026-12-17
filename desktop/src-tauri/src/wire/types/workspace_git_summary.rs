use std::fmt;

use serde::{Deserialize, Deserializer, Serialize, de};

use super::{
    BridgeError, BridgeResult, deserialize_object, present, profiles::profile_object,
    workspace_diff::{valid_path, validate_workspace},
};

const MAX_LINE_COUNT: u64 = (1 << 53) - 1;

profile_object!(WorkspaceGitSummaryParams {
    workspace: String,
});

impl WorkspaceGitSummaryParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_workspace(&self.workspace)?;
        #[cfg(windows)]
        let path = self.workspace[2..].replace('\\', "/");
        #[cfg(not(windows))]
        let path = &self.workspace;
        let relative = path.trim_matches('/');
        if !relative.is_empty() && !valid_git_path(relative) {
            return Err(BridgeError::local("invalid_workspace", "invalid project path"));
        }
        Ok(())
    }
}

fn valid_git_path(path: &str) -> bool {
    valid_path(path)
        && !(cfg!(windows) && path.bytes().any(|b| b < 32 || b"<>\"|?*".contains(&b)))
}

wire_enum!(
    #[derive(Clone, Copy, Serialize)]
    pub enum GitHeadState {
        Branch => "branch",
        Detached => "detached",
        Unborn => "unborn",
    }
);

wire_enum!(
    #[derive(Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum GitIncompleteReason {
        Conflicts => "conflicts",
        Binary => "binary",
        Truncated => "truncated",
        Unreadable => "unreadable",
        SubrepoLimit => "subrepo_limit",
    }
);

// Both levels have the same statistics. Keep strict object decoding at each
// level: only the parent carries subrepos and only a child carries a path.
macro_rules! git_summary {
    ($name:ident, $field:ident: $ty:ty) => {
        profile_object!($name {
            head_state: GitHeadState,
            #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
            branch: Option<String>,
            #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
            short_sha: Option<String>,
            additions: u64,
            deletions: u64,
            untracked_count: u32,
            incomplete: bool,
            incomplete_reasons: Vec<GitIncompleteReason>,
            $field: $ty,
        });

        impl $name {
            fn valid_summary(&self) -> bool {
                let head = match self.head_state {
                    GitHeadState::Branch => {
                        self.branch.as_deref().is_some_and(valid_branch)
                            && self.short_sha.as_deref().is_some_and(valid_sha)
                    }
                    GitHeadState::Detached => {
                        self.branch.is_none() && self.short_sha.as_deref().is_some_and(valid_sha)
                    }
                    GitHeadState::Unborn => self.branch.is_none() && self.short_sha.is_none(),
                };
                let reasons = &self.incomplete_reasons;
                head && self.additions <= MAX_LINE_COUNT
                    && self.deletions <= MAX_LINE_COUNT
                    && self.untracked_count <= 10_000
                    && self.incomplete != reasons.is_empty()
                    && reasons.iter().enumerate().all(|(i, r)| !reasons[..i].contains(r))
            }
        }
    };
}

git_summary!(WorkspaceGitSummaryPage, subrepos: Vec<GitSubrepo>);
git_summary!(GitSubrepo, path: String);

impl WorkspaceGitSummaryPage {
    pub(crate) fn valid(&self) -> bool {
        self.valid_summary()
            && self.subrepos.len() <= 32
            && self.subrepos.windows(2).all(|pair| pair[0].path < pair[1].path)
            && self.subrepos.iter().all(|sub| {
                sub.path.len() <= 1024
                    && !sub.path.contains(['/', '\r', '\n'])
                    && valid_git_path(&sub.path)
                    && sub.valid_summary()
                    && !sub.incomplete_reasons.contains(&GitIncompleteReason::SubrepoLimit)
            })
    }
}

fn valid_sha(sha: &str) -> bool {
    (7..=12).contains(&sha.len()) && sha.bytes().all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'))
}

fn valid_branch(name: &str) -> bool {
    name.len() <= 1024
        && name != "HEAD"
        && !name.starts_with('-')
        && !name.ends_with('.')
        && !name.contains("..")
        && !name.contains("@{")
        && !name.bytes().any(|b| b.is_ascii_control() || b" ~^:?*[\\".contains(&b))
        && name.split('/').all(|part| {
            !part.is_empty() && !part.starts_with('.') && !part.ends_with(".lock")
        })
}
