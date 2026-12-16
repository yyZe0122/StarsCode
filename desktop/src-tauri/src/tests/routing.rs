use super::*;

mod shared;
use crate::{
    ApprovalDecision, ApprovalParams, ConnectionState, HandoffConfirmation, PrepareHandoffParams,
    QuestionParams, RootHistoryParams, Sequence, SubscribeParams, SubscriptionFrame,
    SubscriptionMode,
};
use tokio::sync::mpsc;

async fn connected(bridge: &Bridge, server: &mut NamedPipeServer, caps: &[&str]) {
    let (client, _) = tokio::join!(within(bridge.connect()), handshake(server, FIRST, caps));
    assert_eq!(client.unwrap().minor, 7);
}

async fn view(bridge: &Bridge, fixture: &Fixture, server: &mut NamedPipeServer, head: u64) {
    let command = bridge.root_view(fixture.root_view());
    let peer = async {
        let req = read_json(server).await;
        assert_eq!(req["method"], "root_view");
        send(server, result(&req["request_id"], root_view_value(head))).await;
    };
    let (response, ()) = tokio::join!(within(command), peer);
    assert_eq!(response.unwrap().head_seq.get(), head);
}

fn args(after: u64) -> SubscribeParams {
    SubscribeParams {
        tree_id: TREE.parse().unwrap(),
        after_seq: after.try_into().unwrap(),
    }
}

async fn boundary(server: &mut NamedPipeServer, after: u64, mode: &str, head: u64) -> Value {
    let req = read_json(server).await;
    assert_eq!(req["method"], "subscribe");
    assert_eq!(req["params"]["after_seq"], after.to_string());
    let id = req["request_id"].clone();
    send(
        server,
        result(&id, json!({"mode":mode,"head_seq":head.to_string()})),
    )
    .await;
    id
}

#[tokio::test]
async fn model_fallback_history_uses_the_connection_grant_without_new_request_fields() {
    for granted in [false, true] {
        let fixture = Fixture::new();
        let bridge = fixture.bridge();
        let mut server = fixture.server(true);
        let mut caps = vec!["root_history", "task_history"];
        if granted {
            caps.push("model_fallback_notice");
        }
        connected(&bridge, &mut server, &caps).await;
        for method in ["root_history", "task_history"] {
            let mut params = json!({"workspace":fixture.workspace(),"tree_id":TREE,"head_seq":"2"});
            let mut page = json!({
                "tree_id":TREE, "head_seq":"2", "has_more":false, "next_before_seq":"1", "next_after_seq":"2",
                "records":[{"seq":"2","at":"2026-01-02T03:04:05Z","run_id":RUN,"type":"model_fallback","text":"local"}]
            });
            if method == "task_history" {
                params["task_id"] = json!(TREE);
                page["task_id"] = json!(TREE);
                page["records"][0]["admission_seq"] = json!("1");
            }
            let query = async {
                if method == "root_history" {
                    bridge
                        .root_history(serde_json::from_value(params.clone()).unwrap())
                        .await
                        .map(|p| json!(p))
                } else {
                    bridge
                        .task_history(serde_json::from_value(params.clone()).unwrap())
                        .await
                        .map(|p| json!(p))
                }
            };
            let peer = async {
                let req = read_json(&mut server).await;
                assert_eq!(req["method"], method);
                assert_eq!(req["params"], params);
                send(
                    &mut server,
                    result(&req["request_id"], json!({(method):page})),
                )
                .await;
            };
            let (response, ()) = tokio::join!(within(query), peer);
            if granted {
                assert_eq!(response.unwrap(), page);
            } else {
                assert_eq!(response.unwrap_err().code, "protocol_error");
            }
        }
    }
}

