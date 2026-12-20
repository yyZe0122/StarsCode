import assert from "node:assert/strict";
import { test } from "node:test";
import { markup, source, starsDOM } from "./test-bundle.mjs";

const extras = [
  'export { createAbout } from "./about";',
  'export { rememberOperation } from "./operation-receipts";',
  'export { isFrozen, openEdit, editConnection } from "./edit-queue";',
  'export { cancel_run, checkpointCall, writesInProgress } from "./bridge";',
  'export { createDraftStore } from "./draft-store";',
  'export { previewUpdates } from "./provider-updates";',
  'export { openRewind } from "./rewind";',
  'export { openWorktreePicker, confirmWorktreeCleanup } from "./workspace-picker";',
].join("\n");
const current = "2.9.0", latest = "2.10.0";
const offered = "a".repeat(32), ready = "b".repeat(32), fresh = "c".repeat(32);
const lease = "e".repeat(32);
const preferences = { kind: "state", lease, mode: "auto_download", checked_at: null, retry_at: null, unavailable: null };
const ack = { major: 2, minor: 0, mode: "persistent", instance_id: "1".repeat(32), capabilities: ["core"] };
const connected = () => ({ status: "connected", negotiated: ack });
const turn = { params: { tree_id: "2".repeat(32), run_id: "3".repeat(32) }, ack, current: () => true };
const tick = () => new Promise(resolve => setImmediate(resolve));

async function setup(ctx, language = "en", connection = connected(), initial = preferences) {
  const { get } = starsDOM();
  const dialog = get("desktop-update");
  document.body.append(get("open-settings"), get("open-update"), dialog, get("settings-panel"), get("activity-panel"), get("activity-trigger"));
  get("activity-panel").append(get("update-problem"));
  dialog.append(...["close-update", "update-status", "download-update", "install-update", "cancel-update", "update-summary"].map(get));
  document.body.append(get("update-reminder"));
  get("update-reminder").hidden = true;
  get("update-reminder").append(...["update-reminder-text", "review-update", "later-update"].map(get));
  const data = new Map();
  const storage = {
    get length() { return data.size; }, key: i => [...data.keys()][i],
    getItem: key => data.get(key) ?? null, removeItem: key => data.delete(key), setItem: (key, value) => data.set(key, value),
  };
  const prior = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
  Object.defineProperty(globalThis, "localStorage", { value: storage, configurable: true });
  ctx.after(() => {
    if (prior) Object.defineProperty(globalThis, "localStorage", prior);
    else delete globalThis.localStorage;
    delete globalThis.window;
    delete globalThis.document;
  });
  const calls = [], commands = [], handlers = {};
  globalThis.window = Object.assign(new EventTarget(), {
    __STARSCODE_SYSTEM_LANGUAGE__: language, setTimeout() { return 1; }, clearTimeout() {},
    __TAURI_INTERNALS__: { transformCallback: () => 1, async invoke(method, args) {
      const request = args.__TAURI_TO_IPC_KEY__?.() ?? args;
      calls.push({ method, request });
      if (method === "desktop_update") {
        commands.push(request);
        assert.deepEqual(args.__TAURI_TO_IPC_KEY__(), {}, "a WebView fallback cannot replay an update command");
      }
      return handlers[method]?.(request) ?? null;
    } },
  });
  const ui = await source("desktop-update", extras);
  const session = { connection, connect: ctx.mock.fn(), generation: 1, workspace: "project-one", allows: () => true };
  const local = { generation: 0, blockers: [] };
  const inspect = ctx.mock.fn(() => local);
  const workbench = {
    idle: ctx.mock.fn(() => true), locate: ctx.mock.fn(() => true),
    toWorkbench: ctx.mock.fn(run => { get("settings-panel").close(); run(); }),
  };
  const syncConnection = ui.createDesktopUpdate(session, inspect, workbench);
  const events = () => commands.findLast(c => c.action === "watch").events.onmessage;
  const emit = event => events()(event);
  function sync() {
    const count = commands.length;
    syncConnection();
    if (initial && commands.length > count) emit(initial);
  }
  const offer = (ticket = offered, summary = "") => emit({ kind: "available", ticket, current, latest, summary });
  const install = (detail = 1) => get("install-update").onclick({ detail, isTrusted: true });
  const receipts = () => get("activity-panel").querySelectorAll(".operation-receipt");
  function start() { offer(); get("open-update").click(); install(); }
  sync();
  return { get, dialog, data, storage, calls, commands, handlers, session, local, inspect, sync, ui, events, emit, offer, install, start, receipts, workbench };
}

test("only persistent handshakes watch, once per connection including reconnects to the same instance", async ctx => {
  const { get, commands, session, sync, emit, events, offer } = await setup(ctx, "zh", { status: "disconnected", error: null });
  session.connection = { status: "connected", negotiated: { ...ack, mode: "ephemeral" } };
  sync();
  assert.deepEqual(commands, []);
  session.connection = connected();
  sync();
  session.generation = 3;
  sync();
  assert.deepEqual(commands, [{ action: "watch", language: "zh", events: commands[0].events }]);
  const old = events();
  emit({ kind: "hidden" });
  assert.ok(get("open-update").hidden && get("update-problem").hidden);
  offer();
  assert.match(get("open-update").title, /新版/);
  session.connection = connected();
  sync();
  old({ kind: "available", ticket: offered, current, latest, summary: "old" });
  assert.ok(get("open-update").hidden);
  assert.equal(commands.length, 2);
  emit({ kind: "failed", code: "signature" });
  assert.match(get("update-problem").textContent, /签名/);
  assert.ok(get("open-update").hidden);
  offer(fresh);
  assert.ok(get("update-problem").hidden);
  emit({ kind: "hidden" });
  assert.ok(get("update-problem").hidden);
});

test("details are plain text, focus and repeated Enter do not prepare, only a trusted confirmation does", async ctx => {
  const { get, dialog, offer, commands, install, emit } = await setup(ctx);
  assert.equal(commands[0].language, "en");
  assert.ok(markup.get("open-settings").index < markup.get("open-update").index);
  assert.equal(markup.get("open-update").attrs["aria-controls"], "desktop-update");
  assert.equal(markup.get("update-title").attrs.autofocus, "");
  const summary = '<img src="bad" onerror=alert(1)>\n[Link](https://example.invalid/)';
  offer(offered, summary);
  get("open-update").focus();
  assert.ok(!dialog.open);
  get("open-update").click();
  assert.ok(dialog.modal);
  assert.equal(get("update-summary").textContent, summary);
  assert.equal(get("update-summary").childElementCount, 0);
  assert.equal(get("update-versions").textContent, "Current 2.9.0 → New 2.10.0");
  for (const fields of [{ key: "Enter", repeat: true }, { key: "Enter", isComposing: true }, { key: "k", ctrlKey: true }]) {
    const event = Object.assign(new Event("keydown", { cancelable: true }), fields);
    window.dispatchEvent(event);
    assert.equal(event.defaultPrevented, true);
  }
  get("install-update").click();
  install(2);
  assert.equal(commands.length, 1);
  install(0);
  install();
  emit({ kind: "progress", phase: "starting" });
  assert.match(get("update-status").textContent, /Preparing to install/);
  assert.deepEqual(commands.slice(1), [{ action: "prepare", ticket: offered }]);
  get("cancel-update").click();
  emit({ kind: "ready", ticket: ready });
  assert.deepEqual(commands.slice(2), [{ action: "cancel", ticket: offered }]);
});

