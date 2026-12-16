import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { build } from "vite";

async function source(name, extraExports = "") {
  const entry = fileURLToPath(new URL(`../src/${name}.ts`, import.meta.url));
  const bundle = await build({ configFile: false, publicDir: false, envDir: false, logLevel: "silent",
    plugins: extraExports ? [{ name: "test-entry", transform(code, id) {
      if (id === entry.replaceAll("\\", "/")) return code + "\n" + extraExports;
    } }] : [],
    build: { write: false, minify: false, lib: { entry, formats: ["es"] } } });
  const code = [bundle].flat()[0].output.find(item => item.isEntry).code;
  return import("data:text/javascript;base64," + Buffer.from(code).toString("base64"));
}

// Only the controls and events used by the model selectors and setup form.
class Element extends EventTarget {
  constructor(tag) { super(); this.tag = tag; }
  children = [];
  dataset = {};
  attributes = new Map();
  value = "";
  textContent = "";
  get options() { return this.children; }
  validity = { valid: true };
  get selectedOptions() { return this.children.filter(n => n.selected); }
  get childElementCount() { return this.children.length; }
  get length() { return this.children.length; }
  className = "";
  isConnected = true;
  classList = {
    add: (...names) => { this.className += " " + names.join(" "); },
    contains: name => this.className.split(" ").includes(name),
    remove() {}, toggle() {},
  };
  add(item) { this.append(item); }
  setCustomValidity() {}
  before(...items) { this.parentElement.append(...items); }
  after(...items) { this.parentElement.append(...items); }
  setAttribute(key, value) { this.attributes.set(key, value); }
  getAttribute(key) { return this.attributes.get(key); }
  hasAttribute(key) { return this.attributes.has(key); }
  removeAttribute(key) { this.attributes.delete(key); }
  append(...items) {
    for (const item of items) if (item instanceof Element) item.parentElement = this;
    this.children.push(...items);
  }
  prepend(...items) { this.replaceChildren(...items, ...this.children); }
  replaceChildren(...items) { this.children = []; this.append(...items); }
  replaceWith(item) { this.before(item); this.remove(); }
  remove() { this.isConnected = false; this.parentElement?.children.splice(this.parentElement.children.indexOf(this), 1); }
  contains(node) { return this === node || !!node?.parentElement && this.contains(node.parentElement); }
  matches(selector) {
    if (selector.startsWith("#")) return selector.slice(1) === this.id;
    if (selector === "[hidden]") return this.hidden;
    if (selector === ":popover-open") return this.open;
    if (selector === ":disabled") return this.disabled;
    const [type] = selector.split(":");
    return !(selector.includes(":enabled") && this.disabled)
      && (type.startsWith(".") ? this.classList.contains(type.slice(1)) : type === this.tag);
  }
  closest(selector) { return this.matches(selector) ? this : this.parentElement?.closest(selector); }
  querySelectorAll(selector) {
    return this.children.filter(n => n instanceof Element).flatMap(n => [...(n.matches(selector) ? [n] : []), ...n.querySelectorAll(selector)]);
  }
  querySelector(selector) { return this.querySelectorAll(selector)[0]; }
  showPopover() { this.open = true; this.onbeforetoggle({ newState: "open" }); }
  hidePopover() { this.open = false; this.onbeforetoggle({ newState: "closed" }); }
  showModal() { this.open = true; }
  close() { this.open = false; }
  click() { if (!this.disabled) this.onclick({ detail: 1, isTrusted: true }); }
  focus() {
    document.activeElement = this;
    this.onfocus?.();
    for (let node = this; node; node = node.parentElement) node.dispatchEvent(new Event("focusin"));
  }
  scrollIntoView() {}
  getClientRects() { return [{}]; }
}
function resetWindow() {
  globalThis.document = Object.assign(new EventTarget(), { createElement: tag => new Element(tag),
    createElementNS: (_, tag) => new Element(tag) });
  globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: "zh" });
}
resetWindow();
globalThis.HTMLElement = globalThis.Element = Element;
globalThis.HTMLTextAreaElement = class extends Element {};
globalThis.Option = class extends Element {
  constructor(label, value) { super("option"); this.textContent = label; this.value = value; }
};
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
const [{ createChoice }, { createModelChoice, registerModelCreator }, { workflowModelChoice }] =
  await Promise.all(["choice", "model-choice", "workflow-model-choice"].map(source));
