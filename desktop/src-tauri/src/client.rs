use std::collections::{HashMap, hash_map::Entry};
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};

use tokio::sync::{mpsc, oneshot, watch};

use crate::wire::types::*;
use crate::wire::{self, Command, Frame, Reply, Stream};

const MAX_STREAM_FRAMES: usize = 96;

pub(crate) struct Client {
    pub(crate) negotiated: Negotiated,
    router: Arc<Router>,
    writes: mpsc::Sender<Packet>,
}

impl Client {
    pub(crate) async fn open(mut io: Stream) -> BridgeResult<Arc<Self>> {
        let negotiated = wire::negotiate(&mut io).await?;
        let (writes, input) = mpsc::channel(1);
        let router = Arc::new(Router::default());
        tokio::spawn(pump(io, router.clone(), input));
        Ok(Arc::new(Self {
            negotiated,
            router,
            writes,
        }))
    }

    pub(crate) fn error(&self) -> Option<BridgeError> {
        self.router.closed.borrow().clone()
    }

    pub(crate) async fn disconnected(&self) -> BridgeError {
        self.router.disconnected().await
    }

    pub(crate) fn close(&self) {
        self.router
            .stop(BridgeError::local("closed", "Core connection was closed"));
    }

    pub(crate) async fn query(&self, command: Command) -> BridgeResult<Reply> {
        let request = FrozenRequest::new(&self.negotiated, command)?;
        self.exchange(&request)
            .await
            .map_err(ExchangeError::into_error)
    }

    pub(crate) async fn exchange(&self, request: &FrozenRequest) -> Result<Reply, ExchangeError> {
        let id = &request.id;
        if self.negotiated.instance_id != request.instance {
            return Err(ExchangeError::Unsent(
                BridgeError::local("instance_changed", "Core instance changed").with_id(id.clone()),
            ));
        }
        request
            .command
            .require_capabilities(&self.negotiated)
            .map_err(|err| ExchangeError::Unsent(err.with_id(id.clone())))?;

        let (tx, rx) = oneshot::channel();
        let started = Arc::new(AtomicBool::new(false));
        {
            let mut routes = self.router.routes.lock().unwrap();
            if let Some(err) = self.error() {
                return Err(ExchangeError::Unsent(err.with_id(id.clone())));
            }
            if let Entry::Vacant(slot) = routes.replies.entry(id.clone()) {
                slot.insert(Waiter {
                    tx,
                    started: started.clone(),
                    command: request.command.clone(),
                });
            } else {
                return Err(ExchangeError::Unsent(
                    BridgeError::local("request_id_conflict", "request is already in flight")
                        .with_id(id.clone()),
                ));
            }
        }
        let _guard = ReplyRegistration {
            router: &self.router,
            id,
        };
        let _ = self
            .writes
            .send(Packet {
                id: id.clone(),
                bytes: request.bytes.clone(),
            })
            .await;
        match rx.await {
            Ok(reply) => reply.map_err(ExchangeError::Received),
            Err(_) => {
                let err = self.disconnected().await.with_id(id.clone());
                if started.load(Ordering::Acquire) {
                    Err(ExchangeError::Lost(err))
                } else {
                    Err(ExchangeError::Unsent(err))
                }
            }
        }
    }

    pub(crate) fn register_stream(
        &self,
        id: RequestId,
        params: SubscribeParams,
    ) -> BridgeResult<Feed> {
        let (tx, rx) = mpsc::unbounded_channel();
        let after = params.after_seq;
        let tree = params.tree_id.clone();
        let bytes =
            wire::encode_request(&self.negotiated, &id, &Command::Subscribe(params))?.into();
        let mut routes = self.router.routes.lock().unwrap();
        if let Some(err) = self.error() {
            return Err(err);
        }
        let Entry::Vacant(slot) = routes.streams.entry(id.clone()) else {
            return Err(BridgeError::local(
                "request_id_conflict",
                "subscription is already in flight",
            ));
        };
        slot.insert(StreamRoute {
            tx,
            tree,
            position: Position::Boundary(after),
            started: false,
        });
        Ok(Feed {
            router: self.router.clone(),
            packet: Packet { id, bytes },
            rx,
        })
    }

    pub(crate) async fn start_stream(&self, feed: &Feed) -> BridgeResult<()> {
        if self.writes.send(feed.packet.clone()).await.is_err() {
            return Err(self.disconnected().await);
        }
        Ok(())
    }

    pub(crate) fn retire_stream(&self, id: &RequestId) {
        self.router.routes.lock().unwrap().streams.remove(id);
    }

    pub(crate) async fn unsubscribe(&self, subscription_id: RequestId) -> BridgeResult<()> {
        self.retire_stream(&subscription_id);
        self.query(Command::Unsubscribe(UnsubscribeParams { subscription_id }))
            .await?;
        Ok(())
    }
}