#[tokio::test]
async fn concurrent_command_replies_stream_acknowledgment_and_unsubscribe_are_separate() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &["list_roots", "root_history"]).await;
    let head = 9_007_199_254_740_992;
    view(&bridge, &fixture, &mut server, head).await;
    let (tx, mut rx) = mpsc::unbounded_channel();
    let sub = bridge.subscribe_open(args(head), tx).unwrap();
    let id = boundary(&mut server, head, "replay", head + 2).await;
    assert_eq!(id, sub.as_str());
    assert!(
        matches!(within(rx.recv()).await, Some(SubscriptionFrame::Boundary { boundary, .. })
        if boundary.mode == SubscriptionMode::Replay)
    );

    let history = RootHistoryParams {
        workspace: fixture.workspace(),
        tree_id: TREE.parse().unwrap(),
        head_seq: head.try_into().unwrap(),
        run_id: Some(RUN.parse().unwrap()),
        before_seq: None,
        after_seq: Some(Sequence::ZERO),
        include_input: false,
        include_media: false,
    };
    let commands = async {
        tokio::join!(
            bridge.list_roots(fixture.list_roots()),
            bridge.root_history(history)
        )
    };
    let peer = async {
        let a = read_json(&mut server).await;
        let b = read_json(&mut server).await;
        for req in [&b, &a] {
            let response = match req["method"].as_str().unwrap() {
                "root_history" => {
                    json!({"root_history":{"tree_id":TREE,"head_seq":head.to_string(),
                    "run_id":RUN,"records":[],"has_more":false}})
                }
                "list_roots" => listed(),
                method => panic!("unexpected {method}"),
            };
            send(&mut server, result(&req["request_id"], response)).await;
            if req == &b {
                send(&mut server, stream_event(&id, head + 1)).await;
                send(&mut server, stream_event(&id, head + 2)).await;
            }
        }
    };
    let ((list, page), ()) = tokio::join!(within(commands), peer);
    assert!(list.unwrap().roots.is_empty());
    assert_eq!(page.unwrap().head_seq.get(), head);

    for seq in [head + 1, head + 2] {
        assert!(
            matches!(within(rx.recv()).await, Some(SubscriptionFrame::Event { event, .. }) if event.seq.get() == seq)
        );
        assert!(
            rx.try_recv().is_err(),
            "exactly one frame awaits application"
        );
        assert!(
            bridge
                .subscribe_applied(&sub, (seq - 1).try_into().unwrap())
                .is_err()
        );
        bridge
            .subscribe_applied(&sub, seq.try_into().unwrap())
            .unwrap();
    }
    let peer = async {
        let req = read_json(&mut server).await;
        assert_eq!(
            req["method"], "unsubscribe",
            "application acknowledgments emit no request"
        );
        assert_eq!(req["params"]["subscription_id"], id);
        send(&mut server, stream_event(&id, head + 3)).await;
        send(&mut server, result(&req["request_id"], json!({}))).await;
    };
    let (unsubscribed, ()) = tokio::join!(within(bridge.unsubscribe(&sub)), peer);
    unsubscribed.unwrap();
    assert!(matches!(
        within(rx.recv()).await,
        Some(SubscriptionFrame::Ended { error: None, .. })
    ));
    assert!(
        bridge
            .subscribe_applied(&sub, (head + 3).try_into().unwrap())
            .is_err()
    );
}

