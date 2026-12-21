//! Dedicated diagnostics IPC. The ordinary connection never negotiates this capability.
use serde::Serialize;
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt};
use tokio::time::timeout;

use super::types::{
    BridgeError, BridgeResult, CoreId, LogGapRange, LogsFilter, LogsPage, LogsPush,
    LogsQueryParams, LogsSubscription, RequestId, Sequence,
};
use super::{FRAME_TIMEOUT, Fields, MAJOR, MAX_PAYLOAD, MINOR};


const MAX_BODY: usize = MAX_PAYLOAD - 4;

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

fn protocol() -> BridgeError {
    error("protocol_error")
}

fn transport() -> BridgeError {
    error("transport_error")
}

fn peer_code(code: &str) -> bool {
    matches!(
        code,
        "version_mismatch"
            | "unsupported_command"
            | "instance_changed"
            | "protocol_error"
            | "diagnostics_connection_required"
            | "diagnostics_unavailable"
            | "cursor_ahead"
            | "request_id_conflict"
            | "idempotency_full"
            | "invalid_result"
            | "receipt_too_large"
    )
}

// Keep endpoint, parser and transport diagnostics local.
pub(crate) fn sanitize(mut err: BridgeError) -> BridgeError {
    err.request_id = None;
    err.detail = None;
    err.supported_major = None;
    if !peer_code(&err.code)
        && !matches!(
            err.code.as_str(),
            "invalid_argument"
                | "transport_error"
                | "random_failed"
                | "identity_mismatch"
                | "not_running"
                | "not_connected"
                | "closed"
                | "subscription_closed"
                | "slow_consumer"
        )
    {
        return error("command_failed");
    }
    err
}

/// Only a successful, same-instance handshake can produce the request encoder.
#[derive(Clone)]
pub(crate) struct LogsWire(CoreId);

pub(crate) async fn negotiate(
    io: &mut (impl AsyncRead + AsyncWrite + Unpin),
    expected: &CoreId,
) -> BridgeResult<LogsWire> {
    let offer = super::encode(&serde_json::json!({
        "kind": "hello", "major": MAJOR, "minor": MINOR, "capabilities": [super::Capability::Diagnostics],
    }))
    .map_err(sanitize)?;
    let frame = timeout(FRAME_TIMEOUT, async {
        io.write_all(&offer).await.map_err(|_| transport())?;
        let mut header = [0; 4];
        io.read_exact(&mut header).await.map_err(|_| transport())?;
        super::read_body(io, header, MAX_PAYLOAD).await
    })
    .await
    .map_err(|_| transport())?
    .map_err(sanitize)?;
    let ack = match frame {
        super::Frame::HelloAck(ack) => ack,
        super::Frame::Error(err)
            if err.request_id.is_none()
                && err.code == "version_mismatch"
                && err
                    .supported_major
                    .is_some_and(|major| major > 0 && major != MAJOR) =>
        {
            return Err(error("version_mismatch"));
        }
        _ => return Err(protocol()),
    };
    if ack.major != MAJOR {
        return Err(error("version_mismatch"));
    }
    if ack.minor != MINOR || ack.capabilities.iter().any(|cap| cap != super::Capability::Diagnostics.name()) {
        return Err(protocol());
    }
    if &ack.instance_id != expected {
        return Err(error("instance_changed"));
    }
    if ack.capabilities.len() != 1 {
        return Err(error("unsupported_command"));
    }
    Ok(LogsWire(ack.instance_id))
}

#[derive(Serialize)]
#[serde(tag = "method", content = "params")]
pub(crate) enum Command {
    #[serde(rename = "logs_subscribe")]
    Subscribe(LogsFilter),
    #[serde(rename = "logs_query")]
    Query {
        #[serde(flatten)]
        filter: LogsFilter,
        #[serde(flatten)]
        params: LogsQueryParams,
    },
    #[serde(rename = "logs_unsubscribe")]
    Unsubscribe { subscription_id: RequestId },
}

impl LogsWire {
    pub(crate) fn encode_request(
        &self,
        id: &RequestId,
        command: &Command,
    ) -> BridgeResult<Vec<u8>> {
        #[derive(Serialize)]
        struct Request<'a> {
            kind: &'static str,
            instance_id: &'a CoreId,
            request_id: &'a RequestId,
            #[serde(flatten)]
            command: &'a Command,
        }
        if matches!(command, Command::Query { params, .. } if !params.valid()) {
            return Err(error("invalid_argument"));
        }
        let bytes = super::encode(&Request {
            kind: "request",
            instance_id: &self.0,
            request_id: id,
            command,
        })
        .map_err(sanitize)?;
        if bytes.len() > MAX_PAYLOAD {
            return Err(error("invalid_argument"));
        }
        Ok(bytes)
    }
}

