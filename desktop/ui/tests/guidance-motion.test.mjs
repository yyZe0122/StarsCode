import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { build } from "vite";

// Same in-memory entry points as the other UI regressions. Give each case
// fresh module-level DOM references and a strictly local IPC double.
const sources = new Map();
let instance = 0;
async function source(name) {
  if (!sources.has(name)) {
    const entry = fileURLToPath(new URL(`../src/${name}.ts`, import.meta.url));
    const bundle = await build({ configFile: false, envDir: false, publicDir: false, logLevel: "silent",
      build: { write: false, minify: false, lib: { entry, formats: ["es"] } } });
    const chunk = [bundle].flat()[0].output.find(item => item.type === "chunk" && item.isEntry);
    sources.set(name, "data:text/javascript;base64," + Buffer.from(chunk.code).toString("base64"));
  }
  return import(sources.get(name) + "#" + ++instance);
}

const tree_id = "1".repeat(32), run_id = "2".repeat(32), steer_id = "3".repeat(32);
const input = text => ({ kind: "user", state: "recorded", text, bytes: Buffer.byteLength(text) });
const pending = { steer_id, state: "queued", queued_seq: "4", updated_seq: "4", input: input("<b>keep</b>") };
const turn = { run_id, head_seq: "9", start_seq: "1", binding_seq: "1", mode: "live", items: [] };
const push = { type: "steer.state", seq: "8", payload: { run_id, steer_id } };
const settle = () => new Promise(resolve => setImmediate(resolve));

