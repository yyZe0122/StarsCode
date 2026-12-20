//! One native worker and one release schedule for the whole process.
//! The WebView receives display-only data and single-use capabilities.
use std::fmt::Write as _;
use std::io::{Read, Write};
use std::path::Path;
use std::sync::{Arc, Condvar, Mutex, OnceLock};
use std::thread::{self, JoinHandle};
use std::time::{Duration, Instant};

use serde::{Deserialize, Serialize};
use starscode_desktop_bridge::{Bridge, ConnectionState, Mode};
use tauri::ipc::{Channel, InvokeBody, JavaScriptChannelId, Request};
use tauri::{Manager, State, Webview};
use time::OffsetDateTime;
use tokio::sync::watch;

use super::Desktop;
use http::Target;
use identity::{Identity, Launch};
use install::Installation;
use package::Installer;
use release::{Modulus, Release, version};
use store::{Preferences, Store, UpdateMode};

pub(crate) mod handoff;
mod http;
pub(crate) mod identity;
pub(crate) mod install;
mod package;
mod release;
mod store;
#[cfg(test)]
mod tests;

const HOUR: Duration = Duration::from_secs(3600);
const READY_TIMEOUT: Duration = Duration::from_secs(30);

pub(crate) type Result<T> = std::result::Result<T, Failure>;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Failure {
    Network,
    RateLimited(Duration),
    Signature,
    Package,
    Changed,
    InvalidInstallation,
    Installation,
    Busy,
    Storage,
    Environment,
    Peer,
    Timeout,
    CheckTimeout,
    DownloadTimeout,
    SetupTimeout,
    CoreTimeout,
    Cancelled,
}

impl Failure {
    fn timeout(self, phase: Self) -> Self {
        if self == Self::Timeout { phase } else { self }
    }

    fn code(self) -> &'static str {
        match self {
            Self::Network => "network",
            Self::RateLimited(_) => "rate_limited",
            Self::Signature => "signature",
            Self::Package => "package",
            Self::Changed => "changed",
            Self::Installation | Self::InvalidInstallation => "installation",
            Self::Busy => "busy",
            Self::Storage => "storage",
            Self::Environment => "environment",
            Self::Peer => "changed",
            Self::Timeout => "ready_timeout",
            Self::CheckTimeout => "check_timeout",
            Self::DownloadTimeout => "download_timeout",
            Self::SetupTimeout => "setup_timeout",
            Self::CoreTimeout => "core_timeout",
            Self::Cancelled => "cancelled",
        }
    }
}

fn hex(data: &[u8]) -> String {
    let mut value = String::with_capacity(data.len() * 2);
    for byte in data {
        write!(&mut value, "{byte:02x}").unwrap();
    }
    value
}

pub(crate) fn random() -> Result<String> {
    let mut bytes = [0u8; 16];
    getrandom::fill(&mut bytes).map_err(|_| Failure::Installation)?;
    Ok(hex(&bytes))
}

#[derive(Clone, Copy, Deserialize)]
#[serde(rename_all = "lowercase")]
enum Language {
    Zh,
    En,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields, tag = "action", rename_all = "snake_case")]
enum Command {
    Version {},
    Watch {
        events: JavaScriptChannelId,
        language: Language,
    },
    SetMode {
        lease: String,
        mode: UpdateMode,
    },
    Check {
        lease: String,
    },
    Download {
        ticket: String,
    },
    Prepare {
        ticket: String,
    },
    Commit {
        ticket: String,
    },
    Cancel {
        ticket: String,
    },
}

#[derive(Serialize)]
#[serde(tag = "kind", rename_all = "snake_case")]
enum Event {
    State {
        lease: Option<String>,
        mode: Option<UpdateMode>,
        #[serde(with = "store::utc")]
        checked_at: Option<OffsetDateTime>,
        #[serde(with = "store::utc")]
        retry_at: Option<OffsetDateTime>,
        unavailable: Option<&'static str>,
    },
    Checking {
        ticket: String,
    },
    Hidden,
    Found {
        ticket: String,
        current: String,
        latest: String,
        summary: String,
    },
    Downloading {
        ticket: String,
        received: u64,
        total: u64,
    },
    Available {
        ticket: String,
        current: String,
        latest: String,
        summary: String,
    },
    Progress {
        phase: Phase,
    },
    Ready {
        ticket: String,
    },
    Failed {
        code: &'static str,
    },
}

impl Event {
    fn unavailable(reason: &'static str) -> Self {
        Self::State {
            lease: None,
            mode: None,
            checked_at: None,
            retry_at: None,
            unavailable: Some(reason),
        }
    }
}