test("Ready rechecks all owners, freezes both write paths synchronously and commits the new ticket exactly once", async ctx => {
  const { ui, start, emit, commands, calls, get, dialog, inspect, session, sync } = await setup(ctx);
  start();
  get("close-update").click();
  assert.ok(!dialog.open);
  emit({ kind: "ready", ticket: ready });
  emit({ kind: "ready", ticket: ready });
  assert.equal(inspect.mock.callCount(), 2);
  assert.deepEqual(commands.slice(1), [{ action: "prepare", ticket: offered }, { action: "commit", ticket: ready }]);
  assert.ok(dialog.open && ui.isFrozen() && document.body.inert);
  assert.ok(get("close-update").hidden && !get("cancel-update").hidden);
  emit({ kind: "progress", phase: "waiting" });
  assert.match(get("update-status").textContent, /60.*90/);
  await assert.rejects(ui.cancel_run(turn), { code: "write_not_submitted" });
  await assert.rejects(ui.checkpointCall("rewind_apply", turn), { code: "write_not_submitted" });
  assert.equal(calls.length, 3);
  const esc = new Event("cancel", { cancelable: true });
  dialog.oncancel(esc);
  assert.ok(esc.defaultPrevented && ui.isFrozen());
  get("cancel-update").click();
  assert.deepEqual(commands.slice(3), [{ action: "cancel", ticket: ready }]);
  emit({ kind: "failed", code: "cancelled" });
  assert.ok(!ui.isFrozen() && !document.body.inert);
  assert.match(get("update-status").textContent, /cancelled/);
  session.connection = { status: "disconnected", error: null };
  sync();
  sync();
  await tick();
  assert.equal(session.connect.mock.callCount(), 1);
  session.connection = connected();
  sync();
  assert.equal(commands.at(-1).action, "watch");
  assert.match(get("update-status").textContent, /cancelled/);
});

test("a hidden editor blocks both checks and a new available ticket never retries or erases the reason", async ctx => {
  const { get, ui, emit, offer, install, commands } = await setup(ctx);
  ui.editConnection("persistent");
  const editor = ui.openEdit({ workspace: "other", scope: "project", kind: "settings", id: "agent",
    location: "other · Settings", persistent: true }, "base");
  editor.change({ secret: "secret text" }, undefined);
  offer();
  get("open-update").click();
  install();
  assert.equal(commands.length, 1);
  assert.match(get("update-status").textContent, /other · Settings/);
  assert.doesNotMatch(get("update-status").textContent, /secret text/);
  editor.discard();
  install();
  get("close-update").click();
  editor.change({ choice: 1 }, { choice: 1 });
  emit({ kind: "ready", ticket: ready });
  assert.deepEqual(commands.slice(1), [{ action: "prepare", ticket: offered }, { action: "cancel", ticket: ready }]);
  emit({ kind: "failed", code: "cancelled" });
  offer();
  assert.ok(get("open-update").hidden);
  offer(fresh);
  assert.equal(commands.length, 3);
  assert.match(get("update-problem").textContent, /other · Settings/);
  get("open-update").click();
  assert.match(get("update-status").textContent, /other · Settings/);
  editor.discard();
  install();
  assert.deepEqual(commands.slice(3), [{ action: "prepare", ticket: fresh }]);
});

test("reusing the prepare ticket can only cancel, and native timeouts release the UI with an actionable failure", async ctx => {
  const { start, get, ui, emit, offer, install, commands } = await setup(ctx);
  start();
  emit({ kind: "ready", ticket: offered });
  assert.deepEqual(commands.at(-1), { action: "cancel", ticket: offered });
  emit({ kind: "failed", code: "cancelled" });
  assert.match(get("update-status").textContent, /changed/);
  offer(fresh);
  install();
  emit({ kind: "ready", ticket: ready });
  assert.ok(ui.isFrozen());
  emit({ kind: "failed", code: "core_timeout" });
  assert.ok(!ui.isFrozen() && !document.body.inert);
  assert.match(get("update-status").textContent, /Timed out.*Close other clients/);
  assert.ok(get("update-details").hidden && get("install-update").hidden);
});

test("a changed draft or a changed then discarded edit cancels even when no blockers remain", async ctx => {
  const { get, ui, emit, start, local, commands, offer, install } = await setup(ctx);
  start();
  local.generation++;
  emit({ kind: "ready", ticket: ready });
  assert.equal(commands.at(-1).action, "cancel");
  emit({ kind: "failed", code: "cancelled" });
  offer(fresh);
  install();
  const edit = ui.openEdit({ workspace: "other", scope: "global", kind: "stars", id: "star", location: "Stars", persistent: true }, "base");
  edit.change("draft", "draft");
  edit.discard();
  emit({ kind: "ready", ticket: "d".repeat(32) });
  assert.equal(commands.at(-1).action, "cancel");
  assert.ok(!ui.isFrozen());
  assert.match(get("update-status").textContent, /Edits changed/);
});

test("an in-flight reservation or receipt across projects blocks exit without altering or repeating the business write", async ctx => {
  const { get, ui, emit, offer, install, commands, calls, handlers } = await setup(ctx);
  const reservation = Promise.withResolvers(), receipt = Promise.withResolvers();
  handlers.cancel_run = request => request.prepare ? reservation.promise : receipt.promise;
  const first = ui.cancel_run(turn);
  offer();
  get("open-update").click();
  install();
  assert.equal(commands.length, 1);
  assert.match(get("update-status").textContent, /cancel_run/);
  reservation.resolve(ready);
  await tick();
  assert.deepEqual(ui.writesInProgress(), ["cancel_run"]);
  receipt.resolve(null);
  await first;
  assert.deepEqual(ui.writesInProgress(), []);
  install();
  const second = ui.cancel_run(turn);
  emit({ kind: "ready", ticket: ready });
  assert.deepEqual(commands.at(-1), { action: "cancel", ticket: ready });
  await second;
  assert.equal(calls.filter(c => c.method === "cancel_run").length, 4);
});

