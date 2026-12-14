//! One dial-only diagnostics connection per page, tied to a physical main link.
use std::collections::VecDeque;
use std::sync::Arc;

use tokio::sync::{mpsc, oneshot};
use tokio::time::timeout;

use super::{Bridge, Inner, LinkSlot, LogsFrame};
use crate::client::Client;
use crate::wire::logs::{self, Command, Frame, LogsWire, sanitize};
use crate::wire::types::*;
use crate::wire::{FRAME_TIMEOUT, Stream};

const MAX_PUSHES: usize = 96;

fn error(code: &'static str) -> BridgeError {
    sanitize(BridgeError::local(code, ""))
}

fn retired() -> BridgeError {
    error("subscription_closed")
}

struct Subscription {
    id: RequestId,
    main: Arc<Client>,
    filter: LogsFilter,
    frames: mpsc::UnboundedSender<LogsFrame>,
}

// The slot reserves the page before dialing. Replacing the slot cancels even
// an unfinished open. Only a confirmed subscription accepts requests.
pub(super) struct Route {
    sub: Arc<Subscription>,
    _cancel: oneshot::Sender<()>,
    requests: Option<mpsc::Sender<Request>>,
    delivered: Option<Sequence>,
    queued: VecDeque<LogsPush>,
}

impl LinkSlot {
    fn logs_route(&mut self, id: &RequestId) -> BridgeResult<&mut Route> {
        let main = self.current().map_err(|_| retired())?;
        self.logs
            .as_mut()
            .filter(|route| {
                &route.sub.id == id
                    && Arc::ptr_eq(&route.sub.main, &main)
                    && !route.sub.frames.is_closed()
            })
            .ok_or_else(retired)
    }
}

impl Route {
    fn push(&mut self, push: LogsPush) -> BridgeResult<()> {
        if self.delivered.is_none() {
            return self.deliver(push);
        }
        // Moving a push into the window does not free its place.
        if self.queued.len() + 1 >= MAX_PUSHES {
            return Err(error("slow_consumer"));
        }
        self.queued.push_back(push);
        Ok(())
    }

    fn deliver(&mut self, push: LogsPush) -> BridgeResult<()> {
        self.delivered = Some(push.sequence());
        self.sub
            .frames
            .send(LogsFrame::Push(push))
            .map_err(|_| retired())
    }
}

impl Bridge {
    /// Bind the calling window's receiver before opening the dedicated connection.
    pub async fn logs_subscribe(
        &self,
        expected_instance: &CoreId,
        filter: LogsFilter,
        frames: mpsc::UnboundedSender<LogsFrame>,
    ) -> BridgeResult<LogsSubscription> {
        let (cancel, mut cancelled) = oneshot::channel();
        let sub = {
            let mut slot = self.inner.slot.lock().unwrap();
            let main = slot.current().map_err(sanitize)?;
            if &main.negotiated.instance_id != expected_instance {
                return Err(error("instance_changed"));
            }
            if frames.is_closed() {
                return Err(retired());
            }
            let sub = Arc::new(Subscription {
                id: RequestId::new().map_err(sanitize)?,
                main,
                filter,
                frames,
            });
            slot.logs = Some(Route {
                sub: sub.clone(),
                _cancel: cancel,
                requests: None,
                delivered: None,
                queued: VecDeque::new(),
            });
            sub
        };
        let task = LogTask {
            inner: self.inner.clone(),
            sub,
        };
        let (gate, io, wire, boundary) = tokio::select! {
            biased;
            _ = &mut cancelled => return Err(retired()),
            err = task.sub.main.disconnected() => return Err(sanitize(err)),
            _ = task.sub.frames.closed() => return Err(retired()),
            result = async {
                // Keep this permit until the old pipe (both halves) is gone.
                let gate = self.inner.logs_gate.clone().lock_owned().await;
                let (io, wire, boundary) = task.open().await?;
                Ok((gate, io, wire, boundary))
            } => result.map_err(sanitize)?,
        };
        let (requests, input) = mpsc::channel(1);
        self.inner
            .slot
            .lock()
            .unwrap()
            .logs_route(&task.sub.id)?
            .requests = Some(requests);
        let head = boundary.head_seq;
        tokio::spawn(async move {
            let _gate = gate;
            task.run(io, wire, head, input, cancelled).await;
        });
        Ok(boundary)
    }