#[derive(Serialize)]
#[serde(rename_all = "snake_case")]
enum Phase {
    Verifying,
    Starting,
    Waiting,
}

type Reply = std::result::Result<(), &'static str>;

fn command(body: &InvokeBody) -> std::result::Result<Command, &'static str> {
    let InvokeBody::Json(object @ serde_json::Value::Object(_)) = body else {
        return Err("invalid_argument");
    };
    Command::deserialize(object).map_err(|_| "invalid_argument")
}

fn persistent(connection: &watch::Receiver<ConnectionState>) -> bool {
    matches!(&*connection.borrow(), ConnectionState::Connected { negotiated } if negotiated.mode == Mode::Persistent)
        && matches!(connection.has_changed(), Ok(false))
}

#[tauri::command]
pub(super) fn desktop_update(
    desktop: State<'_, Desktop>,
    webview: Webview,
    request: Request<'_>,
) -> std::result::Result<Option<String>, &'static str> {
    let command = command(request.body())?;
    if matches!(command, Command::Version {}) {
        return Ok(webview
            .app_handle()
            .config()
            .version
            .clone()
            .filter(|v| !v.is_empty()));
    }
    // main_only, bundled_page and the page lock tie the subscription to this
    // local document. Page replacement revokes it before closing the bridge.
    let page = desktop.page.lock().unwrap();
    let bridge = page
        .as_ref()
        .and_then(|page| page.bridge.as_ref())
        .ok_or("not_connected")?;
    let Command::Watch { events, language } = command else {
        return desktop.updates.submit(bridge, command).map(|()| None);
    };
    let connection = bridge.connection_state();
    if !persistent(&connection) {
        return Err("not_connected");
    }
    let events = events.channel_on(webview.clone());
    let app = webview.app_handle().clone();
    // Tauri's merged configuration carries the tagged build's TAURI_CONFIG
    // version. package_info() would fall back to the Cargo crate version.
    let current = app.config().version.clone().unwrap_or_default();
    let key = option_env!("STARSCODE_UPDATE_PUBLIC_KEY").and_then(release::modulus);
    let key = key.filter(|_| {
        !cfg!(debug_assertions) && cfg!(target_arch = "x86_64") && version(&current).is_some()
    });
    desktop
        .updates
        .watch(Subscription {
            exit: Box::new(move || app.exit(0)),
            bridge: bridge.clone(),
            connection,
            events,
            language,
            current,
            key,
        })
        .map(|()| None)
}

struct Subscription {
    exit: Box<dyn Fn() + Send + Sync>,
    bridge: Arc<Bridge>,
    connection: watch::Receiver<ConnectionState>,
    events: Channel<Event>,
    language: Language,
    current: String,
    key: Option<Modulus>,
}

#[derive(Default, Debug, PartialEq, Eq)]
enum Stage {
    #[default]
    Idle,
    Unavailable,
    Refresh,
    Reoffer,
    Check,
    Checking {
        ticket: String,
        automatic: bool,
    },
    Found(String),
    Downloading {
        ticket: String,
        automatic: bool,
    },
    Offered(String),
    Preparing(String),
    Ready {
        prepare: String,
        ticket: String,
    },
    Committing(String),
    Cancelled,
    Committed,
}

impl Stage {
    fn idle(&self) -> bool {
        matches!(self, Self::Idle | Self::Found(_) | Self::Offered(_))
    }

    fn allowed(&self, mode: UpdateMode) -> bool {
        match self {
            Self::Checking {
                automatic: true, ..
            } => mode != UpdateMode::Manual,
            Self::Downloading {
                automatic: true, ..
            } => mode == UpdateMode::AutoDownload,
            _ => true,
        }
    }

    fn submit(&mut self, command: Command) -> Reply {
        *self = match (&*self, command) {
            (Self::Found(id), Command::Download { ticket }) if *id == ticket => Self::Downloading {
                ticket,
                automatic: false,
            },
            (
                Self::Checking { ticket: id, .. } | Self::Downloading { ticket: id, .. },
                Command::Cancel { ticket },
            ) if *id == ticket => Self::Cancelled,
            (Self::Offered(id), Command::Prepare { ticket }) if *id == ticket => {
                Self::Preparing(ticket)
            }
            (Self::Ready { ticket: id, .. }, Command::Commit { ticket }) if *id == ticket => {
                Self::Committing(ticket)
            }
            (Self::Preparing(id) | Self::Committing(id), Command::Cancel { ticket })
                if *id == ticket =>
            {
                Self::Cancelled
            }
            // Cancellation can race delivery of the new ready ticket.
            (
                Self::Ready {
                    prepare,
                    ticket: id,
                },
                Command::Cancel { ticket },
            ) if *id == ticket || *prepare == ticket => Self::Cancelled,
            _ => return Err("stale_ticket"),
        };
        Ok(())
    }