const trusted = button => button.onclick({ isTrusted: true, detail: 1 });

for (const [language, version, expected] of [["en", "2.10.0", /Desktop version 2\.10\.0/], ["zh", null, /未标注/]]) {
  test("About reads the configured version only when first opened, even offline · " + language, async ctx => {
    const { get, ui, commands, handlers } = await setup(ctx, language, { status: "disconnected", error: null });
    const page = get("about-page");
    page.append(...["about-version", "about-project-url", "about-license", "about-star", "about-issues", "about-notices"].map(get));
    get("about-notices").append(...["about-apache", "about-runtime", "about-tabler"].map(get));
    handlers.desktop_update = () => version;
    const about = ui.createAbout(page);
    assert.deepEqual(commands, []);
    about();
    about();
    await tick();
    about();
    assert.deepEqual(commands, [{ action: "version" }]);
    assert.match(get("about-version").textContent, expected);
    assert.equal(document.activeElement, get("about-version"));
    assert.ok(get("about-update-mode").disabled && get("about-update-check").disabled);
  });
}

test("About follows persisted policy, handles unavailability and uses only the current subscription lease", async ctx => {
  const { get, commands, session, sync, events, emit, inspect } = await setup(ctx, "en", connected(), null);
  const check = get("about-update-check"), mode = get("about-update-mode");
  assert.ok(mode.disabled && check.disabled);
  for (const [unavailable, hint] of [["build", /build/], ["installation", /installation/], ["peer", /Core/],
    ["environment", /environment/], ["storage", /storage/]]) {
    emit({ ...preferences, mode: null, lease: null, unavailable });
    assert.match(get("about-update-status").textContent, hint);
    assert.equal(mode.value, "");
    assert.ok(mode.disabled && check.disabled);
    trusted(check);
    session.connection = connected();
    sync();
  }
  const old = events();
  emit(preferences);
  assert.equal(mode.value, "auto_download");
  assert.match(get("about-update-checked").textContent, /Never/);
  mode.value = "check_only";
  mode.onchange({ isTrusted: true });
  assert.deepEqual(commands.at(-1), { action: "set_mode", lease, mode: "check_only" });
  assert.ok(mode.disabled && check.disabled);
  emit({ ...preferences, mode: "check_only" });
  assert.equal(mode.disabled, false);
  session.connection = connected();
  sync();
  const newLease = "d".repeat(32);
  emit({ ...preferences, mode: "manual", lease: newLease, checked_at: "2026-01-12T00:00:00Z" });
  old({ ...preferences, mode: "auto_download" });
  assert.equal(mode.value, "manual");
  assert.match(get("about-update-checked").textContent, /2026/);
  trusted(check);
  trusted(check);
  assert.deepEqual(commands.filter(c => c.action === "check"), [{ action: "check", lease: newLease }]);
  emit({ kind: "checking", ticket: fresh });
  emit({ kind: "hidden" });
  assert.match(get("about-update-status").textContent, /up to date/);
  assert.equal(inspect.mock.callCount(), 0);
});

test("the same automatic ticket spans checking, download and cancellation, with downgrade and late frames", async ctx => {
  const { get, commands, emit, offer, inspect, dialog, workbench } = await setup(ctx);
  offer();
  emit({ kind: "checking", ticket: ready });
  assert.ok(get("open-update").hidden && get("install-update").hidden);
  assert.equal(get("about-update-cancel").hidden, false);
  const details = get("about-update-details");
  const bars = [get("about-update-progress"), get("update-download-progress")];
  assert.ok(bars.every(bar => bar.hidden));
  emit({ kind: "downloading", ticket: ready, received: 0, total: 4194304 });
  assert.equal(get("about-update-progress").value, "0");
  assert.equal(get("about-update-status").textContent, "Downloading");
  assert.equal(get("about-update-status").title, details.title);
  assert.equal(details.dataset.visualHint, "");
  assert.match(details.title, /Downloading 0%.*0 \/ 4 MiB/);
  details.focus();
  assert.equal(details.getAttribute("aria-description"), details.title);
  assert.ok(!dialog.open);
  get("settings-panel").showModal();
  get("about-update-details").click();
  assert.equal(workbench.toWorkbench.mock.callCount(), 1);
  assert.ok(dialog.open && !get("settings-panel").open);
  emit({ kind: "downloading", ticket: ready, received: 1048576, total: 4194304 });
  assert.match(get("update-status").textContent, /25%.*1 \/ 4 MiB/);
  assert.equal(get("update-download-progress").max, 4194304);
  for (const bar of bars) {
    assert.equal(bar.hidden, false);
    assert.equal(bar.title, get("update-status").textContent);
    assert.equal(bar.getAttribute("aria-valuetext"), details.title);
  }
  get("close-update").click();
  assert.equal(commands.length, 1);
  const mode = get("about-update-mode");
  mode.value = "manual";
  mode.onchange({ isTrusted: true });
  assert.deepEqual(commands.at(-1), { action: "set_mode", lease, mode: "manual" });
  get("about-update-cancel").click();
  get("about-update-cancel").click();
  assert.deepEqual(commands.slice(2), [{ action: "cancel", ticket: ready }]);
  emit({ kind: "downloading", ticket: ready, received: 4194304, total: 4194304 });
  assert.match(get("about-update-status").textContent, /Cancelling/);
  assert.ok(bars.every(bar => bar.hidden && !bar.title && !bar.hasAttribute("aria-valuetext")));
  assert.ok(!details.title && !details.hasAttribute("aria-description"));
  emit({ kind: "failed", code: "cancelled" });
  emit({ ...preferences, mode: "manual" });
  offer(ready);
  offer(offered);
  emit({ kind: "downloading", ticket: ready, received: 1, total: 2 });
  assert.ok(get("open-update").hidden && get("about-update-progress").hidden);
  offer(fresh);
  assert.match(get("about-update-status").textContent, /cancelled/);
  assert.ok(!get("open-update").hidden && !dialog.open);
  assert.equal(inspect.mock.callCount(), 0);
  assert.equal(commands.length, 3);
});

