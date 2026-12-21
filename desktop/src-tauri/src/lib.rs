//! Typed desktop client for StarsCode Core IPC 2.0.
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
pub use bridge::{
    Bridge, ConnectionState, LogsFrame, SubscriptionFrame, WorkflowFrame, WriteFailure,
};
pub use wire::types::*;
