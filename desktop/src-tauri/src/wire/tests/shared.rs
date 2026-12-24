use super::*;
use sha2::{Digest, Sha256};

fn result(value: Value) -> Value {
    json!({"kind":"result","request_id":"req","value":value})
}

fn ack() -> Negotiated {
    Negotiated {
        handoff_continuity: false,
        tool_call_sequences: false,
        major: MAJOR,
        minor: MINOR,
        mode: Mode::Persistent,
        capabilities: vec![Capability::Core],
        instance_id: INSTANCE.parse().unwrap(),
    }
}

fn query() -> Value {
    json!({"workspace":"work","tree_id":TREE,"head_seq":"9","target":{"driver":"codex","model":"test/a/b","action":"resume","mode":"agent"}})
}

#[test]
fn task_notebook_checks_scope_source_and_cursors() {
    let q = json!({"workspace":"work","tree_id":TREE,"head_seq":"9","section":"plan","offset":0});
    let read = |q| Command::ReadTaskNotebook(serde_json::from_value(q).unwrap());
    let mut page = q.clone();
    page["version"] = json!("1");
    page["items"] =
        json!([{"seq":"7","kind":"plan","author":"model","text":"private","version":"1"}]);
    page["next_offset"] = json!(1);
    let frame = |page: &Value| result(json!({"task_notebook":page}));
    let Frame::Result(_, reply) = parse(&frame(&page)).unwrap() else {
        panic!()
    };
    assert!(!format!("{reply:?}").contains("private"));
    assert!(read(q.clone()).accepts(&reply));
    for (key, value) in [
        ("workspace", json!("other")),
        ("tree_id", json!(INSTANCE)),
        ("head_seq", json!("10")),
        ("section", json!("notes")),
        ("offset", json!(1)),
    ] {
        let mut other = q.clone();
        other[key] = value;
        assert!(!read(other).accepts(&reply));
    }
    for (key, value) in [
        ("head_seq", json!(9)),
        ("version", json!("2")),
        ("next_offset", json!(0)),
        ("next_offset", json!(null)),
        ("next_offset", json!(2)),
        ("path", json!("private")),
    ] {
        let mut bad = page.clone();
        bad[key] = value;
        assert!(parse(&frame(&bad)).is_err());
    }
    for (key, value) in [
        ("seq", "10"),
        ("seq", "07"),
        ("author", "user"),
        ("kind", "notes"),
        ("version", "0"),
    ] {
        let mut bad = page.clone();
        bad["items"][0][key] = json!(value);
        assert!(parse(&frame(&bad)).is_err());
    }
    page["section"] = json!("progress");
    page["version"] = json!("9");
    for (kind, author) in [
        ("node", "core"),
        ("acceptance", "core"),
        ("followup", "model"),
        ("decision_request", "model"),
    ] {
        page["items"] =
            json!([{"seq":"7","kind":kind,"author":author,"text":"done","version":"8"}]);
        assert!(
            parse(&frame(&page))
                .unwrap()
                .check_session_status(&ack())
                .is_err()
        );
        page["items"][0]["author"] = json!("user");
        assert!(parse(&frame(&page)).is_err());
    }
}

#[test]
fn context_target_requires_only_the_requested_mode() {
    let mut page = query();
    for mode in ["agent", "plan"] {
        page["target"]["mode"] = json!(mode);
        let read: ReadSharedContextParams = serde_json::from_value(page.clone()).unwrap();
        read.validate().unwrap();
        assert_eq!(serde_json::to_value(read).unwrap(), page);
    }
    for mode in [json!(null), json!(""), json!("Agent"), json!(1)] {
        page["target"]["mode"] = mode;
        assert!(serde_json::from_value::<ReadSharedContextParams>(page.clone()).is_err());
    }
    page["target"].as_object_mut().unwrap().remove("mode");
    assert!(serde_json::from_value::<ReadSharedContextParams>(page.clone()).is_err());
    page.as_object_mut().unwrap().remove("target");
    let read: ReadSharedContextParams = serde_json::from_value(page.clone()).unwrap();
    read.validate().unwrap();
    assert_eq!(serde_json::to_value(read).unwrap(), page);
    for field in ["effective_mode", "effective_permission", "backend_ref"] {
        let mut bad = query();
        bad["target"][field] = json!("unexpected");
        assert!(serde_json::from_value::<ReadSharedContextParams>(bad).is_err());
    }
}

