use std::env;
use std::fs::File;
use std::os::windows::fs::{MetadataExt, OpenOptionsExt};
use std::path::{Path, PathBuf};
use std::process::Command;

use serde::Serialize;
use windows::Win32::System::Com::CoTaskMemFree;
use windows::Win32::UI::Shell::{
    FOLDERID_LocalAppData, FOLDERID_ProgramFiles, FOLDERID_ProgramFilesX86, KF_FLAG_DONT_VERIFY,
    SHGetKnownFolderPath,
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
        known_folder(&FOLDERID_ProgramFilesX86),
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

fn checked_executable(path: PathBuf) -> Option<(PathBuf, File)> {
    let name = path.file_name()?.to_str()?;
    if !path.is_absolute()
        || !path.extension()?.eq_ignore_ascii_case("exe")
        || name.contains([':', '"'])
        || path.to_str()?.chars().any(char::is_control)
        || !local_directory(path.parent()?)
    {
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
}

impl Editor {
    fn resolve(&self, roots: &[PathBuf]) -> Option<(PathBuf, File)> {
        let relative = Path::new(self.executable);
        let name = relative.file_name()?;
        let bin = relative.parent()?.join("bin");
        let search = env::var_os("PATH").unwrap_or_default();
        roots
            .iter()
            .map(|root| root.join(self.executable))
            .chain(env::split_paths(&search).map(|dir| dir.join(name)))
            // Some installers add only the editor's bin directory. Look
            // beside it for the native executable, never run its CLI shim.
            .chain(
                env::split_paths(&search)
                    .filter(|dir| dir.ends_with(&bin))
                    .filter_map(|dir| dir.parent().map(|parent| parent.join(name))),
            )
            .find_map(checked_executable)
    }
}

pub(crate) fn list() -> Vec<&'static Editor> {
    let roots = install_roots();
    EDITORS
        .iter()
        .filter(|editor| editor.resolve(&roots).is_some())
        .collect()
}

fn workspace_directory(workspace: &str) -> Result<File, &'static str> {
    let workspace_path = Path::new(workspace);
    if workspace.chars().any(char::is_control) || !local_directory(workspace_path) {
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
    Ok(workspace_handle)
}

pub(crate) fn open_folder(workspace: &str) -> Result<(), &'static str> {
    let _workspace_dir = workspace_directory(workspace)?;
    Command::new("explorer.exe")
        .arg(workspace)
        .spawn()
        .map(|_| ())
        .map_err(|_| "open_workspace_failed")
}

pub(crate) fn open(
    id: Option<&str>,
    executable: Option<&str>,
    workspace: &str,
) -> Result<(), &'static str> {
    let _workspace_dir = workspace_directory(workspace)?;
    let (path, _verified) = match (id, executable) {
        (Some(id), None) => EDITORS
            .iter()
            .find(|editor| editor.id == id)
            .ok_or("invalid_argument")?
            .resolve(&install_roots())
            .ok_or("editor_not_found")?,
        (None, Some(exe)) => checked_executable(PathBuf::from(exe)).ok_or("invalid_argument")?,
        _ => return Err("invalid_argument"),
    };
    Command::new(&path)
        .current_dir(path.parent().unwrap())
        .arg(workspace)
        .spawn()
        .map(|_| ())
        .map_err(|_| "editor_launch_failed")
}

#[cfg(test)]
mod tests {
    use super::workspace_directory;

    #[test]
    fn workspace_directory_requires_an_existing_local_drive_directory() {
        let root = tempfile::tempdir().unwrap();
        let file = root.path().join("regular.txt");
        let missing = root.path().join("missing");
        let extended = format!(r"\\?\{}", root.path().display());
        std::fs::write(&file, b"").unwrap();
        workspace_directory(root.path().to_str().unwrap()).unwrap();
        for path in [
            missing.to_str().unwrap(),
            file.to_str().unwrap(),
            ".",
            r"C:project",
            r"\",
            r"\\server\share\project",
            &extended,
            r"1:\project",
            "C:\\project\n",
        ] {
            assert_eq!(
                workspace_directory(path).unwrap_err(),
                "invalid_argument",
                "{path:?}"
            );
        }
    }
}