// Only the DOM operations exercised here. Frame callbacks and IPC receipts
// are held until the test advances them, independently of the event stream.
class Text {
  constructor(data) { this.data = data; }
  get length() { return this.data.length; }
  get textContent() { return this.data; }
  appendData(value) { this.data += value; }
}
class Node {
  constructor(tag) { this.tagName = tag.toUpperCase(); }
  value = ""; className = ""; hidden = false; disabled = false; open = false;
  dataset = {}; attributes = {}; children = []; events = {};
  scrollTop = 0; clientHeight = 100; scrollHeight = 100;
  changes = 0;
  get isConnected() { return !!this.root || !!this.parentElement?.isConnected; }
  get firstChild() { return this.children[0]; }
  get firstElementChild() { return this.children.find(node => node instanceof Node); }
  get options() { return this.children; }
  get textContent() { return this.children.map(node => node.textContent).join(""); }
  set textContent(value) { this.replaceChildren(...(value ? [value] : [])); }
  classList = {
    contains: name => this.className.split(" ").includes(name),
    add: name => { if (!this.classList.contains(name)) this.className += " " + name; },
    remove: name => { this.className = this.className.split(" ").filter(value => value !== name).join(" "); },
    toggle: (name, on) => on ? this.classList.add(name) : this.classList.remove(name),
  };
  setAttribute(key, value) { this.attributes[key] = value; }
  removeAttribute(key) { delete this.attributes[key]; }
  setCustomValidity() {}
  addEventListener(name, fn) { this.events[name] = fn; }
  removeEventListener(name) { delete this.events[name]; }
  focus() { document.activeElement = this; }
  click() { if (!this.disabled) this.onclick?.({ detail: 0 }); }
  matches(selector) {
    if (selector === ":popover-open") return this.open;
    if (selector === ":disabled") return this.disabled;
    if (selector === "[data-anchor]") return !!this.dataset.anchor;
    return selector.split(", ").some(key => key.startsWith(".") ? this.classList.contains(key.slice(1))
      : key.startsWith("#") ? this.id === key.slice(1) : this.tagName === key.split(":")[0].toUpperCase());
  }
  closest(selector) { return this.matches(selector) ? this : this.parentElement?.closest(selector); }
  querySelectorAll(selector) {
    return this.children.filter(n => n instanceof Node).flatMap(n => [...(n.matches(selector) ? [n] : []), ...n.querySelectorAll(selector)]);
  }
  querySelector(selector) { return this.querySelectorAll(selector)[0] ?? null; }
  contains(target) { return !!target && (this === target || this.contains(target.parentElement)); }
  getBoundingClientRect() { return this.rect ?? { height: 0, top: 0, bottom: this.clientHeight }; }
  remove() {
    if (this.parentElement) this.parentElement.children.splice(this.parentElement.children.indexOf(this), 1);
    this.parentElement = null;
  }
  insertBefore(item, before) {
    const node = typeof item === "string" ? new Text(item) : item;
    node.remove?.();
    node.parentElement = this;
    this.children.splice(before ? this.children.indexOf(before) : this.children.length, 0, node);
  }
  add(item) { this.insertBefore(item, null); }
  append(...nodes) { nodes.forEach(node => this.add(node)); }
  prepend(...nodes) { nodes.reverse().forEach(node => this.insertBefore(node, this.firstChild)); }
  before(node) { this.parentElement?.insertBefore(node, this); }
  replaceWith(node) { this.before(node); this.remove(); }
  replaceChildren(...nodes) {
    this.changes++;
    for (const node of this.children) node.parentElement = null;
    this.children = [];
    this.append(...nodes);
  }
  showPopover() { this.onbeforetoggle({ newState: "open" }); this.open = true; }
  hidePopover() { this.onbeforetoggle({ newState: "closed" }); this.open = false; }
}
function setup(ctx, language = "en") {
  const frames = new Map(), timers = new Map(), ids = new Map(), calls = [];
  const element = tag => new Node(tag);
  function get(id) {
    if (!ids.has(id)) ids.set(id, Object.assign(element("section"), { id, root: true }));
    return ids.get(id);
  }
  const ack = { major: 1, minor: 7, instance_id: tree_id,
    capabilities: ["turn_steering", "root_history", "task_history", "media_attachments", "human_interactions"] };
  const session = { root: { ...turn, tree_id, root_reply: { text: "", truncated: false }, pending: [], state: "running",
    selection: { driver: "native", model: "p/model", role: "general", requested_mode: "agent", effective_mode: "agent" } },
    selectedTree: tree_id, generation: 1, workspace: "project", steeringGranted: true, caughtUp: true, subscribed: true,
    connection: { status: "connected", negotiated: ack }, currentAgent: "native", isRemoved: () => false };
  const env = { session, calls, frames, timers, get, turn, reduced: false, read: () => env.turn, write: () => ({ steer_id, queued_seq: "4" }) };
  const globals = {
    document: { getElementById: get, querySelector: key => get(key.slice(1)), createElement: element,
      createElementNS: (_, tag) => element(tag), hidden: false },
    window: {
      __STARSCODE_SYSTEM_LANGUAGE__: language,
      setInterval(fn, ms) { assert.equal(ms, 1000); const id = ++instance; timers.set(id, fn); return id; },
      clearInterval(id) { timers.delete(id); },
      __TAURI_INTERNALS__: { async invoke(method, args) {
        const data = args.__TAURI_TO_IPC_KEY__();
        if (data.prepare) return steer_id;
        const params = JSON.parse(data.params);
        calls.push({ method, params });
        return data.ticket ? env.write(params, method) : env.read(params, method);
      } },
    },
    HTMLButtonElement: Node, Text,
    Option: class extends Node { constructor(text, value) { super("option"); this.text = text; this.value = value; } },
    ResizeObserver: class { observe() {} },
    matchMedia: () => ({ matches: !env.reduced }),
    requestAnimationFrame: fn => { const id = ++instance; frames.set(id, fn); return id; },
    cancelAnimationFrame: id => frames.delete(id),
  };
  Object.assign(globalThis, globals);
  ctx.after(() => { for (const key of Object.keys(globals)) delete globalThis[key]; });
  get("history-search").append(element("summary"), get("history-form"));
  get("history-form").append(element("button"));
  get("output-scroll").append(get("transcript"), get("conversation-cards"));
  get("conversation-cards").append(get("items"));
  env.paint = () => { for (const [id, fn] of frames) { frames.delete(id); fn(); } };
  return env;
}

async function composer(ctx, language) {
  const env = setup(ctx, language);
  const { createComposer } = await source("composer");
  const ui = createComposer(env.session, new Node("button"), new Node("button"));
  const editor = env.get("compose-stage").querySelector(".editor");
  const draft = editor.querySelector("#draft");
  ui.update();
  await settle();
  return { ...env, env, ui, editor, draft, toggle: editor.querySelector(".steer-toggle"), send: editor.querySelector(".send"),
    strip: editor.querySelector(".steer-strip"), queue: env.get("conversation-cards").querySelector(".steer-queue"),
    type(value) { draft.value = value; draft.oninput(); },
    enter(event = {}) { draft.onkeydown({ key: "Enter", ctrlKey: true, preventDefault() {}, ...event }); } };
}

