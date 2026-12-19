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
    const bundle = await build({ root: fileURLToPath(new URL("..", import.meta.url)),
      configFile: false, envDir: false, publicDir: false, logLevel: "silent",
      build: { write: false, minify: false, lib: { entry, formats: ["es"] } } });
    const chunk = [bundle].flat()[0].output.find(item => item.type === "chunk" && item.isEntry);
    sources.set(name, "data:text/javascript;base64," + Buffer.from(chunk.code).toString("base64"));
  }
  return import(sources.get(name) + "#" + ++instance);
}

const { supports, allows } = (await source("session")).ThreadSession.prototype;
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
class MutationObserver {
  constructor(callback) { this.callback = callback; }
  records = [];
  observe(target, options) {
    target.notify = change => {
      if (target !== change.target && !options.subtree) return;
      if (change.type === "childList" ? !options.childList : !options.attributeFilter?.includes(change.attributeName)) return;
      if (!this.records.length) queueMicrotask(() => this.callback(this.records.splice(0)));
      this.records.push(change);
    };
  }
}
class Node {
  constructor(tag) { this.tagName = tag.toUpperCase(); }
  value = ""; className = ""; hidden = false; disabled = false; open = false;
  dataset = {}; attributes = {}; children = []; events = {};
  scrollTop = 0; clientHeight = 100; scrollHeight = 100;
  changes = 0;
  get isConnected() { return !!this.root || !!this.parentElement?.isConnected; }
  get childElementCount() { return this.children.filter(node => node instanceof Node).length; }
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
  setAttribute(key, value) {
    this.attributes[key] = value;
    if (key === "data-panel") this.dataset.panel = value;
    this.notify?.({ type: "attributes", target: this, attributeName: key });
  }
  removeAttribute(key) { delete this.attributes[key]; }
  setCustomValidity() {}
  addEventListener(name, fn) { this.events[name] = fn; }
  dispatchEvent(event) { this["on" + event.type]?.(event); this.events[event.type]?.(event); }
  getClientRects() { return this.hidden || !this.isConnected ? [] : [{}]; }
  showModal() { this.open = true; }
  close() { this.open = false; this.onclose?.(); }
  removeEventListener(name) { delete this.events[name]; }
  focus() { document.activeElement = this; }
  click() { if (!this.disabled) this.onclick?.({ detail: 0 }); }
  matches(selector) {
    if (selector === ":popover-open") return this.open;
    if (selector === ":disabled") return this.disabled;
    if (selector === "details[data-fold]") return this.tagName === "DETAILS" && !!this.dataset.fold;
    if (selector === "[data-anchor]") return !!this.dataset.anchor;
    return selector.split(", ").some(key => key.startsWith(".") ? this.classList.contains(key.slice(1))
      : key.startsWith("#") ? this.id === key.slice(1) : this.tagName === key.split(":")[0].toUpperCase());
  }
  closest(selector) { return this.matches(selector) ? this : this.parentElement?.closest(selector); }
  querySelectorAll(selector) {
    if (selector === "header button") return this.querySelectorAll("header").flatMap(header => header.querySelectorAll("button"));
    return this.children.filter(n => n instanceof Node).flatMap(n => [...(n.matches(selector) ? [n] : []), ...n.querySelectorAll(selector)]);
  }
  querySelector(selector) { return this.querySelectorAll(selector)[0] ?? null; }
  contains(target) { return !!target && (this === target || this.contains(target.parentElement)); }
  getBoundingClientRect() { return this.rect ?? { height: 0, top: 0, bottom: this.clientHeight }; }
  childList(addedNodes) {
    for (let node = this; node; node = node.parentElement) node.notify?.({ type: "childList", target: this, addedNodes });
  }
  remove() {
    if (this.parentElement) {
      this.parentElement.children.splice(this.parentElement.children.indexOf(this), 1);
      this.parentElement.childList([]);
    }
    this.parentElement = null;
  }
  insertBefore(item, before) {
    const node = typeof item === "string" ? new Text(item) : item;
    node.remove?.();
    node.parentElement = this;
    this.children.splice(before ? this.children.indexOf(before) : this.children.length, 0, node);
    this.childList([node]);
  }
  add(item) { this.insertBefore(item, null); }
  append(...nodes) { nodes.forEach(node => this.add(node)); }
  prepend(...nodes) { nodes.reverse().forEach(node => this.insertBefore(node, this.firstChild)); }
  before(node) { this.parentElement?.insertBefore(node, this); }
  after(node) {
    const parent = this.parentElement;
    parent.insertBefore(node, parent.children[parent.children.indexOf(this) + 1]);
  }
  replaceWith(node) { this.before(node); this.remove(); }
  replaceChildren(...nodes) {
    this.changes++;
    for (const node of this.children) node.parentElement = null;
    if (this.children.length) this.childList([]);
    this.children = [];
    this.append(...nodes);
  }
  showPopover() { this.onbeforetoggle({ newState: "open" }); this.open = true; }
  hidePopover() { this.onbeforetoggle({ newState: "closed" }); this.open = false; }
}
class Details extends Node {}
class OrderedList extends Node {}
function setup(ctx, language = "en") {
  const frames = new Map(), timers = new Map(), ids = new Map(), calls = [];
  const element = tag => tag === "details" ? new Details(tag) : tag === "ol" ? new OrderedList(tag) : new Node(tag);
  function get(id) {
    if (!ids.has(id)) ids.set(id, Object.assign(element("section"), { id, root: true }));
    return ids.get(id);
  }
  const ack = { major: 2, minor: 0, mode: "persistent", instance_id: tree_id,
    capabilities: ["core", "media"] };
  const session = { supports, allows, root: { ...turn, tree_id, root_reply: { text: "", truncated: false }, pending: [], tree_state: [], state: "running",
    selection: { driver: "native", model: "p/model", role: "general", requested_mode: "agent", effective_mode: "agent",
      permission_tier: "work", permission_rules: { sha256: "a".repeat(64), restricted: false }, effective_permission: 15 } },
    selectedTree: tree_id, generation: 1, workspace: "project", steeringGranted: true, caughtUp: true, subscribed: true,
    connection: { status: "connected", negotiated: ack }, currentAgent: "native", isRemoved: () => false,
    confirmBinding(snapshot) {
      assert.equal(snapshot.run_id, this.root.run_id);
      this.bindingSeq = snapshot.binding_seq;
    } };
  const env = { session, calls, frames, timers, get, turn, reduced: false, read: () => env.turn, write: () => ({ steer_id, queued_seq: "4" }) };
  const globals = {
    document: { body: get("body"), getElementById: get, querySelector: key => key === "main" ? get("main") : key.startsWith("#") ? get(key.slice(1)) : null,
      createElement: element, createComment: () => new Node("#comment"),
      createElementNS: (_, tag) => element(tag), hidden: false },
    window: Object.assign(new EventTarget(), {
      __STARSCODE_SYSTEM_LANGUAGE__: language,
      setTimeout: () => 1, clearTimeout() {},
      setInterval(fn, ms) { assert.equal(ms, 1000); const id = ++instance; timers.set(id, fn); return id; },
      clearInterval(id) { timers.delete(id); },
      __TAURI_INTERNALS__: { async invoke(method, args) {
        const data = args.__TAURI_TO_IPC_KEY__();
        if (data.prepare) return steer_id;
        const params = JSON.parse(data.params);
        calls.push({ method, params });
        return data.ticket ? env.write(params, method) : env.read(params, method);
      } },
    }),
    HTMLButtonElement: Node, HTMLElement: Node, HTMLDetailsElement: Details, HTMLOListElement: OrderedList, Text, MutationObserver,
    Option: class extends Node { constructor(text, value) { super("option"); this.text = text; this.value = value; } },
    ResizeObserver: class { observe() {} },
    matchMedia: () => ({ matches: !env.reduced }),
    requestAnimationFrame: fn => { const id = ++instance; frames.set(id, fn); return id; },
    cancelAnimationFrame: id => frames.delete(id),
  };
  Object.assign(globalThis, globals);
  ctx.after(() => { for (const key of Object.keys(globals)) delete globalThis[key]; });
  get("output-scroll").append(get("transcript"));
  get("pending-view").append(get("collapse-pending"), get("items"));
  const header = element("header");
  header.append(element("button"));
  get("guidance-panel").append(header, get("guidance"));
  get("turn-tools").append(get("guidance-trigger"));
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
    strip: editor.querySelector(".steer-strip"), queue: env.get("guidance").querySelector(".steer-queue"),
    type(value) { draft.value = value; draft.oninput(); },
    enter(event = {}) { draft.onkeydown({ key: "Enter", ctrlKey: true, preventDefault() {}, ...event }); } };
}