#[tokio::test]
async fn reconnect_replays_unapplied_frame_and_revokes_the_previous_subscription_id() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut first = fixture.server(true);
    connected(&bridge, &mut first, &[]).await;
    view(&bridge, &fixture, &mut first, 4).await;
    let (tx, mut rx) = mpsc::unbounded_channel();
    let logical = bridge.subscribe_open(args(4), tx).unwrap();
    let id = boundary(&mut first, 4, "replay", 6).await;
    assert_eq!(id, logical.as_str());
    assert!(matches!(
        within(rx.recv()).await,
        Some(SubscriptionFrame::Boundary { .. })
    ));
    send(&mut first, stream_event(&id, 5)).await;
    assert!(
        matches!(within(rx.recv()).await, Some(SubscriptionFrame::Event { event, .. }) if event.seq.get() == 5)
    );

    let mut replacement = fixture.server(false);
    drop(first);
    handshake(&mut replacement, FIRST, &[]).await;
    let new_id = boundary(&mut replacement, 4, "replay", 6).await;
    assert_ne!(new_id, id);
    let Some(SubscriptionFrame::Boundary {
        subscription_id, ..
    }) = within(rx.recv()).await
    else {
        panic!("new boundary")
    };
    assert_eq!(subscription_id.as_str(), new_id);
    send(&mut replacement, stream_event(&new_id, 5)).await;
    send(&mut replacement, stream_event(&new_id, 6)).await;
    assert!(
        matches!(within(rx.recv()).await, Some(SubscriptionFrame::Event { event, .. }) if event.seq.get() == 5)
    );
    assert!(
        bridge
            .subscribe_applied(&logical, 5_u64.try_into().unwrap())
            .is_err()
    );
    assert!(rx.try_recv().is_err());
    bridge
        .subscribe_applied(&subscription_id, 5_u64.try_into().unwrap())
        .unwrap();
    assert!(
        matches!(within(rx.recv()).await, Some(SubscriptionFrame::Event { event, .. }) if event.seq.get() == 6)
    );
    let peer = async {
        let req = read_json(&mut replacement).await;
        assert_eq!(req["method"], "unsubscribe");
        assert_eq!(req["params"]["subscription_id"], new_id);
        send(&mut replacement, result(&req["request_id"], json!({}))).await;
    };
    let (answer, ()) = tokio::join!(within(bridge.unsubscribe(&logical)), peer);
    answer.unwrap();
}

#[tokio::test]
async fn a_new_instance_ends_old_subscriptions_and_requires_a_fresh_tree_view() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut old = fixture.server(true);
    connected(&bridge, &mut old, &["list_roots"]).await;
    view(&bridge, &fixture, &mut old, 4).await;
    let (tx, mut rx) = mpsc::unbounded_channel();
    let subscription = bridge.subscribe_open(args(4), tx).unwrap();
    let id = boundary(&mut old, 4, "replay", 4).await;
    assert!(matches!(
        within(rx.recv()).await,
        Some(SubscriptionFrame::Boundary { .. })
    ));
    send(&mut old, stream_event(&id, 5)).await;
    assert!(matches!(
        within(rx.recv()).await,
        Some(SubscriptionFrame::Event { .. })
    ));

    let mut fresh = fixture.server(false);
    drop(old);
    handshake(&mut fresh, SECOND, &[]).await;
    assert!(
        matches!(within(rx.recv()).await, Some(SubscriptionFrame::Ended {
        error: Some(err), ..
    }) if err.code == "instance_changed")
    );
    assert!(
        bridge
            .subscribe_applied(&subscription, 5_u64.try_into().unwrap())
            .is_err()
    );
    let (tx, _) = mpsc::unbounded_channel();
    assert!(bridge.subscribe_open(args(4), tx).is_err());
    assert_eq!(
        bridge
            .list_roots(fixture.list_roots())
            .await
            .unwrap_err()
            .code,
        "unsupported_command"
    );
    view(&bridge, &fixture, &mut fresh, 1).await;
}

