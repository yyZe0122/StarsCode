use std::collections::HashMap;
use std::path::PathBuf;
use std::sync::{Arc, Mutex};

use serde::Serialize;
use tokio::sync::{Mutex as AsyncMutex, Notify, mpsc, watch};

use crate::client::{
    Client, ExchangeError, Feed, FrameCharge, FrozenRequest, StreamData, StreamFrame,
};
use crate::endpoint::Endpoint;
use crate::wire::types::*;
use crate::wire::{Command, Reply};

#[derive(Debug, Clone, Serialize)]
#[serde(tag = "status", rename_all = "snake_case")]
pub enum ConnectionState {
    Disconnected { error: Option<BridgeError> },
    Connecting,
    Connected { negotiated: Negotiated },
    Closed,
}

#[derive(Debug, Serialize)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum SubscriptionFrame {
    Boundary {
        subscription_id: RequestId,
        boundary: SubscriptionBoundary,
    },
    Event {
        subscription_id: RequestId,
        tree_id: CoreId,
        event: TreeEvent,
    },
    Snapshot {
        subscription_id: RequestId,
        snapshot: TreeSnapshot,
        /// The separately fetched run binding, at its own committed head.
        root_view: Box<RootView>,
    },
    Ended {
        subscription_id: RequestId,
        error: Option<BridgeError>,
    },
}

/// One native window's Core connection and subscription lifetime.
pub struct Bridge {
    inner: Arc<Inner>,
}

impl Bridge {
    /// The native host supplies the trusted absolute executable path.
    pub fn new(executable: PathBuf) -> BridgeResult<Self> {
        Ok(Self::with_endpoint(
            Endpoint::from_environment()?,
            executable,
        ))
    }

    /// Native setup can explicitly supply a configuration directory.
    pub fn with_config_directory(config_dir: &str, executable: PathBuf) -> BridgeResult<Self> {
        Ok(Self::with_endpoint(
            Endpoint::resolve(config_dir)?,
            executable,
        ))
    }

    #[cfg(test)]
    pub(crate) fn with_fixture_core(
        config_dir: &str,
        executable: &std::path::Path,
        pair: &crate::endpoint::FixtureCorePair,
    ) -> BridgeResult<Self> {
        let mut endpoint = Endpoint::resolve(config_dir)?;
        endpoint.fixture_pair = Some(pair.clone());
        Ok(Self::with_endpoint(endpoint, executable.to_owned()))
    }

    fn with_endpoint(endpoint: Endpoint, executable: PathBuf) -> Self {
        let (state, _) = watch::channel(ConnectionState::Disconnected { error: None });
        Self {
            inner: Arc::new(Inner {
                endpoint: Arc::new(endpoint),
                executable,
                connect_gate: AsyncMutex::new(()),
                slot: Mutex::new(LinkSlot::default()),
                state,
                views: Mutex::new(HashMap::new()),
                subscriptions: Mutex::new(HashMap::new()),
            }),
        }
    }

    /// Native lifecycle entry point. Once connected, later connections are dial-only.
    pub async fn connect(&self) -> BridgeResult<Negotiated> {
        Ok(self.inner.connect(None).await?.negotiated.clone())
    }

    /// The receiver provides the current state and subsequent connection changes.
    pub fn connection_state(&self) -> watch::Receiver<ConnectionState> {
        self.inner.state.subscribe()
    }

    /// Releases IPC and subscriptions. Core owns the lifetime of running turns.
    pub fn close(&self) {
        self.inner.close();
    }

