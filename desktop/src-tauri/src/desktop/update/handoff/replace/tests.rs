use std::cell::{Cell, RefCell};
use std::collections::HashMap;
use std::path::PathBuf;

use super::*;

#[derive(Default)]
struct FakeRegistry {
    data: RefCell<HashMap<String, String>>,
    writes: Cell<usize>,
    fail: usize,
    skip: usize,
}

impl Values for FakeRegistry {
    fn get(&self, name: &str) -> Result<String> {
        self.data
            .borrow()
            .get(name)
            .cloned()
            .ok_or(Failure::Installation)
    }

    fn put(&self, name: &str, value: &str) -> Result<()> {
        let call = self.writes.get() + 1;
        self.writes.set(call);
        if self.fail == call {
            return Err(Failure::Installation);
        }
        if self.skip != call {
            self.data.borrow_mut().insert(name.into(), value.into());
        }
        Ok(())
    }
}

struct Fixture {
    temp: tempfile::TempDir,
    old: Batch,
    new: Batch,
    registry: FakeRegistry,
    highest: String,
    launches: Cell<usize>,
}

fn batch(dir: &Path, version: &str) -> Batch {
    for name in FILES {
        fs::write(dir.join(name), format!("{name} {version}")).unwrap();
    }
    Batch::capture(&Installation {
        dir: dir.to_path_buf(),
        current: version.into(),
        desktop_sha256: regular_hash(&dir.join(GUI)).unwrap(),
        core_sha256: regular_hash(&dir.join(CORE)).unwrap(),
    })
    .unwrap()
}

impl Fixture {
    fn new() -> Self {
        let temp = tempfile::tempdir().unwrap();
        let dir = temp.path();
        let old = batch(dir, "2.9.0");
        let stage = dir.join(".install");
        fs::create_dir(&stage).unwrap();
        let new = batch(&stage, "2.10.0");
        let highest = format!("2.10.0 {}", "f".repeat(64));
        let registry = FakeRegistry::default();
        registry
            .put("InstallLocation", dir.to_str().unwrap())
            .unwrap();
        registry.put("UpdateHighest", &highest).unwrap();
        for (name, value) in old.values() {
            registry.put(name, value).unwrap();
        }
        registry.writes.set(0);
        fs::write(dir.join("unrelated"), b"keep").unwrap();
        Self {
            temp,
            old,
            new,
            registry,
            highest,
            launches: Cell::new(0),
        }
    }

    fn backup(&self) -> PathBuf {
        self.temp.path().join(".update-backup-test")
    }

    fn switch(&self) -> Switch<'_, FakeRegistry> {
        Switch {
            dir: self.temp.path(),
            registry: &self.registry,
            highest: &self.highest,
            old: &self.old,
            new: &self.new,
        }
    }

    fn check(&self, batch: &Batch) {
        batch
            .verify(self.temp.path(), &self.registry, &self.highest)
            .unwrap();
        self.new.files(&self.temp.path().join(".install")).unwrap();
        assert_eq!(
            fs::read(self.temp.path().join("unrelated")).unwrap(),
            b"keep"
        );
    }

    fn run(&self, fail_move: &[usize], launch_ok: bool) -> Result<Outcome> {
        let count = Cell::new(0);
        self.switch().run(
            &self.backup(),
            || true,
            |from, to| {
                self.old.files(&self.backup()).unwrap();
                assert!(
                    !self.temp.path().join(GUI).exists(),
                    "GUI must be withdrawn before any swap"
                );
                let index = count.get() + 1;
                count.set(index);
                if fail_move.contains(&index) {
                    return Err(std::io::Error::other("injected move failure"));
                }
                fs::rename(from, to)
            },
            || {
                self.launches.set(self.launches.get() + 1);
                let version = self.registry.get("DisplayVersion")?;
                self.check(if version == self.old.version {
                    &self.old
                } else {
                    &self.new
                });
                assert!(fs::remove_file(self.temp.path().join(CORE)).is_err());
                if launch_ok {
                    Ok(())
                } else {
                    Err(Failure::Installation)
                }
            },
        )
    }
}

