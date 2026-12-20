use std::ffi::c_void;
use std::io;
use std::mem::size_of;
use std::os::windows::io::{AsRawHandle, FromRawHandle, OwnedHandle};
use std::ptr::null_mut;

use windows_sys::Win32::Foundation::{ERROR_INSUFFICIENT_BUFFER, ERROR_SUCCESS, HANDLE, LocalFree};
use windows_sys::Win32::Security::Authorization::{
    ConvertSidToStringSidW, GetSecurityInfo, SE_FILE_OBJECT,
};
use windows_sys::Win32::Security::{
    ACCESS_ALLOWED_ACE, ACE_HEADER, ACL, DACL_SECURITY_INFORMATION, GetAce,
    GetSecurityDescriptorControl, GetTokenInformation, OWNER_SECURITY_INFORMATION, PSID,
    SE_DACL_PROTECTED, TOKEN_ELEVATION, TOKEN_INFORMATION_CLASS, TOKEN_MANDATORY_LABEL,
    TOKEN_QUERY, TOKEN_USER, TokenElevation, TokenIntegrityLevel, TokenUser,
};
use windows_sys::Win32::Storage::FileSystem::{FILE_ALL_ACCESS, SYNCHRONIZE};
use windows_sys::Win32::System::Pipes::GetNamedPipeServerProcessId;
use windows_sys::Win32::System::SystemServices::ACCESS_ALLOWED_ACE_TYPE;
use windows_sys::Win32::System::Threading::{
    GetCurrentProcess, OpenProcess, OpenProcessToken, PROCESS_QUERY_LIMITED_INFORMATION,
};

#[derive(PartialEq, Eq)]
pub(super) struct Identity {
    pub(super) user: String,
    integrity: String,
    elevated: u32,
}

impl Identity {
    #[cfg(test)]
    pub(super) fn fixture_sddl(&self) -> String {
        format!(
            "O:{}D:P(A;;FA;;;{})S:(ML;;NW;;;{})",
            self.user, self.user, self.integrity
        )
    }

    #[cfg(test)]
    pub(super) fn change_fixture_integrity(&mut self) {
        self.integrity.push('0');
    }

    pub(super) fn current() -> io::Result<Self> {
        // This pseudo-handle refers to the running process and is never closed.
        Self::of_process(unsafe { GetCurrentProcess() })
    }

    fn of_process(process: HANDLE) -> io::Result<Self> {
        let mut token = null_mut();
        // On success OpenProcessToken returns a distinct owned handle.
        if unsafe { OpenProcessToken(process, TOKEN_QUERY, &mut token) } == 0 {
            return Err(os_error("open process token"));
        }
        let token = unsafe { OwnedHandle::from_raw_handle(token) };
        let user = token_info(token.as_raw_handle(), TokenUser)?;
        let integrity = token_info(token.as_raw_handle(), TokenIntegrityLevel)?;
        let mut elevated = TOKEN_ELEVATION::default();
        let mut bytes = 0;
        // TokenElevation requires its fixed-size output buffer on the first call.
        let ok = unsafe {
            GetTokenInformation(
                token.as_raw_handle(),
                TokenElevation,
                (&mut elevated as *mut TOKEN_ELEVATION).cast(),
                size_of::<TOKEN_ELEVATION>() as u32,
                &mut bytes,
            )
        };
        if ok == 0 {
            return Err(os_error("read process token elevation"));
        }
        // Each call fills its aligned buffer with the corresponding structure.
        // The SIDs point into those same buffers, which stay alive during conversion.
        unsafe {
            Ok(Self {
                user: sid_text((*user.as_ptr().cast::<TOKEN_USER>()).User.Sid)?,
                integrity: sid_text(
                    (*integrity.as_ptr().cast::<TOKEN_MANDATORY_LABEL>())
                        .Label
                        .Sid,
                )?,
                elevated: elevated.TokenIsElevated,
            })
        }
    }

    pub(super) fn verify_pipe(&self, handle: HANDLE) -> io::Result<OwnedHandle> {
        self.verify_pipe_using(handle, |handle, pid| {
            // The server PID comes from the same pipe instance as its descriptor.
            if unsafe { GetNamedPipeServerProcessId(handle, pid) } == 0 {
                return Err(os_error("query pipe server PID"));
            }
            Ok(())
        })
    }

