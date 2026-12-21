use super::*;

fn gated(value: &Value) {
    let mut ack = verify_ack(Ack {
        major: MAJOR,
        minor: MINOR,
        mode: Mode::Persistent,
        instance_id: INSTANCE.parse().unwrap(),
        capabilities: vec!["core".into()],
    })
    .unwrap();
    let frame = parse(value).unwrap();
    assert!(frame.check_tool_calls(&ack).is_err());
    ack.tool_call_sequences = true;
    frame.check_tool_calls(&ack).unwrap();
}

#[test]
fn live_tool_call_sequences_are_canonical_and_closed_to_private_fields() {
    let mut start = event(json!({
        "run_id":INSTANCE, "event":{"type":"tool_start","tool":"read","tool_call_seq":"9007199254740993"}
    }));
    start["event"]["type"] = json!("driver.event");
    gated(&start);
    let mut end = start.clone();
    end["event"]["seq"] = json!("9007199254740994");
    end["event"]["payload"]["event"]["type"] = json!("tool_end");
    gated(&end);
    gated(
        &json!({"kind":"events_batch","subscription_id":"batch","tree_id":TREE,
        "events":[start["event"],end["event"]]}),
    );

    for value in [
        json!(null),
        json!(9007199254740993u64),
        json!("0"),
        json!("01"),
        json!("+3"),
        json!("9007199254740992"),
        json!("9223372036854775808"),
    ] {
        let mut invalid = start.clone();
        invalid["event"]["payload"]["event"]["tool_call_seq"] = value;
        assert!(parse(&invalid).is_err());
    }
    for (key, value) in [
        ("tool", ""),
        ("type", "delta"),
        ("tool_call_id", "private-id"),
        ("arguments", "private-args"),
        ("Tool_Call_Seq", "private-id"),
    ] {
        let mut invalid = start.clone();
        invalid["event"]["payload"]["event"][key] = json!(value);
        let error = parse(&invalid).err().unwrap();
        assert!(!error.to_string().contains("private"));
    }
    let mut child = end.clone();
    child["event"]["payload"]["event"]["task_id"] = json!(INSTANCE);
    assert!(parse(&child).is_err());
    child["event"]["payload"]["admission_seq"] = json!("5");
    assert!(parse(&child).is_err());
    child["event"]["payload"]["admission_seq"] = json!(9007199254740993u64);
    assert!(parse(&child).is_err());
    child["event"]["payload"]["admission_seq"] = json!(5);
    gated(&child);
    end["event"]["payload"]["event"]["tool_call_seq"] = json!("9007199254740994");
    assert!(parse(&end).is_err());
    start["event"]["payload"]["event"]
        .as_object_mut()
        .unwrap()
        .remove("tool_call_seq");
    assert!(parse(&start).is_ok());
}

#[test]
fn tool_call_history_preserves_interleaving_and_rejects_duplicate_or_crossed_results() {
    for method in ["root_history", "task_history", "root_turn_items"] {
        let process = method == "root_turn_items";
        let key = if process { "items" } else { "records" };
        let mut page = if process {
            json!({"tree_id":TREE,"head_seq":"9","run_id":INSTANCE,"section":"process","start_seq":"1","eof":true})
        } else {
            json!({"tree_id":TREE,"head_seq":"9","has_more":false,"next_before_seq":"1","next_after_seq":"9"})
        };
        if method == "task_history" {
            page["task_id"] = json!(INSTANCE);
        }
        let mut records = vec![];
        for (kind, call) in [
            ("tool_start", "4"),
            ("tool_start", "5"),
            ("tool_progress", "4"),
            ("tool_end", "5"),
            ("tool_end", "4"),
        ] {
            let seq = (4 + records.len()).to_string();
            let mut item =
                json!({"type":kind,"tool":"read","tool_call_seq":call,"at":"2026-01-02T03:04:05Z"});
            if process {
                item["first_seq"] = json!(seq);
                item["last_seq"] = json!(seq);
                item["item_index"] = json!(records.len().to_string());
                item["offset"] = json!("0");
                item["text_bytes"] = json!("0");
            } else {
                item["run_id"] = json!(INSTANCE);
                item["seq"] = json!(seq);
                if method == "task_history" {
                    item["admission_seq"] = json!("1");
                }
            }
            records.push(item);
        }
        page[key] = json!(records);
        let mut frame = json!({"kind":"result","request_id":"history","value":{(method):page}});
        gated(&frame);
        for (field, value) in [
            ("tool_call_seq", "5"),
            ("tool_call_seq", "1"),
            ("tool_call_seq", "6"),
            ("tool_call_seq", "0"),
            ("tool", "write"),
            ("tool_call_id", "private"),
        ] {
            let mut invalid = frame.clone();
            invalid["value"][method][key][4][field] = json!(value);
            assert!(parse(&invalid).is_err(), "{method} {field}={value}");
        }
        for item in frame["value"][method][key].as_array_mut().unwrap() {
            item.as_object_mut().unwrap().remove("tool_call_seq");
        }
        assert!(parse(&frame).is_ok());
    }
}