#[test]
fn verified_new_installation_is_launched_once_even_if_start_fails() {
    for launch in [true, false] {
        let f = Fixture::new();
        assert_eq!(
            f.run(&[], launch),
            Ok(if launch {
                Outcome::Updated
            } else {
                Outcome::LaunchFailed
            })
        );
        f.check(&f.new);
        assert!(!f.backup().exists());
        assert_eq!(f.launches.get(), 1);
    }
}

#[test]
fn every_file_and_registry_failure_restores_all_four_and_preserves_highest() {
    for step in 1..=8 {
        let mut f = Fixture::new();
        let moves = [step];
        if (5..=7).contains(&step) {
            f.registry.fail = step - 4;
        }
        if step == 8 {
            // Successful write call, wrong readback.
            f.registry.skip = 3;
        }
        let result = f.run(if step < 5 { &moves } else { &[] }, step != 8);
        assert_eq!(
            result,
            Ok(if step == 8 {
                Outcome::RestoredLaunchFailed
            } else {
                Outcome::Restored
            }),
            "step {step}"
        );
        f.check(&f.old);
        assert_eq!(f.launches.get(), 1);
        assert!(!f.backup().exists());
    }
}

#[test]
fn unverified_recovery_keeps_complete_backup_and_never_starts_a_mixed_pair() {
    for fail_file in [true, false] {
        let mut f = Fixture::new();
        if !fail_file {
            f.registry.fail = 2;
        }
        assert_eq!(
            f.run(if fail_file { &[2, 4] } else { &[4] }, true),
            Ok(Outcome::Repair)
        );
        assert!(!f.temp.path().join(GUI).exists());
        f.old.files(&f.backup()).unwrap();
        let record = fs::read_to_string(f.backup().join(RECORD)).unwrap();
        for (name, value) in f.old.values() {
            assert!(record.contains(&format!("{name}={value}\n")));
        }
        assert_eq!(f.launches.get(), 0);
    }
}

#[test]
fn ownership_occupation_reappearing_endpoint_and_foreign_backup_stop_before_any_change() {
    let f = Fixture::new();
    let dir = f.temp.path();
    let busy = File::options()
        .read(true)
        .share_mode(FILE_SHARE_READ)
        .open(dir.join(CORE))
        .unwrap();
    assert_eq!(f.run(&[], true), Err(Failure::Busy));
    drop(busy);
    for before in [0, 1] {
        let probes = Cell::new(0);
        let outcome = f.switch().run(
            &f.backup(),
            || {
                let i = probes.get();
                probes.set(i + 1);
                i < before
            },
            |_, _| panic!("unexpected move"),
            || panic!("unexpected launch"),
        );
        assert_eq!(outcome, Err(Failure::Busy));
        f.check(&f.old);
    }
    f.registry.put("InstallLocation", r"D:\other").unwrap();
    assert_eq!(f.run(&[], true), Err(Failure::Changed));
    f.registry
        .put("InstallLocation", dir.to_str().unwrap())
        .unwrap();
    f.registry.put("UpdateHighest", "changed").unwrap();
    assert_eq!(f.run(&[], true), Err(Failure::Changed));
    f.registry.put("UpdateHighest", &f.highest).unwrap();
    assert_eq!(f.launches.get(), 0);
    fs::create_dir(f.backup()).unwrap();
    fs::write(f.backup().join(GUI), b"unrelated").unwrap();
    assert_eq!(f.run(&[], true), Ok(Outcome::Restored));
    assert_eq!(fs::read(f.backup().join(GUI)).unwrap(), b"unrelated");
    f.check(&f.old);
}

#[test]
fn changed_staged_or_original_files_are_not_published() {
    for stage in [true, false] {
        let f = Fixture::new();
        let dir = if stage {
            f.temp.path().join(".install")
        } else {
            f.temp.path().to_path_buf()
        };
        fs::write(dir.join("LICENSE"), b"substitute").unwrap();
        assert_eq!(f.run(&[], true), Err(Failure::Package));
        assert!(!f.backup().exists());
        assert_eq!(f.launches.get(), 0);
    }
}

#[test]
fn endpoint_reappearing_during_publication_prevents_restart_without_downgrade() {
    let f = Fixture::new();
    let result = f.switch().run(
        &f.backup(),
        || f.registry.writes.get() == 0,
        |from, to| fs::rename(from, to),
        || panic!("would attach to a different Core"),
    );
    assert_eq!(result, Ok(Outcome::LaunchFailed));
    f.check(&f.new);
}
