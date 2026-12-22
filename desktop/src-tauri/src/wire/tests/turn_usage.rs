use super::*;

fn params() -> Value {
    json!({"workspace":"work","tree_id":TREE,"run_id":INSTANCE,"head_seq":"9007199254740993"})
}

fn result() -> Value {
    let selection =
        json!({"driver":"acp","provider_id":"local","model_ref":"local/@default","role":"开发"});
    let usage = json!({"calls":"1","usage_reported_calls":"0","cache_sample_calls":"0",
        "cache_sample_read_tokens":"0","cache_sample_denominator_tokens":"0","unsplit_prompt_calls":"0",
        "uncached_input_tokens":null,"uncached_input_tokens_calls":"0","cache_read_tokens":null,"cache_read_tokens_calls":"0",
        "cache_write_tokens":null,"cache_write_tokens_calls":"0","output_tokens":null,"output_tokens_calls":"0",
        "reasoning_tokens":null,"reasoning_tokens_calls":"0","total_tokens":null,"total_tokens_calls":"0"});
    json!({"kind":"result","request_id":"read","value":{"turn_usage":{
        "tree_id":TREE,"run_id":INSTANCE,"head_seq":"9007199254740993","start_seq":"2","state":"completed",
        "selection":selection, "summary":usage,"rows":[{"task_id":TREE,"admission_seq":"2","start_seq":"2",
        "scope":"official","selection":selection,"call":{"provider_id":"local","model_ref":"local/@default",
        "model_id":"opencode/big-pickle","purpose":"chat"},"first_call_seq":"4","summary":usage}],"offset":"0"
    }}})
}

#[test]
fn turn_usage_checks_capabilities_identity_cursor_and_method() {
    let mut ack = Negotiated {
        handoff_continuity: false,
        tool_call_sequences: false,
        major: MAJOR,
        minor: MINOR,
        mode: Mode::Ephemeral,
        instance_id: INSTANCE.parse().unwrap(),
        capabilities: vec![],
    };
    let request = |p: Value| json!({"kind":"request","method":"turn_usage","instance_id":INSTANCE,"request_id":"read","params":p});
    let command = |p: Value| Command::TurnUsage(serde_json::from_value(p).unwrap());
    let cmd = command(params());
    assert_eq!(cmd.method(), "turn_usage");
    assert!(matches!(parse(&request(params())), Ok(Frame::Request)));
    let frame = parse(&result()).unwrap();
    for grant in [Capability::Core, Capability::Profiles] {
        ack.capabilities = vec![grant];
        assert_eq!(
            cmd.require_capabilities(&ack).unwrap_err().code,
            "unsupported_command"
        );
        assert!(frame.check_session_status(&ack).is_err());
    }
    ack.capabilities.push(Capability::Core);
    cmd.require_capabilities(&ack).unwrap();
    frame.check_session_status(&ack).unwrap();
    let Frame::Result(_, reply) = frame else {
        panic!()
    };
    assert!(cmd.accepts(&reply));
    assert!(!cmd.accepts(&Reply::TurnRules(vec![])));
    let Reply::TurnUsage(page) = &*reply else {
        panic!()
    };
    assert_eq!(json!(page), result()["value"]["turn_usage"]);
    for (key, value) in [
        ("tree_id", INSTANCE),
        ("run_id", TREE),
        ("head_seq", "9007199254740992"),
        ("offset", "1"),
    ] {
        let mut p = params();
        p[key] = json!(value);
        assert!(!command(p).accepts(&reply));
    }
    for (key, value) in [
        ("workspace", json!("")),
        ("offset", json!(null)),
        ("offset", json!("01")),
        ("head_seq", json!("0")),
        ("head_seq", json!("9223372036854775808")),
        ("head_seq", json!(1)),
        ("text", json!("private")),
    ] {
        let mut p = params();
        p[key] = value;
        assert!(parse(&request(p)).is_err(), "{key}");
    }
}

