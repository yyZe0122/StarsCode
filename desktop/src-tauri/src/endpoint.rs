mod directory;
mod identity;
mod pipe;
mod workspace;
#[cfg(test)]
mod tests;

use std::collections::HashMap;
use std::fs::File;
use std::io::{self, Read};
use std::os::windows::fs::{MetadataExt, OpenOptionsExt};
use std::os::windows::io::{AsRawHandle, OwnedHandle};
use std::os::windows::process::CommandExt;
use std::path::{Path, PathBuf};
use std::process::{Child, ChildStderr, Command, ExitStatus, Stdio};
use std::ptr::null_mut;
use std::sync::{Mutex, OnceLock};
use std::time::Duration;

use sha2::{Digest, Sha256};
use tokio::sync::watch;
use tokio::time::{Instant, sleep_until, timeout_at};
use windows_sys::Win32::Foundation::{
    ERROR_ACCESS_DENIED, ERROR_FILE_NOT_FOUND, ERROR_PIPE_BUSY, ERROR_PRIVILEGE_NOT_HELD,
};
use windows_sys::Win32::Storage::FileSystem::{
    FILE_ATTRIBUTE_REPARSE_POINT, FILE_FLAG_OPEN_REPARSE_POINT, FILE_FLAG_OVERLAPPED,
    FILE_READ_ATTRIBUTES, FILE_READ_DATA, FILE_SHARE_READ, FILE_TYPE_DISK, FILE_WRITE_DATA,
    GetFileType, OPEN_EXISTING, READ_CONTROL, SECURITY_IDENTIFICATION, SECURITY_SQOS_PRESENT,
    SYNCHRONIZE,
};
use windows_sys::Win32::System::Pipes::{PeekNamedPipe, WaitNamedPipeW};
use windows_sys::Win32::System::Threading::{CREATE_NEW_PROCESS_GROUP, DETACHED_PROCESS};

use crate::wire::types::{BridgeError, BridgeResult, lower_hex};
use identity::Identity;
pub(crate) use pipe::Pipe;

const PIPE_PREFIX: &str = r"\\.\pipe\starscode-core-v1-";
const DIAL_BUDGET: Duration = Duration::from_secs(5);
const STARTUP_BUDGET: Duration = Duration::from_secs(10);
const PROBE_INTERVAL: Duration = Duration::from_millis(10);
const STARTUP_STDERR_BYTES: usize = 1024;
const STARTUP_STDERR_CHARS: usize = 512;

enum Probe {
    Connected(Pipe),
    NotRunning,
    Busy,
}

#[cfg(test)]
#[derive(Clone)]
pub(crate) struct FixtureCorePair {
    pub(crate) directory: PathBuf,
    pub(crate) sha256: String,
}

pub(crate) struct Endpoint {
    key: String,
    name: Vec<u16>,
    directory: PathBuf,
    identity: Identity,
    #[cfg(test)]
    pub(crate) fixture_pair: Option<FixtureCorePair>,
}

impl Endpoint {
    #[cfg(test)]
    pub(crate) fn fixture_name(&self) -> &[u16] {
        &self.name
    }

    #[cfg(test)]
    pub(crate) fn fixture_sddl(&self) -> String {
        self.identity.fixture_sddl()
    }

    pub(crate) fn from_environment() -> BridgeResult<Self> {
        Self::environment(true)
    }

    pub(crate) fn environment(create_home: bool) -> BridgeResult<Self> {
        let home = std::env::var("STARSCODE_HOME").or_else(|err| match err {
            std::env::VarError::NotPresent => Ok(String::new()),
            err => Err(BridgeError::local(
                "invalid_config_directory",
                err.to_string(),
            )),
        })?;
        if !home.trim().is_empty() {
            return Self::resolve_directory(home.trim(), create_home);
        }
        let home = std::env::home_dir()
            .ok_or_else(|| {
                BridgeError::local(
                    "invalid_config_directory",
                    "user home directory unavailable",
                )
            })?
            .join(".starscode");
        let home = home.to_str().ok_or_else(|| {
            BridgeError::local(
                "invalid_config_directory",
                "user home directory is not Unicode",
            )
        })?;
        Self::resolve_directory(home, create_home)
    }

