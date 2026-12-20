use std::process::Stdio;

use super::super::super::random;
use super::*;

const CHILD: &str = "STARSCODE_TEST_RESTART_CHILD";
const TARGET: &str = "2.10.0";
const SETUP: u32 = 56;

fn ticket() -> Ticket {
    Ticket::parse(&format!("15.{}.zh", random().unwrap()), TARGET).unwrap()
}

#[test]
fn expired_cleanup_still_opens_the_normal_desktop_but_never_the_staged_copy() {
    let ticket = ticket();
    let args = [
        CLEANUP.into(),
        ticket.token().into(),
        "56".into(),
        TARGET.into(),
    ];
    assert_eq!(cleanup_gate(&ticket, SETUP).err(), Some(Failure::Cancelled));
    assert!(matches!(startup(false, &args), Startup::Desktop(None)));
    assert!(matches!(startup(true, &args), Startup::Exit(2)));
    assert!(matches!(startup(false, &[]), Startup::Desktop(None)));
}

// Run only this test in the child. Exercise the real named events without
// launching a GUI, opening an installed image or touching the registry.
fn simulated_window(token: &str, action: &str) {
    let ticket = Ticket::parse(token, TARGET).unwrap();
    let wait = |kind| {
        let event = open_event(&ticket.name(kind)).unwrap().unwrap();
        assert!(signaled(&event, 10_000).unwrap());
    };
    wait("TestCleanup");
    let gate = cleanup_gate(&ticket, SETUP).unwrap();
    let restart = Restart::arm(&ticket, SETUP, &gate).unwrap();
    wait("TestInitialize");
    match action {
        "exit" => return,
        "failed" => drop(restart),
        "ready" => restart.window_ready().unwrap(),
        _ => unreachable!(),
    }
    wait("TestClose");
}

#[test]
fn restart_needs_its_own_live_initialized_window() {
    if let Ok(spec) = std::env::var(CHILD) {
        let (token, action) = spec.split_once(' ').unwrap();
        return simulated_window(token, action);
    }
    for action in ["exit", "failed", "ready"] {
        let ticket = ticket();
        let gate = create_event(&ticket.name(&format!("Cleanup-{SETUP}")), false).unwrap();
        let cleanup = create_event(&ticket.name("TestCleanup"), false).unwrap();
        let initialize = create_event(&ticket.name("TestInitialize"), false).unwrap();
        let close = create_event(&ticket.name("TestClose"), false).unwrap();
        let mut child = Command::new(std::env::current_exe().unwrap())
            .arg("--exact")
            .arg("desktop::update::handoff::staged::tests::restart_needs_its_own_live_initialized_window")
            .env(CHILD, format!("{} {action}", ticket.token()))
            .stdout(Stdio::null())
            .spawn()
            .unwrap();
        let wait = |timeout| await_window(&child, &ticket, SETUP, &gate, timeout);
        assert_eq!(wait(Duration::from_millis(50)), Err(Failure::Timeout));
        signal(&cleanup).unwrap();
        assert!(signaled(&gate, 5_000).unwrap());
        assert_eq!(cleanup_gate(&ticket, SETUP).err(), Some(Failure::Cancelled));
        // Neither a successful cleanup handshake nor a different window's
        // signal proves this process finished creating its main window.
        let _other = create_event(&window_event(&ticket, SETUP, std::process::id()), true).unwrap();
        assert_eq!(wait(Duration::from_millis(50)), Err(Failure::Timeout));
        signal(&initialize).unwrap();
        let result = wait(Duration::from_secs(5));
        if action == "ready" {
            assert_eq!(result, Ok(()));
        } else {
            assert_eq!(result, Err(Failure::Installation));
        }
        let pinned = open_event(&window_event(&ticket, SETUP, child.id())).unwrap();
        signal(&close).unwrap();
        assert!(child.wait().unwrap().success());
        if action == "ready" {
            // Keep a successful event visible across exit. Exit wins.
            let pinned = pinned.unwrap();
            assert!(signaled(&pinned, 0).unwrap());
            assert_eq!(
                await_window(&child, &ticket, SETUP, &gate, Duration::from_secs(1)),
                Err(Failure::Installation)
            );
        }
    }
}