test("guidance and regular text move with the toggle, ignoring IME and late receipts while typing", async ctx => {
  const { env, toggle, strip, draft, send, type, enter } = await composer(ctx, "zh");
  assert.equal(toggle.textContent, "保留草稿");
  assert.equal(toggle.attributes["aria-pressed"], "true");
  assert.match(toggle.title, /立即引导.*保留草稿/);
  assert.match(toggle.attributes["aria-label"], /Ctrl\+Enter/);
  assert.equal(strip.hidden, false);
  assert.equal(strip.querySelector(".steer-mode").textContent, "立即引导");
  assert.equal(strip.querySelector(".steer-reason").textContent, "请输入引导文字");
  assert.equal(send.attributes["aria-describedby"], "steer-hint");
  assert.equal(send.textContent, "");
  assert.equal(send.firstElementChild.tagName, "SVG");
  toggle.click();
  assert.equal(document.activeElement, draft);
  assert.equal(toggle.attributes["aria-pressed"], "false");
  assert.equal(strip.querySelector(".steer-mode").textContent, "下一轮草稿");
  type("下一轮");
  assert.ok(send.disabled);
  toggle.click();
  assert.equal(draft.value, "下一轮");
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
  assert.equal(draft.value, "更新的引导");
});

test("FIFO refresh retains expanded text and focus, billing appears once and claim wins over withdraw", async ctx => {
  const { env, ui, queue, strip } = await composer(ctx);
  const other = { ...pending, state: "deferred", steer_id: "other", queued_seq: "6" };
  env.turn = { ...turn, mode: "queue", items: [pending, other] };
  ui.update(push);
  await settle();
  assert.equal(queue.children.length, 2);
  assert.equal(strip.querySelector(".steer-mode").textContent, "Queue for next turn");
  assert.equal(env.get("guidance-trigger").textContent, "Guidance · Queued 2");
  const panel = env.get("guidance-panel");
  panel.open = true;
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
  assert.equal(document.activeElement, panel.querySelector("header button"));
  assert.doesNotMatch(strip.textContent, /Could not load guidance/);
});

