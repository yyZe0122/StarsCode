use std::sync::Arc;
use std::sync::atomic::{AtomicU64, Ordering};

use serde::{Deserialize, Serialize};
use starscode_desktop_bridge::*;
use tauri::ipc::{Channel, InvokeBody, JavaScriptChannelId, Request};
use tauri::{State, Webview};
use tokio::sync::{Mutex, mpsc, oneshot};

use super::Desktop;

// WebView transport only. Tauri can lose an open reply before JS has an ID
// to unsubscribe, even when there are no pushes to identify the subscription.
pub(super) struct Opens {
    page_id: String,
    latest: u64,
    active: Option<(u64, oneshot::Sender<()>)>,
    gate: Arc<Mutex<()>>,
}

impl Default for Opens {
    fn default() -> Self {
        static NEXT_PAGE: AtomicU64 = AtomicU64::new(1);
        Self {
            page_id: NEXT_PAGE.fetch_add(1, Ordering::Relaxed).to_string(),
            latest: 0,
            active: None,
            gate: Arc::default(),
        }
    }
}

fn error(code: &'static str) -> BridgeError {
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

fn args<T: serde::de::DeserializeOwned>(request: &Request<'_>) -> BridgeResult<T> {
    let InvokeBody::Json(body @ serde_json::Value::Object(_)) = request.body() else {
        return Err(error("invalid_argument"));
    };
    T::deserialize(body).map_err(|_| error("invalid_argument"))
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Subscribe {
    expected_instance: CoreId,
    filter: LogsFilter,
    frames: JavaScriptChannelId,
}

#[derive(Serialize)]
#[serde(untagged)]
pub(super) enum SubscribeReply {
    Page(String),
    Opened(LogsSubscription),
}

#[tauri::command]
pub(super) async fn logs_subscribe(
    desktop: State<'_, Desktop>,
    webview: Webview,
    request: Request<'_>,
) -> BridgeResult<SubscribeReply> {
    let key = request
        .headers()
        .get("x-starscode-logs-open")
        .and_then(|value| value.to_str().ok())
        .ok_or_else(|| error("invalid_argument"))?;
    let empty = matches!(request.body(), InvokeBody::Json(serde_json::Value::Object(body)) if body.is_empty());
    // A delayed preparation can only read a page ID. Opening requires a
    // second call from the live document carrying that ID.
    if key == "prepare" && empty {
        let page = desktop.page.lock().unwrap();
        let page = page.as_ref().ok_or_else(|| error("not_connected"))?;
        return Ok(SubscribeReply::Page(page.logs.page_id.clone()));
    }
    let (page_id, order) = key
        .split_once(':')
        .ok_or_else(|| error("invalid_argument"))?;
    let order = order
        .parse::<u64>()
        .ok()
        .filter(|order| *order > 0)
        .ok_or_else(|| error("invalid_argument"))?;
    let open: Subscribe;
    let frames: Channel<LogsFrame>;
    let (bridge, state, gate, mut cancelled) = {
        let mut page = desktop.page.lock().unwrap();
        let page = page.as_mut().ok_or_else(|| error("not_connected"))?;
        let opens = &mut page.logs;
        if opens.page_id != page_id {
            return Err(error("subscription_closed"));
        }
        // Retire only this page's attempt, even if its empty fallback
        // reaches the handler before the original fetch.
        if empty {
            opens.latest = opens.latest.max(order);
            opens.active.take_if(|(id, _)| *id == order);
            return Err(error("transport_error"));
        }
        open = args(&request)?;
        frames = open.frames.channel_on(webview);
        if order <= opens.latest {
            return Err(error("subscription_closed"));
        }
        let bridge = page.bridge.clone().ok_or_else(|| error("not_connected"))?;
        let state = bridge.connection_state();
        match &*state.borrow() {
            ConnectionState::Connected { negotiated }
                if negotiated.instance_id == open.expected_instance => {}
            ConnectionState::Connected { .. } => return Err(error("instance_changed")),
            _ => return Err(error("not_connected")),
        }
        let (cancel, cancelled) = oneshot::channel();
        opens.latest = order;
        opens.active = Some((order, cancel));
        (bridge, state, opens.gate.clone(), cancelled)
    };

    // Check cancellation under the gate so a delayed open cannot reserve
    // Bridge's slot after a newer call. Replacing it interrupts a pending dial.
    let _gate = gate.lock().await;
    let (tx, mut rx) = mpsc::unbounded_channel();
    let boundary = tokio::select! {
        biased;
        _ = &mut cancelled => return Err(error("subscription_closed")),
        result = bridge.logs_subscribe(&open.expected_instance, open.filter, tx) => result?,
    };
    tokio::spawn(async move {
        loop {
            tokio::select! {
                biased;
                _ = &mut cancelled => break,
                frame = rx.recv() => {
                    let Some(frame) = frame else { break };
                    if matches!(*state.borrow(), ConnectionState::Closed) || frames.send(frame).is_err() {
                        break;
                    }
                }
            }
        }
        // Dropping rx closes just this route. Only logs_applied confirms delivery.
    });
    Ok(SubscribeReply::Opened(boundary))
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Query {
    subscription_id: RequestId,
    params: LogsQueryParams,
}

#[tauri::command]
pub(super) async fn logs_query(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<LogsPage> {
    let Query {
        subscription_id,
        params,
    } = args(&request)?;
    desktop.bridge()?.logs_query(&subscription_id, params).await
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Applied {
    subscription_id: RequestId,
    seq: Sequence,
}

#[tauri::command]
pub(super) async fn logs_applied(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<()> {
    let Applied {
        subscription_id,
        seq,
    } = args(&request)?;
    desktop.bridge()?.logs_applied(&subscription_id, seq)
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Unsubscribe {
    subscription_id: RequestId,
}

#[tauri::command]
pub(super) async fn logs_unsubscribe(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<()> {
    let Unsubscribe { subscription_id } = args(&request)?;
    desktop.bridge()?.logs_unsubscribe(&subscription_id).await
}
