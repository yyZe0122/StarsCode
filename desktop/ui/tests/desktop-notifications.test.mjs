import assert from "node:assert/strict";
import { test } from "node:test";
import { markup, source, starsDOM } from "./test-bundle.mjs";

const settle = () => new Promise(resolve => setImmediate(resolve));
const tree = "2".repeat(32), star = "8".repeat(32), run_id = "c".repeat(32), instance_id = "a".repeat(32);
const workspace = "C:\\project";
const both = { finished: true, attention: true };
const key = "starscode.notifications";
const agent = (tree_id, state, head_seq) => ({ workspace, tree_id, agent: "native", state, head_seq, title: "Private task" });
const stars = (tree_id, status, head_seq) => ({ workspace, workspace_key: "key", tree_id, status, head_seq, title: "Private workflow" });
const page = (...sessions) => ({ sessions, truncated: false, partial: false });
const workflowPage = (...workflow_sessions) => ({ workflow_sessions, partial: false });
const root = (tree_id, head_seq, state = "running") => ({
  tree_id, run_id, head_seq, state, start_seq: "1", selection: { driver: "native" },
  tree_kind: tree_id === star ? "workflow" : "agent", pending: [],
  tree_state: [{ task_id: tree_id, parent_task_id: "", state: "waiting" }],
});

async function setup(ctx, { stored = both, language = "en", mode = "persistent" } = {}) {
  const { get } = starsDOM();
  const timers = new Map(), calls = [], notices = [], reads = [], writes = [];
  const ack = { major: 2, minor: 0, instance_id, capabilities: ["core", "workflows"], mode };
  const env = {
    focused: true,
    settings: false,
    connection_state(data) {
      env.connection = data.connection_changed.onmessage;
      return { status: "connected", negotiated: ack };
    },
    list_workspaces: () => ({ workspaces: [], truncated: false, partial: false }),
    list_sessions: () => page(),
    list_workflow_sessions: () => workflowPage(),
    root_view: ({ tree_id }) => root(tree_id, "2"),
    subscribe_open({ params, subscription_frame }) {
      env.frame = subscription_frame.onmessage;
      env.frame({ kind: "boundary", subscription_id: "wire", after_seq: params.after_seq,
        boundary: { mode: "replay", head_seq: params.after_seq } });
      return "wire";
    },
    desktop_notification(data) { notices.push(data); },
  };
  get("notification-problem").hidden = true;
  get("stars-navigation").hidden = true;
  document.visibilityState = "visible";
  document.hasFocus = () => env.focused;
  const query = document.querySelector;
  document.querySelector = selector => selector === "#settings-panel[open]" ? env.settings : query(selector);
  globalThis.localStorage = {
    getItem(name) { if (name === key) { reads.push(name); return JSON.stringify(stored); } return null; },
    setItem(name, value) {
      writes.push([name, JSON.parse(value)]);
      if (env.writeFailure) throw Error("unavailable");
      if (name === key) stored = JSON.parse(value);
    },
  };
  globalThis.isTauri = true;
  globalThis.window = {
    __STARSCODE_SYSTEM_LANGUAGE__: language,
    setTimeout(fn, delay) { timers.set(fn, delay); return fn; },
    clearTimeout(fn) { timers.delete(fn); },
    __TAURI_INTERNALS__: {
      transformCallback: () => 1,
      async invoke(name, args = {}) {
        const data = name === "subscribe_open" ? args : args.params ?? args;
        calls.push([name, data]);
        return env[name]?.(data) ?? null;
      },
    },
  };
  ctx.after(() => {
    delete globalThis.isTauri;
    delete globalThis.localStorage;
    delete globalThis.window;
  });
  const ui = await source("desktop-notifications", [
    'export { ThreadSession } from "./session";',
    'export { createWorkflowRuns } from "./workflow-runs";',
  ].join("\n"), {
    "workflow-session-list": "export function createWorkflowSessionList() { return { notice() {}, render() {}, clear() {} }; }",
  });
  let caughtUp = false;
  const session = new ui.ThreadSession(event => {
    const live = !!event && caughtUp && session.caughtUp;
    caughtUp = session.caughtUp;
    notifications.sync(live);
  }, id => notifications.forget(id), id => notifications.forget(id));
  const notifications = session.notifications = ui.createDesktopNotifications(session);
  const settings = notifications.settings;
  const switches = settings.querySelectorAll("input");
  function toggle(index, checked) {
    switches[index].checked = checked;
    const event = new Event("change", { bubbles: true });
    settings.onchange(event);
    assert.ok(event.cancelBubble);
  }
  function poll() {
    assert.equal(timers.size, 1);
    const [[fn, delay]] = timers;
    assert.ok(delay >= 5000);
    timers.delete(fn);
    return fn();
  }
  async function emit(type, payload) {
    const seq = String(BigInt(session.root.head_seq) + 1n);
    env.frame({ kind: "event", tree_id: session.selectedTree, subscription_id: "wire",
      event: { type, seq, payload: type === "context.changed" ? {} : { run_id, ...payload } } });
    await settle();
    assert.equal(session.root.head_seq, seq);
  }
  assert.equal(reads.length, 0);
  assert.equal(settings.disabled, true);
  await session.connect();
  await settle();
  assert.equal(session.connection.status, "connected");
  assert.equal(settings.disabled, false);
  calls.length = 0;
  return { env, session, notifications, timers, calls, notices, reads, writes, toggle, switches,
    poll, emit, get, settings, ack, runs: ui.createWorkflowRuns(session, () => {}, assert.fail, assert.fail) };
}

