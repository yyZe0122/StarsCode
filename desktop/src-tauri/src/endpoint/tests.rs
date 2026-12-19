use std::fs;
use std::os::windows::process::CommandExt;

use super::*;
use crate::tests::{expect_eof, serve, within};
use windows_sys::Win32::Foundation::{ERROR_INVALID_PARAMETER, ERROR_NOT_SUPPORTED, GENERIC_WRITE};
use windows_sys::Win32::Storage::FileSystem::{
    FILE_FLAG_BACKUP_SEMANTICS, FILE_SHARE_DELETE, FILE_SHARE_READ, FILE_SHARE_WRITE,
    FileCaseSensitiveInfo, SetFileInformationByHandle,
};
use windows_sys::Win32::System::SystemServices::FILE_CS_FLAG_CASE_SENSITIVE_DIR;

#[test]
fn windows_endpoint_key_matches_go_vector() {
    assert_eq!(
        endpoint_key(
            "S-1-5-21-1-2-3-1001",
            r"\\?\Volume{11111111-2222-3333-4444-555555555555}\STARSCODE\CONFIG"
        ),
        "20bb61b1e61f8163e6820e9743ad94dd1617d24f9f8293e67ed7d3915e22eb04"
    );
}

#[test]
fn windows_junction_directory_aliases_and_non_filesystem_paths() {
    let root = tempfile::tempdir().unwrap();
    let real = root.path().join("AppliCation");
    let child = real.join("école").join("Config");
    fs::create_dir_all(&child).unwrap();
    let link = root.path().join("junction");
    let output = Command::new("cmd.exe")
        .args(["/d", "/c", "mklink", "/J"])
        .arg(&link)
        .arg(&real)
        .creation_flags(0x08000000)
        .output()
        .unwrap();
    assert!(output.status.success(), "mklink: {:?}", output);

    let original = Endpoint::resolve(child.to_str().unwrap()).unwrap();
    assert!(
        original
            .directory
            .to_str()
            .unwrap()
            .ends_with(r"\APPLICATION\ÉCOLE\CONFIG")
    );
    for alias in [
        link.join("ÉCOLE").join("config"),
        child.join("..").join("CoNFiG"),
        original.directory.clone(),
        PathBuf::from(format!(r"\\?\{}\", child.display())),
    ] {
        let alias = Endpoint::resolve(alias.to_str().unwrap()).unwrap();
        assert_eq!(alias.key, original.key);
        assert_eq!(alias.directory, original.directory);
    }
    let file = root.path().join("file");
    fs::write(&file, "fixture").unwrap();
    fs::remove_dir(&child).unwrap();
    fs::remove_dir(real.join("école")).unwrap();
    fs::remove_dir(&real).unwrap();
    for invalid in [
        link.to_str().unwrap(),
        file.to_str().unwrap(),
        r"\\.\NUL",
        r"\\?\PhysicalDrive0",
        r"\\?\GLOBALROOT\Device\Null",
        r"\\.\pipe\example",
        r"\\server\PIPE\example",
        r"\\server\mailslot\example",
        r"\\?\UNC\server\IPC$\example",
        r"\\?\UNC\server\share\folder:stream",
        r"\\?\C:\folder::$INDEX_ALLOCATION",
        r"\\?\C:relative",
        r"\\?\UNC\.\share",
    ] {
        assert!(Endpoint::resolve(invalid).is_err(), "{invalid}");
    }
    fs::remove_dir(&link).unwrap();
}

#[test]
fn case_sensitive_parent_keeps_distinct_real_children() {
    let temp = tempfile::tempdir().unwrap();
    let parent = wide(temp.path().to_str().unwrap()).unwrap();
    let handle = open_existing(
        &parent,
        GENERIC_WRITE | FILE_READ_ATTRIBUTES,
        FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
        FILE_FLAG_BACKUP_SEMANTICS,
    )
    .unwrap();
    let flags = FILE_CS_FLAG_CASE_SENSITIVE_DIR;
    let ok = unsafe {
        SetFileInformationByHandle(
            handle.as_raw_handle(),
            FileCaseSensitiveInfo,
            (&raw const flags).cast(),
            4,
        )
    };
    if ok == 0 {
        let error = io::Error::last_os_error();
        if matches!(
            error.raw_os_error().map(|code| code as u32),
            Some(
                ERROR_ACCESS_DENIED
                    | ERROR_PRIVILEGE_NOT_HELD
                    | ERROR_NOT_SUPPORTED
                    | ERROR_INVALID_PARAMETER
            )
        ) {
            eprintln!(
                "real per-directory case flag unavailable on this account or volume: {error}"
            );
            return;
        }
        panic!("set per-directory case flag: {error}");
    }
    let upper = temp.path().join("Config");
    let lower = temp.path().join("config");
    fs::create_dir(&upper).unwrap();
    fs::create_dir(&lower).unwrap();
    let a = Endpoint::resolve(upper.to_str().unwrap()).unwrap();
    let b = Endpoint::resolve(lower.to_str().unwrap()).unwrap();
    assert_ne!(a.key, b.key);
    assert!(a.directory.to_str().unwrap().ends_with(r"\Config"));
    assert!(b.directory.to_str().unwrap().ends_with(r"\config"));
}

#[tokio::test]
async fn wrong_acl_owner_and_integrity_close_real_pipe_before_hello_or_launch() {
    for mode in [
        "unprotected",
        "extra ACE",
        "wrong owner",
        "integrity mismatch",
    ] {
        let temp = tempfile::tempdir().unwrap();
        let mut ep = Endpoint::resolve(temp.path().to_str().unwrap()).unwrap();
        fs::write(temp.path().join("agent.json"), "{}").unwrap();
        let sddl = ep.fixture_sddl();
        let sddl = match mode {
            "unprotected" => sddl.replace("D:P", "D:"),
            "extra ACE" => sddl.replace("S:", "(A;;FR;;;WD)S:"),
            _ => sddl,
        };
        let mut server = serve(&ep, &sddl, true, 4096);
        // Keep the real pipe and server token constant and compare them against
        // a different expected owner or integrity label on the dialer.
        if mode == "wrong owner" {
            ep.identity.user = "S-1-5-18".into();
        } else if mode == "integrity mismatch" {
            ep.identity.change_fixture_integrity();
        }
        let ep = std::sync::Arc::new(ep);
        let exe = temp.path().join("starscode.exe");
        let reject = async {
            let error = ep
                .dial_or_launch(&exe)
                .await
                .err()
                .expect("identity check rejects the pipe");
            assert_eq!(error.code, "identity_mismatch", "{mode}: {error}");
        };
        let peer = async {
            within(server.connect()).await.unwrap();
            expect_eof(&mut server).await;
        };
        tokio::join!(reject, peer);
    }
}

#[tokio::test]
async fn process_id_query_error_is_rejected_on_the_authenticated_handle() {
    let temp = tempfile::tempdir().unwrap();
    let ep = Endpoint::resolve(temp.path().to_str().unwrap()).unwrap();
    let mut server = serve(&ep, &ep.fixture_sddl(), true, 4096);
    let handle = open_existing(
        &ep.name,
        FILE_READ_DATA | FILE_WRITE_DATA | FILE_READ_ATTRIBUTES | READ_CONTROL | SYNCHRONIZE,
        0,
        FILE_FLAG_OVERLAPPED | SECURITY_SQOS_PRESENT | SECURITY_IDENTIFICATION,
    )
    .unwrap();
    within(server.connect()).await.unwrap();
    let error = ep
        .identity
        .verify_pipe_using(handle.as_raw_handle(), |same, _| {
            assert_eq!(same, handle.as_raw_handle());
            Err(io::Error::from_raw_os_error(ERROR_ACCESS_DENIED as i32))
        })
        .unwrap_err();
    assert_eq!(error.raw_os_error(), Some(ERROR_ACCESS_DENIED as i32));
    drop(handle);
    expect_eof(&mut server).await;
}

#[tokio::test]
async fn absence_is_distinct_from_access_denied_and_config_preflight_is_lazy() {
    let temp = tempfile::tempdir().unwrap();
    let ep = std::sync::Arc::new(Endpoint::resolve(temp.path().to_str().unwrap()).unwrap());
    let executable = temp.path().join("starscode.exe");
    assert_eq!(ep.dial().await.err().unwrap().code, "not_running");
    let mut sddl = ep.fixture_sddl();
    sddl = sddl.replace("(A;;FA", "(D;;FA");
    let deny = serve(&ep, &sddl, true, 4096);
    assert_eq!(
        ep.dial_or_launch(&executable).await.err().unwrap().code,
        "identity_mismatch"
    );
    drop(deny);
    assert_eq!(
        ep.dial_or_launch(&executable).await.err().unwrap().code,
        "startup_failed",
        "missing configuration permits first setup, but the paired Core is absent"
    );

    fs::write(temp.path().join("agent.json"), "{}").unwrap();
    fs::create_dir(temp.path().join("agent.local.json")).unwrap();
    assert_eq!(
        ep.dial_or_launch(&executable).await.err().unwrap().code,
        "invalid_config"
    );
    let server = serve(&ep, &ep.fixture_sddl(), true, 4096);
    let (connected, accepted) = tokio::join!(ep.dial_or_launch(&executable), server.connect());
    assert!(connected.is_ok(), "existing pipe bypasses config preflight");
    accepted.unwrap();
}

#[tokio::test]
async fn exiting_core_reports_startup_failed_with_stderr_immediately() {
    let temp = tempfile::tempdir().unwrap();
    let executable = temp.path().join("starscode.exe");
    fs::copy(std::env::current_exe().unwrap(), &executable).unwrap();
    let bytes = fs::read(&executable).unwrap();
    let sha256 = lower_hex(&Sha256::digest(&bytes));
    let mut ep = Endpoint::resolve(temp.path().to_str().unwrap()).unwrap();
    ep.fixture_pair = Some(FixtureCorePair {
        directory: temp.path().to_path_buf(),
        sha256,
    });
    let ep = std::sync::Arc::new(ep);
    let started = Instant::now();
    let error = ep
        .dial_or_launch(&executable)
        .await
        .err()
        .expect("exiting Core must fail startup");
    assert_eq!(error.code, "startup_failed", "{error}");
    let detail = error.detail.as_deref().unwrap();
    assert!(detail.contains("Core exited during startup"), "{error}");
    // The copied test executable reports the unknown --config-dir option on stderr.
    assert!(detail.contains("config-dir"), "{error}");
    assert!(
        started.elapsed() < Duration::from_secs(5),
        "expected fast startup failure, took {:?}: {error}",
        started.elapsed()
    );
}

fn waiting_child() -> Child {
    Command::new("cmd.exe")
        .args(["/d", "/q", "/c"])
        .raw_arg("set /p ready= & echo sqlite-open-failed 1>&2 & exit /b 42")
        .creation_flags(0x08000000)
        .stdin(Stdio::piped())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .unwrap()
}

#[tokio::test]
async fn first_pipe_without_a_successor_keeps_the_child_diagnostic() {
    let temp = tempfile::tempdir().unwrap();
    let ep = Endpoint::resolve(temp.path().to_str().unwrap()).unwrap();
    let mut server = serve(&ep, &ep.fixture_sddl(), true, 4096);
    let mut child = waiting_child();
    let gate = child.stdin.take().unwrap();
    let peer = async move {
        within(server.connect()).await.unwrap();
        expect_eof(&mut server).await;
        drop(server);
        // Simulate a failed OpenSQLite after Listen, before Accept.
        drop(gate);
    };
    let deadline = Instant::now() + STARTUP_BUDGET;
    let (_, result) = tokio::join!(biased; peer, ep.wait_for_startup(&mut child, deadline));
    let error = result.unwrap_err();
    assert_eq!(error.code, "startup_failed", "{error}");
    assert!(error.detail.unwrap().contains("sqlite-open-failed"));
    assert_eq!(child.try_wait().unwrap().unwrap().code(), Some(42));
}

#[tokio::test(start_paused = true)]
async fn busy_successor_reports_startup_timeout_unless_the_child_exited() {
    let temp = tempfile::tempdir().unwrap();
    let ep = Endpoint::resolve(temp.path().to_str().unwrap()).unwrap();
    let _server = serve(&ep, &ep.fixture_sddl(), true, 4096);
    let mut child = waiting_child();
    let deadline = Instant::now() + STARTUP_BUDGET;
    let error = ep.wait_for_startup(&mut child, deadline).await.unwrap_err();
    assert_eq!(error.code, "startup_failed");
    assert_eq!(error.detail, startup_timeout().detail);
    assert!((deadline..deadline + PROBE_INTERVAL).contains(&Instant::now()));
    child.wait().unwrap();
    let error = ep.wait_for_startup(&mut child, deadline).await.unwrap_err();
    assert_eq!(error.code, "startup_failed");
    assert!(error.detail.unwrap().contains("sqlite-open-failed"));
}

#[tokio::test(start_paused = true)]
async fn joining_a_launch_uses_only_the_remaining_budget_for_the_final_dial() {
    let temp = tempfile::tempdir().unwrap();
    let ep = std::sync::Arc::new(Endpoint::resolve(temp.path().to_str().unwrap()).unwrap());
    let _server = serve(&ep, &ep.fixture_sddl(), true, 4096);
    let _busy = ep.dial().await.unwrap();
    let deadline = Instant::now() + STARTUP_BUDGET;
    let (done, _) = watch::channel(None);
    startups()
        .lock()
        .unwrap()
        .insert(ep.key.clone(), Startup { deadline, done });
    let publish = async {
        sleep_until(deadline - Duration::from_millis(50)).await;
        let attempt = startups().lock().unwrap().remove(&ep.key).unwrap();
        attempt.done.send_replace(Some(Ok(())));
    };
    let executable = temp.path().join("starscode.exe");
    let (result, _) = tokio::join!(ep.dial_or_launch(&executable), publish);
    let error = result.err().unwrap();
    assert_eq!(error.code, "startup_failed");
    assert_eq!(
        error.detail.as_deref(),
        Some("Core did not become reachable within 10 seconds")
    );
    assert!((deadline..deadline + PROBE_INTERVAL).contains(&Instant::now()));
}

#[test]
fn startup_stderr_bounds_include_folded_spaces_and_ellipsis() {
    assert_eq!(sanitize_startup_stderr(b" \ta\0\r\n b  "), "a b");
    let full = "é".repeat(512);
    assert_eq!(sanitize_startup_stderr(full.as_bytes()), full);
    for n in [510, 511, 512] {
        let text = format!("{} \r\n 🪐x", "a".repeat(n));
        let summary = sanitize_startup_stderr(text.as_bytes());
        assert_eq!(summary.chars().count(), 512);
        assert!(summary.ends_with('…'));
    }
    let prefix = "界".repeat(341);
    let text = format!("{prefix}中");
    assert_eq!(sanitize_startup_stderr(text.as_bytes()), prefix);
}