#[tokio::test]
async fn snapshot_matches_boundary_and_refreshes_run_binding_before_confirmation() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &[]).await;
    view(&bridge, &fixture, &mut server, 1).await;
    let missing = bridge.list_roots(fixture.list_roots()).await.unwrap_err();
    assert_eq!(missing.code, "unsupported_command");
    let (tx, mut rx) = mpsc::unbounded_channel();
    let sub = bridge.subscribe_open(args(1), tx).unwrap();
    let id = boundary(&mut server, 1, "snapshot", 90).await;
    assert!(
        matches!(within(rx.recv()).await, Some(SubscriptionFrame::Boundary { boundary, .. })
        if boundary.mode == SubscriptionMode::Snapshot && boundary.head_seq.get() == 90)
    );
    send(
        &mut server,
        json!({"kind":"snapshot","subscription_id":id,"tree_id":TREE,"snapshot_seq":"90",
        "tree_state":[],"partial_text":[],"pending":[]}),
    )
    .await;
    let req = read_json(&mut server).await;
    assert_eq!(req["method"], "root_view");
    send(&mut server, result(&req["request_id"], root_view_value(91))).await;
    send(&mut server, stream_event(&id, 91)).await;
    assert!(
        matches!(within(rx.recv()).await, Some(SubscriptionFrame::Snapshot { snapshot, root_view, .. })
        if snapshot.snapshot_seq.get() == 90 && root_view.head_seq.get() == 91 && root_view.run_id.as_str() == RUN)
    );
    assert!(
        bridge
            .subscribe_applied(&sub, 91_u64.try_into().unwrap())
            .is_err()
    );
    bridge
        .subscribe_applied(&sub, 90_u64.try_into().unwrap())
        .unwrap();
    assert!(
        matches!(within(rx.recv()).await, Some(SubscriptionFrame::Event { event, .. }) if event.seq.get() == 91)
    );
}

#[tokio::test]
async fn snapshot_or_event_mismatch_stops_the_connection() {
    for case in ["before boundary", "wrong tree", "gap", "wrong snapshot"] {
        let fixture = Fixture::new();
        let bridge = fixture.bridge();
        let mut server = fixture.server(true);
        connected(&bridge, &mut server, &[]).await;
        view(&bridge, &fixture, &mut server, 1).await;
        let (tx, mut rx) = mpsc::unbounded_channel();
        bridge.subscribe_open(args(1), tx).unwrap();
        let id = if case == "before boundary" {
            read_json(&mut server).await["request_id"].clone()
        } else {
            let id = boundary(
                &mut server,
                1,
                if case == "wrong snapshot" {
                    "snapshot"
                } else {
                    "replay"
                },
                4,
            )
            .await;
            assert!(matches!(
                within(rx.recv()).await,
                Some(SubscriptionFrame::Boundary { .. })
            ));
            id
        };
        let mut frame = stream_event(&id, if case == "gap" { 3 } else { 2 });
        if case == "wrong tree" {
            frame["tree_id"] = json!(RUN);
        } else if case == "wrong snapshot" {
            frame = json!({"kind":"snapshot","subscription_id":id,"tree_id":TREE,"snapshot_seq":"3",
                "tree_state":[],"partial_text":[],"pending":[]});
        }
        send(&mut server, frame).await;
        assert!(
            matches!(within(rx.recv()).await, Some(SubscriptionFrame::Ended { error: Some(err), .. })
            if err.code == "protocol_error"),
            "{case}"
        );
        expect_eof(&mut server).await;
    }
}

#[tokio::test]
async fn ninety_six_frames_include_the_delivered_frame_and_overflow_is_connection_local() {
    let fixture = Fixture::new();
    let slow = fixture.bridge();
    let other = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&slow, &mut server, &["list_roots"]).await;
    view(&slow, &fixture, &mut server, 1).await;
    let mut unaffected = fixture.server(false);
    connected(&other, &mut unaffected, &["list_roots"]).await;

    let (tx, mut rx) = mpsc::unbounded_channel();
    slow.subscribe_open(args(1), tx).unwrap();
    let id = boundary(&mut server, 1, "replay", 1).await;
    assert!(matches!(
        within(rx.recv()).await,
        Some(SubscriptionFrame::Boundary { .. })
    ));
    send(&mut server, stream_event(&id, 2)).await;
    assert!(matches!(
        within(rx.recv()).await,
        Some(SubscriptionFrame::Event { .. })
    ));

    let peer = async {
        let req = read_json(&mut server).await;
        for seq in 3..=97 {
            send(&mut server, stream_event(&id, seq)).await;
        }
        send(&mut server, result(&req["request_id"], listed())).await;
    };
    let (at_limit, ()) = tokio::join!(within(slow.list_roots(fixture.list_roots())), peer);
    at_limit.unwrap();
    assert!(rx.try_recv().is_err());
    send(&mut server, stream_event(&id, 98)).await;
    assert!(
        matches!(within(rx.recv()).await, Some(SubscriptionFrame::Ended { error: Some(err), .. })
        if err.code == "slow_consumer")
    );
    let peer = async {
        let req = read_json(&mut unaffected).await;
        assert_eq!(req["method"], "list_roots");
        send(&mut unaffected, result(&req["request_id"], listed())).await;
    };
    let (still_connected, ()) = tokio::join!(within(other.list_roots(fixture.list_roots())), peer);
    still_connected.unwrap();
}

