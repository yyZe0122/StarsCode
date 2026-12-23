use super::*;

mod reports;
mod diagnostics;
mod shared;
mod tool_calls;
mod turn_rules;
mod turn_usage;
mod workflow_supplement;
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
fn command_receipt_matches_the_original_write() {
    let command = |method: &str| {
        Command::GetCommandReceipt(GetCommandReceiptParams {
            origin_instance: INSTANCE.parse().unwrap(),
            request_id: "write".parse().unwrap(),
            method: method.into(),
        })
    };
    let query = command("delete_root");
    assert!(query.validate(None).is_ok());
    assert!(command("get_command_receipt").validate(None).is_err());
    let accepts = |receipt: Value| {
        let frame = json!({"kind":"result","request_id":"lookup","value":{"command_receipt":receipt}});
        let Frame::Result(_, reply) = parse(&frame).unwrap() else { panic!("receipt") };
        query.accepts(&reply)
    };
    let result = json!({"kind":"result","request_id":"write","value":{}}).to_string();
    let failure = json!({"kind":"error","request_id":"write","code":"storage_error"});
    assert!(accepts(json!({"state":"pending"})));
    assert!(accepts(json!({"state":"unknown"})));
    assert!(accepts(json!({"state":"done","reply":result})));
    assert!(accepts(json!({"state":"done","reply":failure.to_string()})));
    assert!(!accepts(json!({"state":"unknown","reply":result})));
    assert!(!accepts(json!({"state":"done","reply":result.replace("write", "other")})));
    assert!(!accepts(json!({"state":"done","reply":result.replace("result", "request")})));
    let mut detailed = failure;
    detailed["detail"] = json!("live only");
    assert!(!accepts(json!({"state":"done","reply":detailed.to_string()})));
}

#[test]
fn grouped_questions_are_strict_and_keep_the_original_text_private() {
    let single = json!({"tree_id":TREE,"task_id":TREE,"id":"7","run_id":INSTANCE,"kind":"question",
        "lineage":[{"task_id":TREE,"admission_seq":"2"}],"question":"prompt","multiple":true,
        "options":[" a,b ",";"],"descriptions":["","explanation"],"answer_separator":", "});
    let frame = |detail: &Value| json!({"kind":"result","request_id":"read","value":{"interaction":detail}});
    assert!(parse(&frame(&single)).is_ok());
    let group = json!({"tree_id":TREE,"task_id":TREE,"id":"7","run_id":INSTANCE,"kind":"question",
        "lineage":[{"task_id":TREE,"admission_seq":"2"}],
        "questions":[{"key":"7.1","question":"prompt","multiple":false,"choice_only":true,"options":[" a,b ",";"]},
            {"key":"7.2","question":"private","multiple":true,"options":[" a,b ",";"],
             "descriptions":["","字".repeat(1000)],"answer_separator":", "}]});
    let Frame::Result(_, result) = parse(&frame(&group)).unwrap() else {
        panic!()
    };
    let Reply::Interaction(detail) = *result else {
        panic!()
    };
    assert_eq!(json!(detail), group);
    assert!(!format!("{detail:?}").contains("private"));
    for patch in [
        json!({"key":"7.1"}),
        json!({"key":"8.2"}),
        json!({"question":" "}),
        json!({"multiple":false}),
        json!({"choice_only":true}),
        json!({"answer_separator":"; "}),
        json!({"options":[null,"foo"]}),
        json!({"descriptions":[null,""]}),
        json!({"descriptions":["only one"]}),
        json!({"descriptions":["", "x".repeat(4097)]}),
        json!({"summary":"private"}),
        json!({"options":["a","z".repeat(513)]}),
    ] {
        let mut invalid = group.clone();
        invalid["questions"][1]
            .as_object_mut()
            .unwrap()
            .extend(patch.as_object().unwrap().clone());
        assert!(parse(&frame(&invalid)).is_err(), "{patch}");
    }
    for patch in [
        json!({"id":"07"}),
        json!({"question":"extra"}),
        json!({"multiple":false}),
        json!({"summary":"private","effects":1}),
        json!({"kind":"approval","effects":1,"summary":"private"}),
        json!({"options":[]}),
        json!({"descriptions":null}),
        json!({"choice_only":false}),
        json!({"questions":[group["questions"][0]]}),
    ] {
        let mut invalid = group.clone();
        invalid
            .as_object_mut()
            .unwrap()
            .extend(patch.as_object().unwrap().clone());
        assert!(parse(&frame(&invalid)).is_err(), "{patch}");
    }
    let raw = frame(&group)
        .to_string()
        .replace("\"key\":\"7.1\"", "\"key\":\"7.1\",\"key\":\"7.1\"");
    assert!(decode(raw.as_bytes()).is_err());
    let mut missing = group.clone();
    missing["questions"][1]
        .as_object_mut()
        .unwrap()
        .remove("answer_separator");
    assert!(parse(&frame(&missing)).is_err());
    for patch in [
        json!({"choice_only":false}),
        json!({"options":[]}),
        json!({"options":["   "]}),
    ] {
        let mut invalid = group.clone();
        invalid["questions"][0]
            .as_object_mut()
            .unwrap()
            .extend(patch.as_object().unwrap().clone());
        assert!(parse(&frame(&invalid)).is_err());
    }
}