pub(crate) async fn write_ready(
    io: &mut (impl AsyncWrite + Unpin),
    bytes: &[u8],
) -> BridgeResult<()> {
    super::write_ready(io, bytes).await.map_err(sanitize)
}

// Do not expose unverified IDs or raw fields to the router or its Debug output.
pub(crate) struct Incoming(Fields);

pub(crate) async fn read_ready(io: &mut (impl AsyncRead + Unpin)) -> BridgeResult<Incoming> {
    let mut header = [0; 4];
    io.read_exact(&mut header[..1])
        .await
        .map_err(|_| transport())?;
    timeout(FRAME_TIMEOUT, async {
        io.read_exact(&mut header[1..])
            .await
            .map_err(|_| transport())?;
        let size = u32::from_be_bytes(header) as usize;
        if !(1..=MAX_BODY).contains(&size) {
            return Err(protocol());
        }
        let mut body = vec![0; size];
        io.read_exact(&mut body).await.map_err(|_| transport())?;
        let text = std::str::from_utf8(&body).map_err(|_| protocol())?;
        serde_json::from_str(text)
            .map(Incoming)
            .map_err(|_| protocol())
    })
    .await
    .map_err(|_| transport())?
}

pub(crate) enum Frame {
    Subscribed(LogsSubscription),
    Page(LogsPage),
    Unsubscribed,
    Error(BridgeError),
    Push(LogsPush),
}

type Pending<'a> = (&'a RequestId, &'a Command);
type Live<'a> = (&'a RequestId, &'a LogsFilter, Sequence);

impl LogsWire {
    /// Check the pending request and live subscription at arrival, after the
    /// blocking read. The live position is H or the last accepted push, not
    /// the WebView's applied cursor. A terminal subscription error returns Err.
    pub(crate) fn validate(
        &self,
        incoming: Incoming,
        pending: Option<Pending<'_>>,
        live: Option<Live<'_>>,
    ) -> BridgeResult<Frame> {
        self.decode(incoming.0, pending, live).map_err(sanitize)
    }

    fn decode(
        &self,
        mut fields: Fields,
        pending: Option<Pending<'_>>,
        live: Option<Live<'_>>,
    ) -> BridgeResult<Frame> {
        let kind: String = fields.take("kind")?;
        let frame = match kind.as_str() {
            "result" => {
                let (id, command) = pending.ok_or_else(protocol)?;
                if &fields.take::<RequestId>("request_id")? != id {
                    return Err(protocol());
                }
                let mut value: Fields = fields.take("value")?;
                let reply = match command {
                    Command::Subscribe(_) => {
                        let sub: LogsSubscription = value.take("logs_subscription")?;
                        if &sub.subscription_id != id {
                            return Err(protocol());
                        }
                        Frame::Subscribed(sub)
                    }
                    Command::Query { filter, params } => {
                        let page: LogsPage = value.take("logs_page")?;
                        if !page.matches(filter, params) {
                            return Err(protocol());
                        }
                        Frame::Page(page)
                    }
                    Command::Unsubscribe { .. } => Frame::Unsubscribed,
                };
                value.finish()?;
                reply
            }
            "error" => {
                let err = super::decode_error(&mut fields)?;
                let id = err.request_id.as_ref().ok_or_else(protocol)?;
                if err.detail.is_some() || err.has_model_check() {
                    return Err(protocol());
                }
                if live.is_some_and(|(owner, _, _)| owner == id)
                    && err.code == "diagnostics_unavailable"
                {
                    fields.finish()?;
                    return Err(error("diagnostics_unavailable"));
                }
                if pending.is_none_or(|(owner, _)| owner != id) {
                    return Err(protocol());
                }
                Frame::Error(if peer_code(&err.code) {
                    sanitize(err)
                } else {
                    error("command_failed")
                })
            }
            super::generated::FRAME_LOG_ENTRY | super::generated::FRAME_LOG_GAP => {
                let (id, filter, previous) = live.ok_or_else(protocol)?;
                let subscription_id = fields.take("subscription_id")?;
                let push = if kind == super::generated::FRAME_LOG_ENTRY {
                    LogsPush::LogEntry {
                        subscription_id,
                        entry: fields.take("entry")?,
                    }
                } else {
                    LogsPush::LogGap {
                        subscription_id,
                        gap: LogGapRange {
                            code: fields.take("code")?,
                            from_seq: fields.take("from_seq")?,
                            to_seq: fields.take("to_seq")?,
                        },
                    }
                };
                if !push.follows(&self.0, id, filter, previous) {
                    return Err(protocol());
                }
                Frame::Push(push)
            }
            _ => return Err(protocol()),
        };
        fields.finish()?;
        Ok(frame)
    }
}
