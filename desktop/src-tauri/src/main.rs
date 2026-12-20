#![cfg_attr(all(windows, not(debug_assertions)), windows_subsystem = "windows")]

#[cfg(windows)]
mod desktop;
#[cfg(windows)]
mod editor;
#[cfg(windows)]
mod webview_menu;

#[cfg(windows)]
fn main() -> Result<(), Box<dyn std::error::Error>> {
    use desktop::update::handoff::{Startup, early};

    match early() {
        Startup::Exit(code) => std::process::exit(code),
        Startup::Desktop(restart) => desktop::run(restart),
    }
}

#[cfg(not(windows))]
fn main() -> Result<(), &'static str> {
    Err("StarsCode desktop requires Windows")
}
