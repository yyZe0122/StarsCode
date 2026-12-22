import assert from "node:assert/strict";
import { test } from "node:test";
import { source, menuItems } from "./test-bundle.mjs";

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
    this.target = target;
    target.notify = change => {
      if (target !== change.target && !options.subtree) return;
      if (change.type === "childList" ? !options.childList : !options.attributeFilter?.includes(change.attributeName)) return;
      if (!this.records.length) queueMicrotask(() => this.callback(this.records.splice(0)));
      this.records.push(change);
    };
  }
  disconnect() { delete this.target.notify; }
}
class Node {
  constructor(tag) { this.tagName = tag.toUpperCase(); }
  value = ""; className = ""; hidden = false; disabled = false; open = false;
  dataset = {}; attributes = {}; children = []; events = {}; style = {};
  scrollTop = 0; clientHeight = 100; scrollHeight = 100;
  changes = 0;
  get isConnected() { return !!this.root || !!this.parentElement?.isConnected; }
  get childElementCount() { return this.children.filter(node => node instanceof Node).length; }
  get firstChild() { return this.children[0]; }
  get firstElementChild() { return this.children.find(node => node instanceof Node); }
  get lastElementChild() { return this.children.findLast(node => node instanceof Node); }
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
  getAttribute(key) { return this.attributes[key]; }
  removeAttribute(key) { delete this.attributes[key]; }
  setCustomValidity() {}
  addEventListener(name, fn) { this.events[name] = fn; }
  dispatchEvent(event) { this["on" + event.type]?.(event); this.events[event.type]?.(event); }
  getClientRects() { return this.hidden || !this.isConnected ? [] : [{}]; }
  showModal() { this.open = true; }
  close() { this.open = false; this.onclose?.(); }
  removeEventListener(name) { delete this.events[name]; }
  focus() {
    const previous = document.activeElement;
    if (previous === this) return;
    document.activeElement = this;
    previous?.onblur?.();
    this.onfocus?.();
  }
  scrollIntoView(options) { this.scrolled = options; }
  click() { if (!this.disabled) this.onclick?.({ detail: 0, preventDefault() {} }); }
  matches(selector) {
    if (selector === ":popover-open") return this.open;
    if (selector === ":disabled") return this.disabled;
    if (selector === "details[data-fold]") return this.tagName === "DETAILS" && !!this.dataset.fold;
    if (selector === "[data-anchor]") return !!this.dataset.anchor;
    if (selector === ".task-actions[data-task-id]") return this.classList.contains("task-actions") && !!this.dataset.taskId;
    if (selector === "[data-reading]") return !!this.dataset.reading;
    if (selector === "details:not([open])") return this.tagName === "DETAILS" && !this.open;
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
  getBoundingClientRect() { return this.rect ?? { height: 0, top: 0, bottom: this.clientHeight, width: 100, left: 0, right: 100 }; }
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
  hidePopover() { this.onbeforetoggle?.({ newState: "closed" }); this.open = false; }
}
class Details extends Node {}
class OrderedList extends Node {}
function setup(ctx, language = "en") {
  let instance = 0;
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
    selectedTree: tree_id, generation: 1, workspace: "project", steeringGranted: true, caughtUp: true, subscribed: true, admission: new Map(),
    connection: { status: "connected", negotiated: ack }, currentAgent: "native", isRemoved: () => false, isArchived: () => false,
    confirmBinding(snapshot) {
      assert.equal(snapshot.run_id, this.root.run_id);
      this.bindingSeq = snapshot.binding_seq;
    } };
  const env = { session, calls, frames, timers, get, turn, reduced: false, read: () => env.turn, write: () => ({ steer_id, queued_seq: "4" }) };
  const globals = {
    innerWidth: 1920, innerHeight: 1080,
    document: Object.assign(new EventTarget(), { body: get("body"), getElementById: get, querySelector: key => key === "main" ? get("main") : key.startsWith("#") ? get(key.slice(1)) : null,
      createElement: element, createComment: () => new Node("#comment"),
      createElementNS: (_, tag) => element(tag), hidden: false }),
    window: Object.assign(new EventTarget(), {
      __STARSCODE_SYSTEM_LANGUAGE__: language,
      getSelection() { return null; },
      setTimeout: () => 1, clearTimeout() {},
      setInterval(fn, ms) { assert.equal(ms, 1000); const id = ++instance; timers.set(id, fn); return id; },
      clearInterval(id) { timers.delete(id); },
      __TAURI_INTERNALS__: { async invoke(method, args) {
        if (method === "task_history") {
          calls.push({ method, params: args.params });
          return env.read(args.params, method);
        }
        const data = args.__TAURI_TO_IPC_KEY__();
        if (data.prepare) return steer_id;
        const params = method === "cancel_task" ? data.params : JSON.parse(data.params);
        calls.push({ method, params });
        return data.ticket ? env.write(params, method) : env.read(params, method);
      } },
    }),
    HTMLButtonElement: Node, HTMLElement: Node, HTMLDetailsElement: Details, HTMLOListElement: OrderedList, Text, MutationObserver,
    Option: class extends Node { constructor(text, value) { super("option"); this.text = text; this.value = value; } },
    ResizeObserver: class {
      constructor(callback) { this.callback = callback; }
      observe(node) { if (node === get("output-scroll")) env.resizeOutput = this.callback; }
    },
    matchMedia: () => ({ matches: !env.reduced }),
    requestAnimationFrame: fn => { const id = ++instance; frames.set(id, fn); return id; },
    cancelAnimationFrame: id => frames.delete(id),
  };
  Object.assign(globalThis, globals);
  ctx.after(() => { for (const key of Object.keys(globals)) delete globalThis[key]; });
  get("main").dataset.panel = "agent";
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
  assert.ok(!editor.contains(ui.sharedContext));
  assert.ok(!env.get("turn-tools").contains(ui.sharedContext));
  return { ...env, env, ui, editor, draft, toggle: editor.querySelector(".steer-toggle"), send: editor.querySelector(".send"),
    strip: editor.querySelector(".steer-strip"), queue: env.get("guidance").querySelector(".steer-queue"),
    press(target) {
      const down = Object.assign(new Event("pointerdown"), { button: 0 });
      window.dispatchEvent(Object.defineProperty(down, "target", { value: target }));
      target.focus();
      ui.update();
      window.dispatchEvent(new Event("pointerup"));
    },
    type(value) { draft.value = value; draft.oninput(); },
    enter(event = {}) {
      let prevented = false;
      draft.events.keydown({ key: "Enter", preventDefault() { prevented = true; }, ...event });
      return prevented;
    } };
}

