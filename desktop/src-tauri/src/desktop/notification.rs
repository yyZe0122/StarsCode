use serde::Deserialize;
use tauri::ipc::InvokeBody;
use windows::Win32::Foundation::{HWND, WPARAM};
use windows::Win32::UI::Shell::{
    NIF_ICON, NIF_INFO, NIF_SHOWTIP, NIF_TIP, NIIF_INFO, NIM_ADD, NIM_DELETE, NIM_MODIFY,
    NIM_SETVERSION, NOTIFY_ICON_MESSAGE, NOTIFYICON_VERSION_4, NOTIFYICONDATAW, Shell_NotifyIconW,
};
use windows::Win32::UI::WindowsAndMessaging::{
    HICON, ICON_SMALL2, IDI_APPLICATION, LoadIconW, SendMessageW, WM_GETICON,
};

const FAILED: &str = "notification_failed";
const BRAND: &str = "StarsCode";

pub(super) fn message(body: &InvokeBody) -> Result<Option<&'static str>, &'static str> {
    #[derive(Deserialize)]
    #[serde(deny_unknown_fields)]
    struct Args<'a> {
        kind: &'a str,
        language: &'a str,
    }
    let InvokeBody::Json(object @ serde_json::Value::Object(_)) = body else {
        return Err("invalid_argument");
    };
    let args = Args::deserialize(object).map_err(|_| "invalid_argument")?;
    match (args.kind, args.language) {
        ("clear", "zh" | "en") => Ok(None),
        ("finished", "zh") => Ok(Some("任务已结束。")),
        ("finished", "en") => Ok(Some("A task has finished.")),
        ("attention", "zh") => Ok(Some("有任务需要处理。")),
        ("attention", "en") => Ok(Some("A task needs your attention.")),
        _ => Err("invalid_argument"),
    }
}

// The page owns a single shell registration. Store only its window identity,
// never an owned HICON or a pointer to notification text.
#[derive(Default)]
pub(super) struct Icon(Option<isize>);

fn data(owner: HWND) -> NOTIFYICONDATAW {
    NOTIFYICONDATAW {
        cbSize: size_of::<NOTIFYICONDATAW>() as u32,
        hWnd: owner,
        uID: 1,
        ..Default::default()
    }
}

fn shell(command: NOTIFY_ICON_MESSAGE, data: &NOTIFYICONDATAW) -> bool {
    unsafe { Shell_NotifyIconW(command, data).as_bool() }
}

fn wide<const N: usize>(text: &str) -> [u16; N] {
    let mut buffer = [0; N];
    for (slot, unit) in buffer[..N - 1].iter_mut().zip(text.encode_utf16()) {
        *slot = unit;
    }
    buffer
}