test("an explicit archive refusal preserves the guidance draft without locking delivery", async ctx => {
  const { env, type, enter, draft, send, strip } = await composer(ctx);
  env.write = () => { throw { code: "session_archived", request_id: steer_id }; };
  type("keep this guidance");
  enter();
  await settle();
  assert.equal(env.calls.filter(c => c.method === "steer_turn").length, 1);
  assert.match(strip.textContent, /session_archived/);
  assert.equal(draft.value, "keep this guidance");
  assert.equal(send.disabled, false);
});

test("a ticketed next turn refused as archived stays editable until the read-only view arrives", async ctx => {
  const { env, ui, type, enter, draft, send } = await composer(ctx, "zh");
  env.session.root.state = "completed";
  env.write = () => { throw { code: "session_archived", request_id: steer_id }; };
  ui.update();
  type("保留草稿");
  enter();
  await settle();
  assert.equal(env.calls.filter(c => c.method === "start_turn").length, 1);
  const panel = env.get("compose-stage");
  assert.match(panel.querySelector(".feedback").textContent, /session_archived/);
  assert.equal(panel.querySelector(".send-status").hidden, true);
  assert.equal(draft.value, "保留草稿");
  assert.ok(!draft.readOnly && !send.disabled);

  env.session.root.archived_at = new Date().toISOString();
  ui.update();
  assert.match(panel.textContent, /此会话已归档，请先恢复后再发送或编辑。/);
  assert.ok(draft.readOnly && send.disabled);
  assert.equal(draft.value, "保留草稿");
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
  const guidance = env.get("guidance");
  assert.equal(env.get("guidance-trigger").hidden, false);
  const verify = guidance.querySelectorAll("button").find(button => button.textContent === "Recheck");
  assert.ok(!verify.hidden && !verify.disabled);
  const before = env.calls.length;
  verify.click();
  await settle();
  assert.deepEqual(env.calls.slice(before).map(c => c.method), ["get_turn_steers"]);
  assert.equal(draft.value, "revision");
  assert.ok(send.disabled);
  assert.equal(env.calls.filter(c => c.method === "steer_turn").length, 1);
  assert.match(guidance.textContent, /Delivery unconfirmed/);
});

