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

async fn handshake(server: &mut NamedPipeServer, instance_id: &str, optional: &[&str]) -> Value {
    within(server.connect()).await.unwrap();
    let hello = read_json(server).await;
    assert_eq!(hello["kind"], "hello");
    assert_eq!(hello["minor"], 7);
    assert_eq!(
        hello["capabilities"],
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
    let mut caps = vec!["root_view", "tree"];
    caps.extend(optional);
    send(server, json!({"kind":"hello_ack","major":1,"minor":7,"capabilities":caps,"instance_id":instance_id})).await;
    hello
}

fn result(id: &Value, value: Value) -> Value {
    json!({"kind":"result","request_id":id,"value":value})
}

fn root_view_value(head: u64) -> Value {
    json!({"root_view": {
        "tree_id":TREE,"run_id":RUN,"start_seq":"1","head_seq":head.to_string(),"state":"running",
        "selection":{"driver":"native","provider":"test","model":"test/chat","role":"general",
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
