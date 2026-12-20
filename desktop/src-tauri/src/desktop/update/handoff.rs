//! One handoff per verified installer. The old window owns Commit and Cancel.
//! Only the staged process holds Ready open, for the lifetime of its wait.
use std::ffi::OsString;
use std::os::windows::ffi::OsStringExt;
use std::os::windows::io::{AsRawHandle, FromRawHandle, OwnedHandle};
use std::path::{Path, PathBuf};
use std::ptr::null;
use std::sync::Arc;
use std::time::{Duration, Instant};

use starscode_desktop_bridge::{Bridge, ConnectionState};
use windows::Win32::System::Com::{COINIT_APARTMENTTHREADED, CoInitializeEx, CoUninitialize};
use windows::Win32::UI::Shell::{
    SEE_MASK_NOASYNC, SEE_MASK_NOCLOSEPROCESS, SHELLEXECUTEINFOW, ShellExecuteExW,
};
use windows::Win32::UI::WindowsAndMessaging::SW_SHOWNORMAL;
use windows::core::PCWSTR;
use windows_sys::Win32::Foundation::{
    ERROR_ALREADY_EXISTS, ERROR_FILE_NOT_FOUND, GetLastError, WAIT_OBJECT_0, WAIT_TIMEOUT,
};
use windows_sys::Win32::Storage::FileSystem::SYNCHRONIZE;
use windows_sys::Win32::System::Threading::{
    CreateEventW, GetExitCodeProcess, GetProcessId, OpenEventW, OpenProcess,
    PROCESS_QUERY_LIMITED_INFORMATION, QueryFullProcessImageNameW, SetEvent, WaitForSingleObject,
};

use super::install::{local_data, wide};
use super::release::{installer_name, valid_digest, version};
use super::{Context, Event, Failure, Installation, Installer, Language, Offer, Result, Stage};

mod mapping;
mod replace;
mod staged;
#[cfg(test)]
mod tests;

pub(crate) use staged::{Restart, Startup, early};

const GUI: &str = "starscode-desktop.exe";
const CORE: &str = "starscode.exe";
const POLL: Duration = Duration::from_millis(100);
const CORE_WAIT: Duration = Duration::from_secs(90);

fn signaled(handle: &impl AsRawHandle, ms: u32) -> Result<bool> {
    match unsafe { WaitForSingleObject(handle.as_raw_handle(), ms) } {
        WAIT_OBJECT_0 => Ok(true),
        WAIT_TIMEOUT => Ok(false),
        _ => Err(Failure::Installation),
    }
}

fn signal(event: &OwnedHandle) -> Result<()> {
    if unsafe { SetEvent(event.as_raw_handle()) } == 0 {
        return Err(Failure::Installation);
    }
    Ok(())
}

fn create_event(name: &str, ready: bool) -> Result<OwnedHandle> {
    let name = wide(name);
    let raw = unsafe { CreateEventW(null(), 1, ready.into(), name.as_ptr()) };
    if raw.is_null() {
        return Err(Failure::Installation);
    }
    let exists = unsafe { GetLastError() } == ERROR_ALREADY_EXISTS;
    let event = unsafe { OwnedHandle::from_raw_handle(raw) };
    if exists {
        return Err(Failure::Busy);
    }
    Ok(event)
}

fn open_event(name: &str) -> Result<Option<OwnedHandle>> {
    let name = wide(name);
    let raw = unsafe { OpenEventW(SYNCHRONIZE, 0, name.as_ptr()) };
    if raw.is_null() {
        return if unsafe { GetLastError() } == ERROR_FILE_NOT_FOUND {
            Ok(None)
        } else {
            Err(Failure::Installation)
        };
    }
    Ok(Some(unsafe { OwnedHandle::from_raw_handle(raw) }))
}

fn present(name: &str) -> Result<bool> {
    match open_event(name)? {
        Some(event) => signaled(&event, 0),
        None => Ok(false),
    }
}

fn image(process: &OwnedHandle, expected: &Path) -> Result<()> {
    let mut path = vec![0u16; 32768];
    let mut len = path.len() as u32;
    if unsafe {
        QueryFullProcessImageNameW(process.as_raw_handle(), 0, path.as_mut_ptr(), &mut len)
    } == 0
        || Path::new(&OsString::from_wide(&path[..len as usize])) != expected
        || signaled(process, 0)?
    {
        return Err(Failure::Installation);
    }
    Ok(())
}

fn open_image(pid: u32, expected: &Path) -> Result<OwnedHandle> {
    let raw = unsafe { OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION | SYNCHRONIZE, 0, pid) };
    if raw.is_null() {
        return Err(Failure::Installation);
    }
    let process = unsafe { OwnedHandle::from_raw_handle(raw) };
    image(&process, expected)?;
    Ok(process)
}

fn exited_cleanly(process: &OwnedHandle) -> Result<()> {
    let mut code = 0;
    if !signaled(process, 0)?
        || unsafe { GetExitCodeProcess(process.as_raw_handle(), &mut code) } == 0
        || code != 0
    {
        return Err(Failure::Changed);
    }
    Ok(())
}

