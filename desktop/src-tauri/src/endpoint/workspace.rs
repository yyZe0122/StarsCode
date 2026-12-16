use std::fs;
use std::io::{self, ErrorKind};
use std::os::windows::fs::MetadataExt;
use std::path::{Path, PathBuf};

use super::{Endpoint, FILE_ATTRIBUTE_REPARSE_POINT, directory};

fn canonical(path: &Path) -> io::Result<PathBuf> {
    let name = path.to_str().ok_or(ErrorKind::InvalidInput)?;
    directory::canonical(name, None).map(PathBuf::from)
}

impl Endpoint {
    pub(crate) fn workflow_workspace(
        &self,
        local: &Path,
        executable: &Path,
        prepare: bool,
    ) -> io::Result<(PathBuf, bool)> {
        if !local.is_absolute() || !executable.is_absolute() {
            return Err(ErrorKind::InvalidInput.into());
        }
        let install = canonical(executable.parent().ok_or(ErrorKind::InvalidInput)?)?;
        let protected = [&self.directory, &install];
        let target = local.join("StarsCode").join("Workspaces").join(&self.key);
        let mut path = local.to_owned();
        // Compare canonical volume identities, but return the usable DOS path.
        // Check each parent before creating anything beneath it.
        let mut actual = canonical(local)?;
        for part in ["StarsCode", "Workspaces", &self.key] {
            if protected.iter().any(|dir| actual.starts_with(dir)) {
                return Err(ErrorKind::PermissionDenied.into());
            }
            path.push(part);
            let info = match fs::symlink_metadata(&path) {
                Err(err) if err.kind() == ErrorKind::NotFound => {
                    if !prepare {
                        return Ok((target, false));
                    }
                    match fs::create_dir(&path) {
                        Err(err) if err.kind() != ErrorKind::AlreadyExists => return Err(err),
                        _ => fs::symlink_metadata(&path)?,
                    }
                }
                result => result?,
            };
            if !info.is_dir() || info.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT != 0 {
                return Err(ErrorKind::InvalidInput.into());
            }
            actual = canonical(&path)?;
        }
        if protected
            .iter()
            .any(|dir| actual.starts_with(dir) || dir.starts_with(&actual))
        {
            return Err(ErrorKind::PermissionDenied.into());
        }
        Ok((target, true))
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::windows::process::CommandExt;
    use std::process::Command;

    fn endpoint(dir: &Path) -> Endpoint {
        fs::create_dir_all(dir).unwrap();
        Endpoint::resolve(dir.to_str().unwrap()).unwrap()
    }

    #[test]
    fn workflow_global_workspace_preview_prepare_and_isolation() {
        let root = tempfile::tempdir().unwrap();
        let local = root.path().join("用户 目录");
        let exe = root.path().join("install").join("starscode.exe");
        fs::create_dir(&local).unwrap();
        fs::create_dir(exe.parent().unwrap()).unwrap();
        let first = endpoint(&root.path().join("config"));
        let alias = endpoint(&root.path().join(r"config\..\config"));
        let other = endpoint(&root.path().join("other"));
        let (path, exists) = first.workflow_workspace(&local, &exe, false).unwrap();
        assert!(!exists && !local.join("StarsCode").exists());
        assert_eq!(path, local.join(r"StarsCode\Workspaces").join(&first.key));
        assert_eq!(
            first.workflow_workspace(&local, &exe, true).unwrap(),
            (path.clone(), true)
        );
        assert!(fs::read_dir(&path).unwrap().next().is_none());
        fs::write(path.join("keep"), "keep").unwrap();
        for prepare in [false, true] {
            assert_eq!(
                alias.workflow_workspace(&local, &exe, prepare).unwrap(),
                (path.clone(), true)
            );
        }
        assert_eq!(fs::read_to_string(path.join("keep")).unwrap(), "keep");
        let (second, exists) = other.workflow_workspace(&local, &exe, false).unwrap();
        assert!(!exists && second != path);
        let nested = path.join("starscode.exe");
        assert!(first.workflow_workspace(&local, &nested, false).is_err());
        assert!(first.workflow_workspace(&local, &exe, false).unwrap().1);
        fs::remove_file(path.join("keep")).unwrap();
        fs::remove_dir(&path).unwrap();
        assert!(!first.workflow_workspace(&local, &exe, false).unwrap().1);
        fs::write(&path, "not a directory").unwrap();
        for prepare in [false, true] {
            assert!(first.workflow_workspace(&local, &exe, prepare).is_err());
        }
    }

    #[test]
    fn workflow_global_workspace_rejects_protected_parents_and_junctions() {
        let root = tempfile::tempdir().unwrap();
        let local = root.path().join("local");
        let exe = root.path().join("install").join("starscode.exe");
        let config = root.path().join("config");
        let app = endpoint(&config);
        fs::create_dir(&local).unwrap();
        fs::create_dir(exe.parent().unwrap()).unwrap();
        for dir in [config.as_path(), exe.parent().unwrap()] {
            assert!(app.workflow_workspace(dir, &exe, true).is_err());
            assert!(!dir.join("StarsCode").exists());
        }
        let link = local.join("StarsCode");
        let status = Command::new("cmd.exe")
            .args(["/d", "/c", "mklink", "/J"])
            .arg(&link)
            .arg(&config)
            .creation_flags(0x08000000)
            .output()
            .unwrap();
        assert!(status.status.success());
        for prepare in [false, true] {
            assert!(app.workflow_workspace(&local, &exe, prepare).is_err());
        }
        assert!(!config.join("Workspaces").exists());
        fs::remove_dir(link).unwrap();
    }
}
