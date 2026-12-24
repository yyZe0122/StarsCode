use super::*;
use crate::{ReadSharedContextParams, ReadTaskNotebookParams, UpdateSharedContextParams};

const CAPS: &[&str] = &[];

fn preview_query(fixture: &Fixture) -> PrepareHandoffParams {
    serde_json::from_value(json!({
        "workspace":fixture.workspace(),"tree_id":TREE,"driver":"codex","model":"test/a",
        "context":{"input_bytes":1,"input_sha256":"a".repeat(64)}
    }))
    .unwrap()
}

#[tokio::test]
async fn two_waiting_previews_leave_control_requests_available() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, CAPS).await;
    let instance = FIRST.parse().unwrap();
    let preview = || bridge.prepare_handoff(&instance, preview_query(&fixture));
    let peer = async {
        let first = read_json(&mut server).await;
        let second = read_json(&mut server).await;
        assert_eq!(within(preview()).await.unwrap_err().code, "slow_consumer");
        view(&bridge, &fixture, &mut server, 5).await;
        for request in [second, first] {
            assert_eq!(request["method"], "prepare_handoff");
            send(
                &mut server,
                json!({"kind":"error","request_id":request["request_id"],"code":"head_conflict"}),
            )
            .await;
        }
    };
    let (a, b, ()) = tokio::join!(within(preview()), within(preview()), peer);
    assert_eq!(a.unwrap_err().code, "head_conflict");
    assert_eq!(b.unwrap_err().code, "head_conflict");
}

#[tokio::test]
async fn pending_preview_does_not_expand_another_request_or_accept_a_stray_id() {
    use sha2::{Digest, Sha256};
    for stray in [false, true] {
        let fixture = Fixture::new();
        let bridge = fixture.bridge();
        let mut server = fixture.server(true);
        connected(&bridge, &mut server, CAPS).await;
        let instance = FIRST.parse().unwrap();
        let peer = async {
            let a = read_json(&mut server).await;
            let b = read_json(&mut server).await;
            let control = if a["method"] == "root_view" { a } else { b };
            assert_eq!(control["method"], "root_view");
            let source = root_view_value(5)["root_view"]["selection"].clone();
            let mut target = source.clone();
            target.as_object_mut().unwrap().remove("backend_ref");
            target["driver"] = json!("codex");
            target["model"] = json!("test/a");
            let body = "x".repeat(wire::MAX_PAYLOAD + 1);
            let id = if stray {
                json!("stray")
            } else {
                control["request_id"].clone()
            };
            let response = result(
                &id,
                json!({
                    "source":{"seq":"5","selection":source},"target":target,"base_seq":"5",
                    "body":body,"bytes":body.len(),"sha256":wire::types::lower_hex(&Sha256::digest(body.as_bytes())),
                    "confirmation_sha256":"b".repeat(64),"plan":{"action":"replace","reason":"resume_point_missing",
                    "sent":[],"skipped":[],"omitted_count":0,"import":{"mode":"local","refs":["2:2:1"]}}
                }),
            );
            let bytes = serde_json::to_vec(&response).unwrap();
            wire::decode(&bytes).unwrap();
            server.write_u32(bytes.len() as u32).await.unwrap();
            server.write_all(&bytes).await.unwrap();
            expect_eof(&mut server).await;
        };
        let (preview, control, ()) = tokio::join!(
            within(bridge.prepare_handoff(&instance, preview_query(&fixture))),
            within(bridge.root_view(fixture.root_view())),
            peer
        );
        assert!(preview.is_err());
        assert_eq!(control.unwrap_err().code, "protocol_error");
    }
}

