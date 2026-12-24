use super::*;

const ID: &str = "5d09eff3b7755385d1093ca5c83561d7";

#[test]
fn runtime_reasons_stay_on_failed_turns() {
    let protocol = json!({"source":"codex","category":"driver","code":"protocol_invalid",
        "stage":"protocol","retryable":false,"runtime_reason":"tool_input"});
    let decode = |f: &Value| serde_json::from_str::<Failure<false, true>>(&f.to_string());
    let row = json!({"seq":"1","at":"2026-01-02T03:04:05Z","level":"warn",
        "component":"core","operation":"turn_finish","result":"failed","failure":protocol});
    let log = |r: &Value| serde_json::from_str::<LogEntry>(&r.to_string());
    let live = |kind: &str, payload: Value| {
        let mut frame = event(payload);
        frame["event"]["type"] = json!(kind);
        parse(&frame)
    };
    let root = |f: &Value| json!({"run_id":INSTANCE,"state":"failed","failure":f});
    let child = |f: &Value| json!({"run_id":INSTANCE,"event":{"type":"task_end","state":"failed","task_id":INSTANCE},"failure":f});
    assert_eq!(json!(decode(&protocol).unwrap()), protocol);
    assert_eq!(json!(log(&row).unwrap()), row);
    assert!(live("run.finished", root(&protocol)).is_ok());
    assert!(live("driver.event", child(&protocol)).is_ok());
    assert!(live("task.state", root(&protocol)).is_err());
    assert!(serde_json::from_str::<Failure>(&protocol.to_string()).is_err());
    assert!(serde_json::from_str::<Failure<true>>(&protocol.to_string()).is_err());
    for (key, wrong) in [
        ("source", json!("claude")),
        ("stage", json!("rpc")),
        ("check", json!("model_list")),
        ("runtime_reason", json!("workflow_supervision")),
        ("runtime_reason", json!("PRIVATE")),
        ("runtime_reason", Value::Null),
    ] {
        let mut bad = row.clone();
        bad["failure"][key] = wrong;
        assert!(decode(&bad["failure"]).is_err());
        assert!(log(&bad).is_err());
        assert!(live("run.finished", root(&bad["failure"])).is_err());
    }
    for (key, wrong) in [
        ("operation", json!("model_route")),
        ("result", json!("cancelled")),
        ("attrs", json!({"driver":"claude"})),
    ] {
        let mut bad = row.clone();
        bad[key] = wrong;
        assert!(log(&bad).is_err());
    }
    let mut supervisor = row;
    supervisor["failure"] = json!({"source":"core","category":"unclassified",
        "code":"turn_unknown","stage":"turn","retryable":false,"runtime_reason":"workflow_supervision"});
    assert!(log(&supervisor).is_ok());
    assert!(live("run.finished", root(&supervisor["failure"])).is_ok());
    assert!(live("driver.event", child(&supervisor["failure"])).is_err());
    supervisor["task_id"] = json!(TREE);
    assert!(log(&supervisor).is_err());
}

#[test]
fn agent_failures_preserve_their_source_and_stage() {
    for (source, category, code, stage) in [
        ("codex", "config", "config_fallback", "initialize"),
        ("codex", "config", "config_policy_conflict", "initialize"),
        ("codex", "config", "config_unverified", "initialize"),
        ("claude", "driver", "session_reset", "protocol"),
        ("claude", "driver", "tool_deferred", "turn"),
    ] {
        let receipt = json!({"source":source, "category":category, "code":code,
            "stage":stage, "retryable":false});
        let decode = |value: Value| serde_json::from_str::<Failure>(&value.to_string());
        assert_eq!(json!(decode(receipt.clone()).unwrap()), receipt);
        let row = json!({"seq":"1","at":"2026-01-02T03:04:05Z","level":"warn",
            "component":"core","operation":"model_route","result":"failed","failure":receipt});
        let entry = serde_json::from_str::<LogEntry>(&row.to_string()).unwrap();
        assert_eq!(json!(entry), row);
        for (key, wrong) in [("source", "acp"), ("stage", "rpc"), ("check", "initialize")] {
            let mut bad = receipt.clone();
            bad[key] = json!(wrong);
            assert!(decode(bad).is_err());
        }
    }
}

