use std::path::PathBuf;
use std::sync::{Arc, Mutex};

use serde::{Deserialize, Serialize};
use starscode_desktop_bridge::*;
use tauri::ipc::{Channel, Invoke, InvokeBody, JavaScriptChannelId, Request};
use tauri::webview::{NewWindowResponse, PageLoadEvent, PermissionResponse};
use tauri::{Manager, State, Webview, WebviewWindowBuilder, WindowEvent, Wry};
use tokio::sync::{Mutex as AsyncMutex, mpsc, watch};
use tokio::task::JoinHandle;

use crate::editor;

mod logs;
mod notification;
mod picker;
pub(crate) mod update;
mod workflow;

struct Desktop {
    executable: PathBuf,
    page: Mutex<Option<Page>>,
    updates: Arc<update::Updates>,
    picker: Arc<AsyncMutex<()>>,
}

#[derive(Default)]
struct Page {
    bridge: Option<Arc<Bridge>>,
    dialing: Arc<AsyncMutex<()>>,
    observer: Option<JoinHandle<()>>,
    logs: logs::Opens,
    notification: notification::Icon,
    workflow: workflow::Opens,
}

impl Drop for Page {
    fn drop(&mut self) {
        let _ = self.notification.clear();
        if let Some(observer) = self.observer.take() {
            observer.abort();
        }
        // In-flight commands can still hold the bridge. Close this page's
        // connection now, leaving any running turns with Core.
        if let Some(bridge) = &self.bridge {
            bridge.close();
        }
    }
}

impl Desktop {
    fn replace_page(&self, next: Option<Page>) {
        let mut page = self.page.lock().unwrap();
        self.updates.revoke();
        *page = next;
    }

    fn bridge(&self) -> BridgeResult<Arc<Bridge>> {
        self.page
            .lock()
            .unwrap()
            .as_ref()
            .and_then(|page| page.bridge.clone())
            .ok_or_else(|| BridgeError {
                code: "not_connected".into(),
                request_id: None,
                correlation_id: None,
                detail: None,
                supported_major: None,
                diagnostic: None,
                failure: None,
            })
    }

    async fn connection_state(
        &self,
        observer: Option<Channel<ConnectionState>>,
    ) -> ConnectionState {
        let (bridge, _dial) = {
            let mut page = self.page.lock().unwrap();
            let Some(page) = page.as_mut() else {
                return ConnectionState::Closed;
            };
            if page.bridge.is_none() {
                let bridge = if let Some(expected) = self.updates.restart_endpoint() {
                    if !self.updates.profile_bound() {
                        return ConnectionState::Closed;
                    }
                    Bridge::after_update(self.executable.clone(), expected)
                } else {
                    Bridge::new(self.executable.clone())
                };
                match bridge {
                    Ok(bridge) => page.bridge = Some(Arc::new(bridge)),
                    Err(error) => return ConnectionState::Disconnected { error: Some(error) },
                }
            }
            let bridge = page.bridge.as_ref().unwrap().clone();
            let mut changes = bridge.connection_state();
            // Only forward changes newer than the initial snapshot. In
            // particular, don't replay the prior failure to a retry's channel.
            let current = changes.borrow_and_update().clone();
            if let Some(channel) = observer {
                if let Some(previous) = page.observer.take() {
                    previous.abort();
                }
                page.observer = Some(tokio::spawn(observe(changes, channel)));
            }
            if !matches!(current, ConnectionState::Disconnected { .. }) {
                return current;
            }
            // Don't queue retries behind a failed attempt.
            let Ok(dial) = page.dialing.clone().try_lock_owned() else {
                return current;
            };
            (bridge, dial)
        };
        // Bridge publishes both success and failure. Read the latest state
        // even if the pipe closed immediately after the handshake.
        let _ = bridge.connect().await;
        bridge.connection_state().borrow().clone()
    }
}

async fn observe(mut changes: watch::Receiver<ConnectionState>, channel: Channel<ConnectionState>) {
    while changes.changed().await.is_ok() {
        let state = changes.borrow_and_update().clone();
        if channel.send(state).is_err() {
            break;
        }
    }
}

#[tauri::command(rename_all = "snake_case")]
async fn connection_state(
    desktop: State<'_, Desktop>,
    webview: Webview,
    connection_changed: Option<JavaScriptChannelId>,
) -> BridgeResult<ConnectionState> {
    // JavaScriptChannelId supports optional arguments. Bind it only to the caller.
    let channel = connection_changed.map(|id| id.channel_on(webview));
    Ok(desktop.connection_state(channel).await)
}

#[tauri::command]
fn desktop_notification(
    desktop: State<'_, Desktop>,
    window: tauri::Window,
    request: Request<'_>,
) -> Result<(), &'static str> {
    let message = notification::message(request.body())?;
    let owner = window.hwnd().map_err(|_| "notification_failed")?;
    let mut page = desktop.page.lock().unwrap();
    let page = page.as_mut().ok_or("invalid_argument")?;
    let Some(message) = message else {
        return page.notification.clear();
    };
    let bridge = page.bridge.as_ref().ok_or("not_connected")?;
    if !matches!(
        *bridge.connection_state().borrow(),
        ConnectionState::Connected { .. }
    ) {
        return Err("not_connected");
    }
    page.notification.show(owner, message)
}