#[tokio::test]
async fn context_edit_consumes_one_ticket_and_recovers_identical_receipt() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut first = fixture.server(true);
    connected(&bridge, &mut first, CAPS).await;
    let mut next = fixture.server(false);
    let ticket = bridge
        .reserve_shared_context("update_shared_context", &FIRST.parse().unwrap())
        .unwrap();
    let update:UpdateSharedContextParams=serde_json::from_value(json!({
        "tree_id":TREE,"workspace":fixture.workspace(),"base_head_seq":"5","ref":"1:2:1","op":"exclude"
    })).unwrap();
    let peer = async {
        let raw = read_bytes(&mut first).await;
        let request = body(&raw);
        assert_eq!(request["request_id"], ticket.as_str());
        assert_eq!(request["method"], "update_shared_context");
        drop(first);
        handshake(&mut next, FIRST, CAPS).await;
        assert_eq!(read_bytes(&mut next).await, raw);
        send(&mut next, result(&request["request_id"], json!({}))).await;
    };
    let (reply, ()) = tokio::join!(
        within(bridge.update_shared_context(ticket.clone(), update.clone())),
        peer
    );
    reply.unwrap();
    assert_eq!(
        bridge
            .update_shared_context(ticket, update)
            .await
            .unwrap_err()
            .code,
        "write_not_submitted"
    );
}

#[tokio::test]
async fn task_notebook_reads_only_the_current_instance_and_page() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, CAPS).await;
    let query = json!({"workspace":fixture.workspace(),"tree_id":TREE,"head_seq":"5","section":"notes","offset":0});
    let q: ReadTaskNotebookParams = serde_json::from_value(query.clone()).unwrap();
    let peer = async {
        for code in ["head_conflict", "invalid_path"] {
            let req = read_json(&mut server).await;
            send(
                &mut server,
                json!({
                    "kind":"error","request_id":req["request_id"],"code":code,"detail":"private"
                }),
            )
            .await;
        }
        for head in ["5", "6"] {
            let req = read_json(&mut server).await;
            assert_eq!(req["method"], "read_task_notebook");
            assert_eq!(req["params"], query);
            let mut page = query.clone();
            page["head_seq"] = json!(head);
            page["version"] = json!("1");
            page["items"] =
                json!([{"seq":"4","version":"1","author":"model","kind":"notes","text":"private"}]);
            send(
                &mut server,
                result(&req["request_id"], json!({"task_notebook":page})),
            )
            .await;
        }
    };
    let calls = async {
        let instance = FIRST.parse().unwrap();
        let err = bridge
            .read_task_notebook(&TREE.parse().unwrap(), q.clone())
            .await
            .unwrap_err();
        assert_eq!(err.code, "instance_changed");
        for code in ["head_conflict", "protocol_error"] {
            let err = bridge
                .read_task_notebook(&instance, q.clone())
                .await
                .unwrap_err();
            assert_eq!(err.code, code);
            assert!(err.detail.is_none() && err.failure.is_none());
        }
        let page = bridge
            .read_task_notebook(&instance, q.clone())
            .await
            .unwrap();
        assert_eq!(page.items[0].text, "private");
        let err = bridge.read_task_notebook(&instance, q).await.unwrap_err();
        assert!(err.detail.is_none());
    };
    tokio::join!(within(calls), peer);
}

#[tokio::test]
async fn context_read_rejects_wrong_head_and_never_displays_peer_errors() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, CAPS).await;
    let target = json!({"driver":"native","model":"test/a","action":"resume","mode":"plan"});
    let q: ReadSharedContextParams = serde_json::from_value(json!({
        "tree_id":TREE,"workspace":fixture.workspace(),"head_seq":"5","keyword":"query","target":target
    }))
    .unwrap();
    let peer = async {
        let req = read_json(&mut server).await;
        assert_eq!(req["method"], "read_shared_context");
        assert_eq!(req["params"]["target"], target);
        send(&mut server,json!({"kind":"error","request_id":req["request_id"],"code":"head_conflict","detail":"private"})).await;
        let req = read_json(&mut server).await;
        send(
            &mut server,
            result(
                &req["request_id"],
                json!({"shared_context":{"head_seq":"7","items":[]}}),
            ),
        )
        .await;
    };
    let calls = async {
        let instance = FIRST.parse().unwrap();
        let err = bridge
            .read_shared_context(&TREE.parse().unwrap(), q.clone())
            .await
            .unwrap_err();
        assert_eq!(err.code, "instance_changed");
        let err = bridge
            .read_shared_context(&instance, q.clone())
            .await
            .unwrap_err();
        assert_eq!(err.code, "head_conflict");
        assert!(err.detail.is_none());
        let err = bridge.read_shared_context(&instance, q).await.unwrap_err();
        assert!(err.detail.is_none());
    };
    tokio::join!(within(calls), peer);
}

