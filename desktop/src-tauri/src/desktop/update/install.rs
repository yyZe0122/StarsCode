use std::ffi::OsStr;
use std::fs::{self, File};
use std::io::Read;
use std::os::windows::ffi::OsStrExt;
use std::os::windows::fs::{MetadataExt, OpenOptionsExt};
use std::os::windows::io::{AsRawHandle, FromRawHandle, OwnedHandle};
use std::path::{Path, PathBuf};
use std::ptr::{null, null_mut};

use serde::Serialize;
use sha2::{Digest, Sha256};
use windows::Win32::System::Com::CoTaskMemFree;
use windows::Win32::UI::Shell::{FOLDERID_LocalAppData, KF_FLAG_DEFAULT, SHGetKnownFolderPath};
use windows_sys::Win32::Foundation::{
    ERROR_FILE_NOT_FOUND, ERROR_LOCK_VIOLATION, ERROR_SHARING_VIOLATION, ERROR_SUCCESS,
    WAIT_ABANDONED, WAIT_OBJECT_0,
};
use windows_sys::Win32::Security::{
    GetTokenInformation, TOKEN_ELEVATION, TOKEN_QUERY, TokenElevation,
};
use windows_sys::Win32::Storage::FileSystem::{
    FILE_ATTRIBUTE_REPARSE_POINT, FILE_FLAG_OPEN_REPARSE_POINT, FILE_SHARE_READ,
};
use windows_sys::Win32::System::Registry::*;
use windows_sys::Win32::System::Threading::{
    CreateMutexW, GetCurrentProcess, OpenProcessToken, ReleaseMutex, WaitForSingleObject,
};

use super::release::{Release, Version, digest, valid_digest, version};
use super::{Failure, Result, hex};

pub(crate) const UNINSTALL: &str =
    r"Software\Microsoft\Windows\CurrentVersion\Uninstall\StarsCodeDesktop";
const HIGHEST: &str = "UpdateHighest";

pub(crate) fn wide(text: impl AsRef<OsStr>) -> Vec<u16> {
    text.as_ref().encode_wide().chain([0]).collect()
}

pub(crate) fn local_data() -> Result<PathBuf> {
    let raw = unsafe { SHGetKnownFolderPath(&FOLDERID_LocalAppData, KF_FLAG_DEFAULT, None) }
        .map_err(|_| Failure::Installation)?;
    let text = unsafe { raw.to_string() };
    unsafe { CoTaskMemFree(Some(raw.0.cast())) };
    Ok(PathBuf::from(text.map_err(|_| Failure::Installation)?))
}

pub(crate) fn directory() -> Result<PathBuf> {
    Ok(local_data()?.join(r"Programs\StarsCode Desktop"))
}

fn elevated() -> Result<bool> {
    let mut handle = null_mut();
    if unsafe { OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &mut handle) } == 0 {
        return Err(Failure::Installation);
    }
    let token = unsafe { OwnedHandle::from_raw_handle(handle) };
    let mut info = TOKEN_ELEVATION::default();
    let mut bytes = 0;
    if unsafe {
        GetTokenInformation(
            token.as_raw_handle(),
            TokenElevation,
            (&mut info as *mut TOKEN_ELEVATION).cast(),
            size_of::<TOKEN_ELEVATION>() as u32,
            &mut bytes,
        )
    } == 0
    {
        return Err(Failure::Installation);
    }
    Ok(info.TokenIsElevated != 0)
}

pub(crate) fn standard_environment() -> bool {
    standard_build(
        cfg!(debug_assertions) || !cfg!(target_arch = "x86_64"),
        std::env::var_os("STARSCODE_HOME").is_some(),
        std::env::var_os("WEBVIEW2_USER_DATA_FOLDER").is_some(),
        elevated().unwrap_or(true),
    )
}

fn standard_build(debug: bool, home: bool, webview: bool, elevated: bool) -> bool {
    !debug && home == webview && !elevated
}

pub(crate) struct Registry(HKEY);

impl Drop for Registry {
    fn drop(&mut self) {
        unsafe { RegCloseKey(self.0) };
    }
}

impl Registry {
    pub(crate) fn open(write: bool) -> Result<Self> {
        let mut handle = null_mut();
        let access = KEY_QUERY_VALUE | KEY_WOW64_64KEY | if write { KEY_SET_VALUE } else { 0 };
        if unsafe {
            RegOpenKeyExW(
                HKEY_CURRENT_USER,
                wide(UNINSTALL).as_ptr(),
                0,
                access,
                &mut handle,
            )
        } != ERROR_SUCCESS
        {
            return Err(Failure::Installation);
        }
        Ok(Self(handle))
    }

