use super::*;
use crate::endpoint::FixtureCorePair;
use crate::{
    ApprovalDecision, ApprovalParams, Capability, InteractionKind, InteractionParams,
    QuestionParams, RootHistoryParams, RootView, RunState, Sequence, SubscribeParams,
    SubscriptionFrame, SubscriptionMode,
};
use sha2::{Digest, Sha256};
use std::fs;
use std::os::windows::io::{AsRawHandle, FromRawHandle, OwnedHandle};
use std::os::windows::process::CommandExt;
use std::path::{Path, PathBuf};
use std::process::Command;
use tokio::io::{AsyncBufReadExt, BufReader};
use tokio::net::{TcpListener, TcpStream};
use windows_sys::Win32::Storage::FileSystem::SYNCHRONIZE;
use windows_sys::Win32::System::Threading::{
    CREATE_NO_WINDOW, OpenProcess, PROCESS_QUERY_LIMITED_INFORMATION, PROCESS_TERMINATE,
    QueryFullProcessImageNameW, TerminateProcess, WaitForSingleObject,
};

struct CoreProcess(OwnedHandle);

impl CoreProcess {
    fn verified(pid: u32, executable: &Path) -> Self {
        // Only stop the process serving the fixture pipe after its executable
        // is verified against the temporary binary built by this test.
        let handle = unsafe {
            OpenProcess(
                PROCESS_QUERY_LIMITED_INFORMATION | PROCESS_TERMINATE | SYNCHRONIZE,
                0,
                pid,
            )
        };
        assert!(!handle.is_null(), "{}", io::Error::last_os_error());
        let handle = unsafe { OwnedHandle::from_raw_handle(handle) };
        let mut image = vec![0_u16; 32768];
        let mut len = image.len() as u32;
        let ok = unsafe {
            QueryFullProcessImageNameW(handle.as_raw_handle(), 0, image.as_mut_ptr(), &mut len)
        };
        assert_ne!(ok, 0, "{}", io::Error::last_os_error());
        let image = String::from_utf16(&image[..len as usize]).unwrap();
        assert_eq!(
            fs::canonicalize(image).unwrap(),
            fs::canonicalize(executable).unwrap()
        );
        Self(handle)
    }
}

impl Drop for CoreProcess {
    fn drop(&mut self) {
        unsafe {
            TerminateProcess(self.0.as_raw_handle(), 0);
            WaitForSingleObject(self.0.as_raw_handle(), 5000);
        }
    }
}

fn compile_go(directory: &Path, name: &str, package: &str) -> PathBuf {
    let executable = directory.join(name);
    let repo = Path::new(env!("CARGO_MANIFEST_DIR")).join("../..");
    let compiled = Command::new("go")
        .args(["build", "-mod=readonly", "-trimpath", "-o"])
        .arg(&executable)
        .arg(package)
        .current_dir(repo)
        .env("CGO_ENABLED", "0")
        .env("GOTOOLCHAIN", "local")
        .env("GOPROXY", "off")
        .env("GOSUMDB", "off")
        .creation_flags(CREATE_NO_WINDOW)
        .output()
        .expect("Go must be available on PATH");
    assert!(
        compiled.status.success(),
        "go build: {}",
        String::from_utf8_lossy(&compiled.stderr)
    );
    executable
}

async fn read_http(provider: &TcpListener) -> (TcpStream, Value) {
    within(async {
        loop {
            let (socket, _) = provider.accept().await.unwrap();
            let mut socket = BufReader::new(socket);
            let mut first = String::new();
            socket.read_line(&mut first).await.unwrap();
            let mut len = None;
            loop {
                let mut header = String::new();
                assert_ne!(socket.read_line(&mut header).await.unwrap(), 0);
                if header == "\r\n" {
                    break;
                }
                if let Some((key, value)) = header.split_once(':')
                    && key.eq_ignore_ascii_case("content-length")
                {
                    len = Some(value.trim().parse::<usize>().unwrap());
                }
            }
            if first == "GET / HTTP/1.1\r\n" {
                socket
                    .get_mut()
                    .write_all(
                        b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
                    )
                    .await
                    .unwrap();
                continue;
            }
            assert!(first.starts_with("POST /v1/chat/completions "), "{first}");
            let mut body = vec![0; len.expect("content length")];
            socket.read_exact(&mut body).await.unwrap();
            return (socket.into_inner(), serde_json::from_slice(&body).unwrap());
        }
    })
    .await
}