const tick = () => new Promise(resolve => setImmediate(resolve));
const ack = { major: 1, minor: 7, capabilities: ["config_catalog", "config_manage", "turn_selection", "turn_effort"] };
const item = { provider_id: "a", driver: "native", model: "a/vendor/m", efforts: ["low", "high"] };
const page = () => ({ view: "saved", basis: "saved", main: item.model, items: [item] });
const current = () => true;
function escape(menu, options = {}) {
  const event = { key: "Escape", stopPropagation() {}, preventDefault() { this.defaultPrevented = true; }, ...options };
  menu.onkeydown(event);
  assert.ok(event.defaultPrevented);
}

const markup = await readFile(new URL("../index.html", import.meta.url), "utf8");
test("settings has only Close in the header and a single footer group with Back before Save", () => {
  const panel = markup.split('<dialog id="settings-panel"')[1].split("</dialog>")[0];
  const header = panel.match(/<header[^>]*>([\s\S]*?)<\/header>/)[1];
  assert.doesNotMatch(header, /settings-back/);
  assert.match(header, /id="settings-close".*aria-label="关闭设置".*data-en-aria-label="Close settings"/);
  assert.match(panel, /<footer[^>]*id="settings-actions"[\s\S]*class="model-actions"[\s\S]*id="settings-back"[^>]*>返回<\/button>\s*<button id="settings-save"/);
});

test("only model menus opt into Close and Back, and cancel leaves the original value intact", () => {
  const options = { items: [{ value: "a", label: "first" }], value: "a", current, onPick: assert.fail };
  const normal = createChoice(options);
  normal.menu.showPopover();
  assert.equal(normal.menu.querySelector("button").textContent, "取消");
  assert.equal(normal.menu.querySelector(".model-back"), undefined);
  const field = createChoice({ ...options, modelMenu: true, onCreate: assert.fail });
  field.menu.showPopover();
  assert.equal(field.menu.querySelector(".model-close").getAttribute("aria-label"), "关闭");
  const [back, create] = field.menu.querySelector(".model-actions").children;
  assert.equal(create.textContent, "新建");
  back.click();
  assert.equal(field.trigger.textContent, "first");
  assert.equal(document.activeElement, field.trigger);
  field.menu.showPopover();
  field.menu.querySelector(".model-close").click();
  assert.equal(field.menu.open, false);
});

test("Back and Escape leave effort details first, including keyboard composition and repeat", async () => {
  window.__TAURI_INTERNALS__ = { async invoke(method) { assert.equal(method, "config_catalog"); return page(); } };
  const value = { model: item.model, driver: item.driver, effort: "high" };
  const field = createModelChoice({ ack, view: "saved", value, current, effortMode: "turn", onPick: assert.fail });
  const { menu } = field;
  menu.showPopover();
  await tick();
  const row = menu.querySelector(".choice-model");
  for (const back of [() => menu.querySelector(".model-back").click(), () => escape(menu)]) {
    menu.querySelector(".model-more").click();
    escape(menu, { isComposing: true });
    escape(menu, { repeat: true });
    assert.equal(menu.querySelector(".model-browser").dataset.detail, "true");
    back();
    assert.equal(menu.open, true);
    assert.equal(document.activeElement, row);
    assert.equal(menu.querySelector(".model-browser").dataset.detail, undefined);
  }
  escape(menu);
  assert.equal(menu.open, false);
  assert.equal(document.activeElement, field.trigger);
  assert.equal(value.effort, "high");
});

test("manual workflow model entry returns without applying the draft", () => {
  const field = workflowModelChoice({ ack: { capabilities: [] }, kind: "star", current, generation: () => 1,
    value: () => ({ model: item.model }), change: assert.fail, label: "节点模型" });
  field.menu.showPopover();
  field.menu.querySelector("input").value = "other/model";
  const [back, use] = field.menu.querySelector(".model-actions").children;
  assert.equal(use.textContent, "使用手填");
  back.click();
  assert.equal(document.activeElement, field.trigger);
  field.menu.showPopover();
  assert.equal(field.menu.querySelector("input").value, item.model);
});

