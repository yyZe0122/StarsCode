use super::*;

fn reply(value: &Value) -> BridgeResult<Reply> {
    let Frame::Result(_, reply) = parse(&json!({"kind":"result","request_id":"r","value":value}))?
    else {
        panic!("expected result")
    };
    Ok(*reply)
}

fn command_failure(failure: &Value) -> BridgeResult<Frame> {
    parse(&json!({"kind":"error","request_id":"r","code":"command_failed","failure":failure}))
}

#[test]
fn failure_codes_bind_category_source_stage_and_retryability() {
    for (category, code, source, stage, retryable) in [
        ("config", "config_invalid", "config", "resolve", false),
        (
            "executable",
            "executable_missing",
            "agentenv",
            "launch",
            false,
        ),
        (
            "runtime_directory",
            "runtime_directory_error",
            "agentenv",
            "launch",
            false,
        ),
        ("version", "version_mismatch", "codex", "initialize", false),
        (
            "authentication",
            "not_authenticated",
            "claude",
            "initialize",
            false,
        ),
        ("permission", "permission_denied", "acp", "admission", false),
        ("driver", "turn_failed", "antigravity", "turn", false),
        ("network", "dns", "http", "request", true),
        ("proxy", "proxy_connect", "http", "request", false),
        ("rate_limit", "stream_rate_limit", "http", "stream", true),
        ("quota", "stream_quota", "http", "stream", false),
        ("upstream", "stream_upstream", "http", "stream", true),
        (
            "invalid_request",
            "invalid_request",
            "http",
            "request",
            false,
        ),
        ("unclassified", "command_failed", "core", "command", false),
    ] {
        let failure = json!({"category":category,"code":code,"source":source,
            "stage":stage,"retryable":retryable});
        let Frame::Error(error) = command_failure(&failure).unwrap() else {
            panic!("expected error")
        };
        assert_eq!(serde_json::to_value(error.failure).unwrap(), failure);
        for (field, value) in [
            ("code", json!("unknown_code")),
            ("category", json!("other")),
            (
                "source",
                json!(if source == "http" { "core" } else { "http" }),
            ),
            (
                "stage",
                json!(if stage == "turn" { "request" } else { "turn" }),
            ),
            ("retryable", json!(!retryable)),
            ("detail", json!("unexpected")),
        ] {
            let mut bad = failure.clone();
            bad[field] = value;
            assert!(command_failure(&bad).is_err(), "{bad}");
        }
    }
}

#[test]
fn failure_details_are_bounded_and_specific_to_the_code() {
    let check = |failure: Value, invalid: &[(&str, Value)]| {
        command_failure(&failure).unwrap();
        for (key, value) in invalid {
            let mut bad = failure.clone();
            bad[*key] = value.clone();
            assert!(command_failure(&bad).is_err(), "{bad}");
        }
    };
    let mut config = json!({"category":"config","code":"invalid_json","source":"config",
        "stage":"parse","retryable":false,"file":"agent.json","offset":1048577});
    check(
        config.clone(),
        &[
            ("file", json!("env")),
            ("offset", json!(0)),
            ("offset", json!(1048578)),
            ("offset", json!(null)),
            ("http_status", json!(400)),
        ],
    );
    config.as_object_mut().unwrap().remove("offset");
    assert!(command_failure(&config).is_err());

    check(
        json!({"category":"authentication","code":"rpc_authentication","source":"acp",
        "stage":"rpc","retryable":false,"rpc_code":-32000}),
        &[
            ("rpc_code", json!(-32001)),
            ("source", json!("codex")),
            ("exit_code", json!(1)),
        ],
    );
    check(
        json!({"category":"driver","code":"process_exit","source":"codex",
        "stage":"process","retryable":false,"exit_code":1}),
        &[
            ("code", json!("process_start")),
            ("rpc_code", json!(-32000)),
            ("file", json!("agent.json")),
        ],
    );
    check(
        json!({"category":"rate_limit","code":"http_rate_limit","source":"http",
        "stage":"response","retryable":true,"http_status":429,"retry_after_seconds":1}),
        &[
            ("http_status", json!(503)),
            ("retry_after_seconds", json!(0)),
            ("category", json!("quota")),
        ],
    );
    check(
        json!({"category":"upstream","code":"http_upstream","source":"http",
        "stage":"response","retryable":true,"http_status":503,"retry_after_seconds":86400}),
        &[
            ("http_status", json!(500)),
            ("retry_after_seconds", json!(86401)),
        ],
    );
}