fn context(input: &str) -> Value {
    json!({"input_bytes":input.len(),"input_sha256":lower_hex(&Sha256::digest(input.as_bytes())),
           "include":["2:3:1"],"exclude":["4:4:1"]})
}

fn preview() -> Value {
    let source = json!({"driver":"native","provider":"test","model":"test/m","role":"general",
        "permission_tier":"work","permission_rules":{"sha256":"a".repeat(64),"restricted":false},
        "requested_mode":"agent","effective_mode":"agent","effective_permission":15,"backend_ref":"native"});
    let mut target = source.clone();
    target["driver"] = json!("codex");
    target["model"] = json!("test/a/b");
    target.as_object_mut().unwrap().remove("backend_ref");
    json!({"source":{"seq":"2","selection":source},"target":target,"base_seq":"9","body":"summary",
        "bytes":7,"sha256":lower_hex(&Sha256::digest(b"summary")),"confirmation_sha256":"b".repeat(64),
        "plan":{"action":"replace","reason":"resume_point_missing","sent":[],"skipped":["4:4:1"],"omitted_count":2,
            "import":{"mode":"model","model":"compact/provider/name","refs":["2:3:1"]}}})
}

#[test]
fn handoff_continuity_is_closed_and_bound_to_negotiation() {
    let mut enabled = ack();
    enabled.handoff_continuity = true;
    let yes = json!({"state":"allowed","reason":"supported"});
    let acp = json!({"state":"conditional","reason":"acp_resume_required","conditions":["acp_resume_required"]});
    let blocked = |reason: &str| json!({"state":"blocked","reason":reason});
    let continuity = json!({
        "resume":acp,"progress_proof":blocked("progress_proof_unsupported"),
        "structured_history":blocked("structured_history_unsupported"),"text_context":acp,
        "context_recall":blocked("context_recall_unsupported"),"delivery_receipt":acp
    });
    let caps = json!({"root":yes,"plan":yes,"explore":yes,"child":yes,"host_tasks":yes,
        "worktree":yes,"web":yes,"resume":acp,"handoff":acp,"continuity":continuity});
    let catalog = |c: &Value| {
        result(json!({"catalog":{"view":"running","basis":"running",
        "main":"test/m","items":[{"provider_id":"test","driver":"acp","model":"test/m","manual":true,"capabilities":c}]}}))
    };
    let parsed = parse(&catalog(&caps)).unwrap();
    parsed.check_shared_context(&enabled).unwrap();
    assert!(parsed.check_shared_context(&ack()).is_err());
    for field in [
        "resume",
        "progress_proof",
        "structured_history",
        "text_context",
        "context_recall",
        "delivery_receipt",
    ] {
        let mut bad = caps.clone();
        bad["continuity"].as_object_mut().unwrap().remove(field);
        assert!(parse(&catalog(&bad)).is_err(), "{field}");
    }
    for (field, value) in [
        (
            "delivery_receipt",
            json!({"state":"allowed","reason":"delivery_receipt_unsupported"}),
        ),
        ("progress_proof", blocked("supported")),
        ("context_recall", Value::Null),
        ("structured_history", blocked("text_context_unsupported")),
        (
            "text_context",
            json!({"state":"conditional","reason":"acp_resume_required"}),
        ),
        (
            "text_context",
            json!({"state":"conditional","reason":"acp_resume_required","conditions":[]}),
        ),
        (
            "resume",
            json!({"state":"conditional","reason":"acp_resume_required","conditions":["other"]}),
        ),
        ("extra", yes.clone()),
    ] {
        let mut bad = caps.clone();
        bad["continuity"][field] = value;
        assert!(parse(&catalog(&bad)).is_err(), "{field}");
    }
    for field in ["resume", "handoff", "root"] {
        let mut bad = caps.clone();
        bad[field] = blocked("instance_disabled");
        assert!(parse(&catalog(&bad)).is_err(), "{field}");
    }
    let mut old = caps;
    old.as_object_mut().unwrap().remove("continuity");
    old["resume"] = json!({"state":"allowed","reason":"supported","conditions":["legacy"]});
    let parsed = parse(&catalog(&old)).unwrap();
    parsed.check_shared_context(&ack()).unwrap();
    assert!(parsed.check_shared_context(&enabled).is_err());

    let mut value = preview();
    assert!(
        parse(&result(value.clone()))
            .unwrap()
            .check_shared_context(&enabled)
            .is_err()
    );
    value["source"]["selection"]["driver"] = json!("acp");
    value["target"] = value["source"]["selection"].clone();
    value["target"]
        .as_object_mut()
        .unwrap()
        .remove("backend_ref");
    value["plan"]["reason"] = json!("resume_unavailable");
    assert!(parse(&result(value.clone())).is_err());
    value["continuity"] = continuity;
    assert!(parse(&result(value.clone())).is_err());
    value["continuity"]["resume"] = blocked("resume_unavailable");
    value["continuity"]["text_context"] = yes.clone();
    value["continuity"]["delivery_receipt"] = yes;
    let parsed = parse(&result(value.clone())).unwrap();
    parsed.check_shared_context(&enabled).unwrap();
    assert!(parsed.check_shared_context(&ack()).is_err());
    value["continuity"]["delivery_receipt"] = blocked("delivery_receipt_unsupported");
    assert!(parse(&result(value)).is_err());
}

