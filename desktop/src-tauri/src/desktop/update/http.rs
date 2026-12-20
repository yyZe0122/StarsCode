use std::ffi::c_void;
use std::io::Write;
use std::ptr::{null, null_mut};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use windows_sys::Win32::Foundation::GetLastError;
use windows_sys::Win32::Networking::WinHttp::*;
use windows_sys::core::w;

use super::release::{Asset, METADATA_LIMIT};
use super::{Failure, Result};

const API: &str = "api.github.com";
const CDN: &str = "release-assets.githubusercontent.com";
const RELEASES: &str = "/repos/yyZe0122/StarsCode/releases";
const PREFIX: &str = "/github-production-release-asset/";

#[derive(Clone, Copy)]
pub(super) enum Target<'a> {
    Latest,
    Attachment(&'a Asset),
}

impl Target<'_> {
    fn path(self) -> String {
        match self {
            Self::Latest => format!("{RELEASES}/latest"),
            Self::Attachment(asset) => format!("{RELEASES}/assets/{}", asset.id),
        }
    }

    fn limit(self) -> u64 {
        match self {
            Self::Latest => METADATA_LIMIT as u64,
            Self::Attachment(asset) => asset.size,
        }
    }
}

// Neither authority nor scheme is forwarded to WinHTTP. Rebuild each
// connection with one of the two literal hosts. Preserve the signed query
// byte-for-byte in memory only.
fn redirect(location: &str) -> Result<&str> {
    let rest = location
        .strip_prefix("https://")
        .and_then(|s| s.strip_prefix(CDN))
        .ok_or(Failure::Network)?;
    let path = rest.strip_prefix(":443").unwrap_or(rest);
    let suffix = path
        .split('?')
        .next()
        .unwrap()
        .strip_prefix(PREFIX)
        .ok_or(Failure::Network)?;
    if !path
        .bytes()
        .all(|b| b.is_ascii_graphic() && !matches!(b, b'\\' | b'#'))
        || suffix.split('/').any(|part| {
            matches!(part, "" | "." | "..")
                || !part
                    .bytes()
                    .all(|c| c.is_ascii_alphanumeric() || b"-._~".contains(&c))
        })
    {
        return Err(Failure::Network);
    }
    Ok(path)
}

fn response_path(
    target: Target<'_>,
    status: u16,
    hops: usize,
    location: &str,
) -> Result<Option<String>> {
    match status {
        200 => Ok(None),
        302 if matches!(target, Target::Attachment(_)) && hops < 3 => {
            Ok(Some(redirect(location)?.to_owned()))
        }
        404 | 410 => Err(Failure::Changed),
        _ => Err(Failure::Network),
    }
}

fn backoff(retry: Option<&str>, reset: Option<&str>, now: u64) -> Duration {
    let retry = retry
        .and_then(|s| s.parse::<u64>().ok())
        .unwrap_or_default();
    let reset = reset
        .and_then(|s| s.parse::<u64>().ok())
        .unwrap_or_default();
    Duration::from_secs(retry.max(reset.saturating_sub(now)).clamp(3600, 86400))
}

fn copy_body(
    target: Target<'_>,
    declared: Option<u64>,
    mut read: impl FnMut(&mut [u8]) -> Result<usize>,
    out: &mut dyn Write,
) -> Result<()> {
    let exact = matches!(target, Target::Attachment(_));
    let limit = target.limit();
    if declared.is_some_and(|len| len > limit || (exact && len != limit)) {
        return Err(Failure::Package);
    }
    let mut received = 0;
    let mut buf = vec![0; 64 << 10];
    loop {
        let n = read(&mut buf)?;
        if n == 0 {
            break;
        }
        received += n as u64;
        if received > limit {
            return Err(Failure::Package);
        }
        out.write_all(&buf[..n])
            .map_err(|_| Failure::Installation)?;
    }
    if received == 0
        || (exact && received != limit)
        || declared.is_some_and(|size| size != received)
    {
        return Err(Failure::Package);
    }
    Ok(())
}

struct Handle(*mut c_void);

impl Drop for Handle {
    fn drop(&mut self) {
        unsafe { WinHttpCloseHandle(self.0) };
    }
}

fn os_failure() -> Failure {
    if unsafe { GetLastError() } == ERROR_WINHTTP_TIMEOUT {
        Failure::Timeout
    } else {
        Failure::Network
    }
}

fn ok(status: i32) -> Result<()> {
    if status == 0 {
        Err(os_failure())
    } else {
        Ok(())
    }
}

impl Handle {
    fn new(handle: *mut c_void) -> Result<Self> {
        if handle.is_null() {
            Err(os_failure())
        } else {
            Ok(Self(handle))
        }
    }

