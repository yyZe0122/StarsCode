//! Page-file backed, session-local and named by the existing one-shot handoff.
//! Only the creator writes. Staging keeps its read handle until the new GUI takes over.
use std::ptr::null_mut;

use windows_sys::Win32::Foundation::{INVALID_HANDLE_VALUE, LocalFree};
use windows_sys::Win32::Security::Authorization::{
    ConvertStringSecurityDescriptorToSecurityDescriptorW, SDDL_REVISION_1,
};
use windows_sys::Win32::Security::SECURITY_ATTRIBUTES;
use windows_sys::Win32::System::Memory::{
    CreateFileMappingW, FILE_MAP_READ, FILE_MAP_WRITE, MapViewOfFile, OpenFileMappingW,
    PAGE_READWRITE, UnmapViewOfFile,
};

use super::super::{identity::Identity, release::digest};
use super::*;

const CAPACITY: usize = 64 << 10;

pub(super) struct Mapping {
    _handle: OwnedHandle,
    pub identity: Identity,
    pub hash: String,
}

impl Mapping {
    pub fn create(ticket: &Ticket, identity: Identity) -> Result<Self> {
        let bytes = serde_json::to_vec(&identity).map_err(|_| Failure::Environment)?;
        if bytes.len() > CAPACITY - 4 {
            return Err(Failure::Environment);
        }
        let sid = Bridge::update_user_sid().map_err(|_| Failure::Environment)?;
        let acl = wide(format!("O:{sid}D:P(A;;GR;;;{sid})"));
        let mut descriptor = null_mut();
        if unsafe {
            ConvertStringSecurityDescriptorToSecurityDescriptorW(
                acl.as_ptr(),
                SDDL_REVISION_1,
                &mut descriptor,
                null_mut(),
            )
        } == 0
        {
            return Err(Failure::Environment);
        }
        let attrs = SECURITY_ATTRIBUTES {
            nLength: size_of::<SECURITY_ATTRIBUTES>() as u32,
            lpSecurityDescriptor: descriptor,
            bInheritHandle: 0,
        };
        let name = wide(ticket.name("Launch"));
        let raw = unsafe {
            CreateFileMappingW(
                INVALID_HANDLE_VALUE,
                &attrs,
                PAGE_READWRITE,
                0,
                CAPACITY as u32,
                name.as_ptr(),
            )
        };
        let exists = unsafe { GetLastError() } == ERROR_ALREADY_EXISTS;
        unsafe { LocalFree(descriptor) };
        if raw.is_null() {
            return Err(Failure::Environment);
        }
        let handle = unsafe { OwnedHandle::from_raw_handle(raw) };
        if exists {
            return Err(Failure::Busy);
        }
        let view = unsafe { MapViewOfFile(raw, FILE_MAP_WRITE, 0, 0, CAPACITY) };
        if view.Value.is_null() {
            return Err(Failure::Environment);
        }
        // The fixed-size view is private until the installer is launched.
        unsafe {
            let dst = std::slice::from_raw_parts_mut(view.Value.cast::<u8>(), CAPACITY);
            dst[..4].copy_from_slice(&(bytes.len() as u32).to_le_bytes());
            dst[4..4 + bytes.len()].copy_from_slice(&bytes);
            UnmapViewOfFile(view);
        }
        Ok(Self {
            _handle: handle,
            identity,
            hash: digest(&bytes),
        })
    }

    pub fn open(ticket: &Ticket) -> Result<Option<Self>> {
        let name = wide(ticket.name("Launch"));
        let raw = unsafe { OpenFileMappingW(FILE_MAP_READ, 0, name.as_ptr()) };
        if raw.is_null() {
            return if unsafe { GetLastError() } == ERROR_FILE_NOT_FOUND {
                Ok(None)
            } else {
                Err(Failure::Environment)
            };
        }
        let handle = unsafe { OwnedHandle::from_raw_handle(raw) };
        let view = unsafe { MapViewOfFile(raw, FILE_MAP_READ, 0, 0, CAPACITY) };
        if view.Value.is_null() {
            return Err(Failure::Environment);
        }
        let mut buf = vec![0u8; CAPACITY];
        unsafe {
            std::ptr::copy_nonoverlapping(view.Value.cast::<u8>(), buf.as_mut_ptr(), CAPACITY);
            UnmapViewOfFile(view);
        }
        let len = u32::from_le_bytes(buf[..4].try_into().unwrap()) as usize;
        let bytes = buf[4..].get(..len).ok_or(Failure::Environment)?;
        let identity = serde_json::from_slice(bytes).map_err(|_| Failure::Environment)?;
        Ok(Some(Self {
            _handle: handle,
            identity,
            hash: digest(bytes),
        }))
    }
}

#[cfg(test)]
mod tests {
    use super::super::super::random;
    use super::*;

    #[test]
    fn profile_binding_is_read_only_bounded_and_pinned_until_takeover() {
        let ticket = Ticket::parse(&format!("42.{}.en", random().unwrap()), "2.10.0").unwrap();
        let mut identity: Identity = serde_json::from_value(serde_json::json!({
            "launch": {"cwd":r"C:\demo","home":r"C:\demo\home","webview":r"C:\demo\webview"},
            "endpoint":"a".repeat(64),"profile":"isolated"
        }))
        .unwrap();
        assert!(Mapping::open(&ticket).unwrap().is_none());
        let parent = Mapping::create(&ticket, identity.clone()).unwrap();
        let staged = Mapping::open(&ticket).unwrap().unwrap();
        assert_eq!(staged.identity, identity);
        assert_eq!(staged.hash, parent.hash);
        assert_eq!(
            ticket.identity_ready(56, "release", &staged.hash),
            ticket.identity_ready(56, "release", &parent.hash)
        );
        assert_ne!(
            ticket.identity_ready(56, "release", &parent.hash),
            ticket.identity_ready(56, "release", "other")
        );
        let name = wide(ticket.name("Launch"));
        assert!(unsafe { OpenFileMappingW(FILE_MAP_WRITE, 0, name.as_ptr()) }.is_null());
        drop(parent);
        assert_eq!(Mapping::open(&ticket).unwrap().unwrap().identity, identity);
        drop(staged);
        assert!(Mapping::open(&ticket).unwrap().is_none());
        let scope = identity.scope();
        identity.profile = "other".into();
        assert_ne!(identity.scope(), scope);
        identity.profile = "isolated".into();
        identity.endpoint = "b".repeat(64);
        assert_ne!(identity.scope(), scope);
        identity.profile = "a".repeat(CAPACITY);
        assert_eq!(
            Mapping::create(&ticket, identity).err(),
            Some(Failure::Environment)
        );
    }
}