    fn ready(&mut self, ticket: String) -> Result<()> {
        let Self::Preparing(prepare) = self else {
            return Err(Failure::Cancelled);
        };
        *self = Self::Ready {
            prepare: prepare.clone(),
            ticket,
        };
        Ok(())
    }
}

struct Grant {
    lease: String,
    store: Store,
    prefs: Preferences,
}

impl Grant {
    fn event(&self) -> Event {
        Event::State {
            lease: Some(self.lease.clone()),
            mode: Some(self.prefs.mode),
            checked_at: self.prefs.checked_at,
            retry_at: self.prefs.retry_at,
            unavailable: None,
        }
    }
}

#[derive(Default)]
struct StateMachine {
    page: Option<Arc<Subscription>>,
    grant: Option<Grant>,
    pending_mode: Option<UpdateMode>,
    stage: Stage,
    worker: Option<JoinHandle<()>>,
    closed: bool,
}

#[derive(Default)]
pub(super) struct Updates {
    launch: Option<Launch>,
    expected: Option<Identity>,
    profile: OnceLock<String>,
    state: Mutex<StateMachine>,
    wake: Condvar,
}

impl Updates {
    pub(super) fn new(expected: Option<Identity>) -> Self {
        let launch = if let Some(identity) = &expected {
            Some(identity.launch.clone())
        } else if std::env::args_os().len() == 1 {
            Launch::capture().ok()
        } else {
            None
        };
        Self {
            launch,
            expected,
            ..Self::default()
        }
    }

    pub(super) fn restart_endpoint(&self) -> Option<&str> {
        self.expected.as_ref().map(|id| id.endpoint.as_str())
    }

    pub(super) fn profile_bound(&self) -> bool {
        self.profile.get().is_some()
    }

    pub(super) fn bind_profile(
        &self,
        webview: &tauri::webview::PlatformWebview,
        default: Option<&Path>,
    ) -> bool {
        let Some(launch) = &self.launch else {
            return false;
        };
        let Some(profile) = default.and_then(|dir| launch.bind(webview, dir).ok()) else {
            return false;
        };
        if self
            .expected
            .as_ref()
            .is_some_and(|id| id.profile != profile || id.verify(true).is_err())
        {
            return false;
        }
        self.profile.set(profile).is_ok()
    }

    fn watch(self: &Arc<Self>, page: Subscription) -> Reply {
        let mut state = self.state.lock().unwrap();
        if state.closed || !persistent(&page.connection) {
            return Err("not_connected");
        }
        if state
            .page
            .as_ref()
            .is_some_and(|old| persistent(&old.connection))
        {
            return Err("busy");
        }
        if page.key.is_none() {
            page.events
                .send(Event::unavailable("build"))
                .map_err(|_| "not_connected")?;
            state.page = Some(Arc::new(page));
            state.stage = Stage::Unavailable;
            return Ok(());
        }
        if state.worker.is_none() {
            let updates = self.clone();
            state.worker = Some(
                thread::Builder::new()
                    .name("desktop-update".into())
                    .spawn(move || updates.run())
                    .map_err(|_| "busy")?,
            );
        }
        state.page = Some(Arc::new(page));
        state.grant = None;
        state.pending_mode = None;
        state.stage = Stage::Refresh;
        self.wake.notify_one();
        Ok(())
    }

