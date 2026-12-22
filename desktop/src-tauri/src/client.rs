use std::collections::{HashMap, VecDeque, hash_map::Entry};
use std::os::windows::io::OwnedHandle;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};

use tokio::sync::{Notify, Semaphore, mpsc, oneshot, watch};

use crate::endpoint::Pipe;
use crate::wire::types::*;
use crate::wire::{self, Command, Frame, Reply, Stream};

use crate::wire::{MAX_STREAM_BYTES, MAX_STREAM_FRAMES};
#[cfg(test)]
mod update_tests;

const MAX_HANDOFF_PREVIEWS: usize = 2;
const MAX_WRITE_RESERVATIONS: usize = 32;
const MAX_INSPECTION_TICKETS: usize = 32;

pub(crate) struct Client {
    pub(crate) negotiated: Negotiated,
    pub(crate) server: Arc<OwnedHandle>,
    router: Arc<Router>,
    writes: mpsc::Sender<Packet>,
    previews: Semaphore,
}

impl Client {
    pub(crate) async fn open(io: Pipe) -> BridgeResult<Arc<Self>> {
        Self::open_with_router(io, Arc::default(), true).await
    }

    async fn open_with_router(
        pipe: Pipe,
        router: Arc<Router>,
        main: bool,
    ) -> BridgeResult<Arc<Self>> {
        let server = pipe.server.clone();
        let mut io: Stream = Box::new(pipe);
        let mut negotiated = wire::negotiate(&mut io).await?;
        if main {
            wire::negotiate_extensions(&mut io, &mut negotiated).await?;
        }
        let (writes, input) = mpsc::channel(1);
        tokio::spawn(pump(io, router.clone(), input, negotiated.clone()));
        Ok(Arc::new(Self {
            negotiated,
            server,
            router,
            writes,
            previews: Semaphore::new(MAX_HANDOFF_PREVIEWS),
        }))
    }

    pub(crate) fn error(&self) -> Option<BridgeError> {
        self.router.closed.borrow().clone()
    }

    pub(crate) async fn disconnected(&self) -> BridgeError {
        self.router.disconnected().await
    }

    // Preserve the first pending acknowledgement (possibly a snapshot)
    // and coalesce any subsequent event batches into one cumulative prefix.
    pub(crate) fn applied(&self, id: &RequestId, seq: Sequence) -> BridgeResult<()> {
        let mut routes = self.router.routes.lock().unwrap();
        let stream = routes.streams.get_mut(id).ok_or_else(|| {
            BridgeError::local("subscription_closed", "subscription is no longer active")
        })?;
        stream.confirm.truncate(1);
        stream.confirm.push_back(seq);
        self.router.confirm_ready.notify_one();
        Ok(())
    }

    pub(crate) fn close(&self) {
        self.router
            .stop(BridgeError::local("closed", "Core connection was closed"));
    }

    pub(crate) fn pause_for_update(&self) -> BridgeResult<oneshot::Sender<()>> {
        if self.router.inspection.is_some()
            || self.negotiated.mode != Mode::Persistent
            || !self.negotiated.supports(Capability::Core)
        {
            return Err(BridgeError::local("instance_changed", ""));
        }
        // Freeze admission under the same lock that registers new exchanges.
        // A pending write must still receive its original receipt.
        let mut routes = self.router.routes.lock().unwrap();
        if let Some(error) = self.error() {
            return Err(error);
        }
        if routes
            .replies
            .values()
            .any(|r| ipc_method(r.command.method()).is_some_and(|m| m.write))
            || routes.inspections.iter().any(|t| {
                t.router.is_some()
                    && matches!(
                        t.method,
                        "model_metadata_refresh" | "official_cli_update_apply"
                    )
            })
        {
            return Err(BridgeError::local("busy", "pending write"));
        }
        let (pause, cancelled) = oneshot::channel();
        routes.update_cancel = Some(cancelled);
        self.router.stop_locked(
            &mut routes,
            BridgeError::local("not_connected", "desktop update"),
        );
        Ok(pause)
    }

    pub(crate) async fn query(&self, command: Command) -> BridgeResult<Reply> {
        // Cover the frozen request, writer backlog and uncollected reply.
        let _preview = if matches!(command, Command::PrepareHandoff(_)) {
            Some(self.previews.try_acquire().map_err(|_| {
                BridgeError::local("slow_consumer", "too many pending handoff previews")
            })?)
        } else {
            None
        };
        let request = FrozenRequest::new(&self.negotiated, command)?;
        self.exchange(&request)
            .await
            .map_err(ExchangeError::into_error)
    }

    pub(crate) fn reserve_write(
        &self,
        capability: Capability,
        method: &'static str,
        instance: &CoreId,
    ) -> BridgeResult<RequestId> {
        // Compare with the very ACK whose router will hold the ticket.
        if instance != &self.negotiated.instance_id {
            return Err(BridgeError::local(
                "instance_changed",
                "Core instance changed",
            ));
        }
        if !ipc_method(method).is_some_and(|m| m.write && m.group == capability) {
            return Err(BridgeError::invalid("invalid write reservation"));
        }
        if !self.negotiated.allows(method) {
            return Err(BridgeError::local("unsupported_command", format!("{method} unavailable")));
        }
        let id = RequestId::new()?;
        // Only IDs and methods live here. Bound abandoned reservations, e.g.
        // when the WebView never receives the preparation response.
        let mut routes = self.router.routes.lock().unwrap();
        if let Some(error) = self.error() {
            return Err(error);
        }
        if routes.reservations.len() == MAX_WRITE_RESERVATIONS {
            routes.reservations.pop_front();
        }
        routes.reservations.push_back((id.clone(), method));
        Ok(id)
    }

