use super::*;

#[test]
fn request_is_exact_and_private() {
    let p = json!({"workspace":std::env::temp_dir(), "tree_id":TREE, "expected_state_seq":"9007199254740993", "input":"private"});
    let params: WorkflowSupplementParams = serde_json::from_value(p.clone()).unwrap();
    let command = Command::WorkflowSupplement(params);
    assert!(command.is_workflow_control());
    assert!(command.accepts(&Reply::Empty));
    assert!(!format!("{command:?}").contains("private"));
    let frame = |p: &Value| json!({"kind":"request","request_id":"write","instance_id":INSTANCE,"method":"workflow_supplement","params":p});
    assert!(parse(&frame(&p)).is_ok());
    let raw = frame(&p).to_string();
    assert!(
        decode(
            raw.replace(r#""input":"private""#, r#""input":"a","inp\u0075t":"b""#)
                .as_bytes()
        )
        .is_err()
    );
    for (key, value) in [
        ("input", json!("\t")),
        ("input", json!("a\0b")),
        ("input", json!(null)),
        ("input", json!("🚀".repeat(32769))),
        ("workspace", json!("relative")),
        ("expected_state_seq", json!("01")),
        ("expected_state_seq", json!("0")),
        ("expected_state_seq", json!(5)),
        ("expected_state_seq", json!("9223372036854775808")),
        ("tree_id", json!("bad")),
        ("prompt_language", json!("zh")),
        ("pending_id", json!(TREE)),
    ] {
        let mut other = p.clone();
        other[key] = value;
        let Err(error) = parse(&frame(&other)) else {
            panic!("accepted invalid {key}");
        };
        assert!(!format!("{error:?}").contains("private"));
    }
    let mut limit = p;
    limit["input"] = json!("🚀".repeat(32768));
    assert!(parse(&frame(&limit)).is_ok());
}

#[test]
fn page_and_delta_validate_seed_attempts() {
    let check = |nodes: &[&Value], valid: bool| {
        let items: Vec<_> = nodes
            .iter()
            .map(|n| json!({"key":format!("node/{}", n["node_id"].as_str().unwrap()),"node":n}))
            .collect();
        for frame in [
            json!({"kind":"result","request_id":"read","value":{"workflow_view":{"tree_id":TREE,
                "head_seq":"9","state_seq":"9","items":items}}}),
            json!({"kind":"workflow_delta","subscription_id":"sub","tree_id":TREE,
                "prev_state_seq":"8","state_seq":"9","changes":items}),
        ] {
            assert_eq!(parse(&frame).is_ok(), valid, "{frame}");
        }
    };
    let mut star = json!({"node_id":"star","task_id":TREE,"status":"running","valid":true,
        "attempt_no":2,"retries":0,"remaining_retries":0,"ready":false,"unmet":false,"cancel_requested":false});
    let input = json!({"node_id":"star","output_port":"seed","input_port":"in","attempt_no":2,
        "modality":"video","type_id":"clip","bytes":5,"sha256":"a".repeat(64)});
    let output = json!({"port_id":"seed","modality":"video","type_id":"clip","bytes":5,"sha256":"a".repeat(64)});
    check(&[&star], true);
    for version in [0, 2] {
        let mut bad = star.clone();
        bad["output_attempt_no"] = json!(version);
        check(&[&bad], false);
    }
    let mut consumer = star.clone();
    consumer["node_id"] = json!("gate");
    consumer["attempt_no"] = json!(0);
    consumer["status"] = json!("approved");
    consumer["inputs"] = json!([input]);
    check(&[&consumer], true);
    check(&[&consumer, &star], false);
    let mut bad = star.clone();
    bad["inputs"] = json!([input]);
    check(&[&bad], false);
    star["outputs"] = json!([output]);
    check(&[&star], false);
    for (current, producer, valid) in [
        (1, 1, true),
        (2, 0, false),
        (2, 3, false),
        (2, 2, true),
        (3, 2, true),
    ] {
        star["attempt_no"] = json!(current);
        star["output_attempt_no"] = json!(producer);
        check(&[&star], valid);
    }
    check(&[&consumer, &star], true);
    for (key, value) in [
        ("output_port", json!("other")),
        ("type_id", json!("other")),
        ("modality", json!("text")),
        ("bytes", json!(6)),
        ("sha256", json!("b".repeat(64))),
    ] {
        let mut bad = consumer.clone();
        bad["inputs"][0][key] = value;
        check(&[&bad, &star], false);
    }
    consumer["inputs"][0]["attempt_no"] = json!(1);
    check(&[&consumer, &star], false);
    star["inputs"] = json!([input]);
    check(&[&star], false);
    let mut planet = star;
    planet["node_id"] = json!("planet");
    planet["task_id"] = json!(INSTANCE);
    planet["status"] = json!("completed");
    check(&[&planet], false);
    planet["output_attempt_no"] = json!(3);
    check(&[&planet], true);
    planet["outputs"][0]["bytes"] = json!(4);
    check(&[&planet], false);
}

#[test]
fn page_and_delta_validate_requirement_metadata() {
    let state = json!({"total_attempts":2,"remaining_attempts":3,"can_seed":false,"can_complete":false,
        "complete_requested":false,"completed":false,"terminated":false,"can_supplement":true,
        "pending_requirements":1,"requirements_seq":"9007199254740993"});
    let frames = |s: &Value| {
        let items = json!([{"key":"state","state":s}]);
        [
            json!({"kind":"result","request_id":"read","value":{"workflow_view":{"tree_id":TREE,
            "head_seq":"9007199254740994","state_seq":"9007199254740993","items":items}}}),
            json!({"kind":"workflow_delta","subscription_id":"sub","tree_id":TREE,"prev_state_seq":"4",
            "state_seq":"9007199254740993","changes":items}),
        ]
    };
    for frame in frames(&state) {
        parse(&frame).unwrap();
    }
    let mut closing = json!({"total_attempts":3,"followup_attempts":1,"remaining_attempts":2,"can_seed":false,"can_complete":false,
        "complete_requested":true,"completed":false,"terminated":false,"strict_acceptance":true,
        "acceptance":{"verified":1,"unverified":1,"failed":0,"accepted_gaps":true}});
    for frame in frames(&closing) {
        parse(&frame).unwrap();
    }
    for count in [0, 3] {
        let mut bad = closing.clone();
        bad["followup_attempts"] = json!(count);
        for frame in frames(&bad) {
            assert!(parse(&frame).is_err());
        }
    }
    for (key, value) in [
        ("verified", json!(-1)),
        ("failed", json!(1)),
        ("unverified", json!(0)),
        ("basis", json!("private")),
    ] {
        let mut bad = closing.clone();
        bad["acceptance"][key] = value;
        for frame in frames(&bad) {
            assert!(parse(&frame).is_err());
        }
    }
    closing["complete_requested"] = json!(false);
    for frame in frames(&closing) {
        assert!(parse(&frame).is_err());
    }
    for (key, value) in [
        ("can_supplement", json!(false)),
        ("can_supplement", json!(null)),
        ("pending_requirements", json!(0)),
        ("pending_requirements", json!(-1)),
        ("pending_requirements", json!("1")),
        ("pending_requirements", json!(1.5)),
        ("requirements_seq", json!("0")),
        ("requirements_seq", json!("01")),
        ("requirements_seq", json!(2)),
        ("requirements_seq", json!("9007199254740994")),
        ("input", json!("private")),
        ("complete_requested", json!(true)),
        ("can_complete", json!(true)),
        ("completed", json!(true)),
        ("terminated", json!(true)),
    ] {
        let mut other = state.clone();
        other[key] = value;
        for frame in frames(&other) {
            assert!(parse(&frame).is_err(), "accepted invalid {key}");
        }
    }
    let mut stopped = state;
    stopped.as_object_mut().unwrap().remove("can_supplement");
    stopped["terminated"] = json!(true);
    for frame in frames(&stopped) {
        parse(&frame).unwrap();
    }
    stopped.as_object_mut().unwrap().remove("requirements_seq");
    for frame in frames(&stopped) {
        assert!(parse(&frame).is_err());
    }
}
