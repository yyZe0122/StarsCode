use std::{collections::HashSet, fmt, path::Path, str::FromStr};

use serde::{Deserialize, Deserializer, Serialize, de};

use super::{
    BridgeError, BridgeResult, deserialize_object, is_workspace_key, present, profiles::profile_object,
};

pub(super) const MAX_ENTRIES: usize = 512;
const MAX_PATH_BYTES: usize = 64 << 10;
const MAX_TEXT_BYTES: usize = 64 << 10;

id_type!(DiffEntryId, is_workspace_key, "invalid diff entry ID");

// As for media, require JSON objects and keep paths and contents out of Debug.
profile_object!(WorkspaceDiffParams {
    workspace: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    entry_id: Option<DiffEntryId>,
});

profile_object!(WorkspaceDiffPage {
    staged: Vec<DiffEntry>,
    unstaged: Vec<DiffEntry>,
    untracked: Vec<String>,
    truncated: bool,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    preview: Option<DiffPreview>,
});

wire_enum!(
    #[derive(Clone, Copy, Serialize)]
    pub enum DiffStatus {
        Added => "A",
        Modified => "M",
        Deleted => "D",
        TypeChanged => "T",
        Unmerged => "U",
    }
);

profile_object!(DiffEntry {
    path: String,
    status: DiffStatus,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    entry_id: Option<DiffEntryId>,
});

wire_enum!(
    #[derive(Clone, Copy, Serialize)]
    pub enum DiffKind {
        Text => "text",
        Binary => "binary",
        TooLarge => "too_large",
        Metadata => "metadata",
    }
);

profile_object!(DiffPreview {
    entry_id: DiffEntryId,
    kind: DiffKind,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    text: Option<String>,
});

impl WorkspaceDiffParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_workspace(&self.workspace)
    }

    pub(crate) fn matches(&self, page: &WorkspaceDiffPage) -> bool {
        self.entry_id.as_ref() == page.preview.as_ref().map(|p| &p.entry_id)
    }
}

pub(super) fn validate_workspace(path: &str) -> BridgeResult<()> {
    if !Path::new(path).is_absolute()
        || path.contains('\0')
        || path.starts_with("//")
        || cfg!(windows)
            && (!matches!(path.as_bytes(), [drive, b':', ..] if drive.is_ascii_alphabetic())
                || path[2..].contains(':'))
    {
        return Err(BridgeError::local(
            "invalid_workspace",
            "invalid project path",
        ));
    }
    Ok(())
}

fn device_name(part: &str) -> bool {
    let name = part
        .split('.')
        .next()
        .unwrap()
        .trim_end_matches(' ')
        .to_ascii_uppercase();
    if matches!(
        name.as_str(),
        "CON" | "PRN" | "AUX" | "NUL" | "CONIN$" | "CONOUT$"
    ) {
        return true;
    }
    name.strip_prefix("COM")
        .or_else(|| name.strip_prefix("LPT"))
        .is_some_and(|n| matches!(n.as_bytes(), [b'1'..=b'9']) || matches!(n, "¹" | "²" | "³"))
}

pub(super) fn valid_path(path: &str) -> bool {
    !path.contains(['\\', ':', '\0'])
        && path.split('/').all(|part| {
            !matches!(part, "" | "." | "..")
                && !part.eq_ignore_ascii_case(".git")
                && !part.eq_ignore_ascii_case("git~1")
                && !(cfg!(windows) && (part.ends_with(['.', ' ']) || device_name(part)))
        })
}

impl WorkspaceDiffPage {
    pub(crate) fn valid(&self) -> bool {
        if self.staged.len() + self.unstaged.len() + self.untracked.len() > MAX_ENTRIES {
            return false;
        }
        // A path may occur on both sides of the index. IDs span all groups.
        let mut ids = HashSet::new();
        let mut paths = HashSet::new();
        let mut bytes = 0;
        for (staged, entries) in [(true, &self.staged), (false, &self.unstaged)] {
            paths.clear();
            for entry in entries {
                bytes += entry.path.len();
                if bytes > MAX_PATH_BYTES || !valid_path(&entry.path) || !paths.insert(&entry.path)
                {
                    return false;
                }
                match entry.status {
                    DiffStatus::Unmerged if staged => return false,
                    DiffStatus::Unmerged | DiffStatus::TypeChanged if entry.entry_id.is_some() => {
                        return false;
                    }
                    _ => {}
                }
                if let Some(id) = &entry.entry_id
                    && !ids.insert(id)
                {
                    return false;
                }
            }
        }
        paths.clear();
        for path in &self.untracked {
            bytes += path.len();
            if bytes > MAX_PATH_BYTES || !valid_path(path) || !paths.insert(path) {
                return false;
            }
        }
        self.preview.as_ref().is_none_or(|preview| {
            ids.contains(&preview.entry_id)
                && match preview.kind {
                    DiffKind::Text => preview.text.as_ref().is_some_and(|text| {
                        !text.is_empty() && text.len() <= MAX_TEXT_BYTES && !text.contains('\0')
                    }),
                    _ => preview.text.is_none(),
                }
        })
    }
}

pub(crate) fn workspace_diff_error(mut error: BridgeError) -> BridgeError {
    if !matches!(
        error.code.as_str(),
        "protocol_error"
            | "unsupported_command"
            | "instance_changed"
            | "invalid_workspace"
            | "core_closing"
            | "not_git_root"
            | "unsafe_repository"
            | "diff_stale"
            | "git_unavailable"
            | "deadline_exceeded"
            | "git_failed"
            | "invalid_result"
            | "receipt_too_large"
    ) {
        error.code = "command_failed".into();
    }
    error.detail = None;
    error.diagnostic = None;
    error.supported_major = None;
    error.failure = None;
    error
}