test("download hints never estimate progress or retain bytes from invalid, superseded or disconnected transfers", async ctx => {
  const { get, emit, session, events, sync, commands } = await setup(ctx);
  const details = get("about-update-details");
  const bar = get("about-update-progress");
  const frame = (received, total, ticket = offered) => ({ kind: "downloading", ticket, received, total });
  const cleared = () => {
    assert.ok(bar.hidden && !bar.title && !bar.hasAttribute("aria-valuetext"));
    assert.ok(!details.title && !details.hasAttribute("aria-description") && !get("about-update-status").title);
    assert.doesNotMatch(get("update-status").textContent, /%|MiB|bytes/);
  };
  emit({ kind: "checking", ticket: offered });
  for (const [received, total] of [[0, 0], [-1, 100], [5, 4], [1, NaN], [0.5, 100]]) {
    emit(frame(1, 3));
    assert.match(details.title, /33\.33%.*1 \/ 3 bytes/);
    emit(frame(received, total));
    assert.match(get("about-update-status").textContent, /Progress unknown/);
    cleared();
  }
  emit(frame(4194303, 4194304));
  assert.match(details.title, />99\.99%.*4,194,303 \/ 4,194,304 bytes/);
  emit({ kind: "checking", ticket: ready });
  emit(frame(4194304, 4194304));
  cleared();
  emit(frame(1, 2, ready));
  assert.match(details.title, /50%/);
  const old = events();
  session.connection = { status: "disconnected", error: null };
  sync();
  old(frame(2, 2, ready));
  cleared();
  assert.equal(commands.length, 1);
});

for (const mode of ["check_only", "manual"]) test("only Download spends a found ticket, only Install spends the verified ticket · " + mode, async ctx => {
  const { get, commands, emit, offer, inspect, install, dialog } = await setup(ctx, "zh", connected(), { ...preferences, mode });
  trusted(get("about-update-check"));
  emit({ kind: "checking", ticket: "f".repeat(32) });
  emit({ kind: "found", ticket: offered, current, latest, summary: "第一条\n第二条\n" + "🌟".repeat(512) + "\n第四条" });
  get("open-update").click();
  assert.ok(get("install-update").hidden && !get("download-update").hidden);
  assert.equal([...get("update-summary").textContent].length, 480);
  assert.doesNotMatch(get("update-summary").textContent, /第四条/);
  install();
  get("download-update").click();
  assert.equal(commands.length, 2);
  trusted(get("download-update"));
  trusted(get("download-update"));
  assert.deepEqual(commands.slice(2), [{ action: "download", ticket: offered }]);
  assert.ok(get("about-update-progress").hidden && get("update-download-progress").hidden);
  emit({ kind: "downloading", ticket: offered, received: 0, total: 100 });
  emit({ kind: "downloading", ticket: offered, received: 100, total: 100 });
  assert.match(get("update-status").textContent, /正在校验/);
  assert.match(get("update-status").textContent, /100%.*100 \/ 100 字节.*正在校验安装包/);
  assert.equal(get("about-update-details").title, get("update-status").textContent);
  assert.equal(get("about-update-status").textContent, "下载完成，正在校验安装包…");
  assert.ok(get("install-update").hidden && get("update-reminder").hidden);
  offer(offered);
  install();
  assert.equal(inspect.mock.callCount(), 0);
  get("close-update").click();
  offer(fresh, "一\n二\n三\n四");
  assert.ok(!dialog.open && !get("open-update").hidden);
  assert.ok(!get("about-update-details").title && get("about-update-progress").hidden);
  assert.match(get("about-update-status").textContent, /已校验，可安装/);
  assert.equal(commands.length, 3);
  get("open-update").click();
  assert.equal(get("update-summary").textContent, "一\n二\n三");
  assert.match(get("update-verification").textContent, /SHA-256/);
  install();
  emit({ kind: "ready", ticket: ready });
  assert.equal(inspect.mock.callCount(), 2);
  assert.deepEqual(commands.slice(3), [{ action: "prepare", ticket: fresh }, { action: "commit", ticket: ready }]);
});

test("rate limits suppress checks until expiry and timeout messages distinguish all five stages", async ctx => {
  const { get, emit, commands, offer, handlers } = await setup(ctx);
  const check = get("about-update-check");
  emit({ ...preferences, retry_at: new Date(Date.now() + 60000).toISOString() });
  offer();
  trusted(check);
  assert.match(get("about-update-status").textContent, /Retry after/);
  assert.ok(check.disabled && get("open-update").hidden);
  assert.equal(commands.length, 1);
  emit({ ...preferences, retry_at: new Date(Date.now() - 1).toISOString() });
  assert.ok(!check.disabled);
  handlers.desktop_update = () => { throw "rate_limited"; };
  trusted(check);
  await tick();
  assert.match(get("about-update-status").textContent, /rate limited/);
  for (const [code, hint] of [["check_timeout", /checksum/], ["download_timeout", /download/],
    ["setup_timeout", /startup/], ["ready_timeout", /window/], ["core_timeout", /Core/]]) {
    emit({ kind: "failed", code });
    assert.match(get("update-problem").textContent, hint);
    assert.match(get("about-update-status").textContent, hint);
    assert.doesNotMatch(get("update-problem").textContent, /_timeout/);
  }
});

test("only an idle foreground window gets one non-modal reminder per verified version without a checkpoint or write", async ctx => {
  const { get, commands, ui, inspect, dialog, workbench, emit, offer, session, sync, storage } = await setup(ctx);
  const banner = get("update-reminder"), timers = new Set();
  window.setTimeout = fn => { timers.add(fn); return fn; };
  window.clearTimeout = fn => { timers.delete(fn); };
  const runTimer = () => {
    assert.equal(timers.size, 1);
    const [fn] = timers;
    timers.delete(fn);
    fn();
  };
  document.visibilityState = "hidden";
  document.hasFocus = () => true;
  ui.editConnection("persistent");
  const scan = ctx.mock.method(storage, "key");
  const write = ctx.mock.method(storage, "setItem");
  const remove = ctx.mock.method(storage, "removeItem");
  storage.setItem("unrelated", "value");
  emit({ kind: "found", ticket: offered, current, latest, summary: "" });
  assert.equal(timers.size, 0);
  offer(fresh);
  assert.equal(timers.size, 0);
  document.visibilityState = "visible";
  document.dispatchEvent(new Event("visibilitychange"));
  const input = document.createElement("textarea");
  input.focus();
  runTimer();
  get("open-settings").focus();
  get("settings-panel").showModal();
  runTimer();
  assert.equal(workbench.idle.mock.callCount(), 0);
  get("settings-panel").close();
  workbench.idle.mock.mockImplementationOnce(() => false);
  runTimer();
  assert.equal(banner.hidden, true);
  ui.rememberOperation("other", "verify");
  runTimer();
  trusted(get("activity-panel").querySelector(".operation-receipt").querySelector("button"));
  runTimer();
  assert.ok(!banner.hidden && !dialog.open);
  assert.equal(document.activeElement, get("open-settings"));
  assert.match(get("update-reminder-text").textContent, /2\.10\.0/);
  get("later-update").click();
  assert.ok(banner.hidden && !get("open-update").hidden);
  session.connection = connected();
  sync();
  offer();
  assert.equal(timers.size, 0);
  emit({ kind: "available", ticket: ready, current, latest: "2.11.0", summary: "" });
  runTimer();
  assert.match(get("update-reminder-text").textContent, /2\.11\.0/);
  get("review-update").click();
  assert.ok(dialog.open && banner.hidden);
  assert.equal(inspect.mock.callCount(), 0);
  assert.deepEqual([scan, write, remove].map(fn => fn.mock.callCount()), [0, 1, 0]);
  assert.deepEqual(commands.map(cmd => cmd.action), ["watch", "watch"]);
});