#[tokio::test]
async fn handshake_rejections_close_real_pipe_before_business_requests() {
    for (major, minor, caps, code) in [
        (2, 7, vec!["tree", "root_view"], "version_mismatch"),
        (1, 6, vec!["tree"], "unsupported_command"),
        (1, 7, vec!["tree"], "unsupported_command"),
        (
            1,
            7,
            vec!["tree", "root_view", "turn_deadline"],
            "protocol_error",
        ),
    ] {
        let fixture = Fixture::new();
        let bridge = fixture.bridge();
        let mut server = fixture.server(true);
        let peer = async {
            within(server.connect()).await.unwrap();
            assert_eq!(read_json(&mut server).await["kind"], "hello");
            send(
                &mut server,
                json!({"kind":"hello_ack","major":major,"minor":minor,
                "capabilities":caps,"instance_id":FIRST}),
            )
            .await;
            expect_eof(&mut server).await;
        };
        let (opened, ()) = tokio::join!(within(bridge.connect()), peer);
        assert_eq!(opened.unwrap_err().code, code);
    }
}

#[tokio::test]
async fn handoff_preview_and_confirmation_use_typed_requests() {
    use sha2::{Digest, Sha256};

    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &["turn_selection", "turn_handoff", "turn_effort"]).await;
    let summary = format!(
        "中文摘要{}",
        "\x01".repeat(wire::MAX_HANDOFF_BODY - "中文摘要".len())
    );
    let input = "\x02".repeat(wire::MAX_PAYLOAD);
    let commands = async {
        let instance = FIRST.parse().unwrap();
        assert!(bridge.get_turn_handoff(&instance, target()).await.unwrap().is_none());
        let draft = bridge
            .prepare_handoff(&instance, PrepareHandoffParams {
                prompt_language: Some(crate::PromptLanguage::Zh),
                context: None,
                workspace: fixture.workspace(),
                tree_id: TREE.parse().unwrap(),
                driver: "native".into(),
                model: "test/chat".into(),
                effort: Some("high".into()),
                provider: None,
                mode: None,
                body: Some(summary.clone()),
            })
            .await
            .unwrap();
        let mut turn = fixture.start();
        turn.prompt_language = Some(crate::PromptLanguage::Zh);
        turn.input = input.clone();
        turn.session_id = Some(TREE.parse().unwrap());
        turn.driver = Some("native".into());
        turn.model = Some("test/chat".into());
        turn.effort = Some("high".into());
        turn.handoff = Some(HandoffConfirmation {
            context: None,
            action: None,
            confirm_new: None,
            confirmed: false,
            base_seq: draft.base_seq,
            body: draft.body,
            confirmation_sha256: draft.confirmation_sha256,
        });
        assert_eq!(
            bridge.start_turn(turn.clone()).await.unwrap_err().code,
            "invalid_argument"
        );
        turn.handoff.as_mut().unwrap().confirmed = true;
        assert_eq!(bridge.start_turn(turn).await.unwrap().run_id.as_str(), RUN);
    };
    let peer =
        async {
            let lookup = read_json(&mut server).await;
            assert_eq!(lookup["method"], "get_turn_handoff");
            send(
                &mut server,
                result(&lookup["request_id"], json!({"handoff":null})),
            )
            .await;
            let preview = body(&read_bytes_limited(&mut server, 31 << 20).await);
            assert_eq!(preview["method"], "prepare_handoff");
            assert_eq!(preview["params"]["prompt_language"], "zh");
            assert_eq!(preview["params"]["body"], summary);
            assert_eq!(preview["params"]["effort"], "high");
            let selection = root_view_value(5)["root_view"]["selection"].clone();
            let mut target = selection.clone();
            target.as_object_mut().unwrap().remove("backend_ref");
            let sha = "a".repeat(64);
            let value = json!({
                "source":{"seq":"5","selection":selection},"target":target,"base_seq":"5",
                "bytes":summary.len(),"sha256":wire::types::lower_hex(&Sha256::digest(summary.as_bytes())),
                "confirmation_sha256":sha,"body":summary,
            });
            let reply = serde_json::to_vec(&result(&preview["request_id"], value)).unwrap();
            server.write_u32(reply.len() as u32).await.unwrap();
            server.write_all(&reply).await.unwrap();
            let start = body(&read_bytes_limited(&mut server, 37 << 20).await);
            assert_eq!(start["method"], "start_turn");
            assert_eq!(start["params"]["prompt_language"], "zh");
            assert_eq!(start["params"]["input"], input);
            assert_eq!(start["params"]["effort"], preview["params"]["effort"]);
            assert_eq!(
                start["params"]["handoff"],
                json!({
                    "confirmed":true,"base_seq":"5","confirmation_sha256":sha,"body":summary,
                })
            );
            send(
                &mut server,
                result(&start["request_id"], json!({"tree_id":TREE,"run_id":RUN})),
            )
            .await;
        };
    tokio::join!(within(commands), peer);
}

