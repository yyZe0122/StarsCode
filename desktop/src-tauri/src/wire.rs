#[cfg(test)]
mod tests;
pub(crate) mod types;

use std::collections::{HashMap, HashSet};
use std::fmt;
use std::time::Duration;

use serde::de::{self, DeserializeOwned, MapAccess, SeqAccess, Visitor};
use serde::{Deserialize, Deserializer, Serialize};
use serde_json::value::RawValue;
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt};
use tokio::time::timeout;

use types::*;

pub(crate) const MAX_PAYLOAD: usize = 1 << 20;
pub(crate) const FRAME_TIMEOUT: Duration = Duration::from_secs(5);
const MAJOR: u32 = 1;
const MINOR: u32 = 7;

pub(crate) enum Frame {
    Hello,
    HelloAck(Ack),
    Request,
    Result(RequestId, Box<Reply>),
    Error(BridgeError),
    Event(RequestId, CoreId, TreeEvent),
    Snapshot(RequestId, TreeSnapshot),
}

pub(crate) struct Ack {
    major: u32,
    minor: u32,
    instance_id: CoreId,
    capabilities: Vec<String>,
}

#[derive(Debug)]
pub(crate) enum Reply {
    Empty,
    ListRoots(ListRootsResult),
    RootView(RootView),
    RootHistory(RootHistoryPage),
    StartTurn(StartTurnResult),
    Subscribe(SubscriptionBoundary),
    Interaction(InteractionDetail),
    PrepareHandoff(PreparedHandoff),
    TurnHandoff(Option<TurnHandoff>),
}

#[derive(Debug, Serialize)]
#[serde(tag = "method", content = "params", rename_all = "snake_case")]
pub(crate) enum Command {
    ListRoots(ListRootsParams),
    RootView(RootViewParams),
    RootHistory(RootHistoryParams),
    StartTurn(StartTurnParams),
    CancelRun(RunParams),
    Subscribe(SubscribeParams),
    Unsubscribe(UnsubscribeParams),
    GetInteraction(InteractionParams),
    AnswerApproval(ApprovalParams),
    AnswerQuestion(QuestionParams),
    PrepareHandoff(PrepareHandoffParams),
    GetTurnHandoff(RunParams),
}

impl Command {
    pub(crate) fn method(&self) -> &'static str {
        match self {
            Self::ListRoots(_) => "list_roots",
            Self::RootView(_) => "root_view",
            Self::RootHistory(_) => "root_history",
            Self::StartTurn(_) => "start_turn",
            Self::CancelRun(_) => "cancel_run",
            Self::Subscribe(_) => "subscribe",
            Self::Unsubscribe(_) => "unsubscribe",
            Self::GetInteraction(_) => "get_interaction",
            Self::AnswerApproval(_) => "answer_approval",
            Self::AnswerQuestion(_) => "answer_question",
            Self::PrepareHandoff(_) => "prepare_handoff",
            Self::GetTurnHandoff(_) => "get_turn_handoff",
        }
    }

    pub(crate) fn require_capabilities(&self, ack: &Negotiated) -> BridgeResult<()> {
        use Capability::*;
        let required: &[_] = match self {
            Self::ListRoots(_) => &[ListRoots],
            Self::RootHistory(_) => &[RootHistory],
            Self::GetInteraction(_) | Self::AnswerApproval(_) | Self::AnswerQuestion(_) => {
                &[HumanInteractions]
            }
            Self::PrepareHandoff(_) => &[TurnSelection, TurnHandoff],
            Self::GetTurnHandoff(_) => &[TurnHandoff],
            Self::StartTurn(params) if params.handoff.is_some() => &[TurnSelection, TurnHandoff],
            Self::StartTurn(params) if params.has_selection() => &[TurnSelection],
            _ => &[],
        };
        for capability in required {
            if !ack.supports(*capability) {
                return Err(BridgeError::local(
                    "unsupported_command",
                    format!("{} requires {}", self.method(), capability.name()),
                ));
            }
        }
        Ok(())
    }

    fn validate(&self) -> BridgeResult<()> {
        match self {
            Self::RootHistory(params)
                if params.before_seq.is_some() && params.after_seq.is_some() =>
            {
                Err(BridgeError::invalid(
                    "before_seq and after_seq are mutually exclusive",
                ))
            }
            Self::StartTurn(params)
                if params
                    .handoff
                    .as_ref()
                    .is_some_and(|handoff| !handoff.confirmed) =>
            {
                Err(BridgeError::invalid("handoff must be explicitly confirmed"))
            }
            _ => Ok(()),
        }
    }

    pub(crate) fn accepts(&self, reply: &Reply) -> bool {
        match (self, reply) {
            (Self::ListRoots(_), Reply::ListRoots(_))
            | (
                Self::CancelRun(_)
                | Self::Unsubscribe(_)
                | Self::AnswerApproval(_)
                | Self::AnswerQuestion(_),
                Reply::Empty,
            )
            | (Self::Subscribe(_), Reply::Subscribe(_))
            | (Self::PrepareHandoff(_), Reply::PrepareHandoff(_))
            | (Self::GetTurnHandoff(_), Reply::TurnHandoff(_)) => true,
            (Self::RootView(params), Reply::RootView(view)) => view.tree_id == params.tree_id,
            (Self::RootHistory(params), Reply::RootHistory(page)) => {
                page.tree_id == params.tree_id
                    && page.head_seq == params.head_seq
                    && page.run_id == params.run_id
            }
            (Self::StartTurn(params), Reply::StartTurn(started)) => params
                .session_id
                .as_ref()
                .is_none_or(|tree| tree == &started.tree_id),
            (Self::GetInteraction(params), Reply::Interaction(item)) => {
                item.tree_id == params.tree_id
                    && item.task_id == params.task_id
                    && item.kind == params.kind
                    && item.id == params.id
            }
            _ => false,
        }
    }
}

