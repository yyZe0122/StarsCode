use super::*;

mod shared;
mod workflow_supplement;
use crate::{
    ApprovalDecision, ApprovalParams, ConnectionState, HandoffConfirmation, PrepareHandoffParams,
    QuestionParams, RootHistoryParams, Sequence, SubscribeParams, SubscriptionFrame,
    SubscriptionMode,
};

async fn connected(bridge: &Bridge, server: &mut NamedPipeServer, caps: &[&str]) {
    let (client, _) = tokio::join!(within(bridge.connect()), handshake(server, FIRST, caps));
    assert_eq!(client.unwrap().minor, 0);
}

#[tokio::test]
async fn turn_usage_checks_instance_and_sanitizes_history_errors_on_the_main_pipe() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &["profiles"]).await;
    let params =
        json!({"workspace":fixture.workspace(),"tree_id":TREE,"run_id":RUN,"head_seq":"12"});
    let query = || serde_json::from_value(params.clone()).unwrap();
    let wrong = SECOND.parse().unwrap();
    let error = bridge.turn_usage(&wrong, query()).await.unwrap_err();
    assert_eq!(error.code, "instance_changed");
    let instance = FIRST.parse().unwrap();
    let peer = async {
        let request = read_json(&mut server).await;
        assert_eq!(request["method"], "turn_usage");
        assert_eq!(request["instance_id"], FIRST);
        assert_eq!(request["params"], params);
        send(
            &mut server,
            json!({"kind":"error","request_id":request["request_id"],
            "code":"invalid_cursor","detail":"private"}),
        )
        .await;
        let request = read_json(&mut server).await;
        let selection = json!({"driver":"native","provider_id":"test","model_ref":"test/vendor/main","role":"general"});
        let summary = json!({"calls":"1","usage_reported_calls":"1","cache_sample_calls":"1",
            "cache_sample_read_tokens":"8","cache_sample_denominator_tokens":"10","unsplit_prompt_calls":"0",
            "uncached_input_tokens":"2","uncached_input_tokens_calls":"1","cache_read_tokens":"8","cache_read_tokens_calls":"1",
            "cache_write_tokens":null,"cache_write_tokens_calls":"0","output_tokens":"1","output_tokens_calls":"1",
            "reasoning_tokens":null,"reasoning_tokens_calls":"0","total_tokens":"11","total_tokens_calls":"1"});
        send(&mut server, result(&request["request_id"], json!({"turn_usage":{
            "tree_id":TREE,"run_id":RUN,"head_seq":"12","start_seq":"1","state":"completed","offset":"0",
            "selection":selection,"summary":summary,"rows":[{"task_id":TREE,"admission_seq":"1","start_seq":"1",
            "scope":"primary","selection":selection,"first_call_seq":"4","summary":summary,"call":{
                "provider_id":"test","model_ref":"test/vendor/main","model_id":"wire-id","purpose":"chat"}}]
        }}))).await;
    };
    let calls = async {
        let error = bridge.turn_usage(&instance, query()).await.unwrap_err();
        assert_eq!(error.code, "invalid_cursor");
        assert!(error.detail.is_none());
        let page = bridge.turn_usage(&instance, query()).await.unwrap();
        assert_eq!(page.summary.total_tokens.unwrap().get(), 11);
        assert_eq!(page.rows[0].call.as_ref().unwrap().model_id, "wire-id");
        assert!(page.summary.cache_write_tokens.is_none());
    };
    tokio::join!(within(calls), peer);
}

async fn expect_update_exit(server: &mut NamedPipeServer) {
    assert_eq!(
        read_json(server).await,
        json!({"kind": "desktop_update_exit_if_idle", "instance_id": FIRST})
    );
    expect_eof(server).await;
}