fn pid(value: &str) -> Result<u32> {
    let id = value.parse::<u32>().map_err(|_| Failure::Installation)?;
    if id == 0 || id.to_string() != value {
        return Err(Failure::Installation);
    }
    Ok(id)
}

struct Ticket {
    window: u32,
    nonce: String,
    language: Language,
    target: String,
}

impl Ticket {
    fn parse(token: &str, target: &str) -> Result<Self> {
        let mut parts = token.split('.');
        let window = pid(parts.next().unwrap())?;
        let nonce = parts.next().ok_or(Failure::Installation)?;
        let language = match parts.next() {
            Some("zh") => Language::Zh,
            Some("en") => Language::En,
            _ => return Err(Failure::Installation),
        };
        if parts.next().is_some()
            || nonce.len() != 32
            || !nonce
                .bytes()
                .all(|c| c.is_ascii_digit() || (b'a'..=b'f').contains(&c))
            || version(target).is_none()
        {
            return Err(Failure::Installation);
        }
        Ok(Self {
            window,
            nonce: nonce.into(),
            language,
            target: target.into(),
        })
    }

    fn token(&self) -> String {
        let lang = match self.language {
            Language::Zh => "zh",
            Language::En => "en",
        };
        format!("{}.{}.{lang}", self.window, self.nonce)
    }

    fn name(&self, kind: &str) -> String {
        format!(
            r"Local\StarsCodeDesktopUpdate-{}-{}-{kind}",
            self.token(),
            self.target
        )
    }

    fn installer(&self) -> Result<PathBuf> {
        Ok(local_data()?
            .join(format!("StarsCode-Update-{}", self.nonce))
            .join(installer_name(&self.target)))
    }

    fn identity_ready(&self, setup: u32, release: &str, identity: &str) -> String {
        self.name(&format!("Identity-{setup}-{release}-{identity}"))
    }
}

fn bound_ready(ready: &str, identity: &str) -> Result<bool> {
    if !present(ready)? {
        return Ok(false);
    }
    if !present(identity)? {
        return Err(Failure::Environment);
    }
    Ok(true)
}

fn peer(bridge: &Bridge, install: &Installation) -> Result<Arc<OwnedHandle>> {
    let connection = bridge.connection_state();
    let instance = match &*connection.borrow() {
        ConnectionState::Connected { negotiated } => negotiated.instance_id.clone(),
        _ => return Err(Failure::Changed),
    };
    let process = bridge
        .update_peer(&instance)
        .map_err(|_| Failure::Changed)?;
    image(&process, &install.dir.join(CORE))?;
    Ok(process)
}

pub(super) fn paired(bridge: &Bridge, install: &Installation) -> Result<()> {
    peer(bridge, install).map(drop)
}

fn launch(installer: &Installer, dir: &Path, ticket: &Ticket) -> Result<OwnedHandle> {
    if installer.path() != ticket.installer()? {
        return Err(Failure::Installation);
    }
    let file = wide(installer.path());
    let dir = wide(dir);
    let args = wide(format!("/S /SCUPDATE={}", ticket.token()));
    // Keep the Internet zone and the shell's normal security prompts.
    let mut exec = SHELLEXECUTEINFOW {
        cbSize: size_of::<SHELLEXECUTEINFOW>() as u32,
        fMask: SEE_MASK_NOCLOSEPROCESS | SEE_MASK_NOASYNC,
        lpFile: PCWSTR(file.as_ptr()),
        lpDirectory: PCWSTR(dir.as_ptr()),
        lpParameters: PCWSTR(args.as_ptr()),
        nShow: SW_SHOWNORMAL.0,
        ..Default::default()
    };
    unsafe { CoInitializeEx(None, COINIT_APARTMENTTHREADED) }
        .ok()
        .map_err(|_| Failure::Installation)?;
    let result = unsafe { ShellExecuteExW(&mut exec) };
    unsafe { CoUninitialize() };
    if result.is_err() || exec.hProcess.is_invalid() {
        return Err(Failure::Installation);
    }
    Ok(unsafe { OwnedHandle::from_raw_handle(exec.hProcess.0) })
}

fn clean_after_setup(process: OwnedHandle, file: PathBuf) -> Result<()> {
    std::thread::Builder::new()
        .name("desktop-update-cleanup".into())
        .spawn(move || {
            if matches!(signaled(&process, u32::MAX), Ok(true)) {
                let _ = std::fs::remove_file(&file);
                let _ = std::fs::remove_dir(file.parent().unwrap());
            }
        })
        .map_err(|_| Failure::Installation)?;
    Ok(())
}

pub(super) struct Ready {
    setup: OwnedHandle,
    file: PathBuf,
    cancel: OwnedHandle,
    commit: OwnedHandle,
    ready_name: String,
    identity_name: String,
    _launch: mapping::Mapping,
    peer: Arc<OwnedHandle>,
    sent: bool,
}

impl Drop for Ready {
    fn drop(&mut self) {
        if !self.sent {
            let _ = signal(&self.cancel);
            // Give ExecWait time to unwind before Installer removes its file.
            if matches!(signaled(&self.setup, 5000), Ok(false))
                && image(&self.setup, &self.file).is_ok()
                && let Ok(setup) = self.setup.try_clone()
            {
                let _ = clean_after_setup(setup, self.file.clone());
            }
        }
    }
}