pub(crate) fn encode_request(
    ack: &Negotiated,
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
    command.validate()?;
    encode(&Request {
        kind: "request",
        instance_id: &ack.instance_id,
        request_id: id,
        command,
    })
}

fn hello() -> BridgeResult<Vec<u8>> {
    #[derive(Serialize)]
    struct Hello {
        kind: &'static str,
        major: u32,
        minor: u32,
        capabilities: [Capability; 8],
    }
    encode(&Hello {
        kind: "hello",
        major: MAJOR,
        minor: MINOR,
        capabilities: Capability::ALL,
    })
}

pub(crate) fn encode(value: &impl Serialize) -> BridgeResult<Vec<u8>> {
    let mut raw = vec![0_u8; 4];
    serde_json::to_writer(&mut raw, value).map_err(|err| BridgeError::invalid(err.to_string()))?;
    let size = raw.len() - 4;
    if !(1..=MAX_PAYLOAD).contains(&size) {
        return Err(BridgeError::invalid(
            "IPC payload length outside 1..=1048576",
        ));
    }
    raw[..4].copy_from_slice(&(size as u32).to_be_bytes());
    Ok(raw)
}

pub(crate) trait Transport: AsyncRead + AsyncWrite + Unpin + Send {}
impl<T: AsyncRead + AsyncWrite + Unpin + Send> Transport for T {}
pub(crate) type Stream = Box<dyn Transport>;

pub(crate) async fn negotiate(io: &mut Stream) -> BridgeResult<Negotiated> {
    let offer = hello()?;
    let frame = timeout(FRAME_TIMEOUT, async {
        io.write_all(&offer).await.map_err(BridgeError::transport)?;
        let mut header = [0_u8; 4];
        io.read_exact(&mut header)
            .await
            .map_err(BridgeError::transport)?;
        read_body(io, header).await
    })
    .await
    .map_err(|_| BridgeError::local("transport_error", "IPC handshake timed out"))??;
    match frame {
        Frame::HelloAck(ack) => verify_ack(ack),
        Frame::Error(err)
            if err.request_id.is_none()
                && (err.code == "protocol_error"
                    || err
                        .supported_major
                        .is_some_and(|major| major > 0 && major != MAJOR)) =>
        {
            Err(err)
        }
        _ => Err(BridgeError::protocol("expected hello_ack")),
    }
}