    fn submit(&self, bridge: &Arc<Bridge>, command: Command) -> Reply {
        let mut state = self.state.lock().unwrap();
        let page = state.page.as_ref().ok_or("stale_ticket")?;
        if !Arc::ptr_eq(bridge, &page.bridge) || !persistent(&page.connection) {
            return Err("stale_ticket");
        }
        match command {
            Command::SetMode { ref lease, .. } | Command::Check { ref lease } => {
                let grant = state
                    .grant
                    .as_ref()
                    .filter(|g| g.lease == *lease)
                    .ok_or("stale_ticket")?;
                if state.pending_mode.is_some() {
                    return Err("busy");
                }
                if let Command::SetMode { mode, .. } = command {
                    if !state.stage.idle()
                        && !matches!(
                            state.stage,
                            Stage::Checking { .. } | Stage::Downloading { .. }
                        )
                    {
                        return Err("busy");
                    }
                    state.pending_mode = Some(mode);
                } else {
                    if grant.prefs.limited() {
                        return Err("rate_limited");
                    }
                    if !state.stage.idle() {
                        return Err("busy");
                    }
                    state.stage = Stage::Check;
                }
            }
            _ => {
                if matches!(command, Command::Prepare { .. } | Command::Download { .. }) {
                    if state.pending_mode.is_some() {
                        return Err("busy");
                    }
                    if state.grant.as_ref().is_some_and(|g| g.prefs.limited()) {
                        return Err("rate_limited");
                    }
                }
                state.stage.submit(command)?;
            }
        }
        self.wake.notify_one();
        Ok(())
    }

    pub(super) fn revoke(&self) {
        let mut state = self.state.lock().unwrap();
        state.page = None;
        state.grant = None;
        state.pending_mode = None;
        state.stage = Stage::Idle;
        self.wake.notify_one();
    }

    pub(super) fn shutdown(&self) {
        let worker = {
            let mut state = self.state.lock().unwrap();
            state.closed = true;
            state.page = None;
            self.wake.notify_one();
            state.worker.take()
        };
        if let Some(worker) = worker {
            let _ = worker.join();
        }
    }

    fn run(&self) {
        let mut schedule = Schedule::default();
        let mut cached: Option<Offer> = None;
        let mut state = self.state.lock().unwrap();
        while !state.closed {
            let Some(page) = state.page.clone() else {
                state = self.wake.wait(state).unwrap();
                continue;
            };
            let ctx = Context {
                updates: self,
                page: &page,
            };
            if !persistent(&page.connection) {
                state.page = None;
                state.grant = None;
                continue;
            }
            if state.stage == Stage::Unavailable {
                state = self.wake.wait(state).unwrap();
                continue;
            }
            if state.stage == Stage::Refresh {
                drop(state);
                if let Err(error) = ctx.subscribe(&schedule, cached.is_some()) {
                    ctx.unavailable(error);
                }
                state = self.state.lock().unwrap();
                continue;
            }

            let grant = state.grant.as_ref().unwrap();
            let store = grant.store.clone();
            let now = Instant::now();
            let work = if state.pending_mode.is_some() {
                Work::Sync
            } else if state.stage.idle() {
                let automatic = grant.prefs.mode != UpdateMode::Manual && !grant.prefs.limited();
                if automatic && schedule.due(now) {
                    state.stage = Stage::Check;
                    Work::Check(true)
                } else {
                    // On Windows a timed wait can exclude sleep. Re-read the
                    // shared policy and wall-clock deadline after resume.
                    let wait = if automatic {
                        schedule.remaining(now).min(Duration::from_secs(30))
                    } else {
                        Duration::from_secs(30)
                    };
                    let (next, wake) = self.wake.wait_timeout(state, wait).unwrap();
                    state = next;
                    if !wake.timed_out() || !ctx.owns(&state) || !state.stage.idle() {
                        continue;
                    }
                    Work::Sync
                }
            } else {
                match state.stage {
                    Stage::Check => Work::Check(false),
                    Stage::Downloading { .. } => Work::Download,
                    Stage::Preparing(_) => Work::Prepare,
                    Stage::Reoffer => Work::Reoffer,
                    Stage::Cancelled => Work::Cancelled,
                    Stage::Committed => break,
                    _ => unreachable!(),
                }
            };
            drop(state);
            let result = match work {
                Work::Sync => ctx.sync(&store),
                Work::Check(automatic) => {
                    schedule.defer(now, HOUR);
                    ctx.discover(&store, &mut cached, automatic)
                }
                Work::Download => cached
                    .as_ref()
                    .ok_or(Failure::Changed)
                    .and_then(|offer| ctx.download(&store, offer, false)),
                Work::Prepare => cached
                    .as_ref()
                    .ok_or(Failure::Changed)
                    .and_then(|offer| ctx.prepare(&store, offer)),
                Work::Reoffer => cached
                    .as_ref()
                    .ok_or(Failure::Changed)
                    .and_then(|offer| ctx.reoffer(&store, offer)),
                Work::Cancelled => Err(Failure::Cancelled),
            };
            if let Err(mut error) = result {
                // A refusal applies to the profile even if navigation invalidated
                // the recipient while WinHTTP was waiting for response headers.
                if let Failure::RateLimited(delay) = error {
                    schedule.defer(Instant::now(), delay);
                    let retry = OffsetDateTime::now_utc()
                        .saturating_add(time::Duration::try_from(delay).unwrap());
                    match store
                        .edit(|p| p.retry_at = Some(p.retry_at.map_or(retry, |at| at.max(retry))))
                    {
                        Ok(prefs) => {
                            let _ = ctx.set_preferences(prefs);
                        }
                        Err(e) => error = e,
                    }
                    cached = None;
                } else if matches!(
                    error,
                    Failure::Changed | Failure::Package | Failure::Signature
                ) {
                    if let Err(e) = store.discard(cached.as_ref()) {
                        error = e;
                    }
                    cached = None;
                }
                let reoffer = cached.is_some()
                    && !matches!(work, Work::Reoffer | Work::Sync)
                    && (!matches!(work, Work::Check(_))
                        || matches!(error, Failure::Cancelled | Failure::Busy));
                ctx.failed(error, reoffer);
            }
            state = self.state.lock().unwrap();
        }
    }
}