test("one compact toggle, two drafts, IME and a late receipt while typing", async ctx => {
  const { env, toggle, strip, draft, send, type, enter } = await composer(ctx, "zh");
  assert.equal(toggle.textContent, "引导");
  assert.equal(toggle.attributes["aria-pressed"], "true");
  assert.match(toggle.title, /Ctrl\+Enter/);
  assert.equal(strip.hidden, true);
  assert.equal(send.textContent, "");
  assert.equal(send.firstElementChild.tagName, "SVG");
  toggle.click();
  assert.equal(document.activeElement, draft);
  assert.equal(toggle.attributes["aria-pressed"], "false");
  type("下一轮");
  assert.ok(send.disabled);
  toggle.click();
  assert.equal(draft.value, "");
  type("中".repeat(2731));
  assert.ok(send.disabled);
  type("本轮");
  draft.events.compositionstart();
  enter();
  draft.events.compositionend();
  for (const event of [{ isComposing: true }, { keyCode: 229 }, { repeat: true }, { ctrlKey: false }]) enter(event);
  assert.equal(env.calls.length, 1);
  const receipt = Promise.withResolvers();
  env.write = () => receipt.promise;
  enter();
  await settle();
  enter();
  assert.deepEqual(env.calls.map(c => c.method), ["get_turn_steers", "steer_turn"]);
  assert.equal(env.calls[1].params.input, "本轮");
  type("更新的引导");
  receipt.resolve({ steer_id, queued_seq: "4" });
  await settle();
  assert.equal(draft.value, "更新的引导");
  toggle.click();
  assert.equal(draft.value, "下一轮");
});

test("FIFO refresh retains expanded text and focus, billing appears once and claim wins over withdraw", async ctx => {
  const { env, ui, queue, strip } = await composer(ctx);
  const other = { ...pending, state: "deferred", steer_id: "other", queued_seq: "6" };
  env.turn = { ...turn, mode: "queue", items: [pending, other] };
  ui.update(push);
  await settle();
  assert.equal(queue.children.length, 2);
  assert.equal(strip.querySelector(".steer-warning").hidden, false);
  assert.equal((strip.textContent + queue.textContent).match(/charges/g).length, 1);
  const first = queue.firstChild;
  const fold = first.querySelector("details");
  assert.equal(fold.open, false);
  assert.equal(fold.querySelector("p").textContent, pending.input.text);
  assert.equal(fold.querySelector("b"), null);
  fold.open = true;
  const withdraw = first.querySelector(".steer-withdraw");
  withdraw.focus();
  ui.update(push);
  await settle();
  assert.equal(first, queue.firstChild);
  assert.equal(document.activeElement, withdraw);
  assert.ok(fold.open);
  env.turn = { ...turn, items: [{ ...pending, state: "sending" }, { ...other, state: "withdrawn" }] };
  env.write = () => { throw { code: "steer_not_withdrawable", request_id: steer_id }; };
  withdraw.click();
  withdraw.click();
  await settle();
  assert.equal(env.calls.filter(c => c.method === "withdraw_steer").length, 1);
  assert.equal(queue.children.length, 1);
  assert.ok(withdraw.hidden && fold.open);
  assert.equal(document.activeElement, fold.querySelector("summary"));
  assert.match(strip.textContent, /no longer withdraw/);
  env.turn = { ...turn, items: [{ ...pending, state: "applied" }, { ...other, state: "continued" }] };
  ui.update(push);
  await settle();
  assert.equal(queue.children.length, 0);
});

test("unknown submission stays locked, verification is read-only and cannot clear a different draft", async ctx => {
  const { env, type, enter, draft, send, strip } = await composer(ctx);
  env.write = () => { throw { code: "run_unresolved", request_id: steer_id }; };
  type("initial");
  enter();
  await settle();
  type("revision");
  assert.ok(send.disabled);
  assert.match(strip.textContent, new RegExp(steer_id));
  enter();
  env.turn = { ...turn, items: [{ ...pending, state: "unknown" }], mode: "disabled" };
  strip.querySelectorAll("button").find(button => button.textContent === "Recheck").click();
  await settle();
  assert.equal(draft.value, "revision");
  assert.ok(send.disabled);
  assert.equal(env.calls.filter(c => c.method === "steer_turn").length, 1);
  assert.match(env.get("conversation-cards").textContent, /Delivery unconfirmed/);
});