#[test]
fn grants_and_private_event_shapes() {
    let read = Command::ReadSharedContext(serde_json::from_value(query()).unwrap());
    for missing in [Capability::Core] {
        let mut granted = ack();
        granted.capabilities.retain(|cap| *cap != missing);
        assert!(!granted.supports_shared_context());
        assert!(read.require_capabilities(&granted).is_err());
        assert!(
            parse(&result(preview()))
                .unwrap()
                .check_shared_context(&granted)
                .is_err()
        );

    }
    let mut anti = query();
    anti["target"]["driver"] = json!("antigravity");
    let read = Command::ReadSharedContext(serde_json::from_value(anti).unwrap());
    let mut granted = ack();
    granted.mode = Mode::Ephemeral;
    assert!(read.require_capabilities(&granted).is_err());
    granted.mode = Mode::Persistent;
    read.require_capabilities(&granted).unwrap();
    for payload in [
        json!({"import":{"refs":[]}}),
        json!({"handoff":{"import":{"model":"private"}}}),
        json!({"handoff":{"delivery":{"import":{}}}}),
    ] {
        let mut frame = event(payload);
        frame["event"]["type"] = json!("run.started");
        assert!(parse(&frame).is_err());
    }
    for kind in [
        "model.called",
        "model.measured",
        "backend.baseline",
        "context.changed",
        "backend.progress",
        "context.recall",
        "context.received",
        "handoff.compacted",
    ] {
        let mut frame = event(json!({}));
        frame["event"]["type"] = json!(kind);
        parse(&frame).unwrap();
        for payload in [
            json!({"ref":"1:1:1"}),
            json!({"point":"private"}),
            json!([]),
            json!(null),
        ] {
            frame["event"]["payload"] = payload;
            assert!(parse(&frame).is_err());
        }
    }
}

#[test]
fn excluded_markers_are_never_search_results_or_content() {
    let marker = json!({"run_id":INSTANCE,"task_id":TREE,"ref":"2:3:1","admission_seq":"2",
        "kind":"tool","state":"excluded","pinned":false,"confirmed":false});
    let page = |item: &Value| {
        result(json!({"shared_context":{"head_seq":"9","items":[item],"next_cursor":"next"}}))
    };
    let Frame::Result(_, reply) = parse(&page(&marker)).unwrap() else {
        panic!()
    };
    let read = |p| Command::ReadSharedContext(serde_json::from_value(p).unwrap());
    assert!(read(query()).accepts(&reply));
    for (key, value) in [
        ("keyword", "secret"),
        ("path", "file"),
        ("head_seq", "8"),
        ("run_id", TREE),
        ("tree_id", INSTANCE),
        ("cursor", "next"),
    ] {
        let mut q = query();
        q[key] = json!(value);
        assert!(!read(q).accepts(&reply));
    }
    for (key, value) in [
        ("path", json!("secret")),
        ("excerpt", json!("secret")),
        ("excerpt", json!(null)),
        ("pinned", json!(true)),
        ("kind", json!("other")),
        ("ref", json!("2:1:2")),
        ("ref", json!("2:10:1")),
        ("ref", json!("02:3:1")),
        ("ref", json!("2:3:0")),
        ("ref", json!("2:3:1:2")),
        ("admission_seq", json!(2)),
        ("backend_ref", json!("private")),
    ] {
        let mut item = marker.clone();
        item[key] = value;
        assert!(parse(&page(&item)).is_err(), "{key}");
    }
    for value in ["../file", "x\\y", ".git/file", "/absolute", "x:y"] {
        let mut q = query();
        q["path"] = json!(value);
        assert!(read(q).validate(None).is_err());
    }
}