test("blocker links use original addresses, never act on a receipt and explain retired targets", async ctx => {
  const { get, local, workbench, commands, start, ui, dialog, receipts } = await setup(ctx);
  const target = { kind: "progress", workspace: "C:\\work · other", tree: turn.params.tree_id };
  local.blockers.push({ location: "Stars · localized title", reason: "open the original task", target });
  ui.editConnection("persistent");
  const edit = ui.openEdit({ workspace: "other", kind: "provider", id: "draft", scope: "global",
    persistent: true, location: "Settings · hidden" }, "base");
  edit.change({ secret: "hidden contents" }, undefined);
  ui.rememberOperation("worktree", "verify original", "original-id");
  const [original] = receipts();
  start();
  const links = () => get("update-status").querySelectorAll("button");
  assert.equal(links().length, 3);
  assert.doesNotMatch(get("update-status").textContent, /hidden contents/);
  trusted(links()[0]);
  assert.ok(!dialog.open);
  assert.deepEqual(workbench.locate.mock.calls[0].arguments, [target]);
  get("open-update").click();
  trusted(links()[1]);
  const draft = workbench.locate.mock.calls[1].arguments[0];
  assert.equal(draft.kind, "drafts");
  assert.match(draft.key, /other/);
  get("open-update").click();
  workbench.locate.mock.mockImplementationOnce(() => false);
  trusted(links()[2]);
  const receipt = workbench.locate.mock.calls[2].arguments[0];
  assert.equal(receipt.kind, "receipts");
  assert.equal(receipt.row(), original);
  assert.match(get("update-status").textContent, /Location changed.*manually/);
  assert.deepEqual(receipts(), [original]);
  assert.ok(edit.read());
  assert.equal(commands.length, 1);
});

test("changing conversations during setup cancels with the fresh handoff ticket", async ctx => {
  const { commands, emit, start, session, ui } = await setup(ctx);
  start();
  session.generation++;
  emit({ kind: "ready", ticket: ready });
  emit({ kind: "ready", ticket: ready });
  assert.deepEqual(commands.slice(1), [{ action: "prepare", ticket: offered }, { action: "cancel", ticket: ready }]);
  assert.equal(ui.isFrozen(), false);
});

for (const action of ["download", "prepare"]) test("a new native check wins a racing " + action + " click and its late rejection", async ctx => {
  const { commands, emit, get, handlers } = await setup(ctx);
  const previous = Promise.withResolvers();
  handlers.desktop_update = request => request.action === action ? previous.promise : null;
  emit({ kind: action === "download" ? "found" : "available", ticket: offered, current, latest, summary: "" });
  get("open-update").click();
  trusted(get(action === "download" ? "download-update" : "install-update"));
  assert.deepEqual(commands.at(-1), { action, ticket: offered });
  emit({ kind: "checking", ticket: fresh });
  assert.ok(get("update-details").hidden);
  previous.reject("stale_ticket");
  await tick();
  emit({ kind: "downloading", ticket: fresh, received: 1, total: 2 });
  assert.match(get("update-status").textContent, /^Downloading 50%/);
  get("cancel-update").click();
  assert.deepEqual(commands.slice(2), [{ action: "cancel", ticket: fresh }]);
});

const installation = { installation_key: "1".repeat(64), provider_ids: ["office", "shared"], state: "updatable",
  product: "codex", source: "npm", version: "1.0.0", target_version: "1.2.0", sha256: "match", guidance: "confirm_npm" };
const plan = { saved_revision: "a".repeat(64), plan_id: "b".repeat(64), platform: "windows/amd64",
  checked_at: "2026-01-01T00:00:00Z", items: [installation] };
const installed = { ...installation, state: "updated", after_version: installation.target_version, guidance: "none" };
async function previewCLI({ ui, session, handlers, get }, result, reservation = "apply-id", preview = plan) {
  const origin = session.generation;
  const owner = { ...ack, capabilities: ["core", "profiles", "inspection"] };
  handlers.official_cli_update_preview = request => request.prepare ? "preview-id" : preview;
  handlers.official_cli_update_apply = request => request.prepare ? reservation : request.cancel ? null : result;
  const published = [];
  const dispose = ui.previewUpdates(owner, plan.saved_revision, undefined, () => session.generation === origin,
    (_, receipt) => published.push(receipt));
  await tick();
  const dialog = get("settings-panel").querySelector(".provider-dialog");
  const apply = () => trusted(dialog.querySelector(".danger"));
  return { dispose, dialog, apply, published };
}

test("an expired, cancelled CLI apply keeps its original receipt after disconnect, even across a fresh preview and update", async ctx => {
  const env = await setup(ctx, "zh");
  const { calls, commands, session, get, ui, receipts, start, install, sync } = env;
  const lost = Promise.withResolvers();
  const first = await previewCLI(env, lost.promise);
  const applying = first.apply();
  await tick();
  first.dialog.querySelector(".model-back").click();
  session.generation++;
  first.dispose();
  first.dialog.close();
  assert.deepEqual(ui.writesInProgress(), ["official_cli_update_apply"]);
  session.connection = { status: "disconnected", error: { code: "transport_error" } };
  sync();
  lost.reject({ code: "run_unresolved", request_id: "apply-id", detail: "private error" });
  await applying;
  session.connection = connected();
  sync();
  assert.deepEqual(ui.writesInProgress(), []);
  assert.deepEqual(first.published, [false]);
  const [original] = receipts();
  assert.match(original.textContent, /官方 CLI 更新.*office, shared.*1\.2\.0.*apply-id\n.*已安装版本.*已核实原请求/);
  assert.doesNotMatch(original.textContent, /private error/);
  const next = await previewCLI(env, { ...plan, items: [installed] }, "new-id");
  await next.apply();
  next.dialog.close();
  start();
  assert.match(get("update-status").textContent, /office, shared[\s\S]*通知与回执/);
  assert.deepEqual(commands.map(c => c.action), ["watch", "watch"]);
  get("close-update").click();
  const unlock = original.querySelector("button");
  unlock.click();
  assert.deepEqual(receipts(), [original]);
  trusted(unlock);
  assert.equal(receipts().length, 0);
  assert.equal(commands.length, 2);
  get("open-update").click();
  install();
  assert.equal(commands.at(-1).action, "prepare");
  assert.deepEqual(calls.filter(c => c.method === "official_cli_update_apply" && c.request.ticket).map(c => c.request.ticket), ["apply-id", "new-id"]);
  assert.ok(!calls.some(c => c.method === "get_command_receipt"));
});

