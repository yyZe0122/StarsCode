use std::path::PathBuf;
use std::sync::{Arc, Mutex};

use starscode_desktop_bridge::*;
use tauri::ipc::{Channel, Invoke, JavaScriptChannelId};
use tauri::webview::{NewWindowResponse, PageLoadEvent, PermissionResponse};
use tauri::{Manager, State, Webview, WebviewWindowBuilder, WindowEvent, Wry};
use tokio::sync::{Mutex as AsyncMutex, mpsc, watch};
use tokio::task::JoinHandle;

struct Desktop {
    executable: PathBuf,
    page: Mutex<Option<Page>>,
}

#[derive(Default)]
struct Page {
    bridge: Option<Arc<Bridge>>,
    dialing: Arc<AsyncMutex<()>>,
    observer: Option<JoinHandle<()>>,
}

impl Drop for Page {
    fn drop(&mut self) {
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
    fn bridge(&self) -> BridgeResult<Arc<Bridge>> {
        self.page
            .lock()
            .unwrap()
            .as_ref()
            .and_then(|page| page.bridge.clone())
            .ok_or_else(|| BridgeError {
                code: "not_connected".into(),
                request_id: None,
                detail: None,
                supported_major: None,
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
                match Bridge::new(self.executable.clone()) {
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

#[tauri::command(rename_all = "snake_case")]
async fn subscribe_open(
    desktop: State<'_, Desktop>,
    params: SubscribeParams,
    subscription_frame: Channel<SubscriptionFrame>,
) -> BridgeResult<RequestId> {
    let bridge = desktop.bridge()?;
    let state = bridge.connection_state();
    let (tx, mut rx) = mpsc::unbounded_channel();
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

bridge_command!(list_roots, ListRootsParams, ListRootsResult);
bridge_command!(root_view, RootViewParams, RootView);
bridge_command!(root_history, RootHistoryParams, RootHistoryPage);
bridge_command!(start_turn, StartTurnParams, StartTurnResult);
bridge_command!(cancel_run, RunParams, ());
bridge_command!(get_interaction, InteractionParams, InteractionDetail);
bridge_command!(answer_approval, ApprovalParams, ());
bridge_command!(answer_question, QuestionParams, ());
bridge_command!(prepare_handoff, PrepareHandoffParams, PreparedHandoff);
bridge_command!(get_turn_handoff, RunParams, Option<TurnHandoff>);

fn bundled_page(url: &tauri::Url) -> bool {
    matches!(
        url.as_str(),
        "https://tauri.localhost/" | "https://tauri.localhost/index.html"
    )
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

pub fn run() -> Result<(), Box<dyn std::error::Error>> {
    let executable = std::env::current_exe()?.with_file_name("starscode.exe");
    tauri::Builder::default()
        .manage(Desktop {
            executable,
            page: Mutex::new(None),
        })
        .setup(|app| {
            WebviewWindowBuilder::from_config(app, &app.config().app.windows[0])?
                .on_navigation(bundled_page)
                .on_new_window(|_, _| NewWindowResponse::Deny)
                .on_download(|_, _| false)
                .on_permission_request(|_, _| PermissionResponse::Deny)
                .on_page_load(|window, payload| {
                    if payload.event() == PageLoadEvent::Started {
                        let desktop = window.state::<Desktop>();
                        *desktop.page.lock().unwrap() =
                            bundled_page(payload.url()).then(Page::default);
                    }
                })
                .build()?;
            Ok(())
        })
        .on_window_event(|window, event| {
            if window.label() == "main" && matches!(event, WindowEvent::Destroyed) {
                window.state::<Desktop>().page.lock().unwrap().take();
            }
        })
        .invoke_handler(main_only(tauri::generate_handler![
            connection_state,
            list_roots,
            root_view,
            root_history,
            subscribe_open,
            subscribe_applied,
            unsubscribe,
            start_turn,
            cancel_run,
            get_interaction,
            answer_approval,
            answer_question,
            prepare_handoff,
            get_turn_handoff,
        ]))
        .run(tauri::generate_context!())?;
    Ok(())
}