    pub(crate) fn absent(&self) -> bool {
        // Don't acquire a connection (or extend the idle timer). Busy, denied
        // or otherwise unobservable endpoints are not evidence of absence.
        (unsafe { WaitNamedPipeW(self.name.as_ptr(), 1) } == 0)
            && io::Error::last_os_error().raw_os_error() == Some(ERROR_FILE_NOT_FOUND as i32)
    }

    pub(crate) fn key(&self) -> &str {
        &self.key
    }

    pub(crate) fn user_sid() -> io::Result<String> {
        Ok(Identity::current()?.user)
    }

    pub(crate) fn update_directory(path: &Path) -> io::Result<String> {
        let path = path.to_str().ok_or(io::ErrorKind::InvalidInput)?;
        let canonical = directory::canonical(path, None)?;
        if !canonical.starts_with(r"\\?\Volume") {
            return Err(io::ErrorKind::InvalidInput.into());
        }
        Ok(canonical)
    }

    pub(crate) fn resolve(config_dir: &str) -> BridgeResult<Self> {
        Self::resolve_directory(config_dir, false)
    }

    fn resolve_directory(config_dir: &str, create_home: bool) -> BridgeResult<Self> {
        let identity = Identity::current().map_err(identity_error)?;
        let create_for = create_home.then_some(identity.user.as_str());
        let directory = directory::canonical(config_dir, create_for).map_err(|err| {
            BridgeError::local("invalid_config_directory", format!("{config_dir}: {err}"))
        })?;
        let key = endpoint_key(&identity.user, &directory);
        let name = wide(&format!("{PIPE_PREFIX}{key}")).expect("derived pipe name contains no NUL");
        Ok(Self {
            key,
            name,
            directory: directory.into(),
            identity,
            #[cfg(test)]
            fixture_pair: None,
        })
    }

    fn probe(&self) -> BridgeResult<Probe> {
        let handle = open_existing(
            &self.name,
            FILE_READ_DATA | FILE_WRITE_DATA | FILE_READ_ATTRIBUTES | READ_CONTROL | SYNCHRONIZE,
            0,
            FILE_FLAG_OVERLAPPED | SECURITY_SQOS_PRESENT | SECURITY_IDENTIFICATION,
        );
        match handle {
            Ok(handle) => {
                let server = self
                    .identity
                    .verify_pipe(handle.as_raw_handle())
                    .map_err(identity_error)?;
                Ok(Probe::Connected(Pipe::new(handle, server)))
            }
            Err(err) => match err.raw_os_error().map(|code| code as u32) {
                Some(ERROR_FILE_NOT_FOUND) => Ok(Probe::NotRunning),
                Some(ERROR_PIPE_BUSY) => Ok(Probe::Busy),
                Some(ERROR_ACCESS_DENIED | ERROR_PRIVILEGE_NOT_HELD) => Err(identity_error(err)),
                _ => Err(BridgeError::transport(err)),
            },
        }
    }

    pub(crate) async fn dial(&self) -> BridgeResult<Pipe> {
        self.wait_for_pipe(Instant::now() + DIAL_BUDGET, || {
            BridgeError::local("transport_error", "pipe connection timed out")
        })
        .await
    }

    async fn dial_until(&self, deadline: Instant) -> BridgeResult<Pipe> {
        self.wait_for_pipe(deadline, startup_timeout).await
    }

    async fn wait_for_pipe(
        &self,
        deadline: Instant,
        timeout: fn() -> BridgeError,
    ) -> BridgeResult<Pipe> {
        while Instant::now() < deadline {
            match self.probe()? {
                Probe::Connected(pipe) => return Ok(pipe),
                Probe::NotRunning => {
                    return Err(BridgeError::local("not_running", "Core pipe is absent"));
                }
                Probe::Busy => sleep_until(deadline.min(Instant::now() + PROBE_INTERVAL)).await,
            }
        }
        Err(timeout())
    }