fn verify_ack(ack: Ack) -> BridgeResult<Negotiated> {
    if ack.major != MAJOR {
        let mut err = BridgeError::local(
            "version_mismatch",
            format!("IPC major {} is required", MAJOR),
        );
        err.supported_major = Some(ack.major);
        return Err(err);
    }
    if ack.minor > MINOR {
        return Err(BridgeError::protocol(
            "hello_ack exceeded the offered minor version",
        ));
    }
    let mut capabilities = Vec::new();
    for name in ack.capabilities {
        let capability = Capability::ALL
            .into_iter()
            .find(|cap| cap.name() == name)
            .ok_or_else(|| {
                BridgeError::protocol(format!("hello_ack granted an unoffered capability {name}"))
            })?;
        capabilities.push(capability);
    }
    if ack.minor < MINOR {
        return Err(BridgeError::local(
            "unsupported_command",
            "IPC 1.7 is required",
        ));
    }
    for required in [Capability::Tree, Capability::RootView] {
        if !capabilities.contains(&required) {
            return Err(BridgeError::local(
                "unsupported_command",
                format!("Core is missing required capability {}", required.name()),
            ));
        }
    }
    Ok(Negotiated {
        major: ack.major,
        minor: ack.minor,
        instance_id: ack.instance_id,
        capabilities,
    })
}

pub(crate) async fn read_ready(io: &mut (impl AsyncRead + Unpin)) -> BridgeResult<Frame> {
    let mut header = [0_u8; 4];
    io.read_exact(&mut header[..1])
        .await
        .map_err(BridgeError::transport)?;
    timeout(FRAME_TIMEOUT, async {
        io.read_exact(&mut header[1..])
            .await
            .map_err(BridgeError::transport)?;
        read_body(io, header).await
    })
    .await
    .map_err(|_| BridgeError::local("transport_error", "IPC frame read timed out"))?
}

async fn read_body(io: &mut (impl AsyncRead + Unpin), header: [u8; 4]) -> BridgeResult<Frame> {
    let size = u32::from_be_bytes(header) as usize;
    if !(1..=MAX_PAYLOAD).contains(&size) {
        return Err(BridgeError::protocol(
            "IPC payload length outside 1..=1048576",
        ));
    }
    let mut body = vec![0; size];
    io.read_exact(&mut body)
        .await
        .map_err(BridgeError::transport)?;
    decode(&body)
}

pub(crate) async fn write_ready(
    io: &mut (impl AsyncWrite + Unpin),
    bytes: &[u8],
) -> BridgeResult<()> {
    timeout(FRAME_TIMEOUT, io.write_all(bytes))
        .await
        .map_err(|_| BridgeError::local("transport_error", "IPC frame write timed out"))?
        .map_err(BridgeError::transport)
}

struct Fields(HashMap<String, Box<RawValue>>);

impl<'de> Deserialize<'de> for Fields {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        struct Object;
        impl<'de> Visitor<'de> for Object {
            type Value = Fields;

            fn expecting(&self, out: &mut fmt::Formatter<'_>) -> fmt::Result {
                out.write_str("an IPC object")
            }

            fn visit_map<A: MapAccess<'de>>(self, mut entries: A) -> Result<Fields, A::Error> {
                let mut fields = HashMap::new();
                while let Some(key) = entries.next_key::<String>()? {
                    if fields.contains_key(&key) {
                        return Err(de::Error::custom(format!("duplicate field {key:?}")));
                    }
                    fields.insert(key, entries.next_value()?);
                }
                Ok(Fields(fields))
            }
        }
        deserializer.deserialize_map(Object)
    }
}

impl Fields {
    fn take<T: DeserializeOwned>(&mut self, key: &str) -> BridgeResult<T> {
        self.optional(key)?
            .ok_or_else(|| BridgeError::protocol(format!("missing field {key:?}")))
    }

    fn optional<T: DeserializeOwned>(&mut self, key: &str) -> BridgeResult<Option<T>> {
        self.0.remove(key).map(|raw| decode_json(&raw)).transpose()
    }

    fn finish(self) -> BridgeResult<()> {
        if let Some(field) = self.0.keys().next() {
            return Err(BridgeError::protocol(format!("unknown field {field:?}")));
        }
        Ok(())
    }
}

fn token(text: &str) -> bool {
    text.as_bytes().first().is_some_and(u8::is_ascii_lowercase)
        && text
            .bytes()
            .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b"_.-".contains(&b))
}

