use std::fs::{self, File};
use std::io::{Read, Seek, Write};
use std::os::windows::fs::OpenOptionsExt;
use std::path::{Path, PathBuf};
use std::ptr::null_mut;

use windows_sys::Win32::Foundation::LocalFree;
use windows_sys::Win32::Security::Authorization::{
    ConvertStringSecurityDescriptorToSecurityDescriptorW, SDDL_REVISION_1,
};
use windows_sys::Win32::Security::SECURITY_ATTRIBUTES;
use windows_sys::Win32::Storage::FileSystem::{
    CreateDirectoryW, GetFileVersionInfoSizeW, GetFileVersionInfoW, VS_FIXEDFILEINFO,
    VerQueryValueW,
};
use windows_sys::core::w;

use super::install::{checked_file, file_error, local_data, wide};
use super::release::Release;
use super::{Failure, Result, random};

struct Temporary(PathBuf);

impl Drop for Temporary {
    fn drop(&mut self) {
        // Never recurse into a location that may now contain other files.
        let _ = fs::remove_file(&self.0);
        let _ = fs::remove_dir(self.0.parent().unwrap());
    }
}

pub(super) fn private_directory(dir: &Path) -> Result<()> {
    // Protected ACL. Inherit access only for the owner and Local System.
    let mut descriptor = null_mut();
    let ok = unsafe {
        ConvertStringSecurityDescriptorToSecurityDescriptorW(
            w!("D:P(A;OICI;FA;;;OW)(A;OICI;FA;;;SY)"),
            SDDL_REVISION_1,
            &mut descriptor,
            null_mut(),
        )
    };
    if ok == 0 {
        return Err(Failure::Installation);
    }
    let attrs = SECURITY_ATTRIBUTES {
        nLength: size_of::<SECURITY_ATTRIBUTES>() as u32,
        lpSecurityDescriptor: descriptor,
        bInheritHandle: 0,
    };
    let created = unsafe { CreateDirectoryW(wide(dir).as_ptr(), &attrs) };
    unsafe { LocalFree(descriptor) };
    if created == 0 {
        Err(Failure::Installation)
    } else {
        Ok(())
    }
}

pub(super) struct Installer {
    // Field order matters. Close the read lock before deleting the file.
    _lock: File,
    file: Temporary,
}

impl Installer {
    pub fn path(&self) -> &Path {
        &self.file.0
    }

    pub(super) fn publish(self, path: &Path) -> Result<()> {
        drop(self._lock);
        fs::rename(&self.file.0, path).map_err(|e| file_error(e, Failure::Storage))
    }

    pub fn download(
        release: &Release,
        fetch: impl FnOnce(&mut File) -> Result<()>,
    ) -> Result<Self> {
        Self::stage(&local_data()?, release, fetch)
    }

    pub(super) fn stage(
        root: &Path,
        release: &Release,
        fetch: impl FnOnce(&mut File) -> Result<()>,
    ) -> Result<Self> {
        let dir = root.join(format!("StarsCode-Update-{}", random()?));
        private_directory(&dir)?;
        let asset = release.installer();
        let file = Temporary(dir.join(&asset.name));
        {
            let mut stream = File::options()
                .create_new(true)
                .write(true)
                .share_mode(0)
                .open(&file.0)
                .map_err(|_| Failure::Installation)?;
            fetch(&mut stream)?;
            stream.sync_all().map_err(|_| Failure::Installation)?;
        }
        mark_internet(&file.0)?;
        let lock = verified(&file.0, release)?;
        Ok(Self { _lock: lock, file })
    }
}

const INTERNET: &[u8] = b"[ZoneTransfer]\r\nZoneId=3\r\n";

fn zone(path: &Path) -> std::ffi::OsString {
    let mut stream = path.as_os_str().to_owned();
    stream.push(":Zone.Identifier");
    stream
}

fn mark_internet(path: &Path) -> Result<()> {
    // Keep Windows' normal Internet-zone warnings without persisting a
    // short-lived signed attachment URL or any other request data.
    File::create(zone(path))
        .and_then(|mut f| f.write_all(INTERNET))
        .map_err(|_| Failure::Installation)
}