test("held items use the original turn and only verified text can be copied, preserving a regular attachment", async ctx => {
  const env = setup(ctx);
  const { createSteering } = await source("steering");
  const old = "4".repeat(32);
  const attachment = { file: { name: "draft.png" } };
  const draft = { edits: { input: { value: "regular" } }, attachment };
  const field = new Node("textarea");
  const ui = createSteering(env.session, field, () => ui.render(draft));
  env.read = params => params.run_id === old ? { ...turn, run_id: old, mode: "disabled", items: [
    { ...pending, state: "held" }, { ...pending, steer_id: "x", state: "held", input: { ...input("secret"), bytes: 1 } },
  ] } : turn;
  ui.render(draft);
  await settle();
  assert.equal(ui.editing, false);
  ui.toggle.click();
  ui.edit("guidance");
  ui.pinHistory(old);
  await settle();
  const queue = env.get("conversation-cards").querySelector(".steer-queue");
  assert.ok(queue.textContent.includes(old));
  assert.ok(!queue.textContent.includes("secret"));
  const take = queue.querySelectorAll("button").filter(b => !b.hidden && b.textContent === "Copy to draft");
  assert.equal(take.length, 1);
  take[0].click();
  assert.equal(draft.edits.input.value, "regular\n" + pending.input.text);
  assert.equal(draft.attachment, attachment);
  assert.equal(ui.value, "guidance");
  ui.pinHistory("");
  assert.equal(queue.children.length, 0);
  take[0].click();
  assert.equal(draft.edits.input.value, "regular\n" + pending.input.text);
});

test("a changed binding requires explicit retargeting and stale snapshots cannot cross projects or grants", async ctx => {
  const { env, ui, type, draft, strip, send, queue } = await composer(ctx);
  type("keep me");
  env.turn = { ...turn, binding_seq: "7", items: [pending] };
  ui.update({ type: "candidate.switched", payload: { task_id: tree_id } });
  await settle();
  assert.ok(send.disabled);
  strip.querySelectorAll("button").find(button => button.textContent === "Use for current turn").click();
  assert.equal(draft.value, "keep me");
  assert.equal(send.disabled, false);
  const page = Promise.withResolvers();
  env.read = () => page.promise;
  ui.update(push);
  await settle();
  env.session.steeringGranted = false;
  ui.update();
  assert.equal(queue.children.length, 0);
  env.session.workspace = "elsewhere";
  env.session.generation++;
  ui.update();
  page.resolve(env.turn);
  await settle();
  assert.equal(queue.textContent, "");
  assert.equal(draft.value, "");
});

test("root and task inputs retain one delivery marker and never synthesize inaccessible text", async ctx => {
  const { session } = setup(ctx);
  const { InputMessages } = await source("history-input");
  const { taskRows } = await source("task-history-rows");
  const applied = { run_id, seq: "4", type: "steer.applied", steer_id, input: input("given once") };
  const next = { run_id: "5".repeat(32), seq: "6", type: "run.started", steered: true, input: input("first\n\nsecond") };
  const messages = new InputMessages(session.connection, { tree_id, workspace: "project", head_seq: "9" }, assert.fail);
  for (const row of [applied, next]) {
    const rendered = messages.render(row);
    assert.ok(rendered.classList.contains("output-user"));
    assert.equal(rendered.querySelectorAll(".steer-label").length, 1);
    assert.ok(rendered.textContent.endsWith(row.input.text));
  }
  const large = { ...next, input: { kind: "user", state: "recorded", bytes: 9000 } };
  messages.render(large);
  assert.equal(messages.render(large).querySelector("summary").querySelectorAll(".steer-label").length, 1);
  for (const state of ["withheld", "unrecorded"]) {
    const note = messages.render({ ...applied, input: { kind: "user", state, text: "secret" } });
    assert.ok(!note.textContent.includes("secret"));
    assert.match(note.textContent, state === "withheld" ? /restricted/ : /not recorded/);
  }
  const entries = new Map();
  const history = task_id => taskRows("project", { tree_id, task_id, admission_seq: "1", head_seq: "9",
    records: [applied, { ...applied }, next] }, () => true, assert.fail, assert.fail, entries);
  for (let page = 0; page < 2; page++) {
    const rows = history(tree_id);
    assert.equal(rows.querySelectorAll(".steer-label").length, 2);
    assert.equal(rows.querySelectorAll(".task-input").length, 2);
    assert.equal(rows.textContent.match(/given once/g).length, 1);
  }
  entries.clear();
  assert.equal(history("child").querySelectorAll(".steer-label").length, 0);
});

