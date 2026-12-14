use std::io;
use std::mem::size_of;
use std::os::windows::io::{AsRawHandle, OwnedHandle};
use std::path::Path;
use std::ptr::{null, null_mut};

use windows_sys::Win32::Foundation::{
    ERROR_ALREADY_EXISTS, ERROR_FILE_NOT_FOUND, ERROR_INVALID_FUNCTION, ERROR_INVALID_PARAMETER,
    ERROR_NOT_SUPPORTED, ERROR_PATH_NOT_FOUND, HANDLE, LocalFree, MAX_PATH,
};
use windows_sys::Win32::Globalization::{LCMAP_UPPERCASE, LCMapStringEx};
use windows_sys::Win32::Security::Authorization::{
    ConvertStringSecurityDescriptorToSecurityDescriptorW, SDDL_REVISION_1,
};
use windows_sys::Win32::Security::SECURITY_ATTRIBUTES;
use windows_sys::Win32::Storage::FileSystem::{
    BY_HANDLE_FILE_INFORMATION, CreateDirectoryW, FILE_ATTRIBUTE_DIRECTORY,
    FILE_FLAG_BACKUP_SEMANTICS, FILE_READ_ATTRIBUTES, FILE_SHARE_DELETE, FILE_SHARE_READ,
    FILE_SHARE_WRITE, FileCaseSensitiveInfo, GetFileInformationByHandle,
    GetFileInformationByHandleEx, GetFinalPathNameByHandleW, GetFullPathNameW,
    GetVolumeInformationByHandleW, VOLUME_NAME_DOS, VOLUME_NAME_GUID,
};
use windows_sys::Win32::System::SystemServices::{
    FILE_CASE_SENSITIVE_SEARCH, FILE_CS_FLAG_CASE_SENSITIVE_DIR,
};

use super::{open_existing, wide};

const EXTENDED: &str = r"\\?\";
const EXTENDED_UNC: &str = r"\\?\UNC\";
const DEVICE: &str = r"\\.\";
const VOLUME: &str = r"\\?\Volume";

pub(super) fn desktop(path: &str, terminal: &str, create_for: Option<&str>) -> io::Result<String> {
    let terminal = prospective_home(terminal)?;
    let conflict = || {
        io::Error::new(
            io::ErrorKind::InvalidInput,
            "STARSCODE_DESKTOP_HOME and STARSCODE_HOME must be different directories",
        )
    };
    // Check aliases even when both leaves are missing, before creating parents.
    if create_for.is_some() && prospective_home(path)? == terminal {
        return Err(conflict());
    }
    let directory = canonical(path, create_for)?;
    if directory == terminal {
        return Err(conflict());
    }
    Ok(directory)
}

// Resolve existing parents by handle (including junctions). Missing components
// use their parent's case rules. A dangling link is never a missing directory.
fn prospective_home(path: &str) -> io::Result<String> {
    let path = normalize(path)?;
    validate(&path)?;
    let mut parent = Path::new(&path);
    let mut suffix = Vec::new();
    loop {
        let name = parent.to_str().ok_or_else(invalid_path)?;
        match std::fs::symlink_metadata(parent) {
            Ok(_) => {
                let mut result = canonical(name, None)?;
                if !suffix.is_empty() {
                    let handle = open_directory(name, None)?;
                    let sensitive = is_case_sensitive(handle.as_raw_handle())?;
                    for part in suffix.into_iter().rev() {
                        if !result.ends_with('\\') {
                            result.push('\\');
                        }
                        if sensitive {
                            result.push_str(part);
                        } else {
                            result.push_str(&invariant_upper(part)?);
                        }
                    }
                }
                return Ok(result);
            }
            Err(err) if err.kind() == io::ErrorKind::NotFound => {
                let leaf = parent
                    .file_name()
                    .and_then(|s| s.to_str())
                    .ok_or_else(invalid_path)?;
                suffix.push(leaf);
                parent = parent.parent().ok_or_else(invalid_path)?;
            }
            Err(err) => return Err(err),
        }
    }
}

pub(super) fn canonical(path: &str, create_for: Option<&str>) -> io::Result<String> {
    let path = normalize(path)?;
    let directory = open_directory(&path, create_for)?;
    let output = final_path(|flags| {
        win_path(|buffer, size| {
            // The handle is open and the caller supplies the writable buffer.
            unsafe { GetFinalPathNameByHandleW(directory.as_raw_handle(), buffer, size, flags) }
        })
    })?;
    canonical_final(&output, |parent| {
        let directory = open_directory(parent, None)?;
        is_case_sensitive(directory.as_raw_handle())
    })
}