#[tokio::test]
async fn update_pause_pins_the_authenticated_pipe_and_resumes_without_reviving_closed() {
    use std::os::windows::io::AsRawHandle;
    use windows_sys::Win32::System::Threading::GetProcessId;

    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let first = FIRST.parse().unwrap();
    assert!(bridge.update_endpoint_absent());
    let mut server = fixture.server(true);
    assert!(!bridge.update_endpoint_absent());
    connected(&bridge, &mut server, &[]).await;
    let peer = bridge.update_peer(&first).unwrap();
    assert_eq!(
        unsafe { GetProcessId(peer.as_raw_handle()) },
        std::process::id()
    );
    assert!(bridge.update_peer(&SECOND.parse().unwrap()).is_err());
    let generation = bridge.connection_state();
    bridge.pause_for_update(&peer).unwrap();
    assert!(bridge.pause_for_update(&peer).is_err());
    expect_update_exit(&mut server).await;
    assert!(!generation.has_changed().unwrap());
    assert!(bridge.update_peer(&first).is_err());
    assert!(bridge.list_roots(fixture.list_roots()).await.is_err());
    assert!(bridge.connect().await.is_err());
    bridge.resume_after_update();
    assert!(generation.has_changed().unwrap());
    assert!(matches!(
        *generation.borrow(),
        ConnectionState::Disconnected { .. }
    ));
    server.disconnect().unwrap();
    connected(&bridge, &mut server, &[]).await;
    // Even another physical connection to this same PID and instance is distinct.
    assert!(bridge.pause_for_update(&peer).is_err());
    let current = bridge.update_peer(&first).unwrap();
    bridge.pause_for_update(&current).unwrap();
    bridge.close();
    bridge.resume_after_update();
    assert!(matches!(*generation.borrow(), ConnectionState::Closed));
    assert!(bridge.connect().await.is_err());
    expect_eof(&mut server).await;
}

#[tokio::test]
async fn update_pause_refuses_inflight_write_without_losing_its_receipt() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let first = FIRST.parse().unwrap();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &[]).await;
    let peer = bridge.update_peer(&first).unwrap();
    let ticket = bridge.reserve_session_write("cancel_run", &first).unwrap();
    let reply = async {
        let req = read_json(&mut server).await;
        assert_eq!(bridge.pause_for_update(&peer).unwrap_err().code, "busy");
        send(&mut server, result(&req["request_id"], json!({}))).await;
    };
    let (outcome, ()) = tokio::join!(within(bridge.cancel_run(ticket, target())), reply);
    outcome.unwrap();
    bridge.pause_for_update(&peer).unwrap();
    expect_update_exit(&mut server).await;
}

#[tokio::test]
async fn update_pause_cannot_follow_a_disconnect_or_reuse_a_redialed_pipe() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let first = FIRST.parse().unwrap();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &[]).await;
    let peer = bridge.update_peer(&first).unwrap();
    let mut state = bridge.connection_state();
    server.disconnect().unwrap();
    within(state.wait_for(|s| matches!(s, ConnectionState::Disconnected { .. })))
        .await
        .unwrap();
    assert!(bridge.pause_for_update(&peer).is_err());
    connected(&bridge, &mut server, &[]).await;
    assert!(bridge.pause_for_update(&peer).is_err());
    bridge.close();
    expect_eof(&mut server).await;
}

#[tokio::test]
async fn update_resume_revokes_unsent_frame_and_ephemeral_link_cannot_pause() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let first = FIRST.parse().unwrap();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &[]).await;
    let peer = bridge.update_peer(&first).unwrap();
    bridge.pause_for_update(&peer).unwrap();
    bridge.resume_after_update();
    expect_eof(&mut server).await;
    server.disconnect().unwrap();
    let hello = async {
        within(server.connect()).await.unwrap();
        assert_eq!(read_json(&mut server).await["kind"], "hello");
        send(
            &mut server,
            json!({"kind":"hello_ack", "major":2, "minor":0,
            "mode":"ephemeral", "capabilities":["core"], "instance_id":FIRST}),
        )
        .await;
        capabilities(&mut server, FIRST, false, false).await;
    };
    let (ack, ()) = tokio::join!(within(bridge.connect()), hello);
    assert_eq!(ack.unwrap().mode, crate::Mode::Ephemeral);
    assert!(bridge.update_peer(&first).is_err());
    assert!(bridge.pause_for_update(&peer).is_err());
    bridge.close();
    expect_eof(&mut server).await;
}

