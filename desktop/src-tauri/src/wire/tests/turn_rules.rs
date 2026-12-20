use super::*;

fn result(value: Value) -> BridgeResult<Reply> {
    let Frame::Result(_, reply) = parse(&json!({"kind":"result","request_id":"r","value":value}))?
    else {
        panic!("expected result")
    };
    Ok(*reply)
}

fn record() -> Value {
    json!({"task_id":TREE,"start_seq":"9007199254740993","state":"applied","rules":{
        "sources":[
            {"level":"global/model","file":"agents/rule-code/AGENTS.md","merged_runes":0,"kept_runes":0},
            {"level":"turn","file":"system_prompt","merged_runes":3,"kept_runes":3}
        ],
        "overrides":[{"name":"review","from":"global/model","to":"turn","cleared":true}],
        "bytes":180,"truncated":false,"sha256":"a".repeat(64),
        "delivery":{"method":"driver_input","state":"prepared"}
    }})
}

#[test]
fn turn_rules_only_accepts_one_start_after_the_decimal_cursor() {
    let command = |seq: &str| {
        Command::TurnRules(
            serde_json::from_value(json!({
                "tree_id":TREE,"run_id":INSTANCE,"after_seq":seq
            }))
            .unwrap(),
        )
    };
    let page = result(json!([record()])).unwrap();
    assert_eq!(command("0").method(), "turn_rules");
    assert!(command("0").accepts(&page));
    assert!(command("9007199254740992").accepts(&page));
    assert!(!command("9007199254740993").accepts(&page));
    assert!(!command("9007199254740994").accepts(&page));
    assert!(command("0").accepts(&result(json!([])).unwrap()));
    assert!(!command("0").accepts(&Reply::Empty));
    assert!(
        !Command::RootView(RootViewParams {
            tree_id: TREE.parse().unwrap(),
            workspace: "work".into()
        })
        .accepts(&page)
    );
    let Reply::TurnRules(page) = page else {
        panic!()
    };
    assert_eq!(json!(page), json!([record()]));
    let mut other = record();
    other["task_id"] = json!(INSTANCE);
    assert!(!command("0").accepts(&result(json!([other])).unwrap()));
    assert!(command("1").accepts(&result(json!([other])).unwrap()));
    assert!(result(json!([record(), record()])).is_err());
    for seq in [
        json!(1),
        json!("01"),
        json!("-1"),
        json!("9223372036854775808"),
    ] {
        assert!(
            serde_json::from_value::<TurnRulesParams>(json!({
                "tree_id":TREE,"run_id":INSTANCE,"after_seq":seq
            }))
            .is_err()
        );
    }
}

#[test]
fn turn_rules_distinguishes_missing_empty_prepared_and_applied() {
    let bare = json!({"task_id":TREE,"start_seq":"7","state":"unrecorded"});
    assert!(result(json!([bare])).is_ok());
    let mut empty = record();
    empty["state"] = json!("empty");
    empty["rules"] = json!({"sources":[],"overrides":[],"truncated":false,"bytes":0,
        "sha256":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
        "delivery":{"method":"native_system_prompt","state":"empty"}});
    assert!(result(json!([empty])).is_ok());
    let mut prepared = record();
    prepared["state"] = json!("prepared");
    assert!(result(json!([prepared])).is_ok());
    for (path, value) in [
        ("/start_seq", json!(1)),
        ("/start_seq", json!("0")),
        ("/state", json!("unrecorded")),
        ("/state", json!("empty")),
        ("/rules", Value::Null),
        ("/rules/sha256", json!("private")),
        ("/rules/delivery/state", json!("applied")),
        ("/rules/delivery/method", json!("private")),
        ("/rules/sources/1/file", json!("private")),
        ("/rules/sources/1/kept_runes", json!(4)),
        ("/rules/sources/1/level", json!("global")),
        ("/rules/overrides/0/from", json!("project")),
    ] {
        let mut wrong = record();
        *wrong.pointer_mut(path).unwrap() = value;
        assert!(result(json!([wrong])).is_err(), "{path}");
    }
    for path in [
        "",
        "/rules",
        "/rules/sources/1",
        "/rules/overrides/0",
        "/rules/delivery",
    ] {
        let mut wrong = record();
        wrong.pointer_mut(path).unwrap()["text"] = json!("private");
        let Err(error) = result(json!([wrong])) else {
            panic!()
        };
        assert!(!error.to_string().contains("private"));
    }
    let mut preview = record()["rules"].clone();
    preview.as_object_mut().unwrap().remove("delivery");
    preview.as_object_mut().unwrap().extend(
        json!({"expected_revision":"a".repeat(64),
        "preview_revision":"a".repeat(64),"role":"work","warning":false,
        "empty_rules_required":false,"blocked":false})
        .as_object()
        .unwrap()
        .clone(),
    );
    let draft: ModelRuleDraft = serde_json::from_value(json!({
        "target":{"scope":"global","model":"test/m"},"expected_revision":"a".repeat(64),"text":"abc"
    }))
    .unwrap();
    assert!(!draft.matches(&serde_json::from_value(preview).unwrap()));
}
