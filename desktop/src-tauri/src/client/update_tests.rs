use super::*;
use crate::tests::{FIRST, read_json, send, within};
use serde_json::json;
use std::io;
use std::pin::Pin;
use std::task::{Context, Poll, ready};
use tokio::io::{AsyncReadExt, AsyncWrite, AsyncWriteExt, DuplexStream, WriteHalf, duplex};

// A single byte of capacity makes interruption at a frame boundary deterministic.
fn client_pipe(
    inspection: Option<RequestId>,
) -> (Client, DuplexStream, tokio::task::JoinHandle<()>) {
    let (pipe, peer) = duplex(1);
    let (client, pump) = test_client(Box::new(pipe), inspection);
    (client, peer, pump)
}

fn test_client(
    pipe: Stream,
    inspection: Option<RequestId>,
) -> (Client, tokio::task::JoinHandle<()>) {
    let (writes, input) = mpsc::channel(1);
    let client = Client {
        negotiated: Negotiated {
            handoff_continuity: false,
            tool_call_sequences: false,
            mode: Mode::Persistent,
            major: wire::MAJOR,
            minor: wire::MINOR,
            instance_id: FIRST.parse().unwrap(),
            capabilities: vec![Capability::Core, Capability::Inspection],
        },
        server: Arc::new(tempfile::tempfile().unwrap().into()),
        router: Arc::new(Router {
            inspection,
            ..Router::default()
        }),
        writes,
        previews: Semaphore::new(MAX_HANDOFF_PREVIEWS),
    };
    let pump = tokio::spawn(pump(
        pipe,
        client.router.clone(),
        input,
        client.negotiated.clone(),
    ));
    (client, pump)
}

// The peer can receive a whole packet before the Windows write worker reports
// its byte count. Hold only that completion, keeping reads independent.
struct DelayedWrite {
    output: WriteHalf<DuplexStream>,
    completion: Option<oneshot::Receiver<io::Result<()>>>,
    submitted: Option<Vec<u8>>,
}

impl AsyncWrite for DelayedWrite {
    fn poll_write(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
        bytes: &[u8],
    ) -> Poll<io::Result<usize>> {
        if self.completion.is_none() {
            return Pin::new(&mut self.output).poll_write(cx, bytes);
        }
        if let Some(submitted) = &self.submitted {
            assert_eq!(bytes, submitted);
        } else {
            let n = ready!(Pin::new(&mut self.output).poll_write(cx, bytes))?;
            assert_eq!(n, bytes.len());
            self.submitted = Some(bytes.to_vec());
        }
        ready!(Pin::new(self.completion.as_mut().unwrap()).poll(cx)).unwrap()?;
        self.completion = None;
        Poll::Ready(Ok(bytes.len()))
    }

    fn poll_flush(self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.get_mut().output).poll_flush(cx)
    }

    fn poll_shutdown(self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.get_mut().output).poll_shutdown(cx)
    }
}

fn delayed_pipe() -> (
    Client,
    DuplexStream,
    tokio::task::JoinHandle<()>,
    oneshot::Sender<io::Result<()>>,
) {
    let (pipe, peer) = duplex(4096);
    let (read, output) = tokio::io::split(pipe);
    let (complete, completion) = oneshot::channel();
    let write = DelayedWrite {
        output,
        completion: Some(completion),
        submitted: None,
    };
    let (client, pump) = test_client(Box::new(tokio::io::join(read, write)), None);
    (client, peer, pump, complete)
}

async fn receive_before_write_completion(client: &Client, peer: &mut DuplexStream) {
    let ticket = client
        .reserve_write(Capability::Core, "cancel_run", &client.negotiated.instance_id)
        .unwrap();
    let command = Command::CancelRun(RunParams {
        tree_id: FIRST.parse().unwrap(),
        run_id: FIRST.parse().unwrap(),
    });
    let request = client.take_write(ticket, command).unwrap();
    let reply = async {
        let request = read_json(peer).await;
        assert_eq!(request["method"], "cancel_run");
        assert_eq!(client.pause_for_update().unwrap_err().code, "busy");
        send(
            peer,
            json!({"kind":"result", "request_id":request["request_id"], "value":{}}),
        )
        .await;
    };
    let (outcome, ()) = tokio::join!(within(client.exchange(&request)), reply);
    assert!(matches!(outcome, Ok(Reply::Empty)));
}