fn normalize(path: &str) -> io::Result<String> {
    if path.trim().is_empty() {
        return Err(invalid_path());
    }
    if path.starts_with(EXTENDED) {
        return Ok(path.to_owned());
    }
    let source = wide(path)?;
    win_path(|buffer, size| {
        // source is NUL-terminated and buffer is writable for size units.
        unsafe { GetFullPathNameW(source.as_ptr(), size, buffer, null_mut()) }
    })
    .map(|absolute| extended(&absolute))
}

fn final_path(mut query: impl FnMut(u32) -> io::Result<String>) -> io::Result<String> {
    match query(VOLUME_NAME_GUID) {
        Err(err) if err.raw_os_error() == Some(ERROR_PATH_NOT_FOUND as i32) => {
            let path = query(VOLUME_NAME_DOS)?;
            if strip_prefix_ascii(&path, EXTENDED_UNC).is_none() {
                return Err(invalid_path());
            }
            Ok(path)
        }
        other => other,
    }
}

fn win_path(mut query: impl FnMut(*mut u16, u32) -> u32) -> io::Result<String> {
    let mut buffer = vec![0_u16; MAX_PATH as usize];
    loop {
        let size = query(buffer.as_mut_ptr(), buffer.len() as u32) as usize;
        if size == 0 {
            return Err(io::Error::last_os_error());
        }
        if size < buffer.len() {
            return String::from_utf16(&buffer[..size]).map_err(|_| invalid_path());
        }
        buffer.resize(size + 1, 0);
    }
}

fn extended(path: &str) -> String {
    if path.starts_with(EXTENDED) {
        path.to_owned()
    } else if let Some(tail) = path.strip_prefix(DEVICE) {
        format!("{EXTENDED}{tail}")
    } else if let Some(tail) = path.strip_prefix(r"\\") {
        format!("{EXTENDED_UNC}{tail}")
    } else {
        format!("{EXTENDED}{path}")
    }
}

fn invalid_path() -> io::Error {
    io::Error::new(
        io::ErrorKind::InvalidInput,
        "invalid filesystem directory path",
    )
}

fn strip_prefix_ascii<'a>(value: &'a str, prefix: &str) -> Option<&'a str> {
    value
        .get(..prefix.len())
        .filter(|start| start.eq_ignore_ascii_case(prefix))
        .map(|_| &value[prefix.len()..])
}

fn valid_guid(value: &str) -> bool {
    let Some(body) = value.strip_prefix('{').and_then(|s| s.strip_suffix('}')) else {
        return false;
    };
    body.len() == 36
        && body.bytes().enumerate().all(|(i, b)| {
            if matches!(i, 8 | 13 | 18 | 23) {
                b == b'-'
            } else {
                b.is_ascii_hexdigit()
            }
        })
}