test("independent local opt-ins default off, fail closed and never write appearance or temporary preferences", async ctx => {
  const { switches, settings, writes, toggle, notices, env, ack, reads, timers, notifications } =
    await setup(ctx, { stored: { ...both, path: "not a preference" }, language: "zh" });
  assert.deepEqual(switches.map(node => [node.type, node.checked]), [["checkbox", false], ["checkbox", false]]);
  assert.match(settings.textContent, /任务结束.*需要处理/);
  notifications.started("agent", workspace, tree);
  assert.ok(notifications.updateBlockers().some(({ location }) => location.includes(workspace) && location.includes(tree)));
  assert.deepEqual(notifications.updateBlockers()[0].target, { kind: "conversation", workspace, tree });
  assert.equal(timers.size, 0);
  toggle(0, true);
  assert.deepEqual(writes, [[key, { finished: true, attention: false }]]);
  env.writeFailure = true;
  toggle(1, true);
  assert.match(settings.textContent, /仅本窗口有效/);
  notifications.agent(agent(tree, "waiting", "3"));
  assert.match(notifications.updateBlockers()[0].reason, /待处理项/);
  assert.deepEqual(notices, [], "first sample after enabling is a baseline");
  notifications.agent(agent(tree, "completed", "4"));
  assert.deepEqual(notifications.updateBlockers(), []);
  assert.deepEqual(notices, [{ kind: "finished", language: "zh" }]);
  env.connection({ status: "connected", negotiated: { ...ack, mode: "ephemeral", instance_id: run_id } });
  assert.deepEqual(switches.map(node => node.checked), [false, false]);
  toggle(1, true);
  assert.equal(writes.length, 2);
  assert.deepEqual(reads, [key, key], "initial read and verification of the successful persistent write");
  assert.match(settings.textContent, /临时模式/);
});

test("temporary sessions never read the saved opt-ins, and a disabled category stays silent", async ctx => {
  const { switches, settings, toggle, notifications, reads, writes, notices } = await setup(ctx, { mode: "ephemeral" });
  assert.match(settings.textContent, /Task finished.*Needs attention/);
  assert.deepEqual(switches.map(node => node.checked), [false, false]);
  toggle(1, true);
  notifications.started("agent", workspace, tree);
  notifications.agent(agent(tree, "unresolved", "2"));
  notifications.agent(agent(tree, "cancelled", "3"));
  assert.deepEqual(notices, [{ kind: "attention", language: "en" }]);
  assert.deepEqual([reads, writes], [[], []]);
});