#[tauri::command]
fn open_project_page(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> Result<(), &'static str> {
    use windows::Win32::UI::{Shell::ShellExecuteW, WindowsAndMessaging::SW_SHOWNORMAL};
    use windows::core::w;

    if desktop.page.lock().unwrap().is_none() {
        return Err("invalid_argument");
    }
    // Keep the URL and verb in the native command. No caller input reaches the shell.
    let url = match request.body() {
        InvokeBody::Json(serde_json::Value::Object(args)) if args.is_empty() => {
            w!("https://github.com/yyZe0122/StarsCode")
        }
        InvokeBody::Json(serde_json::Value::Object(args))
            if args.len() == 1
                && args.get("page").and_then(serde_json::Value::as_str) == Some("issues") =>
        {
            w!("https://github.com/yyZe0122/StarsCode/issues")
        }
        _ => return Err("invalid_argument"),
    };
    let result = unsafe { ShellExecuteW(None, w!("open"), url, None, None, SW_SHOWNORMAL) };
    if result.0 as isize <= 32 {
        return Err("open_project_failed");
    }
    Ok(())
}

fn editor_args<T: serde::de::DeserializeOwned>(
    desktop: &Desktop,
    request: Request<'_>,
) -> Result<T, &'static str> {
    if desktop.page.lock().unwrap().is_none() {
        return Err("invalid_argument");
    }
    let InvokeBody::Json(body @ serde_json::Value::Object(_)) = request.body() else {
        return Err("invalid_argument");
    };
    T::deserialize(body).map_err(|_| "invalid_argument")
}

