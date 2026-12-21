use base64::prelude::{BASE64_STANDARD, Engine as _};
use serde_json::{Value, json};

use super::*;
use release::{digest, modulus};

const VERSION: &str = "2.10.0";
const INSTALLER: &str = "StarsCode-Desktop-2.10.0-Windows-x64-Setup.exe";
pub(super) const PACKAGE: &[u8] = b"StarsCode desktop test installer\n";
const NOTES: &str = "# StarsCode v2.10.0\r\n\r\n## Highlights\r\n\r\n- Update Windows\r\n\r\n## 主要变化\r\n\r\n- 桌面更新\r\n\r\n";

#[derive(Deserialize)]
struct Vector {
    public_key: String,
    message: String,
    signature: String,
}

fn vector() -> Vector {
    serde_json::from_str(include_str!(
        "../../../../../cmd/desktop-sign/testdata/desktop-update-v1.json"
    ))
    .unwrap()
}

fn signature() -> Vec<u8> {
    BASE64_STANDARD.decode(vector().signature).unwrap()
}

fn asset(id: u64, name: &str, data: &[u8]) -> Value {
    json!({"id":id, "name":name, "state":"uploaded", "size":data.len(),
        "digest":format!("sha256:{}",digest(data)), "url":"https://other.invalid/ignored"})
}

pub(super) fn metadata() -> (Value, Vec<u8>) {
    let mut assets = vec![asset(10, INSTALLER, PACKAGE)];
    for suffix in [
        "macOS-Intel.tar.gz",
        "macOS-AppleSilicon.tar.gz",
        "Linux-x64.tar.gz",
        "Linux-ARM64.tar.gz",
        "Windows-x64.zip",
        "Windows-ARM64.zip",
    ] {
        assets.push(asset(
            10 + assets.len() as u64,
            &format!("StarsCode-CLI-{VERSION}-{suffix}"),
            b"archive",
        ));
    }
    // Only the manifest is sorted. The REST response has independent asset positions.
    let mut packages: Vec<_> = assets.iter().collect();
    packages.sort_unstable_by_key(|item| item["name"].as_str().unwrap());
    let mut manifest = String::new();
    for item in packages {
        manifest.push_str(&format!(
            "{}  {}\n",
            &item["digest"].as_str().unwrap()[7..],
            item["name"].as_str().unwrap()
        ));
    }
    assets.push(asset(20, &format!("{INSTALLER}.sig"), &signature()));
    assets.push(asset(21, "checksums.txt", manifest.as_bytes()));
    assets.reverse();
    (
        json!({"id":1,"tag_name":"v2.10.0","published_at":"2026-11-02T00:00:00Z",
        "draft":false,"prerelease":false,"body":NOTES,"assets":assets,
        "author":{"login":"irrelevant"},"html_url":"https://invalid.invalid/"}),
        manifest.into_bytes(),
    )
}

pub(super) fn parse(value: &Value) -> Result<Release> {
    Release::parse(&serde_json::to_vec(value).unwrap(), [2, 9, 0], None)?.ok_or(Failure::Changed)
}

#[test]
fn cng_accepts_the_go_vector_and_rejects_wrong_key_package_notes_and_signature() {
    let v = vector();
    let (mut data, manifest) = metadata();
    let release = parse(&data).unwrap();
    assert_eq!(release.fingerprint(), digest(v.message.as_bytes()));
    let mut key = modulus(&v.public_key).unwrap();
    let mut sig = signature();
    release.verify(&key, &sig).unwrap();
    release.check_manifest(&manifest).unwrap();
    assert_eq!(release.summary(Language::En), "Update Windows");
    assert_eq!(release.summary(Language::Zh), "桌面更新");
    data["body"] = json!(NOTES.replace("\r\n", "\n").trim_end());
    assert_eq!(parse(&data).unwrap(), release);
    data["body"] = json!(format!("{NOTES} "));
    assert_eq!(
        parse(&data).unwrap().verify(&key, &sig),
        Err(Failure::Signature)
    );
    data["body"] = json!(NOTES);
    data["assets"][8] = asset(10, INSTALLER, b"altered package");
    assert_eq!(
        parse(&data).unwrap().verify(&key, &sig),
        Err(Failure::Signature)
    );
    key[7] ^= 1;
    assert_eq!(release.verify(&key, &sig), Err(Failure::Signature));
    key[7] ^= 1;
    sig[20] ^= 1;
    data["assets"][8] = asset(10, INSTALLER, PACKAGE);
    data["assets"][1] = asset(20, &format!("{INSTALLER}.sig"), &sig);
    assert_eq!(
        parse(&data).unwrap().verify(&key, &sig),
        Err(Failure::Signature)
    );
    assert!(modulus(&format!("{}\n", v.public_key)).is_none());
    assert!(modulus(&BASE64_STANDARD.encode([0u8; 384])).is_none());
}