#[test]
fn strict_plan_probe_and_delivery_reason() {
    let mut p: PrepareHandoffParams =
        serde_json::from_value(json!({"tree_id":TREE,"workspace":"work",
        "driver":"codex","model":"test/a/b","context":context("q")}))
        .unwrap();
    let v = preview();
    let mut disabled = v.clone();
    let rules = json!({"sha256":"a".repeat(64),"restricted":true,"denied_tools":"recall_context,task_notebook"});
    disabled["source"]["selection"]["permission_rules"] = rules.clone();
    assert!(parse(&result(disabled.clone())).is_err());
    disabled["target"]["permission_rules"] = rules;
    assert!(parse(&result(disabled)).is_ok());
    let Frame::Result(_, reply) = parse(&result(v.clone())).unwrap() else {
        panic!()
    };
    assert!(Command::PrepareHandoff(p.clone()).accepts(&reply));
    let mut fresh = p.clone();
    fresh.context.as_mut().unwrap().fresh = Some(true);
    assert!(!Command::PrepareHandoff(fresh).accepts(&reply));
    p.context = None;
    assert!(!Command::PrepareHandoff(p.clone()).accepts(&reply));
    let mut frozen = v.clone();
    frozen.as_object_mut().unwrap().remove("plan");
    let Frame::Result(_, restricted) = parse(&result(frozen)).unwrap() else {
        panic!()
    };
    let mut c = context("q");
    p.context = Some(serde_json::from_value(c.clone()).unwrap());
    assert!(!Command::PrepareHandoff(p.clone()).accepts(&restricted));
    c.as_object_mut().unwrap().remove("include");
    c.as_object_mut().unwrap().remove("exclude");
    p.context = Some(serde_json::from_value(c).unwrap());
    assert!(Command::PrepareHandoff(p).accepts(&restricted));
    for (key, bad) in [
        ("action", json!("open")),
        ("reason", json!("arbitrary")),
        ("sent", json!(["4:4:1"])),
        ("skipped", json!(["4:10:1"])),
        ("omitted_count", json!(-1)),
        ("point", json!({})),
        ("import", json!(null)),
        ("import", json!({"refs":[],"mode":"model","model":"c/m"})),
        ("import", json!({"refs":["4:4:1"],"mode":"local"})),
        ("import", json!({"refs":["2:3:1"],"mode":"model"})),
        (
            "import",
            json!({"refs":["2:3:1"],"mode":"local","model":"c/m"}),
        ),
        (
            "import",
            json!({"refs":["2:3:1"],"mode":"model","model":"wrong"}),
        ),
        (
            "import",
            json!({"refs":["2:3:1"],"mode":"local","reason":"failed"}),
        ),
        (
            "import",
            json!({"refs":["2:3:1"],"mode":"local","reason":"empty"}),
        ),
        (
            "import",
            json!({"refs":["2:3:1"],"mode":"local","result":{}}),
        ),
    ] {
        let mut modified = v.clone();
        modified["plan"][key] = bad;
        assert!(parse(&result(modified)).is_err(), "{key}");
    }
    let mut receipt = v;
    receipt.as_object_mut().unwrap().remove("plan");
    receipt.as_object_mut().unwrap().remove("body");
    receipt["state"] = json!("unconfirmed");
    receipt["effective_binding"] = receipt["source"].clone();
    receipt["reason"] = json!("handoff_resume_unverified");
    parse(&result(json!({"handoff":receipt})))
        .unwrap()
        .check_shared_context(&ack())
        .unwrap();
    receipt["state"] = json!("pending");
    assert!(parse(&result(json!({"handoff":receipt}))).is_err());
    receipt["state"] = json!("unconfirmed");
    receipt["reason"] = json!("private");
    assert!(parse(&result(json!({"handoff":receipt}))).is_err());
}