#[tokio::test]
async fn media_output_requires_one_ticket_even_for_text_and_handoff() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(
        &bridge,
        &mut server,
        &["media_output", "turn_selection", "turn_handoff", "official_local_auth"],
    )
    .await;
    let instance = FIRST.parse().unwrap();
    assert!(within(bridge.start_turn(fixture.start())).await.is_err());
    // An output grant neither authorizes attachments nor grants profile use.
    for extra in [
        json!({"attachments":[{"media_id":TREE}]}),
        json!({"profile_ref":{"scope":"global","profile_id":"writer","revision":"b".repeat(64)}}),
    ] {
        let mut params = serde_json::to_value(fixture.start()).unwrap();
        params
            .as_object_mut()
            .unwrap()
            .extend(extra.as_object().unwrap().clone());
        let turn = serde_json::from_value(params).unwrap();
        let ticket = bridge.reserve_turn_start(&instance).unwrap();
        assert_eq!(
            within(bridge.start_reserved_turn(ticket, turn))
                .await
                .unwrap_err()
                .code,
            "write_not_submitted"
        );
    }
    for driver in [
        None,
        Some("codex"),
        Some("claude"),
        Some("native"),
        Some("acp"),
        Some("antigravity"),
    ] {
        let mut turn = fixture.start();
        if let Some(driver) = driver {
            turn.session_id = Some(TREE.parse().unwrap());
            turn.driver = Some(driver.into());
            turn.model = Some("chat/model".into());
            turn.handoff = Some(HandoffConfirmation {
                context: None,
                action: None,
                confirm_new: None,
                confirmed: true,
                base_seq: "1".parse().unwrap(),
                body: "summary".into(),
                confirmation_sha256: "b".repeat(64),
            });
        }
        let ticket = bridge.reserve_turn_start(&instance).unwrap();
        let peer = async {
            let frame = read_json(&mut server).await;
            assert_eq!(frame["method"], "start_turn");
            assert_eq!(frame["request_id"], ticket.as_str());
            assert_eq!(frame["params"], serde_json::to_value(&turn).unwrap());
            let tree = if driver == Some("native") {
                SECOND
            } else {
                TREE
            };
            send(
                &mut server,
                result(&frame["request_id"], json!({"tree_id":tree,"run_id":RUN})),
            )
            .await;
        };
        let call = bridge.start_reserved_turn(ticket.clone(), turn.clone());
        let (reply, ()) = tokio::join!(within(call), peer);
        if driver == Some("native") {
            let failure = reply.unwrap_err();
            assert_eq!(failure.code, "run_unresolved");
            assert_eq!(failure.request_id.as_ref(), Some(&ticket));
        } else {
            assert_eq!(reply.unwrap().tree_id.as_str(), TREE);
        }
        assert_eq!(
            bridge
                .start_reserved_turn(ticket, turn)
                .await
                .unwrap_err()
                .code,
            "write_not_submitted"
        );
    }
}

