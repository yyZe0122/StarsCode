use super::*;
use crate::{ReadSharedContextParams, UpdateSharedContextParams};

const CAPS: &[&str] = &[
    "turn_selection",
    "turn_handoff",
    "root_history",
    "task_history",
    "shared_context",
];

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
async fn changed_recall_grant_forbids_replaying_a_text_start_in_either_direction() {
    for (before, after) in [(CAPS, &CAPS[..4]), (&CAPS[..4], CAPS)] {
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
            if before == CAPS {
                let ticket = bridge.reserve_turn_start(&FIRST.parse().unwrap()).unwrap();
                bridge.start_reserved_turn(ticket, fixture.start()).await
            } else {
                bridge.start_turn(fixture.start()).await
            }
        };
        let (reply, req) = tokio::join!(within(start), peer);
        let err = reply.unwrap_err();
        assert_eq!(err.code, "run_unresolved");
        assert_eq!(req["request_id"], err.request_id.unwrap().as_str());
        view(&bridge, &fixture, &mut next, 1).await;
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