    pub(crate) fn read(&self, name: &str) -> Result<Option<String>> {
        let mut buf = vec![0u16; 32768];
        let mut len = (buf.len() * 2) as u32;
        let mut kind = 0;
        let status = unsafe {
            RegQueryValueExW(
                self.0,
                wide(name).as_ptr(),
                null(),
                &mut kind,
                buf.as_mut_ptr().cast(),
                &mut len,
            )
        };
        if status == ERROR_FILE_NOT_FOUND {
            return Ok(None);
        }
        if status != ERROR_SUCCESS || kind != REG_SZ || len % 2 != 0 {
            return Err(Failure::Installation);
        }
        let value = buf[..len as usize / 2]
            .strip_suffix(&[0])
            .ok_or(Failure::Installation)?;
        if value.contains(&0) {
            return Err(Failure::Installation);
        }
        String::from_utf16(value)
            .map(Some)
            .map_err(|_| Failure::Installation)
    }

    pub(crate) fn set(&self, name: &str, value: &str) -> Result<()> {
        let data = wide(value);
        if unsafe {
            RegSetValueExW(
                self.0,
                wide(name).as_ptr(),
                0,
                REG_SZ,
                data.as_ptr().cast(),
                (data.len() * 2) as u32,
            )
        } != ERROR_SUCCESS
            || self.read(name)?.as_deref() != Some(value)
        {
            return Err(Failure::Installation);
        }
        Ok(())
    }
}

pub(super) fn file_error(error: std::io::Error, fallback: Failure) -> Failure {
    match error.raw_os_error().map(|n| n as u32) {
        Some(ERROR_SHARING_VIOLATION | ERROR_LOCK_VIOLATION) => Failure::Busy,
        _ => fallback,
    }
}

// Open the actual file, refusing reparse points. The returned handle keeps
// writes and deletes disabled through the caller's final check or launch.
pub(crate) fn checked_file(path: &Path, expected: &str) -> Result<File> {
    let mut file = File::options()
        .read(true)
        .share_mode(FILE_SHARE_READ)
        .custom_flags(FILE_FLAG_OPEN_REPARSE_POINT)
        .open(path)
        .map_err(|e| file_error(e, Failure::Installation))?;
    let meta = file.metadata().map_err(|_| Failure::Installation)?;
    if !meta.is_file()
        || meta.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT != 0
        || meta.len() == 0
    {
        return Err(Failure::Installation);
    }
    let mut hash = Sha256::new();
    let mut buf = vec![0; 64 << 10];
    loop {
        let n = file.read(&mut buf).map_err(|_| Failure::Installation)?;
        if n == 0 {
            break;
        }
        hash.update(&buf[..n]);
    }
    if hex(&hash.finalize()) != expected {
        return Err(Failure::Package);
    }
    Ok(file)
}

#[derive(Debug, PartialEq, Eq, Serialize)]
pub(crate) struct Installation {
    pub(crate) dir: PathBuf,
    pub(crate) current: String,
    pub(crate) desktop_sha256: String,
    pub(crate) core_sha256: String,
}

impl Installation {
    // Also usable by the staged program to check the old installation.
    // Caller-specific image and embedded digest checks belong in current().
    pub(crate) fn installed() -> Result<Self> {
        let dir = directory()?;
        let registry = Registry::open(false)?;
        let required = |name| registry.read(name)?.ok_or(Failure::Installation);
        let mt = fs::symlink_metadata(&dir).map_err(|_| Failure::Installation)?;
        if !mt.is_dir()
            || mt.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT != 0
            || Path::new(&required("InstallLocation")?) != dir
        {
            return Err(Failure::Installation);
        }
        let install = Self {
            dir,
            current: required("DisplayVersion")?,
            desktop_sha256: required("UpdateDesktopSHA256")?,
            core_sha256: required("UpdateCoreSHA256")?,
        };
        if version(&install.current).is_none()
            || !valid_digest(&install.desktop_sha256)
            || !valid_digest(&install.core_sha256)
        {
            return Err(Failure::Installation);
        }
        Ok(install)
    }

    pub(crate) fn verify_files(&self) -> Result<()> {
        let _desktop = checked_file(
            &self.dir.join("starscode-desktop.exe"),
            &self.desktop_sha256,
        )?;
        checked_file(&self.dir.join("starscode.exe"), &self.core_sha256)?;
        Ok(())
    }

    fn matches(&self, image: &Path, current: &str, embedded: Option<&str>) -> bool {
        image == self.dir.join("starscode-desktop.exe")
            && current == self.current
            && embedded == Some(&self.core_sha256)
    }

    pub(super) fn current(current: &str) -> Result<Self> {
        if !standard_environment() {
            return Err(Failure::Installation);
        }
        let image = std::env::current_exe().map_err(|_| Failure::Installation)?;
        let install = Self::installed()?;
        if !install.matches(&image, current, option_env!("STARSCODE_CORE_SHA256")) {
            return Err(Failure::Installation);
        }
        install.verify_files()?;
        Ok(install)
    }

    pub(super) fn lock(&self) -> Result<HistoryLock> {
        HistoryLock::acquire(&format!(
            r"Global\StarsCodeDesktopUpdate-{}",
            digest(self.dir.as_os_str().as_encoded_bytes())
        ))
    }

    pub(super) fn highest(&self) -> Result<Option<Version>> {
        let _guard = self.lock()?;
        let entry = Registry::open(false)?.read(HIGHEST)?;
        Ok(record(entry.as_deref())?.map(|(floor, _)| floor))
    }

