use webview2_com::{
    AcceleratorKeyPressedEventHandler, ContextMenuRequestedEventHandler,
    Microsoft::Web::WebView2::Win32::*, take_pwstr,
};
use windows::{
    Win32::UI::Input::KeyboardAndMouse::*,
    core::{BOOL, Interface, PWSTR, Result},
};

fn allowed(name: &str, editable: bool, selected: bool) -> bool {
    match name {
        "copy" => editable || selected,
        "undo" | "redo" | "cut" | "paste" | "delete" | "selectAll" => editable,
        _ => false,
    }
}

fn filter(args: &ICoreWebView2ContextMenuRequestedEventArgs) -> Result<()> {
    // Keep the original commands (including disabled ones) and let WebView2
    // enforce password, clipboard, selection and undo semantics.
    unsafe {
        args.SetHandled(true)?;
        let target = args.ContextMenuTarget()?;
        let (mut editable, mut selected) = (BOOL::default(), BOOL::default());
        target.IsEditable(&mut editable)?;
        target.HasSelection(&mut selected)?;
        if !editable.as_bool() && !selected.as_bool() {
            return Ok(());
        }
        let items = args.MenuItems()?;
        let mut count = 0;
        items.Count(&mut count)?;
        for index in (0..count).rev() {
            let item = items.GetValueAtIndex(index)?;
            let mut kind = COREWEBVIEW2_CONTEXT_MENU_ITEM_KIND::default();
            item.Kind(&mut kind)?;
            if kind == COREWEBVIEW2_CONTEXT_MENU_ITEM_KIND_COMMAND {
                let mut name = PWSTR::null();
                item.Name(&mut name)?;
                if allowed(&take_pwstr(name), editable.as_bool(), selected.as_bool()) {
                    continue;
                }
            }
            items.RemoveValueAtIndex(index)?;
        }
        items.Count(&mut count)?;
        if count != 0 {
            args.SetHandled(false)?;
        }
    }
    Ok(())
}

fn browser_key(key: VIRTUAL_KEY, ctrl: bool, alt: bool, shift: bool) -> bool {
    matches!(
        key,
        VK_F5
            | VK_F12
            | VK_BROWSER_BACK
            | VK_BROWSER_FORWARD
            | VK_BROWSER_REFRESH
            | VK_BROWSER_HOME
    ) || alt && !ctrl && matches!(key, VK_LEFT | VK_RIGHT | VK_HOME)
        || ctrl
            && !alt
            && (matches!(key, VK_R | VK_P | VK_O | VK_U | VK_S | VK_K)
                || shift && matches!(key, VK_I | VK_J | VK_C))
}

pub fn install(controller: ICoreWebView2Controller) -> Result<()> {
    // Register on the main WebView's UI thread. The WebView owns both
    // handlers for its lifetime. Never expose an unfiltered fallback menu.
    unsafe {
        let webview = controller.CoreWebView2()?;
        let settings = webview.Settings()?;
        settings.SetAreDefaultContextMenusEnabled(false)?;
        controller.add_AcceleratorKeyPressed(
            &AcceleratorKeyPressedEventHandler::create(Box::new(|_, args| {
                let Some(args) = args else { return Ok(()) };
                let mut key = 0;
                args.VirtualKey(&mut key)?;
                let key = VIRTUAL_KEY(key as u16);
                let down = |vk: VIRTUAL_KEY| GetKeyState(vk.0.into()) < 0;
                if browser_key(key, down(VK_CONTROL), down(VK_MENU), down(VK_SHIFT)) {
                    // Disable only the browser command. Ctrl+S and Ctrl+K must
                    // still reach the app, including on older WebView2 runtimes.
                    if let Ok(event) = args.cast::<ICoreWebView2AcceleratorKeyPressedEventArgs2>() {
                        event.SetIsBrowserAcceleratorKeyEnabled(false)?;
                    } else if !matches!(key, VK_S | VK_K) {
                        args.SetHandled(true)?;
                    }
                }
                Ok(())
            })),
            &mut 0,
        )?;
        webview
            .cast::<ICoreWebView2_11>()?
            .add_ContextMenuRequested(
                &ContextMenuRequestedEventHandler::create(Box::new(|_, args| {
                    if let Some(args) = args {
                        if filter(&args).is_err() {
                            args.SetHandled(true)?;
                        }
                    }
                    Ok(())
                })),
                &mut 0,
            )?;
        settings.SetAreDefaultContextMenusEnabled(true)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_original_edit_commands_and_selected_text_copy() {
        for name in [
            "undo",
            "redo",
            "cut",
            "copy",
            "paste",
            "delete",
            "selectAll",
        ] {
            assert!(allowed(name, true, false));
            assert!(!allowed(name, false, false));
            assert_eq!(allowed(name, false, true), name == "copy");
        }
        for name in [
            "复制",
            "copyLink",
            "pasteAndMatchStyle",
            "saveAs",
            "print",
            "reload",
            "back",
            "inspectElement",
            "",
        ] {
            assert!(!allowed(name, true, true));
        }
    }

    #[test]
    fn browser_keys_leave_editing_find_zoom_and_window_shortcuts_alone() {
        for key in [VK_R, VK_P, VK_S, VK_O] {
            assert!(browser_key(key, true, false, false));
            assert!(browser_key(key, true, false, true));
        }
        for key in [VK_F5, VK_F12, VK_BROWSER_BACK] {
            assert!(browser_key(key, false, false, false));
        }
        for key in [VK_LEFT, VK_RIGHT] {
            assert!(browser_key(key, false, true, false));
            assert!(!browser_key(key, true, false, true));
        }
        for key in [
            VK_X,
            VK_C,
            VK_V,
            VK_A,
            VK_Z,
            VK_Y,
            VK_F,
            VK_OEM_PLUS,
            VK_OEM_MINUS,
            VK_0,
        ] {
            assert!(!browser_key(key, true, false, false));
        }
        assert!(!browser_key(VK_F4, false, true, false));
        assert!(!browser_key(VK_C, true, true, false));
    }
}