#[tokio::test]
async fn quota_diagnostics_only_correlate_matching_core_errors() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let instance = FIRST.parse().unwrap();
    let mut main = fixture.server(true);
    connected(&bridge, &mut main, &["inspection"]).await;
    for matched in [true, false] {
        let mut short = fixture.server(false);
        let ticket = bridge
            .reserve_inspection(crate::InspectionMethod::OfficialQuotaRead, &instance)
            .unwrap();
        let params = serde_json::from_value(json!({
            "provider_id":"private", "expected_revision":"a".repeat(64), "refresh":true
        }))
        .unwrap();
        let reply = async {
            hello_ack(&mut short, FIRST, &["inspection"]).await;
            let req = read_json(&mut short).await;
            assert_eq!(req["method"], "official_quota_read");
            assert_eq!(req["request_id"], json!(ticket));
            let id = if matched { ticket.as_str() } else { "other" };
            send(
                &mut short,
                json!({"kind":"error", "request_id":id, "code":"inspection_busy", "detail":"private",
                       "failure":{"code":"command_failed","category":"unclassified","source":"core","stage":"command","retryable":false}}),
            )
            .await;
            expect_eof(&mut short).await;
        };
        let (response, ()) = tokio::join!(
            within(bridge.official_quota_read(ticket.clone(), params)),
            reply
        );
        let error = response.unwrap_err();
        assert_eq!(error.request_id.as_ref(), Some(&ticket));
        let encoded = serde_json::to_value(&error).unwrap();
        assert!(!encoded.to_string().contains("private"));
        if matched {
            assert_eq!(error.code, "inspection_busy");
            assert_eq!(encoded["failure"]["code"], "command_failed");
            let expected = crate::wire::types::inspection_correlation_id(
                &instance,
                "official_quota_read",
                &ticket,
            );
            assert!(expected.is_some());
            assert_eq!(encoded["correlation_id"], json!(expected));
        } else {
            assert_eq!(error.code, "protocol_error");
            assert!(encoded.get("correlation_id").is_none());
        }
    }
    bridge.close();
    expect_eof(&mut main).await;
}

#[tokio::test]
async fn update_pause_keeps_both_kinds_of_inspection_write_on_their_own_pipes() {
    use crate::InspectionMethod::{ModelMetadataRefresh, OfficialCliUpdateApply};

    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let first = FIRST.parse().unwrap();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &["inspection"]).await;
    let peer = bridge.update_peer(&first).unwrap();
    for method in [ModelMetadataRefresh, OfficialCliUpdateApply] {
        let mut short = fixture.server(false);
        let ticket = bridge.reserve_inspection(method, &first).unwrap();
        let request = async {
            if method == ModelMetadataRefresh {
                bridge
                    .model_metadata_refresh(
                        ticket.clone(),
                        serde_json::from_value(json!({})).unwrap(),
                    )
                    .await
                    .err()
                    .unwrap()
            } else {
                let params = serde_json::from_value(json!({
                    "expected_revision":"a".repeat(64), "plan_id":"b".repeat(64)
                }))
                .unwrap();
                bridge
                    .official_cli_update_apply(ticket.clone(), params)
                    .await
                    .err()
                    .unwrap()
            }
        };
        let reply = async {
            hello_ack(&mut short, FIRST, &["inspection"]).await;
            let req = read_json(&mut short).await;
            assert_eq!(req["request_id"], json!(ticket));
            assert_eq!(bridge.pause_for_update(&peer).unwrap_err().code, "busy");
            send(
                &mut short,
                json!({"kind":"error", "request_id":ticket, "code":"cancelled"}),
            )
            .await;
            expect_eof(&mut short).await;
        };
        let (err, ()) = tokio::join!(within(request), reply);
        assert_eq!(err.code, "cancelled");
        assert_eq!(err.request_id, Some(ticket));
        assert!(err.correlation_id.is_none());
    }
    bridge.pause_for_update(&peer).unwrap();
    expect_update_exit(&mut server).await;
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
async fn profile_and_turn_errors_are_private_and_follow_the_sent_ids() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &["profiles"]).await;
    let profile = bridge.profile_get(serde_json::from_value(json!({
        "scope":"global","profile_id":"demo"
    })).unwrap());
    let turns = bridge.root_turns(serde_json::from_value(json!({
        "workspace":fixture.workspace(),"tree_id":TREE,"head_seq":"5"
    })).unwrap());
    let peer = async {
        let a = read_json(&mut server).await;
        let b = read_json(&mut server).await;
        assert_ne!(a["request_id"], b["request_id"]);
        send(&mut server, json!({"kind":"error","request_id":"retired","code":"not_found"})).await;
        for req in [&b, &a] {
            let code = match req["method"].as_str().unwrap() {
                "profile_get" => "profile_unsafe",
                "root_turns" => "invalid_cursor",
                method => panic!("unexpected command {method}"),
            };
            send(&mut server, json!({"kind":"error","request_id":req["request_id"],
                "code":code,"detail":"private path"})).await;
        }
        [a, b]
    };
    let (profile, turns, sent) = tokio::join!(within(profile), within(turns), peer);
    for (method, code, error) in [
        ("profile_get", "profile_unsafe", profile.unwrap_err()),
        ("root_turns", "invalid_cursor", turns.unwrap_err()),
    ] {
        let req = sent.iter().find(|req| req["method"] == method).unwrap();
        assert_eq!(json!(error.request_id), req["request_id"]);
        assert_eq!(error.code, code);
        assert!(error.detail.is_none());
    }
}