test("preview, cancellation before CLI submission, refusal and an exact late confirmation do not leave locks", async ctx => {
  const env = await setup(ctx);
  const { calls, commands, session, receipts, start } = env;
  (await previewCLI(env)).dispose();
  const reservation = Promise.withResolvers();
  const pending = await previewCLI(env, null, reservation.promise);
  const first = pending.apply();
  session.generation++;
  pending.dispose();
  reservation.resolve("unused");
  await first;
  assert.ok(!calls.some(c => c.method === "official_cli_update_apply" && c.request.ticket));
  const result = Promise.withResolvers();
  const refused = await previewCLI(env, result.promise);
  const second = refused.apply();
  await tick();
  result.reject({ code: "config_conflict" });
  await second;
  refused.dialog.close();
  const confirmed = Promise.withResolvers();
  const late = await previewCLI(env, confirmed.promise);
  const third = late.apply();
  await tick();
  session.generation++;
  late.dispose();
  confirmed.resolve({ ...plan, items: [installed] });
  await third;
  assert.deepEqual(late.published, [false]);
  assert.equal(receipts().length, 0);
  start();
  assert.equal(commands.at(-1).action, "prepare");
});

test("only unverified installations in a CLI batch block Ready and each needs its own verification", async ctx => {
  const env = await setup(ctx);
  const { start, get, emit, commands, receipts, ui } = env;
  start();
  get("close-update").click();
  const items = [installation, { ...installation, installation_key: "2".repeat(64), provider_ids: ["second"] },
    { ...installation, installation_key: "3".repeat(64), provider_ids: ["third"] }];
  const results = [installed, ...items.slice(1).map(item => ({ ...item, state: "unverified" }))];
  for (const state of ["failed", "skipped", "cancelled"]) {
    const item = { ...installation, installation_key: String(items.length + 1).repeat(64), provider_ids: [state] };
    items.push(item);
    results.push({ ...item, state });
  }
  const batch = await previewCLI(env, { ...plan, items: results }, "batch-id", { ...plan, items });
  await batch.apply();
  batch.dialog.close();
  emit({ kind: "ready", ticket: ready });
  assert.deepEqual(commands.at(-1), { action: "cancel", ticket: ready });
  assert.ok(!ui.isFrozen() && !document.body.inert);
  assert.match(get("update-problem").textContent, /second[\s\S]*third[\s\S]*Notifications and receipts/);
  assert.doesNotMatch(get("update-problem").textContent, /office/);
  assert.equal(receipts().length, 2);
  const [first, second] = receipts();
  trusted(first.querySelector("button"));
  trusted(first.querySelector("button"));
  assert.deepEqual(receipts(), [second]);
  trusted(second.querySelector("button"));
  assert.equal(receipts().length, 0);
  assert.deepEqual(commands.map(c => c.action), ["watch", "prepare", "cancel"]);
});

test("a mismatched installation cannot publish success, and verifying it during download cannot resume that update", async ctx => {
  const env = await setup(ctx);
  const { start, get, receipts, commands, emit } = env;
  start();
  get("close-update").click();
  const cli = await previewCLI(env, { ...plan, items: [{ ...installed, provider_ids: ["other"] }] });
  await cli.apply();
  assert.deepEqual(cli.published, [false]);
  cli.dialog.close();
  const [original] = receipts();
  assert.match(original.textContent, /office, shared/);
  assert.doesNotMatch(original.textContent, /other/);
  trusted(original.querySelector("button"));
  assert.equal(receipts().length, 0);
  emit({ kind: "ready", ticket: ready });
  assert.deepEqual(commands.at(-1), { action: "cancel", ticket: ready });
});

const rewindTarget = { ...turn.params, head_seq: "9", scope: "both", method: "rewind_apply" };
async function rewind({ session, handlers, ui }, apply) {
  const { tree_id, run_id, head_seq } = rewindTarget;
  Object.assign(session, { selectedTree: tree_id, root: { tree_id, head_seq, state: "completed", pending: [] },
    subscribed: true, caughtUp: true, supports: () => true, openTree() {}, refreshRoots() {} });
  handlers.turn_diff = () => ({ diff: { kind: "git", entries: [] } });
  handlers.rewind_preview = () => ({ token: "private-token", status: "ready", turn_count: 1, path_count: 1, paths: ["private-file"] });
  handlers.rewind_apply = apply;
  ui.openRewind(session, run_id);
  await tick();
  const dialog = document.body.querySelector(".rewind-dialog");
  if (apply) {
    dialog.querySelectorAll("input")[2].onchange();
    dialog.querySelector(".danger-outline").click();
    await tick();
  }
  dialog.close();
}

const done = (request_id, value) => ({ command_receipt: { state: "done", reply: JSON.stringify({ kind: "result", request_id, value }) } });

test("an uncertain audit survives closing Rewind, reloading the tree and later known writes to that same turn", async ctx => {
  const env = await setup(ctx);
  const { calls, commands, get, session, start, receipts } = env;
  await rewind(env);
  await rewind(env, () => ({ ...rewindTarget, status: "code_applied_log_unknown", applied: 1 }));
  const [audit] = receipts();
  for (const status of ["code_partial", "code_applied_only", "applied"]) {
    await rewind(env, () => ({ ...rewindTarget, status, applied: 1 }));
  }
  for (const code of ["head_conflict", "checkpoint_unavailable", "write_not_submitted"]) {
    await rewind(env, () => { throw { code }; });
  }
  session.workspace = "project-two";
  session.generation++;
  start();
  assert.deepEqual(receipts(), [audit]);
  assert.match(audit.textContent, /Rewind.*Code and conversation.*project-one.*\nCode restored.*log and conversation/);
  assert.ok(audit.textContent.includes(turn.params.tree_id) && audit.textContent.includes(turn.params.run_id));
  assert.doesNotMatch(get("update-status").textContent, /private-file|private-token|project-two/);
  assert.equal(commands.length, 1);
  get("close-update").click();
  trusted(audit.querySelector("button"));
  assert.equal(receipts().length, 0);
  assert.equal(calls.filter(c => c.method === "rewind_apply").length, 7);
});

