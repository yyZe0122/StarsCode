use super::*;

#[tokio::test]
async fn workflow_supplement_uses_one_ticket_and_never_replays_a_lost_write() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &["workflows"]).await;
    let instance = FIRST.parse().unwrap();
    let method = "workflow_supplement";
    let body = json!({"workspace":fixture.workspace(),"tree_id":TREE,"expected_state_seq":"8","input":"private"});
    let params = || serde_json::from_value(body.clone()).unwrap();

    let wrong = bridge
        .reserve_workflow_control("workflow_decide", &instance)
        .unwrap();
    assert_eq!(
        bridge
            .workflow_supplement(wrong, params())
            .await
            .unwrap_err()
            .code,
        "write_not_submitted"
    );
    for code in ["", "workflow_decision_conflict", "bad_shape", "lost"] {
        let ticket = bridge.reserve_workflow_control(method, &instance).unwrap();
        let peer = async {
            let request = read_json(&mut server).await;
            assert_eq!(request["request_id"], json!(ticket));
            assert_eq!(request["method"], method);
            assert_eq!(request["params"], body);
            let id = &request["request_id"];
            match code {
                "" => send(&mut server, result(id, json!({}))).await,
                "bad_shape" => {
                    send(
                        &mut server,
                        result(id, json!({"tree_id":TREE,"run_id":RUN})),
                    )
                    .await
                }
                "lost" => server.disconnect().unwrap(),
                _ => {
                    send(
                        &mut server,
                        json!({"kind":"error","request_id":id,"code":code}),
                    )
                    .await
                }
            }
        };
        let (response, ()) = tokio::join!(
            within(bridge.workflow_supplement(ticket.clone(), params())),
            peer
        );
        if code.is_empty() {
            response.unwrap();
            assert_eq!(
                bridge
                    .workflow_supplement(ticket, params())
                    .await
                    .unwrap_err()
                    .code,
                "write_not_submitted"
            );
        } else {
            let error = response.unwrap_err();
            assert_eq!(error.request_id, Some(ticket));
            assert_eq!(
                error.code,
                if code == "workflow_decision_conflict" {
                    code
                } else {
                    "run_unresolved"
                }
            );
            assert!(error.detail.is_none());
        }
    }
}

#[tokio::test]
async fn workflow_supplement_requires_workflows() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    connected(&bridge, &mut server, &[]).await;
    let error = bridge
        .reserve_workflow_control("workflow_supplement", &FIRST.parse().unwrap())
        .unwrap_err();
    assert_eq!(error.code, "unsupported_command");
}