#[tokio::test]
async fn model_fallback_history_uses_the_connection_grant_without_new_request_fields() {
    {
        let fixture = Fixture::new();
        let bridge = fixture.bridge();
        let mut server = fixture.server(true);
        connected(&bridge, &mut server, &[]).await;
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
            assert_eq!(response.unwrap(), page);
        }
    }
}

#[tokio::test]
async fn concurrent_command_replies_stream_acknowledgment_and_unsubscribe_are_separate() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &[]).await;
    let head = 9_007_199_254_740_992;
    view(&bridge, &fixture, &mut server, head).await;
    let (tx, mut rx) = SubscriptionFrame::channel();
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
                .is_ok()
        );
        bridge
            .subscribe_applied(&sub, seq.try_into().unwrap())
            .unwrap();
        assert_eq!(read_json(&mut server).await, json!({
            "kind":"subscribe_applied", "subscription_id":id, "seq":seq.to_string()
        }));
    }
    let peer = async {
        let req = read_json(&mut server).await;
        assert_eq!(
            req["method"], "unsubscribe",
            "application acknowledgments do not occupy RPC slots"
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
    let (tx, mut rx) = SubscriptionFrame::channel();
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
    assert_eq!(read_json(&mut replacement).await, json!({
        "kind":"subscribe_applied", "subscription_id":new_id, "seq":"5"
    }));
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
    connected(&bridge, &mut old, &[]).await;
    view(&bridge, &fixture, &mut old, 4).await;
    let (tx, mut rx) = SubscriptionFrame::channel();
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
    let (tx, _) = SubscriptionFrame::channel();
    assert!(bridge.subscribe_open(args(4), tx).is_err());
    view(&bridge, &fixture, &mut fresh, 1).await;
}

#[tokio::test]
async fn snapshot_matches_boundary_and_refreshes_run_binding_before_confirmation() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &[]).await;
    view(&bridge, &fixture, &mut server, 1).await;
    let (tx, mut rx) = SubscriptionFrame::channel();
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
    assert_eq!(read_json(&mut server).await, json!({
        "kind":"subscribe_applied", "subscription_id":id, "seq":"90"
    }));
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
        let (tx, mut rx) = SubscriptionFrame::channel();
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
async fn stream_overflow_bypasses_stalled_delivery_and_preserves_sibling_and_rpc() {
    for limit in ["frames", "bytes", "core"] {
        let fixture = Fixture::new();
        let bridge = fixture.bridge();
        let mut server = fixture.server(true);
        connected(&bridge, &mut server, &[]).await;
        view(&bridge, &fixture, &mut server, 1).await;
        let (tx, mut rx) = SubscriptionFrame::channel();
        let old = bridge.subscribe_open(args(1), tx).unwrap();
        let id = boundary(&mut server, 1, "replay", 1).await;
        assert!(matches!(within(rx.recv()).await, Some(SubscriptionFrame::Boundary { .. })));
        let (tx, mut other) = SubscriptionFrame::channel();
        let healthy = bridge.subscribe_open(args(1), tx).unwrap();
        let sibling = boundary(&mut server, 1, "replay", 1).await;
        assert!(matches!(within(other.recv()).await, Some(SubscriptionFrame::Boundary { .. })));
        let event = |seq| {
            let mut f = stream_event(&id, seq);
            if limit == "bytes" {
                f["event"]["payload"]["text"] = json!("x".repeat(800 << 10));
            }
            f
        };
        send(&mut server, event(2)).await;
        assert!(matches!(within(rx.recv()).await, Some(SubscriptionFrame::Event { .. })));
        let last = if limit == "bytes" { 8 } else { 97 };
        let peer = async {
            let req = read_json(&mut server).await;
            for seq in 3..=last {
                send(&mut server, event(seq)).await;
            }
            send(&mut server, result(&req["request_id"], listed())).await;
        };
        let (at_limit, ()) = tokio::join!(within(bridge.list_roots(fixture.list_roots())), peer);
        at_limit.unwrap();
        assert!(rx.try_recv().is_err());
        let peer = async {
            let req = read_json(&mut server).await;
            assert_eq!(req["method"], "list_roots");
            if limit == "core" {
                send(&mut server, json!({"kind":"error","request_id":id,"code":"slow_consumer"})).await;
            } else {
                send(&mut server, event(last + 1)).await;
            }
            send(&mut server, stream_event(&sibling, 2)).await;
            send(&mut server, result(&req["request_id"], listed())).await;
        };
        let (rpc, ()) = tokio::join!(within(bridge.list_roots(fixture.list_roots())), peer);
        rpc.unwrap();
        assert!(matches!(within(rx.recv()).await, Some(SubscriptionFrame::Ended { error: Some(err), .. })
            if err.code == "slow_consumer"));
        let off = read_json(&mut server).await;
        assert_eq!(off["params"]["subscription_id"], id);
        send(&mut server, result(&off["request_id"], json!({}))).await;
        assert!(matches!(within(other.recv()).await, Some(SubscriptionFrame::Event { event, .. }) if event.seq.get() == 2));
        bridge.subscribe_applied(&healthy, 2_u64.try_into().unwrap()).unwrap();
        assert_eq!(read_json(&mut server).await["subscription_id"], sibling);
        // The WebView reopens from its refreshed root on this same connection.
        view(&bridge, &fixture, &mut server, 102).await;
        let (tx, mut resumed) = SubscriptionFrame::channel();
        let new = bridge.subscribe_open(args(102), tx).unwrap();
        let new_id = boundary(&mut server, 102, "replay", 102).await;
        assert_ne!(new_id, id);
        assert!(matches!(within(resumed.recv()).await, Some(SubscriptionFrame::Boundary { .. })));
        assert!(bridge.subscribe_applied(&old, 2_u64.try_into().unwrap()).is_err());
        send(&mut server, stream_event(&new_id, 103)).await;
        assert!(matches!(within(resumed.recv()).await, Some(SubscriptionFrame::Event { .. })));
        bridge.subscribe_applied(&new, 103_u64.try_into().unwrap()).unwrap();
        assert_eq!(read_json(&mut server).await["seq"], "103");
    }
}