test("nested create cancellation preserves the source, ignores late replies and does not fetch again", async () => {
  let request;
  let calls = 0;
  registerModelCreator(value => { request = value; });
  window.__TAURI_INTERNALS__ = { async invoke(method) { assert.equal(method, "config_catalog"); calls++; return page(); } };
  const value = { model: item.model, driver: item.driver };
  const field = createModelChoice({ ack, view: "saved", value, current, effortMode: "inherit", canCreate: true, onPick: assert.fail });
  for (let n = 1; n <= 2; n++) {
    field.menu.showPopover();
    await tick();
    field.menu.querySelector(".model-navigation").children.at(-1).click();
    assert.equal(request.current(), true);
    request.onCancel();
    await request.onSaved("other/model");
    assert.equal(document.activeElement, field.trigger);
    assert.equal(calls, n);
    assert.equal(value.model, item.model);
  }
});

const { createSettings } = await source("settings");
function settingsWindow(state = "editable") {
  resetWindow();
  const nodes = new Map();
  for (const [, tag, id, attrs] of markup.matchAll(/<(\w+)[^>]*? id="([\w-]+)"([^>]*)>/g)) {
    const node = Object.assign(new Element(tag), { id, hidden: attrs.includes("hidden") });
    const target = attrs.match(/aria-controls="([\w-]+)"/);
    if (target) node.setAttribute("aria-controls", target[1]);
    nodes.set(id, node);
  }
  const get = id => nodes.get(id);
  const panel = get("settings-panel"), form = get("setup-form");
  document.getElementById = get;
  document.querySelector = selector => selector.startsWith("#") ? get(selector.slice(1)) : null;
  document.documentElement = { dataset: {}, style: { setProperty() {}, removeProperty() {} } };
  for (const [id, node] of nodes) {
    if (node === panel) continue;
    const owner = id.startsWith("setup-") && node !== form ? form
      : ["settings-manage", "settings-providers"].includes(id) ? get("settings-home")
      : ["about-apache", "about-runtime", "about-tabler"].includes(id) ? get("about-notices")
      : id.startsWith("about-") && id !== "about-page" ? get("about-page") : panel;
    if (["input", "select"].includes(node.tag)) {
      const label = new Element("label");
      label.append(node);
      owner.append(label);
    } else owner.append(node);
  }
  get("details").append(new Element("h2"));
  get("setup-check").append(new Element("p"), new Element("button"));
  get("setup-sources").addEventListener("input", event => form.oninput(event));
  const select = name => get("setup-sources").querySelectorAll("button").find(b => b.textContent.includes(name)).click();
  const owner = { ...ack, instance_id: "a".repeat(32), capabilities: [...ack.capabilities, "official_local_auth"] };
  const calls = [];
  const writes = Promise.withResolvers();
  window.__TAURI_INTERNALS__ = { async invoke(method, data) {
    calls.push(method);
    if (method === "config_get") return { state, saved_revision: "rev", runtime_revision: null, main: state === "missing" ? "" : item.model };
    if (method === "config_catalog") return data.params.view === "running" ? { view: "running", basis: "running", items: [] } : page();
    if (method === "config_apply") return data.__TAURI_TO_IPC_KEY__().prepare ? "b".repeat(32) : writes.promise;
    throw new Error(method);
  } };
  return { panel, get, owner, select, writes, calls };
}

async function settings(state) {
  const env = settingsWindow(state);
  const { owner, panel } = env;
  let refreshes = 0;
  const ui = createSettings({ add: {}, manage: {}, state: {} }, () => refreshes++, () => {}, () => {}, () => "workspace");
  ui.update({ status: "connected", negotiated: owner });
  await tick();
  panel.open = true;
  ui.open(true);
  await tick();
  return { ui, ...env, refreshes: () => refreshes };
}

test("setup clears the key when switching source or leaving and permits the next nested addition", async () => {
  for (const state of ["missing", "editable"]) {
    const { ui, get, select, calls, owner } = await settings(state);
    select("DeepSeek");
    get("setup-password").value = "discard";
    get("setup-change").click();
    assert.equal(get("setup-password").value, "");
    assert.equal(get("setup-sources").hidden, false);
    select("Codex");
    get("setup-model").value = "discard";
    if (state === "missing") {
      assert.equal(get("settings-dismiss").textContent, "稍后配置");
      ui.leave();
    } else {
      assert.ok(ui.goBack());
      assert.equal(get("settings-directory").hidden, false);
    }
    assert.equal(get("setup-model").value, "");
    let canceled = 0;
    for (let i = 0; i < 2; i++) {
      assert.ok(ui.create({ ack: owner, current }, model => { assert.equal(model, undefined); canceled++; ui.leave(); }));
      await tick();
      select("DeepSeek");
      get("setup-password").value = "discard";
      get("settings-back").click();
      assert.equal(get("setup-password").value, "");
      assert.equal(canceled, i + 1);
    }
    assert.ok(calls.every(method => ["config_get", "config_catalog"].includes(method)));
  }
});