#[test]
fn diagnostics_inspection_vector_and_scope() {
    let instance = INSTANCE.parse().unwrap();
    let ticket = "ticket-1.A:B".parse().unwrap();
    let id = |method| inspection_correlation_id(&instance, method, &ticket);
    assert_eq!(id("official_quota_read").unwrap().as_str(), ID);
    for op in [
        "provider_probe",
        "provider_models_discover",
        "preset_models_discover",
        "official_cli_check",
        "official_models_discover",
        "official_setup_check",
        "acp_inspect",
    ] {
        assert_ne!(id(op).unwrap().as_str(), ID);
    }
    for op in [
        "model_metadata_refresh",
        "official_account_read",
        "official_cli_update_preview",
        "official_cli_update_apply",
        "config_apply",
    ] {
        assert!(id(op).is_none());
    }
    assert!(
        parse(
            &json!({"kind":"error","code":"inspection_busy","request_id":ticket,
                          "correlation_id":ID})
        )
        .is_err()
    );
}

#[test]
fn diagnostics_quota_history_and_live_are_strict() {
    let old = json!({"seq":"1","at":"2026-01-02T03:04:05Z","level":"info",
        "component":"inspection","operation":"provider_probe","result":"ok"});
    let row = json!({"seq":"2","at":"2026-01-02T03:04:06Z","level":"warn",
        "component":"inspection","operation":"official_quota_read","result":"inspection_busy",
        "instance_id":INSTANCE,"duration_ms":0,"correlation_id":ID});
    let history = |entry: &Value| {
        json!({"head_seq":"2","floor_seq":"0","entries":[old,entry],"has_more":false,
               "ingress_dropped":0})
        .to_string()
    };
    let page: LogsPage = serde_json::from_str(&history(&row)).unwrap();
    assert!(page.matches(&LogsFilter::default(), &LogsQueryParams::default()));
    assert_eq!(json!(page.entries), json!([old, row]));
    let subscription_id = "sub".parse().unwrap();
    let push = LogsPush::LogEntry {
        subscription_id,
        entry: serde_json::from_str(&row.to_string()).unwrap(),
    };
    assert!(push.follows(
        &INSTANCE.parse().unwrap(),
        &"sub".parse().unwrap(),
        &LogsFilter::default(),
        1.try_into().unwrap()
    ));
    assert_eq!(json!(push)["entry"], row);
    for result in [
        "ok",
        "failed",
        "cancelled",
        "deadline_exceeded",
        "unknown_provider",
        "core_closing",
        "inspection_busy",
        "config_conflict",
        "config_invalid",
        "config_unsafe",
        "config_io_error",
        "unsupported",
        "response_invalid",
        "response_too_large",
        "auth_required",
        "forbidden",
        "remote_unavailable",
    ] {
        let mut entry = row.clone();
        entry["result"] = json!(result);
        assert!(
            serde_json::from_str::<LogEntry>(&entry.to_string()).is_ok(),
            "{result}"
        );
    }
    let reject = |entry: Value| {
        assert!(serde_json::from_str::<LogEntry>(&entry.to_string()).is_err());
        assert!(serde_json::from_str::<LogsPage>(&history(&entry)).is_err());
    };
    for value in [
        Value::Null,
        json!(""),
        json!("private"),
        json!(ID.to_uppercase()),
        json!(&ID[1..]),
        json!(format!("{ID}a")),
        json!(123),
    ] {
        let mut entry = row.clone();
        entry["correlation_id"] = value;
        reject(entry);
    }
    for (field, value) in [
        ("operation", json!("official_account_read")),
        ("result", json!("cache_write_failed")),
        ("result", json!("command_failed")),
        ("request_id", json!("private")),
        ("duration_ms", json!(-1)),
    ] {
        let mut entry = row.clone();
        entry[field] = value;
        reject(entry);
    }
    let mut unrelated = row.clone();
    unrelated["component"] = json!("config");
    unrelated["operation"] = json!("config_apply");
    unrelated["result"] = json!("ok");
    reject(unrelated);
    let duplicate = row
        .to_string()
        .replacen('{', &format!("{{\"correlation_id\":\"{ID}\","), 1);
    assert!(serde_json::from_str::<LogEntry>(&duplicate).is_err());
    let exact = row.to_string();
    let padded = |n| exact.replacen('{', &format!("{{{}", " ".repeat(n - exact.len())), 1);
    assert!(serde_json::from_str::<LogEntry>(&padded(4095)).is_ok());
    assert!(serde_json::from_str::<LogEntry>(&padded(4096)).is_err());
}
