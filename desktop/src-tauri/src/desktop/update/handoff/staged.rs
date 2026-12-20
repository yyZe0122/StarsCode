use std::fs;
use std::os::windows::fs::MetadataExt;
use std::process::{Child, Command};

use windows::Win32::UI::WindowsAndMessaging::{MB_ICONERROR, MB_OK, MessageBoxW};
use windows::core::w;
use windows_sys::Win32::Storage::FileSystem::FILE_ATTRIBUTE_REPARSE_POINT;
use windows_sys::Win32::System::Threading::EVENT_MODIFY_STATE;

use super::super::install::{Registry, directory, standard_environment};
use super::super::release::modulus;
use super::replace::{Batch, Outcome, Switch, Values};
use super::*;

#[cfg(test)]
mod tests;

const STAGED: &str = "--staged-update";
const CLEANUP: &str = "--update-cleanup";
const WINDOW_WAIT: Duration = Duration::from_secs(30);

pub(crate) enum Startup {
    Exit(i32),
    Desktop(Option<Restart>),
}

// This entry point runs before Tauri, WebView and the normal Core bridge. A
// copy left in the staging location can never become an ordinary application.
pub(crate) fn early() -> Startup {
    let args: Vec<_> = std::env::args_os().skip(1).collect();
    let staged = std::env::current_exe()
        .ok()
        .is_some_and(|path| path.ends_with(Path::new(".install").join(GUI)));
    startup(staged, &args)
}

fn startup(staged: bool, args: &[OsString]) -> Startup {
    if !staged && !args.iter().any(|arg| arg == STAGED || arg == CLEANUP) {
        return Startup::Desktop(None);
    }
    let Some(args) = args
        .iter()
        .map(|arg| arg.to_str())
        .collect::<Option<Vec<_>>>()
    else {
        return Startup::Exit(2);
    };
    if !staged && let [CLEANUP, token, setup, target] = args.as_slice() {
        // An expired cleanup authorization must not prevent normal startup.
        return Startup::Desktop(cleanup(token, setup, target).ok());
    }
    Startup::Exit(if run(&args).is_ok() { 0 } else { 2 })
}

fn trusted_build() -> Result<String> {
    if !standard_environment()
        || option_env!("STARSCODE_UPDATE_PUBLIC_KEY")
            .and_then(modulus)
            .is_none()
    {
        return Err(Failure::Installation);
    }
    let config: serde_json::Value =
        serde_json::from_str(option_env!("TAURI_CONFIG").unwrap_or_default())
            .map_err(|_| Failure::Installation)?;
    let current = config["version"].as_str().ok_or(Failure::Installation)?;
    version(current).ok_or(Failure::Installation)?;
    Ok(current.to_owned())
}

pub(super) fn arguments(
    args: &[&str],
    build: &str,
    embedded: Option<&str>,
) -> Result<(Ticket, u32)> {
    let [STAGED, token, setup, target, desktop, core] = args else {
        return Err(Failure::Installation);
    };
    if *target != build || Some(*core) != embedded || !valid_digest(core) || !valid_digest(desktop)
    {
        return Err(Failure::Package);
    }
    Ok((Ticket::parse(token, target)?, pid(setup)?))
}

pub(super) fn fingerprint<'a>(current: &str, target: &str, highest: &'a str) -> Result<&'a str> {
    let (approved, digest) = highest.split_once(' ').ok_or(Failure::Changed)?;
    if target != approved
        || !valid_digest(digest)
        || version(target).ok_or(Failure::Changed)?
            <= version(current).ok_or(Failure::Installation)?
    {
        return Err(Failure::Changed);
    }
    Ok(digest)
}