test("held guidance uses the original turn and restores verified text only after withdrawal, keeping attachments", async ctx => {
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
  const queue = env.get("guidance").querySelector(".steer-queue");
  assert.ok(queue.textContent.includes(old));
  assert.ok(!queue.textContent.includes("secret"));
  const withdrawn = Promise.withResolvers();
  env.write = () => withdrawn.promise;
  const take = queue.querySelectorAll("button").filter(b => !b.hidden && b.textContent === "Withdraw and edit");
  assert.equal(take.length, 1);
  take[0].click();
  await settle();
  assert.equal(draft.edits.input.value, "regular");
  assert.deepEqual(env.calls.filter(c => c.method === "withdraw_steer").map(c => c.params),
    [{ workspace: "project", tree_id, run_id: old, steer_id }]);
  withdrawn.resolve(null);
  await settle();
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

async function rootOutput(env) {
  const { RootOutput } = await source("output");
  return new RootOutput(env.session, { update() {} }, { pinHistory(run) { env.pinned = run; }, canHandoff: () => false }, {});
}

async function transcript(ctx) {
  const env = setup(ctx);
  const output = await rootOutput(env);
  const body = env.get("transcript");
  const viewport = env.get("output-scroll");
  const delta = (seq, text, fresh = true) => output.render({ seq: String(seq), type: "driver.event",
    at: "2026-01-01T00:00:00Z", payload: { run_id, event: { type: "delta", text } } }, fresh);
  env.read = params => turnPage(params, [wholeTurn()]);
  output.render();
  await settle();
  return { env, output, body, viewport, delta };
}

const epoch = Date.parse("2026-01-01T00:00:00Z");
const at = seconds => new Date(epoch + seconds * 1000).toISOString();
const admission = (seq = "1", id = run_id) => ({ seq, run_id: id, type: "run.started", at: at(0) });
function wholeTurn(fields = {}) {
  return {
    run_id, start_seq: "1", started_at: at(0), state: "running", source: "user", input: input("Question"),
    reply: [], notices: [], body_count: 0, body_pending: false,
    process: { item_count: 0, thinking_blocks: 0, tool_calls: 0, tool_progress: 0, tool_results: 0, issues: [] },
    ...fields,
  };
}
function turnPage({ tree_id, head_seq, run_id }, turns, has_more = false) {
  return { tree_id, head_seq, ...(run_id && { run_id }), turns, has_more, ...(has_more && { next_before_start_seq: turns[0].start_seq }) };
}
function terminalText(body) {
  return body.querySelector(".output-end").children.filter(node => node instanceof Text).map(node => node.data).join("");
}
function historyPage(params, records, first = params.head_seq) {
  const { tree_id, head_seq, run_id } = params;
  return { tree_id, head_seq, run_id, records, next_before_seq: first, next_after_seq: head_seq, has_more: false };
}

async function activity(ctx, language) {
  const env = setup(ctx, language);
  const { session, get, timers } = env;
  session.connection.negotiated.capabilities = ["core"];
  const output = await rootOutput(env);
  const viewport = get("output-scroll");
  const row = viewport.querySelector(".reply-activity");
  const summary = row.querySelector("summary");
  const label = summary.children.find(node => node.attributes.role === "status");
  const clock = summary.children.find(node => node.attributes.role === "timer");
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
  assert.deepEqual(viewport.children, [body, row]);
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
  assert.equal(label.textContent, "工具执行中 · read");
  env.paint();
  await settle();
  assert.equal(row.querySelector(".tool-count").textContent, "工具 1");
  driver("tool_end", { tool: "read", text: "error: unavailable" });
  assert.equal(label.textContent, "工具结果 · read");
  env.paint();
  await settle();
  assert.equal(row.querySelectorAll(".output-tools").length, 1);
  assert.equal(row.querySelector(".tool-failures").textContent, "失败 1");
  assert.ok(row.classList.contains("has-warning"));
  session.root.pending = [{ id: "1", task_id: "child", kind: "question" }];
  push("interaction.requested");
  assert.equal(label.textContent, "等待你处理");
  session.root.pending = [];
  push("interaction.answered");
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
  assert.equal(terminalText(body), "已取消");
  assert.match(body.querySelector(".turn-process").querySelector("summary").textContent, /用时 1:02:06/);
  assert.equal(row.querySelector(".output-tools"), null);
  assert.equal(body.querySelectorAll(".tool-failed").length, 1);
  await settle();
  assert.ok(row.querySelector(".tool-count").hidden && row.querySelector(".tool-failures").hidden);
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
  assert.equal(env.calls[0].method, "root_turns");
  const current = wholeTurn();
  current.process.item_count = current.process.tool_calls = 1;
  page.resolve(turnPage(env.calls[0].params, [current]));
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
  session.root.state = "completed";
  const next = "f".repeat(32);
  env.read = params => params.run_id ? historyPage(params, [{ ...admission("10", next), input: input("original") }]) : turnPage(params, []);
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
  env.read = params => params.run_id ? start.promise : turnPage(params, []);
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
  assert.equal(terminalText(body), "Completed · Output incomplete");
  start.resolve(historyPage(env.calls[1].params, [admission()]));
  await settle();
  assert.equal(terminalText(body), "Completed · Output incomplete · 02:20 elapsed");
  assert.equal(env.timers.size, 0);
  assert.ok(row.hidden);
  assert.equal(env.calls.length, 2);
});

test("older windows and pinned history suspend activity, returning live keeps the original clock", async ctx => {
  const { env, get, output, row, clock, body, viewport } = await activity(ctx);
  const old = "b".repeat(32);
  env.read = (params, method) => {
    assert.equal(method, "root_turns");
    const first = params.run_id ? 1 : params.before_start_seq ? Number(params.before_start_seq) - 2 : 8;
    const page = first === 8 ? wholeTurn({ start_seq: "8" })
      : wholeTurn({ run_id: params.run_id ?? first.toString().padStart(32, "0"), start_seq: String(first), state: "failed",
        end_seq: String(first + 1), ended_at: at(65) });
    return turnPage(params, [page], first > 2);
  };
  env.session.root.start_seq = "8";
  output.render();
  await settle();
  for (let i = 0; i < 3; i++) {
    viewport.scrollTop = 0;
    viewport.onkeydown({ key: "PageUp", target: viewport, preventDefault() {} });
    await settle();
  }
  assert.deepEqual(env.calls.map(c => c.params.before_start_seq), [undefined, "8", "6", "4"]);
  assert.ok(row.hidden);
  assert.equal(env.timers.size, 0);
  get("output-latest").click();
  await settle();
  assert.equal(clock.textContent, "01:53");
  output.readTurn(old);
  await settle();
  assert.equal(env.pinned, old);
  assert.ok(row.hidden);
  assert.equal(env.timers.size, 0);
  assert.equal(terminalText(body), "Failed · 01:05 elapsed");
  env.now = 130;
  get("output-latest").click();
  await settle();
  assert.equal(env.pinned, "");
  assert.equal(clock.textContent, "02:10");
  assert.equal(env.timers.size, 1);
});

test("disconnect invalidates pending timestamps and closing cancels ticks and paint", async ctx => {
  const { env, session, output, row, clock, push } = await activity(ctx);
  const start = Promise.withResolvers();
  env.read = params => params.run_id ? start.promise : turnPage(params, []);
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
    env.read = params => params.run_id ? start.promise : turnPage(params, []);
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
      env.read = params => turnPage(params, [wholeTurn({ started_at: at(110) })]);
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
  env.read = params => params.run_id ? historyPage(params, [admission("2")]) : turnPage(params, []);
  output.render();
  await settle();
  output.render();
  tick(153);
  assert.equal(clock.textContent, "Observed 00:40");
  session.root.state = "failed";
  push("run.finished");
  env.paint();
  assert.equal(terminalText(body), "Failed · Output incomplete");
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
  assert.equal(terminalText(body), "已完成 · 输出未补齐");
  assert.equal(env.calls.length, 0);
});

test("live deltas coalesce by paint without entrance animation or replacing earlier text", async ctx => {
  const { env, body, delta, viewport } = await transcript(ctx);
  const replacements = body.changes;
  delta(10, "A");
  delta(11, "B");
  assert.equal(env.frames.size, 1);
  assert.equal(body.querySelector(".output-body"), null);
  env.paint();
  const message = body.querySelector(".output-body").closest(".output-message");
  assert.ok(message.querySelector(".output-body"));
  assert.equal(message.textContent, "AB");
  assert.equal(message.classList.contains("motion-message"), false);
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
  assert.equal(body.querySelector(".output-body"), null);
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

function turnItem(type, text, seq = "2") {
  return { type, text, item_index: "0", first_seq: seq, last_seq: seq, at: at(1), offset: "0",
    text_bytes: String(Buffer.byteLength(text)) };
}

function completeTurn(fields = {}) {
  return wholeTurn({ state: "completed", end_seq: "9", ended_at: at(8), ...fields });
}

test("a completed turn without a text reply keeps its info icon separate from both text actions", async ctx => {
  const env = setup(ctx, "zh");
  env.session.root.state = "completed";
  env.read = params => turnPage(params, [completeTurn()]);
  const output = await rootOutput(env);
  output.render();
  await settle();
  const end = env.get("transcript").querySelector(".output-end");
  assert.equal(end.dataset.state, "completed");
  assert.deepEqual(end.querySelectorAll("button").map(button => [button.textContent, button.classList.contains("icon")]),
    [["", true], ["本轮 Diff", false], ["回滚到此轮前", false]]);
});

test("root_turns pages whole turns at a fixed head and restores evicted newer pages with the original cursor", async ctx => {
  const env = setup(ctx);
  const { HistoryWindow } = await source("history");
  const history = new HistoryWindow({ workspace: env.session.workspace, tree_id, head_seq: "20" });
  const reads = [];
  env.read = (params, method) => {
    assert.equal(method, "root_turns");
    const before = params.before_start_seq;
    reads.push(before);
    assert.deepEqual(params, { workspace: "project", tree_id, head_seq: "20", limit: 16, include_input: true,
      ...(before && { before_start_seq: before }) });
    const start = Number(before ?? "21") - 4;
    const turns = [start, start + 2].map(i => completeTurn({
      run_id: i.toString(16).padStart(32, "0"), start_seq: String(i), end_seq: String(i + 1),
    }));
    return turnPage(params, turns, start > 5);
  };
  for (const direction of ["first", "older", "older", "older"]) history.insert(direction, await history.read(direction, true));
  assert.deepEqual(history.turns.map(t => t.start.seq), ["5", "7", "9", "11", "13", "15"]);
  assert.ok(!history.older && history.newer);
  history.insert("newer", await history.read("newer", true));
  assert.deepEqual(history.turns.map(t => t.end.seq), ["10", "12", "14", "16", "18", "20"]);
  assert.ok(history.older && !history.newer);
  assert.deepEqual(reads, [undefined, "17", "13", "9", undefined]);
});

for (const broken of [false, true]) {
  test("root_turn_items " + (broken ? "rejects a byte gap without copying the excerpt" : "publishes Markdown only after the final UTF-8 fragment"), async ctx => {
    const env = setup(ctx);
    const output = await rootOutput(env);
    const body = env.get("transcript");
    const copied = [];
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: text => copied.push(text) } });
    ctx.after(() => { delete navigator.clipboard; });
    const prefix = "群星🌟", suffix = " **done**", raw = prefix + suffix;
    const offset = String(Buffer.byteLength(prefix));
    const tail = Promise.withResolvers();
    const item = turnItem("delta", raw);
    const part = { tree_id, head_seq: "9", run_id, start_seq: "1", section: "body" };
    Object.assign(env.session.root, { state: "completed", root_reply: { text: prefix, truncated: true } });
    env.read = (params, method) => {
      if (method === "root_turns") return turnPage(params, [completeTurn({ body_count: 1, body_pending: true })]);
      if (params.offset !== "0") return tail.promise;
      return { ...part, items: [{ ...item, text: prefix }], eof: false, next: { item_index: "0", offset } };
    };
    output.render();
    await settle();
    const copy = () => body.querySelector(".assistant-message").querySelector(".message-actions").querySelector("button");
    const query = { workspace: "project", tree_id, run_id, head_seq: "9", section: "body", item_index: "0", include_input: true };
    assert.deepEqual(env.calls.slice(1), ["0", offset].map(offset => ({ method: "root_turn_items", params: { ...query, offset } })));
    assert.ok(copy().hidden);
    await copy().onclick();
    assert.deepEqual(copied, []);
    tail.resolve({ ...part, items: [{ ...item, text: suffix, offset: broken ? String(prefix.length) : offset }], eof: true });
    await settle();
    assert.equal(copy().hidden, broken);
    await copy().onclick();
    assert.deepEqual(copied, broken ? [] : [raw]);
    assert.equal(!!body.querySelector(".output-excerpt"), broken);
    assert.equal(body.querySelector(".output-body").querySelector("strong")?.textContent, broken ? undefined : "done");
    assert.equal(terminalText(body), broken ? "Completed · Output incomplete · 00:08 elapsed" : "Completed · 00:08 elapsed");
  });
}