#[test]
fn discovery_fetches_only_the_signed_offer_and_recheck_fails_closed() {
    let (mut data, _) = metadata();
    let key = modulus(&vector().public_key).unwrap();
    let mut calls = Vec::new();
    let mut run = |data: &Value, current, expected: Option<&Release>| {
        signed_release(current, None, expected, &key, |target| match target {
            Target::Latest => {
                calls.push("latest");
                Ok(serde_json::to_vec(data).unwrap())
            }
            Target::Attachment(asset) => {
                assert_eq!(asset.name, format!("{INSTALLER}.sig"));
                assert_eq!(asset.id, 20);
                calls.push("signature");
                Ok(signature())
            }
        })
    };
    assert_eq!(run(&data, [2, 10, 0], None), Ok(None));
    let offer = run(&data, [2, 9, 1], None).unwrap().unwrap();
    assert!(run(&data, [2, 9, 1], Some(&offer)).unwrap().is_some());
    data["assets"][0]["id"] = json!(1000);
    assert_eq!(run(&data, [2, 9, 1], Some(&offer)), Err(Failure::Changed));
    data["draft"] = json!(true);
    assert_eq!(run(&data, [2, 9, 1], Some(&offer)), Err(Failure::Changed));
    assert_eq!(
        calls,
        [
            "latest",
            "latest",
            "signature",
            "latest",
            "signature",
            "latest",
            "latest"
        ]
    );
}

#[test]
fn strict_tag_and_release_metadata_allow_only_the_complete_published_release() {
    let (data, _) = metadata();
    let raw = serde_json::to_vec(&data).unwrap();
    let latest = version(VERSION).unwrap();
    assert!(latest > version("2.9.99").unwrap());
    assert_eq!(Release::parse(&raw, latest, None).unwrap(), None);
    assert_eq!(Release::parse(&raw, [3, 0, 0], None).unwrap(), None);
    assert_eq!(
        Release::parse(&raw, [2, 9, 0], Some([2, 10, 1])),
        Err(Failure::Changed)
    );
    assert_eq!(
        Release::parse(&raw, latest, Some([2, 10, 1])),
        Err(Failure::Changed)
    );
    assert_eq!(
        Release::parse(&vec![b' '; release::METADATA_LIMIT + 1], latest, None),
        Err(Failure::Package)
    );
    for tag in [
        "2.10.0",
        "v2.10",
        "v2.010.0",
        "v+2.10.0",
        "v2.10.0-rc.1",
        "v2.10.0+build",
        "v2.10.0\n",
        "v2.10.0.1",
        "V2.10.0",
    ] {
        let mut invalid = data.clone();
        invalid["tag_name"] = json!(tag);
        assert!(parse(&invalid).is_err(), "{tag:?}");
    }
    for (field, value) in [
        ("id", json!(0)),
        ("id", json!(1.2)),
        ("draft", json!(true)),
        ("prerelease", json!(true)),
        ("published_at", json!(null)),
        ("published_at", json!("yesterday")),
        ("body", json!("# StarsCode v2.9.0\n\nbad")),
    ] {
        let mut invalid = data.clone();
        invalid[field] = value;
        assert!(parse(&invalid).is_err(), "{field}");
    }
    for (index, field, value) in [
        (1, "size", json!(385)),
        (2, "size", json!(0)),
        (2, "state", json!("new")),
        (2, "id", json!(0)),
        (2, "id", json!(20)),
        (3, "name", json!(INSTALLER)),
        (2, "name", json!("StarsCode-CLI-2.10.0-Windows-arm64.zip")),
        (3, "name", json!("starscode_2.10.0_windows_amd64.zip")),
        (1, "name", json!(format!("{INSTALLER}.SIG"))),
        (8, "name", json!(INSTALLER.replace("x64", "ARM64"))),
        (8, "name", json!(INSTALLER.replace(VERSION, "2.9.0"))),
        (
            8,
            "name",
            json!("starscode-desktop_2.10.0_windows_amd64_unsigned.exe"),
        ),
        (8, "name", json!("other.exe")),
        (8, "size", json!((256 << 20) + 1)),
        (0, "size", json!((16 << 10) + 1)),
        (2, "digest", json!("sha256:bad")),
        (3, "digest", json!(format!("sha256:{}", "F".repeat(64)))),
    ] {
        let mut invalid = data.clone();
        invalid["assets"][index][field] = value;
        assert!(parse(&invalid).is_err(), "{field}");
    }
    let mut missing = data.clone();
    missing["assets"].as_array_mut().unwrap().remove(1);
    assert_eq!(parse(&missing), Err(Failure::Signature));
    let mut extra = data.clone();
    extra["assets"]
        .as_array_mut()
        .unwrap()
        .push(asset(100, "x.exe", PACKAGE));
    assert_eq!(parse(&extra), Err(Failure::Package));
    let mut duplicate = String::from_utf8(raw).unwrap();
    duplicate.insert_str(1, "\"id\":1,");
    assert!(Release::parse(duplicate.as_bytes(), [1, 0, 0], None).is_err());
}