fn versions(fields: &mut Fields) -> BridgeResult<(u32, u32, Vec<String>)> {
    let major = fields.take("major")?;
    let minor = fields.take("minor")?;
    let mut caps: Vec<String> = fields.take("capabilities")?;
    caps.sort_unstable();
    if caps.iter().any(|cap| cap.len() > 64 || !token(cap))
        || caps.windows(2).any(|pair| pair[0] == pair[1])
    {
        return Err(BridgeError::protocol("invalid or duplicate capability"));
    }
    Ok((major, minor, caps))
}

pub(crate) fn decode(body: &[u8]) -> BridgeResult<Frame> {
    if !(1..=MAX_PAYLOAD).contains(&body.len()) {
        return Err(BridgeError::protocol(
            "IPC payload length outside 1..=1048576",
        ));
    }
    // RawValue can skip decoding strings, so validate UTF-8 before any field is retained.
    std::str::from_utf8(body).map_err(|err| BridgeError::protocol(err.to_string()))?;
    let mut fields: Fields =
        serde_json::from_slice(body).map_err(|err| BridgeError::protocol(err.to_string()))?;
    let kind: String = fields.take("kind")?;
    let frame = match kind.as_str() {
        "hello" => {
            versions(&mut fields)?;
            Frame::Hello
        }
        "hello_ack" => {
            let (major, minor, capabilities) = versions(&mut fields)?;
            Frame::HelloAck(Ack {
                major,
                minor,
                capabilities,
                instance_id: fields.take("instance_id")?,
            })
        }
        "request" => {
            fields.take::<CoreId>("instance_id")?;
            fields.take::<RequestId>("request_id")?;
            let method: String = fields.take("method")?;
            let params: Box<RawValue> = fields.take("params")?;
            decode_command(&method, &params)?;
            Frame::Request
        }
        "result" => {
            let id = fields.take("request_id")?;
            let value: Box<RawValue> = fields.take("value")?;
            Frame::Result(id, Box::new(decode_reply(&value, body.len() + 4)?))
        }
        "error" => Frame::Error(decode_error(&mut fields)?),
        "event" => {
            let event: TreeEvent = fields.take("event")?;
            event.validate()?;
            // Inspect opaque objects without translating JSON numbers or re-encoding the payload.
            decode_json::<UniqueKeys>(&event.payload)?;
            Frame::Event(
                fields.take("subscription_id")?,
                fields.take("tree_id")?,
                event,
            )
        }
        "snapshot" => {
            let id = fields.take("subscription_id")?;
            let snapshot = TreeSnapshot {
                tree_id: fields.take("tree_id")?,
                snapshot_seq: fields.take("snapshot_seq")?,
                tree_state: fields.take("tree_state")?,
                partial_text: fields.take("partial_text")?,
                pending: fields.take("pending")?,
            };
            snapshot.validate()?;
            Frame::Snapshot(id, snapshot)
        }
        _ => {
            return Err(BridgeError::protocol(format!(
                "unknown frame kind {kind:?}"
            )));
        }
    };
    fields.finish()?;
    Ok(frame)
}

fn decode_command(method: &str, raw: &RawValue) -> BridgeResult<()> {
    let command = match method {
        "list_roots" => Command::ListRoots(decode_json(raw)?),
        "root_view" => Command::RootView(decode_json(raw)?),
        "root_history" => Command::RootHistory(decode_json(raw)?),
        "start_turn" => Command::StartTurn(decode_json(raw)?),
        "cancel_run" => Command::CancelRun(decode_json(raw)?),
        "subscribe" => Command::Subscribe(decode_json(raw)?),
        "unsubscribe" => Command::Unsubscribe(decode_json(raw)?),
        "get_interaction" => Command::GetInteraction(decode_json(raw)?),
        "answer_approval" => Command::AnswerApproval(decode_json(raw)?),
        "answer_question" => Command::AnswerQuestion(decode_json(raw)?),
        "prepare_handoff" => Command::PrepareHandoff(decode_json(raw)?),
        "get_turn_handoff" => Command::GetTurnHandoff(decode_json(raw)?),
        _ => {
            return Err(BridgeError::protocol(format!(
                "unexpected request method {method:?}"
            )));
        }
    };
    command
        .validate()
        .map_err(|err| BridgeError::protocol(err.to_string()))
}