#[test]
fn quota_keeps_unknown_and_zero_and_checks_product_specific_resets() {
    const AT: &str = "2026-01-02T03:04:05Z";
    for (product, allowed, forbidden) in [
        ("codex", "resets_at", "reset_time"),
        ("antigravity", "reset_time", "resets_at"),
    ] {
        let mut bucket = json!({"window":"primary","label":"Daily","bucket_id":"daily"});
        bucket[allowed] = json!(AT);
        let report = |bucket: &Value| {
            reply(&json!({"official_quota_read":{
                "provider_id":"work","saved_revision":"a".repeat(64),"checked_at":AT,
                "product":product,"state":"ok","groups":[{"group_name":"Main","buckets":[bucket]}]
            }}))
        };
        assert!(report(&bucket).is_err(), "missing remaining_percent");
        for percent in [json!(null), json!(0.0), json!(100.0)] {
            bucket["remaining_percent"] = percent;
            let Reply::OfficialQuotaRead(decoded) = report(&bucket).unwrap() else {
                panic!("expected quota")
            };
            assert_eq!(
                serde_json::to_value(&decoded.groups[0].buckets[0]).unwrap(),
                bucket
            );
        }
        for percent in [-0.1, 100.1] {
            bucket["remaining_percent"] = json!(percent);
            assert!(report(&bucket).is_err(), "{bucket}");
        }
        bucket["remaining_percent"] = json!(50);
        bucket[forbidden] = json!(AT);
        assert!(report(&bucket).is_err(), "{bucket}");
        bucket.as_object_mut().unwrap().remove(allowed);
        assert!(report(&bucket).is_err(), "{bucket}");
    }
    let mut value = json!({"official_quota_read":{
        "provider_id":"work","saved_revision":"a".repeat(64),"checked_at":AT,
        "product":"claude","state":"unsupported","groups":[]
    }});
    reply(&value).unwrap();
    value["official_quota_read"]["groups"] = json!([{"group_name":"Main","buckets":[]}]);
    assert!(reply(&value).is_err());
}

#[test]
fn successful_acp_inspection_allows_absent_or_empty_reason_only() {
    let mut value = json!({"acp_inspect":{
        "provider_id":"work","expected_revision":"a".repeat(64),
        "state":"ok","protocol_version":1,"options":[],"capabilities":{
            "load":false,"resume":false,"list":false,"close":false,"delete":false,
            "options":false,"title":false,"system_prompt":false,"override":false,
            "additional_directories":false,"image":false,"audio":false,
            "embedded_context":false,"http":false,"sse":false,"logout":false
        }
    }});
    reply(&value).unwrap();
    value["acp_inspect"]["reason"] = json!("");
    reply(&value).unwrap();
    for reason in [json!(null), json!("command_failed")] {
        value["acp_inspect"]["reason"] = reason;
        assert!(reply(&value).is_err());
    }
}

fn model_usage() -> Value {
    json!({"partial":false,"model_usage":[{
        "provider_id":"work","model_ref":"work/m","model_id":"m","purpose":"chat",
        "calls":"1","usage_reported_calls":"1","cache_sample_calls":"0",
        "cache_sample_read_tokens":"0","cache_sample_denominator_tokens":"0",
        "uncached_input_tokens":null,"cache_read_tokens":null,"cache_write_tokens":null,
        "output_tokens":null,"reasoning_tokens":null,"total_tokens":null,
        "costs_micros":{"USD":"10"}
    }]})
}