#[tauri::command]
async fn list_external_editors(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> Result<Vec<&'static editor::Editor>, &'static str> {
    #[derive(Deserialize)]
    #[serde(deny_unknown_fields)]
    struct Empty {}

    let _: Empty = editor_args(&desktop, request)?;
    tokio::task::spawn_blocking(editor::list)
        .await
        .map_err(|_| "editor_list_failed")
}

#[tauri::command]
async fn open_in_external_editor(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> Result<(), &'static str> {
    #[derive(Deserialize)]
    #[serde(deny_unknown_fields)]
    struct Open {
        expected_instance: CoreId,
        tree_id: CoreId,
        editor_id: Option<String>,
        executable: Option<String>,
        workspace: String,
    }

    let args: Open = editor_args(&desktop, request)?;
    let bridge = desktop.bridge().map_err(|_| "invalid_argument")?;
    if !bridge.verified_session_workspace(&args.expected_instance, &args.tree_id, &args.workspace) {
        return Err("invalid_argument");
    }
    tokio::task::spawn_blocking(move || {
        editor::open(
            args.editor_id.as_deref(),
            args.executable.as_deref(),
            &args.workspace,
        )
    })
    .await
    .map_err(|_| "editor_launch_failed")?
}

#[tauri::command]
async fn open_workspace_folder(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> Result<(), &'static str> {
    #[derive(Deserialize)]
    #[serde(deny_unknown_fields)]
    struct Open {
        workspace: String,
    }

    let args: Open = editor_args(&desktop, request)?;
    tokio::task::spawn_blocking(move || editor::open_folder(&args.workspace))
        .await
        .map_err(|_| "open_workspace_failed")?
}

fn picker_error(code: &str) -> BridgeError {
    BridgeError {
        code: code.into(),
        request_id: None,
        correlation_id: None,
        detail: None,
        supported_major: None,
        diagnostic: None,
        failure: None,
    }
}

#[tauri::command]
async fn pick_workspace(
    desktop: State<'_, Desktop>,
    window: tauri::Window,
    request: Request<'_>,
) -> BridgeResult<Option<String>> {
    if !matches!(request.body(), InvokeBody::Json(serde_json::Value::Object(args)) if args.is_empty())
    {
        return Err(picker_error("invalid_argument"));
    }
    pick(desktop, window, picker::Kind::Workspace).await
}

#[derive(Serialize)]
struct WorkflowWorkspace {
    path: String,
    exists: bool,
}

fn prepare_workspace(body: &InvokeBody) -> BridgeResult<bool> {
    if let InvokeBody::Json(serde_json::Value::Object(args)) = body {
        if args.len() == 1 {
            match args.get("action").and_then(serde_json::Value::as_str) {
                Some("preview") => return Ok(false),
                Some("prepare") => return Ok(true),
                _ => {}
            }
        }
    }
    Err(picker_error("invalid_argument"))
}

#[tauri::command]
async fn workflow_global_workspace(
    desktop: State<'_, Desktop>,
    window: tauri::Window,
    request: Request<'_>,
) -> BridgeResult<WorkflowWorkspace> {
    let prepare = prepare_workspace(request.body())?;
    let bridge = desktop.bridge()?;
    if !matches!(&*bridge.connection_state().borrow(), ConnectionState::Connected { .. }) {
        return Err(picker_error("not_connected"));
    }
    let failed = || picker_error("workflow_workspace_unavailable");
    let local = window.path().local_data_dir().map_err(|_| failed())?;
    let (path, exists) = bridge
        .workflow_global_workspace(&local, prepare)
        .map_err(|_| failed())?;
    Ok(WorkflowWorkspace {
        path: path.into_os_string().into_string().map_err(|_| failed())?,
        exists,
    })
}

#[cfg(test)]
#[test]
fn workflow_global_workspace_only_accepts_a_fixed_action() {
    use serde_json::json;
    let parse = |args| prepare_workspace(&InvokeBody::Json(args));
    assert!(!parse(json!({"action":"preview"})).unwrap());
    assert!(parse(json!({"action":"prepare"})).unwrap());
    for bad in [
        json!(null),
        json!({}),
        json!({"action":"create"}),
        json!({"action":true}),
        json!({"action":"prepare","path":"other"}),
        json!({"action":"preview","extra":null}),
    ] {
        assert_eq!(parse(bad).unwrap_err().code, "invalid_argument");
    }
    assert!(prepare_workspace(&InvokeBody::Raw(vec![])).is_err());
}

#[tauri::command]
async fn pick_path(
    desktop: State<'_, Desktop>,
    window: tauri::Window,
    request: Request<'_>,
) -> BridgeResult<Option<String>> {
    let kind = match request.body() {
        InvokeBody::Json(serde_json::Value::Object(args)) if args.len() == 1 => {
            match args.get("kind").and_then(serde_json::Value::as_str) {
                Some("program") => picker::Kind::Program,
                Some("acp_argument") => picker::Kind::AcpArgument,
                Some("image_export") => picker::Kind::ImageExport,
                _ => return Err(picker_error("invalid_argument")),
            }
        }
        _ => return Err(picker_error("invalid_argument")),
    };
    pick(desktop, window, kind).await
}

async fn pick(
    desktop: State<'_, Desktop>,
    window: tauri::Window,
    kind: picker::Kind,
) -> BridgeResult<Option<String>> {
    use picker::Kind;

    let state = desktop.bridge()?.connection_state();
    {
        let snapshot = state.borrow();
        let ConnectionState::Connected { negotiated } = &*snapshot else {
            return Ok(None);
        };
        let allowed = match kind {
            Kind::Workspace => true,
            Kind::Program | Kind::AcpArgument => {
                negotiated.allows("config_apply")
            }
            Kind::ImageExport => negotiated.allows("media_export"),
        };
        if !allowed {
            return Err(picker_error("unsupported_command"));
        }
    }
    let Ok(guard) = desktop.picker.clone().try_lock_owned() else {
        return Ok(None);
    };
    let failure = match kind {
        Kind::Workspace => "workspace_picker_failed",
        _ => "path_picker_failed",
    };
    let pending = state.clone();
    let result = tokio::task::spawn_blocking(move || {
        // Keep the slot until the native dialog closes, even if the page goes away.
        let _guard = guard;
        let owner = window.hwnd().map_err(|_| picker_error(failure))?;
        if !matches!(pending.has_changed(), Ok(false)) {
            return Ok(None);
        }
        picker::show(owner, kind).map_err(|_| picker_error(failure))
    })
    .await
    .map_err(|_| picker_error(failure))?;
    // A page replacement closes its bridge. A reconnect can reuse the same instance ID.
    if !matches!(state.has_changed(), Ok(false)) {
        return Ok(None);
    }
    result
}

#[tauri::command(rename_all = "snake_case")]
async fn subscribe_open(
    desktop: State<'_, Desktop>,
    params: SubscribeParams,
    subscription_frame: Channel<SubscriptionFrame>,
) -> BridgeResult<RequestId> {
    let bridge = desktop.bridge()?;
    let state = bridge.connection_state();
    let (tx, mut rx) = SubscriptionFrame::channel();
    let id = bridge.subscribe_open(params, tx)?;
    tokio::spawn(async move {
        // Dropping the receiver retires the subscription in Bridge. Only an
        // explicit subscribe_applied from the page can advance its cursor.
        while let Some(frame) = rx.recv().await {
            if matches!(*state.borrow(), ConnectionState::Closed)
                || subscription_frame.send(frame).is_err()
            {
                break;
            }
        }
    });
    Ok(id)
}

#[tauri::command(rename_all = "snake_case")]
async fn subscribe_applied(
    desktop: State<'_, Desktop>,
    subscription_id: RequestId,
    seq: Sequence,
) -> BridgeResult<()> {
    desktop.bridge()?.subscribe_applied(&subscription_id, seq)
}

#[tauri::command(rename_all = "snake_case")]
async fn unsubscribe(desktop: State<'_, Desktop>, subscription_id: RequestId) -> BridgeResult<()> {
    desktop.bridge()?.unsubscribe(&subscription_id).await
}

macro_rules! bridge_command {
    ($name:ident, $params:ty, $result:ty) => {
        #[tauri::command(rename_all = "snake_case")]
        async fn $name(desktop: State<'_, Desktop>, params: $params) -> BridgeResult<$result> {
            desktop.bridge()?.$name(params).await
        }
    };
}

bridge_command!(get_command_receipt, GetCommandReceiptParams, GetCommandReceiptResult);
bridge_command!(list_roots, ListRootsParams, ListRootsResult);
bridge_command!(list_workspaces, ListWorkspacesParams, ListWorkspacesResult);
bridge_command!(list_sessions, ListSessionsParams, ListSessionsResult);
bridge_command!(profile_usage, ProfileUsageParams, UsagePage);
bridge_command!(model_usage, ModelUsageParams, ModelUsagePage);
bridge_command!(list_workflow_runs, ListWorkflowRunsParams, WorkflowRunsPage);
bridge_command!(
    list_workflow_sessions,
    ListWorkflowSessionsParams,
    WorkflowSessionsPage
);
bridge_command!(root_view, RootViewParams, RootView);
bridge_command!(task_history, TaskHistoryParams, TaskHistoryPage);
bridge_command!(
    history_input_read,
    HistoryInputReadParams,
    HistoryInputReadResult
);
bridge_command!(config_catalog, ConfigCatalogParams, CatalogPage);
bridge_command!(config_get, ConfigGetParams, ConfigView);
bridge_command!(profiles_list, ProfilesListParams, ProfilesListResult);
bridge_command!(profile_get, ProfileGetParams, ProfileGetResult);
bridge_command!(workflows_list, WorkflowsListParams, WorkflowsListResult);
bridge_command!(workflow_get, WorkflowGetParams, WorkflowGetResult);
#[tauri::command]
async fn read_shared_context(desktop: State<'_, Desktop>, request: Request<'_>) -> BridgeResult<SharedContextPage> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.read_shared_context(&instance, params).await
}