    pub async fn logs_query(
        &self,
        subscription_id: &RequestId,
        params: LogsQueryParams,
    ) -> BridgeResult<LogsPage> {
        if params.head_seq.is_none() || !params.valid() {
            return Err(error("invalid_argument"));
        }
        let (requests, filter) = {
            let mut slot = self.inner.slot.lock().unwrap();
            let route = slot.logs_route(subscription_id)?;
            (
                route.requests.clone().ok_or_else(retired)?,
                route.sub.filter.clone(),
            )
        };
        let frame = request(&requests, Command::Query { filter, params }).await?;
        self.inner
            .slot
            .lock()
            .unwrap()
            .logs_route(subscription_id)?;
        let Frame::Page(page) = frame else {
            unreachable!()
        };
        Ok(page)
    }

    /// Local only. History and the reader's validated position never acknowledge a push.
    pub fn logs_applied(&self, subscription_id: &RequestId, seq: Sequence) -> BridgeResult<()> {
        let mut slot = self.inner.slot.lock().unwrap();
        let route = slot.logs_route(subscription_id)?;
        if route.delivered != Some(seq) {
            return Err(error("invalid_argument"));
        }
        route.delivered = None;
        if let Some(next) = route.queued.pop_front() {
            route.deliver(next)?;
        }
        Ok(())
    }

    pub async fn logs_unsubscribe(&self, subscription_id: &RequestId) -> BridgeResult<()> {
        let route = self
            .inner
            .slot
            .lock()
            .unwrap()
            .logs
            .take_if(|route| &route.sub.id == subscription_id);
        let Some(route) = route else { return Ok(()) };
        let Some(requests) = &route.requests else {
            return Ok(());
        };
        // The detached route keeps the original pipe alive only for this bounded
        // drain. Cancellation or timeout drops its sender and interrupts I/O.
        let command = Command::Unsubscribe {
            subscription_id: subscription_id.clone(),
        };
        timeout(FRAME_TIMEOUT, request(requests, command))
            .await
            .map_err(|_| error("transport_error"))??;
        Ok(())
    }
}

struct Request {
    id: RequestId,
    command: Command,
    reply: oneshot::Sender<BridgeResult<Frame>>,
}

async fn request(requests: &mpsc::Sender<Request>, command: Command) -> BridgeResult<Frame> {
    let (reply, rx) = oneshot::channel();
    let request = Request {
        id: RequestId::new().map_err(sanitize)?,
        command,
        reply,
    };
    requests.send(request).await.map_err(|_| retired())?;
    rx.await.map_err(|_| retired())?
}

struct LogTask {
    inner: Arc<Inner>,
    sub: Arc<Subscription>,
}

impl Drop for LogTask {
    fn drop(&mut self) {
        // Includes cancellation while dialing or awaiting the subscribe receipt.
        self.inner
            .slot
            .lock()
            .unwrap()
            .logs
            .take_if(|route| Arc::ptr_eq(&route.sub, &self.sub));
    }
}

impl LogTask {
    fn current(&self) -> BridgeResult<()> {
        self.inner.slot.lock().unwrap().logs_route(&self.sub.id)?;
        Ok(())
    }