#[test]
fn model_usage_requires_all_six_nullable_decimal_counters() {
    for key in [
        "uncached_input_tokens",
        "cache_read_tokens",
        "cache_write_tokens",
        "output_tokens",
        "reasoning_tokens",
        "total_tokens",
    ] {
        let mut page = model_usage();
        page["model_usage"][0].as_object_mut().unwrap().remove(key);
        assert!(reply(&page).is_err(), "missing {key}");
        for counter in [json!(null), json!("0"), json!("9223372036854775807")] {
            page["model_usage"][0][key] = counter;
            let Reply::ModelUsage(decoded) = reply(&page).unwrap() else {
                panic!("expected model usage")
            };
            assert_eq!(serde_json::to_value(decoded).unwrap(), page);
        }
        for invalid in [
            json!(0),
            json!(""),
            json!("-1"),
            json!("01"),
            json!("1.5"),
            json!("9223372036854775808"),
        ] {
            page["model_usage"][0][key] = invalid;
            assert!(reply(&page).is_err(), "{page}");
        }
    }
}

#[test]
fn model_usage_checks_currency_workspace_order_and_request_filters() {
    let mut page = model_usage();
    let a = "a".repeat(64);
    let b = "b".repeat(64);
    for invalid in [json!([]), json!([b, a]), json!([a, a])] {
        page["workspace_keys"] = invalid;
        assert!(reply(&page).is_err(), "{page}");
    }
    page["workspace_keys"] = json!([a, b]);
    let both = reply(&page).unwrap();
    page["workspace_keys"] = json!([a]);
    let one = reply(&page).unwrap();
    let command = |params| {
        let command = Command::ModelUsage(serde_json::from_value(params).unwrap());
        command.validate(None).unwrap();
        command
    };
    let mut filters = json!({"provider_id":"work","model_id":"m","purpose":"chat"});
    assert!(command(filters.clone()).accepts(&both));
    filters["workspace_id"] = json!(a);
    let selected = command(filters.clone());
    assert!(selected.accepts(&one));
    assert!(!selected.accepts(&both));
    for (key, value) in [
        ("workspace_id", json!(b)),
        ("provider_id", json!("other")),
        ("model_id", json!("other")),
        ("purpose", json!("workflow")),
    ] {
        let mut changed = filters.clone();
        changed[key] = value;
        assert!(!command(changed).accepts(&one), "{key}");
    }
    for currency in ["US", "USDD", "Usd", "US1"] {
        page["model_usage"][0]["costs_micros"] = json!({(currency):"10"});
        assert!(reply(&page).is_err(), "{currency}");
    }
}

fn git_summary() -> Value {
    json!({"workspace_git_summary":{
        "head_state":"unborn","additions":0,"deletions":0,"untracked_count":0,
        "incomplete":false,"incomplete_reasons":[],"subrepos":[]
    }})
}

#[test]
fn git_head_state_requires_the_exact_branch_and_sha_fields() {
    for (branch, sha, expected) in [
        (true, true, Some("branch")),
        (false, true, Some("detached")),
        (false, false, Some("unborn")),
        (true, false, None),
    ] {
        let mut page = git_summary();
        if branch {
            page["workspace_git_summary"]["branch"] = json!("main");
        }
        if sha {
            page["workspace_git_summary"]["short_sha"] = json!("a1b2c3d");
        }
        for state in ["branch", "detached", "unborn"] {
            page["workspace_git_summary"]["head_state"] = json!(state);
            assert_eq!(reply(&page).is_ok(), expected == Some(state), "{page}");
        }
    }
}

#[test]
fn git_incomplete_requires_unique_reasons_and_subrepo_limit_is_parent_only() {
    let mut page = git_summary();
    page["workspace_git_summary"]["incomplete"] = json!(true);
    assert!(reply(&page).is_err());
    page["workspace_git_summary"]["incomplete_reasons"] = json!(["binary", "binary"]);
    assert!(reply(&page).is_err());
    page["workspace_git_summary"]["incomplete_reasons"] = json!(["subrepo_limit"]);
    page["workspace_git_summary"]["subrepos"] = json!([{
        "path":"lib","head_state":"unborn","additions":0,"deletions":0,"untracked_count":0,
        "incomplete":true,"incomplete_reasons":["binary"]
    }]);
    reply(&page).unwrap();
    page["workspace_git_summary"]["incomplete"] = json!(false);
    assert!(reply(&page).is_err());
    page["workspace_git_summary"]["incomplete"] = json!(true);
    page["workspace_git_summary"]["subrepos"][0]["incomplete_reasons"] = json!(["subrepo_limit"]);
    assert!(reply(&page).is_err());
}