#[test]
fn recheck_binds_release_and_all_assets_not_received_urls_or_order() {
    let (mut data, manifest) = metadata();
    let release = parse(&data).unwrap();
    data["assets"][0]["url"] = json!("https://attacker.invalid/");
    data["assets"].as_array_mut().unwrap().reverse();
    assert_eq!(parse(&data).unwrap(), release);
    data["id"] = json!(42);
    assert_ne!(parse(&data).unwrap(), release);
    data["id"] = json!(1);
    data["assets"][3]["id"] = json!(430);
    assert_ne!(parse(&data).unwrap(), release);
    let mut changed = manifest.clone();
    changed[0] = if changed[0] == b'0' { b'1' } else { b'0' };
    assert!(release.check_manifest(&changed).is_err());
    let text = String::from_utf8(manifest).unwrap();
    let mut lines: Vec<_> = text.split_inclusive('\n').collect();
    lines.swap(0, 1);
    let extra = format!("{text}{}  {INSTALLER}.sig\n", digest(&signature()));
    for invalid in [changed, lines.concat().into_bytes(), extra.into_bytes()] {
        let (mut changed_metadata, _) = metadata();
        changed_metadata["assets"][0] = asset(21, "checksums.txt", &invalid);
        assert!(
            parse(&changed_metadata)
                .unwrap()
                .check_manifest(&invalid)
                .is_err()
        );
    }
    assert!(release.installer().check(PACKAGE));
    assert!(!release.installer().check(b"other"));
}

#[test]
fn summary_removes_active_content_and_uses_three_localized_plain_lines() {
    let (mut data, _) = metadata();
    data["body"] = json!(
        "# StarsCode v2.10.0\n## 主要变化\n### 细节\n- **一**\n- <script>run()</script>\n- [汉字](https://invalid/)\n- ![image](local)\n- \u{202e}二\n- 三\n- 四\n## Assets\n- 其他内容"
    );
    let release = parse(&data).unwrap();
    assert_eq!(release.summary(Language::Zh), "一\n二\n三");
    assert_eq!(release.summary(Language::En), "一\n二\n三");
    data["body"] = json!(format!("# StarsCode v2.10.0\n\n{}", "汉".repeat(500)));
    assert_eq!(
        parse(&data).unwrap().summary(Language::Zh),
        "汉".repeat(480)
    );
}