fn wait_until(timeout: Duration, mut check: impl FnMut() -> Result<bool>) -> Result<()> {
    let deadline = Instant::now() + timeout;
    while Instant::now() < deadline {
        if check()? {
            return Ok(());
        }
        std::thread::sleep(POLL);
    }
    Err(Failure::Timeout)
}

pub(super) fn start(ctx: &Context<'_>, installer: &Installer, offer: &Offer) -> Result<Ready> {
    let peer = peer(&ctx.page.bridge, &offer.install)?;
    // The download directory already has a fresh 128-bit random name.
    let nonce = installer
        .path()
        .parent()
        .and_then(Path::file_name)
        .and_then(|s| s.to_str())
        .and_then(|s| s.strip_prefix("StarsCode-Update-"))
        .ok_or(Failure::Installation)?;
    let ticket = Ticket {
        window: std::process::id(),
        nonce: nonce.into(),
        language: ctx.page.language,
        target: offer.release.latest().into(),
    };
    let fingerprint = offer.release.fingerprint();
    let launch_identity = mapping::Mapping::create(&ticket, ctx.identity()?)?;
    let cancel = create_event(&ticket.name("Cancel"), false)?;
    let commit = create_event(&ticket.name(&format!("Commit-{fingerprint}")), false)?;
    ctx.current()?;
    let deadline = Instant::now() + Duration::from_secs(60);
    let setup = launch(installer, &offer.install.dir, &ticket)?;
    let setup_id = unsafe { GetProcessId(setup.as_raw_handle()) };
    let ready = Ready {
        setup,
        file: installer.path().to_owned(),
        cancel,
        commit,
        peer,
        sent: false,
        ready_name: ticket.name(&format!("Ready-{setup_id}-{fingerprint}")),
        identity_name: ticket.identity_ready(setup_id, &fingerprint, &launch_identity.hash),
        _launch: launch_identity,
    };
    image(&ready.setup, installer.path())?;
    wait_until(deadline.saturating_duration_since(Instant::now()), || {
        ctx.current()?;
        ready.live()
    })
    .map_err(|e| e.timeout(Failure::SetupTimeout))?;
    Ok(ready)
}

impl Ready {
    fn live(&self) -> Result<bool> {
        if signaled(&self.setup, 0)? {
            return Err(Failure::Installation);
        }
        bound_ready(&self.ready_name, &self.identity_name)
    }

    pub(super) fn require_ready(&self) -> Result<()> {
        if !self.live()? {
            return Err(Failure::Installation);
        }
        Ok(())
    }

    pub(super) fn commit(mut self, ctx: &Context<'_>, offer: &Offer) -> Result<()> {
        if ctx.installed()? != offer.install {
            return Err(Failure::Changed);
        }
        self.require_ready()?;
        {
            let state = ctx.updates.state.lock().unwrap();
            ctx.check(&state)?;
            if !matches!(state.stage, Stage::Committing(_)) || signaled(self.peer.as_ref(), 0)? {
                return Err(Failure::Changed);
            }
            ctx.page
                .bridge
                .pause_for_update(&self.peer)
                .map_err(|err| {
                    if err.code == "busy" {
                        Failure::Busy
                    } else {
                        Failure::Changed
                    }
                })?;
        }
        if let Err(error) = self.wait_and_commit(ctx, offer) {
            let _ = signal(&self.cancel);
            let mut state = ctx.updates.state.lock().unwrap();
            if ctx.owns(&state) {
                let error = if state.stage == Stage::Cancelled {
                    Failure::Cancelled
                } else {
                    error
                };
                state.stage = Stage::Idle;
                let _ = ctx.page.events.send(Event::Failed { code: error.code() });
            }
            // The worker discards results for superseded generations. Publish
            // failure to the owning page before invalidating this generation.
            ctx.page.bridge.resume_after_update();
            return Err(error);
        }
        (ctx.page.exit)();
        Ok(())
    }

    fn wait_and_commit(&mut self, ctx: &Context<'_>, offer: &Offer) -> Result<()> {
        wait_until(CORE_WAIT, || {
            ctx.current()?;
            self.require_ready()?;
            signaled(self.peer.as_ref(), 0)
        })
        .map_err(|e| e.timeout(Failure::CoreTimeout))?;
        exited_cleanly(&self.peer)?;
        ctx.identity()?;
        if Installation::current(&offer.install.current)? != offer.install {
            return Err(Failure::Changed);
        }
        offer.install.authorize(&offer.release, false)?;
        let mut state = ctx.updates.state.lock().unwrap();
        ctx.check(&state)?;
        if !matches!(state.stage, Stage::Committing(_)) || !ctx.page.bridge.update_endpoint_absent()
        {
            return Err(Failure::Busy);
        }
        self.require_ready()?;
        signal(&self.commit)?;
        self.sent = true;
        state.stage = Stage::Committed;
        Ok(())
    }
}