async function transcript(ctx) {
  const env = setup(ctx);
  const { RootOutput } = await source("output");
  const output = new RootOutput(env.session, { update() {} }, () => {});
  const body = env.get("transcript");
  const viewport = env.get("output-scroll");
  const delta = (seq, text, fresh = true) => output.render({ seq: String(seq), type: "driver.event",
    at: "2026-01-01T00:00:00Z", payload: { run_id, event: { type: "delta", text } } }, fresh);
  env.read = ({ head_seq }) => ({ tree_id, head_seq, records: [], has_more: false });
  output.render();
  await settle();
  return { env, output, body, viewport, delta };
}

const epoch = Date.parse("2026-01-01T00:00:00Z");
const at = seconds => new Date(epoch + seconds * 1000).toISOString();
const admission = (seq = "1", id = run_id) => ({ seq, run_id: id, type: "run.started", at: at(0) });
function historyPage(params, records, first = params.head_seq) {
  const { tree_id, head_seq, run_id } = params;
  return { tree_id, head_seq, run_id, records, next_before_seq: first, next_after_seq: head_seq, has_more: false };
}

async function activity(ctx, language) {
  const env = setup(ctx, language);
  const { session, get, timers } = env;
  session.connection.negotiated.capabilities = ["root_history"];
  const { RootOutput } = await source("output");
  const output = new RootOutput(session, { update() {} }, () => {});
  const viewport = get("output-scroll");
  const row = viewport.querySelector(".reply-activity");
  const [label, clock] = row.children;
  env.now = 113;
  ctx.mock.method(Date, "now", () => epoch + env.now * 1000);
  const push = (type, payload = {}, time = env.now) => {
    const root = session.root;
    root.head_seq = String(Number(root.head_seq) + 1);
    output.render({ type, seq: root.head_seq, payload: { run_id: root.run_id, ...payload }, at: at(time) }, true);
  };
  const driver = (type, details) => push("driver.event", { event: { type, ...details } });
  const tick = seconds => {
    assert.equal(timers.size, 1);
    env.now = seconds;
    timers.values().next().value();
  };
  return { env, session, get, output, viewport, row, label, clock, push, driver, tick, body: get("transcript") };
}

test("one live row spans the first word, tools, questions and cancellation without scrolling on ticks", async ctx => {
  const { env, session, output, viewport, row, label, clock, push, driver, tick, body } = await activity(ctx, "zh");
  session.connection.negotiated.capabilities = [];
  session.root.state = "completed";
  output.render();
  assert.ok(row.hidden);
  assert.deepEqual(viewport.children, [body, row, env.get("conversation-cards")]);
  Object.assign(session.root, { run_id: "a".repeat(32), start_seq: "10", state: "running" });
  push("run.started", {}, 0);
  assert.ok(!row.hidden);
  assert.equal(label.textContent, "执行中");
  assert.equal(clock.textContent, "01:53");
  assert.equal(label.attributes.role, "status");
  assert.equal(clock.attributes.role, "timer");
  assert.equal(clock.attributes["aria-live"], "off");
  const timer = env.timers.keys().next().value;
  env.paint();
  const redraws = body.changes, announcements = label.changes;
  const focus = env.get("draft");
  focus.focus();
  viewport.scrollTop = 48;
  viewport.scrollHeight = 900;
  tick(3723);
  assert.equal(clock.textContent, "1:02:03");
  assert.equal(viewport.scrollTop, 48);
  assert.equal(document.activeElement, focus);
  assert.equal(body.changes, redraws);
  assert.equal(label.changes, announcements);
  assert.equal(env.frames.size, 0);
  driver("delta", { task_id: "other", text: "child" });
  assert.equal(label.textContent, "执行中");
  driver("delta", { text: "first" });
  driver("delta", { text: " second" });
  assert.equal(label.textContent, "正在回复");
  driver("assistant_end");
  assert.equal(label.textContent, "执行中");
  driver("tool_start", { tool: "read" });
  driver("tool_progress", { tool: "read", text: "partial" });
  assert.equal(label.textContent, "工具执行中");
  session.root.pending = [{ id: "1", task_id: "child", kind: "question" }];
  push("interaction.requested");
  assert.equal(label.textContent, "等待你处理");
  session.root.pending = [];
  push("interaction.answered");
  driver("tool_end", { tool: "read" });
  session.root.cancelRequests = new Set(["child"]);
  push("task.cancel_requested");
  assert.equal(label.textContent, "执行中");
  session.root.cancelRequests.add(tree_id);
  push("task.cancel_requested");
  assert.equal(label.textContent, "正在取消");
  assert.deepEqual([...env.timers.keys()], [timer]);
  assert.equal(viewport.querySelectorAll(".reply-activity").length, 1);
  session.root.state = "cancelled";
  push("run.finished", {}, 3726);
  assert.ok(row.hidden);
  assert.equal(env.timers.size, 0);
  env.paint();
  assert.equal(body.querySelector(".output-end").textContent, "已取消 · 用时 1:02:06");
  assert.equal(env.calls.length, 0);
});