test("a followed Agent uses real pending items, stays quiet in front and does not replay a recovery snapshot", async ctx => {
  const { session, timers, env, emit, notices, notifications } = await setup(ctx);
  session.workspace = workspace;
  notifications.started("agent", workspace, tree);
  await session.openTree(tree);
  assert.equal(timers.size, 0);
  assert.deepEqual(notices, [], "a tree node waiting for children is not a question");
  const ask = { id: "3", kind: "question", task_id: tree, lineage: [{ task_id: tree, admission_seq: "1" }] };
  await emit("interaction.requested", ask);
  assert.deepEqual(notices, []);
  env.focused = false;
  notifications.sync(false);
  assert.deepEqual(notices, []);
  await emit("interaction.answered", ask);
  await emit("interaction.requested", { ...ask, id: "5", kind: "approval" });
  await emit("context.changed", {});
  assert.deepEqual(notices, [{ kind: "attention", language: "en" }]);
  env.frame({ kind: "boundary", subscription_id: "wire", after_seq: "6", boundary: { mode: "snapshot", head_seq: "12" } });
  env.frame({ kind: "snapshot", subscription_id: "wire", snapshot: { tree_id: tree, snapshot_seq: "12" },
    root_view: root(tree, "12", "completed") });
  await settle();
  assert.equal(session.root.head_seq, "12");
  assert.equal(notices.length, 1);
  env.focused = true;
  document.visibilityState = "hidden";
  env.root_view = () => root(tree, "13");
  await session.openTree(tree);
  await emit("run.finished", { state: "failed" });
  assert.deepEqual(notices.at(-1), { kind: "finished", language: "en" });
  assert.equal(timers.size, 0);
});

test("switching trees samples only known IDs in their directories, with independent cursors and no selection changes", async ctx => {
  const { session, notifications, env, calls, poll, notices, timers } = await setup(ctx);
  session.workspace = workspace;
  await session.openTree(tree);
  session.newThread();
  const other = "6".repeat(32), unrelated = "7".repeat(32);
  env.list_sessions = () => page(agent(other, "running", "9007199254740993"),
    { ...agent(star, "completed", "3"), tree_kind: "workflow" });
  await session.loadDirectory(workspace);
  const listed = session.sessions.items;
  assert.equal(timers.size, 1);
  calls.length = 0;
  const held = Promise.withResolvers();
  env.list_sessions = ({ after_id }) => after_id ? held.promise
    : { ...page(agent(tree, "cancelled", "3")), truncated: true, next_after_id: tree };
  const read = poll();
  await settle();
  notifications.sync(false);
  assert.equal(timers.size, 0, "no overlapping pass while page two is pending");
  held.resolve({ ...page(agent(other, "waiting", "9007199254740992"), agent(unrelated, "running", "2")),
    truncated: true, next_after_id: unrelated });
  await read;
  assert.deepEqual(calls.filter(([name]) => name !== "desktop_notification"),
    [["list_sessions", { workspace }], ["list_sessions", { workspace, after_id: tree }]]);
  assert.deepEqual(notices, [{ kind: "finished", language: "en" }]);
  assert.equal(session.sessions.items, listed);
  assert.equal(session.sessions.next, "");
  assert.equal(session.selectedTree, "");
  env.list_sessions = () => ({ ...page(), partial: true });
  await poll();
  env.list_sessions = () => { throw Error("offline"); };
  await poll();
  env.list_sessions = () => page(agent(other, "completed", "9007199254740994"));
  await poll();
  assert.deepEqual(notices.map(n => n.kind), ["finished", "finished"]);
  assert.equal(timers.size, 0);
});

test("Agent continuation ignores old terminal pages and a recovery snapshot cannot replay a confirmed launch", async ctx => {
  const { session, env, notifications, notices, timers } = await setup(ctx);
  env.focused = false;
  env.root_view = () => root(tree, "10", "completed");
  session.workspace = workspace;
  await session.openTree(tree);
  notifications.started("agent", workspace, tree, "10");
  notifications.agent(agent(tree, "completed", "10"));
  env.frame({ kind: "boundary", subscription_id: "next", after_seq: "10", boundary: { mode: "snapshot", head_seq: "20" } });
  env.frame({ kind: "snapshot", subscription_id: "next", snapshot: { tree_id: tree, snapshot_seq: "20" },
    root_view: root(tree, "20", "failed") });
  await settle();
  assert.equal(session.root.head_seq, "20");
  assert.deepEqual(notices, []);
  session.newThread();
  notifications.started("agent", workspace, tree, "20");
  notifications.agent(agent(tree, "cancelled", "23"));
  notifications.started("agent", workspace, tree, "20");
  notifications.agent(agent(tree, "cancelled", "23"));
  assert.deepEqual(notices, [{ kind: "finished", language: "en" }]);
  assert.equal(timers.size, 0);
});