    async fn open(&self) -> BridgeResult<(Stream, LogsWire, LogsSubscription)> {
        self.current()?;
        let mut io: Stream = Box::new(self.inner.endpoint.dial().await?);
        self.current()?;
        let wire = logs::negotiate(&mut io, &self.sub.main.negotiated.instance_id).await?;
        let command = Command::Subscribe(self.sub.filter.clone());
        let bytes = wire.encode_request(&self.sub.id, &command)?;
        self.current()?;
        logs::write_ready(&mut io, &bytes).await?;
        let incoming = logs::read_ready(&mut io).await?;
        match wire.validate(incoming, Some((&self.sub.id, &command)), None)? {
            Frame::Subscribed(boundary) => Ok((io, wire, boundary)),
            Frame::Error(err) => Err(err),
            _ => unreachable!(),
        }
    }

    async fn run(
        self,
        io: Stream,
        wire: LogsWire,
        head: Sequence,
        input: mpsc::Receiver<Request>,
        cancelled: oneshot::Receiver<()>,
    ) {
        let mut pending = None;
        let result = tokio::select! {
            biased;
            _ = cancelled => Ok(()),
            err = self.sub.main.disconnected() => Err(err),
            _ = self.sub.frames.closed() => Err(retired()),
            result = self.pump(io, wire, head, input, &mut pending) => result,
        };
        let error = result.err().map(sanitize);
        let sub = self.sub.clone();
        drop(self);
        if let Some(request) = pending {
            let _ = request
                .reply
                .send(Err(error.clone().unwrap_or_else(retired)));
        }
        let _ = sub.frames.send(LogsFrame::Ended {
            subscription_id: sub.id.clone(),
            error,
        });
    }

    async fn pump(
        &self,
        io: Stream,
        wire: LogsWire,
        mut live: Sequence,
        mut input: mpsc::Receiver<Request>,
        pending: &mut Option<Request>,
    ) -> BridgeResult<()> {
        let (mut reader, mut writer) = tokio::io::split(io);
        loop {
            // read_ready uses read_exact. Keep the *same* future across writes,
            // including a request submitted in the middle of a push frame.
            let read = logs::read_ready(&mut reader);
            tokio::pin!(read);
            let incoming = loop {
                tokio::select! {
                    biased;
                    _ = async { pending.as_mut().unwrap().reply.closed().await }, if pending.is_some() => {
                        return Err(retired());
                    }
                    Some(request) = input.recv(), if pending.is_none() => {
                        if request.reply.is_closed() {
                            continue;
                        }
                        if matches!(request.command, Command::Query { .. }) && self.current().is_err() {
                            let _ = request.reply.send(Err(retired()));
                            continue;
                        }
                        let bytes = wire.encode_request(&request.id, &request.command)?;
                        let sending = pending.insert(request);
                        // Cancellation may leave a partial write. Discard this pipe
                        // instead of allowing another command to follow it.
                        tokio::select! {
                            biased;
                            _ = sending.reply.closed() => return Err(retired()),
                            result = logs::write_ready(&mut writer, &bytes) => result?,
                        }
                    }
                    result = &mut read => break result?,
                }
            };
            let frame = wire.validate(
                incoming,
                pending
                    .as_ref()
                    .map(|request| (&request.id, &request.command)),
                Some((&self.sub.id, &self.sub.filter, live)),
            )?;
            match frame {
                Frame::Push(push) => {
                    live = push.sequence();
                    // A push may already be on the wire when we retire locally.
                    let mut slot = self.inner.slot.lock().unwrap();
                    if let Ok(route) = slot.logs_route(&self.sub.id) {
                        route.push(push)?;
                    }
                }
                Frame::Error(err) if err.code == "diagnostics_unavailable" => return Err(err),
                Frame::Error(err) => {
                    let _ = pending.take().unwrap().reply.send(Err(err));
                }
                Frame::Page(_) => {
                    let _ = pending.take().unwrap().reply.send(Ok(frame));
                }
                Frame::Unsubscribed => {
                    let _ = pending.take().unwrap().reply.send(Ok(frame));
                    return Ok(());
                }
                Frame::Subscribed(_) => unreachable!(),
            }
            tokio::task::consume_budget().await;
        }
    }
}