fn unc_parts(tail: &str) -> io::Result<(&str, &str, &str)> {
    let mut parts = tail.splitn(3, '\\');
    let server = parts.next().unwrap_or_default();
    let share = parts.next().unwrap_or_default();
    let valid = |name: &str| {
        !name.is_empty()
            && !name
                .chars()
                .any(|c| c < '\u{20}' || r#"<>:"/\|?*"#.contains(c))
    };
    if server == "."
        || !valid(server)
        || !valid(share)
        || ["pipe", "mailslot", "IPC$"]
            .iter()
            .any(|special| special.eq_ignore_ascii_case(share))
    {
        return Err(invalid_path());
    }
    Ok((server, share, parts.next().unwrap_or_default()))
}

fn validate(path: &str) -> io::Result<()> {
    let path = path.strip_prefix(EXTENDED).ok_or_else(invalid_path)?;
    let (volume, tail) = path.split_once('\\').ok_or_else(invalid_path)?;
    let tail = if volume.eq_ignore_ascii_case("UNC") {
        unc_parts(tail)?.2
    } else if matches!(volume.as_bytes(), [letter, b':'] if letter.is_ascii_alphabetic())
        || strip_prefix_ascii(volume, "Volume").is_some_and(valid_guid)
    {
        tail
    } else {
        return Err(invalid_path());
    };
    if tail.contains(':') {
        return Err(invalid_path());
    }
    Ok(())
}

fn ensure_home(path: &str, user: &str) -> io::Result<()> {
    // Do not treat a dangling directory link as a missing home.
    match std::fs::symlink_metadata(path) {
        Ok(_) => return Ok(()),
        Err(err) => match err.raw_os_error().map(|code| code as u32) {
            Some(ERROR_FILE_NOT_FOUND | ERROR_PATH_NOT_FOUND) => {}
            _ => return Err(err),
        },
    }
    std::fs::create_dir_all(Path::new(path).parent().ok_or_else(invalid_path)?)?;

    // Match Go CreateHome: a protected DACL with inheritable full access for this SID only.
    let name = wide(path.trim_end_matches('\\'))?;
    let sddl = wide(&format!("O:{user}D:P(A;OICI;FA;;;{user})"))?;
    let mut descriptor = null_mut();
    let ok = unsafe {
        ConvertStringSecurityDescriptorToSecurityDescriptorW(
            sddl.as_ptr(),
            SDDL_REVISION_1,
            &mut descriptor,
            null_mut(),
        )
    };
    if ok == 0 {
        return Err(io::Error::last_os_error());
    }
    let attributes = SECURITY_ATTRIBUTES {
        nLength: size_of::<SECURITY_ATTRIBUTES>() as u32,
        lpSecurityDescriptor: descriptor,
        bInheritHandle: 0,
    };
    // Capture the error before freeing the descriptor. A concurrent creator may win.
    let failed = unsafe { CreateDirectoryW(name.as_ptr(), &attributes) } == 0;
    let error = failed.then(io::Error::last_os_error);
    unsafe { LocalFree(descriptor) };
    match error {
        Some(err) if err.raw_os_error() != Some(ERROR_ALREADY_EXISTS as i32) => Err(err),
        _ => Ok(()),
    }
}

fn open_directory(path: &str, create_for: Option<&str>) -> io::Result<OwnedHandle> {
    validate(path)?;
    if let Some(user) = create_for {
        ensure_home(path, user)?;
    }
    let handle = open_existing(
        &wide(path)?,
        FILE_READ_ATTRIBUTES,
        FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
        FILE_FLAG_BACKUP_SEMANTICS,
    )?;
    let mut info = BY_HANDLE_FILE_INFORMATION::default();
    // The handle is valid and info is written by the OS before inspection.
    if unsafe { GetFileInformationByHandle(handle.as_raw_handle(), &mut info) } == 0 {
        return Err(io::Error::last_os_error());
    }
    if info.dwFileAttributes & FILE_ATTRIBUTE_DIRECTORY == 0 {
        return Err(invalid_path());
    }
    Ok(handle)
}

fn canonical_final(
    path: &str,
    mut sensitive: impl FnMut(&str) -> io::Result<bool>,
) -> io::Result<String> {
    let (root, tail, unc) = if let Some(volume) = strip_prefix_ascii(path, VOLUME) {
        let (guid, rest) = volume.split_once('\\').ok_or_else(invalid_path)?;
        if !valid_guid(guid) {
            return Err(invalid_path());
        }
        (
            format!("{VOLUME}{}\\", guid.to_ascii_lowercase()),
            rest,
            false,
        )
    } else {
        let rest = strip_prefix_ascii(path, EXTENDED_UNC)
            .or_else(|| strip_prefix_ascii(path, r"\\.\UNC\"))
            .or_else(|| path.strip_prefix(r"\\"))
            .ok_or_else(invalid_path)?;
        let (server, share, rest) = unc_parts(rest)?;
        (format!(r"\\{server}\{share}\"), rest, true)
    };
    let mut parent = extended(&root);
    let mut canonical = if unc { invariant_upper(&root)? } else { root };
    let tail = tail.trim_end_matches('\\');
    if !tail.is_empty() {
        for (i, name) in tail.split('\\').enumerate() {
            let folded = if sensitive(&parent)? {
                name.to_owned()
            } else {
                invariant_upper(name)?
            };
            if i != 0 {
                canonical.push('\\');
                parent.push('\\');
            }
            canonical.push_str(&folded);
            parent.push_str(name);
        }
    }
    Ok(canonical)
}

fn is_case_sensitive(handle: HANDLE) -> io::Result<bool> {
    let mut flags = 0_u32;
    // FileCaseSensitiveInfo writes one aligned DWORD into flags.
    let ok = unsafe {
        GetFileInformationByHandleEx(
            handle,
            FileCaseSensitiveInfo,
            (&mut flags as *mut u32).cast(),
            size_of::<u32>() as u32,
        )
    };
    if ok != 0 {
        return Ok(flags & FILE_CS_FLAG_CASE_SENSITIVE_DIR != 0);
    }
    let err = io::Error::last_os_error();
    if matches!(
        err.raw_os_error().map(|code| code as u32),
        Some(ERROR_INVALID_PARAMETER | ERROR_NOT_SUPPORTED | ERROR_INVALID_FUNCTION)
    ) {
        // A filesystem without case-sensitive lookup can safely fall back to folding.
        let ok = unsafe {
            GetVolumeInformationByHandleW(
                handle,
                null_mut(),
                0,
                null_mut(),
                null_mut(),
                &mut flags,
                null_mut(),
                0,
            )
        };
        if ok == 0 {
            return Err(io::Error::other(format!(
                "{err}; volume flags: {}",
                io::Error::last_os_error()
            )));
        }
        if flags & FILE_CASE_SENSITIVE_SEARCH == 0 {
            return Ok(false);
        }
    }
    Err(err)
}

fn invariant_upper(value: &str) -> io::Result<String> {
    let source = wide(value)?;
    let invariant = [0_u16];
    let map = |dest, length| {
        // The invariant locale and source are NUL-terminated. On the sizing
        // call the output is null, otherwise length matches its allocation.
        unsafe {
            LCMapStringEx(
                invariant.as_ptr(),
                LCMAP_UPPERCASE,
                source.as_ptr(),
                source.len() as i32,
                dest,
                length,
                null(),
                null(),
                0,
            )
        }
    };
    let required = map(null_mut(), 0);
    if required == 0 {
        return Err(io::Error::last_os_error());
    }
    let mut dest = vec![0_u16; required as usize];
    let n = map(dest.as_mut_ptr(), required);
    if n == 0 {
        return Err(io::Error::last_os_error());
    }
    String::from_utf16(&dest[..n as usize - 1]).map_err(|_| invalid_path())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::endpoint::endpoint_key;

    #[test]
    fn unc_shared_root_and_each_parent_match_go_canonicalization() {
        let mut visited = Vec::new();
        let canonical = canonical_final(
            r"\\?\UNC\Server\share\InsensitiveParent\SensitiveChild\école\é\",
            |path| {
                visited.push(path.to_owned());
                Ok(matches!(visited.len(), 2 | 4))
            },
        )
        .unwrap();
        assert_eq!(
            canonical,
            r"\\SERVER\SHARE\INSENSITIVEPARENT\SensitiveChild\ÉCOLE\é"
        );
        assert_eq!(
            visited,
            [
                r"\\?\UNC\Server\share\",
                r"\\?\UNC\Server\share\InsensitiveParent",
                r"\\?\UNC\Server\share\InsensitiveParent\SensitiveChild",
                r"\\?\UNC\Server\share\InsensitiveParent\SensitiveChild\école",
            ]
        );
        let root = canonical_final(r"\\?\UNC\server\share\", |_| {
            panic!("UNC root has no parent")
        })
        .unwrap();
        assert_eq!(
            endpoint_key("S-1-5-21-1-2-3-1001", &root),
            "d19c5a8bd4ffa7ddf72c1fc83dc997fa048de139f949f559b5363ecc6cfa4bfe"
        );
        let guid = canonical_final(
            r"\\?\vOlUmE{AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE}\Mixed\",
            |_| Ok(true),
        )
        .unwrap();
        assert_eq!(
            guid,
            r"\\?\Volume{aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee}\Mixed"
        );

        let mut queries = Vec::new();
        assert_eq!(
            final_path(|flags| {
                queries.push(flags);
                if flags == VOLUME_NAME_GUID {
                    return Err(io::Error::from_raw_os_error(ERROR_PATH_NOT_FOUND as i32));
                }
                Ok(r"\\?\UNC\Server\Share\".into())
            })
            .unwrap(),
            r"\\?\UNC\Server\Share\"
        );
        assert_eq!(queries, [VOLUME_NAME_GUID, VOLUME_NAME_DOS]);
        assert!(
            final_path(|flags| {
                assert_eq!(flags, VOLUME_NAME_GUID);
                Err(io::Error::from_raw_os_error(ERROR_NOT_SUPPORTED as i32))
            })
            .is_err()
        );
        assert!(
            final_path(|flags| {
                if flags == VOLUME_NAME_GUID {
                    Err(io::Error::from_raw_os_error(ERROR_PATH_NOT_FOUND as i32))
                } else {
                    Ok(r"\\?\C:\".into())
                }
            })
            .is_err()
        );
    }
}