test("a pending or unverified write stays recoverable across close and cannot be replayed", async () => {
  const { ui, get, select, writes, calls, owner, refreshes } = await settings();
  select("DeepSeek");
  const save = get("settings-save");
  save.click();
  await tick();
  assert.equal(calls.filter(c => c === "config_apply").length, 2); // reserve, then submit
  assert.equal(ui.goBack(), false);
  ui.leave();
  assert.equal(ui.create({ ack: owner, current }, assert.fail), false);
  writes.reject(new Error("lost receipt"));
  await tick();
  assert.equal(refreshes(), 1);
  ui.open(false);
  assert.match(get("settings-result").textContent, /b{32}/);
  assert.ok(save.disabled);
  assert.equal(ui.goBack(), false);
  save.click();
  get("settings-refresh").click();
  await tick();
  assert.ok(ui.goBack());
  assert.equal(calls.filter(c => c === "config_apply").length, 2);
});

test("a failed duplicate read clears the key and Back allows another addition without a write receipt", async () => {
  const { ui, owner, get, select, calls, refreshes } = await settings();
  const invoke = window.__TAURI_INTERNALS__.invoke;
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method === "config_get" && data.params.provider_id) throw { code: "config_io_error" };
    return invoke(method, data);
  };
  select("DeepSeek");
  get("setup-password").value = "discard";
  get("settings-save").click();
  await tick();
  assert.match(get("settings-status").textContent, /未提交新连接/);
  assert.equal(get("settings-result").textContent, "");
  assert.equal(get("setup-password").value, "");
  assert.equal(get("settings-back").disabled, false);
  get("settings-back").click();
  assert.equal(get("settings-directory").hidden, false);
  assert.doesNotMatch(get("settings-status").textContent, /未提交新连接/);
  ui.open(true);
  await tick();
  assert.equal(get("setup-sources").hidden, false);
  select("Codex");
  assert.ok(ui.goBack());
  assert.ok(ui.create({ ack: owner, current }, assert.fail));
  await tick();
  ui.leave();
  assert.equal(calls.includes("config_apply"), false);
  assert.equal(refreshes(), 0);
});

test("a version change during the duplicate read prevents saving the stale draft until a reread", async () => {
  const { get, select, calls, refreshes } = await settings();
  const invoke = window.__TAURI_INTERNALS__.invoke;
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    const result = await invoke(method, data);
    return method === "config_get" ? { ...result, saved_revision: "new" } : result;
  };
  select("DeepSeek");
  get("settings-save").click();
  await tick();
  assert.match(get("settings-status").textContent, /文件已变化/);
  assert.ok(get("settings-save").disabled);
  assert.equal(refreshes(), 1);
  const reads = calls.filter(c => c === "config_get").length;
  get("settings-back").click();
  await tick();
  assert.equal(get("settings-saved-revision").textContent, "new");
  assert.ok(calls.filter(c => c === "config_get").length > reads);
  assert.equal(calls.includes("config_apply"), false);
});

test("closing during a duplicate check does not create an unresolved write or block the next addition", async () => {
  const { ui, owner, get, select, calls } = await settings();
  const slow = Promise.withResolvers();
  const invoke = window.__TAURI_INTERNALS__.invoke;
  window.__TAURI_INTERNALS__.invoke = method => { assert.equal(method, "config_get"); return slow.promise; };
  select("DeepSeek");
  get("settings-save").click();
  ui.leave();
  slow.resolve({ state: "editable", saved_revision: "rev" });
  await tick();
  window.__TAURI_INTERNALS__.invoke = invoke;
  assert.equal(get("settings-result").textContent, "");
  assert.equal(calls.includes("config_apply"), false);
  assert.ok(ui.create({ ack: owner, current }, assert.fail));
  await tick();
  ui.leave();
});