test("polling patches only loaded Agent rows without advancing their cursors or reopening the selected root", async ctx => {
  const { session, env, calls, poll, notices, timers } = await setup(ctx);
  session.workspace = workspace;
  const selected = "f".repeat(32);
  await session.openTree(selected);
  const generation = session.generation;
  const path = "D:\\Other";
  const key = "a".repeat(64);
  session.indexWorkspace({ workspace: path, workspace_key: key, project_id: key, project_root: path });
  const entry = { ...agent(tree, "running", "17"), updated_at: "2026-01-01T00:00:00Z" };
  const extra = { ...entry, tree_id: "4".repeat(32) };
  env.list_sessions = ({ after_id }) => after_id ? page() : { ...page(entry), truncated: true, next_after_id: tree };
  await session.loadDirectory(path);
  const list = session.sessionsFor(path);
  const cursor = [list.request, list.next, list.through, list.truncated];
  calls.length = 0;
  env.list_sessions = () => page({ ...entry, head_seq: "18", state: "waiting", title: "Updated" }, extra);
  await poll();
  assert.equal(list.items.get(tree).title, "Updated");
  assert.equal(session.statusFor(tree, path).state, "waiting");
  assert.equal(list.items.get(tree).workspace, path);
  assert.deepEqual([...list.items.keys()], [tree]);
  env.list_sessions = () => page({ ...entry, project_id: "b".repeat(64), head_seq: "22", state: "completed" });
  await poll();
  assert.equal(list.items.get(tree).state, "waiting");
  env.list_sessions = () => page({ ...entry, state: "completed" });
  await poll();
  assert.equal(list.items.get(tree).state, "waiting");
  env.list_sessions = () => page({ ...entry, head_seq: "19", state: "completed" });
  await poll();
  assert.equal(list.items.get(tree).state, "completed");
  assert.deepEqual([list.request, list.next, list.through, list.truncated], cursor);
  assert.equal(session.selectedTree, selected);
  assert.equal(session.generation, generation);
  assert.deepEqual(calls.filter(([method]) => method !== "desktop_notification"), Array(4).fill(["list_sessions", { workspace: path }]));
  assert.deepEqual(notices.map(n => n.kind), ["attention", "finished"]);
  assert.equal(timers.size, 0);
});

test("Stars uses the current launch receipt, merges active pages, and reads ended only through the missing target", async ctx => {
  const { session, runs, ack, notifications, env, notices, calls, poll, timers } = await setup(ctx);
  const ref = { scope: "global", workflow_id: "private", revision: "b".repeat(64) };
  runs.recordStarted(workspace, tree, ref, { ...ack });
  assert.equal(timers.size, 0, "an old connection cannot arm a launch");
  runs.recordStarted(workspace, star, ref, ack);
  const active = stars(tree, "waiting", "7");
  env.list_workflow_sessions = ({ view, after_id }) => view === "active" ? workflowPage(active) : workflowPage();
  runs.reload();
  await settle();
  assert.deepEqual(notices, []);
  calls.length = 0;
  const early = "4".repeat(32);
  env.list_workflow_sessions = ({ view, after_id }) => {
    if (view === "active") return after_id ? workflowPage() : { ...workflowPage(active), next_after_id: tree };
    return after_id ? { ...workflowPage(stars(star, "terminated", "8")), next_after_id: star }
      : { ...workflowPage(stars(early, "completed", "9")), next_after_id: early };
  };
  await poll();
  assert.deepEqual(calls.filter(([name]) => name === "list_workflow_sessions").map(([, params]) => params),
    [{ view: "active" }, { view: "active", after_id: tree }, { view: "ended" }, { view: "ended", after_id: early }]);
  assert.deepEqual(notices, [{ kind: "finished", language: "en" }]);
  assert.equal(runs.summary(star), undefined, "background reads never extend visible history");
  assert.deepEqual(runs.unfinished(ref), [tree], "an off-page terminal releases only the confirmed launch");
  assert.equal(session.selectedTree, "");
  notifications.workflow(stars(star, "running", "5"));
  notifications.workflow(stars(star, "terminated", "8"));
  notifications.workflow(stars(tree, "unknown", "8"));
  notifications.workflow(stars(tree, "waiting", "9"));
  assert.equal(notices.length, 1);
  notifications.workflow(stars(tree, "between_turns", "10"));
  notifications.workflow(stars(tree, "lost_run", "11"));
  notifications.workflow(stars(tree, "completed", "12"));
  assert.deepEqual(notices.map(n => n.kind), ["finished", "attention", "finished"]);
  assert.equal(timers.size, 0);
});