#[test]
fn handoff_not_sent_requires_an_unapplied_non_import_attempt() {
    let mut r = preview();
    r.as_object_mut().unwrap().remove("plan");
    r.as_object_mut().unwrap().remove("body");
    r["target"]["backend_ref"] = json!("assigned");
    r["state"] = json!("unconfirmed");
    r["reason"] = json!("handoff_not_sent");
    r["effective_binding"] = r["source"].clone();
    let receipt = |v: &Value| parse(&result(json!({"handoff":v})));
    receipt(&r).unwrap().check_shared_context(&ack()).unwrap();
    for (field, value) in [
        ("state", json!("pending")),
        (
            "effective_binding",
            json!({"seq":"3","selection":r["source"]["selection"]}),
        ),
        ("target", r["source"]["selection"].clone()),
        ("target", preview()["target"].clone()),
        ("import", json!({"mode":"local"})),
        (
            "import",
            json!({"mode":"local","result":{"mode":"local","attempted":false,"bytes":7,"sha256":"c".repeat(64)}}),
        ),
    ] {
        let mut bad = r.clone();
        bad[field] = value;
        assert!(receipt(&bad).is_err(), "{field}");
    }
    r["state"] = json!("applied");
    r["effective_binding"] = json!({"seq":"12","selection":r["target"]});
    assert!(receipt(&r).is_err());
}

#[test]
fn applied_handoff_must_follow_run_started_even_at_the_sequence_limit() {
    let mut receipt = preview();
    receipt.as_object_mut().unwrap().remove("plan");
    receipt.as_object_mut().unwrap().remove("body");
    receipt["state"] = json!("applied");
    receipt["target"]["backend_ref"] = json!("new");
    let max = Sequence::MAX.get();
    for (base, effective, valid) in [
        (9, 10, false),
        (9, 11, true),
        (max - 2, max, true),
        (max - 1, max, false),
        (max, max, false),
    ] {
        receipt["base_seq"] = json!(base.to_string());
        receipt["effective_binding"] =
            json!({"seq":effective.to_string(),"selection":receipt["target"]});
        assert_eq!(
            parse(&result(json!({"handoff":receipt}))).is_ok(),
            valid,
            "{base} -> {effective}"
        );
    }
}

#[test]
fn delivered_codex_history_failure_requires_a_new_thread() {
    let mut v = preview();
    v["plan"]["reason"] = json!("handoff_history_unverified");
    v["source"]["selection"] = v["target"].clone();
    v["source"]["selection"]["backend_ref"] = json!("previous");
    parse(&result(v.clone())).unwrap();
    v["target"]["backend_ref"] = json!("previous");
    assert!(parse(&result(v.clone())).is_err());
    v["target"].as_object_mut().unwrap().remove("backend_ref");
    v["target"]["driver"] = json!("native");
    assert!(parse(&result(v)).is_err());

    let mut r = preview();
    r.as_object_mut().unwrap().remove("plan");
    r.as_object_mut().unwrap().remove("body");
    r["reason"] = json!("handoff_history_unverified");
    r["state"] = json!("applied");
    r["target"]["backend_ref"] = json!("previous");
    r["effective_binding"] = json!({"seq":"12","selection":r["target"]});
    parse(&result(json!({"handoff":r}))).unwrap();
    r["state"] = json!("unconfirmed");
    r["effective_binding"] = r["source"].clone();
    assert!(parse(&result(json!({"handoff":r}))).is_err());
}