pub(super) fn verified(path: &Path, release: &Release) -> Result<File> {
    let asset = release.installer();
    if fs::symlink_metadata(path)
        .map_err(|e| file_error(e, Failure::Package))?
        .len()
        != asset.size
    {
        return Err(Failure::Package);
    }
    let mut file = checked_file(path, asset.sha256()).map_err(|e| match e {
        Failure::Busy => e,
        _ => Failure::Package,
    })?;
    let mut marker = Vec::new();
    File::open(zone(path))
        .and_then(|f| f.take(INTERNET.len() as u64 + 1).read_to_end(&mut marker))
        .map_err(|e| file_error(e, Failure::Package))?;
    if marker != INTERNET || file.metadata().map_err(|_| Failure::Package)?.len() != asset.size {
        return Err(Failure::Package);
    }
    if product_version(path)? != release.latest() {
        return Err(Failure::Package);
    }
    file.rewind().map_err(|_| Failure::Package)?;
    Ok(file)
}

// Check both the fixed product version and the NSIS ProductVersion string.
// Read the resource as data only, never load the downloaded executable.
pub(super) fn product_version(path: &Path) -> Result<String> {
    let path = wide(path);
    let size = unsafe { GetFileVersionInfoSizeW(path.as_ptr(), null_mut()) };
    if size == 0 || size > (1 << 20) {
        return Err(Failure::Package);
    }
    let mut data = vec![0u32; (size as usize).div_ceil(4)];
    if unsafe { GetFileVersionInfoW(path.as_ptr(), 0, size, data.as_mut_ptr().cast()) } == 0 {
        return Err(Failure::Package);
    }
    let query = |name: &str| {
        let mut p = null_mut();
        let mut len = 0;
        if unsafe { VerQueryValueW(data.as_ptr().cast(), wide(name).as_ptr(), &mut p, &mut len) }
            == 0
            || p.is_null()
            || len == 0
        {
            return Err(Failure::Package);
        }
        Ok((p, len as usize))
    };
    let (p, bytes) = query("\\")?;
    if bytes != size_of::<VS_FIXEDFILEINFO>() {
        return Err(Failure::Package);
    }
    let fixed = unsafe { p.cast::<VS_FIXEDFILEINFO>().read_unaligned() };
    let ms = fixed.dwProductVersionMS;
    let ls = fixed.dwProductVersionLS;
    let numeric = format!("{}.{}.{}", ms >> 16, ms & 65535, ls >> 16);
    if fixed.dwSignature != 0xfeef04bd || ls & 65535 != 0 {
        return Err(Failure::Package);
    }
    let (p, bytes) = query(r"\VarFileInfo\Translation")?;
    if bytes != 4 {
        return Err(Failure::Package);
    }
    let [lang, codepage] = unsafe { p.cast::<[u16; 2]>().read_unaligned() };
    let (p, units) = query(&format!(
        r"\StringFileInfo\{lang:04x}{codepage:04x}\ProductVersion"
    ))?;
    let text = wide(&numeric);
    if units != text.len() || unsafe { std::slice::from_raw_parts(p.cast::<u16>(), units) } != text
    {
        return Err(Failure::Package);
    }
    Ok(numeric)
}

#[cfg(test)]
mod tests {
    use super::super::tests::{PACKAGE, metadata, parse};
    use super::*;

    #[test]
    fn failed_download_or_invalid_pe_cleans_only_its_own_private_directory() {
        let temp = tempfile::tempdir().unwrap();
        let root = temp.path();
        let unrelated = root.join("unrelated");
        fs::write(&unrelated, b"keep").unwrap();
        let release = parse(&metadata().0).unwrap();
        for (payload, failure) in [
            (b"invalid".as_slice(), Failure::Cancelled),
            (PACKAGE, Failure::Package),
        ] {
            let outcome = Installer::stage(root, &release, |out| {
                out.write_all(payload).unwrap();
                if failure == Failure::Cancelled {
                    Err(failure)
                } else {
                    Ok(())
                }
            });
            assert_eq!(outcome.err(), Some(failure));
            assert_eq!(fs::read_dir(root).unwrap().count(), 1);
            assert_eq!(fs::read(&unrelated).unwrap(), b"keep");
        }
        mark_internet(&unrelated).unwrap();
        assert_eq!(
            fs::read(root.join("unrelated:Zone.Identifier")).unwrap(),
            b"[ZoneTransfer]\r\nZoneId=3\r\n"
        );
    }
}