#[tokio::test]
async fn media_output_text_receipt_recovery_freezes_permission_and_request() {
    for case in [
        "same",
        "lost",
        "gained",
        "second loss",
        "changed instance",
        "private detail",
    ] {
        let fixture = Fixture::new();
        let bridge = fixture.bridge();
        let mut first = fixture.server(true);
        let caps = &["media_output"][..];
        connected(
            &bridge,
            &mut first,
            if case == "gained" { &[] } else { caps },
        )
        .await;
        let mut next = fixture.server(false);
        let peer = async {
            let raw = read_bytes(&mut first).await;
            let request = body(&raw);
            let id = &request["request_id"];
            assert_eq!(
                request["params"],
                json!({"input":"中文问题","workspace":fixture.workspace(),"prompt_language":"en"})
            );
            if case == "private detail" {
                send(
                    &mut first,
                    json!({"kind":"error","request_id":id,"code":"rules_error","detail":"private"}),
                )
                .await;
                return request;
            }
            drop(first);
            handshake(
                &mut next,
                if case == "changed instance" {
                    SECOND
                } else {
                    FIRST
                },
                if case == "lost" { &[] } else { caps },
            )
            .await;
            if matches!(case, "same" | "second loss") {
                assert_eq!(read_bytes(&mut next).await, raw);
                if case == "same" {
                    send(&mut next, result(id, json!({"tree_id":TREE,"run_id":RUN}))).await;
                } else {
                    next.disconnect().unwrap();
                }
            }
            request
        };
        let call = async {
            let mut turn = fixture.start();
            turn.prompt_language = Some(crate::PromptLanguage::En);
            if case == "gained" {
                bridge.start_turn(turn).await
            } else {
                let ticket = bridge.reserve_turn_start(&FIRST.parse().unwrap()).unwrap();
                bridge.start_reserved_turn(ticket, turn).await
            }
        };
        let (reply, request) = tokio::join!(within(call), peer);
        if case == "same" {
            assert_eq!(reply.unwrap().run_id.as_str(), RUN);
        } else {
            let error = reply.unwrap_err();
            assert_eq!(error.code, "run_unresolved", "{case}");
            assert_eq!(error.request_id.unwrap().as_str(), request["request_id"]);
            if case != "gained" {
                assert!(error.detail.is_none());
            }
        }
        if matches!(case, "lost" | "gained" | "changed instance") {
            // The next frame must belong to an explicit read, never a start replay.
            view(&bridge, &fixture, &mut next, 1).await;
        }
    }
}

