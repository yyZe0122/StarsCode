//! One native worker and one release schedule for the whole process.
//! The WebView receives display-only data and single-use capabilities.
use std::fmt::Write as _;
use std::sync::{Arc, Condvar, Mutex};
use std::thread::{self, JoinHandle};
use std::time::{Duration, Instant};

use serde::{Deserialize, Serialize};
use starscode_desktop_bridge::{Bridge, ConnectionState, Mode};
use tauri::ipc::{Channel, InvokeBody, JavaScriptChannelId, Request};
use tauri::{Manager, State, Webview};
use tokio::sync::watch;

use super::Desktop;
use http::Target;
use install::Installation;
use package::Installer;
use release::{Modulus, Release, version};

pub(crate) mod handoff;
mod http;
pub(crate) mod install;
mod package;
mod release;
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
    Installation,
    Busy,
    Timeout,
    Cancelled,
}

impl Failure {
    fn code(self) -> &'static str {
        match self {
            Self::Network => "network",
            Self::RateLimited(_) => "rate_limited",
            Self::Signature => "signature",
            Self::Package => "package",
            Self::Changed => "changed",
            Self::Installation => "installation",
            Self::Busy => "busy",
            Self::Timeout => "timeout",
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
    Watch {
        events: JavaScriptChannelId,
        language: Language,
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
    Hidden,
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

#[derive(Serialize)]
#[serde(rename_all = "snake_case")]
enum Phase {
    Verifying,
    Downloading,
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
) -> Reply {
    let command = command(request.body())?;
    // main_only, bundled_page and the page lock tie the subscription to this
    // local document. Page replacement revokes it before closing the bridge.
    let page = desktop.page.lock().unwrap();
    let bridge = page
        .as_ref()
        .and_then(|page| page.bridge.as_ref())
        .ok_or("not_connected")?;
    let Command::Watch { events, language } = command else {
        return desktop.updates.submit(bridge, command);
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
    let Some(key) = key.filter(|_| !cfg!(debug_assertions) && version(&current).is_some()) else {
        return events.send(Event::Hidden).map_err(|_| "not_connected");
    };
    desktop.updates.watch(Subscription {
        exit: Box::new(move || app.exit(0)),
        bridge: bridge.clone(),
        connection,
        events,
        language,
        current,
        key,
    })
}

struct Subscription {
    exit: Box<dyn Fn() + Send + Sync>,
    bridge: Arc<Bridge>,
    connection: watch::Receiver<ConnectionState>,
    events: Channel<Event>,
    language: Language,
    current: String,
    key: Modulus,
}

#[derive(Default, Debug, PartialEq, Eq)]
enum Stage {
    #[default]
    Idle,
    Ineligible,
    Refresh,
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
    fn submit(&mut self, command: Command) -> Reply {
        *self = match (&*self, command) {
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

#[derive(Default)]
struct StateMachine {
    page: Option<Arc<Subscription>>,
    stage: Stage,
    worker: Option<JoinHandle<()>>,
    closed: bool,
}

#[derive(Default)]
pub(super) struct Updates {
    state: Mutex<StateMachine>,
    wake: Condvar,
}

impl Updates {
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
        state.stage.submit(command)?;
        self.wake.notify_one();
        Ok(())
    }

    pub(super) fn revoke(&self) {
        let mut state = self.state.lock().unwrap();
        state.page = None;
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
            if !persistent(&page.connection) {
                state.page = None;
                state.stage = Stage::Idle;
                continue;
            }
            let now = Instant::now();
            let prepare = matches!(state.stage, Stage::Preparing(_) | Stage::Cancelled);
            if !prepare && state.stage != Stage::Refresh && !schedule.due(now) {
                // Re-evaluate the monotonic clock after resume. Windows timed
                // waits can exclude sleep, so don't sleep the full hour.
                let wait = schedule.remaining(now).min(Duration::from_secs(30));
                state = self.wake.wait_timeout(state, wait).unwrap().0;
                continue;
            }
            if !prepare {
                state.stage = Stage::Idle;
            }
            drop(state);
            let ctx = Context {
                updates: self,
                page: &page,
            };
            let result = if prepare {
                cached
                    .as_ref()
                    .ok_or(Failure::Changed)
                    .and_then(|offer| ctx.prepare(offer))
                    .map(|()| (Stage::Committed, None))
            } else {
                ctx.discover(&mut schedule, &mut cached)
            };
            state = self.state.lock().unwrap();
            if let Err(Failure::RateLimited(delay)) = result {
                schedule.defer(Instant::now(), delay);
            }
            // A rejection and its backoff apply to the process even if
            // navigation invalidated the original recipient during I/O.
            if matches!(
                result,
                Err(Failure::Changed
                    | Failure::Signature
                    | Failure::Package
                    | Failure::RateLimited(_))
            ) {
                cached = None;
            }
            if !ctx.owns(&state) || !persistent(&page.connection) {
                continue;
            }
            let (stage, event) = match result {
                Ok(value) => value,
                Err(error) => {
                    let error = if state.stage == Stage::Cancelled {
                        Failure::Cancelled
                    } else {
                        error
                    };
                    (Stage::Idle, Some(Event::Failed { code: error.code() }))
                }
            };
            state.stage = stage;
            if state.stage == Stage::Committed {
                break;
            }
            if event.is_some_and(|event| page.events.send(event).is_err())
                || state.stage == Stage::Ineligible
            {
                state.page = None;
            } else if prepare && cached.is_some() {
                // A cancellation (e.g. a draft appeared while downloading)
                // consumes both tickets. Reoffer the verified release with a
                // fresh ticket without retrying the install or the hourly GET.
                state.stage = Stage::Refresh;
            }
        }
    }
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
        {
            return Err(Failure::Cancelled);
        }
        Ok(())
    }

    fn current(&self) -> Result<()> {
        self.check(&self.updates.state.lock().unwrap())
    }

    fn progress(&self, phase: Phase) -> Result<()> {
        let state = self.updates.state.lock().unwrap();
        self.check(&state)?;
        self.page
            .events
            .send(Event::Progress { phase })
            .map_err(|_| Failure::Cancelled)
    }

    fn fetch(&self, target: Target<'_>) -> Result<Vec<u8>> {
        let mut result = Vec::new();
        http::fetch(target, &mut result, || self.current())?;
        Ok(result)
    }

    fn installed(&self) -> Result<Installation> {
        self.current()?;
        let install = Installation::current(&self.page.current)?;
        self.current()?;
        handoff::paired(&self.page.bridge, &install)?;
        Ok(install)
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
            &self.page.key,
            |target| self.fetch(target),
        )?
        else {
            return Ok(None);
        };
        self.current()?;
        install.authorize(&release, expected.is_none())?;
        Ok(Some(release))
    }

    fn discover(
        &self,
        schedule: &mut Schedule,
        cached: &mut Option<Offer>,
    ) -> Result<(Stage, Option<Event>)> {
        let hidden = (Stage::Idle, Some(Event::Hidden));
        let Ok(install) = self.installed() else {
            return Ok((Stage::Ineligible, Some(Event::Hidden)));
        };
        let now = Instant::now();
        if schedule.due(now) {
            schedule.defer(now, HOUR);
            *cached = None;
            if let Some(release) = self.latest(&install, None)? {
                *cached = Some(Offer { install, release });
            }
        } else if let Some(offer) = cached.as_ref() {
            if offer.install != install {
                return Err(Failure::Changed);
            }
            install.authorize(&offer.release, false)?;
        }
        let Some(offer) = cached else {
            return Ok(hidden);
        };
        let ticket = random()?;
        let event = Event::Available {
            ticket: ticket.clone(),
            current: offer.install.current.clone(),
            latest: offer.release.latest().to_owned(),
            summary: offer.release.summary(self.page.language),
        };
        Ok((Stage::Offered(ticket), Some(event)))
    }

    fn prepare(&self, offer: &Offer) -> Result<()> {
        self.progress(Phase::Verifying)?;
        if self.installed()? != offer.install {
            return Err(Failure::Changed);
        }
        let release = self
            .latest(&offer.install, Some(&offer.release))?
            .ok_or(Failure::Changed)?;
        release.check_manifest(&self.fetch(Target::Attachment(release.checksums()))?)?;
        self.progress(Phase::Downloading)?;
        let installer = Installer::download(&release, |out| {
            http::fetch(Target::Attachment(release.installer()), out, || {
                self.current()
            })
        })?;
        if self.installed()? != offer.install {
            return Err(Failure::Changed);
        }
        offer.install.authorize(&release, false)?;
        self.progress(Phase::Starting)?;
        let ready = handoff::start(self, &installer, offer)?;
        self.commit_when_ready(READY_TIMEOUT, || {
            offer.install.authorize(&release, false)?;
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
                state.stage = Stage::Idle;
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