#[test]
fn question_payload_budget_excludes_prefix_and_reserves_the_longest_id() {
    let answer = json!({"kind":"request","instance_id":INSTANCE,"request_id":"x","method":"answer_question",
        "params":{"tree_id":TREE,"task_id":TREE,"question_id":"3","answers":[
            {"key":"3.1","answer":"x"},{"key":"3.2","answer":"y"}]}});
    let detail = json!({"kind":"result","request_id":"x","value":{"interaction":{
        "tree_id":TREE,"run_id":INSTANCE,"task_id":TREE,"kind":"question","id":"3",
        "lineage":[{"task_id":TREE,"admission_seq":"1"}],"question":"prompt","multiple":false}}});
    for frame in [answer, detail] {
        let mut raw = serde_json::to_vec(&frame).unwrap();
        raw.resize(MAX_PAYLOAD - 63, b' ');
        assert!(decode(&raw).is_ok());
        raw.push(b' ');
        assert!(decode(&raw).is_err());
    }
}

#[test]
fn question_write_has_one_shape_and_ordered_group_keys() {
    let request = |params: &Value| {
        json!({"kind":"request","instance_id":INSTANCE,"request_id":"a",
        "method":"answer_question","params":params})
    };
    let id = json!({"tree_id":TREE,"task_id":TREE,"question_id":"8"});
    let mut single = id.clone();
    single["answer"] = json!("  ");
    assert!(parse(&request(&single)).is_ok());
    let mut group = id.clone();
    group["answers"] = json!([{"key":"8.1","answer":" a, b; \n "},{"key":"8.2","answer":"字".repeat(2730) + "ab"}]);
    assert!(parse(&request(&group)).is_ok());
    let params: QuestionParams = serde_json::from_value(group.clone()).unwrap();
    assert_eq!(json!(params), group);
    assert!(!format!("{params:?}").contains("a, b"));
    let raw = request(&group).to_string();
    for bad in [
        raw.replace("8.1", "8.2"),
        raw.replace("8.2", "9.2"),
        raw.replace("a, b", "\\ud800"),
        raw.replace("ab\"", "abc\""),
        raw.replace("\"answer\":", "\"answer\":\"\",\"answer\":"),
    ] {
        assert_ne!(bad, raw);
        assert!(decode(bad.as_bytes()).is_err());
    }
    for patch in [
        json!({"answer":""}),
        json!({"answer":null}),
        json!({"answers":[]}),
        json!({"answers":null}),
        json!({"decision":"deny"}),
        json!({"question_id":"08"}),
        json!({"answers":[group["answers"][0]]}),
        json!({"answers":[{"key":"8.1","answer":""}, group["answers"][1]]}),
        json!({"answers":[group["answers"][1],group["answers"][0]]}),
    ] {
        let mut invalid = group.clone();
        invalid
            .as_object_mut()
            .unwrap()
            .extend(patch.as_object().unwrap().clone());
        assert!(parse(&request(&invalid)).is_err());
    }
    assert!(parse(&request(&id)).is_err());
    single["answer"] = json!("x".repeat(8193));
    assert!(parse(&request(&single)).is_err());
}

#[test]
fn permission_tiers_and_sparse_rules_are_strict() {
    let mut ack = Negotiated {
        handoff_continuity: false,
        tool_call_sequences: false,
        major: MAJOR,
        minor: MINOR,
        mode: Mode::Persistent,
        instance_id: INSTANCE.parse().unwrap(),
        capabilities: vec![],
    };
    for tier in ["plan", "work", "full"] {
        let args = json!({"workspace":"w","input":"i","permission_tier":tier});
        let params: StartTurnParams = serde_json::from_str(&args.to_string()).unwrap();
        assert_eq!(serde_json::to_value(&params).unwrap(), args);
        assert!(
            Command::StartTurn(params)
                .require_capabilities(&ack)
                .is_err()
        );
    }
    ack.capabilities.push(Capability::Core);
    for tier in [json!("Full"), json!(""), Value::Null] {
        let args = json!({"workspace":"w","input":"i","permission_tier":tier});
        assert!(serde_json::from_str::<StartTurnParams>(&args.to_string()).is_err());
    }
    let args = r#"{"workspace":"w","input":"i","mode":"plan","permission_tier":"full"}"#;
    let cmd = Command::StartTurn(serde_json::from_str(args).unwrap());
    assert!(cmd.validate(Some(&ack)).is_err());
    let edit = json!({"expected_revision":"r","ops":[{"op":"set_permissions","fields":{"deny":["shell"],"allow":[]}}]});
    let params: ConfigApplyParams = serde_json::from_str(&edit.to_string()).unwrap();
    params.validate().unwrap();
    assert_eq!(serde_json::to_value(params).unwrap(), edit);
    for names in ["shell,read", "read,read", "read(secret)", ""] {
        let v = json!({"sha256":"a".repeat(64),"restricted":true,"denied_tools":names});
        let summary: PermissionRuleSummary = serde_json::from_value(v).unwrap();
        assert!(!summary.valid());
    }
}