test("finishing collapses the live process once and late history preserves a manual reopen", async ctx => {
  const { env, output, body, session, row, driver, push } = await activity(ctx);
  const first = Promise.withResolvers(), process = Promise.withResolvers();
  env.read = (_, method) => method === "root_turns" ? first.promise : process.promise;
  output.render();
  row.open = true;
  driver("thinking", { text: "live thought" });
  env.paint();
  assert.ok(row.open);
  session.root.state = "completed";
  push("run.finished");
  env.paint();
  const fold = () => body.querySelector(".turn-process");
  assert.ok(row.hidden && !row.open);
  assert.equal(fold().open, false);
  fold().open = true;
  const prior = wholeTurn();
  prior.process.item_count = prior.process.thinking_blocks = 1;
  first.resolve(turnPage(env.calls[0].params, [prior]));
  await settle();
  assert.equal(fold().open, true);
  assert.equal(env.calls.at(-1).method, "root_turn_items");
  assert.equal(env.calls.at(-1).params.section, "process");
  process.resolve({ tree_id, run_id, head_seq: "9", start_seq: "1", section: "process", eof: true,
    items: [turnItem("thinking", "earlier thought")] });
  await settle();
  assert.ok(fold().open);
  assert.match(fold().textContent, /earlier thought.*live thought/);
  assert.equal(body.querySelectorAll(".turn-process").length, 1);
});