test("takeover prefers the first history page and avoids replacing a newer phase", async ctx => {
  const { env, session, output, row, label, clock, push, driver } = await activity(ctx);
  const page = Promise.withResolvers();
  env.read = () => page.promise;
  session.root.handoff_state = "pending";
  output.render();
  assert.equal(label.textContent, "Handing off");
  assert.equal(clock.textContent, "Observed 00:00");
  session.root.handoff_state = "applied";
  push("handoff.applied");
  assert.equal(label.textContent, "Working");
  driver("delta", { text: "already here" });
  page.resolve(historyPage(env.calls[0].params, [admission(),
    { type: "tool_start", seq: "9", run_id, at: at(42), tool: "read" }], "1"));
  await settle();
  assert.equal(label.textContent, "Replying");
  assert.equal(clock.textContent, "01:53");
  assert.equal(env.calls.length, 1);
  session.caughtUp = false;
  output.render();
  assert.ok(row.hidden);
  assert.equal(env.timers.size, 0);
  session.caughtUp = true;
  push("context.changed");
  assert.equal(clock.textContent, "01:53");
  assert.equal(env.timers.size, 1);
});

test("a subscribed start times the turn immediately and leaves the existing input lookup intact", async ctx => {
  const { env, session, output, push, clock, body } = await activity(ctx);
  session.connection.negotiated.capabilities.push("task_history");
  session.root.state = "completed";
  const next = "f".repeat(32);
  env.read = params => historyPage(params, params.run_id ? [{ ...admission("10", next), input: input("original") }] : []);
  output.render();
  await settle();
  Object.assign(session.root, { run_id: next, start_seq: "10", state: "running" });
  push("run.started", {}, 0);
  assert.equal(clock.textContent, "01:53");
  assert.equal(env.calls.length, 1);
  await settle();
  env.paint();
  assert.deepEqual(env.calls.slice(1), [{ method: "root_history",
    params: { workspace: "project", tree_id, run_id: next, head_seq: "10", include_input: true } }]);
  assert.equal(body.querySelector(".output-user").textContent, "original");
});

test("one bounded timing read after catch-up shares history and can complete a just-finished row", async ctx => {
  const { env, session, output, row, clock, push, tick, body } = await activity(ctx);
  const start = Promise.withResolvers();
  session.caughtUp = false;
  env.read = params => params.run_id ? start.promise : { ...historyPage(params, []), has_more: true };
  output.render();
  await settle();
  assert.ok(row.hidden);
  assert.equal(env.calls.length, 1);
  session.caughtUp = true;
  push("context.changed");
  assert.ok(!row.hidden);
  await settle();
  assert.deepEqual(env.calls[1], { method: "root_history", params: { workspace: "project", tree_id, head_seq: "1", run_id } });
  output.render();
  tick(140);
  assert.equal(clock.textContent, "Observed 00:27");
  session.root.state = "completed";
  push("run.finished");
  env.paint();
  assert.equal(body.querySelector(".output-end").textContent, "Completed");
  start.resolve(historyPage(env.calls[1].params, [admission()]));
  await settle();
  assert.equal(body.querySelector(".output-end").textContent, "Completed · 02:20 elapsed");
  assert.equal(env.timers.size, 0);
  assert.ok(row.hidden);
  assert.equal(env.calls.length, 2);
});

