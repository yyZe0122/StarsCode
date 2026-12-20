use std::future::Future;
use std::io::{self, Cursor};
use std::os::windows::io::{AsRawHandle, FromRawHandle, OwnedHandle};
use std::pin::Pin;
use std::ptr::null;
use std::sync::{Arc, Mutex};
use std::task::{Context, Poll, ready};

use tokio::io::{AsyncRead, AsyncWrite, ReadBuf};
use tokio::task::{JoinHandle, spawn_blocking};
use windows_sys::Win32::Foundation::{
    ERROR_BROKEN_PIPE, ERROR_IO_PENDING, ERROR_NO_DATA, ERROR_PIPE_NOT_CONNECTED,
};
use windows_sys::Win32::Storage::FileSystem::{ReadFile, WriteFile};
use windows_sys::Win32::System::IO::{CancelIoEx, GetOverlappedResult, OVERLAPPED};
use windows_sys::Win32::System::Threading::CreateEventW;

/// Owns an authenticated overlapped handle. A write completes when Windows
/// reports its transferred bytes, so the frame deadline includes backpressure.
pub(crate) struct Pipe {
    pub(crate) server: Arc<OwnedHandle>,
    handle: Arc<Handle>,
    read: Option<Transfer>,
    write: Option<Transfer>,
    buffered: Cursor<Vec<u8>>,
}

struct Handle {
    pipe: OwnedHandle,
    closed: Mutex<bool>,
}

type Transfer = JoinHandle<io::Result<(Vec<u8>, usize)>>;

impl Pipe {
    pub(super) fn new(handle: OwnedHandle, server: OwnedHandle) -> Self {
        Self {
            server: Arc::new(server),
            handle: Arc::new(Handle {
                pipe: handle,
                closed: Mutex::new(false),
            }),
            read: None,
            write: None,
            buffered: Cursor::new(Vec::new()),
        }
    }

    #[cfg(test)]
    pub(crate) fn fixture_server_pid(&self) -> u32 {
        use windows_sys::Win32::System::Pipes::GetNamedPipeServerProcessId;
        let mut pid = 0;
        let ok = unsafe { GetNamedPipeServerProcessId(self.handle.pipe.as_raw_handle(), &mut pid) };
        assert_ne!(ok, 0, "{}", io::Error::last_os_error());
        pid
    }
}

impl Drop for Pipe {
    fn drop(&mut self) {
        let mut closed = self.handle.closed.lock().unwrap();
        *closed = true;
        // Every submitted operation retains the handle and its buffers until
        // GetOverlappedResult returns, including after cancellation.
        unsafe { CancelIoEx(self.handle.pipe.as_raw_handle(), null()) };
    }
}

impl Handle {
    fn operation(self: &Arc<Self>, mut bytes: Vec<u8>, read: bool) -> Transfer {
        let handle = self.clone();
        spawn_blocking(move || {
            // The event and OVERLAPPED stay live at fixed addresses until completion.
            let event = unsafe { CreateEventW(null(), 1, 0, null()) };
            if event.is_null() {
                return Err(io::Error::last_os_error());
            }
            let event = unsafe { OwnedHandle::from_raw_handle(event) };
            let mut overlapped = OVERLAPPED {
                hEvent: event.as_raw_handle(),
                ..OVERLAPPED::default()
            };
            let mut count = 0;
            let raw = handle.pipe.as_raw_handle();
            let started = {
                // Closing and submission share the gate. A queued blocking
                // operation cannot submit I/O after the final cancellation.
                let closed = handle.closed.lock().unwrap();
                if *closed {
                    return Err(io::Error::new(io::ErrorKind::BrokenPipe, "pipe closed"));
                }
                let ok = if read {
                    unsafe {
                        ReadFile(
                            raw,
                            bytes.as_mut_ptr(),
                            bytes.len() as u32,
                            &mut count,
                            &mut overlapped,
                        )
                    }
                } else {
                    unsafe {
                        WriteFile(
                            raw,
                            bytes.as_ptr(),
                            bytes.len() as u32,
                            &mut count,
                            &mut overlapped,
                        )
                    }
                };
                if ok == 0 {
                    Err(io::Error::last_os_error())
                } else {
                    Ok(())
                }
            };
            let result = match started {
                Err(err) if err.raw_os_error() != Some(ERROR_IO_PENDING as i32) => Err(err),
                _ => {
                    // The worker waits on this operation's own event. The read
                    // and write can be pending on the same handle independently.
                    if unsafe { GetOverlappedResult(raw, &overlapped, &mut count, 1) } == 0 {
                        Err(io::Error::last_os_error())
                    } else {
                        Ok(count as usize)
                    }
                }
            };
            match result {
                Ok(count) => Ok((bytes, count)),
                Err(err)
                    if read
                        && matches!(
                            err.raw_os_error().map(|code| code as u32),
                            Some(ERROR_BROKEN_PIPE | ERROR_PIPE_NOT_CONNECTED | ERROR_NO_DATA)
                        ) =>
                {
                    Ok((bytes, 0))
                }
                Err(err) => Err(err),
            }
        })
    }
}

impl AsyncRead for Pipe {
    fn poll_read(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
        out: &mut ReadBuf<'_>,
    ) -> Poll<io::Result<()>> {
        if out.remaining() == 0 {
            return Poll::Ready(Ok(()));
        }
        if self.buffered.position() as usize == self.buffered.get_ref().len() {
            if self.read.is_none() {
                self.read = Some(self.handle.operation(vec![0; out.remaining()], true));
            }
            let (mut bytes, size) = ready!(poll_transfer(&mut self.read, cx))?;
            bytes.truncate(size);
            self.buffered = Cursor::new(bytes);
        }
        let offset = self.buffered.position() as usize;
        let size = out.remaining().min(self.buffered.get_ref().len() - offset);
        out.put_slice(&self.buffered.get_ref()[offset..offset + size]);
        self.buffered.set_position((offset + size) as u64);
        Poll::Ready(Ok(()))
    }
}

impl AsyncWrite for Pipe {
    fn poll_write(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
        bytes: &[u8],
    ) -> Poll<io::Result<usize>> {
        if self.write.is_none() {
            if bytes.is_empty() {
                return Poll::Ready(Ok(0));
            }
            self.write = Some(self.handle.operation(bytes.to_vec(), false));
        }
        poll_transfer(&mut self.write, cx).map_ok(|(_, size)| size)
    }

    fn poll_flush(self: Pin<&mut Self>, _: &mut Context<'_>) -> Poll<io::Result<()>> {
        Poll::Ready(Ok(()))
    }

    fn poll_shutdown(self: Pin<&mut Self>, _: &mut Context<'_>) -> Poll<io::Result<()>> {
        Poll::Ready(Ok(()))
    }
}

fn poll_transfer(
    transfer: &mut Option<Transfer>,
    cx: &mut Context<'_>,
) -> Poll<io::Result<(Vec<u8>, usize)>> {
    let result = ready!(Pin::new(transfer.as_mut().expect("transfer was submitted")).poll(cx));
    *transfer = None;
    Poll::Ready(result.map_err(io::Error::other)?)
}