#[test]
fn native_replacement_requires_a_matching_target_and_reason() {
    let mut v = preview();
    v["target"]["driver"] = json!("native");
    let mut p: PrepareHandoffParams = serde_json::from_value(json!({
        "tree_id":TREE,"workspace":"work","driver":"native","model":"test/a/b","context":context("q")
    }))
    .unwrap();
    for reason in [
        "resume_point_missing",
        "context_withdrawn",
        "handoff_resume_unverified",
    ] {
        v["plan"]["reason"] = json!(reason);
        let Frame::Result(_, reply) = parse(&result(v.clone())).unwrap() else {
            panic!()
        };
        let fresh = reason == "handoff_resume_unverified";
        p.context.as_mut().unwrap().fresh = Some(fresh);
        assert!(Command::PrepareHandoff(p.clone()).accepts(&reply));
        let mut other = p.clone();
        other.model = "test/stale".into();
        assert!(!Command::PrepareHandoff(other).accepts(&reply));
        p.context.as_mut().unwrap().fresh = Some(!fresh);
        assert!(!Command::PrepareHandoff(p.clone()).accepts(&reply));
    }
    for reason in ["resume_unsupported", "handoff_history_unverified"] {
        v["plan"]["reason"] = json!(reason);
        assert!(parse(&result(v.clone())).is_err());
    }
    v["plan"]["reason"] = json!("resume_point_missing");
    for (key, value) in [
        ("role", "review"),
        ("backend_ref", "old"),
        ("model", "test/m"),
    ] {
        let mut bad = v.clone();
        bad["target"][key] = json!(value);
        assert!(parse(&result(bad)).is_err());
    }
    v["source"]["selection"]
        .as_object_mut()
        .unwrap()
        .remove("backend_ref");
    assert!(parse(&result(v)).is_err());
}

#[test]
fn replacement_manifest_and_confirmation_boundary() {
    let mut v = preview();
    v["plan"].as_object_mut().unwrap().remove("import");
    assert!(parse(&result(v.clone())).is_err());
    v["plan"]["import"] = json!({"refs":[],"mode":"local","reason":"empty"});
    parse(&result(v.clone())).unwrap();
    let refs = (1..2048).map(|n| format!("2:3:{n}")).collect::<Vec<_>>();
    v["plan"]["import"] = json!({"refs":refs,"mode":"local","reason":"unavailable"});
    parse(&result(v.clone())).unwrap();
    let mut c = context("q");
    c["include"] = json!(refs);
    let p =
        json!({"tree_id":TREE,"workspace":"work","driver":"codex","model":"test/a/b","context":c});
    let mut q: PrepareHandoffParams = serde_json::from_value(p).unwrap();
    q.validate().unwrap();
    q.context
        .as_mut()
        .unwrap()
        .include
        .as_mut()
        .unwrap()
        .push("2:3:2048".into());
    assert!(q.validate().is_err());
    v["plan"]["import"]["refs"]
        .as_array_mut()
        .unwrap()
        .push(json!("2:3:2048"));
    assert!(parse(&result(v.clone())).is_err());
    v["plan"]["import"]["refs"] = json!(["2:3:1", "2:3:1"]);
    assert!(parse(&result(v.clone())).is_err());
    v["plan"]["import"]["refs"] = json!(["2:3:1"]);
    v["target"] = v["source"]["selection"].clone();
    v["target"].as_object_mut().unwrap().remove("backend_ref");
    assert!(parse(&result(v.clone())).is_err());
    v["plan"]["reason"] = json!("context_withdrawn");
    parse(&result(v.clone())).unwrap();
    for key in ["import", "model", "result", "backend_ref", "sha256"] {
        let mut h = json!({"confirmed":true,"base_seq":"9","body":"original","confirmation_sha256":"b".repeat(64),
            "action":"replace","context":context("q"),"confirm_new":true});
        h[key] = json!("forged");
        assert!(serde_json::from_value::<HandoffConfirmation>(h).is_err());
    }
}

