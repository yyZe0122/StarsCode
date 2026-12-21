mod go;
mod routing;

use std::future::Future;
use std::io;
use std::os::windows::io::RawHandle;
use std::ptr::null_mut;
use std::time::Duration;

use serde_json::{Value, json};
use tempfile::TempDir;
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt};
use tokio::net::windows::named_pipe::NamedPipeServer;
use tokio::time::timeout;
use windows_sys::Win32::Foundation::{INVALID_HANDLE_VALUE, LocalFree};
use windows_sys::Win32::Security::Authorization::ConvertStringSecurityDescriptorToSecurityDescriptorW;
use windows_sys::Win32::Security::SECURITY_ATTRIBUTES;
use windows_sys::Win32::Storage::FileSystem::{
    FILE_FLAG_FIRST_PIPE_INSTANCE, FILE_FLAG_OVERLAPPED, PIPE_ACCESS_DUPLEX,
};
use windows_sys::Win32::System::Pipes::{
    CreateNamedPipeW, PIPE_REJECT_REMOTE_CLIENTS, PIPE_UNLIMITED_INSTANCES,
};

use crate::endpoint::Endpoint;
use crate::wire;
use crate::{Bridge, CoreId, ListRootsParams, RootViewParams, RunParams, StartTurnParams};

pub(crate) const FIRST: &str = "0123456789abcdef0123456789abcdef";
const SECOND: &str = "3123456789abcdef0123456789abcdef";
const TREE: &str = "11111111111111111111111111111111";
const RUN: &str = "22222222222222222222222222222222";

pub(crate) async fn within<F: Future>(operation: F) -> F::Output {
    timeout(Duration::from_secs(12), operation)
        .await
        .expect("test operation timed out")
}

pub(crate) async fn read_bytes(io: &mut (impl AsyncRead + Unpin)) -> Vec<u8> {
    read_bytes_limited(io, wire::MAX_PAYLOAD).await
}

async fn read_bytes_limited(io: &mut (impl AsyncRead + Unpin), limit: usize) -> Vec<u8> {
    within(async {
        let mut header = [0_u8; 4];
        io.read_exact(&mut header).await.unwrap();
        let length = u32::from_be_bytes(header) as usize;
        assert!((1..=limit).contains(&length));
        let mut raw = header.to_vec();
        raw.resize(4 + length, 0);
        io.read_exact(&mut raw[4..]).await.unwrap();
        raw
    })
    .await
}

fn body(bytes: &[u8]) -> Value {
    serde_json::from_slice(&bytes[4..]).unwrap()
}

pub(crate) async fn read_json(io: &mut (impl AsyncRead + Unpin)) -> Value {
    body(&read_bytes(io).await)
}

pub(crate) async fn send(io: &mut (impl AsyncWrite + Unpin), value: Value) {
    within(io.write_all(&wire::encode(&value).unwrap()))
        .await
        .unwrap();
}

pub(crate) async fn expect_eof(pipe: &mut NamedPipeServer) {
    let mut byte = [0_u8; 1];
    let read = within(pipe.read(&mut byte)).await;
    assert!(
        matches!(read, Ok(0))
            || read
                .as_ref()
                .is_err_and(|err| err.kind() == io::ErrorKind::BrokenPipe),
        "expected zero protocol bytes before EOF, got {read:?}"
    );
}

pub(crate) fn serve(ep: &Endpoint, sddl: &str, first: bool, capacity: u32) -> NamedPipeServer {
    let sddl: Vec<_> = sddl.encode_utf16().chain([0]).collect();
    let mut sd = null_mut();
    // The SDDL and resulting descriptor remain valid through pipe creation.
    let ok = unsafe {
        ConvertStringSecurityDescriptorToSecurityDescriptorW(sddl.as_ptr(), 1, &mut sd, null_mut())
    };
    assert_ne!(ok, 0, "SDDL: {}", io::Error::last_os_error());
    let attributes = SECURITY_ATTRIBUTES {
        nLength: std::mem::size_of::<SECURITY_ATTRIBUTES>() as u32,
        lpSecurityDescriptor: sd,
        bInheritHandle: 0,
    };
    let mut mode = PIPE_ACCESS_DUPLEX | FILE_FLAG_OVERLAPPED;
    if first {
        mode |= FILE_FLAG_FIRST_PIPE_INSTANCE;
    }
    let raw = unsafe {
        CreateNamedPipeW(
            ep.fixture_name().as_ptr(),
            mode,
            PIPE_REJECT_REMOTE_CLIENTS,
            PIPE_UNLIMITED_INSTANCES,
            capacity,
            capacity,
            0,
            &attributes,
        )
    };
    let error = io::Error::last_os_error();
    unsafe { LocalFree(sd) };
    assert_ne!(raw, INVALID_HANDLE_VALUE, "{error}");
    unsafe { NamedPipeServer::from_raw_handle(raw as RawHandle) }.unwrap()
}