test("each workflow follow-up has its own disclosure independent of the process and user turn", async ctx => {
  const env = setup(ctx);
  const output = await rootOutput(env);
  const body = env.get("transcript");
  Object.assign(env.session.root, { state: "completed", start_seq: "7" });
  env.session.workflowTree = true;
  env.read = params => turnPage(params, [completeTurn({ run_id: "a".repeat(32), end_seq: "3" }),
    ...["4", "7"].map((start_seq, i) => {
      const follow = completeTurn({ start_seq, run_id: i ? run_id : "b".repeat(32), end_seq: i ? "9" : "6",
        source: "workflow_followup", body_count: 1, reply: [turnItem("delta", "follow " + i, i ? "8" : "5")] });
      delete follow.input;
      return follow;
    })]);
  output.render();
  await settle();
  const folds = () => body.querySelectorAll(".workflow-turn");
  assert.equal(body.querySelectorAll(".output-user").length, 1);
  assert.deepEqual(folds().map(node => node.open), [false, false]);
  assert.deepEqual(folds().map(node => node.querySelector(".workflow-reply").querySelector(".output-body").textContent), ["follow 0", "follow 1"]);
  folds()[0].open = true;
  env.session.connection.negotiated.capabilities = ["core"];
  output.render();
  assert.deepEqual(folds().map(node => node.open), [true, false]);
});