test("Stars polls merge waiting and both terminal ranges, rejecting stale heads, foreign keys and a late foreground page", async ctx => {
  const { session, runs, env, notices, calls, poll, timers } = await setup(ctx);
  session.workspace = workspace;
  const ref = { scope: "project", workflow_id: "Build", revision: "c".repeat(64) };
  const near = { ...stars(tree, "running", "15"), workflow_ref: ref };
  const far = { ...stars(star, "running", "15"), workflow_ref: ref };
  const boundary = stars("5".repeat(32), "completed", "8");
  const history = { ...workflowPage(boundary), next_after_id: boundary.tree_id };
  env.list_workflow_sessions = ({ view }) => view === "active" ? workflowPage(near, far) : history;
  runs.reload();
  await settle();
  assert.deepEqual(runs.unfinished(ref), [tree, star]);
  const tail = Promise.withResolvers();
  env.list_workflow_sessions = ({ view, after_id }) => view === "ended" ? history
    : after_id ? tail.promise : { ...workflowPage(near, far), next_after_id: star };
  runs.reload();
  await settle();
  calls.length = 0;
  const waiting = { ...far, status: "waiting", head_seq: "16" };
  env.list_workflow_sessions = () => workflowPage(near, waiting);
  await poll();
  assert.equal(runs.summary(star).status, "waiting");
  tail.resolve(workflowPage());
  await settle();
  assert.equal(runs.summary(star).head_seq, "16");
  env.list_workflow_sessions = ({ view }) => view === "active" ? { ...workflowPage(), partial: true }
    : workflowPage({ ...near, status: "completed", workspace_key: "wrong", head_seq: "17" }, { ...far, status: "completed" });
  await poll();
  assert.deepEqual(runs.unfinished(ref), [tree, star]);
  assert.equal(runs.summary(star).status, "waiting");
  assert.deepEqual(notices.map(n => n.kind), ["attention"]);
  env.list_workflow_sessions = ({ view, after_id }) => view === "active" ? workflowPage()
    : after_id ? workflowPage({ ...far, status: "terminated", head_seq: "19" })
    : { ...workflowPage({ ...near, status: "completed", head_seq: "18" }, boundary), next_after_id: boundary.tree_id };
  await poll();
  assert.deepEqual(runs.unfinished(ref), []);
  assert.equal(runs.summary(tree).status, "completed");
  assert.equal(runs.summary(star), undefined, "later history remains unloaded");
  assert.equal(runs.summary(boundary.tree_id).status, "completed");
  assert.deepEqual(notices.map(n => n.kind), ["attention", "finished", "finished"]);
  assert.deepEqual(calls.filter(([name]) => name !== "desktop_notification").map(([, params]) => params), [
    { view: "active" }, { view: "active" }, { view: "ended" }, { view: "active" }, { view: "ended" },
    { view: "ended", after_id: boundary.tree_id },
  ]);
  assert.equal(session.selectedTree, "");
  assert.equal(timers.size, 0);
});