struct Fixture {
    root: TempDir,
    ep: Endpoint,
}

impl Fixture {
    fn new() -> Self {
        let root = tempfile::tempdir().unwrap();
        let ep = Endpoint::resolve(root.path().to_str().unwrap()).unwrap();
        Self { root, ep }
    }

    fn server(&self, first: bool) -> NamedPipeServer {
        serve(&self.ep, &self.ep.fixture_sddl(), first, 64 * 1024)
    }

    fn bridge(&self) -> Bridge {
        Bridge::with_config_directory(
            self.root.path().to_str().unwrap(),
            self.root.path().join("starscode.exe"),
        )
        .unwrap()
    }

    fn workspace(&self) -> String {
        self.root.path().to_str().unwrap().into()
    }

    fn root_view(&self) -> RootViewParams {
        RootViewParams {
            tree_id: TREE.parse().unwrap(),
            workspace: self.workspace(),
        }
    }

    fn list_roots(&self) -> ListRootsParams {
        ListRootsParams {
            workspace: self.workspace(),
        }
    }

    fn start(&self) -> StartTurnParams {
        StartTurnParams {
            system_prompt: None,
            subagent_model: None,
            skip_history_media: None,
            permission_tier: None,
            prompt_language: None,
            workspace: self.workspace(),
            input: "中文问题".into(),
            session_id: None,
            driver: None,
            provider: None,
            model: None,
            effort: None,
            mode: None,
            role: None,
            handoff: None,
            profile_ref: None,
            attachments: None,
        }
    }
}

fn target() -> RunParams {
    RunParams {
        tree_id: CoreId::try_from(TREE.to_owned()).unwrap(),
        run_id: RUN.parse().unwrap(),
    }
}

async fn hello_ack(server: &mut NamedPipeServer, instance_id: &str, optional: &[&str]) {
    within(server.connect()).await.unwrap();
    let hello = read_json(server).await;
    assert_eq!(hello["kind"], "hello");
    assert_eq!(hello["major"], 2);
    assert_eq!(hello["minor"], 0);
    assert_eq!(hello["capabilities"],json!(["core","media","workflows","profiles","inspection"]));
    let mut caps = vec!["core"];
    caps.extend(optional);
    send(server, json!({"kind":"hello_ack","major":2,"minor":0,"mode":"persistent","capabilities":caps,"instance_id":instance_id})).await;
}

async fn probe_capability(
    server: &mut NamedPipeServer,
    instance: &str,
    method: &str,
    enabled: bool,
) {
    let request = read_json(server).await;
    assert_eq!(request["method"], method);
    assert_eq!(request["instance_id"], instance);
    assert_eq!(request["params"], json!({"version":1}));
    let id = &request["request_id"];
    let reply = if enabled {
        result(id, json!({"version":1}))
    } else {
        json!({"kind":"error","request_id":id,"code":"unsupported_command"})
    };
    send(server, reply).await;
}

async fn capabilities(server: &mut NamedPipeServer, instance: &str, handoff: bool, tools: bool) {
    probe_capability(server, instance, "handoff_capabilities", handoff).await;
    probe_capability(server, instance, "tool_call_capabilities", tools).await;
}

async fn handshake(server: &mut NamedPipeServer, instance_id: &str, optional: &[&str]) {
    hello_ack(server, instance_id, optional).await;
    capabilities(server, instance_id, false, false).await;
}

fn result(id: &Value, value: Value) -> Value {
    json!({"kind":"result","request_id":id,"value":value})
}

fn root_view_value(head: u64) -> Value {
    json!({"root_view": {
        "tree_id":TREE,"run_id":RUN,"start_seq":"1","head_seq":head.to_string(),"state":"running",
        "selection":{"driver":"native","provider":"test","model":"test/chat","role":"general",
            "permission_tier":"work","permission_rules":{"sha256":"a".repeat(64),"restricted":false},
            "requested_mode":"agent","effective_mode":"agent","effective_permission":15,"backend_ref":"fixture"},
        "tree_state":[{"task_id":TREE,"parent_task_id":"","state":"running"}],"pending":[],
        "root_reply":{"text":"中文","truncated":false}
    }})
}