test("ordinary turns default to full access without tier buttons and a prior Plan or Work can continue", async ctx => {
  const { env, ui, editor, type, enter, send } = await composer(ctx);
  const { root } = env.session;
  root.state = "completed";
  ui.update();
  assert.equal(editor.querySelector(".mode-switch"), null);
  assert.equal(editor.querySelector(".mode-reason"), null);
  assert.equal(editor.querySelectorAll(".send").length, 1);
  const buttons = editor.querySelectorAll("button").map(b => b.textContent);
  assert.ok(buttons.includes("Role ▾") && buttons.includes("Subagents ▾"));
  assert.ok(!buttons.some(label => ["Plan", "Work", "Full"].includes(label)));
  env.write = () => { throw { code: "session_archived", request_id: steer_id }; };
  for (const tier of ["work", "plan"]) {
    const mode = tier === "plan" ? "plan" : "agent";
    Object.assign(root.selection, { permission_tier: tier, requested_mode: mode, effective_mode: mode,
      effective_permission: tier === "plan" ? 0 : 15 });
    ui.update();
    type("continue " + tier);
    assert.ok(!send.disabled);
    enter();
    await settle();
  }
  assert.deepEqual(env.calls.filter(c => c.method === "start_turn").map(c => c.params),
    ["work", "plan"].map(tier => ({ workspace: "project", session_id: tree_id, input: "continue " + tier, prompt_language: "en" })));

  const { nextTurn } = await source("turn");
  const session = { ...env.session, selectedTree: "", root: undefined };
  const edits = { input: { value: "start" } };
  assert.deepEqual(nextTurn(session, { edits }, false),
    { workspace: "project", input: "start", permission_tier: "full", mode: "agent" });
  const ack = session.connection.negotiated;
  ack.capabilities.push("profiles");
  const ref = { scope: "global", profile_id: "star", revision: "a".repeat(64) };
  const profile = { ref, workspace: session.workspace, ack, automatic: true };
  const overrides = { system_prompt: "Task only", subagent_model: "p/worker" };
  assert.deepEqual(nextTurn(session, { edits, profile, ...overrides }, false),
    { workspace: "project", input: "start", profile_ref: ref, ...overrides });
});

test("/rewind stays local, previews the turn diff and only applies an explicitly chosen scope", async ctx => {
  const { env, ui, type, enter, draft, send } = await composer(ctx);
  env.session.root.state = "completed";
  env.session.refreshRoots = () => {};
  const opened = [];
  env.session.openTree = id => opened.push(id);
  ui.update();
  const base = { workspace: "project", tree_id, head_seq: "9" };
  const target = { ...base, run_id };
  const token = "a".repeat(64);
  env.read = (params, method) => {
    if (method === "root_turns") return turnPage(params, [completeTurn()]);
    if (method === "turn_diff") return { diff: { kind: "git", entries: [
      { status: "modified", path: "src/example.ts", additions: 2, deletions: 1, entry_id: "one" },
    ] } };
    if (method === "rewind_preview") return { token, turn_count: 1, status: "conflict", path_count: 1, paths: ["src/example.ts"] };
    if (method === "rewind_apply") return { scope: "conversation", status: "applied", applied: 1 };
    assert.fail(method);
  };
  env.calls.length = 0;
  type("  /rewind ");
  assert.match(send.title, /Rewind/);
  enter();
  await settle();
  assert.equal(draft.value, "");
  const dialog = document.body.querySelector(".rewind-dialog");
  assert.ok(dialog.open);
  dialog.querySelector(".rewind-turn").click();
  await settle();
  assert.match(dialog.querySelector(".checkpoint-files").textContent, /src\/example.ts.*\+2 −1/);
  const radios = dialog.querySelectorAll("input");
  assert.deepEqual(radios.map(r => r.disabled), [true, false, true]);
  const confirm = dialog.querySelector(".danger-outline");
  assert.equal(confirm.disabled, true);
  assert.deepEqual(env.calls, [
    { method: "root_turns", params: { ...base, limit: 16, include_input: true } },
    { method: "turn_diff", params: { ...target, offset: 0 } },
    { method: "rewind_preview", params: target },
  ]);
  radios[1].onchange();
  confirm.click();
  confirm.click();
  await settle();
  assert.deepEqual(env.calls.slice(3), [{ method: "rewind_apply", params: { ...target, token, scope: "conversation" } }]);
  assert.deepEqual(opened, [tree_id]);
});

test("a cleaned worktree preserves a typed draft as read-only and blocks keyboard submission", async ctx => {
  const { env, ui, type, enter, send, draft } = await composer(ctx);
  env.session.root.state = "completed";
  ui.update();
  type("keep this text");
  assert.equal(send.disabled, false);
  env.session.worktreeCleaned = true;
  ui.update();
  const warning = env.get("compose-stage").querySelector(".cleaned-worktree");
  assert.ok(!warning.hidden && draft.readOnly && send.disabled);
  assert.match(warning.textContent, /History is read-only/);
  enter();
  await settle();
  assert.equal(draft.value, "keep this text");
  assert.ok(!env.calls.some(c => c.method === "start_turn" || c.method === "steer_turn"));
});