async fn provide_pending_question(mut socket: TcpStream) -> String {
    within(async {
        socket
            .write_all(
                b"HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nConnection: close\r\n\r\n",
            )
            .await
            .unwrap();
        let mut reply = String::new();
        for seq in 0..80 {
            let text = format!("中文{seq} {}", "x".repeat(18 * 1024));
            reply.push_str(&text);
            let delta = json!({"choices":[{"index":0,"delta":{"content":text}}]});
            socket
                .write_all(format!("data: {delta}\n\n").as_bytes())
                .await
                .unwrap();
        }
        let call = json!({"choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[
            {"index":0,"id":"fixture-question","type":"function","function":{
                "name":"ask_user","arguments":r#"{"question":"请确认下一步"}"#
            }}
        ]}}]});
        socket
            .write_all(format!("data: {call}\n\ndata: [DONE]\n\n").as_bytes())
            .await
            .unwrap();
        reply
    })
    .await
}

async fn eventually_view(
    bridge: &Bridge,
    params: RootViewParams,
    ready: impl Fn(&RootView) -> bool,
) -> RootView {
    within(async {
        loop {
            let view = bridge.root_view(params.clone()).await.unwrap();
            if ready(&view) {
                return view;
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
    })
    .await
}

async fn proxy_handshake(
    front: &mut NamedPipeServer,
    back: &mut (impl AsyncRead + AsyncWrite + Unpin),
) {
    within(front.connect()).await.unwrap();
    let hello = read_bytes(front).await;
    back.write_all(&hello[..1]).await.unwrap();
    back.write_all(&hello[1..]).await.unwrap();
    let ack = read_bytes(back).await;
    front.write_all(&ack[..3]).await.unwrap();
    front.write_all(&ack[3..]).await.unwrap();
    for method in ["handoff_capabilities", "tool_call_capabilities"] {
        let query = read_bytes(front).await;
        assert_eq!(body(&query)["method"], method);
        back.write_all(&query).await.unwrap();
        front.write_all(&read_bytes(back).await).await.unwrap();
    }
}

/// Let the real Go server store its first receipt, drop it on the front pipe,
/// and compare the full replay plus both replies across Go connections.
async fn drop_go_receipt<T>(
    back: &Endpoint,
    method: &str,
    call: impl AsyncFnOnce(&Bridge) -> T,
) -> (T, Value) {
    let proxy = Fixture::new();
    let bridge = proxy.bridge();
    let mut front = proxy.server(true);
    let mut go = back.dial().await.unwrap();
    let (connected, ()) = tokio::join!(
        within(bridge.connect()),
        proxy_handshake(&mut front, &mut go)
    );
    connected.unwrap();
    let peer = async {
        let bytes = read_bytes(&mut front).await;
        assert_eq!(body(&bytes)["method"], method);
        go.write_all(&bytes[..5]).await.unwrap();
        go.write_all(&bytes[5..]).await.unwrap();
        let receipt = read_bytes(&mut go).await;
        let mut retry = proxy.server(false);
        drop(front);
        drop(go);
        let mut retry_go = back.dial().await.unwrap();
        proxy_handshake(&mut retry, &mut retry_go).await;
        let replay = read_bytes(&mut retry).await;
        assert_eq!(replay, bytes, "{method} changed the wire request");
        retry_go.write_all(&replay).await.unwrap();
        let recovered = read_bytes(&mut retry_go).await;
        assert_eq!(recovered, receipt, "{method} changed the Go receipt");
        retry.write_all(&recovered).await.unwrap();
        (retry, body(&receipt))
    };
    let (result, (_keep_open, receipt)) = tokio::join!(within(call(&bridge)), peer);
    (result, receipt)
}

async fn verify_go_framing(
    endpoint: &Endpoint,
    instance: &CoreId,
    params: &RootViewParams,
    run_id: &CoreId,
    head: Sequence,
) {
    let mut pipe = endpoint.dial().await.unwrap();
    send(&mut pipe, json!({"kind":"hello","major":2,"minor":0,"capabilities":["core"]})).await;
    let ack = read_json(&mut pipe).await;
    assert_eq!(ack["instance_id"], instance.as_str());

    let root_view = json!({"kind":"request","method":"root_view","instance_id":instance,"request_id":"max-payload",
        "params":params});
    let mut maximum = wire::encode(&root_view).unwrap();
    maximum.resize(4 + wire::MAX_PAYLOAD, b' ');
    maximum[..4].copy_from_slice(&(wire::MAX_PAYLOAD as u32).to_be_bytes());
    let big_cursor = wire::encode(
        &json!({"kind":"request","method":"root_history","instance_id":instance,
        "request_id":"big-cursor","params":{"workspace":params.workspace,"tree_id":params.tree_id,
            "head_seq":"9007199254740993","run_id":run_id}}),
    )
    .unwrap();
    pipe.write_all(&maximum[..3]).await.unwrap();
    pipe.write_all(&[maximum[3..].to_vec(), big_cursor].concat())
        .await
        .unwrap();
    let a = read_json(&mut pipe).await;
    let b = read_json(&mut pipe).await;
    let (root, cursor) = if a["request_id"] == "max-payload" {
        (a, b)
    } else {
        (b, a)
    };
    assert_eq!(root["kind"], "result");
    assert_eq!(root["value"]["root_view"]["run_id"], run_id.as_str());
    assert_eq!(cursor["request_id"], "big-cursor");
    assert_eq!(cursor["code"], "invalid_cursor");

    send(
        &mut pipe,
        json!({"kind":"request","method":"root_history","instance_id":instance,
        "request_id":"x".repeat(64),"params":{"workspace":params.workspace,"tree_id":params.tree_id,
            "head_seq":head,"run_id":run_id,"after_seq":"0"}}),
    )
    .await;
    let mut history = read_bytes(&mut pipe).await;
    assert!(
        matches!(wire::decode(&history[4..]), Ok(wire::Frame::Result(_, reply))
        if matches!(&*reply, wire::Reply::RootHistory(page) if page.has_more))
    );
    assert!((wire::MAX_PAYLOAD - 20 * 1024..=wire::MAX_PAYLOAD).contains(&history.len()));
    // Preserve the Go result's fields while varying the received frame size
    // at the exact all-bytes boundary, including JSON whitespace.
    history.resize(wire::MAX_PAYLOAD, b' ');
    history[..4].copy_from_slice(&((wire::MAX_PAYLOAD - 4) as u32).to_be_bytes());
    assert!(wire::read_ready(&mut history.as_slice()).await.is_ok());
    history.push(b' ');
    history[..4].copy_from_slice(&((wire::MAX_PAYLOAD - 3) as u32).to_be_bytes());
    assert!(wire::read_ready(&mut history.as_slice()).await.is_err());
}

async fn verify_go_templates(bridge: &Bridge, instance: &CoreId) {
    const NAME: &str = "模板 <x> & \u{2028}\u{2029}";
    let save_role = async |kind: &str| {
        let target = json!({"scope":"global","profile_id":kind});
        let mut save = target.clone();
        save["expected_revision"] = json!("absent");
        save["profile"] = json!({
            "schema_version":1,"profile_id":kind,"display_name":NAME,"state":"active",
            "kind":kind,"role":"general","initial_prompt":"一\r\n二\r\r\n三 <&>",
            "binding":{"slot":"default"},"mode":"agent","worktree":"inherit",
            "permission_ceiling":["task","file_write"],"input_modalities":["text","image"]
        });
        let params = serde_json::from_str(&save.to_string()).unwrap();
        assert_eq!(serde_json::to_value(&params).unwrap(), save);
        let ticket = bridge.reserve_profile_write("profile_save", instance).unwrap();
        let receipt = bridge.profile_save(ticket, params).await.unwrap();
        let detail = bridge.profile_get(serde_json::from_value(target).unwrap()).await.unwrap();
        assert_eq!(detail.revision.as_str(), receipt.revision.as_str());
        let role = json!(detail.profile);
        assert_eq!(role["display_name"], NAME);
        assert_eq!(role["initial_prompt"], "一\n二\n三 <&>");
        assert_eq!(role["permission_ceiling"], json!(["file_write","task"]));
        assert_eq!(role["input_modalities"], json!(["image","text"]));
        assert_eq!(role["output_modalities"], json!(["text"]));
        json!({"scope":receipt.scope,"profile_id":receipt.profile_id,"revision":receipt.revision})
    };
    let star = save_role("star").await;
    let planet = save_role("planet").await;
    let target = json!({"scope":"global","workflow_id":"flow"});
    let mut save = target.clone();
    save["expected_revision"] = json!("absent");
    save["workflow"] = json!({
        "schema_version":1,"workflow_id":"flow","display_name":NAME,"state":"active",
        "nodes":[
            {"node_id":"z","kind":"planet","profile_ref":planet},
            {"node_id":"star","kind":"star","profile_ref":star},
            {"node_id":"a","kind":"planet","profile_ref":planet,"outputs":[
                {"port_id":"z","type_id":"doc","modality":"text"},
                {"port_id":"a","type_id":"doc","modality":"text"}
            ]}
        ],
        "edges":[
            {"edge_id":"z","kind":"delegate","from":"star","to":"z"},
            {"edge_id":"a","kind":"delegate","from":"star","to":"a"}
        ],
        "terminal_ids":["z","a"],
        "limits":{"default_node_retries":2,"max_reworks_per_edge":0,"max_total_attempts":16}
    });
    let params = serde_json::from_str(&save.to_string()).unwrap();
    assert_eq!(serde_json::to_value(&params).unwrap(), save);
    let ticket = bridge.reserve_workflow_write("workflow_save", instance).unwrap();
    let receipt = bridge.workflow_save(ticket, params).await.unwrap();
    let detail = bridge.workflow_get(serde_json::from_value(target).unwrap()).await.unwrap();
    assert_eq!(detail.revision.as_str(), receipt.revision.as_str());
    let graph = json!(detail.workflow);
    assert_eq!(graph["display_name"], NAME);
    assert_eq!(graph["nodes"][0]["node_id"], "a");
    assert_eq!(graph["nodes"][0]["profile_ref"], planet);
    assert_eq!(graph["nodes"][0]["required"], true);
    assert_eq!(graph["nodes"][0]["max_retries"], 2);
    assert_eq!(graph["nodes"][0]["outputs"][0]["port_id"], "a");
    assert_eq!(graph["edges"][0]["edge_id"], "a");
    assert_eq!(graph["terminal_ids"], json!(["a","z"]));
}

async fn verify_go_turns(bridge: &Bridge, workspace: &Fixture, view: &RootView, expected: &str) {
    let page = bridge.root_turns(crate::RootTurnsParams {
        workspace: workspace.workspace(), tree_id: view.tree_id.clone(), head_seq: view.head_seq,
        run_id: Some(view.run_id.clone()), before_start_seq: None, limit: None,
        include_input: true, include_media: false,
    }).await.unwrap();
    let turn = &page.turns[0];
    assert!(turn.body_pending);
    assert_eq!(turn.input.as_ref().unwrap().text.as_deref(), Some("中文问题"));
    let mut params = crate::RootTurnItemsParams {
        workspace: workspace.workspace(), tree_id: view.tree_id.clone(), head_seq: view.head_seq,
        run_id: view.run_id.clone(), section: crate::TurnSection::Body,
        item_index: Sequence::ZERO, offset: Sequence::ZERO, include_input: false,
    };
    let mut body = String::new();
    loop {
        let part = bridge.root_turn_items(params.clone()).await.unwrap();
        assert_eq!(part.start_seq, turn.start_seq);
        for item in part.items {
            body.push_str(item.text.as_deref().unwrap());
        }
        if part.eof {
            break;
        }
        let next = part.next.unwrap();
        assert!((next.item_index, next.offset) > (params.item_index, params.offset));
        params.item_index = next.item_index;
        params.offset = next.offset;
    }
    assert!(body == expected);
}

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
#[ignore = "requires go build integration"]
async fn real_go_core_cold_election_framing_snapshot_history_and_write_receipts() {
    let build = tempfile::tempdir().unwrap();
    let executable = compile_go(build.path(), "starscode.exe", "./cmd/starscode");
    let pair = FixtureCorePair {
        directory: build.path().to_owned(),
        sha256: wire::types::lower_hex(&Sha256::digest(fs::read(&executable).unwrap())),
    };
    let config = Fixture::new();
    let workspace = Fixture::new();
    let provider = TcpListener::bind(("127.0.0.1", 0)).await.unwrap();
    fs::write(config.root.path().join("agent.json"), serde_json::to_vec(&json!({
        "model":"test/model","provider":{"test":{"protocol":"openai-chat","options":{
            "baseURL":format!("http://{}/v1", provider.local_addr().unwrap()),"apiKey":"offline-fixture"
        },"models":{"model":{"contextWindow":2000000}}}},
        "mcp":{"enabled":false,"servers":{"offline":{
            "type":"stdio","command":"missing-fixture","args":["argument-sentinel"],
            "env":{"TOKEN":"{env:MCP_FIXTURE_TOKEN}"},"deny_tools":["private_*"]
        }}},
        "chat":{"skills":{"enabled":false},"web":{"enabled":false},"compaction":{"enabled":false},
            "task":{"enabled":false}}
    })).unwrap()).unwrap();

    let path = config.root.path().to_str().unwrap();
    let junction = build.path().join("config-junction");
    let linked = Command::new("cmd.exe")
        .args(["/d", "/c", "mklink", "/J"])
        .arg(&junction)
        .arg(config.root.path())
        .creation_flags(CREATE_NO_WINDOW)
        .output()
        .unwrap();
    assert!(
        linked.status.success(),
        "create fixture junction: {linked:?}"
    );
    let a = Bridge::with_fixture_core(path, &executable, &pair).unwrap();
    let b = Bridge::with_fixture_core(junction.to_str().unwrap(), &executable, &pair).unwrap();
    let competing_client = tokio::task::spawn_blocking({
        let executable = executable.clone();
        let config = junction.clone();
        move || {
            Command::new(executable)
                .args(["cancel", TREE, RUN])
                .env("STARSCODE_HOME", config)
                .creation_flags(CREATE_NO_WINDOW)
                .output()
                .unwrap()
        }
    });
    let (a_open, b_open) = tokio::join!(within(a.connect()), within(b.connect()));
    let probe = config.ep.dial().await.unwrap();
    let pid = probe.fixture_server_pid();
    let _core = CoreProcess::verified(pid, &executable);
    drop(probe);
    let ack = a_open.unwrap();
    assert!(ack.tool_call_sequences);
    assert_eq!(b_open.unwrap().instance_id, ack.instance_id);
    assert_eq!(config.ep.dial().await.unwrap().fixture_server_pid(), pid);
    assert!(ack.supports(Capability::Core));
    assert!(ack.allows("root_worktree_create"));
    // The fixture workspace is an ordinary directory. Both read and write
    // rejections must stay on their private routes and keep paths out of errors.
    let branch_error = a
        .root_worktree_branches(&ack.instance_id, crate::RootWorktreeBranchesParams {
            project_root: workspace.workspace(),
        })
        .await
        .unwrap_err();
    assert_eq!(branch_error.code, "not_git_root");
    assert!(branch_error.detail.is_none());
    let cleanup_error = a
        .root_worktree_clean(&ack.instance_id, crate::RootWorktreeCleanParams {
            worktree_id: TREE.parse().unwrap(),
        })
        .await
        .unwrap_err();
    assert_eq!(cleanup_error.code, "storage_error");
    assert!(cleanup_error.detail.is_none());
    let go_client = within(competing_client).await.unwrap();
    assert!(!go_client.status.success());
    let diagnostic = String::from_utf8_lossy(&go_client.stderr);
    assert!(diagnostic.contains("not_found"), "{diagnostic}");

    let mut second_server = Command::new(&executable)
        .args(["core", "serve", "--config-dir"])
        .arg(&junction)
        .creation_flags(CREATE_NO_WINDOW)
        .spawn()
        .unwrap();
    let loser = timeout(Duration::from_secs(4), async {
        loop {
            if let Some(status) = second_server.try_wait().unwrap() {
                break status;
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
    })
    .await;
    if loser.is_err() {
        second_server.kill().unwrap();
        let _ = second_server.wait();
    }
    assert!(
        loser
            .expect("Go resolved the junction to a different pipe")
            .success()
    );

    within(verify_go_templates(&a, &ack.instance_id)).await;
    let (started, receipt) = drop_go_receipt(&config.ep, "start_turn", async |bridge| {
        let ticket = bridge.reserve_turn_start(&ack.instance_id)?;
        bridge.start_reserved_turn(ticket, workspace.start()).await
    })
    .await;
    let started = started.unwrap();
    assert_eq!(receipt["value"]["run_id"], started.run_id.as_str());
    // Verify the original write from a different connection using only its key.
    let stored = b
        .get_command_receipt(crate::GetCommandReceiptParams {
            origin_instance: ack.instance_id.clone(),
            request_id: receipt["request_id"].as_str().unwrap().parse().unwrap(),
            method: "start_turn".into(),
        })
        .await
        .unwrap()
        .command_receipt;
    assert_eq!(stored.state, crate::CommandReceiptState::Done);
    assert_eq!(serde_json::from_str::<Value>(&stored.reply.unwrap()).unwrap(), receipt);
    let target = RunParams {
        tree_id: started.tree_id.clone(),
        run_id: started.run_id.clone(),
    };
    let params = RootViewParams {
        tree_id: target.tree_id.clone(),
        workspace: workspace.workspace(),
    };
    let early = b.root_view(params.clone()).await.unwrap();
    let (socket, request) = read_http(&provider).await;
    assert!(
        request["messages"]
            .as_array()
            .unwrap()
            .iter()
            .any(|msg| msg["content"] == "中文问题")
    );
    let reply = provide_pending_question(socket).await;
    let waiting = eventually_view(&a, params.clone(), |view| !view.pending.is_empty()).await;
    assert_eq!(waiting.run_id, target.run_id);
    assert!(waiting.root_reply.text.starts_with("中文"));
    assert!(waiting.head_seq.get() > early.head_seq.get() + 64);
    // A second desktop connection can inspect this tree's original request
    // even with delegation disabled. The subscription below still starts
    // at this connection's earlier view and must end at the unchanged head.
    let requests = within(b.read_task_notebook(
        &ack.instance_id,
        crate::ReadTaskNotebookParams {
            workspace: workspace.workspace(),
            tree_id: target.tree_id.clone(),
            head_seq: waiting.head_seq,
            section: "requirements".into(),
            offset: 0,
        },
    ))
    .await
    .unwrap();
    assert_eq!(requests.items.len(), 1);
    assert_eq!(requests.items[0].author, "user");
    assert_eq!(requests.items[0].kind, "input");
    assert_eq!(requests.items[0].text, "中文问题");
    within(verify_go_turns(&a, &workspace, &waiting, &reply)).await;
    let mut rules = crate::TurnRulesParams {
        tree_id: target.tree_id.clone(),
        run_id: target.run_id.clone(),
        after_seq: Sequence::ZERO,
    };
    let first = within(a.turn_rules(&ack.instance_id, rules.clone()))
        .await
        .unwrap();
    assert_eq!(first.len(), 1);
    assert_eq!(first[0].task_id, target.tree_id);
    assert_eq!(first[0].start_seq, waiting.start_seq);
    rules.after_seq = first[0].start_seq;
    assert!(
        within(a.turn_rules(&ack.instance_id, rules))
            .await
            .unwrap()
            .is_empty()
    );

    verify_go_framing(
        &config.ep,
        &ack.instance_id,
        &params,
        &target.run_id,
        waiting.head_seq,
    )
    .await;
    let history = a
        .root_history(RootHistoryParams {
            workspace: workspace.workspace(),
            tree_id: target.tree_id.clone(),
            head_seq: waiting.head_seq,
            run_id: Some(target.run_id.clone()),
            before_seq: None,
            after_seq: Some(Sequence::ZERO),
            include_input: false,
            include_media: false,
        })
        .await
        .unwrap();
    assert!(history.has_more && history.records.len() < 64);
    assert!(history.records.iter().any(|record| {
        record
            .text
            .as_ref()
            .is_some_and(|text| text.starts_with("中文"))
    }));

    let (tx, mut rx) = SubscriptionFrame::channel();
    let subscription = b
        .subscribe_open(
            SubscribeParams {
                tree_id: target.tree_id.clone(),
                after_seq: early.head_seq,
            },
            tx,
        )
        .unwrap();
    assert!(
        matches!(within(rx.recv()).await, Some(SubscriptionFrame::Boundary { boundary, .. })
        if boundary.mode == SubscriptionMode::Snapshot && boundary.head_seq == waiting.head_seq)
    );
    assert!(
        matches!(within(rx.recv()).await, Some(SubscriptionFrame::Snapshot { snapshot, root_view, .. })
        if snapshot.snapshot_seq == waiting.head_seq && root_view.run_id == target.run_id)
    );
    b.subscribe_applied(&subscription, waiting.head_seq)
        .unwrap();
    b.unsubscribe(&subscription).await.unwrap();

    let pending = &waiting.pending[0];
    let task_id: CoreId = pending.task_id.parse().unwrap();
    let item = a
        .get_interaction(InteractionParams {
            tree_id: target.tree_id.clone(),
            task_id: task_id.clone(),
            kind: InteractionKind::Question,
            id: pending.id.clone(),
        })
        .await
        .unwrap();
    assert_eq!(item.question.as_deref(), Some("请确认下一步"));

    let (answer, _) = drop_go_receipt(&config.ep, "answer_question", async |bridge| {
        let ticket = bridge.reserve_session_write("answer_question", &ack.instance_id)?;
        bridge
            .answer_question(
                ticket,
                QuestionParams {
                    tree_id: target.tree_id.clone(),
                    task_id,
                    question_id: pending.id.clone(),
                    answer: Some("确认一次".into()),
                    answers: None,
                },
            )
            .await
    })
    .await;
    answer.unwrap();
    let (_in_flight, continued) = read_http(&provider).await;
    let messages = continued["messages"].as_array().unwrap();
    let matching = messages
        .iter()
        .filter(|msg| {
            msg["role"] == "tool"
                && msg["content"]
                    .as_str()
                    .is_some_and(|text| text.contains("确认一次"))
        })
        .count();
    assert_eq!(matching, 1);

    let (canceled, _) = drop_go_receipt(&config.ep, "cancel_run", async |bridge| {
        let ticket = bridge.reserve_session_write("cancel_run", &ack.instance_id)?;
        bridge.cancel_run(ticket, target.clone()).await
    })
    .await;
    canceled.unwrap();
    let terminal = eventually_view(&a, params, |view| view.state != RunState::Running).await;
    assert_eq!(terminal.state, RunState::Cancelled);
    assert!(terminal.pending.is_empty());
    let tail = a
        .root_history(RootHistoryParams {
            workspace: workspace.workspace(),
            tree_id: target.tree_id.clone(),
            head_seq: terminal.head_seq,
            run_id: Some(target.run_id.clone()),
            before_seq: None,
            after_seq: None,
            include_input: false,
            include_media: false,
        })
        .await
        .unwrap();
    let question: Vec<_> = tail
        .records
        .iter()
        .filter(|record| record.tool.as_deref() == Some("ask_user"))
        .collect();
    assert_eq!(question.len(), 2);
    assert!(question[0].seq < question[1].seq);
    for record in &question {
        assert_eq!(record.tool_call_seq, Some(question[0].seq));
        assert!(record.text.as_deref().unwrap_or_default().is_empty());
    }
    assert!(
        !serde_json::to_string(&question)
            .unwrap()
            .contains("fixture-question")
    );
    let listed = a.list_roots(workspace.list_roots()).await.unwrap();
    assert_eq!(listed.roots.len(), 1);
    assert_eq!(listed.roots[0].root_id, target.tree_id);

    // Check private frames on the real pipe. A stale edit cannot enable
    // a saved process or expose its launch arguments.
    let view = a.config_get(serde_json::from_str(r#"{"mcp":true}"#).unwrap()).await.unwrap();
    assert!(!serde_json::to_string(&view).unwrap().contains("argument-sentinel"));
    let settings = view.mcp.unwrap();
    assert!(!settings.enabled && settings.servers["offline"].args_set);
    let edit = json!({"expected_revision":"0".repeat(64),"ops":[
        {"op":"set_mcp","fields":{"enabled":true}}
    ]});
    let ticket = a.reserve_config_write("config_apply", &ack.instance_id).unwrap();
    let error = a.config_apply(ticket, serde_json::from_str(&edit.to_string()).unwrap()).await.unwrap_err();
    assert_eq!(error.code, "config_conflict");
    let target = json!({"server_id":"offline","workspace":workspace.workspace(),
        "expected_revision":view.saved_revision});
    let report = b.mcp_probe(&ack.instance_id, serde_json::from_str(&target.to_string()).unwrap()).await.unwrap();
    assert_eq!(report.status, "disabled");
    assert!(report.tools.is_empty());

    recover_real_approval(&executable, &pair).await;
}

async fn recover_real_approval(executable: &Path, pair: &FixtureCorePair) {
    // Go requires official driver installations and isolated auth roots to live
    // outside both Git and the system Temp directory. Use a disposable sibling
    // exactly as the Go Core's own native Codex fixture does.
    let root = tempfile::Builder::new()
        .prefix("starscode-bridge-approval-")
        .tempdir_in(std::env::home_dir().unwrap())
        .unwrap();
    let driver = compile_go(
        root.path(),
        "starscode-codex-fixture.exe",
        "./internal/core/testdata/codexfixture/cmd",
    );
    let config = root.path().join("config");
    let work = root.path().join("workspace");
    fs::create_dir(&config).unwrap();
    fs::create_dir(&work).unwrap();
    let config_spelling = fs::canonicalize(&config).unwrap();
    let config_spelling = config_spelling
        .to_str()
        .unwrap()
        .trim_start_matches(r"\\?\");
    fs::write(
        work.join(".codex-fixture.json"),
        json!({
            "Config":config_spelling,"Behavior":"approval-hold","Approval":true,
        })
        .to_string(),
    )
    .unwrap();
    fs::write(
        config.join("agent.json"),
        json!({
            "model":"work/vendor/model","provider":{"work":{"driver":"codex","executable":driver,"permission_mode":"approval"}}
        })
        .to_string(),
    )
    .unwrap();

    let config = config.to_str().unwrap();
    let endpoint = Endpoint::resolve(config).unwrap();
    let bridge = Bridge::with_fixture_core(config, executable, pair).unwrap();
    let ack = within(bridge.connect()).await.unwrap();
    let _core = CoreProcess::verified(
        endpoint.dial().await.unwrap().fixture_server_pid(),
        executable,
    );
    let workspace = work.to_str().unwrap().to_owned();
    let ticket = bridge.reserve_turn_start(&ack.instance_id).unwrap();
    let started = bridge
        .start_reserved_turn(
            ticket,
            StartTurnParams {
                system_prompt: None,
                subagent_model: None,
                skip_history_media: None,
                permission_tier: None,
                prompt_language: None,
                workspace: workspace.clone(),
                input: "Approve one offline fixture command".into(),
                driver: Some("codex".into()),
                session_id: None,
                provider: None,
                model: None,
                effort: None,
                mode: None,
                role: None,
                handoff: None,
                profile_ref: None,
                attachments: None,
            },
        )
        .await
        .unwrap();
    let params = RootViewParams {
        workspace,
        tree_id: started.tree_id,
    };
    let waiting = eventually_view(&bridge, params.clone(), |view| {
        !view.pending.is_empty() || view.state != RunState::Running
    })
    .await;
    assert_eq!(waiting.state, RunState::Running);
    let pending = &waiting.pending[0];
    assert_eq!(pending.kind, InteractionKind::Approval);
    let (result, receipt) = drop_go_receipt(&endpoint, "answer_approval", async |proxy| {
        let ticket = proxy.reserve_session_write("answer_approval", &ack.instance_id)?;
        proxy
            .answer_approval(
                ticket,
                ApprovalParams {
                    tree_id: waiting.tree_id.clone(),
                    task_id: pending.task_id.parse().unwrap(),
                    approval_id: pending.id.clone(),
                    decision: ApprovalDecision::Allow,
                },
            )
            .await
    })
    .await;
    result.unwrap();
    assert_eq!(receipt["value"], json!({}));
    let completed = eventually_view(&bridge, params, |view| view.state != RunState::Running).await;
    assert_eq!(completed.state, RunState::Completed);
    let trace = fs::read_to_string(work.join(".codex-fixture-trace")).unwrap();
    let effects = trace
        .lines()
        .map(|line| serde_json::from_str::<Value>(line).unwrap())
        .filter(|row| row["Method"] == "effect" && row["Text"] == "pending")
        .count();
    assert_eq!(effects, 1);
    assert_eq!(
        fs::read_to_string(work.join("effect-pending")).unwrap(),
        "pending"
    );
}