#[test]
fn request_and_response_surfaces_are_closed() {
    let parse = |body| command(&InvokeBody::Json(body));
    assert!(parse(json!({"action":"watch","events":"__CHANNEL__:12","language":"zh"})).is_ok());
    assert!(parse(json!({"action":"version"})).is_ok());
    assert!(parse(json!({"action":"check","lease":"a"})).is_ok());
    for mode in ["auto_download", "check_only", "manual"] {
        assert!(parse(json!({"action":"set_mode","mode":mode,"lease":"a"})).is_ok());
    }
    for input in [
        json!({"action":"version","path":"other"}),
        json!({"action":"set_mode","lease":"a","mode":"on"}),
        json!({"action":"set_mode","mode":"manual"}),
        json!({"action":"check","ticket":"a"}),
        json!({"action":"check","lease":"a","force":true}),
        json!({"action":"download","ticket":"a","url":"https://invalid/"}),
        json!({"action":"watch","events":"__CHANNEL__:12","language":"auto"}),
        json!({"action":"watch","events":12,"language":"en"}),
        json!({"action":"watch","events":"__CHANNEL__:12","language":"en","url":"https://invalid/"}),
        json!({"action":"prepare","ticket":"ticket","version":"3.2.0"}),
        json!({"action":"commit","ticket":"ticket","path":"/bad"}),
        json!({"action":"cancel","ticket":"ticket","command":"run"}),
        json!({"action":"exec","ticket":"ticket"}),
        json!({"action":"prepare"}),
        json!([]),
    ] {
        assert!(matches!(parse(input), Err("invalid_argument")));
    }
    assert!(matches!(
        command(&InvokeBody::Raw(Vec::new())),
        Err("invalid_argument")
    ));
    for action in ["download", "prepare", "commit", "cancel"] {
        assert!(parse(json!({"action":action,"ticket":"id"})).is_ok());
    }
    assert_eq!(
        serde_json::to_value(Event::unavailable("environment")).unwrap(),
        json!({"kind":"state","lease":null,"mode":null,"checked_at":null,"retry_at":null,"unavailable":"environment"})
    );
    for received in [0, 1, 4096] {
        assert_eq!(
            serde_json::to_value(Event::Downloading {
                ticket: "t".into(),
                received,
                total: 4096
            })
            .unwrap(),
            json!({"kind":"downloading","ticket":"t","received":received,"total":4096})
        );
    }
    let failed = Event::Failed {
        code: Failure::RateLimited(HOUR).code(),
    };
    assert_eq!(
        serde_json::to_value(failed).unwrap(),
        json!({"kind":"failed","code":"rate_limited"})
    );
    assert_eq!(
        serde_json::to_value(Event::Progress {
            phase: Phase::Waiting
        })
        .unwrap(),
        json!({"kind":"progress","phase":"waiting"})
    );
    assert_eq!(
        serde_json::to_value(Event::Hidden).unwrap(),
        json!({"kind":"hidden"})
    );
}

#[test]
fn timeouts_identify_the_phase_without_reclassifying_other_failures() {
    for (phase, code) in [
        (Failure::CheckTimeout, "check_timeout"),
        (Failure::DownloadTimeout, "download_timeout"),
        (Failure::SetupTimeout, "setup_timeout"),
        (Failure::Timeout, "ready_timeout"),
        (Failure::CoreTimeout, "core_timeout"),
    ] {
        assert_eq!(Failure::Timeout.timeout(phase).code(), code);
        assert_eq!(Failure::Cancelled.timeout(phase), Failure::Cancelled);
    }
}