    fn set(&self, option: u32, value: u32) -> Result<()> {
        unsafe {
            ok(WinHttpSetOption(
                self.0,
                option,
                (&value as *const u32).cast(),
                size_of::<u32>() as u32,
            ))
        }
    }

    fn header(&self, query: u32, name: *const u16) -> Result<Option<String>> {
        let mut buf = vec![0u16; 8192];
        let mut bytes = (buf.len() * 2) as u32;
        if unsafe {
            WinHttpQueryHeaders(
                self.0,
                query,
                name,
                buf.as_mut_ptr().cast(),
                &mut bytes,
                null_mut(),
            )
        } == 0
        {
            return if unsafe { GetLastError() } == ERROR_WINHTTP_HEADER_NOT_FOUND {
                Ok(None)
            } else {
                Err(Failure::Network)
            };
        }
        String::from_utf16(&buf[..bytes as usize / 2])
            .map(Some)
            .map_err(|_| Failure::Network)
    }
}

fn wide(text: &str) -> Vec<u16> {
    text.encode_utf16().chain([0]).collect()
}

fn open_session() -> Result<Handle> {
    let session = Handle::new(unsafe {
        WinHttpOpen(
            w!("StarsCode-Desktop"),
            WINHTTP_ACCESS_TYPE_DEFAULT_PROXY,
            null(),
            null(),
            0,
        )
    })?;
    ok(unsafe { WinHttpSetTimeouts(session.0, 5000, 5000, 5000, 10000) })?;
    session.set(WINHTTP_OPTION_CONNECT_RETRIES, 1)?;
    Ok(session)
}

fn open_request(connection: &Handle, path: &str) -> Result<Handle> {
    let request = Handle::new(unsafe {
        WinHttpOpenRequest(
            connection.0,
            w!("GET"),
            wide(path).as_ptr(),
            null(),
            null(),
            null(),
            WINHTTP_FLAG_SECURE | WINHTTP_FLAG_REFRESH | WINHTTP_FLAG_ESCAPE_DISABLE_QUERY,
        )
    })?;
    request.set(
        WINHTTP_OPTION_DISABLE_FEATURE,
        WINHTTP_DISABLE_COOKIES | WINHTTP_DISABLE_AUTHENTICATION | WINHTTP_DISABLE_REDIRECTS,
    )?;
    request.set(
        WINHTTP_OPTION_AUTOLOGON_POLICY,
        WINHTTP_AUTOLOGON_SECURITY_LEVEL_HIGH,
    )?;
    Ok(request)
}

// Synchronous WinHTTP runs only on the single native worker. Timeouts bound
// blocking I/O. The total budget and page lease are checked between reads
// and before following a redirect, including a late return after sleep.
pub(super) fn fetch(
    target: Target<'_>,
    out: &mut dyn Write,
    mut current: impl FnMut() -> Result<()>,
    mut received: impl FnMut(u64) -> Result<()>,
) -> Result<()> {
    let start = Instant::now();
    let budget = match target {
        Target::Attachment(a) if a.name.ends_with(".exe") => Duration::from_secs(600),
        _ => Duration::from_secs(30),
    };
    let mut check = || {
        current()?;
        if start.elapsed() >= budget {
            Err(Failure::Timeout)
        } else {
            Ok(())
        }
    };
    check()?;
    let session = open_session()?;
    let mut path = target.path();
    for hops in 0..=3 {
        check()?;
        let host = if hops == 0 { API } else { CDN };
        let connection =
            Handle::new(unsafe { WinHttpConnect(session.0, wide(host).as_ptr(), 443, 0) })?;
        let request = open_request(&connection, &path)?;
        let accept = match target {
            Target::Latest => w!("Accept: application/vnd.github+json\r\n"),
            Target::Attachment(_) => w!("Accept: application/octet-stream\r\n"),
        };
        check()?;
        ok(unsafe { WinHttpSendRequest(request.0, accept, u32::MAX, null(), 0, 0, 0) })?;
        check()?;
        ok(unsafe { WinHttpReceiveResponse(request.0, null_mut()) })?;
        let status = request
            .header(WINHTTP_QUERY_STATUS_CODE, null())?
            .and_then(|s| s.parse().ok())
            .ok_or(Failure::Network)?;
        if matches!(status, 403 | 429) {
            // The server's refusal survives cancellation or page replacement.
            let retry = request
                .header(WINHTTP_QUERY_RETRY_AFTER, null())
                .unwrap_or_default();
            let reset = request
                .header(WINHTTP_QUERY_CUSTOM, w!("X-RateLimit-Reset"))
                .unwrap_or_default();
            let now = SystemTime::now()
                .duration_since(UNIX_EPOCH)
                .unwrap_or_default()
                .as_secs();
            return Err(Failure::RateLimited(backoff(
                retry.as_deref(),
                reset.as_deref(),
                now,
            )));
        }
        check()?;
        let location = if status == 302 {
            request
                .header(WINHTTP_QUERY_LOCATION, null())?
                .ok_or(Failure::Network)?
        } else {
            String::new()
        };
        if let Some(next) = response_path(target, status, hops, &location)? {
            path = next;
            continue;
        }
        let declared = request
            .header(WINHTTP_QUERY_CONTENT_LENGTH, null())?
            .map(|s| s.parse().map_err(|_| Failure::Package))
            .transpose()?;
        let mut count = 0;
        return copy_body(
            target,
            declared,
            |buf| {
                check()?;
                let mut n = 0;
                ok(unsafe {
                    WinHttpReadData(request.0, buf.as_mut_ptr().cast(), buf.len() as u32, &mut n)
                })?;
                check()?;
                count += n as u64;
                if n > 0 && count <= target.limit() {
                    received(count)?;
                }
                Ok(n as usize)
            },
            out,
        );
    }
    Err(Failure::Network)
}