    pub(crate) async fn dial_or_launch(
        self: &std::sync::Arc<Self>,
        executable: &Path,
    ) -> BridgeResult<Pipe> {
        // Join an in-flight launch before its first, pre-initialization pipe can
        // be mistaken for a running Core by a second caller.
        let pending = startups()
            .lock()
            .unwrap()
            .get(&self.key)
            .map(Startup::subscribe);
        let (deadline, mut done) = if let Some(pending) = pending {
            pending
        } else {
            match self.dial().await {
                Err(err) if err.code == "not_running" => {}
                other => return other,
            }
            let mut attempts = startups().lock().unwrap();
            if let Some(attempt) = attempts.get(&self.key) {
                attempt.subscribe()
            } else {
                let deadline = Instant::now() + STARTUP_BUDGET;
                let (done, receiver) = watch::channel(None);
                attempts.insert(
                    self.key.clone(),
                    Startup {
                        deadline,
                        done: done.clone(),
                    },
                );
                let endpoint = self.clone();
                let executable = executable.to_owned();
                tokio::spawn(async move {
                    let result = tokio::select! {
                        biased;
                        _ = done.closed() => Err(BridgeError::local("closed", "startup caller closed")),
                        result = endpoint.start_until(&executable, deadline) => result,
                    };
                    let mut attempts = startups().lock().unwrap();
                    attempts.remove(&endpoint.key);
                    done.send_replace(Some(result));
                });
                (deadline, receiver)
            }
        };
        // The shared task owns the deadline, including the final child status
        // check. A competing receiver timeout could discard its exit details.
        let result = done
            .wait_for(Option::is_some)
            .await
            .expect("startup result is published before dropping its sender")
            .clone()
            .expect("startup finished");
        result?;
        self.dial_until(deadline).await
    }

    async fn start_until(&self, executable: &Path, deadline: Instant) -> BridgeResult<()> {
        match self.dial_until(deadline).await {
            Ok(_) => return Ok(()),
            Err(err) if err.code == "not_running" => {}
            Err(err) => return Err(err),
        }
        let directory = self.directory.clone();
        let path = executable.to_owned();
        #[cfg(test)]
        let fixture_pair = self.fixture_pair.clone();
        let preflight = tokio::task::spawn_blocking(move || {
            check_active_config(&directory)?;
            verify_core(
                &path,
                #[cfg(test)]
                fixture_pair,
            )
            .map_err(|err| {
                BridgeError::local("startup_failed", format!("{}: {err}", path.display()))
            })
        });
        let verified = timeout_at(deadline, preflight)
            .await
            .map_err(|_| startup_timeout())?
            .map_err(|err| BridgeError::local("startup_failed", err.to_string()))?;

        // Another application can win while we inspect the config and hash Core.
        match self.dial_until(deadline).await {
            Ok(_) => return Ok(()),
            Err(err) if err.code == "not_running" => {}
            Err(err) => return Err(err),
        }
        let mut child = match launch(executable, &self.directory, verified?) {
            Ok(child) => child,
            Err(err) => {
                return match self.dial_until(deadline).await {
                    Ok(_) => Ok(()),
                    Err(probe) if probe.code == "not_running" => Err(err),
                    Err(probe) => Err(probe),
                };
            }
        };
        self.wait_for_startup(&mut child, deadline).await
    }

    async fn wait_for_startup(&self, child: &mut Child, deadline: Instant) -> BridgeResult<()> {
        let mut first_connected = false;
        loop {
            // Probe after polling exit so another Core can win the election.
            let exited = child
                .try_wait()
                .map_err(|err| BridgeError::local("startup_failed", err.to_string()))?;
            if Instant::now() >= deadline {
                return Err(match exited {
                    Some(status) => startup_exit_error(status, child.stderr.take()),
                    None => startup_timeout(),
                });
            }
            match self.probe()? {
                Probe::Connected(_) if first_connected || exited.is_some() => return Ok(()),
                Probe::Connected(_) => {
                    // Listen precedes SQLite recovery. Close the first probe and
                    // wait for the successor that only Accept can create.
                    first_connected = true;
                    continue;
                }
                Probe::NotRunning => {
                    if let Some(status) = exited {
                        return Err(startup_exit_error(status, child.stderr.take()));
                    }
                }
                Probe::Busy => {}
            }
            sleep_until(deadline.min(Instant::now() + PROBE_INTERVAL)).await;
        }
    }
}