test("lost rewind checks only the original command and exact target, never settling on pending, another turn or a stale reply", async ctx => {
  const env = await setup(ctx);
  const { calls, session, handlers, receipts, commands, start } = env;
  const request_id = "rewind-1";
  await rewind(env, () => { throw { code: "run_unresolved", request_id }; });
  session.workspace = "project-two";
  session.generation++;
  const [verify, unlock] = receipts()[0].querySelectorAll("button");
  const confirmed = { ...rewindTarget, status: "applied", applied: 1 };
  const match = done(request_id, { checkpoint: confirmed });
  handlers.get_command_receipt = () => ({ command_receipt: { state: "pending" } });
  await trusted(verify);
  assert.ok(unlock.hidden);
  for (const reply of [done("other", { checkpoint: confirmed }), done(request_id, { checkpoint: { ...confirmed, run_id: "4".repeat(32) } }),
    done(request_id, { checkpoint: { ...confirmed, status: "code_applied_log_unknown" } }), { command_receipt: { state: "unknown" } }]) {
    handlers.get_command_receipt = () => reply;
    await trusted(verify);
    assert.equal(receipts().length, 1);
  }
  const late = Promise.withResolvers();
  handlers.get_command_receipt = () => late.promise;
  const checking = trusted(verify);
  session.generation++;
  late.resolve(match);
  await checking;
  assert.equal(receipts().length, 1);
  handlers.get_command_receipt = () => match;
  await trusted(verify);
  assert.equal(receipts().length, 0);
  assert.equal(calls.filter(c => c.method === "rewind_apply").length, 1);
  for (const c of calls.filter(c => c.method === "get_command_receipt")) {
    assert.deepEqual(c.request.params, { method: "rewind_apply", request_id, origin_instance: ack.instance_id });
  }
  start();
  assert.equal(commands.at(-1).action, "prepare");
});

async function createWorktree({ handlers, session, ui }, open) {
  const ref = "refs/heads/main";
  handlers.root_worktree_branches = () => ({ project_root: session.workspace, project_token: "private-token",
    default_ref: ref, branches: [{ ref, oid: "e".repeat(40) }] });
  await ui.openWorktreePicker(session, open);
  const dialog = document.body.querySelector(".worktree-dialog");
  dialog.querySelector(".primary").click();
  return dialog;
}

test("worktree create and cleanup keep independent receipts across project changes and never repeat on verification", async ctx => {
  const env = await setup(ctx, "zh");
  const { calls, commands, session, get, ui, handlers, receipts, start, install } = env;
  const create = Promise.withResolvers();
  handlers.root_worktree_create = () => create.promise;
  const dialog = await createWorktree(env, assert.fail);
  const { worktree_id } = JSON.parse(calls.at(-1).request.params);
  session.generation++;
  session.workspace = "project-two";
  dialog.close();
  create.reject({ code: "run_unresolved", request_id: "create-id" });
  await tick();
  const [created] = receipts();
  assert.ok(created.textContent.includes("root-" + worktree_id));
  const cleanup = "f".repeat(32);
  session.workspaceProject = { worktree_state: "active", worktree_id: cleanup, branch: "dev" };
  handlers.root_worktree_clean = () => { throw { code: "storage_error", request_id: "clean-id" }; };
  ui.confirmWorktreeCleanup(session);
  const clean = document.body.querySelector(".worktree-dialog");
  await trusted(clean.querySelector(".danger"));
  clean.close();
  session.generation++;
  session.workspace = "project-three";
  start();
  assert.equal(commands.length, 1);
  const status = get("update-status").textContent;
  assert.match(status, /创建工作树.*project-one/);
  assert.match(status, /清理工作树.*project-two.*dev/);
  assert.doesNotMatch(status, /project-three|private-token/);
  get("close-update").click();
  const removed = receipts().find(node => node !== created);
  const check = created.querySelector("button");
  handlers.get_command_receipt = () => done("create-id", { root_worktree_create: { worktree_id: cleanup, workspace: "other", branch: "dev" } });
  await trusted(check);
  assert.equal(receipts().length, 2);
  handlers.get_command_receipt = () => done("create-id", { root_worktree_create: { worktree_id, workspace: "other", branch: "dev" } });
  await trusted(check);
  assert.equal(receipts().length, 2);
  handlers.get_command_receipt = () => done("create-id", { root_worktree_create: { worktree_id, workspace: "C:\\checkouts\\root-" + worktree_id, branch: "dev" } });
  await trusted(check);
  assert.deepEqual(receipts(), [removed]);
  handlers.get_command_receipt = () => ({ command_receipt: { state: "unknown" } });
  await trusted(removed.querySelector("button"));
  assert.deepEqual(calls.at(-1).request.params, { origin_instance: ack.instance_id, method: "root_worktree_clean", request_id: "clean-id" });
  const manual = removed.querySelectorAll("button").at(-1);
  assert.match(manual.textContent, /已核实原请求/);
  trusted(manual);
  assert.equal(receipts().length, 0);
  get("open-update").click();
  install();
  assert.equal(commands.at(-1).action, "prepare");
  assert.deepEqual(calls.filter(c => c.method.startsWith("root_worktree_")).map(c => c.method),
    ["root_worktree_branches", "root_worktree_create", "root_worktree_clean"]);
});

test("verified late worktree replies do not touch the new project, and explicit pre-send refusals never block", async ctx => {
  const env = await setup(ctx);
  const { session, handlers, ui, commands, calls, receipts, start } = env;
  const touched = ctx.mock.fn();
  Object.assign(session, { markWorktreeCleaned: touched, rememberProject: touched, loadProjects: touched });
  const created = Promise.withResolvers();
  handlers.root_worktree_create = () => created.promise;
  const dialog = await createWorktree(env, touched);
  const { worktree_id } = JSON.parse(calls.at(-1).request.params);
  session.generation++;
  dialog.close();
  created.resolve({ worktree_id, workspace: "C:\\checkouts\\root-" + worktree_id, branch: "dev" });
  await tick();
  session.workspaceProject = { worktree_state: "active", worktree_id, branch: "dev" };
  const removed = Promise.withResolvers();
  handlers.root_worktree_clean = () => removed.promise;
  ui.confirmWorktreeCleanup(session);
  const clean = document.body.querySelector(".worktree-dialog");
  clean.querySelector(".danger").click();
  session.generation++;
  session.workspace = "project-two";
  clean.close();
  removed.resolve({ worktree_id, worktree_state: "cleaned" });
  await tick();
  for (const code of ["instance_changed", "not_connected", "transport_error", "write_not_submitted", "worktree_dirty"]) {
    handlers.root_worktree_clean = () => { throw { code }; };
    ui.confirmWorktreeCleanup(session);
    const current = document.body.querySelector(".worktree-dialog");
    await trusted(current.querySelector(".danger"));
    current.close();
  }
  assert.equal(touched.mock.callCount(), 0);
  assert.equal(receipts().length, 0);
  start();
  assert.equal(commands.at(-1).action, "prepare");
});