#[test]
fn mcp_management_and_probe_require_grants_and_match_the_saved_target() {
    let mut ack = Negotiated {
        handoff_continuity: false,
        tool_call_sequences: false,
        major: MAJOR,
        minor: MINOR,
        mode: Mode::Persistent,
        instance_id: INSTANCE.parse().unwrap(),
        capabilities: vec![Capability::Core],
    };
    let workspace = if cfg!(windows) { r"C:\work" } else { "/work" };
    let revision = "a".repeat(64);
    let get = Command::ConfigGet(serde_json::from_str(r#"{"mcp":true}"#).unwrap());
    let ops = json!({"expected_revision":revision,"ops":[
        {"op":"set_mcp","fields":{"enabled":true}},
        {"op":"put_mcp_server","server_id":"demo","fields":{
            "type":"http","url":"https://example.invalid/mcp","headers":{"Authorization":"{env:MCP_AUTH}"},
            "allow_tools":["read_*"],"deny_tools":["*_private"]}},
        {"op":"delete_mcp_server","server_id":"old"}
    ]});
    let edit = Command::ConfigApply(serde_json::from_str(&ops.to_string()).unwrap());
    let target = json!({"server_id":"demo","workspace":workspace,"expected_revision":revision});
    let probe = Command::McpProbe(serde_json::from_str(&target.to_string()).unwrap());
    for command in [&get, &edit, &probe] {
        assert!(command.require_capabilities(&ack).is_err());
    }
    ack.capabilities.push(Capability::Profiles);
    assert!(probe.require_capabilities(&ack).is_err());
    ack.capabilities.push(Capability::Inspection);
    for command in [&get, &edit, &probe] {
        command.require_capabilities(&ack).unwrap();
        command.validate(Some(&ack)).unwrap();
    }
    ack.mode = Mode::Ephemeral;
    assert_eq!(edit.require_capabilities(&ack).unwrap_err().code, "unsupported_command");
    let mut bad = ops;
    bad["ops"][1]["fields"]["headers"]["Authorization"] = json!("private-sentinel");
    let err = serde_json::from_str::<ConfigApplyParams>(&bad.to_string()).unwrap_err();
    assert!(!err.to_string().contains("sentinel"));
    let mut config = json!({"state":"editable","main":"work/m","saved_revision":revision,
        "runtime_revision":null,"restart_required":false,"active_file":"agent.json",
        "mcp_probe":{"server_id":"demo","workspace":workspace,"status":"ok","tools":[
            {"name":"read_private","allowed":false}]}
    });
    let parse_view = |v: &Value| parse(&json!({"kind":"result","request_id":"probe","value":{"config":v}}));
    let Frame::Result(_, reply) = parse_view(&config).unwrap() else { panic!("probe") };
    assert!(probe.accepts(&reply));
    assert!(!get.accepts(&reply));
    config["saved_revision"] = json!("b".repeat(64));
    let Frame::Result(_, stale) = parse_view(&config).unwrap() else { panic!("stale") };
    assert!(!probe.accepts(&stale));
    config["mcp_probe"]["status"] = json!("unsafe error detail");
    assert!(parse_view(&config).is_err());
    config.as_object_mut().unwrap().remove("mcp_probe");
    config["mcp"] = json!({"enabled":true,"servers":{"demo":{
        "enabled":true,"type":"remote","url":"https://example.invalid/mcp",
        "url_redacted":false,"args_set":false,"headers":{"Authorization":{
            "source":"env","key":"MCP_AUTH","process_override":false,"local_set":true
        }}
    }}});
    let Frame::Result(_, view) = parse_view(&config).unwrap() else { panic!("settings") };
    assert!(get.accepts(&view));
    assert!(!probe.accepts(&view));
    config["mcp"]["servers"]["demo"]["url"] = json!("https://u:private@example.invalid/mcp");
    assert!(parse_view(&config).is_err());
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
        handoff_continuity: false,
        tool_call_sequences: false,
        major: MAJOR,
        minor: MINOR,
        mode: Mode::Persistent,
        instance_id: INSTANCE.parse().unwrap(),
        capabilities: vec![],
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
    let save = patch(json!([
        "low",
        "high",
        "minimal",
        "persistent",
        "Future.v2-A_b"
    ]));
    for command in [&start, &save] {
        assert_eq!(command.require_capabilities(&ack).unwrap_err().code, "unsupported_command");
    }
    ack.capabilities.extend([Capability::Core, Capability::Profiles]);
    for command in [&start, &save] {
        command.require_capabilities(&ack).unwrap();
        command.validate(Some(&ack)).unwrap();
    }
    let levels: Vec<_> = (0..33).map(|n| format!("e{n}")).collect();
    patch(json!(levels[..32])).validate(Some(&ack)).unwrap();
    for invalid in [
        json!(["low", "low"]),
        json!(["--flag"]),
        json!([""]),
        json!(levels),
    ] {
        assert!(patch(invalid).validate(Some(&ack)).is_err());
    }
    for list in [json!(["--flag"]), json!(levels)] {
        let sparse = json!({"expected_revision":"rev","ops":[{
            "op":"put_provider","provider_id":"work","fields":{
                "model_ids":["vendor/m"],"supported_efforts":{"vendor/m":list}
            }
        }]});
        let cmd = Command::ConfigApply(serde_json::from_str(&sparse.to_string()).unwrap());
        assert!(cmd.validate(Some(&ack)).is_err());
    }
    let config = json!({"state":"editable","main":"work/vendor/m","saved_revision":"r",
        "runtime_revision":null,"restart_required":false,"active_file":"agent.json",
        "provider":{"id":"work","driver":"codex","executable":"codex","model_ids":["vendor/m"],
            "model_efforts":{"vendor/m":"Future.v2-A_b"},
            "supported_efforts":{"vendor/m":["minimal","high","Future.v2-A_b"]}}});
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
fn config_model_candidates_require_the_selected_detail_and_valid_limits() {
    let params = |include: bool| serde_json::from_value::<ConfigGetParams>(json!({
        "provider_id":"p", "model_key":"custom", "include_budget":true, "include_candidates":include
    })).unwrap();
    let mut request = params(true);
    request.validate().unwrap();
    request.include_budget = None;
    assert!(request.validate().is_err());
    let mut fallback = params(false);
    fallback.prefixed_key = Some(true);
    fallback.validate().unwrap();
    fallback.include_budget = None;
    assert!(fallback.validate().is_err());
    fallback.include_budget = Some(true);
    fallback.prefixed_key = Some(false);
    assert!(fallback.validate().is_err());
    let row = json!({"basis":"alias", "provider_id":"deepseek", "model_id":"deepseek-flash",
        "canonical_id":"deepseek/deepseek-v4.1-flash-1214", "context_window":"1048576", "max_tokens":"262144"});
    let frame = |rows: Value| parse(&json!({"kind":"result", "request_id":"get", "value":{"config":{
        "state":"editable", "main":"p/custom", "active_file":"agent.json", "saved_revision":"r",
        "runtime_revision":null, "restart_required":false, "model":{"id":"deepseek-flash"},
        "provider":{"id":"p", "enabled":true, "options":{"baseURL":"https://example.invalid",
            "url_redacted":false, "apiKey":{"source":"none", "local_set":false, "process_override":false}}},
        "budget":{"context_window":"32768", "max_tokens":"8192", "context_source":"fallback",
            "output_source":"fallback", "catalog_matched":false}, "candidates":rows
    }}}));
    let Frame::Result(_, reply) = frame(json!([row])).unwrap() else { panic!() };
    let Reply::ConfigGet(view) = *reply else { panic!() };
    assert!(view.matches(&params(true)));
    assert!(!view.matches(&params(false)));
    for bad in [json!([]), json!([row,row]), json!(null), json!([{}])] {
        assert!(frame(bad).is_err());
    }
    for (key, value) in [("max_tokens", json!("524289")), ("context_window", json!(1024)),
        ("model_id", json!("sk-example-credential")), ("url", json!("https://example.invalid"))] {
        let mut bad = row.clone();
        bad[key] = value;
        assert!(frame(json!([bad])).is_err());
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
fn planet_failure_history_needs_both_groups_and_an_explicit_request() {
    let mut ack = Negotiated {
        handoff_continuity: false,
        tool_call_sequences: false,
        major: MAJOR,
        minor: MINOR,
        mode: Mode::Persistent,
        instance_id: INSTANCE.parse().unwrap(),
        capabilities: vec![],
    };
    let mut params = json!({"workspace":"/work","tree_id":TREE,"task_id":INSTANCE,"head_seq":"4"});
    let plain = Command::TaskHistory(serde_json::from_value(params.clone()).unwrap());
    params["include_planet_failure"] = json!(true);
    let request = Command::TaskHistory(serde_json::from_value(params).unwrap());
    let page = json!({"kind":"result","request_id":"history","value":{"task_history":{
        "tree_id":TREE,"task_id":INSTANCE,"head_seq":"4","has_more":false,"next_before_seq":"1","next_after_seq":"4",
        "records":[{"seq":"4","admission_seq":"1","at":"2026-01-02T03:04:05Z","run_id":INSTANCE,"type":"task_end","state":"failed",
            "failure":{"category":"unclassified","code":"response_invalid","source":"http","stage":"response","retryable":false},
            "planet_failure":{"version":1,"reason":"output_truncated","call_seq":"3","max_output_tokens":"9007199254740993",
                "output_tokens":"0","check_tool_effects":true}}]
    }}});
    let frame = parse(&page).unwrap();
    for group in [Capability::Core, Capability::Workflows] {
        ack.capabilities = vec![group];
        assert!(request.require_capabilities(&ack).is_err());
        assert!(frame.check_session_status(&ack).is_err());
    }
    ack.capabilities = vec![Capability::Core, Capability::Workflows];
    request.require_capabilities(&ack).unwrap();
    frame.check_session_status(&ack).unwrap();
    let Frame::Result(_, reply) = frame else { panic!() };
    assert!(request.accepts(&reply));
    assert!(!plain.accepts(&reply));
    for (key, value) in [
        ("call_seq", json!("4")), ("output_tokens", json!("00")), ("output_tokens", json!(null)),
        ("reason", json!("workflow_output_invalid")), ("private", json!(true)),
    ] {
        let mut bad = page.clone();
        bad["value"]["task_history"]["records"][0]["planet_failure"][key] = value;
        assert!(parse(&bad).is_err());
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
fn message_preview_is_only_a_bounded_root_fragment_or_clear() {
    let mut frame = event(json!({"run_id":INSTANCE,"event":{"type":"message_preview"}}));
    frame["event"]["type"] = json!("driver.event");
    assert!(parse(&frame).is_ok());
    frame["event"]["payload"]["event"]["text"] = json!("🙂".repeat(8192));
    assert!(parse(&frame).is_ok());
    for (field, value) in [
        ("text", json!("x".repeat(32769))),
        ("text", json!(false)),
        ("task_id", json!(TREE)),
        ("tool", json!("ask_user")),
        ("questions", json!(["private"])),
    ] {
        let mut bad = frame.clone();
        bad["event"]["payload"]["event"][field] = value;
        assert!(parse(&bad).is_err(), "{field}");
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
        r#"{"Kind":"hello","major":2,"minor":0,"capabilities":[]}"#,
        r#"{"kind":"hello","kind":"hello","major":2,"minor":0,"capabilities":[]}"#,
        r#"{"kind":"hello","Major":1,"minor":7,"capabilities":[]}"#,
        r#"{"kind":"hello","major":2,"minor":0,"capabilities":null}"#,
        r#"{"kind":"hello","major":2,"minor":0,"capabilities":["core","core"]}"#,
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
fn session_writes_require_grants_and_explicit_resolution() {
    assert!(task_cancel_receipt_error("session_archived"));
    assert!(!task_cancel_receipt_error("not_archived"));
    assert!(session_receipt_error("not_archived"));
    let mut ack = Negotiated {
        handoff_continuity: false,
        tool_call_sequences: false,
        major: MAJOR,
        minor: MINOR,
        mode: Mode::Persistent,
        instance_id: INSTANCE.parse().unwrap(),
        capabilities: vec![],
    };
    let mut params = json!({"workspace":"work","tree_id":TREE,"base_head_seq":"7"});
    for (method, grant, extra) in [
        ("set_root_archived", Capability::Core, json!({"archived":false})),
        ("set_root_pinned", Capability::Core, json!({"pinned":false})),
        (
            "resolve_root_run",
            Capability::Core,
            json!({"state":"failed","confirmed":true}),
        ),
    ] {
        let mut request = json!({"kind":"request","method":method,"instance_id":INSTANCE,
            "request_id":"write","params":params});
        assert!(parse(&request).is_err());
        let fields = &mut request["params"];
        fields.as_object_mut().unwrap().extend(extra.as_object().unwrap().clone());
        let command = match method {
            "set_root_archived" => {
                Command::SetRootArchived(serde_json::from_value(fields.clone()).unwrap())
            }
            "set_root_pinned" => {
                Command::SetRootPinned(serde_json::from_value(fields.clone()).unwrap())
            }
            _ => Command::ResolveRootRun(serde_json::from_value(fields.clone()).unwrap()),
        };
        ack.capabilities = vec![Capability::Media];
        assert_eq!(command.require_capabilities(&ack).unwrap_err().code, "unsupported_command");
        ack.capabilities = vec![grant];
        command.require_capabilities(&ack).unwrap();
        assert!(matches!(parse(&request), Ok(Frame::Request)));
        request["params"]["base_head_seq"] = json!("0");
        assert!(parse(&request).is_err());
    }
    for (state, confirmed) in [("failed", false), ("completed", true)] {
        params["state"] = json!(state);
        params["confirmed"] = json!(confirmed);
        let request = json!({"kind":"request","method":"resolve_root_run","instance_id":INSTANCE,
            "request_id":"resolve","params":params});
        assert!(parse(&request).is_err());
    }
}

#[test]
fn session_list_checks_archive_filter_and_timestamp_grants() {
    let mut ack = Negotiated {
        handoff_continuity: false,
        tool_call_sequences: false,
        major: MAJOR,
        minor: MINOR,
        mode: Mode::Persistent,
        instance_id: INSTANCE.parse().unwrap(),
        capabilities: vec![],
    };
    ack.mode = Mode::Ephemeral;
    let list = |archived| {
        Command::ListSessions(
            serde_json::from_value(json!({
                "workspace":"work","archived":archived
            }))
            .unwrap(),
        )
    };
    let at = "2026-01-02T03:04:05.123456789Z";
    for (field, capability) in
        [("archived_at", Capability::Core), ("pinned_at", Capability::Core)]
    {
        let mut page = json!({"kind":"result","request_id":"list","value":{"partial":false,"truncated":false,
            "sessions":[{"tree_id":TREE,"title":"title","head_seq":"5","updated_at":at,"agent":"native","state":"completed",(field):at}]}});
        let frame = parse(&page).unwrap();
        assert!(frame.check_session_status(&ack).is_err());
        ack.capabilities.push(capability);
        frame.check_session_status(&ack).unwrap();
        ack.capabilities.pop();
        let Frame::Result(_, reply) = frame else { panic!("expected list_sessions") };
        assert!(list(field == "archived_at").accepts(&reply));
        assert!(!list(field != "archived_at").accepts(&reply));
        for invalid in [json!(null), json!(""), json!("2026-02-30T00:00:00Z")] {
            page["value"]["sessions"][0][field] = invalid;
            assert!(parse(&page).is_err());
        }
        page["value"]["sessions"][0]["archived_at"] = json!(at);
        page["value"]["sessions"][0]["pinned_at"] = json!(at);
        assert!(parse(&page).is_err());
    }
}

#[test]
fn workflow_sessions_require_both_groups_and_match_the_requested_page() {
    let mut ack = Negotiated {
        handoff_continuity: false,
        tool_call_sequences: false,
        major: MAJOR,
        minor: MINOR,
        mode: Mode::Persistent,
        instance_id: INSTANCE.parse().unwrap(),
        capabilities: vec![],
    };
    let request = |params: Value| {
        json!({"kind":"request", "method":"list_workflow_sessions",
        "instance_id":INSTANCE, "request_id":"list", "params":params})
    };
    let command =
        |params: Value| Command::ListWorkflowSessions(serde_json::from_value(params).unwrap());
    for params in [
        json!({}),
        json!({"view":"all"}),
        json!({"view":"ended","after_id":null}),
        json!({"view":"active","after_id":"BAD"}),
        json!({"view":"active","limit":0}),
        json!({"view":"active","limit":51}),
        json!({"view":"active","workspace":"private"}),
    ] {
        assert!(parse(&request(params)).is_err());
    }
    let params = json!({"view":"active","limit":1,"after_id":INSTANCE});
    assert!(parse(&request(params.clone())).is_ok());
    let cmd = command(params);
    let at = "2026-01-02T03:04:05.123456789Z";
    let dir = if cfg!(windows) { r"C:\work" } else { "/work" };
    let mut page = json!({"kind":"result","request_id":"list","value":{
    "partial":true,"next_after_id":TREE,"workflow_sessions":[{
        "workspace":dir,"workspace_key":"a".repeat(64),"project_root":dir,"project_id":"a".repeat(64),
        "tree_id":TREE,"title":"Title","workflow_name":"Draft","updated_at":at,
        "head_seq":"9007199254740993","status":"needs_decision","pinned_at":at
    }]}});
    let frame = parse(&page).unwrap();
    for capability in [Capability::Core, Capability::Workflows] {
        ack.capabilities = vec![capability];
        assert_eq!(
            cmd.require_capabilities(&ack).unwrap_err().code,
            "unsupported_command"
        );
        assert!(frame.check_session_status(&ack).is_err());
    }
    ack.capabilities = vec![Capability::Core, Capability::Workflows];
    cmd.require_capabilities(&ack).unwrap();
    frame.check_session_status(&ack).unwrap();
    ack.mode = Mode::Ephemeral;
    assert!(frame.check_session_status(&ack).is_err());
    let Frame::Result(_, reply) = frame else {
        panic!()
    };
    assert!(cmd.accepts(&reply));
    assert!(!command(json!({"view":"ended"})).accepts(&reply));
    assert!(!command(json!({"view":"active","after_id":TREE})).accepts(&reply));
    for (key, value) in [
        ("status", json!("failed")),
        ("workflow_ref", json!(null)),
        ("title", json!("界".repeat(65))),
        ("head_seq", json!("01")),
        ("archived_at", json!(at)),
        ("input", json!("private")),
        ("project_id", json!("b".repeat(64))),
        ("workflow_name", json!("one\ntwo")),
    ] {
        let mut bad = page.clone();
        bad["value"]["workflow_sessions"][0][key] = value;
        assert!(parse(&bad).is_err(), "{key}");
    }
    let mut row = page["value"]["workflow_sessions"][0].clone();
    page["value"]["workflow_sessions"]
        .as_array_mut()
        .unwrap()
        .push(row.clone());
    assert!(parse(&page).is_err());
    row.as_object_mut().unwrap().remove("pinned_at");
    row["archived_at"] = json!(at);
    row["status"] = json!("terminated");
    page["value"]["workflow_sessions"] = json!([row]);
    let Frame::Result(_, archived) = parse(&page).unwrap() else {
        panic!()
    };
    assert!(command(json!({"view":"archived"})).accepts(&archived));
    assert!(!cmd.accepts(&archived));
    page["value"]["next_after_id"] = json!(INSTANCE);
    assert!(parse(&page).is_err());
}

#[test]
fn negotiated_capabilities_are_bounded_by_the_original_offer() {
    for (major, minor, caps, expected) in [
        (1, 7, vec!["core"], "version_mismatch"),
        (2, 1, vec!["core"], "protocol_error"),
        (2, 0, vec!["profiles"], "unsupported_command"),
        (2, 0, vec!["core", "diagnostics"], "protocol_error"),
        (2, 0, vec!["core", "root_view"], "protocol_error"),
    ] {
        let Frame::HelloAck(ack) = parse(&json!({"kind":"hello_ack", "major":major, "minor":minor,
            "mode":"persistent","capabilities":caps,"instance_id":INSTANCE})).unwrap() else { panic!() };
        assert_eq!(verify_ack(ack).unwrap_err().code, expected);
    }
    let mut value = json!({"kind":"hello_ack","major":2,"minor":0,"capabilities":["core"],"instance_id":INSTANCE});
    assert!(parse(&value).is_err());
    value["mode"] = json!("other");
    assert!(parse(&value).is_err());
    value["mode"] = json!("ephemeral");
    let Frame::HelloAck(ack) = parse(&value).unwrap() else { panic!() };
    let ack = verify_ack(ack).unwrap();
    assert_eq!(ack.mode, Mode::Ephemeral);
    assert!(!ack.allows("rewind_apply"));
    assert!(!ack.allows("root_worktree_create"));
    let hello = hello().unwrap();
    let frame: Value = serde_json::from_slice(&hello[4..]).unwrap();
    assert_eq!(frame["capabilities"], json!(["core","media","workflows","profiles","inspection"]));
}

#[test]
fn unsubscribe_uses_the_negotiated_stream_group() {
    let cmd = Command::Unsubscribe(UnsubscribeParams { subscription_id: "sub".parse().unwrap() });
    for (group, allowed) in [
        (Capability::Core, true),
        (Capability::Workflows, true),
        (Capability::Diagnostics, false),
        (Capability::Profiles, false),
    ] {
        let ack = Negotiated {
            handoff_continuity: false,
            tool_call_sequences: false,
            major: MAJOR,
            minor: MINOR,
            mode: Mode::Persistent,
            instance_id: INSTANCE.parse().unwrap(),
            capabilities: vec![group],
        };
        assert_eq!(cmd.require_capabilities(&ack).is_ok(), allowed);
    }
}

#[test]
fn root_worktree_requires_capability_and_exact_receipts() {
    let dir = if cfg!(windows) { r"C:\work" } else { "/work" };
    let mut ack = Negotiated {
        handoff_continuity: false,
        tool_call_sequences: false,
        major: MAJOR,
        minor: MINOR,
        mode: Mode::Persistent,
        instance_id: INSTANCE.parse().unwrap(),
        capabilities: vec![],
    };
    let input = json!({"project_root":dir, "project_token":"a".repeat(64), "worktree_id":TREE,
        "base_ref":"refs/heads/main", "base_oid":"b".repeat(40)});
    let cmd = Command::RootWorktreeCreate(serde_json::from_value(input.clone()).unwrap());
    assert!(cmd.require_capabilities(&ack).is_err());
    ack.capabilities.push(Capability::Core);
    cmd.require_capabilities(&ack).unwrap();
    let request = |method: &str, p: Value| json!({"kind":"request","method":method,"request_id":"test","instance_id":INSTANCE,"params":p});
    assert!(parse(&request("root_worktree_create", input.clone())).is_ok());
    for (key, value) in [
        ("base_ref", json!("HEAD")),
        ("base_oid", json!("123")),
        ("name", Value::Null),
        ("force", json!(true)),
    ] {
        let mut bad = input.clone();
        bad[key] = value;
        assert!(parse(&request("root_worktree_create", bad)).is_err());
    }
    assert!(
        parse(&request(
            "root_worktree_clean",
            json!({"worktree_id":TREE,"force":true})
        ))
        .is_err()
    );
    let result = |value: Value| json!({"kind":"result","request_id":"test","value":value});
    let mut refs = result(json!({"root_worktree_branches":{
        "project_root":dir,"project_id":"c".repeat(64),"project_token":"a".repeat(64),
        "default_ref":"refs/heads/main","head_ref":"refs/heads/main","head_oid":"b".repeat(40),
        "branches":[{"ref":"refs/heads/main","oid":"b".repeat(40)}]
    }}));
    let Frame::Result(_, page) = parse(&refs).unwrap() else {
        panic!()
    };
    let Reply::RootWorktreeBranches(list) = *page else {
        panic!()
    };
    assert_eq!(
        serde_json::to_value(list).unwrap(),
        refs["value"]["root_worktree_branches"]
    );
    refs["value"]["root_worktree_branches"]["head_oid"] = json!("d".repeat(40));
    assert!(parse(&refs).is_err());
    for state in ["active", "cleaned"] {
        let clean =
            result(json!({"root_worktree_clean":{"worktree_id":TREE,"worktree_state":state}}));
        assert_eq!(parse(&clean).is_ok(), state == "cleaned");
    }
    assert!(profile_use_receipt_error("worktree_cleaned"));
    let created = |id: &str| {
        result(json!({"root_worktree_create":{
            "worktree_id":id,"workspace":std::path::Path::new(dir).join(format!("root-{id}")),"branch":"starscode/job"
        }}))
    };
    for id in [TREE, INSTANCE] {
        let Frame::Result(_, receipt) = parse(&created(id)).unwrap() else {
            panic!()
        };
        assert_eq!(cmd.accepts(&receipt), id == TREE);
    }
    let mut huge = created(TREE);
    huge["value"]["root_worktree_create"]["branch"] =
        json!(format!("starscode/{}", "a".repeat(940)));
    assert!(parse(&huge).is_err());
    let mut page = result(
        json!({"root_worktree_diff":{"worktree_id":TREE,"base_oid":"0".repeat(40),
        "offset":0,"next_offset":0,"entries":[{"path":"dir/a","status":"M","entry_id":"d".repeat(64)}]}}),
    );
    assert!(parse(&page).is_ok());
    page["value"]["root_worktree_diff"]["preview"] =
        json!({"entry_id":"e".repeat(64),"kind":"binary"});
    assert!(parse(&page).is_err());
    let mut rows = result(
        json!({"workspaces":[{"workspace":dir,"workspace_key":"a".repeat(64),"tree_count":1,
        "updated_at":"2026-01-02T03:04:05Z","project_root":dir,"project_id":"a".repeat(64),"branch":"main"}],"partial":false,"truncated":false}),
    );
    let frame = parse(&rows).unwrap();
    frame.check_session_status(&ack).unwrap();
    ack.capabilities.pop();
    assert!(frame.check_session_status(&ack).is_err());
    rows["value"]["workspaces"][0]["worktree_state"] = json!("cleaned");
    assert!(parse(&rows).is_err());
}

#[test]
fn checkpoint_commands_bind_scope_head_gate_and_artifact() {
    let dir = if cfg!(windows) { r"C:\work" } else { "/work" };
    let request = |method: &str, params: Value| json!({"kind":"request","request_id":"test","instance_id":INSTANCE,"method":method,"params":params});
    let result =
        |value: Value| json!({"kind":"result","request_id":"test","value":{"checkpoint":value}});
    let base = json!({"workspace":dir,"tree_id":TREE,"run_id":INSTANCE,"head_seq":"12"});
    let token = "a".repeat(64);
    assert!(parse(&request("rewind_preview", base.clone())).is_ok());
    assert!(parse(&request("turn_diff", base.clone())).is_ok());
    let preview = result(
        json!({"method":"rewind_preview","tree_id":TREE,"run_id":INSTANCE,
        "head_seq":"12","status":"ready","turn_count":1,"token":token}),
    );
    assert!(parse(&preview).is_ok());
    let mut bad = preview.clone();
    bad["value"]["checkpoint"]["token"] = json!("short");
    assert!(parse(&bad).is_err());
    let mut apply = base.clone();
    apply["token"] = json!(token);
    for scope in ["code", "conversation", "both", "all"] {
        apply["scope"] = json!(scope);
        assert_eq!(
            parse(&request("rewind_apply", apply.clone())).is_ok(),
            scope != "all"
        );
    }
    apply["scope"] = json!("both");
    assert!(parse(&request("rewind_preview", apply.clone())).is_err());
    let cmd = Command::RewindApply(serde_json::from_value(apply).unwrap());
    let mut receipt = json!({"method":"rewind_apply","tree_id":TREE,"run_id":INSTANCE,
        "head_seq":"12","status":"applied","scope":"both","applied":1});
    let matched = |reply: Value| {
        let Frame::Result(_, value) = parse(&result(reply)).unwrap() else {
            panic!()
        };
        let Reply::Checkpoint(page) = *value else {
            panic!()
        };
        page.matches(&cmd)
    };
    assert!(matched(receipt.clone()));
    receipt["head_seq"] = json!("13");
    assert!(!matched(receipt.clone()));
    receipt["head_seq"] = json!("12");
    receipt["scope"] = json!("code");
    assert!(!matched(receipt));
    let gate = json!({"workspace":dir,"tree_id":TREE,"run_id":INSTANCE,"gate_id":"review","approval_id":"9"});
    let mut answer = gate.clone();
    answer["decision"] = json!("deny");
    answer["feedback"] = json!("private correction");
    assert!(parse(&request("workflow_gate_answer", answer.clone())).is_ok());
    let answer_cmd = Command::WorkflowGateAnswer(serde_json::from_value(answer.clone()).unwrap());
    assert!(!format!("{answer_cmd:?}").contains("private correction"));
    answer["decision"] = json!("allow");
    assert!(parse(&request("workflow_gate_answer", answer)).is_err());
    let mut read = gate;
    read["input"] = json!({"node_id":"producer","attempt_no":1,"output_port":"doc","input_port":"doc",
        "type_id":"report","modality":"text","sha256":token,"bytes":4});
    assert!(parse(&request("workflow_gate_preview", read.clone())).is_ok());
    let gate_cmd = Command::WorkflowGatePreview(serde_json::from_value(read.clone()).unwrap());
    let mut page = json!({"method":"workflow_gate_preview","tree_id":TREE,"run_id":INSTANCE,"gate_id":"review",
        "approval_id":"9","input":read["input"],"text":"body","diff":{"kind":"native_fallback","offset":0,
        "next_offset":0,"entries":[{"path":"note.txt","entry_id":token,"status":"A","additions":1,"deletions":0,
        "binary":false,"too_large":false}]}});
    for valid in [true, false] {
        let Frame::Result(_, value) = parse(&result(page.clone())).unwrap() else {
            panic!()
        };
        let Reply::Checkpoint(reply) = *value else {
            panic!()
        };
        assert_eq!(reply.matches(&gate_cmd), valid);
        page["input"]["node_id"] = json!("foreign");
    }
    read["input"]["path"] = json!("private");
    assert!(parse(&request("workflow_gate_preview", read)).is_err());
}

#[test]
fn turn_fields_require_their_own_group_in_addition_to_core() {
    for (params, group) in [
        (
            json!({"workspace":"work","input":"q","attachments":[{"media_id":TREE}]}),
            Capability::Media,
        ),
        (
            json!({"workspace":"work","input":"q","profile_ref":{
                "scope":"global","profile_id":"writer","revision":"b".repeat(64)
            }}),
            Capability::Profiles,
        ),
    ] {
        let turn = Command::StartTurn(serde_json::from_value(params).unwrap());
        let mut ack = Negotiated {
            handoff_continuity: false,
            tool_call_sequences: false,
            major: MAJOR,
            minor: MINOR,
            mode: Mode::Persistent,
            instance_id: INSTANCE.parse().unwrap(),
            capabilities: vec![Capability::Core],
        };
        assert_eq!(turn.require_capabilities(&ack).unwrap_err().code, "unsupported_command");
        ack.capabilities = vec![group];
        assert_eq!(turn.require_capabilities(&ack).unwrap_err().code, "unsupported_command");
        ack.capabilities.push(Capability::Core);
        turn.require_capabilities(&ack).unwrap();
    }
}