impl Drop for Client {
    fn drop(&mut self) {
        self.close();
    }
}

pub(crate) struct FrozenRequest {
    pub(crate) id: RequestId,
    pub(crate) command: Arc<Command>,
    instance: CoreId,
    bytes: Arc<[u8]>,
}

impl FrozenRequest {
    pub(crate) fn new(ack: &Negotiated, command: Command) -> BridgeResult<Self> {
        let id = RequestId::new()?;
        command
            .require_capabilities(ack)
            .map_err(|err| err.with_id(id.clone()))?;
        let bytes = wire::encode_request(ack, &id, &command)
            .map_err(|err| err.with_id(id.clone()))?
            .into();
        Ok(Self {
            id,
            command: Arc::new(command),
            instance: ack.instance_id.clone(),
            bytes,
        })
    }
}

pub(crate) enum ExchangeError {
    Unsent(BridgeError),
    Received(BridgeError),
    Lost(BridgeError),
}

impl ExchangeError {
    pub(crate) fn into_error(self) -> BridgeError {
        match self {
            Self::Unsent(err) | Self::Received(err) | Self::Lost(err) => err,
        }
    }
}

#[derive(Clone)]
struct Packet {
    id: RequestId,
    bytes: Arc<[u8]>,
}

pub(crate) struct Feed {
    router: Arc<Router>,
    packet: Packet,
    pub(crate) rx: mpsc::UnboundedReceiver<BridgeResult<StreamFrame>>,
}

impl Drop for Feed {
    fn drop(&mut self) {
        self.router
            .routes
            .lock()
            .unwrap()
            .streams
            .remove(&self.packet.id);
    }
}

pub(crate) enum StreamFrame {
    Boundary(SubscriptionBoundary),
    Data(StreamData, FrameCharge),
}

pub(crate) enum StreamData {
    Event(TreeEvent),
    Snapshot(TreeSnapshot),
}

impl StreamData {
    pub(crate) fn sequence(&self) -> Sequence {
        match self {
            Self::Event(event) => event.seq,
            Self::Snapshot(snapshot) => snapshot.snapshot_seq,
        }
    }
}

/// Charged from routing until the application confirms or the frame is discarded.
pub(crate) struct FrameCharge(Arc<AtomicUsize>);

impl Drop for FrameCharge {
    fn drop(&mut self) {
        self.0.fetch_sub(1, Ordering::Relaxed);
    }
}

#[derive(Default)]
struct Router {
    routes: Mutex<Routes>,
    closed: watch::Sender<Option<BridgeError>>,
    buffered: Arc<AtomicUsize>,
}

#[derive(Default)]
struct Routes {
    replies: HashMap<RequestId, Waiter>,
    streams: HashMap<RequestId, StreamRoute>,
}

struct Waiter {
    tx: oneshot::Sender<BridgeResult<Reply>>,
    started: Arc<AtomicBool>,
    command: Arc<Command>,
}

struct ReplyRegistration<'a> {
    router: &'a Router,
    id: &'a RequestId,
}

impl Drop for ReplyRegistration<'_> {
    fn drop(&mut self) {
        self.router.routes.lock().unwrap().replies.remove(self.id);
    }
}

struct StreamRoute {
    tx: mpsc::UnboundedSender<BridgeResult<StreamFrame>>,
    tree: CoreId,
    position: Position,
    started: bool,
}

enum Position {
    Boundary(Sequence),
    Snapshot(Sequence),
    Events(Sequence),
}

impl Router {
    fn stop(&self, reason: BridgeError) {
        let mut routes = self.routes.lock().unwrap();
        if self.closed.borrow().is_none() {
            self.closed.send_replace(Some(reason));
            routes.replies.clear();
            routes.streams.clear();
        }
    }

    async fn disconnected(&self) -> BridgeError {
        self.closed
            .subscribe()
            .wait_for(Option::is_some)
            .await
            .expect("router owns its disconnect signal")
            .clone()
            .expect("router stopped")
    }

    fn begin_write(&self, id: &RequestId) -> bool {
        let mut routes = self.routes.lock().unwrap();
        if let Some(waiter) = routes.replies.get(id) {
            waiter.started.store(true, Ordering::Release);
            true
        } else if let Some(stream) = routes.streams.get_mut(id) {
            stream.started = true;
            true
        } else {
            false
        }
    }