#[tokio::test]
async fn changed_profile_grant_forbids_replaying_a_text_start_in_either_direction() {
    let profiles = &["profiles"][..];
    for (before, after) in [(profiles, CAPS), (CAPS, profiles)] {
        let fixture = Fixture::new();
        let bridge = fixture.bridge();
        let mut first = fixture.server(true);
        connected(&bridge, &mut first, before).await;
        let mut next = fixture.server(false);
        let peer = async {
            let req = read_json(&mut first).await;
            drop(first);
            handshake(&mut next, FIRST, after).await;
            req
        };
        let start = async {
            let ticket = bridge.reserve_turn_start(&FIRST.parse().unwrap()).unwrap();
            bridge.start_reserved_turn(ticket, fixture.start()).await
        };
        let (reply, req) = tokio::join!(within(start), peer);
        let err = reply.unwrap_err();
        assert_eq!(err.code, "run_unresolved");
        assert_eq!(req["request_id"], err.request_id.unwrap().as_str());
        view(&bridge, &fixture, &mut next, 1).await;
    }
}

#[tokio::test]
async fn tool_call_and_handoff_probes_are_independent_on_each_physical_pipe() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    for (handoff, tools) in [(false, true), (true, false), (true, true), (false, false)] {
        let peer = async {
            hello_ack(&mut server, FIRST, CAPS).await;
            capabilities(&mut server, FIRST, handoff, tools).await;
        };
        let (opened, ()) = tokio::join!(within(bridge.connect()), peer);
        let ack = serde_json::to_value(opened.unwrap()).unwrap();
        assert_eq!(
            ack.get("handoff_continuity").and_then(Value::as_bool),
            handoff.then_some(true)
        );
        assert_eq!(
            ack.get("tool_call_sequences").and_then(Value::as_bool),
            tools.then_some(true)
        );
        let mut state = bridge.connection_state();
        server.disconnect().unwrap();
        within(state.wait_for(|s| matches!(s, ConnectionState::Disconnected { .. })))
            .await
            .unwrap();
    }
}

#[tokio::test]
async fn handoff_negotiation_rejects_invalid_or_unmatched_acknowledgements() {
    for (method, case) in ["handoff_capabilities", "tool_call_capabilities"]
        .into_iter()
        .flat_map(|method| {
            ["missing", "extra", "version", "wrong_id", "error"].map(|case| (method, case))
        })
    {
        let fixture = Fixture::new();
        let bridge = fixture.bridge();
        let mut server = fixture.server(true);
        let peer = async {
            hello_ack(&mut server, FIRST, CAPS).await;
            if method == "tool_call_capabilities" {
                probe_capability(&mut server, FIRST, "handoff_capabilities", true).await;
            }
            let request = read_json(&mut server).await;
            assert_eq!(request["method"], method);
            let id = &request["request_id"];
            let response = match case {
                "missing" => result(id, json!({})),
                "extra" => result(id, json!({"version":1,"extra":true})),
                "version" => result(id, json!({"version":2})),
                "wrong_id" => result(&json!("other"), json!({"version":1})),
                _ => json!({"kind":"error","request_id":id,"code":"invalid_result"}),
            };
            send(&mut server, response).await;
            expect_eof(&mut server).await;
        };
        let (opened, ()) = tokio::join!(within(bridge.connect()), peer);
        assert_eq!(
            opened.unwrap_err().code,
            "protocol_error",
            "{method}: {case}"
        );
    }
}

#[tokio::test]
async fn handoff_resume_unavailable_requires_a_negotiated_bare_start_refusal() {
    for (enabled, detail, expected) in [
        (false, false, "run_unresolved"),
        (true, true, "run_unresolved"),
        (true, false, "resume_unavailable"),
    ] {
        let fixture = Fixture::new();
        let bridge = fixture.bridge();
        let mut server = fixture.server(true);
        let peer = async {
            hello_ack(&mut server, FIRST, CAPS).await;
            capabilities(&mut server, FIRST, enabled, false).await;
        };
        let (opened, ()) = tokio::join!(within(bridge.connect()), peer);
        let ticket = bridge
            .reserve_turn_start(&opened.unwrap().instance_id)
            .unwrap();
        let mut start = fixture.start();
        start.session_id = Some(TREE.parse().unwrap());
        let peer = async {
            let request = read_json(&mut server).await;
            assert_eq!(request["method"], "start_turn");
            let mut err = json!({"kind":"error","request_id":request["request_id"],"code":"resume_unavailable"});
            if detail {
                err["detail"] = json!("unexpected");
            }
            send(&mut server, err).await;
        };
        let (reply, ()) = tokio::join!(
            within(bridge.start_reserved_turn(ticket.clone(), start)),
            peer
        );
        let error = reply.unwrap_err();
        assert_eq!(error.code, expected);
        assert_eq!(error.request_id.as_ref(), Some(&ticket));
    }
}