#[test]
fn import_result_must_agree_with_route_and_delivery() {
    let mut r = preview();
    r.as_object_mut().unwrap().remove("plan");
    r.as_object_mut().unwrap().remove("body");
    r["target"]["backend_ref"] = json!("new");
    r["effective_binding"] = r["source"].clone();
    r["state"] = json!("pending");
    r["import"] = json!({"mode":"model","model":"compact/provider/name"});
    let receipt = |v: &Value| parse(&result(json!({"handoff":v})));
    let pending = receipt(&r).unwrap();
    let mut restricted = ack();
    restricted
        .capabilities
        .retain(|c| *c != Capability::Core);
    assert!(pending.check_shared_context(&restricted).is_err());
    r["state"] = json!("unconfirmed");
    receipt(&r).unwrap();
    r["reason"] = json!("handoff_resume_unverified");
    assert!(receipt(&r).is_err());
    r.as_object_mut().unwrap().remove("reason");
    r["state"] = json!("applied");
    r["effective_binding"] = json!({"seq":"12","selection":r["target"]});
    assert!(receipt(&r).is_err());
    let product =
        json!({"mode":"model","attempted":true,"bytes":MAX_HANDOFF_BODY,"sha256":"c".repeat(64)});
    r["import"]["result"] = product.clone();
    receipt(&r).unwrap();
    for (field, value) in [
        ("attempted", json!(false)),
        ("attempted", json!(null)),
        ("mode", json!("local")),
        ("reason", json!("failed")),
        ("sha256", json!("A".repeat(64))),
        ("bytes", json!(0)),
        ("bytes", json!(MAX_HANDOFF_BODY + 1)),
        ("body", json!("private")),
    ] {
        let mut bad = r.clone();
        bad["import"]["result"][field] = value;
        assert!(receipt(&bad).is_err(), "{field}");
    }
    for (reason, attempted) in [
        ("failed", true),
        ("invalid", true),
        ("overflow", true),
        ("overflow", false),
        ("unavailable", false),
    ] {
        r["import"]["result"] = json!({"mode":"local","attempted":attempted,"reason":reason,"bytes":3,"sha256":"c".repeat(64)});
        receipt(&r).unwrap();
    }
    r["import"] = json!({"mode":"local","result":product});
    assert!(receipt(&r).is_err());
    r["import"]["result"] = json!({"mode":"local","attempted":false,"reason":"empty","bytes":3,"sha256":"c".repeat(64)});
    receipt(&r).unwrap();
    r["import"]["result"]["reason"] = json!("failed");
    assert!(receipt(&r).is_err());
}

#[test]
fn confirmation_question_and_manifest_are_bound_even_at_both_limits() {
    let input = "\x01".repeat(MAX_PAYLOAD);
    let args = json!({"workspace":std::env::temp_dir(),"session_id":TREE,"driver":"codex","model":"test/a/b","input":input,
        "handoff":{"confirmed":true,"base_seq":"9","body":"\x02".repeat(MAX_HANDOFF_BODY),
        "confirmation_sha256":"b".repeat(64),"context":context(&input),"action":"replace","confirm_new":true}});
    let cmd = Command::StartTurn(serde_json::from_value(args.clone()).unwrap());
    let bytes = encode_request(&ack(), &"req".parse().unwrap(), &cmd).unwrap();
    let content = 6 * (MAX_PAYLOAD + MAX_HANDOFF_BODY);
    assert_eq!(MAX_PREVIEW_PAYLOAD, 31 << 20);
    assert_eq!(MAX_START_PAYLOAD, 37 << 20);
    assert_eq!(content + MAX_PAYLOAD, 37 << 20);
    assert!(bytes.len() > content && bytes.len() <= content + MAX_PAYLOAD + 4);
    let Command::StartTurn(mut oversized) = cmd else {
        unreachable!()
    };
    oversized.input.push('x');
    assert!(oversized.validate(false).is_err());
    oversized.input.pop();
    oversized.handoff.as_mut().unwrap().body.push('x');
    assert!(oversized.validate(false).is_err());
    let mut p = args;
    p["input"] = json!("q");
    p["handoff"]["body"] = json!("summary");
    p["handoff"]["context"] = context("q");
    for (key, bad) in [
        ("action", json!("resume")),
        ("confirm_new", json!(false)),
        ("base_seq", json!("3")),
        ("body", json!(" ")),
        ("context", context("wrong")),
    ] {
        let mut modified = p.clone();
        modified["handoff"][key] = bad;
        assert!(
            Command::StartTurn(serde_json::from_value(modified).unwrap())
                .validate(Some(&ack()))
                .is_err(),
            "{key}"
        );
    }
    p["handoff"].as_object_mut().unwrap().remove("confirm_new");
    assert!(
        Command::StartTurn(serde_json::from_value(p).unwrap())
            .validate(None)
            .is_err()
    );
}