#[tauri::command]
async fn read_task_notebook(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<TaskNotebookPage> {
    let (instance, params) = private_query(request)?;
    desktop
        .bridge()?
        .read_task_notebook(&instance, params)
        .await
}

#[tauri::command]
async fn prepare_handoff(desktop: State<'_, Desktop>, request: Request<'_>) -> BridgeResult<PreparedHandoff> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.prepare_handoff(&instance, params).await
}

#[tauri::command]
async fn get_turn_handoff(desktop: State<'_, Desktop>, request: Request<'_>) -> BridgeResult<Option<TurnHandoff>> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.get_turn_handoff(&instance, params).await
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct WriteSubmission<P> {
    ticket: RequestId,
    params: P,
}

enum WriteRequest<P> {
    Prepare(CoreId),
    Submit(WriteSubmission<P>),
}

#[derive(Serialize)]
#[serde(untagged)]
enum WriteResponse<T> {
    Prepared(RequestId),
    Submitted(T),
}

fn invalid_write() -> BridgeError {
    BridgeError {
        code: "invalid_argument".into(),
        request_id: None,
        correlation_id: None,
        detail: None,
        supported_major: None,
        diagnostic: None,
        failure: None,
    }
}

// Only { prepare: <confirmed instance ID> } reserves an ID. Reject an empty WebView fallback
// and mask decoding errors for the entire envelope, including credentials.
fn write_submission<P: serde::de::DeserializeOwned>(
    request: Request<'_>,
) -> BridgeResult<WriteRequest<P>> {
    let InvokeBody::Json(body @ serde_json::Value::Object(args)) = request.body() else {
        return Err(invalid_write());
    };
    if args.len() == 1
        && let Some(instance) = args.get("prepare")
    {
        return CoreId::deserialize(instance)
            .map(WriteRequest::Prepare)
            .map_err(|_| invalid_write());
    }
    WriteSubmission::deserialize(body)
        .map(WriteRequest::Submit)
        .map_err(|_| invalid_write())
}