test("older windows and pinned history suspend activity, returning live keeps the original clock", async ctx => {
  const { env, get, output, row, clock, body } = await activity(ctx);
  const old = "b".repeat(32);
  env.read = params => {
    if (params.run_id) return { ...historyPage(params, [admission("1", old),
      { type: "run.finished", run_id: old, seq: "2", state: "failed", at: at(65) }], "1"), next_after_seq: "2" };
    const last = params.before_seq ? Number(params.before_seq) - 1 : 9;
    const first = Math.max(1, last - 1);
    return { ...historyPage(params, last === 9 ? [admission("8")] : [], String(first)),
      next_after_seq: String(last), has_more: first > 1 };
  };
  env.session.root.start_seq = "8";
  output.render();
  await settle();
  for (let i = 0; i < 3; i++) {
    get("history-older").click();
    await settle();
  }
  assert.ok(row.hidden);
  assert.equal(env.timers.size, 0);
  get("output-latest").click();
  await settle();
  assert.equal(clock.textContent, "01:53");
  get("history-search").open = true;
  get("history-run").value = old;
  get("history-form").onsubmit({ preventDefault() {} });
  await settle();
  assert.ok(row.hidden);
  assert.equal(env.timers.size, 0);
  assert.equal(body.querySelector(".output-end").textContent, "Failed · 01:05 elapsed");
  env.now = 130;
  get("output-latest").click();
  await settle();
  assert.equal(clock.textContent, "02:10");
  assert.equal(env.timers.size, 1);
});

test("disconnect invalidates pending timestamps and closing cancels ticks and paint", async ctx => {
  const { env, session, output, row, clock, push } = await activity(ctx);
  const start = Promise.withResolvers();
  env.read = params => params.run_id ? start.promise : historyPage(params, []);
  output.render();
  await settle();
  const oldTick = env.timers.values().next().value;
  const connected = session.connection;
  session.connection = { status: "disconnected" };
  session.subscribed = session.caughtUp = false;
  output.render();
  assert.ok(row.hidden);
  assert.equal(env.timers.size, 0);
  session.connection = { ...connected };
  session.subscribed = session.caughtUp = true;
  output.render();
  start.resolve(historyPage(env.calls[1].params, [admission()]));
  await settle();
  assert.equal(clock.textContent, "Observed 00:00");
  session.root.state = "completed";
  push("run.finished");
  Object.assign(session.root, { run_id: "c".repeat(32), start_seq: "11", state: "running" });
  push("run.started", {}, 110);
  assert.equal(clock.textContent, "00:03");
  session.generation++;
  session.root = null;
  session.selectedTree = "";
  output.render();
  oldTick();
  assert.equal(clock.textContent, "");
  assert.equal(env.timers.size, 0);
  assert.equal(env.frames.size, 0);
});

for (const change of ["turn", "tree"]) {
  test("late history cannot seed the clock of a different " + change, async ctx => {
    const { env, session, output, clock, push, tick } = await activity(ctx);
    const start = Promise.withResolvers();
    env.read = params => params.run_id ? start.promise : historyPage(params, []);
    output.render();
    await settle();
    assert.equal(env.calls.length, 2);
    if (change === "turn") {
      session.root.state = "completed";
      push("run.finished");
      Object.assign(session.root, { run_id: "d".repeat(32), start_seq: "11", state: "running" });
      push("run.started", {}, 110);
    } else {
      session.generation++;
      session.workspace = "second project";
      session.selectedTree = session.root.tree_id = "e".repeat(32);
      env.read = params => historyPage(params, [{ ...admission(), at: at(110) }], "1");
      output.render();
    }
    start.resolve(historyPage(env.calls[1].params, [admission()]));
    await settle();
    assert.equal(clock.textContent, "00:03");
    tick(120);
    assert.equal(clock.textContent, "00:10");
  });
}

test("unmatched admission times cannot supply elapsed time or trigger polling", async ctx => {
  const { env, session, output, clock, tick, push, body } = await activity(ctx);
  env.read = params => params.run_id ? historyPage(params, [admission("2")]) : historyPage(params, []);
  output.render();
  await settle();
  output.render();
  tick(153);
  assert.equal(clock.textContent, "Observed 00:40");
  session.root.state = "failed";
  push("run.finished");
  env.paint();
  assert.equal(body.querySelector(".output-end").textContent, "Failed");
  assert.equal(env.calls.length, 2);
});

test("without history, takeover labels observation time and never invents a total", async ctx => {
  const { env, session, output, clock, tick, push, body } = await activity(ctx, "zh");
  session.connection.negotiated.capabilities = [];
  output.render();
  tick(200);
  assert.equal(clock.textContent, "已观察 01:27");
  session.root.state = "completed";
  push("run.finished");
  env.paint();
  assert.equal(body.querySelector(".output-end").textContent, "已完成");
  assert.equal(env.calls.length, 0);
});