test("a late successful configuration receipt never submits the cleared credential or selects a model", async () => {
  const { ui, owner, get, select, calls, writes, refreshes } = await settings();
  ui.leave();
  let finished;
  assert.ok(ui.create({ ack: owner, current }, model => { finished = model; ui.leave(); }));
  await tick();
  select("DeepSeek");
  get("setup-password").value = "dummy-secret";
  get("setup-models").children.at(-1).selected = true;
  get("setup-model").value = "deepseek-v4-flash";
  get("settings-save").click();
  await tick();
  ui.leave();
  assert.equal(get("setup-password").value, "");
  writes.resolve({ saved_revision: "next", restart_required: false });
  await tick();
  ui.open(false);
  assert.match(get("settings-result").textContent, /配置已保存，凭据未保存/);
  assert.doesNotMatch(get("settings-result").textContent, /dummy-secret/);
  assert.equal(calls.filter(c => c === "config_apply").length, 2);
  assert.equal(calls.includes("credential_set"), false);
  assert.equal(refreshes(), 1);
  assert.equal(finished, undefined);
  assert.equal(ui.goBack(), false);
});

test("only model changes invalidate a recoverable handoff, and a nested save rechecks the target", async ctx => {
  const { owner, get, panel, select, writes, calls } = settingsWindow();
  owner.capabilities.push("turn_handoff", "root_history", "task_history", "shared_context");
  // Both components must share the model creator registered by the control center.
  const { createComposer, createControlCenter } = await source("control-center", 'export { createComposer } from "./composer";');
  const tree_id = "1".repeat(32), run_id = "2".repeat(32);
  const selection = { driver: "native", provider: "a", model: item.model, role: "general", requested_mode: "agent",
    effective_mode: "agent", effective_permission: 15, backend_ref: "source" };
  const target = { ...selection, driver: "codex", provider: "b", model: "b/other", backend_ref: "previous" };
  const root = { tree_id, run_id: "3".repeat(32), head_seq: "9", selection, state: "completed", effort_locked: false };
  const session = { root, selectedTree: tree_id, workspace: "workspace", generation: 1, caughtUp: true, isRemoved: () => false,
    currentAgent: "native", connection: { status: "connected", negotiated: owner } };
  const metadata = { source: { seq: "1", selection }, target, base_seq: "9", bytes: 4,
    sha256: createHash("sha256").update("text").digest("hex"), confirmation_sha256: "a".repeat(64) };
  const include = ["2:2:1"], exclude = ["4:5:1"];
  const prepared = [], started = [];
  const receipt = Promise.withResolvers();
  const invoke = window.__TAURI_INTERNALS__.invoke;
  let revision = "rev";
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method === "config_get") {
      if (!revision) throw { code: "config_io_error" };
      return { ...await invoke(method, data), saved_revision: revision };
    }
    if (method === "read_shared_context") return { head_seq: "9", items: [...include, ...exclude].map(ref => ({
      ref, run_id: root.run_id, task_id: tree_id, admission_seq: "1", kind: "input", state: "eligible", pinned: false, confirmed: false,
    })) };
    if (method === "prepare_handoff") {
      const params = JSON.parse(data.__TAURI_TO_IPC_KEY__().params);
      prepared.push(params);
      if (params.context.fresh) {
        const fresh = { ...target };
        delete fresh.backend_ref;
        return { ...metadata, target: fresh, base_seq: "12", body: "text", confirmation_sha256: "c".repeat(64),
          plan: { action: "replace", reason: "handoff_resume_unverified", sent: [], skipped: exclude, omitted_count: 0,
            import: { refs: include, mode: "local" } } };
      }
      return { ...metadata, body: "text", plan: { action: "resume", sent: include, skipped: params.context.exclude ?? [], omitted_count: 0 } };
    }
    if (method === "start_turn") {
      const call = data.__TAURI_TO_IPC_KEY__();
      if (call.prepare) return run_id;
      started.push(JSON.parse(call.params));
      return { tree_id, run_id };
    }
    if (method === "get_turn_handoff") return receipt.promise;
    return invoke(method, data);
  };
  const composer = createComposer(session, new Element("button"), new Element("button"));
  const update = createControlCenter(session, composer, assert.fail);
  composer.update();
  update();
  await tick();
  const stage = get("compose-stage");
  const fields = stage.querySelector(".manual-binding");
  const driver = fields.querySelector("select");
  const model = fields.querySelectorAll("input").find(input => input.placeholder === "provider/model");
  const input = stage.querySelector("#draft");
  function edit(control, value) { control.value = value; control.oninput(); }
  edit(driver, target.driver);
  edit(model, target.model);
  edit(input, "original");
  const cards = get("conversation-cards");
  const confirm = () => cards.querySelector(".handoff").querySelector(".primary");
  stage.querySelector(".preview-handoff").click();
  await ctx.waitFor(() => assert.equal(confirm().disabled, false));
  const details = cards.querySelector(".shared-plan").querySelector("details");
  details.open = true;
  details.ontoggle();
  await tick();
  const [first, second] = cards.querySelectorAll(".shared-row");
  first.querySelectorAll("button")[0].click();
  second.querySelectorAll("button")[1].click();
  cards.querySelectorAll("button").find(b => b.textContent === "重新准备").click();
  await ctx.waitFor(() => assert.equal(confirm().disabled, false));
  confirm().click();
  await ctx.waitFor(() => assert.equal(started.length, 1));
  assert.deepEqual(started[0].handoff.context, { ...prepared[0].context, include, exclude });
  session.root = { ...root, run_id, start_seq: "10", head_seq: "12", state: "failed", handoff_state: "unconfirmed" };
  composer.update();
  edit(input, "newer");
  receipt.resolve({ ...metadata, state: "unconfirmed", effective_binding: metadata.source, reason: "handoff_resume_unverified" });
  await tick();
  const restore = stage.querySelector(".activity").querySelectorAll("button").find(b => b.textContent === "恢复原问题和选排");
  assert.ok(restore && !restore.hidden && restore.disabled);
  const menu = stage.querySelector(".model-picker");
  const cancel = () => panel.oncancel({ target: panel, preventDefault() {} });
  for (const [route, exit] of [
    ["add", () => get("settings-dismiss").click()], ["add", cancel], ["add", () => get("settings-close").click()],
    ["manage", () => { get("settings-back").click(); get("settings-dismiss").click(); }],
    ["ordinary", () => { cancel(); cancel(); }], ["nested", () => get("settings-back").click()], ["nested", cancel],
  ]) {
    if (route === "ordinary") get("open-settings").click();
    else {
      menu.showPopover();
      await tick();
      if (route === "nested") menu.querySelector(".model-navigation").children.at(-1).click();
      else composer.modelLinks[route].click();
    }
    await tick();
    assert.ok(panel.open, route);
    if (route === "manage" || route === "ordinary") {
      get("settings-providers").click();
      await tick();
    }
    select("DeepSeek");
    get("setup-password").value = "discard";
    exit();
    assert.equal(panel.open, false, route);
    assert.equal(get("setup-password").value, "");
    assert.equal(input.value, "newer");
    assert.ok(!restore.hidden && restore.disabled, route);
    assert.equal(prepared.length, 2);
  }
  edit(input, "");
  assert.equal(restore.disabled, false);
  restore.click();
  await ctx.waitFor(() => assert.equal(confirm().disabled, false));
  assert.equal(input.value, "original");
  assert.equal(driver.value, target.driver);
  assert.equal(model.value, target.model);
  assert.deepEqual(prepared[2], { ...prepared[0], context: { ...prepared[0].context, fresh: true, include, exclude } });
  assert.equal(confirm().textContent, "压缩并新开会话");
  const stale = confirm();
  revision = undefined;
  get("open-settings").click();
  await tick();
  assert.equal(get("settings-badge").textContent, "读取失败");
  get("settings-close").click();
  assert.equal(confirm(), stale);
  revision = "changed-externally";
  get("open-settings").click();
  await tick();
  get("settings-close").click();
  assert.equal(cards.querySelector(".handoff"), undefined);
  stale.click();
  await tick();
  assert.equal(started.length, 1);

  // A nested save must still recheck the running catalog before selecting.
  // This fixture deliberately omits the new model from that catalog.
  menu.showPopover();
  await tick();
  menu.querySelector(".model-navigation").children.at(-1).click();
  await tick();
  select("DeepSeek");
  get("setup-key").value = "";
  get("setup-models").children.at(-1).selected = true;
  get("setup-model").value = "deepseek-v4-flash";
  const catalogs = () => calls.filter(method => method === "config_catalog").length;
  const before = catalogs();
  get("settings-save").click();
  await tick();
  assert.equal(catalogs(), before);
  writes.resolve({ saved_revision: "saved", restart_required: false });
  await tick();
  assert.equal(panel.open, false);
  assert.equal(catalogs(), before + 1);
  assert.match(stage.querySelector(".feedback").textContent, /准入条件无法核实/);
  assert.equal(model.value, target.model);
  assert.equal(input.value, "original");
  assert.equal(started.length, 1);
});