#[tokio::test]
async fn handoff_start_lost_on_the_wire_is_written_once_then_only_original_receipts_are_read() {
    use sha2::{Digest, Sha256};
    for case in [
        "applied",
        "legacy",
        "pending",
        "unknown",
        "refused",
        "conflict",
        "wrong_tree",
        "wrong_id",
        "wrong_method",
        "wrong_action",
        "missing",
        "unconfirmed",
        "not_sent",
        "mismatch",
        "at_start",
        "changed_grant",
        "changed_version",
        "changed_instance",
    ] {
        let fixture = Fixture::new();
        let bridge = fixture.bridge();
        let mut first = fixture.server(true);
        let enabled = case != "legacy";
        let peer = async {
            hello_ack(&mut first, FIRST, CAPS).await;
            capabilities(&mut first, FIRST, enabled, false).await;
        };
        let (opened, ()) = tokio::join!(within(bridge.connect()), peer);
        let ack = opened.unwrap();
        assert_eq!(ack.handoff_continuity, enabled);
        assert_eq!(
            serde_json::to_value(&ack)
                .unwrap()
                .get("handoff_continuity")
                .is_some(),
            enabled
        );
        let mut next = fixture.server(false);
        let ticket = bridge.reserve_turn_start(&ack.instance_id).unwrap();
        let start: StartTurnParams = serde_json::from_value(json!({
            "workspace":fixture.workspace(),"input":"q","session_id":TREE,"driver":"codex","model":"test/vendor/model",
            "handoff":{"confirmed":true,"base_seq":"9","body":"summary","confirmation_sha256":"b".repeat(64),
                "action":"open","context":{"input_bytes":1,"input_sha256":wire::types::lower_hex(&Sha256::digest(b"q"))}}
        })).unwrap();
        let peer = async {
            let request = read_json(&mut first).await;
            assert_eq!(request["method"], "start_turn");
            assert_eq!(request["request_id"], ticket.as_str());
            drop(first);
            let instance = if case == "changed_instance" {
                SECOND
            } else {
                FIRST
            };
            let caps = if case == "changed_grant" {
                &["profiles"][..]
            } else {
                CAPS
            };
            hello_ack(&mut next, instance, caps).await;
            capabilities(
                &mut next,
                instance,
                enabled && case != "changed_version",
                false,
            )
            .await;
            if case.starts_with("changed_") {
                return;
            }
            let lookup = read_json(&mut next).await;
            assert_eq!(lookup["method"], "get_command_receipt", "{case}");
            assert_eq!(
                lookup["params"],
                json!({"origin_instance":FIRST,"request_id":ticket.as_str(),"method":"start_turn"})
            );
            let id = &request["request_id"];
            let inner = match case {
                "wrong_id" => result(&json!("other"), json!({"tree_id":TREE,"run_id":RUN})),
                "wrong_tree" => result(id, json!({"tree_id":SECOND,"run_id":RUN})),
                "wrong_method" => result(id, json!({})),
                "wrong_action" => {
                    json!({"kind":"error","request_id":id,"code":"handoff_resume_unverified"})
                }
                "conflict" => json!({"kind":"error","request_id":id,"code":"request_id_conflict"}),
                "refused" => json!({"kind":"error","request_id":id,"code":"head_conflict"}),
                _ => result(id, json!({"tree_id":TREE,"run_id":RUN})),
            };
            let receipt = match case {
                "pending" | "unknown" => json!({"state":case}),
                _ => json!({"state":"done","reply":inner.to_string()}),
            };
            send(
                &mut next,
                result(&lookup["request_id"], json!({"command_receipt":receipt})),
            )
            .await;
            if !matches!(
                case,
                "applied"
                    | "legacy"
                    | "missing"
                    | "unconfirmed"
                    | "not_sent"
                    | "mismatch"
                    | "at_start"
            ) {
                return;
            }
            let delivery = read_json(&mut next).await;
            assert_eq!(delivery["method"], "get_turn_handoff");
            assert_eq!(delivery["params"], json!({"tree_id":TREE,"run_id":RUN}));
            let source = root_view_value(9)["root_view"]["selection"].clone();
            let mut target = source.clone();
            target["driver"] = json!("codex");
            target["model"] = json!("test/vendor/model");
            target["backend_ref"] = json!("new");
            let mut record = json!({"state":"applied","source":{"seq":"1","selection":source},"target":target,
                "base_seq":"9","bytes":7,"sha256":wire::types::lower_hex(&Sha256::digest(b"summary")),
                "confirmation_sha256":"b".repeat(64),"effective_binding":{"seq":"11","selection":target}});
            match case {
                "missing" => record = Value::Null,
                "mismatch" => record["confirmation_sha256"] = json!("e".repeat(64)),
                "at_start" => record["effective_binding"]["seq"] = json!("10"),
                "unconfirmed" | "not_sent" => {
                    record["state"] = json!("unconfirmed");
                    record["reason"] = json!(if case == "not_sent" {
                        "handoff_not_sent"
                    } else {
                        "handoff_delivery_unconfirmed"
                    });
                    record["effective_binding"] = record["source"].clone();
                }
                _ => {}
            }
            send(
                &mut next,
                result(&delivery["request_id"], json!({"handoff":record})),
            )
            .await;
        };
        let (reply, ()) = tokio::join!(within(bridge.submit_turn(ticket.clone(), start)), peer);
        if matches!(case, "applied" | "legacy" | "not_sent") {
            assert_eq!(reply.unwrap().run_id.as_str(), RUN);
        } else {
            let failure = reply.unwrap_err();
            let err = &failure.error;
            assert_eq!(
                err.code,
                if case == "refused" {
                    "head_conflict"
                } else {
                    "run_unresolved"
                },
                "{case}"
            );
            assert_eq!(err.request_id.as_ref(), Some(&ticket));
            let mut expected = json!({"code":err.code,"request_id":ticket.as_str()});
            if matches!(case, "missing" | "unconfirmed" | "mismatch" | "at_start") {
                expected["accepted_run_id"] = json!(RUN);
            }
            assert_eq!(serde_json::to_value(failure).unwrap(), expected, "{case}");
        }
        if case.starts_with("changed_") {
            view(&bridge, &fixture, &mut next, 1).await;
        }
    }
}