    pub(super) fn verify_pipe_using(
        &self,
        handle: HANDLE,
        server_pid: impl FnOnce(HANDLE, &mut u32) -> io::Result<()>,
    ) -> io::Result<OwnedHandle> {
        self.verify_security(handle)?;
        let mut pid = 0;
        server_pid(handle, &mut pid)?;
        let process =
            unsafe { OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION | SYNCHRONIZE, 0, pid) };
        if process.is_null() {
            return Err(os_error("open pipe server process"));
        }
        let process = unsafe { OwnedHandle::from_raw_handle(process) };
        let peer = Self::of_process(process.as_raw_handle())?;
        if &peer != self {
            return Err(io::Error::other(
                "pipe server user, integrity or elevation differs",
            ));
        }
        // Keep the process object we authenticated, even if its PID is recycled.
        Ok(process)
    }

    fn verify_security(&self, handle: HANDLE) -> io::Result<()> {
        let mut owner = null_mut();
        let mut dacl: *mut ACL = null_mut();
        let mut descriptor = null_mut();
        // Ownership of the returned descriptor (including owner and DACL) is local.
        let status = unsafe {
            GetSecurityInfo(
                handle,
                SE_FILE_OBJECT,
                OWNER_SECURITY_INFORMATION | DACL_SECURITY_INFORMATION,
                &mut owner,
                null_mut(),
                &mut dacl,
                null_mut(),
                &mut descriptor,
            )
        };
        if status != ERROR_SUCCESS {
            return Err(io::Error::other(format!(
                "query pipe security: {}",
                io::Error::from_raw_os_error(status as i32)
            )));
        }
        let descriptor = LocalMemory(descriptor);
        if unsafe { sid_text(owner) }? != self.user {
            return Err(io::Error::other("pipe owner differs from the current user"));
        }
        let mut control = 0;
        let mut revision = 0;
        if unsafe { GetSecurityDescriptorControl(descriptor.0, &mut control, &mut revision) } == 0 {
            return Err(os_error("query pipe security control"));
        }
        if control & SE_DACL_PROTECTED == 0 || dacl.is_null() || unsafe { (*dacl).AceCount } != 1 {
            return Err(io::Error::other("unexpected pipe DACL"));
        }
        let mut ace = null_mut();
        if unsafe { GetAce(dacl, 0, &mut ace) } == 0 {
            return Err(os_error("read pipe ACE"));
        }
        // Read the common header before interpreting it as an allowed ACE.
        let header = unsafe { &*ace.cast::<ACE_HEADER>() };
        if header.AceType != ACCESS_ALLOWED_ACE_TYPE as u8
            || header.AceFlags != 0
            || usize::from(header.AceSize) < size_of::<ACCESS_ALLOWED_ACE>()
        {
            return Err(io::Error::other("unexpected pipe ACE header"));
        }
        let ace = unsafe { &*ace.cast::<ACCESS_ALLOWED_ACE>() };
        if ace.Mask != FILE_ALL_ACCESS
            || unsafe { sid_text((&raw const ace.SidStart).cast_mut().cast()) }? != self.user
        {
            return Err(io::Error::other("unexpected pipe ACE permissions or user"));
        }
        Ok(())
    }
}

fn token_info(token: HANDLE, class: TOKEN_INFORMATION_CLASS) -> io::Result<Vec<usize>> {
    let mut bytes = 0;
    // A sizing query writes only the required length.
    let result = unsafe { GetTokenInformation(token, class, null_mut(), 0, &mut bytes) };
    if result != 0
        || io::Error::last_os_error().raw_os_error() != Some(ERROR_INSUFFICIENT_BUFFER as i32)
    {
        return Err(os_error("measure process token information"));
    }
    let mut storage = vec![0_usize; (bytes as usize).div_ceil(size_of::<usize>())];
    let ok = unsafe {
        GetTokenInformation(token, class, storage.as_mut_ptr().cast(), bytes, &mut bytes)
    };
    if ok == 0 {
        return Err(os_error("read process token information"));
    }
    Ok(storage)
}

struct LocalMemory(*mut c_void);

impl Drop for LocalMemory {
    fn drop(&mut self) {
        // The pointer came from a Win32 API that allocates with LocalAlloc.
        unsafe { LocalFree(self.0) };
    }
}

// sid must come from a live token buffer or security descriptor.
unsafe fn sid_text(sid: PSID) -> io::Result<String> {
    let mut text = null_mut();
    if sid.is_null() || unsafe { ConvertSidToStringSidW(sid, &mut text) } == 0 {
        return Err(os_error("convert SID to text"));
    }
    let memory = LocalMemory(text.cast());
    let mut len = 0;
    // ConvertSidToStringSidW returns a NUL-terminated UTF-16 string.
    unsafe {
        while *text.add(len) != 0 {
            len += 1;
        }
        String::from_utf16(std::slice::from_raw_parts(memory.0.cast(), len))
            .map_err(|err| io::Error::new(io::ErrorKind::InvalidData, err))
    }
}

fn os_error(operation: &str) -> io::Error {
    io::Error::other(format!("{operation}: {}", io::Error::last_os_error()))
}