    pub async fn list_roots(&self, params: ListRootsParams) -> BridgeResult<ListRootsResult> {
        let Reply::ListRoots(result) = self.query(Command::ListRoots(params)).await? else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn root_view(&self, params: RootViewParams) -> BridgeResult<RootView> {
        let client = self.inner.current()?;
        let workspace = params.workspace.clone();
        let root = read_root_view(&client, params).await?;
        let mut views = self.inner.views.lock().unwrap();
        if client.error().is_none() {
            views.insert(
                root.tree_id.clone(),
                ViewAnchor {
                    workspace,
                    instance: client.negotiated.instance_id.clone(),
                    head: root.head_seq,
                },
            );
        }
        Ok(root)
    }

    pub async fn root_history(&self, params: RootHistoryParams) -> BridgeResult<RootHistoryPage> {
        let Reply::RootHistory(result) = self.query(Command::RootHistory(params)).await? else {
            unreachable!()
        };
        Ok(result)
    }

    /// Opens a subscription from the applied root view. The returned ID can
    /// always be used to unsubscribe. Frame IDs change on a physical reconnect.
    pub fn subscribe_open(
        &self,
        params: SubscribeParams,
        frames: mpsc::UnboundedSender<SubscriptionFrame>,
    ) -> BridgeResult<RequestId> {
        let slot = self.inner.slot.lock().unwrap();
        let client = slot.current()?;
        let views = self.inner.views.lock().unwrap();
        let anchor = views
            .get(&params.tree_id)
            .filter(|view| {
                view.instance == client.negotiated.instance_id && view.head == params.after_seq
            })
            .ok_or_else(|| {
                BridgeError::invalid(
                    "subscribe from an applied root_view head on the current Core instance",
                )
            })?;
        let tree = params.tree_id.clone();
        let applied = params.after_seq;
        let id = RequestId::new()?;
        let feed = client.register_stream(id.clone(), params)?;
        let (retire, retired) = watch::channel(false);
        let acknowledged = Arc::new(Notify::new());
        self.inner.subscriptions.lock().unwrap().insert(
            id.clone(),
            ActiveSubscription {
                wire_id: id.clone(),
                client: client.clone(),
                applied,
                pending: None,
                retire,
                acknowledged: acknowledged.clone(),
            },
        );
        let stream = SubscriptionTask {
            logical_id: id.clone(),
            tree,
            workspace: anchor.workspace.clone(),
            frames,
            retired,
            acknowledged,
        };
        tokio::spawn(self.inner.clone().follow(stream, id.clone(), client, feed));
        Ok(id)
    }

    /// Acknowledges only the current wire ID and its sole delivered sequence.
    pub fn subscribe_applied(
        &self,
        subscription_id: &RequestId,
        seq: Sequence,
    ) -> BridgeResult<()> {
        let mut subscriptions = self.inner.subscriptions.lock().unwrap();
        let state = subscriptions
            .values_mut()
            .find(|sub| &sub.wire_id == subscription_id)
            .ok_or_else(|| {
                BridgeError::local("subscription_closed", "subscription is no longer active")
            })?;
        if state.client.error().is_some() {
            return Err(BridgeError::local(
                "subscription_closed",
                "subscription connection was lost",
            ));
        }
        if state.pending.as_ref().map(|(pending, _)| *pending) != Some(seq) {
            return Err(BridgeError::invalid(
                "sequence does not match the delivered frame",
            ));
        }
        state.pending = None;
        state.applied = seq;
        state.acknowledged.notify_one();
        Ok(())
    }

    pub async fn unsubscribe(&self, subscription_id: &RequestId) -> BridgeResult<()> {
        let active = {
            let mut subscriptions = self.inner.subscriptions.lock().unwrap();
            let logical_id = subscriptions.iter().find_map(|(id, sub)| {
                (id == subscription_id || &sub.wire_id == subscription_id).then(|| id.clone())
            });
            logical_id.and_then(|id| subscriptions.remove(&id))
        };
        if let Some(mut active) = active {
            active.retire.send_replace(true);
            active.pending = None;
            active.client.unsubscribe(active.wire_id).await?;
        }
        Ok(())
    }

    pub async fn start_turn(&self, params: StartTurnParams) -> BridgeResult<StartTurnResult> {
        let Reply::StartTurn(result) = self.write(Command::StartTurn(params)).await? else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn cancel_run(&self, params: RunParams) -> BridgeResult<()> {
        self.write(Command::CancelRun(params)).await?;
        Ok(())
    }

    pub async fn get_interaction(
        &self,
        params: InteractionParams,
    ) -> BridgeResult<InteractionDetail> {
        let Reply::Interaction(result) = self.query(Command::GetInteraction(params)).await? else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn answer_approval(&self, params: ApprovalParams) -> BridgeResult<()> {
        self.write(Command::AnswerApproval(params)).await?;
        Ok(())
    }

    pub async fn answer_question(&self, params: QuestionParams) -> BridgeResult<()> {
        self.write(Command::AnswerQuestion(params)).await?;
        Ok(())
    }

    pub async fn prepare_handoff(
        &self,
        params: PrepareHandoffParams,
    ) -> BridgeResult<PreparedHandoff> {
        let Reply::PrepareHandoff(result) = self.query(Command::PrepareHandoff(params)).await?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn get_turn_handoff(&self, params: RunParams) -> BridgeResult<Option<TurnHandoff>> {
        let Reply::TurnHandoff(result) = self.query(Command::GetTurnHandoff(params)).await? else {
            unreachable!()
        };
        Ok(result)
    }

    async fn query(&self, command: Command) -> BridgeResult<Reply> {
        self.inner.current()?.query(command).await
    }

    async fn write(&self, command: Command) -> BridgeResult<Reply> {
        let client = self.inner.current()?;
        let request = FrozenRequest::new(&client.negotiated, command)?;
        let lost = match client.exchange(&request).await {
            Ok(reply) => return Ok(reply),
            Err(ExchangeError::Lost(err)) => err,
            Err(err) => return Err(err.into_error()),
        };
        let unresolved = |reason: &BridgeError| {
            BridgeError::local(
                "run_unresolved",
                format!("{} receipt is unknown: {reason}", request.command.method()),
            )
            .with_id(request.id.clone())
        };
        if lost.code != "transport_error" {
            return Err(unresolved(&lost));
        }

        // Dropping the call future cancels this recovery. The connection gate
        // shares a completed reconnect between simultaneous writes and streams.
        let next = self
            .inner
            .connect(Some(&client))
            .await
            .map_err(|err| unresolved(&err))?;
        match next.exchange(&request).await {
            Ok(reply) => Ok(reply),
            Err(ExchangeError::Received(err)) => Err(err),
            Err(err) => Err(unresolved(&err.into_error())),
        }
    }
}

impl Drop for Bridge {
    fn drop(&mut self) {
        self.close();
    }
}

#[derive(Default)]
struct LinkSlot {
    client: Option<Arc<Client>>,
    reconnect_error: Option<BridgeError>,
    closed: bool,
}

impl LinkSlot {
    fn current(&self) -> BridgeResult<Arc<Client>> {
        if self.closed {
            return Err(closed());
        }
        let client = self
            .client
            .as_ref()
            .ok_or_else(|| BridgeError::local("not_connected", "Core has no open connection"))?;
        match client.error() {
            Some(err) => Err(err),
            None => Ok(client.clone()),
        }
    }
}

struct ViewAnchor {
    workspace: String,
    instance: CoreId,
    head: Sequence,
}

struct Inner {
    endpoint: Arc<Endpoint>,
    executable: PathBuf,
    connect_gate: AsyncMutex<()>,
    slot: Mutex<LinkSlot>,
    state: watch::Sender<ConnectionState>,
    views: Mutex<HashMap<CoreId, ViewAnchor>>,
    subscriptions: Mutex<HashMap<RequestId, ActiveSubscription>>,
}

impl Inner {
    fn current(&self) -> BridgeResult<Arc<Client>> {
        self.slot.lock().unwrap().current()
    }

    fn close(&self) {
        let mut slot = self.slot.lock().unwrap();
        if slot.closed {
            return;
        }
        slot.closed = true;
        if let Some(client) = slot.client.take() {
            client.close();
        }
        self.state.send_replace(ConnectionState::Closed);
        self.views.lock().unwrap().clear();
        for (_, sub) in self.subscriptions.lock().unwrap().drain() {
            sub.retire.send_replace(true);
        }
    }

    async fn connect(self: &Arc<Self>, failed: Option<&Arc<Client>>) -> BridgeResult<Arc<Client>> {
        let mut state = self.state.subscribe();
        tokio::select! {
            biased;
            _ = state.wait_for(|state| matches!(state, ConnectionState::Closed)) => Err(closed()),
            result = self.connect_serial(failed) => result,
        }
    }

    async fn connect_serial(
        self: &Arc<Self>,
        failed: Option<&Arc<Client>>,
    ) -> BridgeResult<Arc<Client>> {
        let _gate = self.connect_gate.lock().await;
        let initial = {
            let slot = self.slot.lock().unwrap();
            if slot.closed {
                return Err(closed());
            }
            if let Ok(client) = slot.current() {
                return Ok(client);
            }
            if let Some(failed) = failed {
                // A later physical connection may itself have already stopped.
                // A failure from an earlier link cannot move recovery along again.
                if slot
                    .client
                    .as_ref()
                    .is_none_or(|current| !Arc::ptr_eq(failed, current))
                {
                    return slot.current();
                }
                if let Some(err) = &slot.reconnect_error {
                    return Err(err.clone());
                }
            }
            self.state.send_replace(ConnectionState::Connecting);
            slot.client.is_none()
        };
        let mut attempt = ConnectionAttempt {
            inner: self,
            settled: false,
        };
        let result = async {
            let pipe = if initial {
                self.endpoint.dial_or_launch(&self.executable).await?
            } else {
                self.endpoint.dial().await?
            };
            Client::open(Box::new(pipe)).await
        }
        .await;

        let mut slot = self.slot.lock().unwrap();
        attempt.settled = true;
        if slot.closed {
            return Err(closed());
        }
        match result {
            Ok(client) => {
                if slot.client.as_ref().is_some_and(|prior| {
                    prior.negotiated.instance_id != client.negotiated.instance_id
                }) {
                    self.views.lock().unwrap().clear();
                }
                slot.client = Some(client.clone());
                slot.reconnect_error = None;
                self.state.send_replace(ConnectionState::Connected {
                    negotiated: client.negotiated.clone(),
                });
                let watched = client.clone();
                let owner = Arc::downgrade(self);
                tokio::spawn(async move {
                    let error = watched.disconnected().await;
                    if let Some(inner) = owner.upgrade() {
                        let slot = inner.slot.lock().unwrap();
                        if slot
                            .client
                            .as_ref()
                            .is_some_and(|current| Arc::ptr_eq(current, &watched))
                            && matches!(*inner.state.borrow(), ConnectionState::Connected { .. })
                        {
                            inner
                                .state
                                .send_replace(ConnectionState::Disconnected { error: Some(error) });
                        }
                    }
                });
                Ok(client)
            }
            Err(err) => {
                if !initial {
                    slot.reconnect_error = Some(err.clone());
                }
                self.state.send_replace(ConnectionState::Disconnected {
                    error: Some(err.clone()),
                });
                Err(err)
            }
        }
    }

    async fn follow(
        self: Arc<Self>,
        stream: SubscriptionTask,
        mut id: RequestId,
        mut client: Arc<Client>,
        mut feed: Feed,
    ) {
        let mut retired = stream.retired.clone();
        let error = loop {
            let outcome = tokio::select! {
                biased;
                _ = retired.wait_for(|value| *value) => break None,
                _ = stream.frames.closed() => break None,
                error = client.disconnected() => Err(error),
                result = self.consume(&stream, &id, &client, &mut feed) => result,
            };
            drop(feed);
            let err = outcome.expect_err("subscription consumption ends on an error");
            if err.code != "transport_error" {
                break Some(err);
            }
            let next = tokio::select! {
                biased;
                _ = retired.wait_for(|value| *value) => break None,
                _ = stream.frames.closed() => break None,
                result = self.connect(Some(&client)) => match result {
                    Ok(next) => next,
                    Err(err) => break Some(err),
                },
            };
            if next.negotiated.instance_id != client.negotiated.instance_id {
                break Some(BridgeError::local(
                    "instance_changed",
                    "reopen the tree on the new Core instance",
                ));
            }
            let new_id = match RequestId::new() {
                Ok(id) => id,
                Err(err) => break Some(err),
            };
            let mut subscriptions = self.subscriptions.lock().unwrap();
            let Some(active) = subscriptions.get_mut(&stream.logical_id) else {
                break None;
            };
            match next.register_stream(
                new_id.clone(),
                SubscribeParams {
                    tree_id: stream.tree.clone(),
                    after_seq: active.applied,
                },
            ) {
                Ok(next_feed) => feed = next_feed,
                Err(err) => break Some(err),
            }
            active.pending = None;
            active.wire_id = new_id.clone();
            active.client = next.clone();
            id = new_id;
            client = next;
        };
        let active = self
            .subscriptions
            .lock()
            .unwrap()
            .remove(&stream.logical_id);
        let _ = stream.frames.send(SubscriptionFrame::Ended {
            subscription_id: id.clone(),
            error,
        });
        if let Some(mut active) = active {
            active.pending = None;
            if active.client.error().is_none() {
                let _ = active.client.unsubscribe(id).await;
            }
        }
    }

    async fn consume(
        &self,
        stream: &SubscriptionTask,
        id: &RequestId,
        client: &Client,
        feed: &mut Feed,
    ) -> BridgeResult<()> {
        client.start_stream(feed).await?;
        loop {
            let Some(message) = feed.rx.recv().await else {
                return Err(client.disconnected().await);
            };
            let (frame, pending) = match message? {
                StreamFrame::Boundary(boundary) => (
                    SubscriptionFrame::Boundary {
                        subscription_id: id.clone(),
                        boundary,
                    },
                    None,
                ),
                StreamFrame::Data(data, charge) => {
                    let seq = data.sequence();
                    let frame = match data {
                        StreamData::Event(event) => SubscriptionFrame::Event {
                            subscription_id: id.clone(),
                            tree_id: stream.tree.clone(),
                            event,
                        },
                        StreamData::Snapshot(snapshot) => {
                            let root_view = read_root_view(
                                client,
                                RootViewParams {
                                    workspace: stream.workspace.clone(),
                                    tree_id: stream.tree.clone(),
                                },
                            )
                            .await?;
                            if root_view.head_seq < snapshot.snapshot_seq {
                                return Err(BridgeError::protocol(
                                    "root_view is older than the subscription snapshot",
                                ));
                            }
                            SubscriptionFrame::Snapshot {
                                subscription_id: id.clone(),
                                snapshot,
                                root_view: Box::new(root_view),
                            }
                        }
                    };
                    (frame, Some((seq, charge)))
                }
            };
            let needs_ack = pending.is_some();
            {
                let mut subscriptions = self.subscriptions.lock().unwrap();
                let state = subscriptions
                    .get_mut(&stream.logical_id)
                    .ok_or_else(closed)?;
                state.pending = pending;
                stream.frames.send(frame).map_err(|_| closed())?;
            }
            if needs_ack {
                loop {
                    let acknowledged = stream.acknowledged.notified();
                    let pending = self
                        .subscriptions
                        .lock()
                        .unwrap()
                        .get(&stream.logical_id)
                        .ok_or_else(closed)?
                        .pending
                        .is_some();
                    if !pending {
                        break;
                    }
                    acknowledged.await;
                }
            }
        }
    }
}

struct ConnectionAttempt<'a> {
    inner: &'a Inner,
    settled: bool,
}

impl Drop for ConnectionAttempt<'_> {
    fn drop(&mut self) {
        if !self.settled && !self.inner.slot.lock().unwrap().closed {
            self.inner
                .state
                .send_replace(ConnectionState::Disconnected {
                    error: Some(BridgeError::local(
                        "closed",
                        "Core connection attempt was canceled",
                    )),
                });
        }
    }
}

struct ActiveSubscription {
    wire_id: RequestId,
    client: Arc<Client>,
    applied: Sequence,
    pending: Option<(Sequence, FrameCharge)>,
    retire: watch::Sender<bool>,
    acknowledged: Arc<Notify>,
}

struct SubscriptionTask {
    logical_id: RequestId,
    tree: CoreId,
    workspace: String,
    frames: mpsc::UnboundedSender<SubscriptionFrame>,
    retired: watch::Receiver<bool>,
    acknowledged: Arc<Notify>,
}

async fn read_root_view(client: &Client, params: RootViewParams) -> BridgeResult<RootView> {
    let Reply::RootView(root) = client.query(Command::RootView(params)).await? else {
        unreachable!()
    };
    Ok(root)
}

fn closed() -> BridgeError {
    BridgeError::local("closed", "desktop Core bridge was closed")
}