#[cfg(test)]
mod tests {
    use super::super::tests::{metadata, parse};
    use super::*;

    #[test]
    fn winhttp_accepts_the_anonymous_options_before_any_io() {
        // WinHttpConnect creates a handle. Only WinHttpSendRequest would
        // open a connection, and the offline test never calls it.
        let session = open_session().unwrap();
        let connection =
            Handle::new(unsafe { WinHttpConnect(session.0, w!("127.0.0.1"), 443, 0) }).unwrap();
        let _request = open_request(&connection, &Target::Latest.path()).unwrap();
    }

    #[test]
    fn requests_use_known_ids_and_only_the_exact_attachment_redirects() {
        let release = parse(&metadata().0).unwrap();
        let attachment = Target::Attachment(release.signature());
        assert_eq!(
            Target::Latest.path(),
            "/repos/yyZe0122/StarsCode/releases/latest"
        );
        assert_eq!(
            attachment.path(),
            "/repos/yyZe0122/StarsCode/releases/assets/20"
        );
        let path = "/github-production-release-asset/123/id-1?sig=%2F%3D&other=1";
        let valid = format!("https://{CDN}{path}");
        assert_eq!(redirect(&format!("https://{CDN}:443{path}")), Ok(path));
        assert_eq!(
            response_path(attachment, 302, 2, &valid),
            Ok(Some(path.to_owned()))
        );
        assert!(response_path(attachment, 302, 3, &valid).is_err());
        assert!(response_path(Target::Latest, 302, 0, &valid).is_err());
        for status in [201, 204, 206, 301, 303, 307, 308, 401, 404, 410, 500] {
            assert!(response_path(attachment, status, 0, &valid).is_err());
        }
        for url in [
            format!("http://{CDN}{path}"),
            format!("https://evil@{CDN}{path}"),
            format!("https://{CDN}@other.invalid{path}"),
            format!("https://{CDN}.invalid{path}"),
            format!("https://{CDN}:4433{path}"),
            format!("https://{CDN}:444{path}"),
            format!("https://{CDN}/other/1"),
            format!("https://{CDN}{PREFIX}../escape"),
            format!("https://{CDN}{PREFIX}1/%2e%2e/escape"),
            format!("{valid}#fragment"),
            format!("{valid}\r\nAuth: fake"),
            format!("https://{CDN}\\other{path}"),
        ] {
            assert!(redirect(&url).is_err(), "{url:?}");
        }
        assert_eq!(backoff(None, None, 0), Duration::from_secs(3600));
        assert_eq!(
            backoff(Some("7200"), Some("10000"), 1000),
            Duration::from_secs(9000)
        );
    }

    #[test]
    fn read_budget_covers_chunked_truncation_excess_and_cancellation() {
        use std::io::Read;
        let release = parse(&metadata().0).unwrap();
        let target = Target::Attachment(release.signature());
        let run = |target, declared, size| {
            let bytes = vec![1; size];
            let mut reader = bytes.as_slice();
            let mut result = Vec::new();
            copy_body(
                target,
                declared,
                |buf| Ok(reader.read(buf).unwrap()),
                &mut result,
            )
            .map(|()| result.len())
        };
        assert_eq!(run(target, None, 384), Ok(384));
        for (declared, size) in [(None, 383), (None, 385), (Some(384), 0), (Some(383), 384)] {
            assert_eq!(run(target, declared, size), Err(Failure::Package));
        }
        assert!(run(Target::Latest, Some(200), 180).is_err());
        assert!(run(Target::Latest, None, METADATA_LIMIT + 1).is_err());
        assert_eq!(
            run(Target::Latest, None, METADATA_LIMIT),
            Ok(METADATA_LIMIT)
        );
        assert_eq!(
            copy_body(target, None, |_| Err(Failure::Cancelled), &mut Vec::new()),
            Err(Failure::Cancelled)
        );
    }
}
