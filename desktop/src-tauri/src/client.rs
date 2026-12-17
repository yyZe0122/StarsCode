use std::collections::{HashMap, VecDeque, hash_map::Entry};
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};

use tokio::sync::{Semaphore, mpsc, oneshot, watch};

use crate::wire::types::*;
use crate::wire::{self, Command, Frame, Reply, Stream};

const MAX_STREAM_FRAMES: usize = 96;
const MAX_HANDOFF_PREVIEWS: usize = 2;
const MAX_WRITE_RESERVATIONS: usize = 32;
const MAX_INSPECTION_TICKETS: usize = 32;

pub(crate) struct Client {
    pub(crate) negotiated: Negotiated,
    router: Arc<Router>,
    writes: mpsc::Sender<Packet>,
    previews: Semaphore,
}

impl Client {
    pub(crate) async fn open(io: Stream) -> BridgeResult<Arc<Self>> {
        Self::open_with_router(io, Arc::default()).await
    }

    async fn open_with_router(mut io: Stream, router: Arc<Router>) -> BridgeResult<Arc<Self>> {
        let negotiated = wire::negotiate(&mut io).await?;
        let (writes, input) = mpsc::channel(1);
        tokio::spawn(pump(io, router.clone(), input, negotiated.clone()));
        Ok(Arc::new(Self {
            negotiated,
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

    pub(crate) fn shared_overflow(&self) -> bool {
        self.router.shared_overflow.load(Ordering::Acquire)
    }

    pub(crate) fn close(&self) {
        self.router
            .stop(BridgeError::local("closed", "Core connection was closed"));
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
        let capabilities = match (capability, method) {
            (Capability::AgentProfilesUse, "start_turn") => PROFILE_START_CAPABILITIES,
            (Capability::SharedContext, "update_shared_context" | "start_turn") => SHARED_CAPABILITIES,
            (Capability::TurnSteering, "steer_turn" | "withdraw_steer") => STEERING_CAPABILITIES,
            (
                Capability::MediaAttachments,
                "media_upload_begin" | "media_upload_chunk" | "media_upload_commit",
            ) => {
                // Prepare carries no MIME. The submitted command must pass
                // the exact capability check against this same connection.
                if !self.negotiated.supports_image_chunked() && !self.negotiated.supports_video_input() {
                    return Err(BridgeError::local("unsupported_command", "chunked upload unavailable"));
                }
                std::slice::from_ref(&capability)
            }
            (Capability::MediaAttachments, "media_upload" | "start_turn")
            | (Capability::MediaOutput, "start_turn")
            | (Capability::MediaExport, "media_export")
            | (Capability::ModelRules, "model_rule_save")
            | (Capability::SessionManage, "rename_root" | "delete_root")
            | (Capability::WorkflowsRun, "workflow_start")
            | (Capability::WorkflowsControl, "workflow_decide" | "workflow_resolve_run")
            | (Capability::TaskCancel, "cancel_task")
            | (
                Capability::ConfigManage,
                "config_init" | "config_apply" | "credential_set" | "credential_delete",
            )
            | (
                Capability::AgentProfilesManage,
                "profile_save" | "profile_archive" | "profile_delete",
            )
            | (
                Capability::WorkflowsManage,
                "workflow_save" | "workflow_archive" | "workflow_delete",
            ) => std::slice::from_ref(&capability),
            _ => return Err(BridgeError::invalid("invalid write reservation")),
        };
        for &required in capabilities {
            if !self.negotiated.supports(required) {
                return Err(BridgeError::local(
                    "unsupported_command",
                    format!("{} required", required.name()),
                ));
            }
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
        capability: Capability,
        instance: &CoreId,
    ) -> BridgeResult<RequestId> {
        if instance != &self.negotiated.instance_id {
            return Err(BridgeError::local(
                "instance_changed",
                "Core instance changed",
            ));
        }
        if !matches!(
            capability,
            Capability::ProviderProbe
                | Capability::ProviderModelsDiscover
                | Capability::PresetModelsDiscover
                | Capability::ModelMetadataRefresh
                | Capability::OfficialCliCheck
                | Capability::OfficialAccountRead
                | Capability::OfficialQuotaRead
                | Capability::OfficialCliUpdatePreview
                | Capability::OfficialCliUpdateApply
                | Capability::OfficialSetupCheck
                | Capability::AcpInspect
                | Capability::OfficialModelsDiscover
        ) || !self.negotiated.supports(capability)
            || capability == Capability::AcpInspect && !self.negotiated.supports_local_command()
            || matches!(
                capability,
                Capability::OfficialModelsDiscover
                    | Capability::OfficialAccountRead
                    | Capability::OfficialQuotaRead
                    | Capability::OfficialCliUpdatePreview
                    | Capability::OfficialCliUpdateApply
            )
                && (!self.negotiated.supports(Capability::ConfigManage)
                    || !self.negotiated.supports(Capability::OfficialLocalAuth))
        {
            return Err(BridgeError::local(
                "unsupported_command",
                "inspection unavailable",
            ));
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

    pub(crate) fn cancel_inspection(&self, capability: Capability, id: &RequestId) {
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
        let official = |ack: &Negotiated| {
            ack.supports(Capability::TurnSelection) && ack.supports(Capability::OfficialLocalAuth)
        };
        let start_changed = match request.command.as_ref() {
            Command::StartTurn(_) | Command::WorkflowStart(_) => {
                changed(Capability::MediaOutput)
                    || changed(Capability::ProfileModelCandidates)
                    || matches!(request.command.as_ref(), Command::StartTurn(_))
                        && official(&request.ack) != official(&self.negotiated)
            }
            Command::UpdateSharedContext(_) => changed(Capability::OfficialLocalAuth),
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
                    turn_effort: self.negotiated.supports(Capability::TurnEffort),
                    model_fallback_notice: self
                        .negotiated
                        .supports(Capability::ModelFallbackNotice),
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
        let (tx, rx) = mpsc::unbounded_channel();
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
            tree,
            position,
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

    pub(crate) async fn open(&self, io: Stream) -> BridgeResult<Arc<Client>> {
        Client::open_with_router(io, self.router.clone()).await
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
            || matches!(&command, Command::SteerTurn(_) | Command::WithdrawSteer(_) | Command::UpdateSharedContext(_))
            || command.chunked_upload().is_some()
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
    WorkflowBoundary(WorkflowSubscription),
    WorkflowError(BridgeError, FrameCharge),
    Data(StreamData, FrameCharge),
}

pub(crate) enum StreamData {
    Event(TreeEvent),
    Snapshot(TreeSnapshot),
    Workflow(WorkflowDelta),
}

impl StreamData {
    pub(crate) fn sequence(&self) -> Sequence {
        match self {
            Self::Event(event) => event.seq,
            Self::Snapshot(snapshot) => snapshot.snapshot_seq,
            Self::Workflow(delta) => delta.state_seq,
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
    inspection: Option<RequestId>,
    routes: Mutex<Routes>,
    closed: watch::Sender<Option<BridgeError>>,
    buffered: Arc<AtomicUsize>,
    shared_overflow: AtomicBool,
}

#[derive(Default)]
struct Routes {
    replies: HashMap<RequestId, Waiter>,
    streams: HashMap<RequestId, StreamRoute>,
    reservations: VecDeque<(RequestId, &'static str)>,
    inspections: VecDeque<InspectionTicket>,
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
    tx: mpsc::UnboundedSender<BridgeResult<StreamFrame>>,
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
    fn stop(&self, mut reason: BridgeError) {
        let mut routes = self.routes.lock().unwrap();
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
            // A shared overflow interrupts both cursors. Preserve the
            // original tree-only slow-consumer policy on other links.
            if reason.code == "slow_consumer" {
                self.shared_overflow.store(
                    routes
                        .streams
                        .values()
                        .any(|stream| stream.position.workflow()),
                    Ordering::Release,
                );
            }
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
            true
        } else if let Some(stream) = routes.streams.get_mut(id) {
            stream.started = true;
            true
        } else {
            false
        }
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
                Reply::PrepareHandoff(_) | Reply::SharedContext(_) | Reply::TurnHandoff(_)
            )
            && !routes.replies.get(id).is_some_and(|waiter| waiter.command.accepts(reply))
        {
            return Err(BridgeError::protocol("unexpected handoff or shared context reply"));
        }
        // Graph reads and stream failures share codes with write receipts.
        // Only the registered ID tells us whether the write limit applies.
        if frame_size > wire::MAX_RECEIPT
            && let Frame::Error(error) = &frame
            && let Some(id) = &error.request_id
            && (config_receipt_error(&error.code)
                || session_receipt_error(&error.code)
                || media_upload_receipt_error(&error.code)
                || profile_use_receipt_error(&error.code))
            && (routes.replies.get(id).is_some_and(|w| {
                !matches!(
                    w.command.as_ref(),
                    Command::WorkflowView(_)
                        | Command::WorkspaceDiff(_)
                        | Command::WorkspaceGitSummary(_)
                        | Command::MediaStat(_)
                        | Command::MediaRead(_)
                        | Command::GetInteraction(_)
                        | Command::RootHistory(_)
                )
            }) || routes
                .streams
                .get(id)
                .is_some_and(|s| !s.position.workflow()))
        {
            return Err(BridgeError::protocol("oversized write error").with_id(id.clone()));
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
                        && inspection_peer_code(&err.code) =>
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
            Frame::Error(err) => {
                if let Some(id) = err.request_id.clone() {
                    self.reply(&mut routes, &id, Err(err), frame_size)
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
            Frame::WorkflowDelta(id, delta) => {
                let tree = delta.tree_id.clone();
                self.stream(&mut routes, &id, &tree, StreamData::Workflow(delta))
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
            let session = matches!(
                waiter.command.as_ref(),
                Command::RenameRoot(_) | Command::DeleteRoot(_)
            );
            let task_cancel = matches!(waiter.command.as_ref(), Command::CancelTask(_));
            let profile = matches!(
                waiter.command.as_ref(),
                Command::ProfileSave(_) | Command::ProfileArchive(_) | Command::ProfileDelete(_)
            );
            // Error frames carry no method. Only the registered command can
            // decide whether an error actually settles this write.
            let private_error: Option<fn(&str) -> bool> = match waiter.command.as_ref() {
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
            let reply = match result {
                Ok(reply)
                    if waiter.command.accepts(&reply)
                        && (waiter.local_command || !reply.contains_local_command())
                        && (waiter.turn_effort || !reply.contains_turn_effort())
                        && (waiter.video || !reply.contains_video())
                        && (waiter.model_fallback_notice || !reply.contains_model_fallback())
                        && (!(workflow_control || private_error.is_some() || workflow_start)
                            || frame_size <= wire::MAX_RECEIPT) =>
                {
                    Ok(reply)
                }
                Err(err)
                    if private_error.is_some_and(|accepts| accepts(&err.code))
                        && frame_size <= wire::MAX_RECEIPT
                        && err.detail.is_none()
                        && err.supported_major.is_none()
                        && err.diagnostic.is_none() =>
                {
                    if matches!(waiter.command.as_ref(), Command::UpdateSharedContext(_)) {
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
                    if workflow_control && workflow_control_receipt_error(&err, frame_size) =>
                {
                    Err(workflow_control_error(err.with_id(local_id)))
                }
                _ if workflow_control => Err(workflow_control_error(
                    BridgeError::local("run_unresolved", "invalid workflow control receipt")
                        .with_id(local_id),
                )),
                Err(err) if workflow_start && workflow_start_receipt_error(&err, frame_size) => {
                    Err(workflow_start_error(err.with_id(local_id)))
                }
                _ if workflow_start => Err(workflow_start_error(
                    BridgeError::local("run_unresolved", "invalid workflow start receipt")
                        .with_id(local_id),
                )),
                // Check the original frame before the general workflow path
                // can replace an unknown peer code with command_failed.
                Err(err) if workflow_write && workflow_receipt_error(&err, frame_size) => {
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
                Err(err) if credential && !config_receipt_error(&err.code) => {
                    return Err(BridgeError::protocol("invalid credential error"));
                }
                Err(err) if session && !session_receipt_error(&err.code) => {
                    return Err(BridgeError::protocol("invalid session write error"));
                }
                Err(err) if task_cancel && !task_cancel_receipt_error(&err.code) => {
                    return Err(BridgeError::protocol("invalid task cancellation error"));
                }
                Err(err) if profile => {
                    if !profile_receipt_error(&err.code) {
                        return Err(BridgeError::protocol("invalid profile write error"));
                    }
                    Err(profile_error(err))
                }
                other => other,
            };
            let _ = waiter.tx.send(reply);
        } else if let Some(stream) = routes.streams.get_mut(id) {
            if !stream.started {
                return Err(BridgeError::protocol(
                    "subscription boundary preceded its request",
                ));
            }
            if let Position::WorkflowBoundary(after) = stream.position {
                match result {
                    Ok(Reply::WorkflowSubscribe(s))
                        if &s.subscription_id == id
                            && s.tree_id == stream.tree
                            && s.after_state_seq == after =>
                    {
                        stream.position = Position::WorkflowDeltas(after);
                        let _ = stream.tx.send(Ok(StreamFrame::WorkflowBoundary(s)));
                    }
                    Err(err) => {
                        let _ = stream
                            .tx
                            .send(Err(workflow_view_peer_error(err.with_id(id.clone()))));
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
                    let _ = stream.tx.send(Ok(StreamFrame::Boundary(boundary)));
                }
                Ok(_) => return Err(BridgeError::protocol("mismatched subscribe result")),
                Err(err) if err.diagnostic.is_some() || err.code.starts_with("workflow_") => {
                    return Err(BridgeError::protocol("unexpected workflow error"));
                }
                Err(err) => {
                    let _ = stream.tx.send(Err(err));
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
        let charge = self.charge()?;
        let stream = routes.streams.remove(id).unwrap();
        let _ = stream.tx.send(Ok(StreamFrame::WorkflowError(err, charge)));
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
        if let Position::WorkflowDeltas(prev) = stream.position
            && let StreamData::Workflow(delta) = &frame
        {
            if &stream.tree != tree || prev != delta.prev_state_seq {
                return self.workflow_gap(routes, id);
            }
            stream.position = Position::WorkflowDeltas(delta.state_seq);
            let _ = stream.tx.send(Ok(StreamFrame::Data(frame, self.charge()?)));
            return Ok(());
        }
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
        let _ = stream.tx.send(Ok(StreamFrame::Data(frame, self.charge()?)));
        Ok(())
    }

    fn charge(&self) -> BridgeResult<FrameCharge> {
        let prior = self.buffered.fetch_add(1, Ordering::Relaxed);
        let charge = FrameCharge(self.buffered.clone());
        if prior >= MAX_STREAM_FRAMES {
            return Err(BridgeError::local(
                "slow_consumer",
                "connection exceeded its 96-frame stream budget",
            ));
        }
        Ok(charge)
    }
}

async fn pump(io: Stream, router: Arc<Router>, mut input: mpsc::Receiver<Packet>, ack: Negotiated) {
    let (mut read, mut write) = tokio::io::split(io);
    let reason = tokio::select! {
        biased;
        reason = router.disconnected() => reason,
        reason = async {
            loop {
                let frame = wire::read_ready_sized(&mut read, || router.preview_pending()).await;
                if let Err(err) = frame.and_then(|(frame, size)| {
                    frame.check_candidates(&ack)?;
                    frame.check_steering(&ack)?;
                    frame.check_shared_context(&ack)?;
                    frame.check_session_status(&ack)?;
                    router.route(frame, size)
                }) {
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