for (const decision of ["deny", "allow"]) {
  test("human gate " + decision + " binds the reviewed attempt and only sends feedback on denial", async ctx => {
    const env = setup(ctx);
    const { session, get, calls } = env;
    session.connection.negotiated.capabilities = ["core", "workflows"];
    session.admission = new Map([[tree_id, "1"]]);
    const item = { id: "6", task_id: tree_id, kind: "approval" };
    session.root.tree_state = [{ task_id: tree_id, parent_task_id: "", state: "running" }];
    session.root.pending = [item];
    const input = { node_id: "writer", attempt_no: 2, output_port: "proposal", input_port: "review",
      type_id: "markdown", modality: "text", bytes: 11, sha256: "b".repeat(64) };
    const gate = { node_id: "review", status: "waiting", admission_seq: "1", run_id, task_id: tree_id,
      interaction_id: item.id, inputs: [input] };
    const scope = { workspace: "project", tree_id, run_id, gate_id: gate.node_id, approval_id: item.id };
    const { createInteractions } = await source("interactions");
    const cards = createInteractions(session, { update() {} }, { reviewButton: () => undefined });
    env.read = (_, method) => {
      if (method === "get_interaction") return { ...item, tree_id, run_id, effects: 1, summary: "Review changes",
        lineage: [{ task_id: tree_id, admission_seq: "1" }] };
      if (method === "workflow_gate_preview") return { text: "An artifact",
        diff: { kind: "git", offset: 0, next_offset: 0, entries: [{ entry_id: "file", path: "notes.md",
          status: "modified", additions: 1, deletions: 0, binary: false, too_large: false }] } };
      if (method === "workflow_gate_answer") return { gate_id: gate.node_id, approval_id: item.id };
      assert.fail(method);
    };
    cards.update();
    cards.progress({ workspace: session.workspace, tree_id, state_seq: "9", instance_id: tree_id,
      state: { run_id, in_flight: gate.node_id }, nodes: new Map([[gate.node_id, gate]]),
      graph: { nodes: [{ node_id: gate.node_id, kind: "human_gate" }] } });
    await settle();
    const row = get("items");
    const review = row.querySelector(".gate-review");
    assert.ok(review, row.textContent);
    const preview = review.querySelector("button");
    assert.match(preview.textContent, /writer · #2 · proposal/);
    assert.deepEqual(calls.map(c => c.method), ["get_interaction"]);
    await preview.onclick();
    assert.deepEqual(calls[1], { method: "workflow_gate_preview", params: { ...scope, input, offset: 0 } });
    assert.equal(review.querySelector(".gate-text").textContent, "An artifact");
    assert.match(review.querySelector(".checkpoint-files").textContent, /notes\.md/);
    const answer = row.querySelector(decision === "deny" ? ".danger-outline" : ".success");
    const feedback = review.querySelector("textarea");
    if (decision === "deny") {
      feedback.value = "修".repeat(2731);
      answer.click();
      assert.match(row.textContent, /8 KiB/);
      assert.equal(calls.length, 2);
    }
    feedback.value = "  补充出处  ";
    answer.click();
    answer.click();
    await settle();
    assert.deepEqual(calls.slice(2), [{ method: "workflow_gate_answer",
      params: { ...scope, decision, ...(decision === "deny" && { feedback: "补充出处" }) } }]);
  });
}

test("core publishes page one immediately and a new conversation sends while the pin scan is pending", async ctx => {
  const env = setup(ctx);
  const { ThreadSession } = await source("session");
  const { createComposer } = await source("composer");
  globalThis.isTauri = true;
  ctx.after(() => { delete globalThis.isTauri; });
  const workspace = "C:\\project";
  const row = { tree_id, title: "First", head_seq: "9", updated_at: "2026-01-01T00:00:00Z", agent: "native", state: "completed" };
  const tail = Promise.withResolvers();
  const pages = [], writes = [];
  window.__TAURI_INTERNALS__ = { transformCallback: () => 1, async invoke(method, args) {
    const data = args.__TAURI_TO_IPC_KEY__?.() ?? args;
    if (method === "connection_state") return { status: "connected", negotiated: { ...env.session.connection.negotiated, capabilities: ["core"] } };
    if (method === "list_workspaces") return { workspaces: [], truncated: false };
    if (method === "list_sessions") {
      pages.push(data.params);
      return data.params.after_id ? tail.promise : { sessions: [row], truncated: true, next_after_id: tree_id };
    }
    if (method === "start_turn") {
      if (data.prepare) return steer_id;
      writes.push({ ticket: data.ticket, params: JSON.parse(data.params) });
      throw { code: "config_invalid", request_id: data.ticket };
    }
    throw new Error(method);
  } };
  const session = new ThreadSession(() => {}, () => {});
  await session.connect();
  session.openWorkspace(workspace);
  await settle();
  assert.deepEqual(pages, [{ workspace }, { workspace, after_id: tree_id }]);
  assert.deepEqual([...session.sessions.items.keys()], [tree_id]);
  assert.equal(session.sessions.busy, false);
  session.newThread();
  assert.equal(session.loading, false);
  const ui = createComposer(session, new Node("button"), new Node("button"));
  ui.update();
  const draft = env.get("compose-stage").querySelector("#draft");
  draft.value = "start now";
  draft.oninput();
  draft.onkeydown({ key: "Enter", ctrlKey: true, preventDefault() {} });
  await settle();
  assert.equal(writes.length, 1);
  assert.equal(writes[0].ticket, steer_id);
  assert.equal(writes[0].params.input, "start now");
  assert.equal(writes[0].params.workspace, workspace);
  assert.ok(!("session_id" in writes[0].params));
  tail.resolve({ sessions: [{ ...row, tree_id: run_id, pinned_at: row.updated_at }], truncated: false });
  await settle();
  assert.deepEqual([...session.sessions.items.keys()], [run_id, tree_id]);
  assert.equal(session.sessions.next, tree_id);
  assert.equal(writes.length, 1);
});