#[test]
fn download_and_check_cancellation_are_bound_to_their_own_stage() {
    let found = random().unwrap();
    let mut stage = Stage::Found(found.clone());
    assert_eq!(
        stage.submit(Command::Prepare {
            ticket: found.clone()
        }),
        Err("stale_ticket")
    );
    stage
        .submit(Command::Download {
            ticket: found.clone(),
        })
        .unwrap();
    assert_eq!(
        stage.submit(Command::Download {
            ticket: found.clone()
        }),
        Err("stale_ticket")
    );
    assert_eq!(
        stage.submit(Command::Prepare {
            ticket: found.clone()
        }),
        Err("stale_ticket")
    );
    assert!(stage.allowed(UpdateMode::Manual));
    let check = random().unwrap();
    for mut stage in [
        stage,
        Stage::Checking {
            ticket: check.clone(),
            automatic: true,
        },
        Stage::Downloading {
            ticket: check.clone(),
            automatic: true,
        },
    ] {
        let ticket = if stage.allowed(UpdateMode::Manual) {
            found.clone()
        } else {
            check.clone()
        };
        assert_eq!(
            stage.submit(Command::Cancel {
                ticket: random().unwrap()
            }),
            Err("stale_ticket")
        );
        stage.submit(Command::Cancel { ticket }).unwrap();
        assert_eq!(stage, Stage::Cancelled);
    }
    let auto = Stage::Checking {
        ticket: check.clone(),
        automatic: true,
    };
    assert!(auto.allowed(UpdateMode::CheckOnly));
    assert!(!auto.allowed(UpdateMode::Manual));
    let explicit = Stage::Checking {
        ticket: check.clone(),
        automatic: false,
    };
    assert!(explicit.allowed(UpdateMode::Manual));
    let downloading = Stage::Downloading {
        ticket: check,
        automatic: true,
    };
    assert!(downloading.allowed(UpdateMode::AutoDownload));
    assert!(!downloading.allowed(UpdateMode::CheckOnly));
    assert!(!downloading.allowed(UpdateMode::Manual));
}

#[test]
fn same_instance_reconnect_and_ephemeral_invalidate_a_subscription() {
    use starscode_desktop_bridge::Negotiated;
    let connected = |mode| ConnectionState::Connected {
        negotiated: Negotiated {
            handoff_continuity: false,
            tool_call_sequences: false,
            mode,
            major: 2,
            minor: 0,
            instance_id: "a".repeat(32).parse().unwrap(),
            capabilities: vec![],
        },
    };
    let (tx, old) = watch::channel(connected(Mode::Persistent));
    assert!(persistent(&old));
    tx.send_replace(connected(Mode::Persistent));
    assert!(!persistent(&old));
    let fresh = tx.subscribe();
    assert!(persistent(&fresh));
    tx.send_replace(connected(Mode::Ephemeral));
    assert!(!persistent(&fresh));
    assert!(!persistent(&tx.subscribe()));
    tx.send_replace(ConnectionState::Closed);
    assert!(!persistent(&tx.subscribe()));
}

#[test]
fn hourly_schedule_coalesces_sleep_and_respects_rate_limit() {
    let start = Instant::now();
    let mut schedule = Schedule::default();
    assert!(schedule.due(start));
    schedule.defer(start, HOUR);
    assert!(!schedule.due(start));
    assert!(!schedule.due(start + HOUR - Duration::from_millis(1)));
    assert!(schedule.due(start + HOUR));
    let resumed = start + HOUR * 5;
    assert!(schedule.due(resumed));
    schedule.defer(resumed, HOUR);
    assert!(!schedule.due(resumed));
    assert_eq!(schedule.remaining(resumed), HOUR);
    schedule.defer(resumed, HOUR * 2);
    assert!(!schedule.due(resumed + HOUR));
    assert!(schedule.due(resumed + HOUR * 2));
}

#[test]
fn prepare_and_commit_require_different_single_use_tickets() {
    let old = random().unwrap();
    let fresh = random().unwrap();
    let mut stage = Stage::Offered(fresh.clone());
    let commit = |ticket: &str| Command::Commit {
        ticket: ticket.to_owned(),
    };
    let prepare = |ticket: &str| Command::Prepare {
        ticket: ticket.to_owned(),
    };
    assert_eq!(stage.submit(prepare(&old)), Err("stale_ticket"));
    assert_eq!(stage.submit(commit(&fresh)), Err("stale_ticket"));
    stage.submit(prepare(&fresh)).unwrap();
    assert_eq!(stage.submit(prepare(&fresh)), Err("stale_ticket"));
    let ready = random().unwrap();
    stage.ready(ready.clone()).unwrap();
    assert_eq!(stage.submit(commit(&fresh)), Err("stale_ticket"));
    stage.submit(commit(&ready)).unwrap();
    assert_eq!(stage.submit(commit(&ready)), Err("stale_ticket"));
    assert_eq!(stage, Stage::Committing(ready.clone()));
    stage
        .submit(Command::Cancel {
            ticket: ready.clone(),
        })
        .unwrap();
    assert_eq!(stage.submit(commit(&ready)), Err("stale_ticket"));
    assert_eq!(stage.ready(random().unwrap()), Err(Failure::Cancelled));
    for cancel in [&fresh, &ready] {
        let mut stage = Stage::Preparing(fresh.clone());
        stage.ready(ready.clone()).unwrap();
        stage
            .submit(Command::Cancel {
                ticket: cancel.clone(),
            })
            .unwrap();
        assert_eq!(stage, Stage::Cancelled);
        assert_eq!(stage.submit(commit(&ready)), Err("stale_ticket"));
    }
}

