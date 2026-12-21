//! Bind page cursors and WebView open attempts to the document that requested them.
use std::sync::atomic::{AtomicU64, Ordering};

use super::*;

pub(super) struct Opens {
    page_id: String,
    latest: u64,
    view: Option<Anchor>,
    active: Option<(u64, RequestId)>,
}

impl Default for Opens {
    fn default() -> Self {
        static NEXT_PAGE: AtomicU64 = AtomicU64::new(1);
        Self {
            page_id: NEXT_PAGE.fetch_add(1, Ordering::Relaxed).to_string(),
            latest: 0,
            view: None,
            active: None,
        }
    }
}

// Only the cursor is retained. The window assembles and applies the full map.
struct Anchor {
    instance: CoreId,
    workspace: String,
    tree: CoreId,
    head: Sequence,
    state: Sequence,
    next: Option<String>,
}

fn error(code: &str) -> BridgeError {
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
    let InvokeBody::Json(value @ serde_json::Value::Object(_)) = request.body() else {
        return Err(error("invalid_argument"));
    };
    T::deserialize(value).map_err(|_| error("invalid_argument"))
}

fn empty(request: &Request<'_>) -> bool {
    matches!(request.body(), InvokeBody::Json(serde_json::Value::Object(body)) if body.is_empty())
}

fn key(request: &Request<'_>) -> BridgeResult<String> {
    request
        .headers()
        .get("x-starscode-workflow-open")
        .and_then(|v| v.to_str().ok())
        .map(str::to_owned)
        .ok_or_else(|| error("invalid_argument"))
}

impl Opens {
    fn order(&self, key: &str) -> BridgeResult<u64> {
        let (page, order) = key
            .split_once(':')
            .ok_or_else(|| error("invalid_argument"))?;
        if page != self.page_id {
            return Err(error("subscription_closed"));
        }
        order
            .parse()
            .ok()
            .filter(|n| *n > 0)
            .ok_or_else(|| error("invalid_argument"))
    }

    fn advance(&mut self, order: u64) -> BridgeResult<()> {
        if order <= self.latest {
            return Err(error("subscription_closed"));
        }
        self.latest = order;
        Ok(())
    }
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct View {
    expected_instance: CoreId,
    params: WorkflowViewParams,
}

#[derive(Serialize)]
#[serde(untagged)]
pub(super) enum ReadReply {
    Page(String),
    View(WorkflowPage),
}

#[tauri::command]
pub(super) async fn workflow_view(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<ReadReply> {
    let key = key(&request)?;
    if key == "prepare" && empty(&request) {
        let page = desktop.page.lock().unwrap();
        let page = page.as_ref().ok_or_else(|| error("not_connected"))?;
        return Ok(ReadReply::Page(page.workflow.page_id.clone()));
    }
    let View {
        expected_instance,
        params,
    } = args(&request)?;
    let (bridge, order, state) = {
        let mut page = desktop.page.lock().unwrap();
        let page = page.as_mut().ok_or_else(|| error("not_connected"))?;
        let opens = &mut page.workflow;
        let order = opens.order(&key)?;
        opens.advance(order)?;
        let previous = opens.view.take();
        let state = if let Some(head) = params.head_seq {
            let view = previous
                .filter(|v| {
                    v.instance == expected_instance
                        && v.workspace == params.workspace
                        && v.tree == params.tree_id
                        && v.head == head
                        && v.next.is_some()
                        && v.next == params.after_key
                })
                .ok_or_else(|| error("invalid_cursor"))?;
            Some(view.state)
        } else {
            None
        };
        (
            page.bridge.clone().ok_or_else(|| error("not_connected"))?,
            order,
            state,
        )
    };
    let workspace = params.workspace.clone();
    let result = bridge.workflow_view(&expected_instance, params).await?;
    if state.is_some_and(|s| s != result.state_seq) {
        return Err(error("protocol_error"));
    }
    let mut page = desktop.page.lock().unwrap();
    let page = page.as_mut().ok_or_else(|| error("subscription_closed"))?;
    let opens = &mut page.workflow;
    if opens.order(&key)? != order || opens.latest != order {
        return Err(error("subscription_closed"));
    }
    opens.view = Some(Anchor {
        instance: expected_instance,
        workspace,
        tree: result.tree_id.clone(),
        head: result.head_seq,
        state: result.state_seq,
        next: result.next_after_key.clone(),
    });
    Ok(ReadReply::View(result))
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Subscribe {
    expected_instance: CoreId,
    params: WorkflowSubscribeParams,
    frames: JavaScriptChannelId,
    allow_reconnect: bool,
}

#[tauri::command]
pub(super) async fn workflow_subscribe(
    desktop: State<'_, Desktop>,
    webview: Webview,
    request: Request<'_>,
) -> BridgeResult<RequestId> {
    let key = key(&request)?;
    if empty(&request) {
        // A failed fetch may be repeated as an empty postMessage. It can
        // arrive on either side of the original call, even after a new open.
        let rollback = {
            let mut page = desktop.page.lock().unwrap();
            let page = page.as_mut().ok_or_else(|| error("not_connected"))?;
            let opens = &mut page.workflow;
            let order = opens.order(&key)?;
            opens.latest = opens.latest.max(order);
            opens
                .active
                .take_if(|(n, _)| *n == order)
                .and_then(|(_, id)| page.bridge.clone().map(|b| (b, id)))
        };
        if let Some((bridge, id)) = rollback {
            let _ = bridge.unsubscribe(&id).await;
        }
        return Err(error("transport_error"));
    }
    let Subscribe {
        expected_instance,
        params,
        frames,
        allow_reconnect,
    } = args(&request)?;
    let channel: Channel<WorkflowFrame> = frames.channel_on(webview);
    let (tx, mut rx) = mpsc::unbounded_channel();
    let (id, state) = {
        let mut page = desktop.page.lock().unwrap();
        let page = page.as_mut().ok_or_else(|| error("not_connected"))?;
        let opens = &mut page.workflow;
        let order = opens.order(&key)?;
        opens.advance(order)?;
        let valid = opens.view.as_ref().is_some_and(|v| {
            v.instance == expected_instance
                && v.workspace == params.workspace
                && v.tree == params.tree_id
                && v.next.is_none()
                && v.state == params.after_state_seq
        });
        if !valid {
            return Err(error("invalid_cursor"));
        }
        let bridge = page.bridge.as_ref().ok_or_else(|| error("not_connected"))?;
        let id = bridge.workflow_subscribe(&expected_instance, params, tx, allow_reconnect)?;
        opens.view = None;
        opens.active = Some((order, id.clone()));
        (id, bridge.connection_state())
    };
    tokio::spawn(async move {
        while let Some(frame) = rx.recv().await {
            if matches!(*state.borrow(), ConnectionState::Closed) || channel.send(frame).is_err() {
                break;
            }
        }
        // Dropping rx also retires a subscription whose JS receiver disappeared.
    });
    Ok(id)
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Applied {
    subscription_id: RequestId,
    state_seq: Sequence,
}

#[tauri::command]
pub(super) async fn workflow_applied(
    desktop: State<'_, Desktop>,
    request: Request<'_>,
) -> BridgeResult<()> {
    let Applied {
        subscription_id,
        state_seq,
    } = args(&request)?;
    desktop
        .bridge()?
        .workflow_applied(&subscription_id, state_seq)
}
