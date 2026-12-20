use super::super::random;
use super::*;

#[test]
fn the_release_signal_alone_never_authorizes_a_bound_handoff() {
    let ticket = Ticket::parse(&format!("15.{}.zh", random().unwrap()), "2.10.0").unwrap();
    let ready = ticket.name("Ready-56-release");
    let identity = ticket.identity_ready(56, "release", "original");
    let other = create_event(&ticket.identity_ready(56, "release", "other"), true).unwrap();
    assert_eq!(bound_ready(&ready, &identity), Ok(false));
    let release = create_event(&ready, true).unwrap();
    assert_eq!(bound_ready(&ready, &identity), Err(Failure::Environment));
    let matched = create_event(&identity, true).unwrap();
    assert_eq!(bound_ready(&ready, &identity), Ok(true));
    drop(matched);
    assert_eq!(bound_ready(&ready, &identity), Err(Failure::Environment));
    drop((other, release));
    assert_eq!(bound_ready(&ready, &identity), Ok(false));
}

#[test]
fn staged_arguments_are_closed_and_pinned_to_the_stable_pair() {
    let token = format!("15.{}.zh", "b".repeat(32));
    let desktop = "a".repeat(64);
    let core = "f".repeat(64);
    let args = ["--staged-update", &token, "56", "2.10.0", &desktop, &core];
    let check = |a: &[&str]| staged::arguments(a, "2.10.0", Some(&core));
    let (ticket, setup) = check(&args).unwrap();
    assert_eq!(ticket.token(), token);
    assert!(ticket.installer().unwrap().ends_with(format!(
        r"StarsCode-Update-{}\StarsCode-Desktop-2.10.0-Windows-x64-Setup.exe",
        ticket.nonce
    )));
    assert_eq!(setup, 56);
    assert!(check(&args[1..]).is_err());
    let mut longer = args.to_vec();
    longer.push("/D=evil");
    assert!(check(&longer).is_err());
    for (i, value) in [
        (0, "/S"),
        (0, "anything"),
        (1, "1.0.en"),
        (1, &token.replace("15.", "0.")),
        (1, &token.replace("15.", "+15.")),
        (1, &token.replace("15.", "4294967296.")),
        (1, &token.replace("15.", "015.")),
        (1, &token.replace('b', "B")),
        (1, &token.replace('b', "\\")),
        (1, &token.replace("zh", "de")),
        (1, &format!("{token} /D=elsewhere")),
        (2, "0"),
        (2, "1 2"),
        (3, "02.10.0"),
        (3, "2.9.0"),
        (3, "2.10.0-rc.1"),
        (4, "invalid"),
        (5, &desktop),
    ] {
        let mut changed = args;
        changed[i] = value;
        assert!(check(&changed).is_err(), "{i} {value}");
    }
    assert!(staged::arguments(&args, "2.10.0", None).is_err());
    for target in ["2.10.0-rc.1", "2.10.0-candidate.g123456", "v2.10.0"] {
        let mut changed = args;
        changed[3] = target;
        assert!(staged::arguments(&changed, target, Some(&core)).is_err());
    }
    let highest = format!("2.10.0 {desktop}");
    assert_eq!(
        staged::fingerprint("2.9.0", "2.10.0", &highest),
        Ok(desktop.as_str())
    );
    for (v, entry) in [
        ("2.10.0", &highest[..]),
        ("2.11.0", &highest),
        ("2.9.0", "2.10.0"),
        ("2.9.0", "2.10.0 abc"),
        ("2.9.0", &format!("2.11.0 {desktop}")),
    ] {
        assert!(staged::fingerprint(v, "2.10.0", entry).is_err());
    }
}

#[test]
fn only_the_live_expected_process_image_is_accepted() {
    let pid = std::process::id();
    let exe = std::env::current_exe().unwrap();
    let handle = open_image(pid, &exe).unwrap();
    assert!(image(&handle, &exe.with_file_name(CORE)).is_err());
    assert!(open_image(0, &exe).is_err());
    assert!(exited_cleanly(&handle).is_err());
}

#[test]
fn cleanup_waits_for_the_original_handle_and_preserves_unrelated_files() {
    let temp = tempfile::tempdir().unwrap();
    for keep in [false, true] {
        let dir = temp.path().join(random().unwrap());
        std::fs::create_dir(&dir).unwrap();
        let file = dir.join("installer.fixture");
        let other = dir.join("other");
        std::fs::write(&file, b"installer").unwrap();
        if keep {
            std::fs::write(&other, b"other").unwrap();
        }
        let process = create_event(
            &format!(r"Local\StarsCodeTest-{}", random().unwrap()),
            false,
        )
        .unwrap();
        clean_after_setup(process.try_clone().unwrap(), file.clone()).unwrap();
        assert!(file.exists());
        signal(&process).unwrap();
        wait_until(Duration::from_secs(2), || {
            Ok(!file.exists() && dir.exists() == keep)
        })
        .unwrap();
        if keep {
            assert_eq!(std::fs::read(&other).unwrap(), b"other");
        }
    }
}

#[test]
fn ready_is_live_only_once_and_cancel_or_expiry_never_commits() {
    let name = format!(r"Local\StarsCodeTest-{}", random().unwrap());
    let commit = create_event(&format!("{name}-commit"), false).unwrap();
    let cancel = create_event(&format!("{name}-cancel"), false).unwrap();
    let window = create_event(&format!("{name}-window"), false).unwrap();
    let setup = create_event(&format!("{name}-setup"), false).unwrap();
    let wait = |delay| staged::await_commit(&name, &window, &setup, &cancel, &commit, delay);
    assert_eq!(wait(Duration::ZERO), Err(Failure::Timeout));
    assert!(!present(&name).unwrap());
    let timeout = Duration::from_secs(3);
    let go = |event: &OwnedHandle| {
        std::thread::scope(|s| {
            let started = s.spawn(|| wait(timeout));
            wait_until(timeout, || present(&name)).unwrap();
            assert!(create_event(&name, true).is_err());
            signal(event).unwrap();
            started.join().unwrap()
        })
    };
    assert_eq!(go(&cancel), Err(Failure::Cancelled));
    assert!(!signaled(&commit, 0).unwrap());
    assert!(!present(&name).unwrap());
    unsafe { windows_sys::Win32::System::Threading::ResetEvent(cancel.as_raw_handle()) };
    assert_eq!(go(&commit), Ok(()));
    assert!(!present(&name).unwrap());
    assert_eq!(wait(timeout), Err(Failure::Cancelled));
}