#[test]
fn a_lease_controls_only_its_generation_and_never_overrides_backoff_or_handoff() {
    use starscode_desktop_bridge::Negotiated;
    let tmp = tempfile::tempdir().unwrap();
    let bridge = Arc::new(
        Bridge::with_config_directory(tmp.path().to_str().unwrap(), tmp.path().join("unused.exe"))
            .unwrap(),
    );
    let connected = ConnectionState::Connected {
        negotiated: Negotiated {
            handoff_continuity: false,
            tool_call_sequences: false,
            mode: Mode::Persistent,
            major: 2,
            minor: 0,
            instance_id: "1".repeat(32).parse().unwrap(),
            capabilities: vec![],
        },
    };
    let (tx, connection) = watch::channel(connected.clone());
    let (send, events) = std::sync::mpsc::channel::<Value>();
    let page = Arc::new(Subscription {
        exit: Box::new(|| panic!("unexpected exit")),
        bridge: bridge.clone(),
        connection,
        events: Channel::new(move |message| {
            send.send(message.deserialize().unwrap()).unwrap();
            Ok(())
        }),
        language: Language::En,
        current: "2.9.0".into(),
        key: modulus(&vector().public_key),
    });
    let updates = Updates::default();
    let ctx = Context {
        updates: &updates,
        page: &page,
    };
    let scope = random().unwrap();
    let (store, prefs) = Store::open_in(tmp.path(), &scope).unwrap();
    let lease = random().unwrap();
    {
        let mut state = updates.state.lock().unwrap();
        state.page = Some(page.clone());
        state.grant = Some(Grant {
            lease: lease.clone(),
            store: store.clone(),
            prefs,
        });
    }
    let set = || {
        updates.submit(
            &bridge,
            Command::SetMode {
                lease: lease.clone(),
                mode: UpdateMode::Manual,
            },
        )
    };
    let check = || {
        updates.submit(
            &bridge,
            Command::Check {
                lease: lease.clone(),
            },
        )
    };
    assert_eq!(
        updates.submit(
            &bridge,
            Command::Check {
                lease: random().unwrap()
            }
        ),
        Err("stale_ticket")
    );
    updates.state.lock().unwrap().stage = Stage::Preparing(random().unwrap());
    assert_eq!(check(), Err("busy"));
    assert_eq!(set(), Err("busy"));
    updates.state.lock().unwrap().stage = Stage::Downloading {
        ticket: random().unwrap(),
        automatic: true,
    };
    set().unwrap();
    assert_eq!(ctx.current(), Err(Failure::Cancelled));
    assert_eq!(ctx.downloading(1, 100), Err(Failure::Cancelled));
    ctx.failed(Failure::Cancelled, true);
    assert_eq!(
        events.try_recv().unwrap(),
        json!({"kind":"failed","code":"cancelled"})
    );
    ctx.sync(&store).unwrap();
    assert_eq!(
        Store::open_in(tmp.path(), &scope).unwrap().1.mode,
        UpdateMode::Manual
    );
    let state = events.try_recv().unwrap();
    assert_eq!(
        state,
        json!({"kind":"state","lease":lease,"mode":"manual","checked_at":null,"retry_at":null,"unavailable":null})
    );
    updates.state.lock().unwrap().stage = Stage::Idle;
    let now = OffsetDateTime::now_utc();
    let limited = store
        .edit(|p| {
            p.checked_at = Some(now);
            p.retry_at = Some(now + HOUR)
        })
        .unwrap();
    ctx.set_preferences(limited).unwrap();
    let state = events.try_recv().unwrap();
    for key in ["checked_at", "retry_at"] {
        assert!(state[key].as_str().unwrap().ends_with('Z'));
    }
    assert_eq!(check(), Err("rate_limited"));
    tx.send_replace(connected);
    assert_eq!(check(), Err("stale_ticket"));
    assert_eq!(set(), Err("stale_ticket"));
    assert_eq!(ctx.current(), Err(Failure::Cancelled));
    ctx.failed(Failure::Busy, true);
    assert!(events.try_recv().is_err());
}