struct Startup {
    deadline: Instant,
    done: watch::Sender<Option<BridgeResult<()>>>,
}

impl Startup {
    fn subscribe(&self) -> (Instant, watch::Receiver<Option<BridgeResult<()>>>) {
        (self.deadline, self.done.subscribe())
    }
}

fn startups() -> &'static Mutex<HashMap<String, Startup>> {
    static STARTUPS: OnceLock<Mutex<HashMap<String, Startup>>> = OnceLock::new();
    STARTUPS.get_or_init(|| Mutex::new(HashMap::new()))
}

fn startup_timeout() -> BridgeError {
    BridgeError::local(
        "startup_failed",
        "Core did not become reachable within 10 seconds",
    )
}

fn startup_exit_error(status: ExitStatus, stderr: Option<ChildStderr>) -> BridgeError {
    let mut bytes = [0; STARTUP_STDERR_BYTES];
    let mut len = 0;
    if let Some(mut pipe) = stderr {
        // We own the only reader. A descendant can retain a writer, so never
        // wait for EOF or read beyond what Windows says is already buffered.
        while len < bytes.len() {
            let mut available = 0;
            let ok = unsafe {
                PeekNamedPipe(
                    pipe.as_raw_handle(),
                    null_mut(),
                    0,
                    null_mut(),
                    &mut available,
                    null_mut(),
                )
            };
            if ok == 0 || available == 0 {
                break;
            }
            let end = bytes.len().min(len + available as usize);
            match pipe.read(&mut bytes[len..end]) {
                Ok(0) | Err(_) => break,
                Ok(n) => len += n,
            }
        }
    }
    let summary = sanitize_startup_stderr(&bytes[..len]);
    let detail = if summary.is_empty() {
        format!("Core exited during startup ({status})")
    } else {
        format!("Core exited during startup ({status}): {summary}")
    };
    BridgeError::local("startup_failed", detail)
}

fn sanitize_startup_stderr(bytes: &[u8]) -> String {
    let mut bytes = &bytes[..bytes.len().min(STARTUP_STDERR_BYTES)];
    if bytes.len() == STARTUP_STDERR_BYTES
        && let Err(err) = std::str::from_utf8(bytes)
        && err.error_len().is_none()
    {
        bytes = &bytes[..err.valid_up_to()];
    }
    let text = String::from_utf8_lossy(bytes);
    let mut out = text
        .split(|ch: char| ch.is_control() || ch.is_whitespace())
        .filter(|word| !word.is_empty())
        .collect::<Vec<_>>()
        .join(" ");
    if let Some((end, _)) = out.char_indices().nth(STARTUP_STDERR_CHARS) {
        out.truncate(end);
        out.pop();
        out.push('…');
    }
    out
}

fn check_active_config(directory: &Path) -> BridgeResult<()> {
    for name in ["agent.local.json", "agent.json"] {
        let path = directory.join(name);
        // Inspect the leaf itself so a dangling local file cannot expose the fallback.
        let file = match File::options()
            .read(true)
            .custom_flags(FILE_FLAG_OPEN_REPARSE_POINT)
            .open(&path)
        {
            Ok(file) => file,
            Err(err) if err.raw_os_error() == Some(ERROR_FILE_NOT_FOUND as i32) => continue,
            Err(err) => {
                return Err(BridgeError::local(
                    "invalid_config",
                    format!("{}: {err}", path.display()),
                ));
            }
        };
        let metadata = file.metadata().map_err(|err| {
            BridgeError::local("invalid_config", format!("{}: {err}", path.display()))
        })?;
        // File owns a valid handle for the duration of this call.
        if !metadata.is_file()
            || metadata.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT != 0
            || unsafe { GetFileType(file.as_raw_handle()) } != FILE_TYPE_DISK
        {
            return Err(BridgeError::local(
                "invalid_config",
                format!("{} is not a regular file", path.display()),
            ));
        }
        return Ok(());
    }
    // Core supports first setup when neither candidate exists.
    Ok(())
}