#[tauri::command]
async fn profile_save(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<WriteResponse<ProfileWriteReceipt>> {
    let bridge = desktop.bridge()?;
    // Tauri already parsed the envelope into a Value. Only a JSON string
    // preserves duplicate fields and the original byte count of the profile.
    match write_submission::<String>(request)? {
        WriteRequest::Prepare(instance) => bridge
            .reserve_profile_write("profile_save", &instance)
            .map(WriteResponse::Prepared),
        WriteRequest::Submit(write) => {
            let params = serde_json::from_str::<ProfileSaveParams>(&write.params)
                .map_err(|_| invalid_write())?;
            bridge
                .profile_save(write.ticket, params)
                .await
                .map(WriteResponse::Submitted)
        }
    }
}

// Preserve the original JSON so duplicate fields reach the strict decoder.
macro_rules! strict_write_command {
    ($name:ident, $params:ty, $reserve:ident, $result:ty) => {
        #[tauri::command]
        async fn $name(
            desktop: State<'_, Desktop>,
            request: Request<'_>,
        ) -> BridgeResult<WriteResponse<$result>> {
            let bridge = desktop.bridge()?;
            match write_submission::<String>(request)? {
                WriteRequest::Prepare(instance) => bridge
                    .$reserve(stringify!($name), &instance)
                    .map(WriteResponse::Prepared),
                WriteRequest::Submit(write) => {
                    let params = serde_json::from_str::<$params>(&write.params)
                        .map_err(|_| invalid_write())?;
                    bridge
                        .$name(write.ticket, params)
                        .await
                        .map(WriteResponse::Submitted)
                }
            }
        }
    };
}

strict_write_command!(
    workflow_save,
    WorkflowSaveParams,
    reserve_workflow_write,
    WorkflowWriteReceipt
);
strict_write_command!(
    workflow_archive,
    WorkflowArchiveParams,
    reserve_workflow_write,
    WorkflowWriteReceipt
);
strict_write_command!(
    workflow_delete,
    WorkflowDeleteParams,
    reserve_workflow_write,
    WorkflowWriteReceipt
);
strict_write_command!(
    workflow_decide,
    WorkflowDecideParams,
    reserve_workflow_control,
    ()
);
strict_write_command!(
    workflow_resolve_run,
    WorkflowResolveRunParams,
    reserve_workflow_control,
    ()
);
strict_write_command!(
    workflow_supplement,
    WorkflowSupplementParams,
    reserve_workflow_control,
    ()
);

#[tauri::command]
async fn workflow_start(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<WriteResponse<StartTurnResult>> {
    let bridge = desktop.bridge()?;
    // Require the original JSON string for both objects, including the reference.
    match write_submission::<String>(request)? {
        WriteRequest::Prepare(instance) => bridge
            .reserve_workflow_start(&instance)
            .map(WriteResponse::Prepared),
        WriteRequest::Submit(write) => {
            let WorkflowLaunch {
                mut params,
                requires_image_output,
            } = serde_json::from_str(&write.params).map_err(|_| invalid_write())?;
            params.requires_image_output = requires_image_output;
            bridge
                .workflow_start(write.ticket, params)
                .await
                .map(WriteResponse::Submitted)
        }
    }
}

#[tauri::command]
async fn media_upload(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<WriteResponse<MediaUploadResult>> {
    let bridge = desktop.bridge()?;
    match write_submission::<String>(request)? {
        WriteRequest::Prepare(instance) => bridge
            .reserve_media_upload(&instance)
            .map(WriteResponse::Prepared),
        WriteRequest::Submit(write) => {
            let params = serde_json::from_str::<MediaUploadParams>(&write.params)
                .map_err(|_| invalid_write())?;
            bridge
                .media_upload(write.ticket, params)
                .await
                .map(WriteResponse::Submitted)
        }
    }
}

strict_write_command!(
    media_upload_begin,
    MediaUploadBeginParams,
    reserve_chunked_upload,
    MediaUploadBeginResult
);
strict_write_command!(
    media_upload_chunk,
    MediaUploadChunkParams,
    reserve_chunked_upload,
    MediaUploadChunkResult
);
strict_write_command!(
    media_upload_commit,
    MediaUploadCommitParams,
    reserve_chunked_upload,
    MediaUploadCommitResult
);

// Keep the requesting options intact until Rust can reject duplicate keys.
fn read_params<P: serde::de::DeserializeOwned>(request: Request<'_>) -> BridgeResult<P> {
    let InvokeBody::Json(serde_json::Value::Object(args)) = request.body() else {
        return Err(invalid_write());
    };
    if args.len() == 1
        && let Some(raw) = args.get("params").and_then(serde_json::Value::as_str)
    {
        return serde_json::from_str(raw).map_err(|_| invalid_write());
    }
    Err(invalid_write())
}

#[tauri::command]
async fn profile_preflight(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<ProfilePreflightResult> {
    desktop.bridge()?.profile_preflight(read_params(request)?).await
}

#[tauri::command]
async fn workflow_preflight(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<WorkflowPreflightResult> {
    desktop.bridge()?.workflow_preflight(read_params(request)?).await
}

#[tauri::command]
async fn get_turn_steers(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<TurnSteersResult> {
    desktop
        .bridge()?
        .get_turn_steers(read_params(request)?)
        .await
}

#[tauri::command]
async fn root_history(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<RootHistoryPage> {
    desktop.bridge()?.root_history(read_params(request)?).await
}

#[tauri::command]
async fn root_turns(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<RootTurnsPage> {
    desktop.bridge()?.root_turns(read_params(request)?).await
}

#[tauri::command]
async fn root_turn_items(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<RootTurnItemsPage> {
    desktop.bridge()?.root_turn_items(read_params(request)?).await
}

#[tauri::command]
async fn get_interaction(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<InteractionDetail> {
    desktop
        .bridge()?
        .get_interaction(read_params(request)?)
        .await
}

fn instance_query(request: Request<'_>) -> BridgeResult<(CoreId, String)> {
    #[derive(Deserialize)]
    #[serde(deny_unknown_fields)]
    struct Query {
        expected_instance: CoreId,
        params: String,
    }
    let InvokeBody::Json(body @ serde_json::Value::Object(_)) = request.body() else {
        return Err(invalid_write());
    };
    let query = Query::deserialize(body).map_err(|_| invalid_write())?;
    Ok((query.expected_instance, query.params))
}

#[tauri::command]
async fn turn_rules(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<TurnRulesResult> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.turn_rules(&instance, params).await
}

#[tauri::command]
async fn turn_usage(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<TurnUsagePage> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.turn_usage(&instance, params).await
}

#[tauri::command]
async fn turn_diff(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<CheckpointReply> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.turn_diff(&instance, params).await
}

#[tauri::command]
async fn rewind_preview(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<CheckpointReply> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.rewind_preview(&instance, params).await
}

#[tauri::command]
async fn rewind_apply(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<CheckpointReply> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.rewind_apply(&instance, params).await
}

#[tauri::command]
async fn workflow_gate_preview(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<CheckpointReply> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.workflow_gate_preview(&instance, params).await
}

#[tauri::command]
async fn workflow_gate_answer(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<CheckpointReply> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.workflow_gate_answer(&instance, params).await
}

#[tauri::command]
async fn root_worktree_branches(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<RootWorktreeListing> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.root_worktree_branches(&instance, params).await
}

#[tauri::command]
async fn root_worktree_create(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<RootWorktreeCreated> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.root_worktree_create(&instance, params).await
}

#[tauri::command]
async fn root_worktree_diff(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<RootWorktreeDiffPage> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.root_worktree_diff(&instance, params).await
}

#[tauri::command]
async fn root_worktree_clean(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<RootWorktreeCleaned> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.root_worktree_clean(&instance, params).await
}

#[tauri::command]
async fn workspace_diff(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<WorkspaceDiffPage> {
    let (instance, params) = instance_query(request)?;
    desktop.bridge()?.workspace_diff(&instance, &params).await
}

#[tauri::command]
async fn workspace_git_summary(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<WorkspaceGitSummaryPage> {
    let (instance, params) = instance_query(request)?;
    desktop.bridge()?.workspace_git_summary(&instance, &params).await
}

fn private_query<P: serde::de::DeserializeOwned>(
    request: Request<'_>,
) -> BridgeResult<(CoreId, P)> {
    let (instance, params) = instance_query(request)?;
    let params = serde_json::from_str(&params).map_err(|_| invalid_write())?;
    Ok((instance, params))
}

#[tauri::command]
async fn mcp_probe(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<McpProbeReport> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.mcp_probe(&instance, params).await
}

#[tauri::command]
async fn model_rule_get(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<ModelRuleView> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.model_rule_get(&instance, params).await
}

#[tauri::command]
async fn model_rule_preview(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<ModelRuleSummary> {
    let (instance, params) = private_query(request)?;
    desktop
        .bridge()?
        .model_rule_preview(&instance, params)
        .await
}

#[tauri::command]
async fn model_rule_save(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<WriteResponse<ModelRuleReceipt>> {
    let bridge = desktop.bridge()?;
    match write_submission::<String>(request)? {
        WriteRequest::Prepare(instance) => bridge
            .reserve_model_rule_save(&instance)
            .map(WriteResponse::Prepared),
        WriteRequest::Submit(write) => {
            let params = serde_json::from_str(&write.params).map_err(|_| invalid_write())?;
            bridge
                .model_rule_save(write.ticket, params)
                .await
                .map(WriteResponse::Submitted)
        }
    }
}

#[tauri::command]
async fn media_stat(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<MediaStatResult> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.media_stat(&instance, params).await
}

#[tauri::command]
async fn media_read(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<MediaReadResult> {
    let (instance, params) = private_query(request)?;
    desktop.bridge()?.media_read(&instance, params).await
}

#[tauri::command]
async fn media_export(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<WriteResponse<MediaExportResult>> {
    let bridge = desktop.bridge()?;
    match write_submission::<String>(request)? {
        WriteRequest::Prepare(instance) => bridge
            .reserve_media_export(&instance)
            .map(WriteResponse::Prepared),
        WriteRequest::Submit(write) => {
            let params = serde_json::from_str(&write.params).map_err(|_| invalid_write())?;
            bridge
                .media_export(write.ticket, params)
                .await
                .map(WriteResponse::Submitted)
        }
    }
}

#[tauri::command]
async fn start_turn(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> Result<WriteResponse<StartTurnResult>, WriteFailure> {
    let bridge = desktop.bridge()?;
    // Only the exact { params } envelope can take the ordinary, unticketed path.
    if let InvokeBody::Json(serde_json::Value::Object(args)) = request.body()
        && args.len() == 1
        && args.contains_key("params")
    {
        return Ok(WriteResponse::Submitted(
            bridge.start_turn(read_params(request)?).await?,
        ));
    }
    match write_submission::<String>(request)? {
        WriteRequest::Prepare(instance) => Ok(WriteResponse::Prepared(
            bridge.reserve_turn_start(&instance)?,
        )),
        WriteRequest::Submit(write) => {
            let params = serde_json::from_str::<StartTurnParams>(&write.params)
                .map_err(|_| invalid_write())?;
            bridge
                .submit_turn(write.ticket, params)
                .await
                .map(WriteResponse::Submitted)
        }
    }
}

macro_rules! write_command {
    ($name:ident, $params:ty, $reserve:ident, $result:ty) => {
        #[tauri::command]
        async fn $name(
            desktop: State<'_, Desktop>,
            request: Request<'_>,
        ) -> BridgeResult<WriteResponse<$result>> {
            let bridge = desktop.bridge()?;
            match write_submission::<$params>(request)? {
                WriteRequest::Prepare(instance) => bridge
                    .$reserve(stringify!($name), &instance)
                    .map(WriteResponse::Prepared),
                WriteRequest::Submit(write) => bridge
                    .$name(write.ticket, write.params)
                    .await
                    .map(WriteResponse::Submitted),
            }
        }
    };
}

write_command!(rename_root, RenameRootParams, reserve_session_write, ());
write_command!(delete_root, DeleteRootParams, reserve_session_write, ());
write_command!(set_root_archived, SetRootArchivedParams, reserve_session_write, ());
write_command!(set_root_pinned, SetRootPinnedParams, reserve_session_write, ());
write_command!(resolve_root_run, ResolveRootRunParams, reserve_session_write, ());
write_command!(cancel_task, CancelTaskParams, reserve_task_cancel, ());
strict_write_command!(cancel_run, RunParams, reserve_session_write, ());
strict_write_command!(answer_approval, ApprovalParams, reserve_session_write, ());
strict_write_command!(answer_question, QuestionParams, reserve_session_write, ());
strict_write_command!(
    steer_turn,
    SteerTurnParams,
    reserve_steering,
    SteerTurnResult
);
strict_write_command!(withdraw_steer, WithdrawSteerParams, reserve_steering, ());
strict_write_command!(update_shared_context, UpdateSharedContextParams, reserve_shared_context, ());
strict_write_command!(
    config_init,
    ConfigInitParams,
    reserve_config_write,
    ConfigWriteReceipt
);
strict_write_command!(
    config_apply,
    ConfigApplyParams,
    reserve_config_write,
    ConfigWriteReceipt
);
write_command!(
    credential_set,
    CredentialSetParams,
    reserve_config_write,
    ConfigWriteReceipt
);
write_command!(
    credential_delete,
    CredentialDeleteParams,
    reserve_config_write,
    ConfigWriteReceipt
);
write_command!(
    profile_archive,
    ProfileArchiveParams,
    reserve_profile_write,
    ProfileWriteReceipt
);
write_command!(
    profile_delete,
    ProfileDeleteParams,
    reserve_profile_write,
    ProfileWriteReceipt
);

#[derive(Deserialize)]
#[serde(untagged, deny_unknown_fields)]
enum InspectionRequest<P> {
    Prepare { prepare: CoreId },
    Submit { ticket: RequestId, params: P },
    Cancel { cancel: RequestId },
}

#[derive(Serialize)]
#[serde(untagged)]
enum InspectionResponse<T> {
    Prepared(RequestId),
    Report(T),
    Cancelled,
}

// Decode the whole envelope so mixed actions and an empty WebView fallback
// cannot use a ticket. Never send Serde's input diagnostics back to the page.
fn inspection_request<P: serde::de::DeserializeOwned>(
    request: Request<'_>,
) -> BridgeResult<InspectionRequest<P>> {
    let invalid = || BridgeError {
        code: "invalid_argument".into(),
        request_id: None,
        correlation_id: None,
        detail: None,
        supported_major: None,
        diagnostic: None,
        failure: None,
    };
    let InvokeBody::Json(body @ serde_json::Value::Object(_)) = request.body() else {
        return Err(invalid());
    };
    InspectionRequest::deserialize(body).map_err(|_| invalid())
}

macro_rules! inspection_command {
    ($name:ident, $capability:ident, $params:ty, $report:ty) => {
        #[tauri::command]
        async fn $name(
            desktop: State<'_, Desktop>,
            request: Request<'_>,
        ) -> BridgeResult<InspectionResponse<$report>> {
            let action = inspection_request::<$params>(request)?;
            let bridge = desktop.bridge()?;
            match action {
                InspectionRequest::Prepare { prepare } => bridge
                    .reserve_inspection(InspectionMethod::$capability, &prepare)
                    .map(InspectionResponse::Prepared),
                InspectionRequest::Submit { ticket, params } => bridge
                    .$name(ticket, params)
                    .await
                    .map(InspectionResponse::Report),
                InspectionRequest::Cancel { cancel } => {
                    bridge.cancel_inspection(InspectionMethod::$capability, &cancel)?;
                    Ok(InspectionResponse::Cancelled)
                }
            }
        }
    };
}

inspection_command!(
    provider_probe,
    ProviderProbe,
    ProviderProbeParams,
    ProviderProbeReport
);
inspection_command!(
    provider_models_discover,
    ProviderModelsDiscover,
    ProviderModelsDiscoverParams,
    ProviderModelsDiscoverReport
);
inspection_command!(
    preset_models_discover,
    PresetModelsDiscover,
    PresetModelsDiscoverParams,
    PresetModelsDiscoverReport
);
inspection_command!(
    model_metadata_refresh,
    ModelMetadataRefresh,
    ModelMetadataRefreshParams,
    ModelMetadataRefreshReport
);
inspection_command!(
    official_cli_check,
    OfficialCliCheck,
    OfficialCliCheckParams,
    OfficialCliCheckReport
);
inspection_command!(
    official_quota_read,
    OfficialQuotaRead,
    OfficialQuotaReadParams,
    OfficialQuotaReport
);
inspection_command!(
    official_account_read,
    OfficialAccountRead,
    OfficialAccountReadParams,
    OfficialAccountReport
);
inspection_command!(
    official_cli_update_preview,
    OfficialCliUpdatePreview,
    OfficialCliUpdatePreviewParams,
    OfficialCliUpdateReport
);
inspection_command!(
    official_cli_update_apply,
    OfficialCliUpdateApply,
    OfficialCliUpdateApplyParams,
    OfficialCliUpdateReport
);
inspection_command!(
    official_setup_check,
    OfficialSetupCheck,
    OfficialSetupCheckParams,
    OfficialSetupCheckReport
);
inspection_command!(acp_inspect, AcpInspect, AcpInspectParams, AcpInspectReport);
inspection_command!(
    official_models_discover,
    OfficialModelsDiscover,
    OfficialModelsDiscoverParams,
    OfficialModelsDiscoverReport
);

fn bundled_page(url: &tauri::Url) -> bool {
    matches!(
        url.as_str(),
        "https://tauri.localhost/" | "https://tauri.localhost/index.html"
    )
}

fn language_script() -> &'static str {
    use windows_sys::Win32::Globalization::{GetUserPreferredUILanguages, MUI_LANGUAGE_NAME};

    let mut count = 0;
    let mut length = 0;
    // Windows returns a double-NUL-terminated list in preference order.
    unsafe {
        if GetUserPreferredUILanguages(
            MUI_LANGUAGE_NAME,
            &mut count,
            std::ptr::null_mut(),
            &mut length,
        ) == 0
            || length == 0
        {
            return "";
        }
    }
    let mut names = vec![0; length as usize];
    unsafe {
        if GetUserPreferredUILanguages(
            MUI_LANGUAGE_NAME,
            &mut count,
            names.as_mut_ptr(),
            &mut length,
        ) == 0
            || count == 0
        {
            return "";
        }
    }
    let first = names.split(|&c| c == 0).next().unwrap();
    match String::from_utf16(first) {
        Ok(tag) if !tag.is_empty() => {
            if tag.split('-').next().unwrap().eq_ignore_ascii_case("zh") {
                "window.__STARSCODE_SYSTEM_LANGUAGE__ = 'zh';"
            } else {
                "window.__STARSCODE_SYSTEM_LANGUAGE__ = 'en';"
            }
        }
        _ => "",
    }
}

fn main_only(handler: impl Fn(Invoke<Wry>) -> bool) -> impl Fn(Invoke<Wry>) -> bool {
    move |invoke| {
        let caller = invoke.message.webview_ref();
        if invoke.acl.is_none() || caller.label() != "main" || caller.window().label() != "main" {
            return false;
        }
        handler(invoke)
    }
}

pub fn run(
    restart: Option<(update::handoff::Restart, update::identity::Identity)>,
) -> Result<(), Box<dyn std::error::Error>> {
    let executable = std::env::current_exe()?.with_file_name("starscode.exe");
    let (restart, expected) = restart.unzip();
    let updates = Arc::new(update::Updates::new(expected));
    tauri::Builder::default()
        .manage(Desktop {
            executable,
            page: Mutex::new(None),
            updates: updates.clone(),
            picker: Arc::default(),
        })
        .setup(move |app| {
            let window = WebviewWindowBuilder::from_config(app, &app.config().app.windows[0])?
                .initialization_script(language_script())
                .on_navigation(bundled_page)
                .on_new_window(|_, _| NewWindowResponse::Deny)
                .on_download(|_, _| false)
                .on_permission_request(|_, _| PermissionResponse::Deny)
                .on_page_load(|window, payload| {
                    if payload.event() == PageLoadEvent::Started {
                        let desktop = window.state::<Desktop>();
                        desktop.replace_page(bundled_page(payload.url()).then(Page::default));
                    }
                })
                .build()?;
            let app = app.handle().clone();
            window.with_webview(move |webview| {
                let updates = &app.state::<Desktop>().updates;
                let default = app.path().app_local_data_dir().ok();
                if !updates.bind_profile(&webview, default.as_deref()) && restart.is_some() {
                    app.exit(2);
                    return;
                }
                if let Err(error) = crate::webview_menu::install(webview.controller()) {
                    eprintln!("WebView2 menu setup failed: {error}");
                } else if let Some(restart) = restart {
                    app.manage(restart);
                }
            })?;
            Ok(())
        })
        .on_window_event(|window, event| {
            if window.label() == "main" && matches!(event, WindowEvent::Destroyed) {
                window.state::<Desktop>().replace_page(None);
            }
        })
        .invoke_handler(main_only(tauri::generate_handler![
            connection_state,
            desktop_notification,
            update::desktop_update,
            pick_workspace,
            workflow_global_workspace,
            pick_path,
            open_project_page,
            list_external_editors,
            open_in_external_editor,
            open_workspace_folder,
            get_command_receipt,
            list_roots,
            list_workspaces,
            list_sessions,
            profile_usage,
            model_usage,
            list_workflow_runs,
            list_workflow_sessions,
            root_worktree_branches,
            root_worktree_create,
            root_worktree_diff,
            root_worktree_clean,
            workspace_diff,
            workspace_git_summary,
            rename_root,
            delete_root,
            set_root_archived,
            set_root_pinned,
            resolve_root_run,
            root_view,
            root_history,
            turn_diff,
            rewind_preview,
            rewind_apply,
            workflow_gate_preview,
            workflow_gate_answer,
            root_turns,
            root_turn_items,
            turn_rules,
            turn_usage,
            task_history,
            history_input_read,
            config_catalog,
            config_get,
            mcp_probe,
            model_rule_get,
            model_rule_preview,
            model_rule_save,
            config_init,
            config_apply,
            credential_set,
            credential_delete,
            provider_probe,
            provider_models_discover,
            preset_models_discover,
            model_metadata_refresh,
            official_cli_check,
            official_account_read,
            official_quota_read,
            official_cli_update_preview,
            official_cli_update_apply,
            official_setup_check,
            acp_inspect,
            official_models_discover,
            profiles_list,
            profile_get,
            profile_save,
            profile_archive,
            profile_delete,
            profile_preflight,
            workflows_list,
            workflow_get,
            workflow_save,
            workflow_archive,
            workflow_delete,
            workflow_preflight,
            workflow_start,
            workflow::workflow_view,
            workflow::workflow_subscribe,
            workflow::workflow_applied,
            workflow_decide,
            workflow_resolve_run,
            workflow_supplement,
            subscribe_open,
            subscribe_applied,
            unsubscribe,
            logs::logs_subscribe,
            logs::logs_query,
            logs::logs_applied,
            logs::logs_unsubscribe,
            media_upload,
            media_upload_begin,
            media_upload_chunk,
            media_upload_commit,
            media_stat,
            media_read,
            media_export,
            start_turn,
            steer_turn,
            withdraw_steer,
            get_turn_steers,
            cancel_run,
            cancel_task,
            get_interaction,
            answer_approval,
            answer_question,
            read_shared_context,
            read_task_notebook,
            update_shared_context,
            prepare_handoff,
            get_turn_handoff,
        ]))
        .build(tauri::generate_context!())?
        .run(move |app, event| match event {
            tauri::RunEvent::Ready => {
                if let Some(restart) = app.try_state::<update::handoff::Restart>()
                    && app.get_webview_window("main").is_some()
                    && restart.window_ready().is_err()
                {
                    eprintln!("Could not confirm the desktop restart");
                }
            }
            tauri::RunEvent::Exit => updates.shutdown(),
            _ => {}
        });
    Ok(())
}