fn events_batch(id: &Value, first: u64, count: u64) -> Value {
    let events: Vec<_> = (first..first + count).map(|seq| stream_event(id, seq)["event"].clone()).collect();
    json!({"kind":"events_batch", "subscription_id":id, "tree_id":TREE, "events":events})
}

#[tokio::test]
async fn two_batches_wait_for_one_cumulative_confirmation() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &[]).await;
    view(&bridge, &fixture, &mut server, 1).await;
    let (tx, mut rx) = SubscriptionFrame::channel();
    let sub = bridge.subscribe_open(args(1), tx).unwrap();
    let id = boundary(&mut server, 1, "replay", 49).await;
    assert!(matches!(within(rx.recv()).await, Some(SubscriptionFrame::Boundary { .. })));
    for first in [2, 18, 34] {
        send(&mut server, events_batch(&id, first, 16)).await;
    }
    for first in [2, 18] {
        assert!(matches!(within(rx.recv()).await, Some(SubscriptionFrame::EventsBatch { events, .. })
            if events.len() == 16 && events[0].seq.get() == first));
    }
    assert!(rx.try_recv().is_err());
    for seq in [0_u64, 16, 34, 49] {
        assert!(bridge.subscribe_applied(&sub, seq.try_into().unwrap()).is_err());
    }
    for seq in [33_u64, 33, 17] {
        bridge.subscribe_applied(&sub, seq.try_into().unwrap()).unwrap();
    }
    assert_eq!(read_json(&mut server).await, json!({
        "kind":"subscribe_applied","subscription_id":id,"seq":"33"
    }));
    assert!(matches!(within(rx.recv()).await, Some(SubscriptionFrame::EventsBatch { events, .. })
        if events.last().unwrap().seq.get() == 49));
    bridge.subscribe_applied(&sub, 49_u64.try_into().unwrap()).unwrap();
    assert_eq!(read_json(&mut server).await["seq"], "49");
}

