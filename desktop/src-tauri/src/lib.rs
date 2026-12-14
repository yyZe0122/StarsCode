//! Typed desktop client for StarsCode Core IPC 1.7.
#![cfg_attr(not(windows), allow(dead_code))]

#[cfg(windows)]
mod bridge;
#[cfg(windows)]
mod client;
#[cfg(windows)]
mod endpoint;
#[cfg(all(test, windows))]
mod tests;
mod wire;

#[cfg(windows)]
pub use bridge::{Bridge, ConnectionState, LogsFrame, SubscriptionFrame, WorkflowFrame};
pub use wire::types::*;