#[tokio::test(start_paused = true)]
async fn update_exit_after_receipt_waits_for_the_original_write_completion() {
    let (client, mut peer, pump, complete) = delayed_pipe();
    receive_before_write_completion(&client, &mut peer).await;
    let _pause = client.pause_for_update().unwrap();
    complete.send(Ok(())).unwrap();
    within(pump).await.unwrap();
    let mut bytes = vec![];
    peer.read_to_end(&mut bytes).await.unwrap();
    assert_eq!(
        bytes,
        wire::encode_update_exit(&FIRST.parse().unwrap()).unwrap()
    );
}

#[tokio::test(start_paused = true)]
async fn update_exit_after_receipt_still_requires_a_successful_uncancelled_write() {
    for mode in ["failed", "revoked", "timeout"] {
        let start = tokio::time::Instant::now();
        let (client, mut peer, pump, complete) = delayed_pipe();
        receive_before_write_completion(&client, &mut peer).await;
        // Elapse part of the original deadline before requesting the pause.
        if mode == "timeout" {
            tokio::time::advance(wire::FRAME_TIMEOUT / 2).await;
        }
        let pause = client.pause_for_update().unwrap();
        match mode {
            "failed" => complete.send(Err(io::ErrorKind::BrokenPipe.into())).unwrap(),
            "revoked" => drop(pause),
            _ => (),
        }
        within(pump).await.unwrap();
        let mut bytes = vec![];
        peer.read_to_end(&mut bytes).await.unwrap();
        assert!(bytes.is_empty(), "appended bytes after {mode}");
        assert_eq!(
            start.elapsed(),
            if mode == "timeout" {
                wire::FRAME_TIMEOUT
            } else {
                std::time::Duration::ZERO
            }
        );
    }
}

#[tokio::test(start_paused = true)]
async fn update_exit_does_not_treat_a_dropped_request_as_a_reply() {
    let (client, mut peer, pump, complete) = delayed_pipe();
    tokio::select! {
        _ = client.unsubscribe(RequestId::new().unwrap()) => panic!("unexpected reply"),
        request = read_json(&mut peer) => assert_eq!(request["method"], "unsubscribe"),
    }
    let _pause = client.pause_for_update().unwrap();
    complete.send(Ok(())).unwrap();
    within(pump).await.unwrap();
    assert_eq!(peer.read(&mut [0]).await.unwrap(), 0);
}

#[tokio::test]
async fn update_exit_never_follows_a_partial_packet_confirmation_or_read() {
    for mode in ["packet", "confirmation", "read"] {
        let (client, mut peer, pump) = client_pipe(None);
        let id = RequestId::new().unwrap();
        let command = Command::Subscribe(SubscribeParams {
            tree_id: FIRST.parse().unwrap(),
            after_seq: 0.try_into().unwrap(),
        });
        let feed = client.register_stream(id.clone(), command).unwrap();
        if mode == "read" {
            within(peer.write_all(&[0, 0])).await.unwrap();
        } else {
            if mode == "packet" {
                client.start_stream(&feed).await.unwrap();
            } else {
                client.applied(&id, 1.try_into().unwrap()).unwrap();
            }
            assert_eq!(within(peer.read_u8()).await.unwrap(), 0);
        }
        let _pause = client.pause_for_update().unwrap();
        within(pump).await.unwrap();
        let mut bytes = vec![];
        peer.read_to_end(&mut bytes).await.unwrap();
        assert!(bytes.is_empty(), "appended bytes after partial {mode}");
    }
}

#[tokio::test]
async fn update_exit_is_unavailable_on_the_inspection_router_even_with_core() {
    let (client, mut peer, pump) = client_pipe(Some(RequestId::new().unwrap()));
    assert!(client.pause_for_update().is_err());
    assert!(client.error().is_none());
    client.close();
    within(pump).await.unwrap();
    assert_eq!(peer.read(&mut [0]).await.unwrap(), 0);
}

#[tokio::test(start_paused = true)]
async fn update_exit_uses_one_frame_deadline_without_retries() {
    let (client, mut peer, pump) = client_pipe(None);
    let start = tokio::time::Instant::now();
    let _pause = client.pause_for_update().unwrap();
    within(pump).await.unwrap();
    assert_eq!(start.elapsed(), wire::FRAME_TIMEOUT);
    let mut bytes = vec![];
    peer.read_to_end(&mut bytes).await.unwrap();
    assert_eq!(bytes, [0]);
}