#[test]
fn batch_wire_limits_and_sequence_are_checked_before_routing() {
    let id = json!("batch");
    let valid = |f| crate::wire::decode(&serde_json::to_vec(&f).unwrap()).is_ok();
    assert!(valid(events_batch(&id, 1, 16)));
    assert!(!valid(events_batch(&id, 1, 17)));
    assert!(!valid(events_batch(&id, 1, 0)));
    let mut frame = events_batch(&id, 1, 2);
    frame["events"][1]["seq"] = json!("3");
    assert!(!valid(frame));
    let mut frame = events_batch(&id, 1, 2);
    frame["events"][1]["payload"]["text"] = json!("x".repeat(256 << 10));
    assert!(!valid(frame));
    let mut single = stream_event(&id, 1);
    single["event"]["payload"]["text"] = json!("x".repeat(512 << 10));
    assert!(valid(single));
}

#[tokio::test]
async fn handshake_rejections_close_real_pipe_before_business_requests() {
    for (major, minor, caps, code) in [
        (1, 7, vec!["core"], "version_mismatch"),
        (2, 0, vec!["media"], "unsupported_command"),
        (2, 0, vec!["core","diagnostics"], "protocol_error"),
        (2, 1, vec!["core"], "protocol_error"),
    ] {
        let fixture = Fixture::new();
        let bridge = fixture.bridge();
        let mut server = fixture.server(true);
        let peer = async {
            within(server.connect()).await.unwrap();
            assert_eq!(read_json(&mut server).await["kind"], "hello");
            send(
                &mut server,
                json!({"kind":"hello_ack","major":major,"minor":minor,"mode":"persistent",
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
    connected(&bridge, &mut server, &[]).await;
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
                system_prompt: None,
                subagent_model: None,
                skip_history_media: None,
                permission_tier: None,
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
            bridge.start_reserved_turn(bridge.reserve_turn_start(&instance).unwrap(), turn.clone()).await.unwrap_err().code,
            "write_not_submitted"
        );
        turn.handoff.as_mut().unwrap().confirmed = true;
        let ticket = bridge.reserve_turn_start(&instance).unwrap();
        assert_eq!(bridge.start_reserved_turn(ticket, turn).await.unwrap().run_id.as_str(), RUN);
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
async fn contracted_write_budget_counts_the_header_and_padding_on_both_reply_kinds() {
    for (method, code) in [
        ("answer_question", Some("invalid_answer")),
        ("rewind_apply", Some("rewind_conflict")),
        ("answer_question", None),
    ] {
        for size in [1024usize, 1025] {
            let fixture = Fixture::new();
            let bridge = fixture.bridge();
            let mut server = fixture.server(true);
            connected(&bridge, &mut server, &[]).await;
            let peer = async {
                let request = read_json(&mut server).await;
                assert_eq!(request["method"], method);
                let id = &request["request_id"];
                let frame = match code {
                    Some(code) => json!({"kind":"error","request_id":id,"code":code}),
                    None => result(id, json!({})),
                };
                let mut raw = wire::encode(&frame).unwrap();
                raw.resize(size, b' ');
                raw[..4].copy_from_slice(&((size - 4) as u32).to_be_bytes());
                within(server.write_all(&raw)).await.unwrap();
                id.clone()
            };
            let call = async {
                if method == "answer_question" {
                    let ticket = bridge
                        .reserve_session_write(method, &FIRST.parse().unwrap())
                        .unwrap();
                    bridge
                        .answer_question(
                            ticket,
                            QuestionParams {
                                tree_id: TREE.parse().unwrap(),
                                task_id: TREE.parse().unwrap(),
                                question_id: "id:core-question".into(),
                                answer: Some("ok".into()),
                                answers: None,
                            },
                        )
                        .await
                } else {
                    let params = serde_json::from_value(json!({
                        "workspace":fixture.workspace(), "tree_id":TREE, "run_id":RUN,
                        "head_seq":"12", "scope":"code", "token":"a".repeat(64)
                    })).unwrap();
                    bridge.rewind_apply(&FIRST.parse().unwrap(), params).await.map(|_| ())
                }
            };
            let (reply, id) = tokio::join!(within(call), peer);
            let expected = if size > 1024 { Some("run_unresolved") } else { code };
            if let Some(expected) = expected {
                let error = reply.unwrap_err();
                assert_eq!(error.code, expected, "{method} at {size} bytes");
                assert_eq!(json!(error.request_id), id);
            } else {
                reply.unwrap();
            }
        }
    }
}

#[tokio::test]
async fn reserved_turn_accepts_only_its_own_private_errors() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &["media"]).await;
    for (code, detail, expected) in [
        ("invalid_media", false, "invalid_media"),
        ("invalid_media", true, "run_unresolved"),
        ("export_conflict", false, "run_unresolved"),
        ("credential_invalid", false, "run_unresolved"),
        ("steer_full", false, "run_unresolved"),
    ] {
        let ticket = bridge.reserve_turn_start(&FIRST.parse().unwrap()).unwrap();
        let peer = async {
            let request = read_json(&mut server).await;
            assert_eq!(request["request_id"], ticket.as_str());
            let mut error = json!({"kind":"error","request_id":ticket.as_str(),"code":code});
            if detail {
                error["detail"] = json!("private path");
            }
            send(&mut server, error).await;
        };
        let call = bridge.start_reserved_turn(ticket.clone(), fixture.start());
        let (reply, ()) = tokio::join!(within(call), peer);
        let error = reply.unwrap_err();
        assert_eq!(error.code, expected, "{code}");
        assert_eq!(error.request_id.as_ref(), Some(&ticket));
        assert!(error.detail.is_none());
    }
}

#[tokio::test]
async fn media_output_requires_one_ticket_even_for_text_and_handoff() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(
        &bridge,
        &mut server,
        &["media"],
    )
    .await;
    let instance = FIRST.parse().unwrap();
    assert!(within(bridge.start_turn(fixture.start())).await.is_err());
    // Media alone does not grant profile use.
    for extra in [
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
        let caps = &["media"][..];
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
            let ticket = bridge.reserve_turn_start(&FIRST.parse().unwrap()).unwrap();
            bridge.start_reserved_turn(ticket, turn).await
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
async fn rename_does_not_replay_after_losing_the_original_receipt() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut first = fixture.server(true);
    connected(&bridge, &mut first, &[]).await;
    let ticket = bridge
        .reserve_session_write("rename_root", &FIRST.parse().unwrap())
        .unwrap();
    let params = json!({
        "workspace":fixture.workspace(),"tree_id":TREE,"base_head_seq":"7","title":"Updated"
    });
    let write = || {
        bridge.rename_root(
            ticket.clone(),
            serde_json::from_value(params.clone()).unwrap(),
        )
    };
    let peer = async {
        let request = read_json(&mut first).await;
        assert_eq!(request["request_id"], json!(ticket));
        assert_eq!(request["method"], "rename_root");
        assert_eq!(request["params"], params);
        first.disconnect().unwrap();
    };
    // Reconnecting here would wait for a handshake on this second pipe.
    let mut next = fixture.server(false);
    let (outcome, ()) = tokio::join!(within(write()), peer);
    let error = outcome.unwrap_err();
    assert_eq!(error.code, "run_unresolved");
    assert_eq!(error.request_id.as_ref(), Some(&ticket));
    assert_eq!(write().await.unwrap_err().code, "write_not_submitted");
    connected(&bridge, &mut next, &[]).await;
}

#[tokio::test]
async fn grouped_answer_consumes_one_ticket_without_transport_replay() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut first = fixture.server(true);
    connected(&bridge, &mut first, &[]).await;
    let method = "answer_question";
    let params = json!({"tree_id":TREE,"task_id":TREE,"question_id":"7","answers":[
        {"key":"7.1","answer":" a,b; "},{"key":"7.2","answer":"one\nline"}]});
    for case in ["success", "storage_error", "invalid_answer", "lost"] {
        let ticket = bridge
            .reserve_session_write(method, &FIRST.parse().unwrap())
            .unwrap();
        let write = || {
            bridge.answer_question(
                ticket.clone(),
                serde_json::from_value(params.clone()).unwrap(),
            )
        };
        let peer = async {
            let request = read_json(&mut first).await;
            assert_eq!(request["request_id"], json!(ticket));
            assert_eq!(request["method"], method);
            assert_eq!(request["params"], params);
            match case {
                "lost" => first.disconnect().unwrap(),
                "success" => send(&mut first, result(&request["request_id"], json!({}))).await,
                _ => {
                    send(
                        &mut first,
                        json!({"kind":"error","request_id":ticket,"code":case}),
                    )
                    .await
                }
            }
        };
        // A second pipe is available. A transport retry would hang on its handshake.
        let mut next = (case == "lost").then(|| fixture.server(false));
        let (outcome, ()) = tokio::join!(within(write()), peer);
        if case == "success" {
            outcome.unwrap();
        } else {
            let error = outcome.unwrap_err();
            assert_eq!(
                error.code,
                if case == "invalid_answer" {
                    case
                } else {
                    "run_unresolved"
                }
            );
            assert_eq!(error.request_id.as_ref(), Some(&ticket));
            assert!(error.detail.is_none());
        }
        assert_eq!(write().await.unwrap_err().code, "write_not_submitted");
        if let Some(server) = next.as_mut() {
            connected(&bridge, server, &[]).await;
            view(&bridge, &fixture, server, 1).await;
        }
    }
}

#[tokio::test]
async fn all_four_writes_recover_once_by_identical_id_and_parameters() {
    let caps = ["profiles"];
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
            if case == "lost capability" && method != "start_turn" {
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
                            .start_reserved_turn(bridge.reserve_turn_start(&FIRST.parse().unwrap()).unwrap(), params)
                            .await
                            .map(|started| assert_eq!(started.run_id.as_str(), RUN))
                    }
                    "cancel_run" => {
                        let ticket = bridge
                            .reserve_session_write(method, &FIRST.parse().unwrap())
                            .unwrap();
                        bridge.cancel_run(ticket, target()).await
                    }
                    "answer_approval" => {
                        let ticket = bridge
                            .reserve_session_write(method, &FIRST.parse().unwrap())
                            .unwrap();
                        bridge
                            .answer_approval(
                                ticket,
                                ApprovalParams {
                                    tree_id: TREE.parse().unwrap(),
                                    task_id: TREE.parse().unwrap(),
                                    approval_id: "id:core-approval".into(),
                                    decision: ApprovalDecision::Allow,
                                },
                            )
                            .await
                    }
                    _ => {
                        bridge
                            .answer_question(
                                bridge
                                    .reserve_session_write(method, &FIRST.parse().unwrap())
                                    .unwrap(),
                                QuestionParams {
                                    tree_id: TREE.parse().unwrap(),
                                    task_id: TREE.parse().unwrap(),
                                    question_id: "id:core-question".into(),
                                    answer: Some("答复".into()),
                                    answers: None,
                                },
                            )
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
                // An unregistered code with free text is not a definite refusal.
                assert_eq!(error.code, "run_unresolved", "{method} / {case}");
                assert!(error.detail.is_none());
            }
            if matches!(case, "changed" | "lost capability") {
                // Only the next explicitly issued query is allowed on the new pipe.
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