    fn route(&self, frame: Frame) -> BridgeResult<()> {
        let mut routes = self.routes.lock().unwrap();
        match frame {
            Frame::Result(id, reply) => Self::reply(&mut routes, &id, Ok(*reply)),
            Frame::Error(err) => {
                if let Some(id) = err.request_id.clone() {
                    Self::reply(&mut routes, &id, Err(err))
                } else {
                    Err(err)
                }
            }
            Frame::Event(id, tree, event) => {
                self.stream(&mut routes, &id, &tree, StreamData::Event(event))
            }
            Frame::Snapshot(id, snapshot) => {
                let tree = snapshot.tree_id.clone();
                self.stream(&mut routes, &id, &tree, StreamData::Snapshot(snapshot))
            }
            _ => Err(BridgeError::protocol("unexpected frame after hello_ack")),
        }
    }

    fn reply(routes: &mut Routes, id: &RequestId, result: BridgeResult<Reply>) -> BridgeResult<()> {
        if let Some(waiter) = routes.replies.remove(id) {
            if !waiter.started.load(Ordering::Acquire) {
                return Err(BridgeError::protocol("reply preceded its request"));
            }
            let reply = result.and_then(|reply| {
                if !waiter.command.accepts(&reply) {
                    return Err(BridgeError::protocol(format!(
                        "mismatched {} result",
                        waiter.command.method()
                    ))
                    .with_id(id.clone()));
                }
                Ok(reply)
            });
            let _ = waiter.tx.send(reply);
        } else if let Some(stream) = routes.streams.get_mut(id) {
            let Position::Boundary(after) = stream.position else {
                return Err(BridgeError::protocol("duplicate subscription boundary"));
            };
            if !stream.started {
                return Err(BridgeError::protocol(
                    "subscription boundary preceded its request",
                ));
            }
            match result {
                Ok(Reply::Subscribe(boundary)) => {
                    stream.position = match boundary.mode {
                        SubscriptionMode::Replay if boundary.head_seq >= after => {
                            Position::Events(after)
                        }
                        SubscriptionMode::Snapshot if boundary.head_seq > after => {
                            Position::Snapshot(boundary.head_seq)
                        }
                        _ => return Err(BridgeError::protocol("invalid subscription boundary")),
                    };
                    let _ = stream.tx.send(Ok(StreamFrame::Boundary(boundary)));
                }
                Ok(_) => return Err(BridgeError::protocol("mismatched subscribe result")),
                Err(err) => {
                    let _ = stream.tx.send(Err(err));
                    routes.streams.remove(id);
                }
            }
        }
        // A canceled request or a retired subscription can still have a reply on the wire.
        Ok(())
    }

    fn stream(
        &self,
        routes: &mut Routes,
        id: &RequestId,
        tree: &CoreId,
        frame: StreamData,
    ) -> BridgeResult<()> {
        let Some(stream) = routes.streams.get_mut(id) else {
            return Ok(());
        };
        if &stream.tree != tree {
            return Err(BridgeError::protocol(
                "subscription frame belongs to a different tree",
            ));
        }
        let seq = frame.sequence();
        match (&stream.position, &frame) {
            (Position::Snapshot(head), StreamData::Snapshot(_)) if seq == *head => {}
            (Position::Events(previous), StreamData::Event(_)) if Some(seq) == previous.next() => {}
            (Position::Boundary(_), _) => {
                return Err(BridgeError::protocol(
                    "stream frame preceded its subscription boundary",
                ));
            }
            _ => {
                return Err(BridgeError::protocol(
                    "stream sequence does not match its subscription boundary",
                ));
            }
        }
        stream.position = Position::Events(seq);
        let prior = self.buffered.fetch_add(1, Ordering::Relaxed);
        let charge = FrameCharge(self.buffered.clone());
        if prior >= MAX_STREAM_FRAMES {
            return Err(BridgeError::local(
                "slow_consumer",
                "connection exceeded its 96-frame stream budget",
            ));
        }
        let _ = stream.tx.send(Ok(StreamFrame::Data(frame, charge)));
        Ok(())
    }
}

async fn pump(io: Stream, router: Arc<Router>, mut input: mpsc::Receiver<Packet>) {
    let (mut read, mut write) = tokio::io::split(io);
    let reason = tokio::select! {
        biased;
        reason = router.disconnected() => reason,
        reason = async {
            loop {
                let frame = wire::read_ready(&mut read).await;
                if let Err(err) = frame.and_then(|frame| router.route(frame)) {
                    break err;
                }
                // Let writes and shutdown make progress even when multiple frames are ready.
                tokio::task::consume_budget().await;
            }
        } => reason,
        result = async {
            while let Some(packet) = input.recv().await {
                if router.begin_write(&packet.id) {
                    wire::write_ready(&mut write, &packet.bytes).await?;
                }
            }
            Err::<(), _>(BridgeError::local("closed", "Core writer was closed"))
        } => result.expect_err("write pump ends only on an error"),
    };
    drop(read);
    drop(write);
    router.stop(reason);
}