    pub(crate) fn take_write(
        &self,
        ticket: RequestId,
        command: Command,
    ) -> BridgeResult<FrozenRequest> {
        // Consume the original ID on this physical connection. A new ACK
        // has a new router, even when reconnecting to the same instance.
        let id = {
            let mut routes = self.router.routes.lock().unwrap();
            let index = routes
                .reservations
                .iter()
                .position(|(id, method)| *id == ticket && *method == command.method())
                .ok_or_else(|| BridgeError::local("instance_changed", "stale write reservation"))?;
            routes.reservations.remove(index).unwrap().0
        };
        if matches!(&command, Command::StartTurn(_)) && !command.is_reserved_start(&self.negotiated)
        {
            return Err(BridgeError::invalid("unexpected start_turn ticket"));
        }
        FrozenRequest::with_id(&self.negotiated, command, id)
    }

    pub(crate) fn reserve_inspection(
        &self,
        capability: InspectionMethod,
        instance: &CoreId,
    ) -> BridgeResult<RequestId> {
        if instance != &self.negotiated.instance_id {
            return Err(BridgeError::local(
                "instance_changed",
                "Core instance changed",
            ));
        }
        if !self.negotiated.allows(capability.name()) {
            return Err(BridgeError::local("unsupported_command", "inspection unavailable"));
        }
        let id = RequestId::new()?;
        let mut routes = self.router.routes.lock().unwrap();
        if let Some(error) = self.error() {
            return Err(error);
        }
        // An abandoned preparation may be evicted, never an active connection.
        let tickets = &mut routes.inspections;
        if tickets.len() == MAX_INSPECTION_TICKETS {
            let index = tickets
                .iter()
                .position(|t| t.router.is_none())
                .ok_or_else(|| BridgeError::local("inspection_busy", "inspection limit reached"))?;
            tickets.remove(index);
        }
        tickets.push_back(InspectionTicket {
            id: id.clone(),
            method: capability.name(),
            router: None,
        });
        Ok(id)
    }