test("guidance and regular text move with the toggle, ignoring IME and late receipts while typing", async ctx => {
  const { env, editor, toggle, strip, draft, send, type, enter } = await composer(ctx, "zh");
  const idle = () => editor.classList.contains("idle-guidance");
  assert.equal(draft.attributes["aria-keyshortcuts"], "Enter");
  assert.equal(toggle.attributes["aria-controls"], draft.id);
  assert.equal(toggle.attributes["aria-label"], toggle.title);
  assert.equal(toggle.firstElementChild.tagName, "SVG");
  const stop = send.parentElement.querySelector(".stop");
  assert.ok(!stop.hidden && !stop.disabled && send.hidden);
  assert.equal(strip.hidden, false);
  const mode = strip.querySelector(".steer-mode");
  const hint = strip.querySelector("#steer-hint");
  assert.equal(mode.textContent, "引导");
  assert.equal(mode.attributes["aria-describedby"], hint.id);
  assert.equal(hint.attributes.role, "tooltip");
  assert.match(hint.textContent, /计费/);
  assert.ok(strip.querySelector(".steer-reason").hidden);
  assert.equal(send.attributes["aria-describedby"], "steer-hint");
  assert.equal(send.textContent, "");
  assert.equal(send.firstElementChild.tagName, "SVG");
  assert.ok(idle());
  draft.focus();
  assert.ok(!idle());
  draft.events.compositionstart();
  stop.focus();
  assert.ok(!idle());
  draft.events.compositionend();
  editor.events.compositionend();
  assert.ok(idle());
  draft.focus();
  type(" \n");
  stop.focus();
  assert.ok(!idle() && send.hidden);
  type("");
  assert.ok(idle());
  toggle.click();
  assert.equal(document.activeElement, draft);
  assert.equal(mode.textContent, "草稿");
  assert.match(hint.textContent, /不会自动发送/);
  const file = new File(["....ftypisom"], "draft.mp4", { type: "video/mp4" });
  draft.onpaste({ clipboardData: { items: [{ kind: "file", getAsFile: () => file }] }, preventDefault() {} });
  await settle();
  toggle.click();
  stop.focus();
  assert.equal(mode.textContent, "引导");
  assert.ok(editor.querySelector(".media-draft").hidden && !idle(), "the regular draft still owns an attachment");
  toggle.click();
  editor.querySelector(".image-remove").click();
  type("下一轮");
  assert.ok(toggle.classList.contains("info-dot"));
  assert.ok(send.disabled && send.hidden && !stop.hidden);
  toggle.click();
  assert.equal(draft.value, "下一轮");
  type("中".repeat(2731));
  assert.ok(send.disabled);
  type("本轮");
  assert.ok(!send.hidden && !send.disabled && !stop.hidden && !stop.disabled);
  draft.events.compositionstart();
  enter();
  draft.events.compositionend();
  for (const event of [{ isComposing: true }, { keyCode: 229 }, { shiftKey: true }, { ctrlKey: true }, { altKey: true }, { metaKey: true }]) {
    assert.equal(enter(event), false);
  }
  assert.equal(enter({ repeat: true }), true);
  assert.equal(env.calls.length, 1);
  const receipt = Promise.withResolvers();
  env.write = () => receipt.promise;
  assert.equal(enter(), true);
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

test("ordinary text survives a fresh instance but guidance and ephemeral sessions never touch draft storage", async ctx => {
  const { env, ui, type, toggle, draft } = await composer(ctx);
  const values = new Map();
  const reads = ctx.mock.fn(key => values.get(key) ?? null);
  const writes = ctx.mock.fn((key, value) => values.set(key, value));
  const remove = ctx.mock.fn(key => values.delete(key));
  const prior = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
  Object.defineProperty(globalThis, "localStorage", { configurable: true, value: { getItem: reads, setItem: writes, removeItem: remove } });
  ctx.after(() => {
    if (prior) Object.defineProperty(globalThis, "localStorage", prior);
    else delete globalThis.localStorage;
  });
  type("private guidance");
  assert.equal(ui.updateIdle(), false);
  const guidance = ui.updateCheckpoint().blockers;
  assert.deepEqual(guidance[0].target, { kind: "conversation", workspace: "project", tree: tree_id });
  assert.match(guidance[0].reason, /Guidance/);
  assert.doesNotMatch(JSON.stringify(guidance), /private guidance/);
  window.dispatchEvent(new Event("pagehide"));
  assert.equal(values.size, 0);
  toggle.click();
  type("regular ✨");
  const beforeIdle = [reads, writes, remove].map(fn => fn.mock.callCount());
  assert.equal(ui.updateIdle(), false);
  assert.deepEqual([reads, writes, remove].map(fn => fn.mock.callCount()), beforeIdle);
  assert.deepEqual(ui.updateCheckpoint().blockers, []);
  assert.equal(values.size, 1);
  window.dispatchEvent(new Event("pagehide"));
  assert.equal(values.size, 1);
  const [stored] = Object.values(JSON.parse([...values.values()][0]));
  assert.deepEqual(Object.keys(stored).sort(), ["text", "updatedAt"]);
  assert.equal(stored.text, "regular ✨");
  const { createDraftStore } = await source("draft-store");
  const store = createDraftStore(env.session);
  assert.equal(store.read("project", tree_id), "regular ✨");
  assert.equal(store.read("elsewhere", tree_id), "");
  assert.equal(store.read("project", ""), "");
  const accesses = () => [reads, writes, remove].map(fn => fn.mock.callCount());
  const before = accesses();
  const { connection } = env.session;
  env.session.connection = { ...connection, negotiated: { ...connection.negotiated, mode: "ephemeral" } };
  env.session.root.state = "completed";
  ui.update();
  assert.equal(draft.value, "");
  type("temporary");
  store.save("ephemeral", "project", tree_id, "temporary", true);
  assert.equal(store.read("project", tree_id), "");
  window.dispatchEvent(new Event("pagehide"));
  assert.deepEqual(accesses(), before);
  env.session.connection = connection;
  ui.update();
  assert.equal(draft.value, "regular ✨");
  const hidden = ui.updateCheckpoint().blockers;
  assert.match(hidden[0].reason, /only in this window/);
  assert.equal(hidden[0].target.mode, "ephemeral");
  assert.match(hidden[0].location, new RegExp(tree_id));
  assert.doesNotMatch(JSON.stringify(hidden), /temporary/);
  store.forgetTree(tree_id);
  assert.equal(values.size, 0);
});

test("successful continuation hides its routine receipt and keeps typing after submission", async ctx => {
  const { env, ui, type, enter, draft } = await composer(ctx);
  env.session.root.state = "completed";
  ui.update();
  const result = Promise.withResolvers();
  env.write = () => result.promise;
  type("first");
  enter();
  await settle();
  const status = env.get("compose-stage").querySelector(".send-status");
  assert.equal(status.hidden, false);
  assert.match(ui.updateCheckpoint().blockers[0].reason, /send or cancellation receipt/);
  type("second");
  result.resolve({ tree_id, run_id: steer_id });
  await settle();
  assert.equal(draft.value, "second");
  assert.equal(status.hidden, true);
  assert.equal(env.calls.filter(call => call.method === "start_turn").length, 1);
});

test("the update checkpoint never restores an unconfirmed submission as an unsent message, even after switching projects", async ctx => {
  const { env, type, enter, ui } = await composer(ctx);
  const prior = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
  const values = new Map();
  Object.defineProperty(globalThis, "localStorage", { configurable: true, value: {
    getItem: key => values.get(key) ?? null, setItem: (key, value) => values.set(key, value), removeItem: key => values.delete(key),
  } });
  ctx.after(() => {
    if (prior) Object.defineProperty(globalThis, "localStorage", prior);
    else delete globalThis.localStorage;
  });
  env.session.root.state = "completed";
  ui.update();
  env.write = () => { throw { code: "run_unresolved", request_id: steer_id }; };
  type("private submission");
  assert.deepEqual(ui.updateCheckpoint().blockers, []);
  assert.equal(values.size, 1);
  enter();
  await settle();
  env.session.workspace = "elsewhere";
  env.session.generation++;
  env.session.selectedTree = "";
  env.session.root = undefined;
  ui.update();
  const { blockers } = ui.updateCheckpoint();
  assert.ok(blockers.some(item => item.location.includes("project") && item.reason.includes("send or cancellation receipt")));
  assert.deepEqual(blockers[0].target, { kind: "conversation", workspace: "project", tree: tree_id });
  assert.doesNotMatch(JSON.stringify(blockers), /private submission/);
  assert.equal(values.size, 0);
  assert.equal(env.calls.filter(call => call.method === "start_turn").length, 1);
});

test("FIFO refresh retains expanded text and focus, billing appears once and claim wins over withdraw", async ctx => {
  const { env, ui, queue, strip, editor } = await composer(ctx);
  const other = { ...pending, state: "deferred", steer_id: "other", queued_seq: "6" };
  env.turn = { ...turn, mode: "queue", items: [pending, other] };
  ui.update(push);
  await settle();
  assert.equal(queue.children.length, 2);
  assert.equal(strip.querySelector(".steer-mode").textContent, "Queue");
  assert.ok(editor.classList.contains("idle-guidance"));
  const trigger = env.get("guidance-trigger");
  assert.equal(trigger.textContent, "2");
  assert.equal(trigger.attributes["aria-label"], trigger.title);
  assert.match(trigger.title, /Queued 2/);
  const panel = env.get("guidance-panel");
  panel.open = true;
  assert.match(strip.querySelector("#steer-hint").textContent, /charges/);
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
  const { env, ui, type, enter, draft, send, strip } = await composer(ctx);
  env.write = () => { throw { code: "run_unresolved", request_id: steer_id }; };
  type("initial");
  enter();
  await settle();
  type("revision");
  assert.match(ui.updateCheckpoint().blockers[0].reason, /guidance receipt/);
  assert.ok(send.disabled);
  assert.match(strip.textContent, new RegExp(steer_id));
  enter();
  env.turn = { ...turn, items: [{ ...pending, state: "unknown" }], mode: "disabled" };
  const guidance = env.get("guidance");
  assert.equal(env.get("guidance-trigger").hidden, false);
  const verify = guidance.querySelector(".steer-line").querySelectorAll("button").find(button => !button.hidden);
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
  const saved = [];
  const ui = createSteering(env.session, field, () => ui.render(draft), () => saved.push(draft.edits.input.value));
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
  const take = queue.querySelectorAll("button").filter(b => !b.hidden && b.classList.contains("quiet") && b.attributes["aria-label"]);
  assert.equal(take.length, 1);
  take[0].click();
  await settle();
  assert.equal(draft.edits.input.value, "regular");
  assert.deepEqual(env.calls.filter(c => c.method === "withdraw_steer").map(c => c.params),
    [{ workspace: "project", tree_id, run_id: old, steer_id }]);
  assert.deepEqual(saved, []);
  withdrawn.resolve(null);
  await settle();
  assert.equal(draft.edits.input.value, "regular\n" + pending.input.text);
  assert.deepEqual(saved, [draft.edits.input.value]);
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
  strip.querySelectorAll("button").filter(button => !button.hidden && button.classList.contains("quiet")).at(-1).click();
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

async function rootOutput(env, inspector = {}) {
  const { RootOutput, resizeConversation } = await source("output");
  env.resizeConversation = resizeConversation;
  return new RootOutput(env.session, { update() {} }, { pinHistory(run) { env.pinned = run; }, canHandoff: () => false }, inspector);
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

async function activity(ctx, language, start = rootOutput) {
  const env = setup(ctx, language);
  const { session, get, timers } = env;
  session.connection.negotiated.capabilities = ["core"];
  const output = await start(env);
  const viewport = get("output-scroll");
  const row = viewport.querySelector(".reply-activity");
  const summary = row.querySelector("summary");
  const label = summary.children.find(node => node.attributes.role === "status");
  const clock = summary.children.find(node => node.attributes.role === "timer");
  env.now = 113;
  ctx.mock.method(Date, "now", () => epoch + env.now * 1000);
  const push = (type, payload = {}, time = env.now) => {
    const root = session.root;
    root.head_seq = String(BigInt(root.head_seq) + 1n);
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

test("Codex previews stay outside the transcript, process and copied reply", async ctx => {
  const { ThreadProjection } = await source("projection");
  const { env, session, row, body, output, label } = await activity(ctx, "zh");
  const copied = [];
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: text => copied.push(text) } });
  ctx.after(() => { delete navigator.clipboard; });
  session.root.selection.driver = "codex";
  const projection = new ThreadProjection(session.root);
  const send = (type, payload) => {
    const frame = { type, payload: { run_id, ...payload }, seq: String(BigInt(session.root.head_seq) + 1n), at: at(1) };
    projection.apply(frame);
    session.root = projection.view;
    output.render(frame, true);
  };
  const preview = text => send("driver.event", { event: { type: "message_preview", text } });
  env.read = params => turnPage(params, [wholeTurn()]);
  output.render();
  await settle();
  const display = row.querySelector(".message-preview");
  preview("I'll dispatch");
  preview(" once...");
  send("driver.event", { run_id: "old", event: { type: "message_preview", text: "stale" } });
  send("driver.event", { event: { type: "message_preview", task_id: "child", text: "child" } });
  assert.equal(label.textContent, "临时预览");
  assert.equal(display.textContent, "I'll dispatch once...");
  assert.ok(!display.hidden);
  assert.doesNotMatch(body.textContent, /dispatch/);
  assert.equal(session.root.root_reply.text, "");
  preview();
  send("driver.event", { event: { type: "thinking", text: "I'll dispatch once..." } });
  preview("🙂".repeat(300) + "VIOLET-");
  assert.equal(Array.from(display.textContent).length, 256);
  assert.ok(display.textContent.endsWith("VIOLET-"));
  preview();
  send("driver.event", { event: { type: "delta", text: "VIOLET-65" } });
  env.paint();
  await settle();
  assert.ok(display.hidden);
  assert.equal(display.textContent, "");
  assert.equal(body.querySelectorAll(".process-thinking").length, 1);
  assert.equal(body.querySelectorAll(".assistant-message").length, 1);
  await body.querySelector(".assistant-message").querySelector("button").onclick();
  assert.deepEqual(copied, ["VIOLET-65"]);
  preview("cancelled text");
  send("run.finished", { state: "cancelled" });
  preview("late");
  assert.equal(session.root.messagePreview, undefined);
  assert.equal(display.textContent, "");
  assert.ok(row.hidden);
  session.generation++;
  session.root = null;
  output.render();
  assert.doesNotMatch(row.textContent + body.textContent, /cancelled text|late/);
});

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
  assert.equal(label.textContent, "工具调用 · 关联不确定 · 进度 · read");
  env.paint();
  await settle();
  assert.equal(row.querySelector(".tool-count").textContent, "工具调用 1");
  assert.equal(row.querySelector(".tool-count").querySelector("svg").getAttribute("aria-hidden"), "true");
  assert.match(row.querySelector("summary").title, /调用 1 · 进度 1 · 结果 0/);
  driver("tool_end", { tool: "read", text: "error: unavailable" });
  assert.equal(label.textContent, "工具调用 · 关联不确定 · 结果 · read");
  env.paint();
  await settle();
  assert.equal(body.querySelectorAll(".output-tools").length, 1);
  assert.equal(row.querySelector(".output-tools"), null);
  assert.equal(row.querySelector(".tool-failures").textContent, "失败 1");
  assert.ok(row.classList.contains("has-warning"));
  row.querySelector(".tool-failures").onclick({ preventDefault() {}, stopPropagation() {} });
  assert.ok(body.querySelector(".output-tools").open);
  assert.equal(document.activeElement, body.querySelector(".tool-failed"));
  assert.equal(document.activeElement.scrolled.block, "center");
  session.root.pending = [{ id: "1", task_id: "child", kind: "question" }];
  push("interaction.requested");
  assert.equal(label.textContent, "待处理");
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
  assert.equal(terminalText(body), "已取消 · 用时 1:02:06");
  assert.equal(body.querySelector(".turn-process"), null);
  assert.ok(body.querySelector(".output-tools").open);
  assert.equal(row.querySelector(".output-tools"), null);
  assert.equal(body.querySelectorAll(".tool-failed").length, 1);
  await settle();
  assert.ok(row.querySelector(".tool-count").hidden && row.querySelector(".tool-failures").hidden);
  assert.equal(row.querySelector("summary").title, "");
  assert.equal(env.calls.length, 0);
});

test("the transcript discloses only observed handoffs, matches receipts to turns and does not probe a history page", async ctx => {
  const env = setup(ctx);
  const { get, calls, session } = env;
  const { RootOutput, handoffHistory } = await source("output", 'export { handoffHistory } from "./handoff-history";');
  const old = "a".repeat(32), first = "b".repeat(32);
  const selection = { ...session.root.selection, provider: "p", backend_ref: "hidden-source" };
  const target = { ...selection, driver: "codex", provider: "c", model: "c/other", backend_ref: "hidden-target" };
  const receipt = { source: { seq: "1", selection }, target, base_seq: "7", bytes: 4, sha256: "a".repeat(64),
    confirmation_sha256: "b".repeat(64), effective_binding: { selection: target, seq: "9" }, state: "applied" };
  const previous = { ...receipt, base_seq: "3", effective_binding: { selection: target, seq: "5" },
    import: { mode: "local", result: { mode: "local", attempted: false, bytes: 4, sha256: "c".repeat(64) } } };
  Object.assign(session.root, { start_seq: "8", head_seq: "10", state: "completed", selection: target, handoff_state: "applied" });
  const output = new RootOutput(session, { update() {} }, { pinHistory() {}, canHandoff: () => false }, {});
  const history = handoffHistory.get(session);
  const turns = [[first, "1", "3"], [old, "4", "7"], [run_id, "8", "10"]].map(([run_id, start_seq, end_seq]) =>
    wholeTurn({ run_id, start_seq, state: "completed", end_seq, ended_at: at(18) }));
  env.read = (params, method) => method === "root_turns" ? turnPage(params, turns) : params.run_id === old ? previous : receipt;
  output.render();
  await settle();
  const markers = () => get("transcript").querySelectorAll(".turn-handoff");
  assert.deepEqual(calls.map(c => c.method), ["root_turns"]);
  assert.equal(markers().length, 1);
  const current = markers()[0];
  assert.match(current.textContent, /Handoff applied/);
  assert.ok(!current.open);
  current.open = true;
  await current.ontoggle();
  assert.deepEqual(calls.at(-1), { method: "get_turn_handoff", params: { tree_id, run_id } });
  assert.match(current.textContent, /p\/model → codex · c\/other/);
  assert.doesNotMatch(current.textContent, /hidden-source|hidden-target|Supplement|New backend/);
  history.submitted(run_id, receipt.confirmation_sha256, "resume");
  assert.match(current.textContent, /Supplement original thread/);
  history.usage({ run_id: old, start_seq: "4", handoff_state: "applied" });
  assert.equal(markers().length, 2);
  assert.equal(calls.length, 2);
  const past = markers()[0];
  past.open = true;
  await past.ontoggle();
  await past.ontoggle();
  assert.deepEqual(calls.slice(2), [{ method: "get_turn_handoff", params: { tree_id, run_id: old } }]);
  assert.match(past.textContent, /New backend thread.*Compacted locally/);
  history.usage({ run_id: first, start_seq: "1", handoff_state: "applied" });
  const mismatch = markers()[0];
  mismatch.open = true;
  await mismatch.ontoggle();
  assert.match(mismatch.textContent, /Could not verify/);
  assert.doesNotMatch(mismatch.textContent, /c\/other/);
  const before = calls.length;
  session.connection.negotiated.capabilities = [];
  output.render();
  assert.equal(markers().length, 0);
  await mismatch.ontoggle();
  assert.equal(calls.length, before);
});

test("takeover prefers the first history page and avoids replacing a newer phase", async ctx => {
  const { env, session, output, row, label, clock, push, driver } = await activity(ctx);
  const page = Promise.withResolvers();
  env.read = () => page.promise;
  session.root.handoff_state = "pending";
  output.render();
  assert.equal(label.textContent, "Handoff pending");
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

test("a question resizes the transcript before paint without losing the live tail or moving a reader", async ctx => {
  const { env, viewport, delta } = await transcript(ctx);
  viewport.scrollHeight = 400;
  let top = 300;
  Object.defineProperty(viewport, "scrollTop", {
    get: () => top,
    set: value => { top = Math.min(value, viewport.scrollHeight - viewport.clientHeight); },
  });
  viewport.onscroll();
  env.resizeOutput();
  viewport.clientHeight = 70;
  delta(10, "last line before the question");
  env.paint();
  assert.equal(viewport.scrollTop, 330);
  env.resizeOutput();
  viewport.clientHeight = 50;
  viewport.scrollTop = 170;
  viewport.onscroll();
  delta(11, "more");
  env.paint();
  env.resizeOutput();
  assert.equal(viewport.scrollTop, 170);
});

test("width changes keep the first visible Markdown line across window, dock and scroll events", async ctx => {
  const env = setup(ctx);
  const { get, session } = env;
  const viewport = get("output-scroll"), body = get("transcript");
  const output = await rootOutput(env);
  const text = Array.from({ length: 90 }, (_, i) => String(i + 1).padStart(3, "0") + "字".repeat(48)).join("\n");
  Object.assign(session.root, { state: "completed", start_seq: "4" });
  env.read = params => params.before_start_seq ? turnPage(params, [completeTurn({ run_id: "a".repeat(32), end_seq: "3" })])
    : turnPage(params, [completeTurn({ start_seq: "4", body_count: 1, reply: [turnItem("delta", text, "5")] })], true);
  output.render();
  await settle();
  const [question, message, end] = body.children;
  const lines = message.querySelectorAll(".md-line");
  assert.equal(lines.length, 90);
  let scroll = 0, reads = 0;
  Object.defineProperty(viewport, "scrollTop", {
    get: () => scroll,
    set: y => { scroll = Math.round(Math.max(0, Math.min(y, viewport.scrollHeight - viewport.clientHeight))); },
  });
  function layout(width, step, top = 60, prefix = 79) {
    viewport.rect = { width, top, bottom: top + viewport.clientHeight };
    body.rect = { width };
    viewport.scrollHeight = prefix + step * lines.length + 40;
    viewport.scrollTop = scroll; // The browser can clamp the old offset before notifying observers.
    const box = (y, height) => () => {
      reads++;
      return { top: top + y - scroll, bottom: top + y - scroll + height, height };
    };
    question.getBoundingClientRect = box(0, prefix);
    message.getBoundingClientRect = box(prefix, step * lines.length);
    end.getBoundingClientRect = box(prefix + step * lines.length, 40);
    lines.forEach((line, i) => { line.getBoundingClientRect = box(prefix + step * i, step); });
  }
  layout(920, 45);
  env.resizeOutput();
  assert.equal(scroll, viewport.scrollHeight - viewport.clientHeight);
  const focus = message.querySelector("button");
  focus.focus();
  const selected = lines[34].firstChild.firstChild;
  window.getSelection = () => ({ anchorNode: selected, setBaseAndExtent: assert.fail });
  reads = 0;
  viewport.scrollTop = 1609;
  viewport.onscroll();
  assert.ok(reads < 20, "manual scrolling should not scan the whole message");
  layout(799, 73, 60, 78);
  env.resizeOutput();
  assert.equal(scroll, 1609 + 951);
  const offset = i => lines[i].getBoundingClientRect().top - viewport.rect.top;
  assert.equal(offset(34), 0);
  layout(920, 45);
  env.resizeOutput();
  assert.equal(scroll, 1609);
  // A drag can produce a series of subpixel shifts but integral scroll positions.
  for (let i = 1; i <= 10; i++) {
    layout(920 - i, 45 + i / 100);
    env.resizeOutput();
    viewport.onscroll();
    assert.ok(Math.abs(offset(34)) <= 0.5);
  }
  // The media query can already have reflowed the page when the drawer reacts.
  layout(620, 88, 92);
  env.resizeConversation(() => layout(730, 80, 110));
  env.resizeOutput();
  assert.equal(offset(34), 0);
  viewport.scrollTop = 79 + 60 * 80 + 7;
  viewport.onscroll();
  layout(920, 45);
  viewport.onscroll();
  env.resizeOutput();
  assert.equal(offset(60), -7);
  assert.equal(document.activeElement, focus);
  assert.ok(body.contains(selected));
  viewport.scrollTop = 80;
  viewport.onscroll();
  env.resizeConversation(() => layout(710, 75, 60, 40));
  viewport.onscroll();
  assert.equal(scroll, 41);
  assert.equal(env.calls.length, 1, "position compensation must not page history");
  viewport.scrollTop = 0;
  viewport.onscroll();
  await settle();
  assert.equal(env.calls.at(-1).params.before_start_seq, "4");
  assert.equal(body.querySelectorAll(".output-end").length, 2);
});

test("manual scroll wins over a pending resize, while return and a fresh tree retire the old line", async ctx => {
  const { env, output, body, viewport, delta } = await transcript(ctx);
  delta(10, "Live");
  env.paint();
  const line = body.querySelector(".md-line");
  body.firstElementChild.rect = { top: -400, bottom: -300 };
  viewport.scrollHeight = 1000;
  body.rect = { width: 920 };
  env.resizeOutput();
  assert.equal(viewport.scrollTop, 1000);
  body.rect.width = 799;
  viewport.scrollTop = 240;
  viewport.onscroll();
  delta(11, " text");
  env.paint();
  env.resizeOutput();
  assert.equal(viewport.scrollTop, 240);
  assert.equal(line.textContent, "Live text");
  body.rect.width = 650;
  line.rect = { top: 120, bottom: 200 };
  env.resizeOutput();
  assert.equal(viewport.scrollTop, 360);
  env.get("output-latest").click();
  body.rect.width = 590;
  viewport.scrollHeight = 1400;
  env.resizeOutput();
  assert.equal(viewport.scrollTop, 1400);
  viewport.scrollTop = 330;
  line.rect = { top: 0, bottom: 80 };
  viewport.onscroll();
  env.session.generation++;
  env.session.root = null;
  output.render();
  line.getBoundingClientRect = assert.fail;
  body.rect.width = 920;
  env.resizeOutput();
  assert.equal(body.textContent, "");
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
  assert.equal(message.querySelector(".output-body").textContent, "AB");
  assert.ok(message.querySelector(".context-trigger").querySelector("svg"));
  assert.equal(message.querySelector(".context-trigger").getAttribute("aria-label"), "Message actions");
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
  assert.deepEqual(body.querySelectorAll(".output-body, .output-user").map(node => node.textContent),
    ["Question", "before", "Guidance<b>keep</b>", "after"]);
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

async function interactions(env) {
  const { createInteractions } = await source("interactions");
  return createInteractions(env.session, { update() {} }, {
    setPending(state) { env.pendingState = state; env.get("pending-view").hidden = state !== "open"; },
    reviewButton: () => undefined,
  });
}

function captureReceipts(env) {
  const invoke = window.__TAURI_INTERNALS__.invoke;
  window.__TAURI_INTERNALS__.invoke = async (method, args) => {
    if (method !== "get_command_receipt") return invoke(method, args);
    env.calls.push({ method, params: args.params });
    return { command_receipt: env.receipt };
  };
}

async function questionCards(ctx, requests, language = "en", env = setup(ctx, language)) {
  const { session, get, calls } = env;
  captureReceipts(env);
  session.admission = new Map();
  session.root.tree_state = [{ task_id: tree_id, parent_task_id: "" }];
  const cards = await interactions(env);
  const panel = get("pending-view"), items = get("items");
  env.write = () => null;
  env.read = ({ id }) => requests.find(q => q.id === id);
  for (const request of requests) {
    Object.assign(request, { tree_id, run_id, task_id: tree_id,
      lineage: [{ task_id: tree_id, admission_seq: "1" }] });
  }
  function publish(list) {
    session.root.pending = list.map(({ kind, task_id, id }) => ({ kind, task_id, id }));
    cards.update();
  }
  const row = () => items.children.find(item => !item.hidden);
  const editor = () => row().querySelector("textarea");
  const primary = () => row().querySelector(".primary");
  function choose(i) {
    const choices = row().querySelectorAll("input"), choice = choices[i];
    if (choice.type === "radio") choices.forEach(other => { other.checked = false; });
    choice.checked = !choice.checked;
    choice.click();
  }
  const key = (key, extras) => panel.onkeydown({ key, target: panel, preventDefault() {}, ...extras });
  const type = value => { editor().value = value; editor().oninput(); };
  const enter = extras => editor().events.keydown({ key: "Enter", preventDefault() {}, ...extras });
  const writes = () => calls.filter(c => c.method.startsWith("answer_") || c.method === "workflow_gate_answer");
  publish(requests);
  await settle();
  return { env, cards, panel, items, row, editor, primary, choose, key, type, enter, writes, publish };
}

const group = () => ({ kind: "question", id: "5", questions: [
  { key: "5.1", question: "First", multiple: false, options: [" A; ", "B"], descriptions: ["about A", "about B"], choice_only: true },
  { key: "5.2", question: "Second", multiple: true, answer_separator: ", ", options: [" B ", "A, C", "Z;"] },
  { key: "5.3", question: "Third", multiple: false, options: ["B", "Other (please specify)"] },
] });
const approval = () => ({ kind: "approval", id: "6", effects: 2, summary: "Approve?" });
const ask = () => ({ kind: "question", id: "7", question: "Separate", multiple: false });

test("mixed group edits are private, in order and submitted once, apart from a second question and an approval", async ctx => {
  const requests = [group(), approval(), ask()];
  const chat = await composer(ctx);
  const { env, panel, row, editor, primary, choose, type, enter, key, writes } = await questionCards(ctx, requests, "en", chat.env);
  assert.equal(document.activeElement, undefined);
  assert.ok(!panel.hidden && !panel.classList.contains("approval"));
  function pressPrimary() {
    chat.draft.focus();
    chat.press(primary());
    assert.ok(!chat.editor.classList.contains("idle-guidance"), "do not move the question before the click");
    primary().click();
    env.paint();
    assert.ok(chat.editor.classList.contains("idle-guidance"));
  }
  assert.equal(env.get("pending-summary").querySelector("strong").textContent, "Question #5");
  const progress = () => panel.querySelector(".question-progress").textContent;
  assert.equal(progress(), "1/3");
  assert.equal(panel.querySelector(".interaction-pager").children[1].textContent, "Request 1 / 2");
  assert.equal(editor(), null);
  assert.ok(row().querySelectorAll("input").every(i => !i.checked && i.type === "radio"));
  assert.match(row().textContent, /about A/);
  pressPrimary();
  assert.equal(progress(), "2/3");
  assert.ok(row().querySelectorAll("input").every(i => !i.checked && i.type === "checkbox"));
  choose(2);
  choose(0);
  type("typed over selection");
  enter();
  assert.equal(progress(), "3/3");
  choose(1);
  assert.equal(document.activeElement, editor());
  type(" typed; ,\n");
  pressPrimary();
  assert.equal(progress(), "1/3"); // Missing first answer.
  choose(0);
  assert.equal(progress(), "1/3"); // No jump across answered pages or unrelated requests.
  row().querySelector(".interaction-review").click();
  const recap = row().querySelector(".interaction-recap");
  assert.equal(recap.children.length, 3);
  assert.match(recap.textContent, /typed over selection/);
  recap.children[1].click();
  assert.equal(editor().value, "typed over selection");
  type("");
  choose(1);
  key("ArrowRight");
  const back = row().querySelector(".interaction-back");
  const actions = back.parentElement;
  const replace = actions.replaceChildren;
  actions.replaceChildren = function (...children) {
    assert.equal(this.contains(document.activeElement), false, "move focus before replacing the question controls");
    return replace.apply(this, children);
  };
  back.focus();
  back.click();
  actions.replaceChildren = replace;
  assert.deepEqual(row().querySelectorAll("input").map(i => i.checked), [true, true, true]);
  primary().click();
  assert.equal(primary().textContent, "Reply to 3");
  assert.equal(editor().value, " typed; ,\n");
  editor().events.compositionstart();
  enter();
  editor().events.compositionend();
  for (const event of [{ repeat: true }, { isComposing: true }, { keyCode: 229 }, { shiftKey: true }, { ctrlKey: true }, { altKey: true }, { metaKey: true }]) {
    enter(event);
  }
  key("Enter");
  assert.deepEqual(writes(), []);
  const send = primary();
  enter();
  send.click();
  await settle();
  assert.deepEqual(writes(), [{ method: "answer_question", params: {
    tree_id, task_id: tree_id, question_id: "5", answers: [
      { key: "5.1", answer: " A; " }, { key: "5.2", answer: " B , A, C, Z;" }, { key: "5.3", answer: " typed; ,\n" },
    ],
  } }]);
  assert.match(row().textContent, /Separate/);
  assert.equal(editor().value, "");
  type("single");
  enter();
  await settle();
  assert.equal(env.pendingState, "folded");
  assert.deepEqual(writes()[1].params, { tree_id, task_id: tree_id, question_id: "7", answer: "single" });
  assert.equal(writes().length, 2);
  env.get("inspect-pending").click();
  assert.ok(!panel.hidden && panel.classList.contains("approval"));
  key("Enter");
  assert.match(row().textContent, /Run commands/);
  row().querySelector(".danger-outline").click();
  await settle();
  assert.deepEqual(writes()[2], { method: "answer_approval", params: { tree_id, task_id: tree_id, approval_id: "6", decision: "deny" } });
});

test("manual answer bytes, folding and switching requests preserve independent drafts without implicit submission", async ctx => {
  const requests = [group(), ask()];
  const { env, panel, cards, primary, editor, type, enter, choose, writes, publish } = await questionCards(ctx, requests, "zh");
  const { get, session } = env;
  const ordinary = get("draft");
  ordinary.value = "ordinary";
  choose(1);
  assert.equal(panel.querySelector(".question-progress").textContent, "2/3");
  type("私密草稿");
  panel.querySelector(".interaction-pager").children.at(-1).click();
  type("字".repeat(2730) + "abc");
  assert.ok(primary().disabled);
  enter();
  type("\ud800");
  enter();
  assert.ok(primary().disabled);
  type("字".repeat(2730) + "ab");
  assert.ok(!primary().disabled);
  get("collapse-pending").click();
  publish([...requests]);
  assert.equal(env.pendingState, "folded");
  assert.equal(ordinary.value, "ordinary");
  get("inspect-pending").click();
  assert.equal(editor().value.length, 2732);
  panel.children.find(button => button.title === "关闭卡片，保留草稿").click();
  assert.equal(env.pendingState, "folded");
  get("inspect-pending").click();
  assert.equal(editor().value, "字".repeat(2730) + "ab");
  panel.querySelector(".interaction-pager").children[0].click();
  assert.equal(editor().value, "私密草稿");
  const root = session.root;
  session.generation++;
  session.root = undefined;
  cards.update();
  assert.ok(cards.updateBlockers().some(({ location }) => location.includes(tree_id)));
  assert.doesNotMatch(JSON.stringify(cards.updateBlockers()), /私密草稿/);
  session.root = root;
  cards.update();
  await settle();
  assert.equal(editor().value, "私密草稿");
  session.connection = { status: "connected", negotiated: { ...session.connection.negotiated, instance_id: run_id } };
  cards.update();
  await settle();
  assert.equal(editor(), null);
  primary().click();
  assert.equal(editor().value, "");
  assert.deepEqual(writes(), []);
});

test("a second click after auto-advance cannot activate the newly exposed reply", async ctx => {
  const request = group();
  request.questions = request.questions.slice(0, 2);
  const { panel, row, choose, primary, type, key, writes } = await questionCards(ctx, [request]);
  choose(0);
  assert.match(row().textContent, /Second/);
  type("字".repeat(2730) + "ab");
  key("ArrowLeft");
  key("ArrowRight");
  for (const detail of [1, 2]) {
    let cancelled = false, stopped = false;
    panel.events.click({ target: primary(), detail, preventDefault() { cancelled = true; }, stopPropagation() { stopped = true; } });
    assert.ok(cancelled && stopped);
  }
  assert.deepEqual(writes(), []);
  primary().click();
  await settle();
  assert.equal(Buffer.byteLength(writes()[0].params.answers[1].answer), 8192);
});

test("an unknown receipt stays locked through reconnect until an exact refusal and fresh item verification", async ctx => {
  const { env, cards, row, type, enter, editor, writes } = await questionCards(ctx, [ask()]);
  env.write = () => { throw { code: "storage_error", request_id: steer_id }; };
  type("private draft");
  enter();
  await settle();
  assert.equal(editor(), null);
  const { session, calls, get } = env;
  assert.doesNotMatch(get("interaction-receipts").textContent, /private draft/);
  assert.match(cards.updateBlockers()[0].reason, /verify unconfirmed responses/);
  const destination = cards.updateBlockers()[0].target;
  assert.equal(destination.kind, "receipts");
  assert.equal(destination.tree, tree_id);
  assert.ok(get("interaction-receipts").contains(destination.row()));
  const connection = session.connection;
  session.connection = { status: "disconnected" };
  cards.update();
  session.connection = { ...connection };
  cards.update();
  await settle();
  assert.equal(calls.filter(c => c.method === "get_interaction").length, 1);
  const retry = () => row().querySelector("button").click();
  for (const receipt of [{ state: "pending" }, { state: "unknown" },
    { state: "done", reply: JSON.stringify({ kind: "result", request_id: run_id, value: {} }) }]) {
    env.receipt = receipt;
    retry();
    await settle();
    assert.equal(editor(), null);
    assert.deepEqual(calls.at(-1), { method: "get_command_receipt",
      params: { method: "answer_question", origin_instance: tree_id, request_id: steer_id } });
  }
  env.receipt = { state: "done", reply: JSON.stringify({ kind: "error", request_id: steer_id, code: "invalid_answer" }) };
  retry();
  await settle();
  assert.equal(editor(), null);
  retry();
  await settle();
  assert.equal(calls.at(-1).method, "get_interaction");
  assert.equal(editor().value, "private draft");
  assert.equal(writes().length, 1);
  enter();
  await settle();
  env.receipt = { state: "done", reply: JSON.stringify({ kind: "result", request_id: steer_id, value: {} }) };
  retry();
  await settle();
  assert.equal(row(), undefined);
  assert.equal(writes().length, 2);
});

test("a cross-client answer during reservation prevents dispatch and a new request is never appended", async ctx => {
  const requests = [ask(), approval()];
  const { env, type, enter, writes, publish } = await questionCards(ctx, requests);
  type("secret");
  enter();
  publish([requests[1]]);
  await settle();
  assert.deepEqual(writes(), []);
  assert.equal(env.pendingState, "folded");
});

test("a consumed group stays retired when its receipt arrives after another request", async ctx => {
  const first = group(), other = ask();
  const { env, row, type, enter, choose, primary, writes, publish } = await questionCards(ctx, [first, other]);
  const response = Promise.withResolvers();
  env.write = () => response.promise;
  choose(0);
  choose(1);
  primary().click();
  type("last");
  enter();
  await settle();
  assert.equal(writes().length, 1);
  publish([other]);
  type("unrelated");
  response.resolve(null);
  await settle();
  assert.equal(row().querySelector("textarea").value, "unrelated");
  assert.equal(writes().length, 1);
});

test("single choices and multi-select separators preserve the original labels", async ctx => {
  const requests = [
    { ...ask(), id: "5", choice_only: true, options: [" a ", "Other (specify)"] },
    { ...ask(), id: "6", multiple: true, answer_separator: ", ", options: ["a, b", " c; "] },
    { ...ask(), multiple: true, options: ["a, b", " c; "] },
  ];
  const { panel, row, editor, primary, choose, key, writes } = await questionCards(ctx, requests);
  assert.equal(editor(), null);
  assert.equal(primary().disabled, true);
  const choices = row().querySelectorAll("input");
  choices[1].checked = true;
  key("2", { repeat: true });
  assert.equal(primary().disabled, true);
  key("2", { keyCode: 229 });
  assert.equal(primary().disabled, true);
  key("2");
  assert.equal(editor(), null);
  assert.deepEqual(writes(), []);
  assert.equal(primary().disabled, false);
  primary().click();
  await settle();
  for (let i = 0; i < 2; i++) {
    choose(1);
    choose(0);
    primary().click();
    await settle();
  }
  assert.deepEqual(writes().map(c => c.params.answer), ["Other (specify)", "a, b,  c; ", "a, b;  c; "]);
  assert.ok(panel.hidden);
});

test("approval ID and execution are distinct for tasks sharing a prefix along a path", async ctx => {
  const item = approval();
  const { env, publish, row, writes } = await questionCards(ctx, [item], "zh");
  const parent = "b".repeat(32), task_id = "bbbbbbbb" + "c".repeat(24);
  env.session.root.head_seq = "29";
  env.session.root.tree_state.push({ task_id: parent, parent_task_id: tree_id }, { task_id, parent_task_id: parent });
  Object.assign(item, { id: "29", task_id });
  item.lineage.push({ task_id: parent, admission_seq: "12" }, { task_id, admission_seq: "18" });
  publish([item]);
  await settle();
  assert.equal(env.get("pending-summary").title, "审批 #29 · 子任务 bbbbbbbb… · 执行 #18 · " + task_id);
  assert.match(row().textContent, /主任务 · 轮次起始 #1.*子任务 bbbbbbbb… · 执行 #12.*子任务 bbbbbbbb… · 执行 #18/);
  row().querySelector(".danger-outline").click();
  await settle();
  assert.deepEqual(writes(), [{ method: "answer_approval", params: { tree_id, task_id, approval_id: "29", decision: "deny" } }]);
});

test("revalidating a child lineage prevents restoring an old admission's draft", async ctx => {
  const child = "5".repeat(32), question = ask();
  const { env, cards, type, editor, writes, publish } = await questionCards(ctx, [question]);
  const { session } = env;
  session.root.tree_state.push({ task_id: child, parent_task_id: tree_id });
  question.task_id = child;
  question.lineage.push({ task_id: child, admission_seq: "3" });
  publish([question]);
  await settle();
  assert.match(env.get("pending-summary").title, /Question #7 · Subtask 55555555… · Execution #3/);
  type("original");
  session.generation++;
  question.lineage[1].admission_seq = "4";
  cards.update();
  await settle();
  assert.match(env.get("pending-summary").title, /Question #7 · Subtask 55555555… · Execution #4/);
  assert.equal(editor().value, "");
  session.admission.set(child, "3");
  type("changed");
  editor().events.keydown({ key: "Enter", preventDefault() {} });
  await settle();
  assert.deepEqual(writes(), []);
  assert.equal(editor(), null);
});

test("whole-turn cancellation still needs confirmation and verifies the original ticket before unlocking", async ctx => {
  const { env, get, editor, draft, press, ui } = await composer(ctx, "en");
  captureReceipts(env);
  const stop = editor.querySelector(".stop");
  const confirmation = get("turn-tools").querySelector(".cancel-run");
  const open = () => stop.onclick({ currentTarget: stop, detail: 1, timeStamp: 100 });
  const confirm = confirmation.querySelector(".danger");
  const writes = () => env.calls.filter(c => c.method === "cancel_run");
  press(draft);
  assert.ok(editor.classList.contains("idle-guidance"), "do not move the input under a pointer press");
  env.paint();
  assert.ok(document.activeElement === draft && !editor.classList.contains("idle-guidance"));
  press(stop);
  assert.ok(!editor.classList.contains("idle-guidance"), "keep Stop in place through the click");
  open();
  env.paint();
  assert.ok(editor.classList.contains("idle-guidance") && !stop.hidden && stop.disabled);
  assert.equal(confirmation.hidden, false);
  await confirm.onclick({ detail: 1, timeStamp: 200 });
  assert.equal(writes().length, 0);
  env.write = () => { throw { code: "storage_error", request_id: steer_id }; };
  await confirm.onclick({ detail: 1, timeStamp: 500 });
  assert.equal(confirmation.hidden, true);
  assert.equal(stop.disabled, true);
  assert.deepEqual(writes(), [{ method: "cancel_run", params: { tree_id, run_id } }]);
  const check = get("compose-stage").querySelectorAll("button").find(b => b.textContent === "Check cancellation receipt");
  env.receipt = { state: "pending" };
  await check.onclick();
  assert.equal(stop.disabled, true);
  assert.deepEqual(env.calls.at(-1), { method: "get_command_receipt",
    params: { method: "cancel_run", origin_instance: tree_id, request_id: steer_id } });
  env.receipt = { state: "done", reply: JSON.stringify({ kind: "error", request_id: steer_id, code: "run_busy" }) };
  await check.onclick();
  assert.equal(stop.disabled, false);
  assert.equal(writes().length, 1);
  open();
  const cancelling = confirm.onclick({ detail: 1, timeStamp: 500 });
  env.session.generation++;
  ui.update();
  await cancelling;
  assert.equal(writes().length, 1);
  assert.equal(stop.disabled, false);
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
  const cards = await interactions(env);
  cards.update();
  assert.equal(env.pendingState, "empty");
  const request = Promise.withResolvers();
  env.read = () => request.promise;
  env.session.root.pending = [{ id: "6", task_id: tree_id, kind: "approval" }];
  cards.update();
  assert.equal(env.pendingState, "open");
  const items = env.get("items");
  assert.equal(items.children.length, 1);
  assert.equal(env.calls.at(-1).method, "get_interaction");
  env.session.root.pending = [];
  cards.update();
  assert.equal(items.children.length, 0);
  request.resolve({ ...pending, summary: "stale" });
  await settle();
  assert.equal(items.children.length, 0);
  assert.equal(env.pendingState, "empty");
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

test("late process rows interleave with the body and live suffix once at the fixed head", async ctx => {
  const { env, output, body, row, driver } = await activity(ctx);
  const copied = [];
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: text => copied.push(text) } });
  ctx.after(() => { delete navigator.clipboard; });
  const turn = wholeTurn({
    body_count: 2, reply: [turnItem("delta", "before"), { ...turnItem("delta", "between", "6"), item_index: "1" }],
    process: { item_count: 4, tool_calls: 2, tool_progress: 1, tool_results: 1, thinking_blocks: 0,
      issues: [{ kind: "failed", count: 1, first_item_index: "2", first_seq: "5" }] },
  });
  const prefix = [
    { ...turnItem("tool_start", "", "3"), tool: "shell" },
    { ...turnItem("tool_progress", "partial", "4"), tool: "shell" },
    { ...turnItem("tool_end", "failed", "5"), tool: "shell", issues: ["failed"] },
    { ...turnItem("tool_start", "", "9"), tool: "web_search" },
  ].map((item, index) => ({ ...item, item_index: String(index) }));
  const pending = Promise.withResolvers();
  env.read = async (params, method) => {
    if (method === "root_turns") return turnPage(params, [turn]);
    await pending.promise;
    return { ...params, start_seq: "1", items: prefix.slice(Number(params.item_index)), eof: true };
  };
  output.render();
  await settle();
  const fold = () => body.querySelector(".turn-process");
  assert.equal(fold().open, false);
  assert.equal(fold().querySelector(".process-title").textContent, "Tool calls 2 · Progress 1 · Results 1");
  assert.equal(fold().querySelector("summary").title, "Execution · Tool calls 2 · Progress 1 · Results 1");
  assert.equal(fold().querySelector(".activity-breakdown"), null);
  assert.equal(env.calls.length, 1);
  output.render({ type: "driver.event", seq: "9", payload: { run_id, event: { type: "tool_start", tool: "web_search" } } }, true);
  driver("tool_end", { tool: "web_search", text: "completed" });
  env.paint();
  assert.equal(body.querySelectorAll(".output-tools").length, 1);
  assert.equal(row.querySelector(".tool-count").textContent, "Tool calls 2");
  body.querySelector(".output-tools").open = true;
  row.querySelector(".tool-failures").onclick({ preventDefault() {}, stopPropagation() {} });
  await settle();
  assert.equal(env.calls.at(-1).params.item_index, "2");
  driver("delta", { text: "after" });
  env.paint();
  pending.resolve();
  await settle();
  assert.deepEqual(env.calls.slice(1).map(({ params }) => [params.section, params.item_index, params.head_seq]),
    [["process", "2", "9"], ["process", "0", "9"]]);
  assert.deepEqual(body.querySelectorAll(".output-body, .output-tools").map(block =>
    block.querySelector(".tool-action")?.textContent ?? block.textContent),
  ["before", "Run command × 1", "between", "Search web × 1", "after"]);
  assert.equal(document.activeElement, body.querySelector(".tool-failed"));
  assert.ok(body.querySelector(".output-tools").open);
  assert.ok(body.querySelectorAll(".output-tools").at(-1).open);
  assert.equal(row.querySelector(".tool-count").textContent, "Tool calls 2");
  assert.equal(row.querySelector(".tool-failures").textContent, "Failed 1");
  assert.equal(body.querySelectorAll(".tool-completed").length, 1);
  await body.querySelector(".assistant-message").querySelector("button").onclick();
  assert.deepEqual(copied, ["beforebetweenafter"]);
  for (const open of [false, true]) {
    fold().open = open;
    fold().ontoggle();
    assert.equal(body.querySelectorAll(".output-tools").length, open ? 2 : 1);
    assert.ok(body.querySelectorAll(".output-tools").at(-1).open);
    assert.equal(row.querySelector(".tool-count").textContent, "Tool calls 2");
    assert.equal(env.calls.length, 3);
  }
});

test("progress-only history and active subtasks never become calls or estimated progress", async ctx => {
  const { env, output, session, row, body, label } = await activity(ctx, "zh");
  session.root.tree_state = ["completed", "waiting"].map((state, i) => ({ task_id: String(i), parent_task_id: tree_id, state }));
  const turn = wholeTurn();
  turn.process.item_count = turn.process.tool_progress = 3;
  env.read = params => turnPage(params, [turn]);
  output.render();
  await settle();
  const fold = body.querySelector(".turn-process");
  assert.equal(fold.querySelector(".process-title").textContent, "进度 3");
  assert.equal(fold.querySelector("summary").title, "执行过程 · 工具调用 0 · 进度 3 · 结果 0");
  assert.equal(row.querySelector(".tool-count").hidden, true);
  assert.equal(label.textContent, "执行中 · 子任务 · 已完成 1/2 · 活动 1");
  assert.equal(label.querySelector("svg").getAttribute("aria-hidden"), "true");
  assert.match(row.querySelector("summary").title, /子任务 · 已完成 1\/2 · 活动 1\n工具调用 0 · 进度 3 · 结果 0/);
  assert.equal(env.calls.length, 1);
});

test("the tree shortcut distinguishes totals, active children and failed starts and clears its hint on exit", async ctx => {
  const { get } = setup(ctx);
  const { renderTree } = await source("tree");
  const base = { tree_id, run_id, state: "running", pending: [], tree_state: [
    { task_id: tree_id, state: "running" },
    { task_id: "a", parent_task_id: tree_id, state: "completed" },
    { task_id: "b", parent_task_id: tree_id, state: "running" },
  ] };
  renderTree(base, null);
  const summary = get("subtask-summary");
  assert.equal(get("task-count").textContent, "2 subtasks");
  assert.equal(summary.title, "Open task tree · 2 subtasks this turn · 1 completed · 1 active · 1 running");
  assert.equal(summary.getAttribute("aria-label"), summary.title);
  const child = get("tasks").querySelectorAll(".task")[1];
  assert.equal(child.querySelector(".state").querySelector(".visual-label").textContent, "Completed");
  assert.match(child.querySelector("summary").title, /Completed/);
  const failure = { ...base, failedBeforeStart: new Set(["a"]), tree_state: base.tree_state.map(task =>
    task.task_id === "a" ? { ...task, state: "failed" } : task) };
  renderTree(failure, base);
  assert.equal(child.querySelector(".state").querySelector(".visual-label"), null);
  assert.equal(child.querySelector(".state").textContent, "Failed before start");
  assert.equal(summary.title, "Go to first failed subtask · 2 subtasks this turn · 0 completed · 1 active · 1 failed before start · 1 running");
  renderTree(null, failure);
  assert.equal(summary.hidden, true);
  assert.equal(summary.title, "");
  assert.equal(get("task-failed").textContent, "");
  assert.equal(get("task-total").title, "");
});

test("nested task progress counts this turn, distinguishes observed waits and replaces a resumed execution", async ctx => {
  const { get, session } = setup(ctx, "zh");
  const { renderTree, taskBranch, ThreadProjection } = await source("tree", 'export { ThreadProjection } from "./projection";');
  const [parent, approval, question, cold, first, second, third] = [..."abcdef0"].map(c => c.repeat(32));
  const projected = new ThreadProjection({ ...session.root, tree_state: [
    { task_id: tree_id, parent_task_id: "", state: "waiting" },
    { task_id: parent, parent_task_id: tree_id, state: "running" },
    ...[approval, question, cold].map(task_id => ({ task_id, parent_task_id: tree_id, state: "waiting" })),
  ], pending: [{ task_id: approval, kind: "approval", id: "7", summary: "private approval" },
    { task_id: question, kind: "question", id: "8", question: "private question" }] });
  const summary = get("subtask-summary");
  const apply = (seq, type, fields) => {
    const previous = projected.view;
    projected.apply({ type, seq: String(seq), payload: { run_id, ...fields } });
    renderTree(projected.view, previous, projected.admission);
  };
  const admit = (seq, task_id) => apply(seq, "task.admitted", { task_id, parent_task_id: parent, input: "private instruction" });
  renderTree(projected.view, null, projected.admission);
  assert.equal(taskBranch(tree_id).state.textContent, "等待中");
  assert.equal(taskBranch(cold).state.textContent, "等待中");
  assert.equal(taskBranch(approval).state.textContent, "待审批");
  assert.equal(taskBranch(question).label.getAttribute("aria-description"), "待回答");
  assert.doesNotMatch(summary.title, /等待子任务|排队|并行/);
  admit(10, first);
  admit(11, second);
  admit(12, third);
  assert.match(summary.title, /已准入 3/);
  assert.doesNotMatch(summary.title, /排队/);
  apply(13, "task.state", { task_id: parent, state: "waiting", children: [10, 11, 12] });
  assert.equal(taskBranch(parent).state.textContent, "等待子任务");
  assert.match(summary.title, /本轮 7 个子任务 · 已完成 0 · 活动 7 · 排队中 3 · 等待子任务 1 · 待审批 1 · 待回答 1 · 等待中 1/);
  assert.equal(summary.getAttribute("aria-label"), summary.title);
  assert.doesNotMatch(get("tasks").textContent + summary.title, /private/);
  apply(14, "driver.event", { event: { type: "task_start", task_id: first } });
  apply(15, "driver.event", { event: { type: "task_end", task_id: first, state: "completed" } });
  apply(16, "task.state", { task_id: second, state: "cancelled" });
  apply(17, "task.state", { task_id: third, state: "failed" });
  assert.match(summary.title, /定位首个失败子任务 · 本轮 7 个子任务 · 已完成 1 · 活动 4 · 启动前失败 1 · 已取消 1 · 排队中 1/);
  assert.equal(taskBranch(parent).state.textContent, "排队中");
  assert.equal(taskBranch(third).state.getAttribute("aria-label"), "子任务 00000000… · 执行 #12 · 启动前失败");
  apply(18, "task.state", { task_id: parent, state: "running" });
  admit(19, first);
  assert.match(summary.title, /本轮 7 个子任务 · 已完成 0 · 活动 5/);
  assert.equal(taskBranch(first).executionNumber.textContent, "执行 #19");
  apply(20, "run.finished", { state: "cancelled" });
  assert.match(summary.title, /本轮 7 个子任务 · 已完成 0 · 活动 0 · 启动前失败 1 · 已取消 6$/);
  apply(21, "run.started", { run_id: "9".repeat(32), selection: session.root.selection });
  assert.ok(summary.hidden);
  assert.equal(taskBranch(first), undefined);
  assert.equal(get("task-total").textContent, "");
});

test("cold task cancellation pins history, discards a stale lookup and never resends an uncertain write", async ctx => {
  const env = setup(ctx);
  const { session, get, calls } = env;
  const { renderTree, createTaskCancel } = await source("tree", 'export { createTaskCancel } from "./task-cancel";');
  const task_id = "b".repeat(32), target = { workspace: session.workspace, tree_id, task_id };
  const refresh = createTaskCancel(session);
  get("task-card").open = true;
  const show = head_seq => {
    const previous = session.root;
    session.root = { ...previous, head_seq, tree_state: [{ task_id: tree_id, parent_task_id: "", state: "waiting" },
      { task_id, parent_task_id: tree_id, state: "running" }] };
    renderTree(session.root, previous, session.admission);
    refresh();
    return get("tasks").querySelector(".task-cancel-open");
  };
  const pending = Promise.withResolvers();
  env.read = () => pending.promise;
  show("21").click();
  assert.deepEqual(calls, [{ method: "task_history", params: { ...target, head_seq: "21" } }]);
  session.admission.set(task_id, "28");
  show("29");
  pending.resolve({ ...target, head_seq: "21", records: [{ type: "task.admitted", run_id, seq: "18", admission_seq: "18" }] });
  await settle();
  assert.equal(calls.length, 1);

  session.generation++;
  session.admission.clear();
  env.read = query => query.before_seq
    ? { ...query, records: [{ type: "task.admitted", run_id, seq: "28", admission_seq: "28" }] }
    : { ...query, records: [], has_more: true, next_before_seq: "29" };
  env.write = () => { throw { code: "run_unresolved", request_id: steer_id }; };
  const cold = show("30");
  cold.click();
  await settle();
  assert.deepEqual(calls.slice(1), [
    { method: "task_history", params: { ...target, head_seq: "30" } },
    { method: "task_history", params: { ...target, head_seq: "30", before_seq: "29" } },
    { method: "cancel_task", params: { ...target, run_id, admission_seq: "28" } },
  ]);
  assert.ok(cold.disabled);
  assert.equal(refresh.updateBlockers().length, 1);
  session.generation++;
  show("31").click();
  await settle();
  assert.equal(calls.filter(c => c.method !== "task_history").length, 1);
  assert.ok(cold.disabled);
  assert.match(get("interaction-receipts").textContent, /Execution #28/);
  assert.equal(refresh.updateBlockers().length, 1);
});

test("subtree confirmation expires on readmission and cannot become a whole-turn stop", async ctx => {
  const { session, get, calls } = setup(ctx);
  const { renderTree, createTaskCancel } = await source("tree", 'export { createTaskCancel } from "./task-cancel";');
  const parent = "c".repeat(32), child = "d".repeat(32);
  const refresh = createTaskCancel(session);
  const tasks = get("tasks");
  get("task-card").open = true;
  const show = (head_seq, first, second) => {
    const previous = session.root;
    session.root = { ...previous, head_seq, tree_state: [
      { task_id: tree_id, parent_task_id: "", state: "waiting" },
      { task_id: parent, parent_task_id: tree_id, state: "waiting" },
      { task_id: child, parent_task_id: parent, state: "running" },
    ] };
    session.admission.set(parent, first).set(child, second);
    renderTree(session.root, previous, session.admission);
    refresh();
  };
  show("20", "12", "18");
  tasks.querySelector(".task-cancel-open").click();
  const card = tasks.querySelector(".task-cancel-card");
  assert.match(card.textContent, /Execution #12/);
  assert.equal(calls.length, 0);
  show("39", "32", "35");
  assert.ok(!card.isConnected);
  card.querySelector(".danger").click();
  await settle();
  assert.equal(calls.length, 0);
  tasks.querySelector(".task-cancel-open").click();
  assert.match(card.textContent, /Execution #32/);
  card.querySelector(".danger").click();
  await settle();
  assert.deepEqual(calls, [{ method: "cancel_task", params: {
    workspace: session.workspace, tree_id, run_id, task_id: parent, admission_seq: "32",
  } }]);
});

test("a late cancellation receipt stays on the original execution after a same-prefix child resumes", async ctx => {
  const env = setup(ctx);
  const { session, get, calls } = env;
  const { renderTree, createTaskCancel } = await source("tree", 'export { createTaskCancel } from "./task-cancel";');
  const parent = "b".repeat(32), task_id = "bbbbbbbb" + "c".repeat(24);
  const root = session.root;
  root.head_seq = "29";
  root.tree_state = [{ task_id: tree_id, parent_task_id: "", state: "running" },
    { task_id: parent, parent_task_id: tree_id, state: "waiting" }, { task_id, parent_task_id: parent, state: "running" }];
  session.admission.set(parent, "12").set(task_id, "18");
  get("task-card").open = true;
  const cancel = createTaskCancel(session);
  renderTree(root, null, session.admission);
  cancel();
  const [ancestor, button] = get("tasks").querySelectorAll(".task-cancel-open");
  assert.equal(ancestor.title, "Cancel this execution · Subtask bbbbbbbb… · Execution #12 · " + parent);
  assert.equal(button.title, "Cancel this execution · Subtask bbbbbbbb… · Execution #18 · " + task_id);
  const late = Promise.withResolvers();
  env.write = () => late.promise;
  button.click();
  await settle();
  const params = { workspace: session.workspace, tree_id, task_id, admission_seq: "18" };
  assert.deepEqual(calls, [{ method: "cancel_task", params: { ...params, run_id } }]);
  const next = session.root = { ...root, head_seq: "34", tree_state: [...root.tree_state] };
  session.admission.set(task_id, "32");
  renderTree(next, root, session.admission);
  cancel();
  late.reject({ code: "run_unresolved", request_id: steer_id });
  await settle();
  const note = get("interaction-receipts").querySelector(".task-cancel-notice");
  assert.equal(note.querySelector("summary").textContent, "Subtask bbbbbbbb… · Execution #18");
  assert.ok(note.textContent.includes(task_id));
  assert.equal(button.disabled, false);
  assert.match(button.title, /Execution #32/);
  env.read = query => ({ ...query, records: [{ type: "task_end", run_id, admission_seq: "18", seq: "30" }] });
  note.querySelector("button").click();
  await settle();
  assert.deepEqual(calls.at(-1), { method: "task_history", params: { ...params, head_seq: "34" } });
  assert.match(note.textContent, /As of #34 · Ended/);
});

test("retired process reads cannot publish into a new visit to the same session", async ctx => {
  const { env, output, body, session } = await activity(ctx);
  const pending = Promise.withResolvers();
  const turn = wholeTurn();
  turn.process.item_count = turn.process.tool_results = 1;
  env.read = (params, method) => method === "root_turns" ? turnPage(params, [turn]) : pending.promise;
  output.render();
  await settle();
  const fold = body.querySelector(".turn-process");
  fold.open = true;
  fold.ontoggle();
  await settle();
  assert.equal(env.calls.at(-1).method, "root_turn_items");
  for (const id of ["4".repeat(32), tree_id]) {
    session.generation++;
    session.selectedTree = session.root.tree_id = id;
    output.render();
    await settle();
  }
  pending.resolve({ tree_id, run_id, head_seq: "9", start_seq: "1", section: "process", eof: true,
    items: [{ ...turnItem("tool_end", "old result"), tool: "shell" }] });
  await settle();
  assert.equal(body.querySelector(".turn-process").open, false);
  assert.equal(body.querySelector(".output-tools"), null);
  assert.equal(env.calls.filter(call => call.method === "root_turn_items").length, 1);
});

test("inline subtasks use the public admission, current status and original call for history", async ctx => {
  const { env, output, session, body, push, driver, get } = await activity(ctx, "en", async ({ session, get }) => {
    const { RootOutput, createTaskHistory } = await source("output", 'export { createTaskHistory } from "./task-history";');
    get("inspector").append(new Node("h2"), get("tasks"));
    get("task-card").append(new Node("summary"), get("inspector"));
    createTaskHistory(session).update();
    return new RootOutput(session, { update() {} }, { pinHistory() {}, canHandoff: () => false },
      { showTree() { get("task-card").open = true; } });
  });
  const task_id = "b".repeat(32), parent_task_id = tree_id;
  const state = state => { session.root.tree_state = [{ task_id, parent_task_id, state }]; };
  const child = () => body.querySelector(".task-activity");
  env.read = (params, method) => method === "root_turns" ? turnPage(params, [wholeTurn()])
    : { ...params, records: [], has_more: false, next_before_seq: "11", next_after_seq: params.head_seq };
  output.render();
  await settle();
  driver("tool_start", { tool: "shell" });
  state("admitted");
  session.admission.set(task_id, "11");
  session.root.taskDrivers = new Map([[task_id, "codex"]]);
  push("task.admitted", { task_id, parent_task_id, input: { text: "private delegation" },
    selection: { role: "Reviewer", model: "provider/model", backend_ref: "secret" } }, 100);
  driver("tool_start", { tool: "shell" });
  driver("delta", { task_id, text: "private reply" });
  env.paint();
  const first = child();
  assert.deepEqual(body.querySelectorAll(".output-tools, .task-activity").map(item => item === first ? "task" : "tool"),
    ["tool", "task", "tool"]);
  assert.equal(first.querySelector("strong").textContent, "Subtask bbbbbbbb…");
  assert.equal(first.querySelector(".task-snippet").textContent, "Execution #11 · Reviewer · Codex · provider/model");
  const graph = (fields = {}, target = {}) => ({ instance_id: tree_id, tree_id, workspace: session.workspace, ...target,
    nodes: new Map([["review", { node_id: "review", run_id, task_id, admission_seq: "11", ...fields }]]) });
  output.workflowTasks(graph());
  assert.equal(first.querySelector("strong").textContent, "Subtask bbbbbbbb…");
  assert.equal(first.querySelector(".task-snippet").textContent, "Execution #11 · review · Reviewer · Codex · provider/model");
  for (const stale of [graph({ admission_seq: "8" }), graph({ run_id: tree_id }), graph({}, { workspace: "other" }),
    graph({}, { tree_id: run_id }), graph({}, { instance_id: run_id }), undefined]) {
    output.workflowTasks(graph());
    output.workflowTasks(stale);
    assert.equal(first.querySelector("strong").textContent, "Subtask bbbbbbbb…");
    assert.equal(first.querySelector(".task-snippet").textContent, "Execution #11 · Reviewer · Codex · provider/model");
  }
  assert.ok(!(first.textContent + first.title).includes(task_id));
  assert.equal(first.querySelector("time").dateTime, at(100));
  state("waiting");
  session.root.pending = [{ task_id, id: "14", kind: "approval" }];
  push("interaction.requested", { task_id });
  assert.equal(first.querySelector(".state").textContent, "Pending approval");
  session.root.pending = [];
  state("completed");
  push("driver.event", { event: { type: "task_end", task_id, state: "completed", text: "private result" } }, 473);
  assert.equal(first.querySelector("time").textContent, "06:13");
  assert.equal(first.querySelector(".state").textContent, "Completed");
  assert.equal(first.querySelector(".state").querySelector(".visual-label").textContent, "Completed");
  assert.equal(first.querySelector(".state").querySelector("svg").getAttribute("aria-hidden"), "true");
  assert.match(first.title, /Completed · 06:13/);
  assert.equal(first.getAttribute("aria-label"), first.title);
  assert.doesNotMatch(body.textContent + first.title, /private|secret/);
  assert.equal(env.calls.length, 1);
  first.click();
  await settle();
  assert.equal(get("task-card").open, true);
  assert.deepEqual(env.calls.at(-1), { method: "task_history", params: {
    workspace: session.workspace, tree_id, head_seq: "15", task_id, admission_seq: "11", after_seq: "10",
  } });
  state("admitted");
  session.root.taskDrivers.clear();
  session.admission.set(task_id, "16");
  push("task.admitted", { task_id, parent_task_id, selection: { role: "explore" } }, 500);
  state("failed");
  session.root.failedBeforeStart = new Set([task_id]);
  push("task.state", { task_id, state: "failed" }, 501);
  env.paint();
  assert.equal(body.querySelectorAll(".task-activity").length, 1);
  assert.notEqual(child(), first);
  assert.equal(child().querySelector("strong").textContent, "Subtask bbbbbbbb…");
  assert.equal(child().querySelector(".task-snippet").textContent, "Execution #16 · Explore");
  assert.match(get("inspector").textContent, /Subtask bbbbbbbb… · Execution #11 · As of #15/);
  assert.equal(child().querySelector(".state").textContent, "Failed before start");
  assert.equal(child().querySelector(".state").querySelector(".visual-label"), null);
  assert.equal(child().querySelector("time").textContent, "00:01");
  assert.doesNotMatch(child().textContent, /Reviewer|provider|Codex/);
  first.click();
  assert.equal(env.calls.length, 2);
});

test("a subtask admitted between coalesced text updates stays between them through finish", async ctx => {
  const { env, output, session, body, driver, push } = await activity(ctx);
  env.read = params => turnPage(params, [wholeTurn()]);
  output.render();
  await settle();
  driver("delta", { text: "first" });
  env.paint();
  const task_id = "c".repeat(32);
  session.admission.set(task_id, "11");
  session.root.tree_state = [{ task_id, parent_task_id: tree_id, state: "admitted" }];
  push("task.admitted", { task_id, parent_task_id: tree_id });
  driver("delta", { text: "sec" });
  env.paint();
  driver("delta", { text: "ond" });
  env.paint();
  const order = () => body.querySelectorAll(".output-body, .task-activity")
    .map(node => node.querySelector("strong")?.textContent ?? node.textContent);
  assert.deepEqual(order(), ["first", "Subtask cccccccc…", "second"]);
  session.root.state = "cancelled";
  session.root.tree_state = [{ task_id, parent_task_id: tree_id, state: "cancelled" }];
  push("run.finished", { state: "cancelled" });
  env.paint();
  assert.deepEqual(order(), ["first", "Subtask cccccccc…", "second"]);
  assert.equal(body.querySelector(".task-activity").querySelector(".state").textContent, "Cancelled");
});

test("a backward selection survives a redraw only while the same visible text is present", async ctx => {
  const { env, output, session, body, driver, push } = await activity(ctx);
  env.read = params => turnPage(params, [wholeTurn()]);
  output.render();
  await settle();
  driver("delta", { text: "Select this" });
  env.paint();
  const current = () => body.querySelector(".output-body").querySelector("p").firstChild;
  const original = current();
  const restore = ctx.mock.fn();
  const selection = { rangeCount: 1, anchorNode: original, anchorOffset: 11, isCollapsed: false, setBaseAndExtent: restore,
    getRangeAt: () => ({ commonAncestorContainer: original, startContainer: original, startOffset: 7,
      endContainer: original, endOffset: 11, toString: () => "this" }) };
  window.getSelection = () => selection;
  globalThis.NodeFilter = { SHOW_TEXT: 4 };
  ctx.after(() => { delete globalThis.NodeFilter; });
  document.createTreeWalker = entry => {
    let node = entry.querySelector("p").firstChild;
    return { nextNode() { const first = node; node = null; return first; } };
  };
  document.createRange = () => ({
    start: 0, selectNodeContents() {},
    setStart(node, offset) { this.start = offset; },
    setEnd(node, offset) { this.node = node; this.end = offset; },
    toString() { return this.node.data.slice(this.start, this.end); },
  });
  session.root.state = "completed";
  push("run.finished", { state: "completed" });
  env.paint();
  const selected = current();
  assert.notEqual(selected, original);
  assert.deepEqual(restore.mock.calls[0].arguments, [selected, 11, selected, 7]);
  selection.anchorNode = selected;
  selection.getRangeAt = () => ({ commonAncestorContainer: selected, startContainer: selected, startOffset: 7,
    endContainer: selected, endOffset: 11, toString: () => "that" });
  session.caughtUp = false;
  session.connection.negotiated.capabilities.push("media");
  output.render();
  assert.notEqual(current(), selected);
  assert.equal(restore.mock.callCount(), 1);
});

test("cold subtask snapshots and child links omit unconfirmed clocks, results and instructions", async ctx => {
  const { env, output, session, body, push } = await activity(ctx, "zh");
  const task_id = "a".repeat(32);
  session.root.tree_state = [{ task_id, parent_task_id: tree_id, state: "running" }];
  env.read = params => turnPage(params, [wholeTurn()]);
  output.render();
  await settle();
  const task = body.querySelector(".task-activity");
  assert.equal(task.querySelector("time"), null);
  assert.equal(task.querySelector("strong").textContent, "子任务 aaaaaaaa…");
  assert.equal(task.querySelector(".task-snippet").textContent, "");
  assert.ok(!(task.textContent + task.title).includes(task_id));
  assert.match(task.title, /历次执行/);
  assert.doesNotMatch(task.title, /执行 #/);
  assert.equal(task.querySelector(".state").textContent, "运行中");
  assert.equal(env.calls.length, 1);
  const notice = { admission_seq: "8", source: "profile", steps: [
    { driver: "native", model: "a/first", effort: "", reason: "rate_limited" },
    { driver: "native", model: "a/second", effort: "", reason: "selected" },
  ] };
  session.root.candidates = new Map([[task_id, notice]]);
  push("candidate.switched", { task_id });
  env.paint();
  assert.match(task.title, /历次执行 · 子任务 aaaaaaaa… · 执行 #8/);
  assert.equal(session.admission.has(task_id), false);
  const { renderTree, taskBranch } = await source("tree");
  renderTree({ ...session.root, tree_state: [{ task_id: tree_id, state: "waiting" }, ...session.root.tree_state] }, null, session.admission);
  assert.equal(taskBranch(task_id).executionNumber.textContent, "执行 #8");
  assert.equal(taskBranch(task_id).history.dataset.admission, "");
  const nested = "a".repeat(8) + "b".repeat(24);
  session.root.tree_state = [...session.root.tree_state, { task_id: nested, parent_task_id: task_id, state: "waiting" }];
  session.admission.set(task_id, "8").set(nested, "9");
  push("interaction.requested", { task_id: nested });
  env.paint();
  assert.match(task.title, /本次执行 · 子任务 aaaaaaaa… · 执行 #8/);
  assert.match(body.querySelectorAll(".task-activity")[1].title, /本次执行 · 子任务 aaaaaaaa… · 执行 #9/);
  const { taskRows } = await source("task-history-rows");
  const visit = ctx.mock.fn();
  const child = { task_id, admission_seq: "8" };
  const rows = taskRows("project", { tree_id, task_id: tree_id, admission_seq: "1", head_seq: "9",
    records: [{ type: "child.admitted", seq: "8", at: at(20), run_id, admission_seq: "1", child }] },
  () => true, assert.fail, visit);
  const link = rows.querySelector(".task-child");
  assert.equal(link.querySelector("time").dateTime, at(20));
  assert.equal(link.querySelector("strong").textContent, "子任务 aaaaaaaa… · 执行 #8");
  assert.ok(!(link.textContent + link.title).includes(task_id));
  assert.doesNotMatch(link.title, /执行 #1/);
  assert.equal(link.querySelector(".state"), null);
  link.click();
  assert.deepEqual(visit.mock.calls[0].arguments[0], { ...child, run_id });
});

test("numbered calls keep reverse results and every event anchor in order when folding the same tool", async ctx => {
  const { env, output, body, row, driver, label } = await activity(ctx, "zh");
  env.session.connection.negotiated.tool_call_sequences = true;
  env.read = params => turnPage(params, [wholeTurn()]);
  output.render();
  await settle();
  const event = (type, tool_call_seq, text) => driver(type, { tool: "read", tool_call_seq, text });
  event("tool_start", "10", "private input");
  event("tool_start", "11", "private input");
  event("tool_progress", "10", "读取中");
  event("tool_end", "11", "completed");
  event("tool_end", "10", "failed");
  event("tool_start", "15", "private input");
  env.paint();
  await settle();
  const groups = body.querySelectorAll(".output-tools");
  assert.deepEqual(groups.map(group => group.dataset.toolCall), ["10", "11", "10", "11", "10", "15"]);
  assert.deepEqual(groups.map(group => group.querySelector("li").dataset.anchor),
    ["10-event", "11-event", "12-event", "13-event", "14-event", "15-event"]);
  assert.equal(groups[0].querySelector(".tool-outcome").textContent, "");
  assert.equal(groups.at(-1).querySelector(".tool-outcome").textContent, "未见结果");
  assert.equal(row.querySelector(".tool-count").textContent, "工具调用 3");
  assert.match(label.textContent, /工具调用 #15/);
  assert.doesNotMatch(body.textContent + row.textContent, /private input/);
  groups[2].open = true;
  groups[2].ontoggle();
  assert.deepEqual(groups.map(group => group.open), [true, false, true, false, true, false]);
  row.querySelector(".tool-failures").onclick({ preventDefault() {}, stopPropagation() {} });
  assert.equal(document.activeElement.dataset.seq, "14");
});

test("numbered progress uses singular English and only supplements missing counts in the process heading", async ctx => {
  const { env, output, body } = await activity(ctx);
  const current = wholeTurn();
  current.process.item_count = current.process.tool_progress = 1;
  env.read = params => turnPage(params, [current]);
  output.render();
  await settle();
  const fold = body.querySelector(".turn-process");
  const totals = "Tool calls 0 · Progress 1 · Results 0";
  assert.equal(fold.querySelector("summary").title, "Execution · " + totals);
  assert.equal(fold.querySelector("summary").getAttribute("aria-description"), totals);
  assert.equal(fold.querySelector(".activity-breakdown").textContent, totals);
  const { ToolActivity } = await source("tool-activity");
  const group = new ToolActivity();
  for (const seq of ["5", "6"]) {
    group.append({ run_id, seq, type: "tool_progress", tool: "read", tool_call_seq: "4" });
    assert.equal(group.fold.querySelector(".tool-action").textContent,
      seq === "5" ? "Read file · 1 progress update" : "Read file · 2 progress updates");
  }
});

for (const language of ["zh", "en"]) {
  test("recall calls hide private text without inferring an outcome in " + language, async ctx => {
    setup(ctx, language);
    const { ToolActivity, toolIssues } = await source("tool-activity");
    for (const tool of ["recall_context", "mcp__starscode__recall_context", "task_notebook", "mcp__starscode__task_notebook"]) {
      for (const text of ["", "failed: private query or answer"]) {
        const group = new ToolActivity();
        for (const [index, type] of ["tool_start", "tool_progress", "tool_end"].entries()) {
          const item = { run_id, seq: String(318 + index), type, tool, tool_call_seq: "318", text };
          assert.deepEqual(toolIssues(item), []);
          assert.ok(group.append(item));
        }
        const { fold } = group;
        const hidden = language === "zh" ? "内容已隐藏" : "Content hidden";
        assert.equal(fold.querySelector(".tool-identity").textContent, language === "zh" ? "工具调用 #318" : "Tool call #318");
        assert.equal(fold.querySelector(".tool-outcome").textContent, hidden);
        assert.ok(fold.querySelector(".tool-result").textContent.includes(hidden));
        assert.ok(fold.querySelector(".tool-issue").hidden);
        assert.doesNotMatch(fold.textContent, /private|failed|completed|结果未知|已完成|失败|unknown/i);
        assert.equal(fold.querySelector("pre"), null);
      }
    }
  });
}

test("numbered calls reject noncanonical IDs, duplicate results and cross-execution reuse after reconnect", async ctx => {
  setup(ctx);
  const { ToolCalls } = await source("tool-call");
  const live = new ToolCalls(10n);
  const accept = (type, call, seq, owner = tree_id, admission = "1", tool = "read") =>
    live.accept({ type, tool, tool_call_seq: call }, seq, owner, admission);
  for (const call of [0, 10, "", "0", "+10", "010", "10.0", "9223372036854775808", "9", "11"])
    assert.throws(() => accept("tool_start", call, "10"));
  accept("tool_start", "10", "10");
  accept("tool_start", "11", "11");
  accept("tool_progress", "5", "12");
  assert.throws(() => accept("tool_progress", "5", "13", run_id));
  assert.throws(() => accept("tool_end", "5", "13", tree_id, "6"));
  assert.throws(() => accept("tool_end", "10", "13", tree_id, "1", "write"));
  assert.throws(() => accept("tool_end", "12", "13"));
  accept("tool_end", "11", "13");
  accept("tool_end", "10", "14");
  accept("tool_end", "5", "15");
  for (const call of ["5", "10", "11"]) assert.throws(() => accept("tool_end", call, "16"));
});

test("numbered process fragments preserve the call across an issue jump and UTF-8 page boundaries", async ctx => {
  const env = setup(ctx);
  const { readTurnItems } = await source("turn-items");
  const turn = wholeTurn({ process: { item_count: 2, issues: [{ kind: "failed", first_seq: "5", first_item_index: "1" }] } });
  const start = { ...turnItem("tool_start", "", "3"), tool: "read", tool_call_seq: "3" };
  const result = { ...turnItem("tool_end", "失败", "5"), item_index: "1", tool: "read", tool_call_seq: "3", issues: ["failed"] };
  let tailCall = "3";
  env.read = params => {
    const page = { ...params, start_seq: "1", eof: false };
    if (params.item_index === "0") return { ...page, items: [start], next: { item_index: "1", offset: "0" } };
    if (params.offset === "0") return { ...page, items: [{ ...result, text: "失" }], next: { item_index: "1", offset: "3" } };
    return { ...page, items: [{ ...result, offset: "3", text: "败", tool_call_seq: tailCall }], eof: true };
  };
  const read = () => readTurnItems({ workspace: "project", tree_id, head_seq: "9" }, turn, "process", false, () => true, "1");
  assert.deepEqual(await read(), [start, result]);
  tailCall = "4";
  await assert.rejects(read(), /fragments/);
});

for (const [language, action] of [["zh", "批量分派子任务"], ["en", "Delegate subtasks in a batch"]]) {
  test("batch delegation tool keeps its keyword and call number in " + language, async ctx => {
    setup(ctx, language);
    const { ToolActivity, liveToolLabel } = await source("tool-activity");
    for (const tool of ["task_batch", "mcp__starscode__task_batch"]) {
      const group = new ToolActivity();
      const event = { run_id, tool, tool_call_seq: "23" };
      const row = group.append({ ...event, seq: "23", type: "tool_start", text: "private input" });
      assert.equal(group.fold.querySelectorAll("li").length, 1);
      assert.equal(row.querySelector("bdi").textContent, "task_batch");
      assert.equal(liveToolLabel(tool), action + " (task_batch)");
      assert.match(group.fold.querySelector(".tool-identity").textContent, /#23$/);
      assert.doesNotMatch(group.fold.textContent, /private input/);
      group.append({ ...event, seq: "24", type: "tool_end", text: "completed" });
      assert.equal(group.fold.querySelectorAll("li").length, 2);
      assert.ok(group.fold.querySelector(".tool-action").textContent.startsWith(action));
    }
    assert.equal(liveToolLabel("mcp__other__task_batch"), "mcp__other__task_batch");
    for (const tool of ["mcp__starscode__task", "mcp__starscode__task_batch", "task_batch", "mcp__other__task_batch", "task"]) {
      const end = { run_id, seq: "24", type: "tool_end", tool, tool_call_seq: "23" };
      const group = new ToolActivity();
      group.append(end);
      const separate = tool !== "mcp__other__task_batch" && tool !== "task";
      assert.equal(group.fold.querySelector(".tool-issue").hidden, separate);
      const note = language === "zh" ? "未附分派明细" : "No delegation details attached";
      assert.equal(group.fold.querySelector(".tool-outcome").textContent, separate ? note : "");
      const uncertain = new ToolActivity();
      uncertain.append({ ...end, text: "outcome_unknown" });
      assert.equal(uncertain.fold.querySelector(".tool-issue").hidden, false);
    }
  });
}

test("tools count adjacent actions without guessing outcomes or crossing a call, run, task or gap", async ctx => {
  setup(ctx, "zh");
  const { ToolActivity } = await source("tool-activity");
  const group = new ToolActivity();
  const first = 9007199254740993n;
  const append = (offset, type, tool, text, fields = {}) => group.append({ run_id, task_id: tree_id, admission_seq: "1",
    seq: String(first + BigInt(offset)), type, tool, text, ...fields });
  append(0, "tool_start", "Bash", "private input");
  assert.equal(group.fold.querySelector(".tool-outcome").textContent, "");
  append(1, "tool_progress", "Bash", "");
  append(2, "tool_progress", "Bash", "");
  append(3, "tool_end", "Bash", "completed");
  append(4, "tool_start", "execute", "");
  append(5, "tool_end", "execute", "failed");
  append(6, "tool_start", "web_search", "");
  assert.equal(group.fold.querySelector(".tool-action").textContent, "运行命令 2 次、搜索网页 1 次");
  assert.equal(group.fold.querySelector(".tool-outcome").textContent, "已完成 1");
  assert.equal(group.fold.querySelector(".tool-failures").textContent, "失败 1");
  assert.equal(group.fold.querySelectorAll("li").length, 7);
  assert.equal(group.fold.querySelector(".tool-identity").textContent, "关联不确定");
  assert.doesNotMatch(group.fold.textContent, /private input/);
  for (const fields of [{ run_id: "different" }, { task_id: "other" }, { admission_seq: "8" }, { seq: String(first + 8n) }]) {
    assert.equal(append(7, "tool_end", "web_search", "completed", fields), undefined);
  }
  for (const text of ["outcome_unknown", ""]) {
    const unknown = new ToolActivity();
    const row = unknown.append({ run_id, seq: "1", type: "tool_end", tool: "Bash", text });
    assert.equal(unknown.fold.querySelector(".tool-outcome").textContent, "");
    const issue = unknown.fold.querySelector(".tool-issue");
    assert.equal(issue.textContent, "结果未知");
    issue.onclick({ preventDefault() {}, stopPropagation() {} });
    assert.ok(unknown.fold.open);
    assert.equal(document.activeElement, row);
    assert.equal(unknown.append({ run_id, seq: "2", type: "tool_start", tool: "Bash" }), undefined);
  }
  const question = new ToolActivity();
  question.append({ run_id, seq: "1", type: "tool_end", tool: "ask_user", text: "private answer" });
  assert.doesNotMatch(question.fold.textContent, /private answer|已完成|结果未知/);
});

test("a completed turn without a text reply keeps Diff inline and offers details and rewind in the turn menu", async ctx => {
  const env = setup(ctx, "zh");
  env.session.root.state = "completed";
  env.read = params => turnPage(params, [completeTurn()]);
  const showTurn = ctx.mock.fn();
  const output = await rootOutput(env, { showTurn });
  output.render();
  await settle();
  const end = env.get("transcript").querySelector(".output-end");
  assert.equal(end.dataset.state, "completed");
  const buttons = end.querySelectorAll("button");
  assert.deepEqual(buttons.map(button => [button.textContent, button.classList.contains("icon")]),
    [["Diff", false], ["", true]]);
  assert.equal(buttons[1].getAttribute("aria-label"), "轮次操作");
  assert.ok(buttons[1].querySelector("svg"));
  assert.equal(buttons[0].getAttribute("aria-label"), "查看本轮 Diff");
  const actions = menuItems(buttons[1]);
  assert.deepEqual(actions.map(button => button.textContent), ["轮次详情", "查看本轮 Diff", "回滚到此轮前…"]);
  assert.ok(actions.every(button => !button.disabled));
  assert.ok(actions[2].classList.contains("danger"));
  actions[0].click();
  assert.equal(showTurn.mock.calls[0].arguments[0], buttons[1]);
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

test("finishing keeps inline thinking folded separately and late history preserves a manual reopen", async ctx => {
  const { env, output, body, session, row, driver, push } = await activity(ctx);
  const first = Promise.withResolvers(), process = Promise.withResolvers();
  env.read = (params, method) => {
    if (method !== "root_turns") return process.promise;
    if (params.head_seq === "9") return first.promise;
    const check = wholeTurn();
    delete check.input;
    check.process.item_count = check.process.thinking_blocks = 2;
    return turnPage(params, [check]);
  };
  output.render();
  row.open = true;
  driver("thinking", { text: "live thought" });
  env.paint();
  assert.ok(row.open);
  session.root.state = "completed";
  push("run.finished");
  env.paint();
  const thought = () => body.querySelectorAll(".process-thinking").at(-1);
  assert.ok(row.hidden && !row.open);
  assert.equal(thought().open, false);
  thought().open = true;
  const prior = wholeTurn();
  prior.process.item_count = prior.process.thinking_blocks = 1;
  first.resolve(turnPage(env.calls[0].params, [prior]));
  await settle();
  assert.ok(thought().open);
  assert.deepEqual(env.calls.map(call => call.method), ["root_turns", "root_turns"]);
  const fold = () => body.querySelector(".turn-process");
  assert.equal(fold().open, false);
  fold().open = true;
  fold().ontoggle();
  await settle();
  assert.equal(env.calls.at(-1).method, "root_turn_items");
  assert.equal(env.calls.at(-1).params.section, "process");
  process.resolve({ tree_id, run_id, head_seq: "9", start_seq: "1", section: "process", eof: true,
    items: [turnItem("thinking", "earlier thought")] });
  await settle();
  assert.ok(fold().open);
  assert.deepEqual(body.querySelectorAll(".process-thinking").map(node => [node.querySelector(".output-body").textContent, node.open]),
    [["earlier thought", false], ["live thought", true]]);
  assert.equal(body.querySelectorAll(".turn-process").length, 1);
  fold().open = false;
  fold().ontoggle();
  assert.deepEqual(body.querySelectorAll(".process-thinking").map(node => node.querySelector(".output-body").textContent), ["live thought"]);
  fold().open = true;
  fold().ontoggle();
  assert.equal(body.querySelectorAll(".process-thinking").length, 2);
  assert.equal(env.calls.filter(call => call.method === "root_turn_items").length, 1);
});

test("workflow follow-ups default to readable bodies and keep a manual fold independent of other turns", async ctx => {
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
  assert.deepEqual(folds().map(node => node.open), [true, true]);
  assert.deepEqual(folds().map(node => node.querySelector(".workflow-reply").querySelector(".output-body").textContent), ["follow 0", "follow 1"]);
  folds()[0].open = false;
  env.session.connection.negotiated.capabilities = ["core"];
  output.render();
  assert.deepEqual(folds().map(node => node.open), [false, true]);
});

test("a folded workflow can locate an unknown result and a cancelled jump never steals focus", async ctx => {
  const { env, output, session, body } = await activity(ctx);
  session.root.state = "completed";
  const turn = completeTurn({ source: "workflow_followup", body_count: 1, reply: [turnItem("delta", "Visible reply")],
    process: { item_count: 1, thinking_blocks: 0, tool_calls: 0, tool_results: 1, tool_progress: 0,
      issues: [{ kind: "unknown", count: 1, first_seq: "4", first_item_index: "0" }] } });
  delete turn.input;
  const process = Promise.withResolvers();
  env.read = (params, method) => method === "root_turns" ? turnPage(params, [turn]) : process.promise;
  output.render();
  await settle();
  const outer = () => body.querySelector(".workflow-turn");
  const details = () => body.querySelector(".turn-process");
  const locate = () => {
    outer().open = false;
    outer().querySelector(".workflow-collapsed").querySelector(".process-issue")
      .onclick({ preventDefault() {}, stopPropagation() {} });
    assert.ok(outer().open && details().open);
  };
  assert.ok(outer().open);
  assert.equal(env.calls.length, 1);
  locate();
  await settle();
  details().open = false;
  details().ontoggle();
  const draft = env.get("draft");
  draft.focus();
  process.resolve({ tree_id, run_id, head_seq: "9", start_seq: "1", section: "process", eof: true,
    items: [{ ...turnItem("tool_end", "outcome_unknown", "4"), tool: "execute", issues: ["unknown"] }] });
  await settle();
  assert.equal(document.activeElement, draft);
  assert.equal(details().open, false);
  assert.equal(body.querySelector(".output-tools"), null);
  locate();
  assert.ok(body.querySelector(".output-tools").open);
  assert.equal(document.activeElement, body.querySelector(".tool-result"));
  assert.equal(env.calls.length, 2);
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
  const options = editor.querySelector("#task-options");
  assert.equal(options.attributes["aria-controls"], "turn-settings");
  assert.ok(options.popoverTargetElement.querySelector(".task-options"));
  assert.ok(options.popoverTargetElement.querySelector(".manual-binding"));
  assert.ok(editor.querySelector(".stop").hidden && !send.hidden);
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

async function gateCards(ctx) {
  const box = await questionCards(ctx, [approval()]);
  const { cards, env: { session } } = box;
  session.directoryKey = path => path;
  session.connection.negotiated.capabilities.push("workflows");
  const gate = { node_id: "review", status: "waiting", admission_seq: "1", run_id, task_id: tree_id, interaction_id: "6" };
  const view = { workspace: session.workspace, tree_id, state_seq: "9", instance_id: tree_id,
    state: { run_id, in_flight: gate.node_id }, nodes: new Map([[gate.node_id, gate]]),
    graph: { nodes: [{ node_id: gate.node_id, kind: "human_gate" }] } };
  cards.progress(view);
  return { ...box, view, gate };
}

test("a gate cannot fall back to a bare denial while the original feedback is missing or unverified", async ctx => {
  const { cards, view, type, editor, row, env, writes } = await gateCards(ctx);
  const { invoke } = window.__TAURI_INTERNALS__;
  const calls = [];
  window.__TAURI_INTERNALS__.invoke = (method, args) => {
    calls.push(method);
    return invoke(method, args);
  };
  const deny = () => row().querySelector(".danger-outline").click();
  type("  review this input  ");
  cards.progress(undefined);
  assert.equal(editor(), null);
  deny();
  await settle();
  assert.deepEqual(calls, []);
  assert.match(row().textContent, /recheck Stars progress/);
  cards.progress(view);
  assert.equal(editor().value, "  review this input  ");
  assert.doesNotMatch(row().textContent, /recheck Stars progress/);
  editor().value = "different";
  deny();
  await settle();
  assert.deepEqual(calls, []);
  cards.progress(undefined);
  cards.progress(view);
  assert.equal(editor().value, "  review this input  ");
  env.read = () => ({ gate_id: "review", approval_id: "6" });
  deny();
  await settle();
  assert.deepEqual(calls, ["workflow_gate_answer"]);
  assert.equal(writes()[0].params.feedback, "review this input");
  assert.deepEqual(cards.updateBlockers(), []);
});

test("gate denial rechecks the displayed field immediately before dispatch", async ctx => {
  const { panel, row, editor, type, writes } = await gateCards(ctx);
  type("original");
  editor().focus();
  panel.onfocus = () => { editor().hidden = true; };
  row().querySelector(".danger-outline").click();
  await settle();
  assert.deepEqual(writes(), []);
  row().querySelector("button").click();
  await settle();
  assert.equal(editor().value, "original");
});

for (const decision of ["allow", "deny"]) {
  test("a gate reload still permits " + decision + (decision === "deny" ? " after clearing feedback" : " without sending feedback"), async ctx => {
    const { cards, type, row, writes } = await gateCards(ctx);
    type("private");
    if (decision === "deny") type("");
    cards.progress(undefined);
    row().querySelector(decision === "deny" ? ".danger-outline" : ".success").click();
    await settle();
    assert.deepEqual(writes(), [{ method: "answer_approval", params: { tree_id, task_id: tree_id, approval_id: "6", decision } }]);
    assert.deepEqual(cards.updateBlockers(), []);
  });
}

test("a verified terminal retires just its gate even when the old root arrives again", async ctx => {
  const { cards, type, row, editor, env, writes } = await gateCards(ctx);
  const { session, calls } = env;
  type("private review");
  const original = session.root;
  const other = "f".repeat(32);
  cards.progress(undefined);
  session.selectedTree = other;
  session.generation++;
  session.root = { ...original, tree_id: other, pending: [{ kind: "question", task_id: other, id: "7" }],
    tree_state: [{ task_id: other, parent_task_id: "" }] };
  env.read = () => ({ ...ask(), run_id, task_id: other, tree_id: other, lineage: [{ task_id: other, admission_seq: "1" }] });
  cards.update();
  await settle();
  type("other draft");
  const otherRow = row();
  cards.workflowFinished(tree_id);
  assert.equal(row(), otherRow);
  assert.equal(editor().value, "other draft");
  assert.deepEqual(cards.updateBlockers().map(b => b.location), ["project · " + other]);
  session.selectedTree = tree_id;
  session.generation++;
  session.root = { ...original, pending: [...original.pending] };
  const reads = calls.length;
  cards.update();
  await settle();
  assert.equal(row(), undefined);
  assert.equal(calls.length, reads);
  assert.deepEqual(writes(), []);
});

test("a terminal gate keeps its in-flight lock and late unknown receipt", async ctx => {
  const { cards, type, row, env, writes, publish } = await gateCards(ctx);
  const result = Promise.withResolvers();
  env.read = () => result.promise;
  type("private review");
  row().querySelector(".danger-outline").click();
  cards.workflowFinished(tree_id);
  publish([]);
  assert.equal(row(), undefined);
  assert.equal(cards.updateBlockers().length, 1);
  result.reject({ code: "run_unresolved", request_id: steer_id });
  await settle();
  cards.workflowFinished(tree_id);
  assert.match(env.get("interaction-receipts").textContent, /Result unknown/);
  assert.doesNotMatch(env.get("interaction-receipts").textContent, /private review/);
  assert.equal(cards.updateBlockers().length, 1);
  env.get("interaction-receipts").querySelector("button").click();
  assert.deepEqual(cards.updateBlockers(), []);
  assert.equal(writes().length, 1);
});

test("gate feedback waits for fresh lineage and graph, survives a stale read, and clears on explicit removal or instance change", async ctx => {
  const { cards, view, editor, type, env, writes } = await gateCards(ctx);
  const { session, get, read } = env;
  const original = editor();
  const text = "  private review\n" + "修".repeat(2731) + "\n ";
  type(text);
  get("draft").focus();
  const { connection } = session;
  session.connection = { status: "disconnected" };
  cards.update();
  cards.progress(undefined);
  const delayed = Promise.withResolvers();
  env.read = () => delayed.promise;
  session.connection = { ...connection };
  cards.update();
  assert.equal(editor(), null);
  const root = session.root;
  session.generation++;
  session.root = undefined;
  cards.update();
  assert.ok(cards.updateBlockers().some(b => b.location.includes(tree_id) && b.reason.includes("human gate review")));
  assert.doesNotMatch(JSON.stringify(cards.updateBlockers()), /private review/);
  env.read = read;
  session.root = root;
  cards.update();
  delayed.reject({ code: "interaction_not_pending" });
  await settle();
  assert.equal(editor(), null);
  cards.progress(view);
  assert.equal(editor().value, text);
  assert.equal(document.activeElement, get("draft"));
  type("");
  original.value = "obsolete";
  original.oninput();
  cards.progress(undefined);
  cards.progress(view);
  assert.equal(editor().value, "");
  type("another draft");
  session.connection = { status: "connected", negotiated: { ...connection.negotiated, instance_id: run_id } };
  cards.update();
  cards.progress({ ...view, instance_id: run_id });
  await settle();
  assert.equal(editor().value, "");
  assert.deepEqual(writes(), []);
});

test("gate feedback only follows a worktree alias after the index verifies both paths", async ctx => {
  const { cards, view, type, editor, env: { session } } = await gateCards(ctx);
  const { ThreadSession } = await source("session");
  const index = new ThreadSession(assert.fail, assert.fail);
  const alias = "E:\\Checkout", workspace = "D:\\Worktree";
  const branch = { project_id: "a".repeat(64), worktree_id: "b".repeat(32), worktree_state: "active" };
  session.directoryKey = path => index.directoryKey(path);
  async function visit(path) {
    cards.progress(undefined);
    session.workspace = path;
    session.generation++;
    cards.update();
    cards.progress({ ...view, workspace: path });
    await settle();
  }
  index.rememberProject(alias, branch);
  await visit(alias);
  type("private worktree");
  await visit(workspace);
  assert.equal(editor().value, "");
  index.indexWorkspace({ ...branch, workspace, workspace_key: "d".repeat(64) });
  await visit(workspace);
  assert.equal(editor().value, "private worktree");
});

test("only a verified gate and attempt recover feedback, even when a graph arrives before the root", async ctx => {
  const { cards, gate, view, type, editor, env: { session } } = await gateCards(ctx);
  const input = { node_id: "writer", attempt_no: 1, output_port: "proposal", input_port: "review" };
  const reviewed = { ...view, nodes: new Map([[gate.node_id, { ...gate, inputs: [input] }]]) };
  cards.progress(reviewed);
  type("first attempt");
  cards.progress({ ...view, state: {}, state_seq: "5" });
  assert.equal(editor().value, "first attempt");
  cards.progress({ ...reviewed, nodes: new Map([[gate.node_id, { ...gate, inputs: [{ ...input, attempt_no: 2 }] }]]) });
  assert.equal(editor().value, "");
  type("new review");
  cards.progress(undefined);
  session.root = undefined;
  session.generation++;
  cards.update();
  cards.progress({ ...view, state: {}, state_seq: "5" });
  assert.equal(cards.updateBlockers().length, 1);
  cards.progress({ ...view, state: { completed: true }, state_seq: "10" });
  assert.deepEqual(cards.updateBlockers(), []);
});

test("gate feedback survives a refusal and a definite non-send, and a missing receipt keeps the original lock", async ctx => {
  const { cards, env, type, row, editor, view, writes } = await gateCards(ctx);
  const { read, get } = env;
  let code = "write_not_submitted";
  env.read = (params, method) => {
    if (method !== "workflow_gate_answer") return read(params);
    throw { code, request_id: steer_id };
  };
  const deny = () => row().querySelector(".danger-outline").click();
  type("  keep private\n ");
  deny();
  await settle();
  assert.equal(editor().value, "  keep private\n ");
  code = "invalid_answer";
  deny();
  await settle();
  assert.equal(editor(), null);
  row().querySelector("button").click();
  await settle();
  assert.equal(editor().value, "  keep private\n ");
  type("revised private");
  code = "run_unresolved";
  deny();
  await settle();
  cards.progress(undefined);
  cards.progress(view);
  assert.equal(editor(), null);
  assert.equal(writes().length, 3);
  assert.match(cards.updateBlockers()[0].reason, /verify unconfirmed responses/);
  assert.doesNotMatch(get("interaction-receipts").textContent + JSON.stringify(cards.updateBlockers()), /private/);
  cards.forgetTree(tree_id);
  assert.deepEqual(cards.updateBlockers(), []);
});

test("a late gate receipt settles only its approval and a caught-up empty root releases the next draft", async ctx => {
  const { cards, env, view, gate, type, row, editor, publish } = await gateCards(ctx);
  const { session, read } = env;
  const sent = Promise.withResolvers();
  env.read = (params, method) => method === "workflow_gate_answer" ? sent.promise : { ...read({ id: "6" }), id: params.id };
  type("original");
  row().querySelector(".danger-outline").click();
  cards.progress(undefined);
  publish([{ kind: "approval", task_id: tree_id, id: "7" }]);
  cards.progress({ ...view, nodes: new Map([[gate.node_id, { ...gate, interaction_id: "7" }]]) });
  await settle();
  assert.equal(editor().value, "");
  type("newer");
  sent.resolve({ gate_id: gate.node_id, approval_id: "6" });
  await settle();
  assert.equal(editor().value, "newer");
  session.generation++;
  session.caughtUp = false;
  publish([]);
  assert.equal(cards.updateBlockers().length, 1);
  session.caughtUp = true;
  cards.update();
  assert.deepEqual(cards.updateBlockers(), []);
});

for (const decision of ["deny", "allow"]) {
  test("human gate " + decision + " binds the reviewed attempt and only sends feedback on denial", async ctx => {
    const env = setup(ctx);
    const { session, get, calls } = env;
    session.connection.negotiated.capabilities = ["core", "workflows"];
    session.directoryKey = path => path;
    session.admission = new Map([[tree_id, "1"]]);
    const item = { id: "6", task_id: tree_id, kind: "approval" };
    session.root.tree_state = [{ task_id: tree_id, parent_task_id: "", state: "running" }];
    session.root.pending = [item];
    const input = { node_id: "writer", attempt_no: 2, output_port: "proposal", input_port: "review",
      type_id: "markdown", modality: "text", bytes: 11, sha256: "b".repeat(64) };
    const gate = { node_id: "review", status: "waiting", admission_seq: "1", run_id, task_id: tree_id,
      interaction_id: item.id, inputs: [input] };
    const scope = { workspace: "project", tree_id, run_id, gate_id: gate.node_id, approval_id: item.id };
    const cards = await interactions(env);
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
    assert.equal(env.pendingState, "open");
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
      feedback.oninput();
      answer.click();
      assert.match(row.textContent, /8 KiB/);
      assert.equal(calls.length, 2);
    }
    feedback.value = "  补充出处  ";
    feedback.oninput();
    answer.click();
    answer.click();
    await settle();
    assert.deepEqual(calls.slice(2), [{ method: "workflow_gate_answer",
      params: { ...scope, decision, ...(decision === "deny" && { feedback: "补充出处" }) } }]);
    assert.deepEqual(cards.updateBlockers(), []);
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
  draft.events.keydown({ key: "Enter", preventDefault() {} });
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