impl Icon {
    pub(super) fn clear(&mut self) -> Result<(), &'static str> {
        self.delete(shell)
    }

    fn delete(
        &mut self,
        mut send: impl FnMut(NOTIFY_ICON_MESSAGE, &NOTIFYICONDATAW) -> bool,
    ) -> Result<(), &'static str> {
        if let Some(owner) = self.0 {
            if !send(NIM_DELETE, &data(HWND(owner as _))) {
                // A failed explicit clear can still be retried by Page::drop.
                return Err(FAILED);
            }
            self.0 = None;
        }
        Ok(())
    }

    pub(super) fn show(&mut self, owner: HWND, message: &'static str) -> Result<(), &'static str> {
        self.post(
            owner,
            message,
            || {
                // Both the window's icon and the fallback system icon are borrowed.
                let icon = unsafe {
                    SendMessageW(owner, WM_GETICON, Some(WPARAM(ICON_SMALL2 as usize)), None)
                };
                if icon.0 != 0 {
                    return Ok(HICON(icon.0 as _));
                }
                unsafe { LoadIconW(None, IDI_APPLICATION) }.map_err(|_| FAILED)
            },
            shell,
        )
    }

    fn post(
        &mut self,
        owner: HWND,
        message: &'static str,
        icon: impl FnOnce() -> Result<HICON, &'static str>,
        mut send: impl FnMut(NOTIFY_ICON_MESSAGE, &NOTIFYICONDATAW) -> bool,
    ) -> Result<(), &'static str> {
        let mut item = data(owner);
        if self.0.is_none() {
            item.uFlags = NIF_ICON | NIF_TIP | NIF_SHOWTIP;
            item.hIcon = icon()?;
            item.szTip = wide(BRAND);
            if !send(NIM_ADD, &item) {
                return Err(FAILED);
            }
            self.0 = Some(owner.0 as isize);
            item.Anonymous.uVersion = NOTIFYICON_VERSION_4;
            if !send(NIM_SETVERSION, &item) {
                let _ = self.delete(send);
                return Err(FAILED);
            }
        }
        item.uFlags = NIF_INFO;
        item.dwInfoFlags = NIIF_INFO;
        item.szInfoTitle = wide(BRAND);
        item.szInfo = wide(message);
        if !send(NIM_MODIFY, &item) {
            let _ = self.delete(send);
            // Explorer may already have forgotten this registration.
            self.0 = None;
            return Err(FAILED);
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn accepts_only_two_string_fields_and_fixed_labels() {
        for (kind, language, text) in [
            ("finished", "zh", Some("任务已结束。")),
            ("finished", "en", Some("A task has finished.")),
            ("attention", "zh", Some("有任务需要处理。")),
            ("attention", "en", Some("A task needs your attention.")),
            ("clear", "zh", None),
            ("clear", "en", None),
        ] {
            let body = InvokeBody::Json(json!({"kind": kind, "language": language}));
            assert_eq!(message(&body), Ok(text));
        }
        for body in [
            json!({"kind": "finished", "language": "en", "text": "extra"}),
            json!({"kind": "clear", "language": "en", "id": 1}),
            json!({"kind": "finished", "language": "zh-CN"}),
            json!({"kind": "other", "language": "zh"}),
            json!({"kind": "clear"}),
            json!({"kind": {"finished": null}, "language": "en"}),
            json!(["attention", "en"]),
        ] {
            assert!(message(&InvokeBody::Json(body)).is_err());
        }
        assert!(message(&InvokeBody::Raw(vec![])).is_err());
    }

    #[test]
    fn registers_once_sets_version_and_releases_once() {
        let mut icon = Icon::default();
        let mut calls = Vec::new();
        let mut send = |command, item: &NOTIFYICONDATAW| {
            calls.push(command);
            assert_eq!(item.uID, 1);
            if command == NIM_SETVERSION {
                assert_eq!(unsafe { item.Anonymous.uVersion }, NOTIFYICON_VERSION_4);
            } else if command == NIM_MODIFY {
                assert_eq!(item.uFlags, NIF_INFO);
                assert_eq!(item.szInfoTitle, wide(BRAND));
                assert_eq!(item.szInfo, wide("任务已结束。"));
            }
            true
        };
        icon.post(
            HWND::default(),
            "任务已结束。",
            || Ok(HICON::default()),
            &mut send,
        )
        .unwrap();
        icon.post(HWND::default(), "任务已结束。", || panic!(), &mut send)
            .unwrap();
        icon.delete(&mut send).unwrap();
        icon.delete(&mut send).unwrap();
        assert_eq!(
            calls,
            [NIM_ADD, NIM_SETVERSION, NIM_MODIFY, NIM_MODIFY, NIM_DELETE]
        );
    }

    #[test]
    fn reports_shell_failures_and_discards_broken_registration() {
        for failed in [NIM_ADD, NIM_SETVERSION, NIM_MODIFY, NIM_DELETE] {
            let mut icon = Icon::default();
            let mut deleted = false;
            let mut send = |command, _: &NOTIFYICONDATAW| {
                deleted |= command == NIM_DELETE;
                command != failed
            };
            let result = icon
                .post(
                    HWND::default(),
                    "任务已结束。",
                    || Ok(HICON::default()),
                    &mut send,
                )
                .and_then(|()| icon.delete(&mut send));
            assert_eq!(result, Err(FAILED));
            assert_eq!(deleted, failed != NIM_ADD);
            if failed == NIM_DELETE {
                assert!(icon.0.is_some());
                icon.delete(|command, _| command == NIM_DELETE).unwrap();
            }
            assert!(icon.0.is_none());
        }
    }
}