fn stream_event(id: &Value, seq: u64) -> Value {
    json!({"kind":"event","subscription_id":id,"tree_id":TREE,
        "event":{"seq":seq.to_string(),"at":"2026-01-02T03:04:05Z","type":"delta","payload":{"text":"中文"}}})
}

fn listed() -> Value {
    json!({"roots":[],"truncated":false,"partial":false})
}

#[tokio::test]
async fn session_writes_preserve_reserved_ids_parameters_and_receipts() {
    let fixture = Fixture::new();
    let bridge = fixture.bridge();
    let mut server = fixture.server(true);
    let caps = [];
    let (ack, _) = tokio::join!(within(bridge.connect()), handshake(&mut server, FIRST, &caps));
    let instance = ack.unwrap().instance_id;
    for (method, fields, error) in [
        ("set_root_archived", json!({"archived":true}), None),
        ("set_root_archived", json!({"archived":false}), None),
        ("set_root_pinned", json!({"pinned":true}), Some("session_archived")),
        ("set_root_pinned", json!({"pinned":false}), None),
        ("resolve_root_run", json!({"state":"failed","confirmed":true}), None),
        ("resolve_root_run", json!({"state":"cancelled","confirmed":true}), None),
        ("delete_root", json!({}), Some("not_archived")),
        (
            "cancel_task",
            json!({"run_id":RUN,"task_id":SECOND,"admission_seq":"2"}),
            Some("session_archived"),
        ),
    ] {
        let mut params = json!({"workspace":fixture.workspace(),"tree_id":TREE});
        let ticket = if method == "cancel_task" {
            bridge.reserve_task_cancel(method, &instance).unwrap()
        } else {
            params["base_head_seq"] = json!("9007199254740993");
            bridge.reserve_session_write(method, &instance).unwrap()
        };
        params.as_object_mut().unwrap().extend(fields.as_object().unwrap().clone());
        let call = async {
            let p = params.clone();
            let id = ticket.clone();
            match method {
                "set_root_archived" => {
                    bridge.set_root_archived(id, serde_json::from_value(p).unwrap()).await
                }
                "set_root_pinned" => {
                    bridge.set_root_pinned(id, serde_json::from_value(p).unwrap()).await
                }
                "resolve_root_run" => {
                    bridge.resolve_root_run(id, serde_json::from_value(p).unwrap()).await
                }
                "delete_root" => bridge.delete_root(id, serde_json::from_value(p).unwrap()).await,
                "cancel_task" => bridge.cancel_task(id, serde_json::from_value(p).unwrap()).await,
                _ => unreachable!(),
            }
        };
        let peer = async {
            let request = read_bytes(&mut server).await;
            assert!(matches!(wire::decode(&request[4..]), Ok(wire::Frame::Request)));
            let req = body(&request);
            assert_eq!(req["method"], method);
            assert_eq!(req["request_id"], ticket.as_str());
            assert_eq!(req["params"], params);
            let reply = match error {
                Some(code) => json!({"kind":"error","request_id":ticket,"code":code}),
                None => result(&req["request_id"], json!({})),
            };
            send(&mut server, reply).await;
        };
        let (reply, ()) = tokio::join!(within(call), peer);
        if let Some(code) = error {
            let err = reply.unwrap_err();
            assert_eq!(err.code, code);
            assert_eq!(err.request_id.as_ref(), Some(&ticket));
            assert!(err.detail.is_none());
        } else {
            reply.unwrap();
        }
    }
}

#[test]
fn archived_root_view_must_be_idle_and_unpinned() {
    let mut view = root_view_value(3);
    let valid = |value: &Value| {
        let frame = wire::encode(&result(&json!("view"), value.clone())).unwrap();
        matches!(wire::decode(&frame[4..]), Ok(wire::Frame::Result(..)))
    };
    let at = json!("2026-01-02T03:04:05.123456789Z");
    view["root_view"]["archived_at"] = at.clone();
    assert!(!valid(&view));
    view["root_view"]["state"] = json!("completed");
    view["root_view"]["tree_state"][0]["state"] = json!("completed");
    assert!(valid(&view));
    view["root_view"]["pinned_at"] = at;
    assert!(!valid(&view));
    view["root_view"].as_object_mut().unwrap().remove("archived_at");
    assert!(valid(&view));
}