#[tokio::test]
async fn shared_start_correctly_routes_a_pre_admission_refusal() {
    use sha2::{Digest, Sha256};
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, CAPS).await;
    let start:StartTurnParams=serde_json::from_value(json!({
        "workspace":fixture.workspace(),"input":"q","session_id":TREE,"driver":"codex","model":"test/vendor/model",
        "handoff":{"confirmed":true,"base_seq":"9","body":"summary","confirmation_sha256":"b".repeat(64),
            "action":"resume","context":{"input_bytes":1,"input_sha256":wire::types::lower_hex(&Sha256::digest(b"q"))}}
    })).unwrap();
    assert!(bridge.start_turn(start.clone()).await.is_err());
    for (detail, want) in [
        (false, "handoff_resume_unverified"),
        (true, "run_unresolved"),
    ] {
        let ticket = bridge.reserve_turn_start(&FIRST.parse().unwrap()).unwrap();
        let peer = async {
            let req = read_json(&mut server).await;
            assert_eq!(req["request_id"], ticket.as_str());
            assert_eq!(req["params"], serde_json::to_value(&start).unwrap());
            let mut err = json!({"kind":"error","request_id":ticket.as_str(),"code":"handoff_resume_unverified"});
            if detail {
                err["detail"] = json!("private");
            }
            send(&mut server, err).await;
        };
        let (reply, ()) = tokio::join!(
            within(bridge.start_reserved_turn(ticket.clone(), start.clone())),
            peer
        );
        let err = reply.unwrap_err();
        assert_eq!(err.code, want);
        assert_eq!(err.request_id.unwrap(), ticket);
        assert!(err.detail.is_none());
    }
}