#[tokio::test]
async fn all_four_writes_recover_once_by_identical_id_and_parameters() {
    let caps = ["human_interactions", "turn_selection"];
    for method in [
        "start_turn",
        "cancel_run",
        "answer_approval",
        "answer_question",
    ] {
        for case in [
            "same",
            "changed",
            "second loss",
            "missing",
            "business error",
            "lost capability",
        ] {
            if case == "lost capability" && method == "cancel_run" {
                continue;
            }
            let fixture = Fixture::new();
            let bridge = fixture.bridge();
            let mut first = fixture.server(true);
            connected(&bridge, &mut first, &caps).await;
            let mut capture = Vec::new();
            let mut executions = 0;
            let mut next =
                (!matches!(case, "missing" | "business error")).then(|| fixture.server(false));
            let peer = async {
                let raw = read_bytes(&mut first).await;
                let req = body(&raw);
                assert_eq!(req["method"], method);
                assert_eq!(req["instance_id"], FIRST);
                let id = &req["request_id"];
                assert_eq!(id.as_str().unwrap().len(), 32);
                if method == "start_turn" {
                    assert_eq!(req["params"]["provider"], "");
                    assert!(!req["params"].as_object().unwrap().contains_key("model"));
                }
                capture.push(raw);
                executions += 1;
                if case == "business error" {
                    send(
                        &mut first,
                        json!({"kind":"error","request_id":id,"code":"command_rejected",
                        "detail":"fixture retained its business error"}),
                    )
                    .await;
                    return;
                }
                drop(first);
                if let Some(next) = next.as_mut() {
                    handshake(
                        next,
                        if case == "changed" { SECOND } else { FIRST },
                        if case == "lost capability" {
                            &[]
                        } else {
                            &caps
                        },
                    )
                    .await;
                    if matches!(case, "same" | "second loss") {
                        let replay = read_bytes(next).await;
                        // The peer's receipt cache indexes the original request ID.
                        assert_eq!(replay, capture[0]);
                        capture.push(replay);
                        if case == "same" {
                            let value = if method == "start_turn" {
                                json!({"tree_id":TREE,"run_id":RUN})
                            } else {
                                json!({})
                            };
                            send(next, result(id, value)).await;
                        } else {
                            next.disconnect().unwrap();
                        }
                    }
                }
            };
            let call = async {
                match method {
                    "start_turn" => {
                        let mut params = fixture.start();
                        params.provider = Some(String::new());
                        bridge
                            .start_turn(params)
                            .await
                            .map(|started| assert_eq!(started.run_id.as_str(), RUN))
                    }
                    "cancel_run" => bridge.cancel_run(target()).await,
                    "answer_approval" => {
                        bridge
                            .answer_approval(ApprovalParams {
                                tree_id: TREE.parse().unwrap(),
                                task_id: TREE.parse().unwrap(),
                                approval_id: "id:core-approval".into(),
                                decision: ApprovalDecision::Allow,
                            })
                            .await
                    }
                    _ => {
                        bridge
                            .answer_question(QuestionParams {
                                tree_id: TREE.parse().unwrap(),
                                task_id: TREE.parse().unwrap(),
                                question_id: "id:core-question".into(),
                                answer: "答复".into(),
                            })
                            .await
                    }
                }
            };
            let (answer, ()) = tokio::join!(within(call), peer);
            assert_eq!(executions, 1);
            assert_eq!(
                capture.len(),
                if matches!(case, "same" | "second loss") {
                    2
                } else {
                    1
                }
            );
            if case == "same" {
                answer.unwrap();
            } else {
                let error = answer.unwrap_err();
                assert_eq!(
                    error.request_id.unwrap().as_str(),
                    body(&capture[0])["request_id"]
                );
                let wanted = if case == "business error" {
                    "command_rejected"
                } else {
                    "run_unresolved"
                };
                assert_eq!(error.code, wanted, "{method} / {case}");
                if case == "business error" {
                    assert_eq!(
                        error.detail.as_deref(),
                        Some("fixture retained its business error")
                    );
                }
            }
            if matches!(case, "changed" | "lost capability") {
                // Only the next explicitly issued query is allowed on the new pipe.
                let error = bridge.list_roots(fixture.list_roots()).await.unwrap_err();
                assert_eq!(error.code, "unsupported_command");
                view(&bridge, &fixture, next.as_mut().unwrap(), 1).await;
                let state = bridge.connection_state();
                assert!(
                    matches!(&*state.borrow(), ConnectionState::Connected { negotiated }
                    if negotiated.instance_id.as_str() == (if case == "changed" { SECOND } else { FIRST }))
                );
            }
        }
    }
}