    // The version and signed-input hash are one value. Compare and publish
    // under a per-installation mutex, never repairing missing state on use.
    pub(super) fn authorize(&self, release: &Release, discover: bool) -> Result<()> {
        let _guard = self.lock()?;
        if &Self::installed()? != self {
            return Err(Failure::Changed);
        }
        let registry = Registry::open(discover)?;
        let old = registry.read(HIGHEST)?;
        if advance(old.as_deref(), release, discover)? {
            registry.set(
                HIGHEST,
                &format!("{} {}", release.latest(), release.fingerprint()),
            )?;
        }
        Ok(())
    }
}

pub(super) struct HistoryLock(OwnedHandle);

impl HistoryLock {
    pub(super) fn acquire(name: &str) -> Result<Self> {
        let handle = unsafe { CreateMutexW(null(), 0, wide(name).as_ptr()) };
        if handle.is_null() {
            return Err(Failure::Installation);
        }
        let guard = unsafe { OwnedHandle::from_raw_handle(handle) };
        match unsafe { WaitForSingleObject(guard.as_raw_handle(), 3000) } {
            WAIT_OBJECT_0 | WAIT_ABANDONED => Ok(Self(guard)),
            _ => Err(Failure::Busy),
        }
    }
}

impl Drop for HistoryLock {
    fn drop(&mut self) {
        unsafe { ReleaseMutex(self.0.as_raw_handle()) };
    }
}

fn record(value: Option<&str>) -> Result<Option<(Version, &str)>> {
    let Some(value) = value else { return Ok(None) };
    let (tag, hash) = value.split_once(' ').ok_or(Failure::Changed)?;
    if !valid_digest(hash) {
        return Err(Failure::Changed);
    }
    Ok(Some((version(tag).ok_or(Failure::Changed)?, hash)))
}

fn advance(old: Option<&str>, release: &Release, discover: bool) -> Result<bool> {
    let latest = version(release.latest()).unwrap();
    match record(old)? {
        Some((floor, hash)) if floor == latest && hash == release.fingerprint() => Ok(false),
        Some((floor, _)) if floor >= latest => Err(Failure::Changed),
        _ if discover => Ok(true),
        _ => Err(Failure::Changed),
    }
}

#[cfg(test)]
mod tests {
    use super::super::tests::{metadata, parse};
    use super::*;

    #[test]
    fn reject_rollback_same_version_replacement_and_missing_or_invalid_history_on_use() {
        let release = parse(&metadata().0).unwrap();
        let entry = |v: &str, hash: &str| format!("{v} {hash}");
        let good = entry("2.10.0", &release.fingerprint());
        let older = entry("2.9.50", &"a".repeat(64));
        let newer = entry("2.11.0", &"a".repeat(64));
        let switched = entry("2.10.0", &"a".repeat(64));
        assert_eq!(advance(None, &release, true), Ok(true));
        assert_eq!(advance(None, &release, false), Err(Failure::Changed));
        assert_eq!(advance(Some(&older), &release, true), Ok(true));
        assert_eq!(
            advance(Some(&older), &release, false),
            Err(Failure::Changed)
        );
        for discover in [true, false] {
            assert_eq!(advance(Some(&good), &release, discover), Ok(false));
            for bad in ["", "2.10.0", "2.10.0 deadbeef", &switched, &newer] {
                assert_eq!(
                    advance(Some(bad), &release, discover),
                    Err(Failure::Changed)
                );
            }
        }
    }

    #[test]
    fn only_standard_current_paired_installations_are_eligible() {
        assert!(standard_build(false, false, false, false));
        assert!(standard_build(false, true, true, false));
        for cause in 0..4 {
            assert!(!standard_build(
                cause == 0,
                cause == 1,
                cause == 2,
                cause == 3
            ));
        }
        let install = Installation {
            dir: PathBuf::from(r"C:\Example\Programs\StarsCode Desktop"),
            current: "2.9.0".into(),
            desktop_sha256: "b".repeat(64),
            core_sha256: "c".repeat(64),
        };
        let image = install.dir.join("starscode-desktop.exe");
        let core = Some(install.core_sha256.as_str());
        assert!(install.matches(&image, "2.9.0", core));
        assert!(!install.matches(&image, "2.9.0-candidate.gdeadbeef", core));
        assert!(!install.matches(&image.with_file_name("copy.exe"), "2.9.0", core));
        assert!(!install.matches(&image, "2.9.0", None));
        assert!(!install.matches(&image, "2.9.0", Some("bad")));
    }

    #[test]
    fn verified_file_locks_out_writers_and_removal() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("fixture.bin");
        fs::write(&path, b"payload").unwrap();
        assert!(matches!(
            checked_file(&path, "wrong"),
            Err(Failure::Package)
        ));
        let guard = checked_file(&path, &digest(b"payload")).unwrap();
        assert!(File::options().write(true).open(&path).is_err());
        assert!(fs::remove_file(&path).is_err());
        drop(guard);
        fs::remove_file(&path).unwrap();
    }
}
