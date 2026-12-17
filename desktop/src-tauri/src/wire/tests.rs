use super::*;

mod reports;
mod shared;
use serde_json::{Value, json};
use tokio::io::duplex;

const INSTANCE: &str = "0123456789abcdef0123456789abcdef";
const TREE: &str = "11111111111111111111111111111111";

fn parse(value: &Value) -> BridgeResult<Frame> {
    let bytes = encode(value)?;
    decode(&bytes[4..])
}

fn event(payload: Value) -> Value {
    json!({
        "kind": "event", "subscription_id": "sub-1", "tree_id": TREE,
        "event": {"seq": "9007199254740993", "at": "2026-01-02T03:04:05.123456789Z",
            "type": "delta", "payload": payload},
    })
}

#[test]
fn prompt_language_is_a_strict_optional_request_field() {
    fn check<T: serde::de::DeserializeOwned + serde::Serialize>(mut params: Value) {
        let round_trip = |v: &Value| {
            let decoded = serde_json::from_str::<T>(&v.to_string()).unwrap();
            assert_eq!(&serde_json::to_value(decoded).unwrap(), v);
        };
        round_trip(&params);
        let nested = params.get("draft").is_some();
        if nested {
            let mut misplaced = params.clone();
            misplaced["prompt_language"] = json!("zh");
            assert!(serde_json::from_value::<T>(misplaced).is_err());
        }
        for lang in ["en", "zh"] {
            let target = if nested { &mut params["draft"] } else { &mut params };
            target["prompt_language"] = json!(lang);
            round_trip(&params);
        }
        for bad in [
            "null", r#""""#, r#""system""#, r#""zh-CN""#, r#""EN""#, "false",
            r#"{"zh":null}"#, r#""zh","prompt_\u006canguage":"en""#,
        ] {
            let raw = params.to_string().replace(r#""prompt_language":"zh""#, &format!(r#""prompt_language":{bad}"#));
            assert!(serde_json::from_str::<T>(&raw).is_err(), "accepted {bad}");
        }
    }
    let profile = json!({"scope":"global","profile_id":"star","revision":"a".repeat(64)});
    let workflow = json!({"scope":"global","workflow_id":"demo","revision":"b".repeat(64)});
    let rule = json!({"target":{"scope":"global","model":"p/chat"},"expected_revision":"c".repeat(64),"text":"原文"});
    check::<StartTurnParams>(json!({"workspace":"work","input":"原文"}));
    check::<StartTurnParams>(json!({"workspace":"work","input":"原文","profile_ref":profile}));
    check::<PrepareHandoffParams>(json!({"workspace":"work","tree_id":TREE,"driver":"codex","model":"p/chat"}));
    check::<ReadSharedContextParams>(json!({"workspace":"work","tree_id":TREE,"head_seq":"7",
        "target":{"driver":"codex","model":"p/chat","action":"open","mode":"plan"}}));
    check::<ProfilePreflightParams>(json!({"workspace":"work","ref":profile}));
    check::<WorkflowPreflightParams>(json!({"workspace":"work","workflow_ref":workflow}));
    check::<WorkflowStartParams>(json!({"workspace":"work","workflow_ref":workflow,"input":"原文"}));
    check::<WorkflowDecideParams>(json!({"workspace":"work","tree_id":TREE,"pending_id":INSTANCE,
        "expected_state_seq":"7","action":"continue","args":{}}));
    check::<ModelRuleDraft>(rule.clone());
    check::<ModelRuleSaveParams>(json!({"draft":rule,"preview_revision":"d".repeat(64)}));
}

#[test]
fn turn_effort_requires_a_grant_and_exact_supported_levels() {
    let mut ack = Negotiated {
        major: 1,
        minor: 7,
        instance_id: INSTANCE.parse().unwrap(),
        capabilities: vec![Capability::ConfigManage, Capability::TurnSelection],
    };
    let start = Command::StartTurn(serde_json::from_value(json!({
        "workspace":"work","input":"hello","effort":"high"
    })).unwrap());
    let patch = |levels: Value| {
        let data = json!({"expected_revision":"rev","ops":[{
            "op":"put_provider","provider_id":"work",
            "fields":{"driver":"claude","supported_efforts":{"vendor/m":levels}}
        }]});
        Command::ConfigApply(serde_json::from_str(&data.to_string()).unwrap())
    };
    let save = patch(json!(["low", "high"]));
    for command in [&start, &save] {
        assert_eq!(command.require_capabilities(&ack).unwrap_err().code, "unsupported_command");
    }
    ack.capabilities.push(Capability::TurnEffort);
    for command in [&start, &save] {
        command.require_capabilities(&ack).unwrap();
        command.validate(Some(&ack)).unwrap();
    }
    for invalid in [json!(["low","low"]), json!(["minimal"]), json!([""])] {
        assert!(patch(invalid).validate(Some(&ack)).is_err());
    }
    let config = json!({"state":"editable","main":"work/vendor/m","saved_revision":"r",
        "runtime_revision":null,"restart_required":false,"active_file":"agent.json",
        "provider":{"id":"work","driver":"codex","executable":"codex","model_ids":["vendor/m"],
            "supported_efforts":{"vendor/m":["minimal","high"]}}});
    let Frame::Result(_, reply) = parse(&json!({"kind":"result","request_id":"get","value":{"config":config}})).unwrap()
    else { panic!("expected config") };
    assert!(reply.contains_turn_effort());
    let Reply::ConfigGet(view) = *reply else { panic!("expected config_get") };
    assert_eq!(serde_json::to_value(view).unwrap(), config);
}

#[test]
fn turn_accepts_one_to_sixty_four_distinct_attachments() {
    let validate = |attachments: &[Value]| {
        let params = json!({
            "workspace":std::env::temp_dir(), "input":"describe", "attachments":attachments
        });
        Command::StartTurn(serde_json::from_value(params).unwrap()).validate(None)
    };
    let mut items: Vec<_> = (1..=65)
        .map(|i| json!({"media_id":format!("{i:032x}")}))
        .collect();
    for count in [1, 2, 64] {
        validate(&items[..count]).unwrap();
    }
    assert!(validate(&[]).is_err());
    assert!(validate(&items).is_err());
    items[1] = items[0].clone();
    assert!(validate(&items[..2]).is_err());
}

#[test]
fn media_output_is_not_a_turn_parameter() {
    for (name, value) in [
        ("output_modality", json!("image")),
        ("media_output", json!(true)),
    ] {
        let mut params = json!({"workspace":"work", "input":"hello"});
        params[name] = value;
        assert!(serde_json::from_str::<StartTurnParams>(&params.to_string()).is_err());
    }
}

#[test]
fn media_output_binding_round_trips_through_settings_and_catalog() {
    let target = "art/nested/draw";
    let bindings = json!({"image":target,"web":"chat/web"});
    let config = json!({"state":"editable","main":"chat/main","models":bindings,
        "saved_revision":"r","runtime_revision":null,"restart_required":false,"active_file":"agent.json"});
    let Frame::Result(_, reply) =
        parse(&json!({"kind":"result","request_id":"get","value":{"config":config}})).unwrap()
    else {
        panic!("expected config_get");
    };
    let Reply::ConfigGet(view) = *reply else {
        panic!("expected configuration view")
    };
    assert_eq!(serde_json::to_value(view).unwrap(), config);
    let catalog = json!({"view":"running","basis":"prospective","main":"chat/main","models":bindings,"items":[]});
    let Frame::Result(_, reply) =
        parse(&json!({"kind":"result","request_id":"catalog","value":{"catalog":catalog}}))
            .unwrap()
    else {
        panic!("expected config_catalog");
    };
    let Reply::ConfigCatalog(page) = *reply else {
        panic!("expected catalog page")
    };
    assert_eq!(serde_json::to_value(page).unwrap(), catalog);
    for reference in [target, "", "malformed"] {
        let raw = json!({"expected_revision":"r","ops":[{"op":"set_binding","slot":"image","ref":reference}]});
        let apply: ConfigApplyParams = serde_json::from_str(&raw.to_string()).unwrap();
        assert_eq!(apply.validate().is_ok(), reference != "malformed");
        assert_eq!(serde_json::to_value(apply).unwrap(), raw);
    }
}

#[tokio::test]
async fn fragmented_header_and_coalesced_frames_keep_unicode_and_integer_precision() {
    let (mut rx, mut tx) = duplex(4096);
    let data = encode(&event(
        json!({"text": "中文 😀", "value": 9007199254740993_u64}),
    ))
    .unwrap();
    let reply = encode(&json!({"kind":"result","request_id":"a:1","value":{}})).unwrap();
    let sender = async {
        for part in data[..7].chunks(1) {
            tx.write_all(part).await.unwrap();
            tokio::task::yield_now().await;
        }
        tx.write_all(&[data[7..].to_vec(), reply].concat())
            .await
            .unwrap();
    };
    let reader = async {
        let Frame::Event(id, _, event) = read_ready(&mut rx).await.unwrap() else {
            panic!("event")
        };
        assert_eq!(id.as_str(), "sub-1");
        assert_eq!(event.seq.get(), 9007199254740993);
        assert_eq!(
            serde_json::to_string(&event.seq).unwrap(),
            "\"9007199254740993\""
        );
        assert!(event.payload.get().contains("中文 😀"));
        assert!(event.payload.get().contains("9007199254740993"));
        assert!(
            matches!(read_ready(&mut rx).await.unwrap(), Frame::Result(id, _) if id.as_str() == "a:1")
        );
    };
    tokio::join!(sender, reader);
}

#[test]
fn payload_and_complete_history_frame_limits_are_distinct() {
    let mut value = event(json!(""));
    let fixed = encode(&value).unwrap().len() - 4;
    value["event"]["payload"] = json!("x".repeat(MAX_PAYLOAD - fixed));
    let valid = encode(&value).unwrap();
    assert_eq!(valid.len(), MAX_PAYLOAD + 4);
    assert!(matches!(decode(&valid[4..]), Ok(Frame::Event(..))));
    value["event"]["payload"] = json!("x".repeat(MAX_PAYLOAD - fixed + 1));
    assert!(encode(&value).is_err());

    let mut history = json!({"kind":"result","request_id":"history","value":{"root_history":{
        "tree_id":TREE,"head_seq":"1","has_more":false,"next_before_seq":"1","next_after_seq":"1",
        "records":[{"seq":"1","at":"2026-01-02T03:04:05Z","run_id":INSTANCE,"type":"delta","text":""}]
    }}});
    let fixed = encode(&history).unwrap().len();
    history["value"]["root_history"]["records"][0]["text"] = json!("x".repeat(MAX_PAYLOAD - fixed));
    let valid = encode(&history).unwrap();
    assert_eq!(valid.len(), MAX_PAYLOAD);
    assert!(matches!(decode(&valid[4..]), Ok(Frame::Result(..))));
    history["value"]["root_history"]["records"][0]["text"] =
        json!("x".repeat(MAX_PAYLOAD - fixed + 1));
    let oversized = encode(&history).unwrap();
    assert_eq!(oversized.len(), MAX_PAYLOAD + 1);
    assert!(decode(&oversized[4..]).is_err());
}

#[tokio::test]
async fn zero_oversized_invalid_utf8_and_partial_length_or_body_fail() {
    for bytes in [
        0_u32.to_be_bytes().to_vec(),
        ((MAX_PAYLOAD + 1) as u32).to_be_bytes().to_vec(),
        vec![0, 0],
        vec![0, 0, 0, 5, b'{', b'}'],
        vec![0, 0, 0, 1, 0xff],
    ] {
        let (mut rx, mut tx) = duplex(16);
        tx.write_all(&bytes).await.unwrap();
        drop(tx);
        assert!(read_ready(&mut rx).await.is_err());
    }
}

#[test]
fn model_fallback_history_accepts_only_the_two_scopes_and_no_tool_or_body() {
    for method in ["root_history", "task_history"] {
        let mut page = json!({
            "tree_id":TREE, "head_seq":"2", "has_more":false, "next_before_seq":"1", "next_after_seq":"2",
            "records":[{"seq":"2","at":"2026-01-02T03:04:05Z","run_id":INSTANCE,"type":"model_fallback"}]
        });
        if method == "task_history" {
            page["task_id"] = json!(INSTANCE);
            page["records"][0]["admission_seq"] = json!("1");
        }
        let mut frame = json!({"kind":"result","request_id":"history","value":{(method):page}});
        assert!(parse(&frame).is_err());
        for scope in ["session", "local"] {
            frame["value"][method]["records"][0]["text"] = json!(scope);
            let Frame::Result(_, reply) = parse(&frame).unwrap() else {
                panic!("history result")
            };
            assert!(reply.contains_model_fallback());
        }
        for (key, value) in [
            ("text", "local <private>"),
            ("text", ""),
            ("tool", "ask_user"),
            ("state", "completed"),
            ("message", "<private>"),
        ] {
            let mut malformed = frame.clone();
            malformed["value"][method]["records"][0][key] = json!(value);
            let error = parse(&malformed).err().unwrap();
            assert_eq!(error.code, "protocol_error");
            assert!(!error.to_string().contains("<private>"));
        }
        frame["value"][method]["records"][0]["type"] = json!("delta");
        let Frame::Result(_, reply) = parse(&frame).unwrap() else {
            panic!("ordinary output")
        };
        assert!(!reply.contains_model_fallback());
    }
}

#[test]
fn context_usage_preserves_zero_and_separates_clear_from_measurements() {
    let mut frame = event(json!({
        "run_id":INSTANCE, "binding_seq":"1", "event":{"type":"context_usage"}
    }));
    frame["event"]["type"] = json!("driver.event");
    let reading = json!({"used_tokens":"0","window_tokens":"8192","estimated":false});
    for usage in [reading.clone(), json!({"cleared":true})] {
        frame["event"]["payload"]["event"]["context_usage"] = usage.clone();
        let Frame::Event(_, _, decoded) = parse(&frame).unwrap() else {
            panic!("expected context event")
        };
        let payload: Value = serde_json::from_str(decoded.payload.get()).unwrap();
        assert_eq!(payload["event"]["context_usage"], usage);
    }
    for (key, value) in [
        ("cleared", json!(true)),
        ("cleared", json!(false)),
        ("window_tokens", json!("0")),
        ("used_tokens", json!(0)),
        ("estimated", json!(true)),
    ] {
        let mut bad = reading.clone();
        bad[key] = value;
        frame["event"]["payload"]["event"]["context_usage"] = bad;
        assert!(parse(&frame).is_err(), "{frame}");
    }
    frame["event"]["payload"]["event"]["context_usage"] = json!({"cleared":false});
    assert!(parse(&frame).is_err());
}

#[test]
fn fixed_fields_and_decimals_are_strict_even_when_nested() {
    for malformed in [
        r#"[]"#,
        r#"{"Kind":"hello","major":1,"minor":7,"capabilities":[]}"#,
        r#"{"kind":"hello","kind":"hello","major":1,"minor":7,"capabilities":[]}"#,
        r#"{"kind":"hello","Major":1,"minor":7,"capabilities":[]}"#,
        r#"{"kind":"hello","major":1,"minor":7,"capabilities":null}"#,
        r#"{"kind":"hello","major":1,"minor":7,"capabilities":["tree","tree"]}"#,
        r#"{"kind":"result","request_id":"x","value":{"roots":[],"roots":[],"truncated":false,"partial":false}}"#,
        r#"{"kind":"result","request_id":"x","value":{"roots":[["11111111111111111111111111111111","2026-01-02T03:04:05Z"]],"truncated":false,"partial":false}}"#,
        r#"{"kind":"result","request_id":"x","value":{"roots":[],"truncated":false,"partial":false,"other":0}}"#,
        r#"{"kind":"error","request_id":"x","code":"command_failed","detail":null}"#,
        r#"{"kind":"error","request_id":"x","code":"version_mismatch","supported_major":2}"#,
    ] {
        assert!(decode(malformed.as_bytes()).is_err(), "{malformed}");
    }
    let mut frame = event(json!([{"text": "原值"}]));
    for bad_seq in [
        json!("01"),
        json!("+1"),
        json!("-1"),
        json!(1),
        json!("9223372036854775808"),
    ] {
        frame["event"]["seq"] = bad_seq;
        assert!(parse(&frame).is_err());
    }
    frame["event"]["seq"] = json!("9223372036854775807");
    assert!(parse(&frame).is_ok());
    let raw = serde_json::to_string(&frame).unwrap().replace(
        r#"{"text":"原值"}"#,
        r#"{"text":"原值","\u0074ext":"second"}"#,
    );
    assert!(decode(raw.as_bytes()).is_err());
    frame["event"]["payload"] = Value::Null;
    assert!(
        matches!(parse(&frame), Ok(Frame::Event(_, _, event)) if event.payload.get() == "null")
    );
    frame["event"].as_object_mut().unwrap().remove("payload");
    assert!(parse(&frame).is_err());
}

#[tokio::test(start_paused = true)]
async fn frame_deadlines_start_at_first_byte_and_bound_write_and_handshake() {
    let (mut rx, mut tx) = duplex(4096);
    let reader = tokio::spawn(async move { read_ready(&mut rx).await });
    tokio::time::advance(Duration::from_secs(6)).await;
    assert!(!reader.is_finished());
    tx.write_all(&[0]).await.unwrap();
    tokio::task::yield_now().await;
    tokio::time::advance(FRAME_TIMEOUT).await;
    assert_eq!(
        reader.await.unwrap().err().unwrap().detail.as_deref(),
        Some("IPC frame read timed out")
    );

    let (mut rx, _tx) = duplex(1);
    let error = write_ready(&mut rx, &[1, 2]).await.unwrap_err();
    assert_eq!(error.detail.as_deref(), Some("IPC frame write timed out"));

    let (a, _b) = duplex(1);
    let mut stream: Stream = Box::new(a);
    let error = negotiate(&mut stream).await.unwrap_err();
    assert_eq!(error.detail.as_deref(), Some("IPC handshake timed out"));
}

#[test]
fn negotiated_capabilities_are_bounded_by_the_original_offer() {
    for (major, minor, caps, expected) in [
        (2, 7, vec!["tree", "root_view"], "version_mismatch"),
        (1, 6, vec!["tree", "root_view"], "unsupported_command"),
        (1, 7, vec!["root_view"], "unsupported_command"),
        (
            1,
            7,
            vec!["tree", "root_view", "session_agent_status"],
            "protocol_error",
        ),
        (
            1,
            7,
            vec!["tree", "root_view", "turn_rules"],
            "protocol_error",
        ),
        (1, 8, vec!["tree", "root_view"], "protocol_error"),
    ] {
        let Frame::HelloAck(ack) = parse(&json!({"kind":"hello_ack","major":major,"minor":minor,
            "capabilities":caps,"instance_id":INSTANCE}))
        .unwrap() else {
            panic!("hello_ack")
        };
        assert_eq!(verify_ack(ack).unwrap_err().code, expected);
    }
    let hello = hello().unwrap();
    let frame: Value = serde_json::from_slice(&hello[4..]).unwrap();
    assert_eq!(
        frame["capabilities"],
        json!([
            "agent_profiles_manage",
            "agent_profiles_read",
            "agent_profiles_use",
            "config_catalog",
            "config_manage",
            "human_interactions",
            "latest_root",
            "list_roots",
            "list_workflow_runs",
            "media_attachments",
            "media_export",
            "media_image_chunked",
            "media_output",
            "media_read",
            "media_video_input",
            "model_metadata_refresh",
            "model_rules",
            "official_cli_check",
            "official_account_read",
            "official_quota_read",
            "official_cli_update_preview",
            "official_cli_update_apply",
            "acp_local_command",
            "acp_inspect",
            "official_local_auth",
            "official_models_discover",
            "model_fallback_notice",
            "official_setup_check",
            "preset_models_discover",
            "profile_model_candidates",
            "profile_usage",
            "model_usage",
            "provider_models_discover",
            "provider_probe",
            "root_history",
            "root_view",
            "session_agent_status",
            "session_manage",
            "shared_context",
            "task_cancel",
            "task_history",
            "tree",
            "turn_effort",
            "turn_handoff",
            "turn_selection",
            "turn_steering",
            "workflow_model_selection",
            "workflows_control",
            "workflows_manage",
            "workflows_read",
            "workflows_run",
            "workflows_use",
            "workflows_view",
            "workspace_diff",
            "workspace_git_summary",
            "workspace_index"
        ])
    );
}