fn run(args: &[&str]) -> Result<()> {
    let (ticket, setup_pid) = arguments(
        args,
        &trusted_build()?,
        option_env!("STARSCODE_CORE_SHA256"),
    )?;
    let stage = directory()?.join(".install");
    let meta = fs::symlink_metadata(&stage).map_err(|_| Failure::Installation)?;
    if !meta.is_dir()
        || meta.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT != 0
        || std::env::current_exe().map_err(|_| Failure::Installation)? != stage.join(GUI)
    {
        return Err(Failure::Installation);
    }
    let setup = open_image(setup_pid, &ticket.installer()?)?;
    let cancel = open_event(&ticket.name("Cancel"))?.ok_or(Failure::Cancelled)?;
    let install = Installation::installed()?;
    let window = open_image(ticket.window, &install.dir.join(GUI))?;
    let registry = Registry::open(true)?;
    let highest = registry.get("UpdateHighest")?;
    let digest = fingerprint(&install.current, &ticket.target, &highest)?;
    let commit =
        open_event(&ticket.name(&format!("Commit-{digest}")))?.ok_or(Failure::Cancelled)?;
    let old = Batch::capture(&install)?;
    let new = Batch::capture(&Installation {
        dir: stage,
        current: ticket.target.clone(),
        desktop_sha256: args[4].into(),
        core_sha256: args[5].into(),
    })?;
    {
        let _lock = install.lock()?;
        old.verify(&install.dir, &registry, &highest)?;
    }
    let ready = ticket.name(&format!("Ready-{setup_pid}-{digest}"));
    await_commit(
        &ready,
        &window,
        &setup,
        &cancel,
        &commit,
        Duration::from_secs(180),
    )?;
    // The UI is no longer responsible for reporting failures after Commit.
    let update = || {
        if !signaled(&window, 30_000)? {
            return Err(Failure::Timeout);
        }
        exited_cleanly(&window)?;
        let _lock = install.lock()?;
        if Installation::installed()? != install {
            return Err(Failure::Changed);
        }
        let switch = Switch {
            dir: &install.dir,
            registry: &registry,
            highest: &highest,
            old: &old,
            new: &new,
        };
        switch.run(
            &install.dir.join(format!(".update-backup-{}", ticket.nonce)),
            || matches!(signaled(&setup, 0), Ok(false)) && Bridge::environment_endpoint_absent(),
            |from, to| fs::rename(from, to),
            || restart(&install.dir, &ticket, setup_pid),
        )
    };
    let outcome = update();
    if matches!(outcome, Ok(Outcome::Updated)) {
        return Ok(());
    }
    report(ticket.language, outcome);
    Err(Failure::Installation)
}

pub(super) fn await_commit(
    ready: &str,
    window: &OwnedHandle,
    setup: &OwnedHandle,
    cancel: &OwnedHandle,
    commit: &OwnedHandle,
    timeout: Duration,
) -> Result<()> {
    if signaled(cancel, 0)? || signaled(commit, 0)? || signaled(window, 0)? || signaled(setup, 0)? {
        return Err(Failure::Cancelled);
    }
    let _ready = create_event(ready, true)?;
    wait_until(timeout, || {
        if signaled(cancel, 0)? || signaled(setup, 0)? {
            return Err(Failure::Cancelled);
        }
        let exited = signaled(window, 0)?;
        if signaled(commit, 0)? {
            return Ok(true);
        }
        if exited {
            return Err(Failure::Cancelled);
        }
        Ok(false)
    })
}

fn restart(dir: &Path, ticket: &Ticket, setup: u32) -> Result<()> {
    // ExecWait still holds the setup image. Give the restarted GUI a one-use
    // opportunity to pin that exact process for cleanup after NSIS exits.
    let gate = create_event(&ticket.name(&format!("Cleanup-{setup}")), false)?;
    let child = Command::new(dir.join(GUI))
        .args([CLEANUP, &ticket.token(), &setup.to_string(), &ticket.target])
        .current_dir(dir)
        .spawn()
        .map_err(|_| Failure::Installation)?;
    await_window(&child, ticket, setup, &gate, WINDOW_WAIT)
}

fn window_event(ticket: &Ticket, setup: u32, child: u32) -> String {
    ticket.name(&format!("WindowReady-{setup}-{child}"))
}