fn decode_reply(raw: &RawValue, frame_size: usize) -> BridgeResult<Reply> {
    let mut fields: Fields = decode_json(raw)?;
    let reply = if fields.0.is_empty() {
        Reply::Empty
    } else if fields.0.contains_key("roots") {
        let list: ListRootsResult = decode_json(raw)?;
        list.validate()?;
        return Ok(Reply::ListRoots(list));
    } else if fields.0.contains_key("root_view") {
        let view: RootView = fields.take("root_view")?;
        view.validate()?;
        Reply::RootView(view)
    } else if fields.0.contains_key("root_history") {
        if frame_size > MAX_PAYLOAD {
            return Err(BridgeError::protocol(
                "root_history frame including its header exceeds 1 MiB",
            ));
        }
        let page: RootHistoryPage = fields.take("root_history")?;
        page.validate()?;
        Reply::RootHistory(page)
    } else if fields.0.contains_key("interaction") {
        let detail: InteractionDetail = fields.take("interaction")?;
        detail.validate()?;
        Reply::Interaction(detail)
    } else if fields.0.contains_key("source") {
        return Ok(Reply::PrepareHandoff(decode_json(raw)?));
    } else if fields.0.contains_key("handoff") {
        Reply::TurnHandoff(fields.take("handoff")?)
    } else if fields.0.contains_key("tree_id") {
        return Ok(Reply::StartTurn(decode_json(raw)?));
    } else if fields.0.contains_key("mode") {
        return Ok(Reply::Subscribe(decode_json(raw)?));
    } else {
        return Err(BridgeError::protocol("unknown result value"));
    };
    fields.finish()?;
    Ok(reply)
}

fn decode_error(fields: &mut Fields) -> BridgeResult<BridgeError> {
    let code: String = fields.take("code")?;
    let request_id: Option<RequestId> = fields.optional("request_id")?;
    let detail: Option<String> = fields.optional("detail")?;
    let supported_major = fields.optional("supported_major")?;
    let scope_valid = match code.as_str() {
        "version_mismatch" => request_id.is_none() && supported_major.is_some(),
        "protocol_error" => supported_major.is_none(),
        _ => supported_major.is_none() && request_id.is_some(),
    };
    if !token(&code)
        || !scope_valid
        || detail
            .as_ref()
            .is_some_and(|text| request_id.is_none() || text.is_empty())
    {
        return Err(BridgeError::protocol("invalid error frame"));
    }
    Ok(BridgeError {
        code,
        request_id,
        detail,
        supported_major,
    })
}

struct UniqueKeys;

impl<'de> Deserialize<'de> for UniqueKeys {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        deserializer.deserialize_any(Self)
    }
}

impl<'de> Visitor<'de> for UniqueKeys {
    type Value = UniqueKeys;

    fn expecting(&self, out: &mut fmt::Formatter<'_>) -> fmt::Result {
        out.write_str("a JSON value with unique object keys")
    }

    fn visit_map<A: MapAccess<'de>>(self, mut map: A) -> Result<Self, A::Error> {
        let mut seen = HashSet::new();
        while let Some(key) = map.next_key::<String>()? {
            if !seen.insert(key) {
                return Err(de::Error::custom("duplicate event payload key"));
            }
            map.next_value::<Self>()?;
        }
        Ok(self)
    }

    fn visit_seq<A: SeqAccess<'de>>(self, mut seq: A) -> Result<Self, A::Error> {
        while seq.next_element::<Self>()?.is_some() {}
        Ok(self)
    }

    fn visit_bool<E: de::Error>(self, _: bool) -> Result<Self, E> {
        Ok(self)
    }
    fn visit_i64<E: de::Error>(self, _: i64) -> Result<Self, E> {
        Ok(self)
    }
    fn visit_u64<E: de::Error>(self, _: u64) -> Result<Self, E> {
        Ok(self)
    }
    fn visit_f64<E: de::Error>(self, _: f64) -> Result<Self, E> {
        Ok(self)
    }
    fn visit_str<E: de::Error>(self, _: &str) -> Result<Self, E> {
        Ok(self)
    }
    fn visit_unit<E: de::Error>(self) -> Result<Self, E> {
        Ok(self)
    }
}