#[test]
fn extra_room_is_only_for_escaped_turn_input_and_handoff_text() {
    let id = "req".parse().unwrap();
    let mut v = preview();
    let text = format!("{}中", "x".repeat(MAX_HANDOFF_BODY - 3));
    v["body"] = json!(text);
    v["bytes"] = json!(text.len());
    v["sha256"] = json!(lower_hex(&Sha256::digest(text.as_bytes())));
    let mut raw = serde_json::to_vec(&result(v.clone())).unwrap();
    let envelope = MAX_PAYLOAD + text.len();
    raw.resize(envelope, b' ');
    decode(&raw).unwrap();
    raw.push(b' ');
    assert!(decode(&raw).is_err());
    v["body"] = json!(format!("{text}x"));
    v["bytes"] = json!(MAX_HANDOFF_BODY + 1);
    v["sha256"] = json!(lower_hex(&Sha256::digest(format!("{text}x").as_bytes())));
    assert!(decode(&serde_json::to_vec(&result(v)).unwrap()).is_err());
    let mut q: PrepareHandoffParams = serde_json::from_value(json!({
        "workspace":"work","tree_id":TREE,"driver":"codex","model":"p/m","body":text
    }))
    .unwrap();
    q.validate().unwrap();
    q.body.as_mut().unwrap().push('x');
    assert!(q.validate().is_err());
    q.body = Some("body".into());
    q.workspace = "w".repeat(MAX_PAYLOAD);
    assert!(encode_request(&ack(), &id, &Command::PrepareHandoff(q)).is_err());
    let oversized = json!({"workspace":std::env::temp_dir().join("w".repeat(MAX_PAYLOAD)),"session_id":TREE,
        "driver":"codex","model":"test/a","input":"q","handoff":{
            "confirmed":true,"base_seq":"9","body":"summary","confirmation_sha256":"b".repeat(64),
            "context":context("q"),"action":"replace","confirm_new":true
        }});
    let start = Command::StartTurn(serde_json::from_value(oversized).unwrap());
    start.validate(Some(&ack())).unwrap();
    assert!(encode_request(&ack(), &id, &start).is_err());
    for (unit, encoded_bytes) in [("x", 1), ("\x01", 6)] {
        let ordinary = json!({"workspace":"work","input":unit.repeat(generated::MAX_INPUT_BYTES)});
        let mut turn: StartTurnParams = serde_json::from_value(ordinary).unwrap();
        let frame = encode_request(&ack(), &id, &Command::StartTurn(turn.clone())).unwrap();
        let payload = frame.len() - 4;
        assert!(payload > generated::MAX_INPUT_BYTES * encoded_bytes);
        assert!(payload <= generated::MAX_TURN_PAYLOAD);
        turn.input.push('x');
        assert!(encode_request(&ack(), &id, &Command::StartTurn(turn)).is_err());
    }
    let invalid = br#"{"tree_id":"11111111111111111111111111111111","workspace":"work","driver":"codex","model":"p/m","body":"\uD800"}"#;
    assert!(serde_json::from_slice::<PrepareHandoffParams>(invalid).is_err());
}

#[test]
fn corrections_are_bounded_and_errors_are_safe() {
    let mut update = json!({"workspace":"work","tree_id":TREE,"base_head_seq":"9","ref":"1:7:1","op":"correct","text":"x".repeat(4096)});
    let valid = |v: &Value| {
        serde_json::from_value::<UpdateSharedContextParams>(v.clone())
            .unwrap()
            .validate()
            .is_ok()
    };
    assert!(valid(&update));
    update["text"] = json!("中".repeat(1366));
    assert!(!valid(&update));
    update["text"] = json!(" ");
    assert!(!valid(&update));
    update["op"] = json!("withdraw");
    assert!(!valid(&update));
    update.as_object_mut().unwrap().remove("text");
    assert!(valid(&update));
    for code in [
        "context_withdrawn",
        "handoff_resume_unverified",
        "invalid_shared_context",
        "head_conflict",
    ] {
        let err = shared_error(BridgeError::local(code, "private"));
        assert_eq!(err.code, code);
        assert!(err.detail.is_none());
    }
    assert_eq!(
        shared_error(BridgeError::local("private", "secret")).code,
        "command_failed"
    );
}