#[test]
fn turn_usage_rejects_invalid_shape_private_fields_and_repeated_keys() {
    let mut followup = result();
    let row = &mut followup["value"]["turn_usage"]["rows"][0];
    row["scope"] = json!("auxiliary");
    row["call"]["purpose"] = json!("workflow");
    row.as_object_mut().unwrap().remove("selection");
    assert!(parse(&followup).is_ok());
    for (pointer, value) in [
        ("/summary/total_tokens", json!("0")),
        ("/summary/calls", json!(1)),
        ("/rows/0/summary/usage_reported_calls", json!("2")),
        ("/selection/provider_id", json!("another")),
        ("/rows/0/scope", json!("auxiliary")),
        ("/rows/0/call/purpose", json!("routing")),
        ("/rows/0/first_call_seq", json!("9007199254740994")),
        ("/rows/0/start_seq", json!("1")),
        ("/rows/0/task_id", json!(INSTANCE)),
        ("/rows", json!([])),
    ] {
        let mut bad = result();
        *bad["value"]["turn_usage"].pointer_mut(pointer).unwrap() = value;
        assert!(parse(&bad).is_err(), "{pointer}");
    }
    for path in [
        "",
        "/selection",
        "/summary",
        "/rows/0",
        "/rows/0/call",
        "/rows/0/selection",
    ] {
        let mut bad = result();
        bad["value"]["turn_usage"].pointer_mut(path).unwrap()["backend_ref"] = json!("private");
        let Err(error) = parse(&bad) else {
            panic!("{path}")
        };
        assert!(!error.to_string().contains("private"));
    }
    let mut bad = result();
    bad["value"]["turn_usage"]["summary"]
        .as_object_mut()
        .unwrap()
        .remove("total_tokens");
    assert!(parse(&bad).is_err());
    let duplicate =
        result()
            .to_string()
            .replacen(r#""calls":"1""#, r#""calls":"1","calls":"1""#, 1);
    assert!(decode(duplicate.as_bytes()).is_err());
    let mut next = result();
    next["value"]["turn_usage"]["next_offset"] = json!("2");
    assert!(parse(&next).is_err());
    next["value"]["turn_usage"]["next_offset"] = json!("1");
    assert!(parse(&next).is_ok());
    next["value"]["turn_usage"]["offset"] = json!("9223372036854775807");
    assert!(parse(&next).is_err());

    let mut measured = result();
    let page = &mut measured["value"]["turn_usage"];
    for summary in ["/summary", "/rows/0/summary"] {
        let usage = page.pointer_mut(summary).unwrap();
        usage["usage_reported_calls"] = json!("1");
        usage["cache_write_tokens"] = json!("0");
        usage["cache_write_tokens_calls"] = json!("1");
        usage["unsplit_prompt_calls"] = json!("1");
    }
    let Frame::Result(_, reply) = parse(&measured).unwrap() else {
        panic!()
    };
    let Reply::TurnUsage(decoded) = *reply else {
        panic!()
    };
    assert_eq!(decoded.summary.cache_write_tokens, Some(Sequence::ZERO));
    assert_eq!(decoded.summary.cache_read_tokens, None);
    assert_eq!(json!(decoded), measured["value"]["turn_usage"]);
}

#[test]
fn turn_usage_list_model_requires_opt_in() {
    for workflow in [true, false] {
        let command = |include: bool| {
            if workflow {
                Command::ListWorkflowSessions(
                    serde_json::from_value(json!({"view":"active","include_model":include}))
                        .unwrap(),
                )
            } else {
                Command::ListSessions(
                    serde_json::from_value(json!({"workspace":"work","include_model":include}))
                        .unwrap(),
                )
            }
        };
        let row = json!({"tree_id":TREE,"head_seq":"5","title":"Title","updated_at":"2026-01-02T03:04:05Z"});
        let mut value = if workflow {
            let mut row = row;
            row.as_object_mut().unwrap().extend(
                json!({"workspace":"work","workspace_key":"a".repeat(64),
                "workflow_name":"Draft","status":"running"})
                .as_object()
                .unwrap()
                .clone(),
            );
            json!({"partial":false,"workflow_sessions":[row]})
        } else {
            json!({"partial":false,"truncated":false,"sessions":[row]})
        };
        let key = if workflow {
            "workflow_sessions"
        } else {
            "sessions"
        };
        let read =
            |value: &Value| parse(&json!({"kind":"result","request_id":"list","value":value}));
        let Frame::Result(_, empty) = read(&value).unwrap() else {
            panic!()
        };
        assert!(command(false).accepts(&empty) && command(true).accepts(&empty));
        value[key][0]["model_ref"] = json!("team/vendor/model");
        let Frame::Result(_, reply) = read(&value).unwrap() else {
            panic!()
        };
        assert!(command(true).accepts(&reply));
        assert!(!command(false).accepts(&reply));
        for invalid in [json!("model"), json!("team/"), json!(null)] {
            value[key][0]["model_ref"] = invalid;
            assert!(read(&value).is_err());
        }
    }
}