fn await_window(
    child: &Child,
    ticket: &Ticket,
    setup: u32,
    cleanup: &OwnedHandle,
    timeout: Duration,
) -> Result<()> {
    let name = window_event(ticket, setup, child.id());
    wait_until(timeout, || {
        // Cleanup only acknowledges the installer handle. Once acknowledged,
        // the restarted GUI must own its own, PID-bound window event.
        let ready = signaled(cleanup, 0)?
            && signaled(&open_event(&name)?.ok_or(Failure::Installation)?, 0)?;
        if signaled(child, 0)? {
            return Err(Failure::Installation);
        }
        Ok(ready)
    })
}

pub(crate) struct Restart(OwnedHandle);

impl Restart {
    fn arm(ticket: &Ticket, setup: u32, cleanup: &OwnedHandle) -> Result<Self> {
        let event = create_event(&window_event(ticket, setup, std::process::id()), false)?;
        signal(cleanup)?;
        Ok(Self(event))
    }

    pub(crate) fn window_ready(&self) -> Result<()> {
        signal(&self.0)
    }
}

fn cleanup(token: &str, setup: &str, target: &str) -> Result<Restart> {
    let ticket = Ticket::parse(token, target)?;
    let setup = pid(setup)?;
    if !standard_environment()
        || std::env::current_exe().map_err(|_| Failure::Installation)? != directory()?.join(GUI)
    {
        return Err(Failure::Installation);
    }
    let gate = cleanup_gate(&ticket, setup)?;
    let file = ticket.installer()?;
    let process = open_image(setup, &file)?;
    clean_after_setup(process, file)?;
    Restart::arm(&ticket, setup, &gate)
}

fn cleanup_gate(ticket: &Ticket, setup: u32) -> Result<OwnedHandle> {
    let name = wide(ticket.name(&format!("Cleanup-{setup}")));
    let raw = unsafe { OpenEventW(SYNCHRONIZE | EVENT_MODIFY_STATE, 0, name.as_ptr()) };
    if raw.is_null() {
        return Err(Failure::Cancelled);
    }
    let gate = unsafe { OwnedHandle::from_raw_handle(raw) };
    if signaled(&gate, 0)? {
        return Err(Failure::Cancelled);
    }
    Ok(gate)
}

fn report(language: Language, outcome: Result<Outcome>) {
    let (zh, en) = match outcome {
        Ok(Outcome::Restored) => (
            "更新失败，已核对并重新打开旧版。请检查文件占用、目录权限和可用空间后重试。",
            "Update failed. The verified previous version reopened. Check open files, permissions and free space, then retry.",
        ),
        Ok(Outcome::Repair) => (
            "无法确认旧版已完整恢复。备份保留在安装目录的 .update-backup-… 文件夹中。请勿启动程序，请使用完整安装包手工修复。",
            "Could not verify recovery. Keep the .update-backup-… folder in the installation directory. Do not start the app. Repair it with the full installer.",
        ),
        Ok(Outcome::LaunchFailed) => (
            "新版已安装并完成核验，但未能确认重启成功。若主窗口未打开，请从开始菜单手动打开 StarsCode Desktop。",
            "The update installed and was verified, but restart could not be confirmed. If no window opened, start StarsCode Desktop from the Start menu.",
        ),
        Ok(Outcome::RestoredLaunchFailed) => (
            "更新失败，旧版已核验完好，但未能确认重启成功。若主窗口未打开，请从开始菜单手动打开后重试。",
            "Update failed. The previous version was verified, but restart could not be confirmed. If no window opened, start it from the Start menu and retry.",
        ),
        _ => (
            "更新未完成。请先关闭其他客户端，等待 Core 正常退出后重试。如安装文件或注册信息已改变，请使用完整安装包手工修复。",
            "Update stopped. Close other clients, wait for Core to exit and retry. If installation files or registration changed, repair with the full installer.",
        ),
    };
    let text = wide(match language {
        Language::Zh => zh,
        Language::En => en,
    });
    unsafe {
        MessageBoxW(
            None,
            PCWSTR(text.as_ptr()),
            w!("StarsCode Desktop"),
            MB_ICONERROR | MB_OK,
        )
    };
}