    pub(crate) fn take_inspection<'a>(
        &'a self,
        id: &'a RequestId,
        command: Command,
    ) -> BridgeResult<(Inspection<'a>, FrozenRequest)> {
        // Install the dedicated router before dialing. Its normal stop signal
        // cancels setup and serializes cancellation with begin_write and reply.
        let inspection = {
            let mut routes = self.router.routes.lock().unwrap();
            let ticket = routes
                .inspections
                .iter_mut()
                .find(|t| &t.id == id && t.method == command.method() && t.router.is_none())
                .ok_or_else(|| BridgeError::local("cancelled", "inspection ticket expired"))?;
            let router = Arc::new(Router {
                inspection: Some(ticket.id.clone()),
                ..Router::default()
            });
            ticket.router = Some(router.clone());
            Inspection {
                main: self,
                id,
                router,
            }
        };
        let request = FrozenRequest::with_id(&self.negotiated, command, id.clone())?;
        Ok((inspection, request))
    }

    pub(crate) fn cancel_inspection(&self, capability: InspectionMethod, id: &RequestId) {
        let mut routes = self.router.routes.lock().unwrap();
        routes
            .inspections
            .retain(|t| &t.id != id || t.method != capability.name());
    }

    pub(crate) async fn exchange(&self, request: &FrozenRequest) -> Result<Reply, ExchangeError> {
        let id = &request.id;
        if self.negotiated.instance_id != request.ack.instance_id {
            return Err(ExchangeError::Unsent(
                BridgeError::local("instance_changed", "Core instance changed").with_id(id.clone()),
            ));
        }
        // These permissions affect admission without appearing in the frozen
        // parameters. Even plain text can register a drawing tool.
        let changed = |cap| request.ack.supports(cap) != self.negotiated.supports(cap);
        let start_changed = match request.command.as_ref() {
            Command::StartTurn(_) | Command::WorkflowStart(_) => {
                changed(Capability::Media)
                    || changed(Capability::Profiles)
                    || matches!(request.command.as_ref(), Command::StartTurn(_))
                        && request.ack.mode != self.negotiated.mode
            }
            Command::UpdateSharedContext(_) => request.ack.mode != self.negotiated.mode,
            _ => false,
        };
        let recall_changed = matches!(
            request.command.as_ref(),
            Command::StartTurn(_) | Command::SteerTurn(_)
        ) && request.ack.supports_shared_context() != self.negotiated.supports_shared_context();
        if start_changed
            || recall_changed
            || request.command.may_use_video()
                && request.ack.supports_video_input() != self.negotiated.supports_video_input()
        {
            return Err(ExchangeError::Unsent(
                BridgeError::local("unsupported_command", "start permissions changed")
                    .with_id(id.clone()),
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
            if !routes.streams.contains_key(id)
                && let Entry::Vacant(slot) = routes.replies.entry(id.clone())
            {
                slot.insert(Waiter {
                    tx,
                    started: started.clone(),
                    command: request.command.clone(),
                    video: self.negotiated.supports_video_input(),
                    reserved_start: request.command.is_reserved_start(&self.negotiated),
                    local_command: self.negotiated.supports_local_command(),
                    turn_effort: self.negotiated.supports(Capability::Core) || self.negotiated.supports(Capability::Profiles),
                    model_fallback_notice: self
                        .negotiated
                        .supports(Capability::Core),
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

    pub(crate) fn register_stream(&self, id: RequestId, command: Command) -> BridgeResult<Feed> {
        command.require_capabilities(&self.negotiated)?;
        let (tree, position) = match &command {
            Command::Subscribe(p) => (p.tree_id.clone(), Position::Boundary(p.after_seq)),
            Command::WorkflowSubscribe(p) => (
                p.tree_id.clone(),
                Position::WorkflowBoundary(p.after_state_seq),
            ),
            _ => return Err(BridgeError::invalid("expected a stream command")),
        };
        // The boundary and an ordered workflow terminal have their own slots.
        let (tx, rx) = mpsc::channel(MAX_STREAM_FRAMES + 2);
        let (overflow, slow) = watch::channel(false);
        let bytes = wire::encode_request(&self.negotiated, &id, &command)?.into();
        let mut routes = self.router.routes.lock().unwrap();
        if let Some(err) = self.error() {
            return Err(err);
        }
        if routes.replies.contains_key(&id) {
            return Err(BridgeError::local(
                "request_id_conflict",
                "request is already in flight",
            ));
        }
        let Entry::Vacant(slot) = routes.streams.entry(id.clone()) else {
            return Err(BridgeError::local(
                "request_id_conflict",
                "subscription is already in flight",
            ));
        };
        slot.insert(StreamRoute {
            tx,
            overflow,
            budget: Arc::default(),
            confirm: VecDeque::new(),
            tree,
            position,
            started: false,
        });
        Ok(Feed {
            router: self.router.clone(),
            packet: Packet { id, bytes },
            rx,
            slow,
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

struct InspectionTicket {
    id: RequestId,
    method: &'static str,
    router: Option<Arc<Router>>,
}

impl Drop for InspectionTicket {
    fn drop(&mut self) {
        if let Some(router) = &self.router {
            router.stop(BridgeError::local("cancelled", "inspection cancelled"));
        }
    }
}

pub(crate) struct Inspection<'a> {
    main: &'a Client,
    id: &'a RequestId,
    router: Arc<Router>,
}

impl Inspection<'_> {
    pub(crate) async fn cancelled(&self) -> BridgeError {
        self.router.disconnected().await
    }

    pub(crate) async fn open(&self, io: Pipe) -> BridgeResult<Arc<Client>> {
        Client::open_with_router(io, self.router.clone(), false).await
    }
}

impl Drop for Inspection<'_> {
    fn drop(&mut self) {
        let mut routes = self.main.router.routes.lock().unwrap();
        routes.inspections.retain(|t| &t.id != self.id);
    }
}

pub(crate) struct FrozenRequest {
    pub(crate) id: RequestId,
    pub(crate) command: Arc<Command>,
    ack: Negotiated,
    bytes: Arc<[u8]>,
}

impl FrozenRequest {
    pub(crate) fn new(ack: &Negotiated, command: Command) -> BridgeResult<Self> {
        // A reserved write may only use the original ID consumed by take_write.
        if command.is_reserved_start(ack)
            || command.is_session_write()
            || matches!(&command, Command::SteerTurn(_) | Command::WithdrawSteer(_) | Command::UpdateSharedContext(_))
            || command.chunked_upload()
            || matches!(
                &command,
                Command::MediaUpload(_) | Command::MediaExport(_) | Command::ModelRuleSave(_)
            )
        {
            return Err(profile_use_error(BridgeError::invalid(
                "write requires a ticket",
            )));
        }
        if command.is_workflow_write()
            || command.is_workflow_control()
            || matches!(&command, Command::WorkflowStart(_))
        {
            return Err(workflow_error(BridgeError::invalid(
                "workflow write requires a ticket",
            )));
        }
        Self::with_id(ack, command, RequestId::new()?)
    }

    fn with_id(ack: &Negotiated, command: Command, id: RequestId) -> BridgeResult<Self> {
        command
            .require_capabilities(ack)
            .map_err(|err| err.with_id(id.clone()))?;
        let bytes = wire::encode_request(ack, &id, &command)
            .map_err(|err| err.with_id(id.clone()))?
            .into();
        Ok(Self {
            id,
            command: Arc::new(command),
            ack: ack.clone(),
            bytes,
        })
    }
}

pub(crate) enum ExchangeError {
    Unsent(BridgeError),
    Received(BridgeError),
    Lost(BridgeError),
    UnverifiedHandoff(BridgeError, CoreId),
}

impl ExchangeError {
    pub(crate) fn into_error(self) -> BridgeError {
        match self {
            Self::Unsent(err)
            | Self::Received(err)
            | Self::Lost(err)
            | Self::UnverifiedHandoff(err, _) => err,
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
    pub(crate) rx: mpsc::Receiver<BridgeResult<StreamFrame>>,
    pub(crate) slow: watch::Receiver<bool>,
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
    WorkflowBoundary(WorkflowSubscription),
    WorkflowError(BridgeError),
    Data(StreamData, FrameCharge),
}

pub(crate) enum StreamData {
    Event(TreeEvent),
    EventsBatch(Vec<TreeEvent>),
    Snapshot(TreeSnapshot),
    Workflow(WorkflowDelta),
}

impl StreamData {
    pub(crate) fn sequence(&self) -> Sequence {
        match self {
            Self::Event(event) => event.seq,
            Self::EventsBatch(events) => events.last().unwrap().seq,
            Self::Snapshot(snapshot) => snapshot.snapshot_seq,
            Self::Workflow(delta) => delta.state_seq,
        }
    }
}

#[derive(Default)]
struct Budget {
    frames: usize,
    bytes: usize,
}

/// Charged from routing until the application confirms or the frame is discarded.
pub(crate) struct FrameCharge {
    budget: Arc<Mutex<Budget>>,
    frames: usize,
    bytes: usize,
}

impl Drop for FrameCharge {
    fn drop(&mut self) {
        let mut used = self.budget.lock().unwrap();
        used.frames -= self.frames;
        used.bytes -= self.bytes;
    }
}

#[derive(Default)]
struct Router {
    inspection: Option<RequestId>,
    routes: Mutex<Routes>,
    closed: watch::Sender<Option<BridgeError>>,
    confirm_ready: Notify,
}

#[derive(Default)]
struct Routes {
    update_cancel: Option<oneshot::Receiver<()>>,
    packet_write: Option<PacketWrite>,
    replies: HashMap<RequestId, Waiter>,
    streams: HashMap<RequestId, StreamRoute>,
    reservations: VecDeque<(RequestId, &'static str)>,
    inspections: VecDeque<InspectionTicket>,
}

enum PacketWrite {
    Pending(RequestId),
    Replied,
}

struct Waiter {
    video: bool,
    reserved_start: bool,
    local_command: bool,
    turn_effort: bool,
    model_fallback_notice: bool,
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
    tx: mpsc::Sender<BridgeResult<StreamFrame>>,
    overflow: watch::Sender<bool>,
    budget: Arc<Mutex<Budget>>,
    confirm: VecDeque<Sequence>,
    tree: CoreId,
    position: Position,
    started: bool,
}

enum Position {
    Boundary(Sequence),
    Snapshot(Sequence),
    Events(Sequence),
    WorkflowBoundary(Sequence),
    WorkflowDeltas(Sequence),
}

impl Position {
    fn workflow(&self) -> bool {
        matches!(self, Self::WorkflowBoundary(_) | Self::WorkflowDeltas(_))
    }
}

impl Router {
    fn stop(&self, reason: BridgeError) {
        self.stop_locked(&mut self.routes.lock().unwrap(), reason);
    }

    fn stop_locked(&self, routes: &mut Routes, mut reason: BridgeError) {
        if self.closed.borrow().is_none() {
            // Shared disconnection state has no request owner. Each exchange
            // restores its own local ID when its reply channel closes.
            reason.diagnostic = None;
            reason.request_id = None;
            // Decoder diagnostics can quote private input before a frame is
            // routed. Sanitize once for all connection and stream observers.
            if reason.code == "protocol_error" {
                reason.detail = None;
            }
            routes.inspections.clear();
            self.closed.send_replace(Some(reason));
            routes.replies.clear();
            routes.streams.clear();
            routes.reservations.clear();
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
        } else if let Some(stream) = routes.streams.get_mut(id) {
            stream.started = true;
        } else {
            return false;
        }
        routes.packet_write = Some(PacketWrite::Pending(id.clone()));
        true
    }

    fn next_confirmation(&self) -> Option<(RequestId, Sequence)> {
        let mut routes = self.routes.lock().unwrap();
        routes.streams.iter_mut().find_map(|(id, stream)| {
            stream.confirm.pop_front().map(|seq| (id.clone(), seq))
        })
    }

    fn preview_pending(&self) -> bool {
        self.routes.lock().unwrap().replies.values().any(|waiter| {
            matches!(waiter.command.as_ref(), Command::PrepareHandoff(_))
                && waiter.started.load(Ordering::Acquire)
        })
    }

    fn route(&self, frame: Frame, frame_size: usize) -> BridgeResult<()> {
        let mut routes = self.routes.lock().unwrap();
        if let Frame::Result(id, reply) = &frame
            && matches!(
                reply.as_ref(),
                Reply::Checkpoint(_)
                    | Reply::PrepareHandoff(_)
                    | Reply::SharedContext(_)
                    | Reply::TurnHandoff(_)
                    | Reply::TaskNotebook(_)
                    | Reply::RootWorktreeBranches(_)
                    | Reply::RootWorktreeCreate(_)
                    | Reply::RootWorktreeDiff(_)
                    | Reply::RootWorktreeClean(_)
            )
            && !routes.replies.get(id).is_some_and(|waiter| waiter.command.accepts(reply))
        {
            return Err(BridgeError::protocol("unexpected private reply"));
        }
        // Only the registered command determines the receipt budget. Check
        // the original size (including the header) before settling the waiter.
        if frame_size > wire::MAX_RECEIPT {
            let id = match &frame {
                Frame::Result(id, _) => Some(id),
                Frame::Error(error) => error.request_id.as_ref(),
                _ => None,
            };
            if let Some(id) = id
                && let Some(waiter) = routes.replies.get(id)
                && ipc_method(waiter.command.method()).unwrap().write
            {
                return Err(BridgeError::protocol("oversized write receipt").with_id(id.clone()));
            }
        }
        if let Some(id) = &self.inspection {
            // This pipe has exactly one request. No other ID or stream can
            // be a late frame, and a malformed reply cannot settle a refresh.
            let invalid = || BridgeError::protocol("invalid inspection reply");
            let waiter = routes.replies.remove(id).ok_or_else(invalid)?;
            if !waiter.started.load(Ordering::Acquire) {
                return Err(invalid());
            }
            let reply = match frame {
                Frame::Result(got, value) if &got == id && waiter.command.accepts(&value) => {
                    Ok(*value)
                }
                Frame::Error(err)
                    if err.request_id.as_ref() == Some(id)
                        && err.diagnostic.is_none()
                        && inspection_peer_code(&err.code)
                        && (!err.has_model_check()
                            || matches!(waiter.command.as_ref(), Command::OfficialModelsDiscover(p)
                                if p.product == OfficialModelsProduct::Codex)) =>
                {
                    Err(inspection_error(err))
                }
                _ => return Err(invalid()),
            };
            let _ = waiter.tx.send(reply);
            return Ok(());
        }
        match frame {
            Frame::Result(id, reply) => self.reply(&mut routes, &id, Ok(*reply), frame_size),
            Frame::Error(err) if err.has_model_check() => {
                Err(BridgeError::protocol("unexpected model discovery check"))
            }
            Frame::Error(err) => {
                if let Some(id) = err.request_id.clone() {
                    self.reply(&mut routes, &id, Err(err), frame_size)
                } else {
                    Err(err)
                }
            }
            Frame::Event(id, tree, event) => {
                self.stream(&mut routes, &id, &tree, StreamData::Event(event), frame_size)
            }
            Frame::EventsBatch(id, tree, events) => {
                self.stream(&mut routes, &id, &tree, StreamData::EventsBatch(events), frame_size)
            }
            Frame::Snapshot(id, snapshot) => {
                let tree = snapshot.tree_id.clone();
                self.stream(&mut routes, &id, &tree, StreamData::Snapshot(snapshot), frame_size)
            }
            Frame::WorkflowDelta(id, delta) => {
                let tree = delta.tree_id.clone();
                self.stream(&mut routes, &id, &tree, StreamData::Workflow(delta), frame_size)
            }
            Frame::WorkflowGap(id) => self.workflow_gap(&mut routes, &id),
            _ => Err(BridgeError::protocol("unexpected frame after hello_ack")),
        }
    }

    fn reply(
        &self,
        routes: &mut Routes,
        id: &RequestId,
        result: BridgeResult<Reply>,
        frame_size: usize,
    ) -> BridgeResult<()> {
        if let Some((local_id, waiter)) = routes.replies.remove_entry(id) {
            if !waiter.started.load(Ordering::Acquire) {
                return Err(BridgeError::protocol("reply preceded its request"));
            }
            // Only the expected receipt or a recognized, size-checked error
            // can settle a protected write.
            let credential = matches!(
                waiter.command.as_ref(),
                Command::CredentialSet(_) | Command::CredentialDelete(_)
            );
            let session = waiter.command.is_session_write();
            let task_cancel = matches!(waiter.command.as_ref(), Command::CancelTask(_));
            let run_write = matches!(
                waiter.command.as_ref(),
                Command::AnswerQuestion(_) | Command::AnswerApproval(_) | Command::CancelRun(_)
            );
            let profile = matches!(
                waiter.command.as_ref(),
                Command::ProfileSave(_) | Command::ProfileArchive(_) | Command::ProfileDelete(_)
            );
            // Error frames carry no method. Only the registered command can
            // decide whether an error actually settles this write.
            let private_error: Option<fn(&str) -> bool> = match waiter.command.as_ref() {
                Command::RootWorktreeCreate(_) | Command::RootWorktreeClean(_) => Some(root_worktree_receipt_error),
                Command::UpdateSharedContext(_) => Some(shared_receipt_error),
                Command::SteerTurn(_) | Command::WithdrawSteer(_) => Some(steer_receipt_error),
                Command::ModelRuleSave(_) => Some(model_rule_receipt_error),
                Command::MediaUpload(_) | Command::MediaUploadBegin(_) => {
                    Some(media_upload_receipt_error)
                }
                Command::MediaUploadChunk(_) | Command::MediaUploadCommit(_) => {
                    Some(media_chunk_or_commit_error)
                }
                Command::MediaExport(_) => Some(media_export_receipt_error),
                Command::StartTurn(p) if waiter.reserved_start || p.handoff.is_some() => {
                    Some(profile_use_receipt_error)
                }
                _ => None,
            };
            let workflow_write = waiter.command.is_workflow_write();
            let workflow_start = matches!(waiter.command.as_ref(), Command::WorkflowStart(_));
            let workflow_control = waiter.command.is_workflow_control();
            let allowed = |err: &BridgeError| {
                ipc_method(waiter.command.method()).unwrap().errors.contains(&err.code.as_str())
            };
            let reply = match result {
                Ok(reply)
                    if waiter.command.accepts(&reply)
                        && (waiter.local_command || !reply.contains_local_command())
                        && (waiter.turn_effort || !reply.contains_turn_effort())
                        && (waiter.video || !reply.contains_video())
                        && (waiter.model_fallback_notice || !reply.contains_model_fallback()) =>
                {
                    Ok(reply)
                }
                // A storage failure can follow consumption. Only a matching,
                // sanitized refusal can release a confirmed interaction.
                Err(err)
                    if run_write
                        && allowed(&err)
                        && err.detail.is_none()
                        && err.supported_major.is_none()
                        && err.diagnostic.is_none()
                        && err.failure.is_none()
                        && !matches!(
                            err.code.as_str(),
                            "storage_error"
                                | "receipt_too_large"
                                | "invalid_result"
                                | "protocol_error"
                                | "request_id_conflict"
                        ) =>
                {
                    Err(err)
                }
                _ if run_write => Err(BridgeError::local(
                    "run_unresolved",
                    "unconfirmed write receipt",
                )
                .with_id(local_id)),
                Err(err)
                    if private_error.is_some_and(|accepts| accepts(&err.code))
                        && allowed(&err)
                        && err.detail.is_none()
                        && err.supported_major.is_none()
                        && err.diagnostic.is_none() =>
                {
                    if matches!(waiter.command.as_ref(), Command::RootWorktreeCreate(_) | Command::RootWorktreeClean(_)) {
                        Err(root_worktree_error(err.with_id(local_id)))
                    } else if matches!(waiter.command.as_ref(), Command::UpdateSharedContext(_)) {
                        Err(shared_error(err.with_id(local_id)))
                    } else if matches!(waiter.command.as_ref(), Command::ModelRuleSave(_)) {
                        Err(model_rule_error(err.with_id(local_id)))
                    } else if matches!(
                        waiter.command.as_ref(),
                        Command::SteerTurn(_) | Command::WithdrawSteer(_)
                    ) {
                        Err(steering_error(err.with_id(local_id)))
                    } else {
                        Err(profile_use_error(err.with_id(local_id)))
                    }
                }
                _ if private_error.is_some() => Err(profile_use_error(
                    BridgeError::local("run_unresolved", "invalid write receipt").with_id(local_id),
                )),
                Err(err)
                    if workflow_control && allowed(&err) && workflow_control_receipt_error(&err, frame_size) =>
                {
                    Err(workflow_control_error(err.with_id(local_id)))
                }
                _ if workflow_control => Err(workflow_control_error(
                    BridgeError::local("run_unresolved", "invalid workflow control receipt")
                        .with_id(local_id),
                )),
                Err(err) if workflow_start && allowed(&err) && workflow_start_receipt_error(&err, frame_size) => {
                    Err(workflow_start_error(err.with_id(local_id)))
                }
                _ if workflow_start => Err(workflow_start_error(
                    BridgeError::local("run_unresolved", "invalid workflow start receipt")
                        .with_id(local_id),
                )),
                // Check the original frame before the general workflow path
                // can replace an unknown peer code with command_failed.
                Err(err) if workflow_write && allowed(&err) && workflow_receipt_error(&err, frame_size) => {
                    Err(workflow_peer_error(err.with_id(local_id)))
                }
                _ if workflow_write => Err(workflow_error(
                    BridgeError::local("run_unresolved", "invalid workflow receipt")
                        .with_id(local_id),
                )),
                Ok(_) => {
                    if credential {
                        return Err(BridgeError::protocol("invalid credential receipt"));
                    }
                    if session || task_cancel {
                        return Err(BridgeError::protocol("invalid session write receipt"));
                    }
                    if profile {
                        return Err(BridgeError::protocol("invalid profile write receipt"));
                    }
                    Err(BridgeError::protocol(format!(
                        "mismatched {} result",
                        waiter.command.method()
                    ))
                    .with_id(id.clone()))
                }
                Err(err) if matches!(waiter.command.as_ref(), Command::ReadTaskNotebook(_)) => {
                    // Only the code and the local request ID may leave this private read.
                    let code = if allowed(&err) {
                        err.code.as_str()
                    } else {
                        "protocol_error"
                    };
                    Err(BridgeError::local(code, "").with_id(local_id))
                }
                Err(err) if matches!(waiter.command.as_ref(), Command::RootWorktreeBranches(_) | Command::RootWorktreeDiff(_)) => {
                    if wire::fits_longest_id(frame_size, &local_id) {
                        Err(root_worktree_error(err.with_id(local_id)))
                    } else {
                        Err(BridgeError::protocol("oversized root worktree error").with_id(local_id))
                    }
                }
                Err(err) if matches!(
                    waiter.command.as_ref(),
                    Command::WorkspaceDiff(_) | Command::WorkspaceGitSummary(_)
                ) => {
                    if wire::fits_longest_id(frame_size, &local_id) {
                        Err(workspace_diff_error(err.with_id(local_id)))
                    } else {
                        Err(BridgeError::protocol("oversized workspace Git error").with_id(local_id))
                    }
                }
                Err(_)
                    if matches!(waiter.command.as_ref(), Command::MediaRead(_))
                        && frame_size > wire::MAX_PAYLOAD =>
                {
                    Err(BridgeError::protocol("oversized media error").with_id(local_id))
                }
                Err(err) if matches!(waiter.command.as_ref(), Command::WorkflowView(_)) => {
                    Err(workflow_view_peer_error(err.with_id(local_id)))
                }
                Err(err) if waiter.command.is_workflow() => {
                    Err(workflow_peer_error(err.with_id(local_id)))
                }
                Err(err) if err.diagnostic.is_some() || err.code.starts_with("workflow_") => {
                    return Err(BridgeError::protocol("unexpected workflow error"));
                }
                Err(mut err) if matches!(
                    waiter.command.as_ref(),
                    Command::RootTurns(_) | Command::RootTurnItems(_)
                ) => {
                    if wire::fits_longest_id(frame_size, &local_id) {
                        err.failure = None;
                        Err(history_error(err.with_id(local_id)))
                    } else {
                        Err(BridgeError::protocol("oversized turn history error").with_id(local_id))
                    }
                }
                Err(err) if credential && (!allowed(&err) || !config_receipt_error(&err.code)) => {
                    return Err(BridgeError::protocol("invalid credential error"));
                }
                Err(err) if session && (!allowed(&err) || !session_receipt_error(&err.code)) => {
                    return Err(BridgeError::protocol("invalid session write error"));
                }
                Err(err) if task_cancel && (!allowed(&err) || !task_cancel_receipt_error(&err.code)) => {
                    return Err(BridgeError::protocol("invalid task cancellation error"));
                }
                Err(err) if profile => {
                    if !allowed(&err) || !profile_receipt_error(&err.code) {
                        return Err(BridgeError::protocol("invalid profile write error"));
                    }
                    Err(profile_error(err))
                }
                other => other,
            };
            if reply.is_ok()
                && matches!(&routes.packet_write, Some(PacketWrite::Pending(sent)) if sent == id)
            {
                routes.packet_write = Some(PacketWrite::Replied);
            }
            let _ = waiter.tx.send(reply);
        } else if let Some(stream) = routes.streams.get_mut(id) {
            if !stream.started {
                return Err(BridgeError::protocol(
                    "subscription boundary preceded its request",
                ));
            }
            if matches!(&result, Err(err) if err.code == "slow_consumer") {
                return Self::overflow(routes, id);
            }
            if let Position::WorkflowBoundary(after) = stream.position {
                match result {
                    Ok(Reply::WorkflowSubscribe(s))
                        if &s.subscription_id == id
                            && s.tree_id == stream.tree
                            && s.after_state_seq == after =>
                    {
                        stream.position = Position::WorkflowDeltas(after);
                        let _ = stream.tx.try_send(Ok(StreamFrame::WorkflowBoundary(s)));
                    }
                    Err(err) => {
                        let _ = stream
                            .tx
                            .try_send(Err(workflow_view_peer_error(err.with_id(id.clone()))));
                        routes.streams.remove(id);
                    }
                    _ => return Err(BridgeError::protocol("mismatched workflow subscription")),
                }
                return Ok(());
            }
            if matches!(stream.position, Position::WorkflowDeltas(_))
                && let Err(err) = result
            {
                return self.end_workflow(
                    routes,
                    id,
                    workflow_view_peer_error(err.with_id(id.clone())),
                );
            }
            let Position::Boundary(after) = stream.position else {
                return Err(BridgeError::protocol("duplicate subscription boundary"));
            };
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
                    let _ = stream.tx.try_send(Ok(StreamFrame::Boundary(boundary)));
                }
                Ok(_) => return Err(BridgeError::protocol("mismatched subscribe result")),
                Err(err) if err.diagnostic.is_some() || err.code.starts_with("workflow_") => {
                    return Err(BridgeError::protocol("unexpected workflow error"));
                }
                Err(err) => {
                    let _ = stream.tx.try_send(Err(err));
                    routes.streams.remove(id);
                }
            }
        }
        // A canceled request or a retired subscription can still have a reply on the wire.
        Ok(())
    }

    fn workflow_gap(&self, routes: &mut Routes, id: &RequestId) -> BridgeResult<()> {
        let Some(stream) = routes.streams.get(id) else {
            return Ok(());
        };
        if !matches!(stream.position, Position::WorkflowDeltas(_)) {
            return Err(BridgeError::protocol("unexpected workflow delta"));
        }
        self.end_workflow(
            routes,
            id,
            BridgeError::local("cursor_expired", "").with_id(id.clone()),
        )
    }

    // Queue a terminal error behind all received deltas. The subscription
    // ID remains available to the bridge for cleanup on this physical link.
    fn end_workflow(
        &self,
        routes: &mut Routes,
        id: &RequestId,
        err: BridgeError,
    ) -> BridgeResult<()> {
        let stream = routes.streams.remove(id).unwrap();
        let _ = stream.tx.try_send(Ok(StreamFrame::WorkflowError(err)));
        Ok(())
    }

    fn overflow(routes: &mut Routes, id: &RequestId) -> BridgeResult<()> {
        // Independent of the data channel, including when the bridge is
        // waiting for a WebView acknowledgement or a root_view RPC.
        let stream = routes.streams.remove(id).unwrap();
        stream.overflow.send_replace(true);
        Ok(())
    }

    fn stream(
        &self,
        routes: &mut Routes,
        id: &RequestId,
        tree: &CoreId,
        frame: StreamData,
        bytes: usize,
    ) -> BridgeResult<()> {
        let Some(stream) = routes.streams.get_mut(id) else {
            return Ok(());
        };
        let seq = frame.sequence();
        let frames = match (&stream.position, &frame) {
            (Position::WorkflowDeltas(prev), StreamData::Workflow(delta)) => {
                if &stream.tree != tree || *prev != delta.prev_state_seq {
                    return self.workflow_gap(routes, id);
                }
                stream.position = Position::WorkflowDeltas(seq);
                1
            }
            _ if &stream.tree != tree => {
                return Err(BridgeError::protocol("subscription frame belongs to a different tree"));
            }
            (Position::Snapshot(head), StreamData::Snapshot(_)) if seq == *head => 1,
            (Position::Events(prev), StreamData::Event(_)) if Some(seq) == prev.next() => 1,
            (Position::Events(prev), StreamData::EventsBatch(events))
                if Some(events[0].seq) == prev.next() => events.len(),
            (Position::Boundary(_), _) => {
                return Err(BridgeError::protocol("stream frame preceded its subscription boundary"));
            }
            _ => {
                return Err(BridgeError::protocol("stream sequence does not match its subscription boundary"));
            }
        };
        if !stream.position.workflow() {
            stream.position = Position::Events(seq);
        }
        let mut used = stream.budget.lock().unwrap();
        if used.frames + frames > MAX_STREAM_FRAMES || used.bytes + bytes > MAX_STREAM_BYTES {
            drop(used);
            return Self::overflow(routes, id);
        }
        used.frames += frames;
        used.bytes += bytes;
        drop(used);
        let charge = FrameCharge { budget: stream.budget.clone(), frames, bytes };
        if stream.tx.try_send(Ok(StreamFrame::Data(frame, charge))).is_err() {
            return Self::overflow(routes, id);
        }
        Ok(())
    }
}

async fn write_next(
    router: &Router,
    input: &mut mpsc::Receiver<Packet>,
    write: &mut tokio::io::WriteHalf<Stream>,
    writing: &mut bool,
) -> BridgeResult<()> {
    tokio::select! {
        packet = input.recv() => {
            let Some(packet) = packet else {
                return Err(BridgeError::local("closed", "Core writer was closed"));
            };
            if router.begin_write(&packet.id) {
                *writing = true;
                wire::write_ready(write, &packet.bytes).await?;
                *writing = false;
                router.routes.lock().unwrap().packet_write = None;
            }
        }
        _ = router.confirm_ready.notified() => {
            if let Some((id, seq)) = router.next_confirmation() {
                let raw = wire::encode_applied(&id, seq)?;
                *writing = true;
                wire::write_ready(write, &raw).await?;
                *writing = false;
                // Notify coalesces wakeups. Recheck the other streams.
                router.confirm_ready.notify_one();
            }
        }
    }
    Ok(())
}

async fn pump(io: Stream, router: Arc<Router>, mut input: mpsc::Receiver<Packet>, ack: Negotiated) {
    let (mut read, mut write) = tokio::io::split(io);
    let (mut reading, mut writing) = (false, false);
    let mut update = None;
    let reason = {
        let mut disconnected = std::pin::pin!(router.disconnected());
        let mut reader = std::pin::pin!(async {
            loop {
                let frame = wire::read_ready_sized(&mut read, &mut reading, || router.preview_pending()).await;
                if let Err(err) = frame.and_then(|(frame, size)| {
                    frame.check_candidates(&ack)?;
                    frame.check_steering(&ack)?;
                    frame.check_tool_calls(&ack)?;
                    frame.check_shared_context(&ack)?;
                    frame.check_session_status(&ack)?;
                    router.route(frame, size)
                }) {
                    break err;
                }
                // Let writes and shutdown make progress even when multiple frames are ready.
                tokio::task::consume_budget().await;
            }
        });
        loop {
            let mut writer =
                std::pin::pin!(write_next(&router, &mut input, &mut write, &mut writing));
            tokio::select! {
                biased;
                reason = &mut disconnected => {
                    let replied = {
                        let mut routes = router.routes.lock().unwrap();
                        update = routes.update_cancel.take();
                        matches!(routes.packet_write, Some(PacketWrite::Replied))
                    };
                    // A matching reply can beat Windows' local write completion.
                    // Finish only that write, retaining its original deadline.
                    if replied && let Some(cancelled) = &mut update {
                        tokio::select! {
                            biased;
                            _ = cancelled => (),
                            _ = &mut writer => (),
                        }
                    }
                    break reason;
                }
                reason = &mut reader => break reason,
                result = &mut writer => if let Err(err) = result {
                    break err;
                }
            }
        }
    };
    drop(read);
    // An interrupted or failed write may still own an overlapped operation.
    // Only a successful write clears the flag and permits a new frame.
    if !reading
        && !writing
        && let Some(cancelled) = update
        && let Ok(raw) = wire::encode_update_exit(&ack.instance_id)
    {
        tokio::select! {
            biased;
            _ = cancelled => (),
            _ = wire::write_ready(&mut write, &raw) => (),
        }
    }
    drop(write);
    router.stop(reason);
}