test("the selected Stars graph distinguishes human gates, turn boundaries, decisions, recovery and actual completion", async ctx => {
  const { session, notifications, env, emit, notices, timers } = await setup(ctx);
  session.workspace = workspace;
  session.markWorkflowTree(star);
  await session.openTree(star);
  const graph = (head_seq, state, pending, live = true) => notifications.graph({
    workspace, tree_id: star, instance_id, head_seq, state, pending, nodes: new Map([["gate", { status: "waiting" }]]),
  }, live);
  graph("2", { run_id }, undefined, false);
  assert.equal(timers.size, 0);
  env.settings = true;
  graph("3", { run_id, in_flight: "gate" });
  graph("4", { run_id, in_flight: "gate" });
  graph("5", { run_id });
  await emit("run.finished", { state: "completed" });
  graph("6", {});
  assert.deepEqual(notices.map(n => n.kind), ["attention"]);
  graph("7", {}, { kind: "needs_decision" });
  graph("8", { run_id });
  notifications.graph(undefined, false);
  assert.equal(timers.size, 1, "a failed graph can still be sampled");
  graph("9", { run_id }, { kind: "lost_run" }, false);
  graph("10", { terminated: true });
  assert.deepEqual(notices.map(n => n.kind), ["attention", "attention", "finished"]);
  assert.equal(timers.size, 0);
});

test("missing or failed workflow pages keep the task pending and a delayed receipt cannot revive it", async ctx => {
  const { notifications, env, poll, notices, timers } = await setup(ctx);
  notifications.started("workflow", workspace, star);
  env.list_workflow_sessions = () => ({ ...workflowPage(), partial: true });
  await poll();
  env.list_workflow_sessions = () => { throw Error("read failed"); };
  await poll();
  assert.deepEqual(notices, []);
  env.list_workflow_sessions = ({ view }) => view === "active" ? workflowPage(stars(star, "needs_decision", "10")) : assert.fail();
  await poll();
  notifications.workflow(stars(star, "completed", "11"));
  notifications.started("workflow", workspace, star);
  assert.deepEqual(notices.map(n => n.kind), ["attention", "finished"]);
  assert.equal(timers.size, 0);
});

test("disconnection, reconnect, capability loss, disabling and page close retire in-flight samples", async ctx => {
  const { env, session, ack, notifications, poll, notices, timers, toggle } = await setup(ctx);
  notifications.started("workflow", workspace, star);
  const held = Promise.withResolvers();
  env.list_workflow_sessions = () => held.promise;
  const first = poll();
  env.connection({ status: "disconnected", error: null });
  held.resolve(workflowPage(stars(star, "waiting", "4")));
  await first;
  assert.equal(timers.size, 0);
  env.connection({ status: "connected", negotiated: { ...ack } });
  await poll();
  assert.deepEqual(notices, [], "same instance, new connection, first sample only");
  notifications.workflow(stars(star, "running", "5"));
  const second = poll();
  env.connection({ status: "connected", negotiated: { ...ack, capabilities: ["core"] } });
  await second;
  notifications.workflow(stars(star, "needs_decision", "6"));
  assert.equal(timers.size, 0);
  notifications.started("agent", workspace, tree);
  env.list_sessions = () => page(agent(tree, "completed", "9"));
  const third = poll();
  toggle(1, false);
  toggle(0, false);
  await third;
  assert.equal(timers.size, 0);
  assert.deepEqual(notices.map(n => n.kind), ["clear"]);
  toggle(0, true);
  const fourth = poll();
  session.close();
  await fourth;
  assert.equal(timers.size, 0);
  assert.deepEqual(notices.map(n => n.kind), ["clear", "clear"]);
});

test("native failures are coalesced separately from connection warnings, receipts and pending actions", async ctx => {
  const { env, notifications, get, session } = await setup(ctx);
  get("problem").textContent = "Connection warning";
  get("interaction-receipts").textContent = "Original receipt";
  const problem = get("notification-problem");
  assert.ok(markup.get("activity-panel").index < markup.get("notification-problem").index);
  assert.equal(problem.getAttribute("role"), "status");
  env.desktop_notification = ({ kind }) => { if (kind === "attention") throw Error("private shell error"); };
  session.workspace = workspace;
  await session.openTree(tree);
  const pending = session.root.pending;
  notifications.started("workflow", workspace, star);
  notifications.workflow(stars(star, "waiting", "2"));
  notifications.workflow(stars(star, "terminated", "3"));
  await settle();
  assert.equal(problem.hidden, false);
  assert.match(problem.textContent, /Windows/);
  assert.doesNotMatch(problem.textContent, /private/);
  assert.equal(get("problem").textContent, "Connection warning");
  assert.equal(get("interaction-receipts").textContent, "Original receipt");
  assert.equal(session.root.pending, pending);
});