test("another modal or popover blocks preparation and handoff even when the update dialog is still open", async ctx => {
  const { get, start, install, emit, ui, commands } = await setup(ctx);
  const settings = get("settings-panel");
  settings.showModal();
  start();
  assert.equal(commands.length, 1);
  assert.match(get("update-status").textContent, /other dialog/);
  settings.close();
  install();
  const menu = get("activity-panel");
  menu.popover = "auto";
  menu.showPopover();
  emit({ kind: "ready", ticket: ready });
  assert.deepEqual(commands.slice(1), [{ action: "prepare", ticket: offered }, { action: "cancel", ticket: ready }]);
  assert.ok(!ui.isFrozen());
});

test("a popover opened by the final focus change cancels before commit and releases the freeze on cancellation", async ctx => {
  const { get, start, emit, ui, commands } = await setup(ctx);
  start();
  const menu = get("activity-panel");
  menu.popover = "manual";
  get("update-status").focus = () => menu.showPopover();
  emit({ kind: "ready", ticket: ready });
  assert.deepEqual(commands.slice(1), [{ action: "prepare", ticket: offered }, { action: "cancel", ticket: ready }]);
  emit({ kind: "failed", code: "cancelled" });
  assert.ok(!ui.isFrozen() && !document.body.inert);
});

test("a new top layer while waiting for Core requests cancellation only once", async ctx => {
  const { get, start, emit, ui, commands } = await setup(ctx);
  start();
  emit({ kind: "ready", ticket: ready });
  assert.ok(ui.isFrozen());
  const opening = Object.defineProperties(new Event("beforetoggle"), {
    target: { value: get("settings-panel") }, newState: { value: "open" },
  });
  document.dispatchEvent(opening);
  document.dispatchEvent(opening);
  assert.deepEqual(commands.map(c => c.action), ["watch", "prepare", "commit", "cancel"]);
  emit({ kind: "failed", code: "cancelled" });
  assert.ok(!ui.isFrozen() && !document.body.inert);
});

test("late failures cannot undo a newer attempt and terminal close never reconnects", async ctx => {
  const { start, emit, events, offer, install, commands, handlers, ui, session, sync, get } = await setup(ctx);
  const deferred = Promise.withResolvers();
  handlers.desktop_update = request => request.ticket === offered ? deferred.promise : null;
  start();
  emit({ kind: "failed", code: "busy" });
  offer(fresh);
  install();
  deferred.reject("failure details must not leak");
  await tick();
  emit({ kind: "ready", ticket: ready });
  assert.equal(commands.at(-1).action, "commit");
  const old = events();
  session.connection = { status: "closed" };
  sync();
  old({ kind: "failed", code: "core_timeout" });
  await tick();
  assert.equal(session.connect.mock.callCount(), 0);
  assert.ok(!ui.isFrozen() && !document.body.inert && get("open-update").hidden);
  assert.doesNotMatch(get("update-status").textContent, /failure details|Timed out/);
});

test("an unexpected disconnect unlocks editing but never retries the download, and a discovery error stays off business receipts", async ctx => {
  const { start, emit, get, ui, commands, events, session, sync } = await setup(ctx);
  const problem = get("problem");
  problem.textContent = "business receipt";
  start();
  const old = events();
  emit({ kind: "ready", ticket: ready });
  session.connection = { status: "disconnected", error: { code: "transport_error" } };
  sync();
  await tick();
  assert.ok(!ui.isFrozen() && !document.body.inert);
  assert.equal(session.connect.mock.callCount(), 0);
  get("close-update").click();
  session.connection = connected();
  sync();
  old({ kind: "ready", ticket: ready });
  emit({ kind: "failed", code: "package" });
  assert.deepEqual(commands.map(x => x.action), ["watch", "prepare", "commit", "watch"]);
  assert.match(get("update-problem").textContent, /Installer or checksum/);
  assert.equal(problem.textContent, "business receipt");
});

test("checkpoint flushes all original project and worktree keys, keeping failed edits and deletions for a safe retry", async ctx => {
  const { ui, session, data, storage } = await setup(ctx);
  const store = ui.createDraftStore(session);
  const bodies = [
    { workspace: "project", tree: "thread", text: "unsent" },
    { workspace: "worktree", tree: "thread", text: "different" },
    { workspace: "project", tree: "", text: "new" },
  ];
  for (const { workspace, tree, text } of bodies) store.save("persistent", workspace, tree, text);
  const { setItem, removeItem } = storage;
  storage.setItem = () => { throw new Error("quota"); };
  assert.equal(store.checkpoint(bodies), undefined);
  storage.setItem = () => {};
  assert.equal(store.checkpoint(bodies), undefined);
  storage.setItem = setItem;
  assert.deepEqual(store.checkpoint(bodies), []);
  const key = "starscode.composer.drafts.v1";
  assert.deepEqual([...data.keys()], [key]);
  const saved = JSON.parse(data.get(key));
  assert.deepEqual(Object.values(saved).map(row => row.text).sort(), ["different", "new", "unsent"]);
  const id = JSON.stringify(["worktree", "thread"]);
  saved[id].text = "stale";
  data.set(key, JSON.stringify(saved));
  assert.deepEqual(store.checkpoint(bodies), [bodies[1]]);
  store.forgetTree("thread");
  storage.removeItem = () => {};
  store.save("persistent", "project", "", "");
  assert.equal(store.checkpoint([]), undefined);
  storage.removeItem = removeItem;
  assert.deepEqual(store.checkpoint([]), []);
  assert.equal(data.size, 0);
});

test("oversize and evicted drafts cannot pass verification by writing each one separately", async ctx => {
  const { ui, session } = await setup(ctx);
  const store = ui.createDraftStore(session);
  const bodies = Array.from({ length: 65 }, (_, i) => ({ workspace: "project", tree: String(i), text: "body " + i }));
  const huge = { workspace: "other", tree: "", text: "稿".repeat(22000) };
  for (const body of [...bodies, huge]) store.save("persistent", body.workspace, body.tree, body.text);
  const missing = store.checkpoint([...bodies, huge]);
  assert.equal(missing.length, 2);
  assert.ok(missing.includes(huge));
  assert.equal(store.checkpoint(bodies).length, 1);
});