#[derive(Clone, Copy)]
enum Work {
    Sync,
    Check(bool),
    Download,
    Prepare,
    Cancelled,
    Reoffer,
}

#[derive(Default)]
struct Schedule {
    next: Option<Instant>,
}

impl Schedule {
    fn due(&self, now: Instant) -> bool {
        self.next.is_none_or(|deadline| now >= deadline)
    }

    fn remaining(&self, now: Instant) -> Duration {
        self.next.map_or(Duration::ZERO, |deadline| {
            deadline.saturating_duration_since(now)
        })
    }

    fn defer(&mut self, now: Instant, delay: Duration) {
        self.next = Some(now + delay);
    }
}

struct Offer {
    install: Installation,
    release: Release,
}

fn clear_expired(prefs: &mut Preferences) {
    if !prefs.limited() {
        prefs.retry_at = None;
    }
}

fn allowed_request(prefs: &Preferences) -> Result<()> {
    if let Some(at) = prefs.retry_at
        && let Ok(delay) = Duration::try_from(at - OffsetDateTime::now_utc())
    {
        return Err(Failure::RateLimited(delay));
    }
    Ok(())
}

// The only reads shared by discovery and an explicit prepare are the
// published metadata and its detached signature.
fn signed_release(
    current: release::Version,
    highest: Option<release::Version>,
    expected: Option<&Release>,
    key: &Modulus,
    mut get: impl FnMut(Target<'_>) -> Result<Vec<u8>>,
) -> Result<Option<Release>> {
    let bytes = get(Target::Latest)?;
    let Some(release) = Release::parse(&bytes, current, highest)? else {
        return Ok(None);
    };
    if expected.is_some_and(|known| known != &release) {
        return Err(Failure::Changed);
    }
    let signature = get(Target::Attachment(release.signature())).map_err(|error| match error {
        Failure::Package => Failure::Signature,
        other => other,
    })?;
    release.verify(key, &signature)?;
    Ok(Some(release))
}

struct Context<'a> {
    updates: &'a Updates,
    page: &'a Arc<Subscription>,
}