test("live deltas coalesce by paint without replaying entrance or replacing earlier text", async ctx => {
  const { env, body, delta, viewport } = await transcript(ctx);
  const replacements = body.changes;
  delta(10, "A");
  delta(11, "B");
  assert.equal(env.frames.size, 1);
  assert.equal(body.textContent, "");
  env.paint();
  const message = body.querySelector(".output-body");
  assert.equal(message.textContent, "AB");
  assert.ok(message.classList.contains("motion-message"));
  message.events.animationend({ target: message });
  const first = message.querySelector("p").firstChild;
  viewport.scrollHeight = 1000;
  viewport.scrollTop = 71;
  for (let i = 12; i <= 64; i++) delta(i, "c");
  assert.equal(env.frames.size, 1);
  env.paint();
  assert.equal(viewport.scrollTop, 71);
  assert.equal(body.changes, replacements);
  assert.equal(message.querySelector("p").firstChild, first);
  assert.equal(first.data, "AB" + "c".repeat(53));
  assert.equal(message.classList.contains("motion-message"), false);
  env.get("output-latest").click();
  assert.equal(viewport.scrollTop, viewport.scrollHeight);
  delta(65, "\n**bold**");
  env.paint();
  assert.equal(message.querySelector("strong").textContent, "bold");
});

test("while paint is paused, guidance is read in sequence and a tree switch discards the old frame", async ctx => {
  const { env, output, body, delta } = await transcript(ctx);
  env.read = ({ head_seq }) => ({ tree_id, head_seq, has_more: false, next_before_seq: head_seq, next_after_seq: head_seq,
    records: [{ type: "steer.applied", seq: head_seq, run_id, steer_id, input: pending.input }] });
  delta(10, "before");
  output.render({ ...push, seq: "11" }, true);
  delta(12, "after");
  await settle();
  assert.equal(env.calls.at(-1).params.head_seq, "11");
  assert.equal(body.textContent, "");
  env.paint();
  assert.match(body.textContent, /beforeGuidance<b>keep<\/b>after/);
  assert.equal(body.querySelectorAll(".output-body").length, 2);
  output.render({ ...push, seq: "11" }, true);
  await settle();
  assert.equal(body.querySelectorAll(".steer-label").length, 1);
  delta(13, "discard");
  const callback = [...env.frames.values()][0];
  env.session.generation++;
  env.session.root = null;
  output.render();
  assert.equal(env.frames.size, 0);
  callback();
  assert.equal(body.textContent, "");
});

test("replay and reduced motion show final text directly, and stale approval details stay removed", async ctx => {
  const { env, body, output, delta } = await transcript(ctx);
  delta(10, "replay", false);
  env.paint();
  output.render({ type: "driver.event", seq: "11", payload: { run_id, event: { type: "assistant_end" } } });
  env.reduced = true;
  delta(12, "new");
  env.paint();
  assert.equal(body.querySelectorAll(".output-body").length, 2);
  assert.equal(body.querySelectorAll(".motion-message").length, 0);
  const { createInteractions } = await source("interactions");
  const cards = createInteractions(env.session, { update() {} }, {});
  cards.update();
  const request = Promise.withResolvers();
  env.read = () => request.promise;
  env.session.root.pending = [{ id: "6", task_id: tree_id, kind: "approval" }];
  cards.update(true);
  const items = env.get("items");
  assert.equal(items.children.length, 1);
  assert.equal(env.calls.at(-1).method, "get_interaction");
  env.session.root.pending = [];
  cards.update();
  assert.equal(items.children.length, 0);
  request.resolve({ ...pending, summary: "stale" });
  await settle();
  assert.equal(items.children.length, 0);
});

test("closing and immediately reopening a choice invalidates the prior callback and returns focus", async ctx => {
  const env = setup(ctx);
  const { choiceMenu } = await source("choice");
  const views = [];
  const field = choiceMenu("pick", () => true, (menu, valid) => {
    views.push(valid);
    menu.append("local");
  });
  env.get("container").append(field.root);
  field.menu.showPopover();
  field.close();
  assert.equal(field.menu.textContent, "");
  assert.equal(document.activeElement, field.trigger);
  field.menu.showPopover();
  assert.equal(views[0](), false);
  assert.equal(views[1](), true);
  field.menu.onkeydown({ key: "Escape", isComposing: true, stopPropagation() {} });
  assert.ok(views[1]());
  field.cancel();
  assert.equal(views[1](), false);
});
