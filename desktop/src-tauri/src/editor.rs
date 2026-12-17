use std::fs::File;
use std::os::windows::fs::{MetadataExt, OpenOptionsExt};
use std::path::{Path, PathBuf};
use std::process::Command;

use serde::Serialize;
use windows::Win32::System::Com::CoTaskMemFree;
use windows::Win32::UI::Shell::{
    FOLDERID_LocalAppData, FOLDERID_ProgramFiles, KF_FLAG_DONT_VERIFY, SHGetKnownFolderPath,
};
use windows::core::GUID;
use windows_sys::Win32::Storage::FileSystem::{
    FILE_ATTRIBUTE_REPARSE_POINT, FILE_FLAG_BACKUP_SEMANTICS, FILE_FLAG_OPEN_REPARSE_POINT,
    FILE_SHARE_DELETE, FILE_SHARE_READ, FILE_SHARE_WRITE, GetDriveTypeW,
};

#[derive(Serialize)]
pub(crate) struct Editor {
    id: &'static str,
    label: &'static str,
    #[serde(skip)]
    executable: &'static str,
}

const EDITORS: &[Editor] = &[
    Editor {
        id: "vscode",
        label: "Visual Studio Code",
        executable: r"Microsoft VS Code\Code.exe",
    },
    Editor {
        id: "vscode_insiders",
        label: "VS Code Insiders",
        executable: r"Microsoft VS Code Insiders\Code - Insiders.exe",
    },
    Editor {
        id: "cursor",
        label: "Cursor",
        executable: r"cursor\Cursor.exe",
    },
    Editor {
        id: "windsurf",
        label: "Windsurf",
        executable: r"Windsurf\Windsurf.exe",
    },
    Editor {
        id: "zed",
        label: "Zed",
        executable: r"Zed\Zed.exe",
    },
];

fn known_folder(id: &GUID) -> Option<PathBuf> {
    // Copy the system-owned path before freeing the shell allocation.
    unsafe {
        let path = SHGetKnownFolderPath(id, KF_FLAG_DONT_VERIFY, None).ok()?;
        let name = path.to_string();
        CoTaskMemFree(Some(path.0.cast()));
        name.ok().map(PathBuf::from)
    }
}

fn install_roots() -> Vec<PathBuf> {
    [
        known_folder(&FOLDERID_LocalAppData).map(|path| path.join("Programs")),
        known_folder(&FOLDERID_ProgramFiles),
    ]
    .into_iter()
    .flatten()
    .collect()
}

fn local_directory(path: &Path) -> bool {
    let Some(name) = path.to_str() else {
        return false;
    };
    let [drive, b':', b'\\' | b'/', ..] = name.as_bytes() else {
        return false;
    };
    if !drive.is_ascii_alphabetic()
        || name[3..].contains(['\0', ':', '"'])
        || name[3..]
            .split(['\\', '/'])
            .any(|part| part.ends_with(['.', ' ']))
    {
        return false;
    }
    // A drive letter may map to a network share. Accept only removable,
    // fixed, optical and RAM drives. The root buffer is NUL-terminated.
    let root = [u16::from(*drive), b':' as u16, b'\\' as u16, 0];
    if !matches!(unsafe { GetDriveTypeW(root.as_ptr()) }, 2 | 3 | 5 | 6) {
        return false;
    }
    // Inspect parents first so a junction never redirects a later lookup.
    let parents: Vec<_> = path.ancestors().collect();
    parents.into_iter().rev().all(|dir| {
        dir.symlink_metadata().is_ok_and(|info| {
            info.is_dir() && info.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT == 0
        })
    })
}

impl Editor {
    fn resolve(&self, roots: &[PathBuf]) -> Option<(PathBuf, File)> {
        roots.iter().find_map(|root| {
            let path = root.join(self.executable);
            if !local_directory(path.parent().unwrap()) {
                return None;
            }
            // Keep the checked executable open without write/delete sharing until spawn.
            let file = File::options()
                .read(true)
                .share_mode(FILE_SHARE_READ)
                .custom_flags(FILE_FLAG_OPEN_REPARSE_POINT)
                .open(&path)
                .ok()?;
            let info = file.metadata().ok()?;
            (info.is_file() && info.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT == 0)
                .then_some((path, file))
        })
    }
}

pub(crate) fn list() -> Vec<&'static Editor> {
    let roots = install_roots();
    EDITORS
        .iter()
        .filter(|editor| editor.resolve(&roots).is_some())
        .collect()
}

pub(crate) fn open(id: &str, workspace: &str) -> Result<(), &'static str> {
    let editor = EDITORS
        .iter()
        .find(|editor| editor.id == id)
        .ok_or("invalid_argument")?;
    let workspace_path = Path::new(workspace);
    if !local_directory(workspace_path) {
        return Err("invalid_argument");
    }
    let workspace_handle = File::options()
        .read(true)
        .share_mode(FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE)
        .custom_flags(FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_OPEN_REPARSE_POINT)
        .open(workspace_path)
        .map_err(|_| "invalid_argument")?;
    let workspace_info = workspace_handle
        .metadata()
        .map_err(|_| "invalid_argument")?;
    if !workspace_info.is_dir()
        || workspace_info.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT != 0
    {
        return Err("invalid_argument");
    }
    let (path, _verified) = editor.resolve(&install_roots()).ok_or("editor_not_found")?;
    let _workspace_dir = workspace_handle;
    Command::new(&path)
        .current_dir(path.parent().unwrap())
        .arg(workspace)
        .spawn()
        .map(|_| ())
        .map_err(|_| "editor_launch_failed")
}