#[test]
fn fake_handoff_requires_live_page_generation_and_commit_before_exit() {
    use starscode_desktop_bridge::Negotiated;
    use std::sync::atomic::{AtomicBool, Ordering};
    use std::sync::mpsc;
    let dir = tempfile::tempdir().unwrap();
    // Resolve a synthetic private endpoint only. No dial or launch.
    let bridge = Arc::new(
        Bridge::with_config_directory(dir.path().to_str().unwrap(), dir.path().join("fixture.exe"))
            .unwrap(),
    );
    let state = ConnectionState::Connected {
        negotiated: Negotiated {
            handoff_continuity: false,
            tool_call_sequences: false,
            mode: Mode::Persistent,
            major: 2,
            minor: 0,
            instance_id: "a".repeat(32).parse().unwrap(),
            capabilities: vec![],
        },
    };
    for action in ["commit", "cancel", "revoke", "reconnect", "timeout"] {
        let (tx, connection) = watch::channel(state.clone());
        let (send, receive) = mpsc::channel::<Value>();
        let exit = Arc::new(AtomicBool::new(false));
        let exited = exit.clone();
        let page = Arc::new(Subscription {
            exit: Box::new(move || exited.store(true, Ordering::SeqCst)),
            bridge: bridge.clone(),
            connection,
            events: Channel::new(move |message| {
                send.send(message.deserialize().unwrap()).unwrap();
                Ok(())
            }),
            language: Language::Zh,
            current: "2.9.0".into(),
            key: modulus(&vector().public_key),
        });
        let updates = Updates::default();
        let prepare = random().unwrap();
        {
            let mut slot = updates.state.lock().unwrap();
            slot.page = Some(page.clone());
            slot.stage = Stage::Offered(prepare.clone());
        }
        updates
            .submit(
                &bridge,
                Command::Prepare {
                    ticket: prepare.clone(),
                },
            )
            .unwrap();
        let ctx = Context {
            updates: &updates,
            page: &page,
        };
        let result = thread::scope(|scope| {
            let worker = scope.spawn(|| {
                ctx.commit_when_ready(
                    if action == "timeout" {
                        Duration::ZERO
                    } else {
                        Duration::from_secs(5)
                    },
                    || {
                        (ctx.page.exit)();
                        Ok(())
                    },
                )
            });
            let ready = receive.recv_timeout(Duration::from_secs(2)).unwrap();
            assert_eq!(ready["kind"], "ready");
            let ticket = ready["ticket"].as_str().unwrap().to_owned();
            assert_ne!(ticket, prepare);
            assert!(!exit.load(Ordering::SeqCst));
            assert_eq!(
                updates.submit(
                    &bridge,
                    Command::Commit {
                        ticket: prepare.clone()
                    }
                ),
                Err("stale_ticket")
            );
            match action {
                "commit" => updates.submit(&bridge, Command::Commit { ticket }).unwrap(),
                "cancel" => updates.submit(&bridge, Command::Cancel { ticket }).unwrap(),
                "revoke" => {
                    updates.revoke();
                    assert_eq!(
                        updates.submit(&bridge, Command::Commit { ticket }),
                        Err("stale_ticket")
                    );
                }
                "reconnect" => {
                    tx.send_replace(state.clone());
                    assert_eq!(
                        updates.submit(&bridge, Command::Commit { ticket }),
                        Err("stale_ticket")
                    );
                }
                _ => (),
            }
            worker.join().unwrap()
        });
        assert_eq!(exit.load(Ordering::SeqCst), action == "commit");
        assert_eq!(
            result,
            match action {
                "commit" => Ok(()),
                "timeout" => Err(Failure::Timeout),
                _ => Err(Failure::Cancelled),
            }
        );
    }
}