fn verify_core(
    executable: &Path,
    #[cfg(test)] fixture_pair: Option<FixtureCorePair>,
) -> io::Result<File> {
    #[cfg(test)]
    if let Some(pair) = fixture_pair {
        return verify_paired_core(executable, &pair.directory, &pair.sha256);
    }
    let expected = option_env!("STARSCODE_CORE_SHA256")
        .ok_or_else(|| io::Error::other("this desktop build has no paired Core SHA-256"))?;
    let mut directory = std::env::current_exe()?;
    directory.pop();
    verify_paired_core(executable, &directory, expected)
}

fn verify_paired_core(executable: &Path, directory: &Path, expected: &str) -> io::Result<File> {
    if executable != directory.join("starscode.exe") {
        return Err(io::Error::other(
            "Core must be next to the desktop executable",
        ));
    }

    // Hold the checked file open without write/delete sharing through CreateProcess.
    let mut file = File::options()
        .read(true)
        .share_mode(FILE_SHARE_READ)
        .custom_flags(FILE_FLAG_OPEN_REPARSE_POINT)
        .open(executable)?;
    let metadata = file.metadata()?;
    if !metadata.is_file() || metadata.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT != 0 {
        return Err(io::Error::other("Core must be a regular file"));
    }
    let mut hash = Sha256::new();
    let mut buffer = [0; 64 * 1024];
    loop {
        let n = file.read(&mut buffer)?;
        if n == 0 {
            break;
        }
        hash.update(&buffer[..n]);
    }
    if lower_hex(&hash.finalize()) != expected {
        return Err(io::Error::other(format!(
            "Core SHA-256 mismatch, expected {expected} for this desktop build"
        )));
    }
    Ok(file)
}

fn launch(executable: &Path, directory: &Path, _verified: File) -> BridgeResult<Child> {
    Command::new(executable)
        .args(["core", "serve", "--config-dir"])
        .arg(directory)
        .creation_flags(DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|err| {
            BridgeError::local("startup_failed", format!("{}: {err}", executable.display()))
        })
}

fn identity_error(err: io::Error) -> BridgeError {
    BridgeError::local("identity_mismatch", err.to_string())
}

fn endpoint_key(user: &str, directory: &str) -> String {
    let mut hash = Sha256::new();
    hash.update(user.as_bytes());
    hash.update([0]);
    hash.update(directory.as_bytes());
    lower_hex(&hash.finalize())
}

fn wide(value: &str) -> io::Result<Vec<u16>> {
    if value.contains('\0') {
        return Err(io::Error::new(
            io::ErrorKind::InvalidInput,
            "unexpected NUL",
        ));
    }
    Ok(value.encode_utf16().chain([0]).collect())
}

fn open_existing(name: &[u16], access: u32, share: u32, flags: u32) -> io::Result<OwnedHandle> {
    use std::os::windows::io::FromRawHandle;
    use std::ptr::null;
    use windows_sys::Win32::Foundation::INVALID_HANDLE_VALUE;
    use windows_sys::Win32::Storage::FileSystem::CreateFileW;

    // Callers pass a NUL-terminated name. On success CreateFile transfers ownership.
    let handle = unsafe {
        CreateFileW(
            name.as_ptr(),
            access,
            share,
            null(),
            OPEN_EXISTING,
            flags,
            null_mut(),
        )
    };
    if handle == INVALID_HANDLE_VALUE {
        return Err(io::Error::last_os_error());
    }
    Ok(unsafe { OwnedHandle::from_raw_handle(handle) })
}