impl Context<'_> {
    fn owns(&self, state: &StateMachine) -> bool {
        state
            .page
            .as_ref()
            .is_some_and(|page| Arc::ptr_eq(page, self.page))
    }

    fn check(&self, state: &StateMachine) -> Result<()> {
        if !self.owns(state)
            || state.stage == Stage::Cancelled
            || !persistent(&self.page.connection)
            || state
                .pending_mode
                .is_some_and(|mode| !state.stage.allowed(mode))
            || state
                .grant
                .as_ref()
                .is_some_and(|g| !state.stage.allowed(g.prefs.mode))
        {
            return Err(Failure::Cancelled);
        }
        Ok(())
    }

    fn send(&self, state: &mut StateMachine, event: Event) -> Result<()> {
        if self.page.events.send(event).is_err() {
            state.page = None;
            state.grant = None;
            return Err(Failure::Cancelled);
        }
        Ok(())
    }

    fn identity(&self) -> Result<Identity> {
        let launch = self.updates.launch.clone().ok_or(Failure::Environment)?;
        let profile = self
            .updates
            .profile
            .get()
            .cloned()
            .ok_or(Failure::Environment)?;
        Identity::new(launch, profile, &self.page.bridge)
    }

    fn installed(&self) -> Result<Installation> {
        self.current()?;
        self.identity()?;
        let install = Installation::current(&self.page.current).map_err(|error| match error {
            Failure::Busy => error,
            _ => Failure::InvalidInstallation,
        })?;
        self.current()?;
        handoff::paired(&self.page.bridge, &install).map_err(|_| Failure::Peer)?;
        Ok(install)
    }

    fn subscribe(&self, schedule: &Schedule, cached: bool) -> Result<()> {
        self.installed()?.highest()?;
        let scope = self.identity()?.scope();
        self.current()?;
        let (store, mut prefs) = Store::open(&scope)?;
        if prefs.retry_at.is_some() && !prefs.limited() {
            prefs = store.edit(clear_expired)?;
        }
        let mut state = self.updates.state.lock().unwrap();
        self.check(&state)?;
        let reoffer = cached
            && !prefs.limited()
            && (prefs.mode == UpdateMode::Manual || !schedule.due(Instant::now()));
        let grant = Grant {
            lease: random()?,
            store,
            prefs,
        };
        let event = grant.event();
        state.grant = Some(grant);
        state.stage = if reoffer { Stage::Reoffer } else { Stage::Idle };
        self.send(&mut state, event)
    }

    fn unavailable(&self, error: Failure) {
        let reason = match error {
            Failure::Environment => "environment",
            Failure::Peer => "peer",
            Failure::Storage => "storage",
            _ => "installation",
        };
        let mut state = self.updates.state.lock().unwrap();
        if self.owns(&state) && persistent(&self.page.connection) {
            let _ = self.send(&mut state, Event::unavailable(reason));
            state.stage = Stage::Unavailable;
            state.grant = None;
            state.pending_mode = None;
        }
    }

    fn failed(&self, error: Failure, reoffer: bool) {
        let mut state = self.updates.state.lock().unwrap();
        if !self.owns(&state) || !persistent(&self.page.connection) {
            return;
        }
        let fatal = matches!(
            error,
            Failure::Storage | Failure::Environment | Failure::Peer | Failure::InvalidInstallation
        );
        let code = if !fatal && state.stage == Stage::Cancelled {
            Failure::Cancelled.code()
        } else {
            error.code()
        };
        let _ = self.send(&mut state, Event::Failed { code });
        state.stage = if reoffer && !fatal {
            Stage::Reoffer
        } else {
            Stage::Idle
        };
        if fatal {
            drop(state);
            self.unavailable(error);
        }
    }

    fn set_preferences(&self, prefs: Preferences) -> Result<()> {
        let mut state = self.updates.state.lock().unwrap();
        if !self.owns(&state) || !persistent(&self.page.connection) {
            return Err(Failure::Cancelled);
        }
        if prefs.limited() && matches!(state.stage, Stage::Offered(_) | Stage::Found(_)) {
            state.stage = Stage::Idle;
            self.send(&mut state, Event::Hidden)?;
        }
        let grant = state.grant.as_mut().unwrap();
        let changed = (
            grant.prefs.mode,
            grant.prefs.checked_at,
            grant.prefs.retry_at,
        ) != (prefs.mode, prefs.checked_at, prefs.retry_at);
        grant.prefs = prefs;
        if changed {
            let event = grant.event();
            self.send(&mut state, event)?;
        }
        Ok(())
    }

    fn sync(&self, store: &Store) -> Result<()> {
        let pending = {
            let state = self.updates.state.lock().unwrap();
            if !self.owns(&state) || !persistent(&self.page.connection) {
                return Err(Failure::Cancelled);
            }
            state.pending_mode
        };
        let prefs = store.edit(|prefs| {
            if let Some(mode) = pending {
                prefs.mode = mode;
            }
            clear_expired(prefs);
        })?;
        if pending.is_some() {
            let mut state = self.updates.state.lock().unwrap();
            if !self.owns(&state) {
                return Err(Failure::Cancelled);
            }
            state.pending_mode = None;
        }
        self.set_preferences(prefs)
    }

    fn current(&self) -> Result<()> {
        let state = self.updates.state.lock().unwrap();
        self.check(&state)?;
        if state.pending_mode.is_some() {
            let store = state.grant.as_ref().unwrap().store.clone();
            drop(state);
            self.sync(&store)?;
            self.check(&self.updates.state.lock().unwrap())?;
        }
        Ok(())
    }

    fn progress(&self, phase: Phase) -> Result<()> {
        let mut state = self.updates.state.lock().unwrap();
        self.check(&state)?;
        self.send(&mut state, Event::Progress { phase })
    }

    fn fetch(&self, target: Target<'_>) -> Result<Vec<u8>> {
        let mut result = Vec::new();
        self.transfer(target, &mut result, |_| Ok(()))
            .map_err(|e| e.timeout(Failure::CheckTimeout))?;
        Ok(result)
    }

    fn transfer(
        &self,
        target: Target<'_>,
        out: &mut dyn Write,
        received: impl FnMut(u64) -> Result<()>,
    ) -> Result<()> {
        let store = {
            let state = self.updates.state.lock().unwrap();
            self.check(&state)?;
            state.grant.as_ref().unwrap().store.clone()
        };
        self.online(&store)?;
        let mut synced = Instant::now();
        http::fetch(
            target,
            out,
            || {
                // Local cancellation is immediate at each WinHTTP boundary.
                // Also observe a second window's policy during long transfers.
                self.current()?;
                if synced.elapsed() >= Duration::from_secs(1) {
                    self.online(&store)?;
                    synced = Instant::now();
                }
                Ok(())
            },
            received,
        )
    }

    fn latest(
        &self,
        install: &Installation,
        expected: Option<&Release>,
    ) -> Result<Option<Release>> {
        self.current()?;
        let Some(release) = signed_release(
            version(&install.current).unwrap(),
            install.highest()?,
            expected,
            self.page.key.as_ref().unwrap(),
            |target| self.fetch(target),
        )?
        else {
            return Ok(None);
        };
        self.current()?;
        install.authorize(&release, expected.is_none())?;
        Ok(Some(release))
    }

    fn validate(&self, offer: &Offer) -> Result<()> {
        if self.installed()? != offer.install {
            return Err(Failure::Changed);
        }
        offer.install.authorize(&offer.release, false)?;
        self.current()
    }

    fn online(&self, store: &Store) -> Result<UpdateMode> {
        self.sync(store)?;
        let state = self.updates.state.lock().unwrap();
        self.check(&state)?;
        let prefs = &state.grant.as_ref().unwrap().prefs;
        allowed_request(prefs)?;
        Ok(prefs.mode)
    }

    fn discover(&self, store: &Store, cached: &mut Option<Offer>, automatic: bool) -> Result<()> {
        let mode = self.online(store)?;
        let ticket = random()?;
        {
            let mut state = self.updates.state.lock().unwrap();
            self.check(&state)?;
            if automatic && mode == UpdateMode::Manual {
                state.stage = Stage::Idle;
                return Ok(());
            }
            state.stage = Stage::Checking {
                ticket: ticket.clone(),
                automatic,
            };
            self.send(&mut state, Event::Checking { ticket })?;
        }
        let install = self.installed()?;
        let latest = self.latest(&install, None)?;
        self.current()?;
        if let (Some(old), Some(new)) = (&*cached, &latest)
            && old.release.latest() == new.latest()
            && old.release != *new
        {
            return Err(Failure::Changed);
        }
        *cached = latest.map(|release| Offer { install, release });
        let verified = if let Some(offer) = cached.as_ref() {
            store.cached(offer)?.is_some()
        } else {
            store.discard(None)?;
            false
        };
        self.current()?;
        self.set_preferences(store.edit(|p| p.checked_at = Some(OffsetDateTime::now_utc()))?)?;
        let Some(offer) = cached.as_ref() else {
            let mut state = self.updates.state.lock().unwrap();
            self.check(&state)?;
            state.stage = Stage::Idle;
            return self.send(&mut state, Event::Hidden);
        };
        if verified {
            return self.offer(offer, true);
        }
        // A manual check can only start a download if it was requested and
        // remains permitted in auto-download mode.
        self.current()?;
        if mode == UpdateMode::AutoDownload {
            let mut state = self.updates.state.lock().unwrap();
            self.check(&state)?;
            if state.grant.as_ref().unwrap().prefs.mode == UpdateMode::AutoDownload {
                let Stage::Checking { ticket, .. } = &state.stage else {
                    return Err(Failure::Cancelled);
                };
                state.stage = Stage::Downloading {
                    ticket: ticket.clone(),
                    automatic: true,
                };
                drop(state);
                return self.download(store, offer, true);
            }
        }
        self.offer(offer, false)
    }

    fn offer(&self, offer: &Offer, verified: bool) -> Result<()> {
        self.validate(offer)?;
        let ticket = random()?;
        let current = offer.install.current.clone();
        let latest = offer.release.latest().to_owned();
        let summary = offer.release.summary(self.page.language);
        let mut state = self.updates.state.lock().unwrap();
        self.check(&state)?;
        allowed_request(&state.grant.as_ref().unwrap().prefs)?;
        let event = if verified {
            state.stage = Stage::Offered(ticket.clone());
            Event::Available {
                ticket,
                current,
                latest,
                summary,
            }
        } else {
            state.stage = Stage::Found(ticket.clone());
            Event::Found {
                ticket,
                current,
                latest,
                summary,
            }
        };
        self.send(&mut state, event)
    }

    fn reoffer(&self, store: &Store, offer: &Offer) -> Result<()> {
        self.online(store)?;
        let verified = store.cached(offer)?.is_some();
        self.offer(offer, verified)
    }

    fn downloading(&self, received: u64, total: u64) -> Result<()> {
        let mut state = self.updates.state.lock().unwrap();
        self.check(&state)?;
        let Stage::Downloading { ticket, .. } = &state.stage else {
            return Err(Failure::Cancelled);
        };
        let event = Event::Downloading {
            ticket: ticket.clone(),
            received,
            total,
        };
        self.send(&mut state, event)
    }

    fn recheck(&self, offer: &Offer) -> Result<()> {
        self.validate(offer)?;
        self.latest(&offer.install, Some(&offer.release))?
            .ok_or(Failure::Changed)?;
        Ok(())
    }

    fn manifest(&self, release: &Release) -> Result<()> {
        release.check_manifest(&self.fetch(Target::Attachment(release.checksums()))?)
    }

    fn download(&self, store: &Store, offer: &Offer, automatic: bool) -> Result<()> {
        self.online(store)?;
        let release = &offer.release;
        let total = release.installer().size;
        self.downloading(0, total)?;
        if !automatic {
            self.recheck(offer)?;
        }
        self.manifest(release)?;
        let mut last = Instant::now();
        let installer = Installer::download(release, |out| {
            self.transfer(Target::Attachment(release.installer()), out, |received| {
                if received == total || last.elapsed() >= Duration::from_millis(150) {
                    self.downloading(received, total)?;
                    last = Instant::now();
                }
                Ok(())
            })
            .map_err(|e| e.timeout(Failure::DownloadTimeout))
        })?;
        self.validate(offer)?;
        {
            let state = self.updates.state.lock().unwrap();
            self.check(&state)?;
            store.publish(offer, installer, |prefs| {
                if !state.stage.allowed(prefs.mode) {
                    return Err(Failure::Cancelled);
                }
                allowed_request(prefs)
            })?;
        }
        self.offer(offer, true)
    }

    fn prepare(&self, store: &Store, offer: &Offer) -> Result<()> {
        self.progress(Phase::Verifying)?;
        self.online(store)?;
        self.recheck(offer)?;
        self.manifest(&offer.release)?;
        self.current()?;
        let mut file = store.cached(offer)?.ok_or(Failure::Changed)?;
        // The cache is never an executable launch target. Re-verify a fresh,
        // privately staged copy and retain its no-write/no-delete handle.
        let installer = Installer::download(&offer.release, |out| {
            let mut buf = vec![0; 64 << 10];
            loop {
                self.current()?;
                let n = file.read(&mut buf).map_err(|_| Failure::Package)?;
                if n == 0 {
                    break;
                }
                out.write_all(&buf[..n])
                    .map_err(|_| Failure::Installation)?;
            }
            Ok(())
        })?;
        drop(file);
        self.online(store)?;
        self.validate(offer)?;
        self.progress(Phase::Starting)?;
        let ready = handoff::start(self, &installer, offer)?;
        ready.require_ready()?;
        self.commit_when_ready(READY_TIMEOUT, || {
            offer.install.authorize(&offer.release, false)?;
            self.progress(Phase::Waiting)?;
            ready.commit(self, offer)
        })
    }

    fn commit_when_ready(
        &self,
        timeout: Duration,
        commit: impl FnOnce() -> Result<()>,
    ) -> Result<()> {
        let ticket = random()?;
        let mut state = self.updates.state.lock().unwrap();
        self.check(&state)?;
        state.stage.ready(ticket.clone())?;
        self.page
            .events
            .send(Event::Ready { ticket })
            .map_err(|_| Failure::Cancelled)?;
        let deadline = Instant::now() + timeout;
        loop {
            self.check(&state)?;
            let wait = deadline.saturating_duration_since(Instant::now());
            if wait.is_zero() {
                return Err(Failure::Timeout);
            }
            if matches!(state.stage, Stage::Committing(_)) {
                drop(state);
                self.current()?;
                return commit();
            }
            state = self
                .updates
                .wake
                .wait_timeout(state, wait.min(Duration::from_millis(200)))
                .unwrap()
                .0;
        }
    }
}
