import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { test } from "node:test";
import { source, markup } from "./test-bundle.mjs";

// Only the controls and events used by the model selectors and setup form.
class Element extends EventTarget {
  constructor(tag) { super(); this.tag = tag; }
  children = [];
  dataset = {};
  attributes = new Map();
  value = "";
  textContent = "";
  get firstChild() {
    return this.textContent ? { textContent: this.textContent, replaceWith: node => {
      this.textContent = "";
      this.prepend(node);
    } } : this.children[0];
  }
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
  add(item) {
    this.append(item);
    if (this.tag === "select" && this.length === 1) { this.value = item.value; this.selectedIndex = 0; }
  }
  setCustomValidity() {}
  before(...items) { this.parentElement.append(...items); }
  after(...items) { this.parentElement.append(...items); }
  setAttribute(key, value) {
    this.attributes.set(key, value);
    if (key === "data-panel") this.dataset.panel = value;
    this.notify?.(key);
  }
  getAttribute(key) { return this.attributes.get(key); }
  hasAttribute(key) { return this.attributes.has(key); }
  removeAttribute(key) { this.attributes.delete(key); }
  append(...items) {
    for (const item of items) if (item instanceof Element) {
      // The instance selector moves between saved and new connection headings.
      const siblings = item.parentElement?.children;
      if (siblings?.includes(item)) siblings.splice(siblings.indexOf(item), 1);
      item.parentElement = this;
    }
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
    if (selector.endsWith(":not([hidden])") && this.hidden) return false;
    if (selector === "label span") return this.tag === "span" && this.parentElement?.tag === "label";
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
  close() { this.open = false; this.onclose?.(); }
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
  globalThis.document = Object.assign(new EventTarget(), { createElement: tag => tag === "select" ? new HTMLSelectElement(tag)
    : tag === "details" ? new HTMLDetailsElement(tag) : tag === "button" ? new HTMLButtonElement(tag) : new Element(tag),
    createElementNS: (_, tag) => new Element(tag) });
  globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: "zh", setTimeout, clearTimeout });
}
globalThis.HTMLElement = globalThis.Element = Element;
globalThis.HTMLButtonElement = class extends Element {};
globalThis.MutationObserver = class {
  constructor(callback) { this.callback = callback; }
  observe(target, { attributeFilter }) {
    target.notify = attributeName => {
      if (attributeFilter.includes(attributeName)) queueMicrotask(() => this.callback([{ target, attributeName, type: "attributes" }]));
    };
  }
};
globalThis.InputEvent = class extends Event {};
globalThis.HTMLDetailsElement = class extends Element {};
globalThis.HTMLSelectElement = class extends Element {
  get selectedOptions() { return this.options.filter(option => option.value === this.value); }
};
globalThis.HTMLTextAreaElement = class extends Element {};
globalThis.Option = class extends Element {
  constructor(label, value) { super("option"); this.textContent = label; this.value = value; }
  get text() { return this.textContent; }
};
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
// The settings panel also initializes the accent picker in this DOM.
globalThis.getComputedStyle = () => ({ getPropertyValue: name => name === "--accent" ? "#BCA8FF" : "" });
const tick = () => new Promise(resolve => setImmediate(resolve));
const negotiated = (capabilities = ["core", "profiles", "inspection"]) =>
  ({ major: 2, minor: 0, mode: "persistent", instance_id: "a".repeat(32), capabilities });
const item = { provider_id: "a", driver: "native", model: "a/vendor/m", efforts: ["low", "high"] };
const page = () => ({ view: "saved", basis: "saved", main: item.model, items: [structuredClone(item)] });
const current = () => true;
// Component bundles have their own catalog session. Main normally connects it
// when Core negotiates the window. Exercise the full startup refresh separately.
async function catalogSource(owner, name, extra = "") {
  const bundle = await source(name, extra + '\nexport { connectCatalog, currentCatalog, observeCatalogRevision } from "./provider-catalog";'
    + '\nexport { clearInspections } from "./discovery-cache";'
    + '\nexport { refreshInspection } from "./provider-refresh";');
  bundle.connectCatalog(owner, () => bundle.clearInspections(owner));
  return bundle;
}
function escape(menu, options = {}) {
  const event = { key: "Escape", stopPropagation() {}, preventDefault() { this.defaultPrevented = true; }, ...options };
  menu.onkeydown(event);
  assert.ok(event.defaultPrevented);
}

test("settings header exposes a live save status and the model footer offers Back before the creation action", () => {
  const ids = ["settings-panel", "settings-save-status", "settings-close", "settings-actions", "settings-back", "settings-save"];
  const positions = ids.map(id => markup.get(id).index);
  assert.deepEqual(positions, positions.toSorted((a, b) => a - b));
  assert.equal(markup.get("settings-panel").tag, "dialog");
  assert.equal(markup.get("settings-actions").tag, "footer");
  assert.ok(markup.get("settings-close").attrs["data-en-title"]);
  const { attrs } = markup.get("settings-save-status");
  assert.equal(attrs.role, "status");
  assert.equal(attrs["aria-live"], "polite");
  assert.equal(markup.get("settings-back").tag, "button");
  assert.equal(markup.get("settings-save").tag, "button");
});

test("Settings shows the draft reason, keeps request IDs out of the row and only discards an unlocked draft", async () => {
  const { owner, get } = settingsWindow();
  get("settings-home").append(get("settings-drafts"));
  const { createControlCenter, openEdit } = await source("control-center", 'export { openEdit } from "./edit-queue";');
  const session = { workspace: "work", connection: { status: "connected", negotiated: owner } };
  const modelLinks = { add: new Element("button"), manage: new Element("button"), navigate: fn => fn };
  createControlCenter(session, { modelLinks, refreshModels() {}, attachDefaults: () => () => {} }, assert.fail);
  const target = { workspace: "work", scope: "project", kind: "workflow", persistent: true };
  const pending = openEdit({ ...target, id: "a", location: "First" }, "a1");
  pending.change({}, {}, { immediate: true, run: async ctx => {
    ctx.remember({ origin_instance: owner.instance_id, request_id: "a".repeat(32), method: "workflow_save" });
    ctx.unknown("Check the original request");
  } });
  const editable = openEdit({ ...target, id: "b", location: "Second" }, "b1");
  editable.change({}, {}, { reason: "Missing name" });
  await tick();
  get("settings-drafts").click();
  const page = get("settings-drafts-page");
  const [first, second] = page.querySelectorAll(".settings-retained");
  assert.equal(first.querySelector("p").textContent, "Check the original request");
  assert.equal(first.querySelector("button").disabled, true);
  assert.equal(second.querySelector("p").textContent, "Missing name");
  second.querySelector("button").click();
  assert.equal(page.querySelectorAll(".settings-retained").length, 1);
  assert.equal(pending.read().receipt.request_id, "a".repeat(32));
  assert.equal(editable.read(), undefined);
});

test("Settings releases a superseded config ticket only after verifying its result and preserves newer input", async () => {
  const { owner, get } = settingsWindow();
  get("settings-home").append(get("settings-drafts"));
  const { createControlCenter, openEdit, checkpoint } = await source("control-center", 'export { openEdit, checkpoint } from "./edit-queue";');
  const session = { workspace: "work", connection: { status: "connected", negotiated: owner } };
  const modelLinks = { add: new Element("button"), manage: new Element("button"), navigate: fn => fn };
  createControlCenter(session, { modelLinks, refreshModels() {}, attachDefaults: () => () => {} }, assert.fail);
  const target = { workspace: "work", scope: "agent.json", kind: "provider", persistent: true, resource: "config" };
  const handle = openEdit({ ...target, id: "a", location: "First" }, "old");
  const other = openEdit({ ...target, id: "b", location: "Second" }, "old");
  const ticket = { origin_instance: owner.instance_id, request_id: "b".repeat(32), method: "config_apply" };
  handle.change({ name: "sent" }, {}, { immediate: true, run: async ctx => {
    ctx.remember(ticket, { file: "agent.json", provider: "a" });
    ctx.unknown("Check original");
  } });
  await tick();
  handle.change({ name: "newer" }, { name: "newer" });
  const calls = [];
  let state;
  window.setTimeout = fn => setImmediate(fn);
  window.__TAURI_INTERNALS__ = { async invoke(method, data) {
    calls.push([method, data.params]);
    if (method === "config_get") return { state: "editable", active_file: "agent.json", saved_revision: "e".repeat(64),
      provider: { id: state === "wrong target" ? "b" : "a" } };
    if (["pending", "unknown", "not_found"].includes(state)) return { command_receipt: { state } };
    return { command_receipt: { state: "done", reply: JSON.stringify({ kind: "result",
      request_id: state === "wrong ticket" ? "d".repeat(32) : ticket.request_id,
      value: { config_write: { saved_revision: "c".repeat(64), restart_required: false } } }) } };
  } };
  get("settings-drafts").click();
  const page = get("settings-drafts-page");
  const button = label => page.querySelectorAll("button").find(b => b.textContent === label);
  for (state of ["pending", "unknown", "not_found", "wrong ticket", "wrong target", "done"]) {
    assert.equal(other.blocked(), true);
    assert.equal(button("放弃此稿").disabled, true);
    button("核实原回执").click();
    await tick();
    await tick();
    assert.equal(handle.read().base, "old");
    assert.deepEqual(handle.read().raw, { name: "newer" });
  }
  assert.equal(other.blocked(), false);
  assert.match(handle.read().reason, /原请求已完成/);
  assert.deepEqual(calls.filter(([method]) => method !== "get_command_receipt"), Array(2).fill(["config_get", { provider_id: "a" }]));
  assert.equal(checkpoint().blockers.length, 1);
  button("放弃此稿").click();
  assert.deepEqual(checkpoint().blockers, []);
});

test("only model menus opt into Close and Back, and cancel leaves the original value intact", async () => {
  resetWindow();
  const { createChoice } = await source("choice");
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

test("Chinese composition and final filter events stay inside choices and provider catalogs", async () => {
  resetWindow();
  const { createChoice, catalogTools } = await source("choice", 'export { catalogTools } from "./official-list";');
  const choice = createChoice({ label: "Model", current, value: "", items: [], onPick: assert.fail });
  choice.menu.showPopover();
  for (const node of [choice.menu, catalogTools(true).tools, catalogTools(false).tools]) {
    const search = node.querySelector("input");
    let outerEdits = 0;
    for (const type of ["compositionstart", "input", "compositionend", "input", "change"]) {
      if (type === "compositionend") search.value = "模型";
      const event = new Event(type, { bubbles: true });
      let stopped = false;
      Object.defineProperty(event, "target", { value: search });
      event.stopPropagation = () => { stopped = true; };
      node.dispatchEvent(event);
      node["on" + type]?.(event);
      if (!stopped) outerEdits++;
    }
    assert.equal(outerEdits, 0);
  }
});

test("Back and Escape leave effort details first, including keyboard composition and repeat", async () => {
  resetWindow();
  const ack = negotiated();
  const { createModelChoice } = await catalogSource(ack, "model-choice");
  window.__TAURI_INTERNALS__ = { async invoke(method) { if (method === "config_get") return { saved_revision: "rev", main: item.model }; assert.equal(method, "config_catalog"); return page(); } };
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

test("manual workflow model entry returns without applying the draft", async () => {
  resetWindow();
  const { workflowModelChoice } = await source("workflow-model-choice");
  const field = workflowModelChoice({ ack: negotiated(["core", "workflows"]), kind: "star", current, generation: () => 1,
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
  resetWindow();
  const ack = negotiated();
  const { createModelChoice, registerModelCreator } = await catalogSource(ack, "model-choice");
  let request;
  let calls = 0;
  registerModelCreator(value => { request = value; });
  window.__TAURI_INTERNALS__ = { async invoke(method) { if (method === "config_get") return { saved_revision: "rev", main: item.model }; assert.equal(method, "config_catalog"); calls++; return page(); } };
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
    assert.equal(calls, 1);
    assert.equal(value.model, item.model);
  }
});

const settingsSource = owner => catalogSource(owner, "settings", 'export { createSettingsSaves } from "./settings-autosave";');
function settingsWindow(state = "editable", storage = new Map(), saved_revision = "rev") {
  resetWindow();
  globalThis.localStorage = { get length() { return storage.size; }, key: i => [...storage.keys()][i],
    getItem: key => storage.get(key) ?? null,
    setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key) };
  const nodes = new Map();
  for (const [id, { tag, attrs }] of markup) {
    const node = Object.assign(new Element(tag), { id, hidden: "hidden" in attrs });
    if (attrs["aria-controls"]) node.setAttribute("aria-controls", attrs["aria-controls"]);
    nodes.set(id, node);
  }
  const get = id => nodes.get(id);
  const panel = get("settings-panel"), form = get("setup-form");
  const main = new Element("main");
  main.dataset.panel = "agent";
  document.body = new Element("body");
  document.body.append(main, panel);
  document.getElementById = get;
  document.querySelector = selector => {
    const [id, child] = selector.split(" ");
    const root = id === "main" ? main : id.startsWith("#") ? get(id.slice(1)) : null;
    return child ? root?.querySelector(child) : root;
  };
  document.documentElement = { dataset: {}, style: { setProperty() {}, removeProperty() {} } };
  for (const [id, node] of nodes) {
    if (node === panel) continue;
    const owner = ["provider-list", "setup-network"].includes(id) ? get("settings-directory")
      : ["provider-search", "provider-check-all", "provider-update-all"].includes(id) ? get("providers-tools")
      : id === "provider-checked" ? get("provider-check-all")
      : id === "setup-provider-name" ? get("setup-detail")
      : ["setup-protocol", "setup-password"].includes(id) ? get("setup-http")
      : id === "setup-program" ? get("setup-official")
      : id === "setup-executable" ? get("setup-program")
      : id.startsWith("setup-") && node !== form ? form
      : ["settings-manage", "settings-edit-bindings"].includes(id) ? get("settings-home")
      : ["about-apache", "about-runtime", "about-tabler"].includes(id) ? get("about-notices")
      : id.startsWith("about-") && id !== "about-page" ? get("about-page") : panel;
    if (id === "setup-main") {
      node.type = "checkbox";
      get("setup-main-label").append(node);
    } else if (["input", "select"].includes(node.tag)) {
      const label = new Element("label");
      if (id === "setup-executable") label.append(new Element("span"));
      label.append(node);
      owner.append(label);
    } else owner.append(node);
  }
  get("details").append(new Element("h2"));
  get("setup-program").prepend(Object.assign(new Element("summary"), { hidden: true }));
  get("setup-check").append(new Element("p"), new Element("button"));
  function input(target) {
    const event = new InputEvent("input");
    Object.defineProperty(event, "target", { value: target });
    form.oninput(event);
    form.dispatchEvent(event);
  }
  const select = name => {
    const directory = get("provider-list");
    const search = get("provider-search");
    search.value = name;
    search.oninput(new InputEvent("input"));
    const option = directory.querySelectorAll(".provider-row").find(b => b.querySelector("bdi").textContent.includes(name) && !b.closest("[hidden]"));
    assert.ok(option, "visible setup option " + name);
    option.click();
  };
  function left() {
    assert.ok(!panel.querySelector(".provider-draft")?.open);
    assert.equal(get("setup-password").value, "");
  }
  const owner = negotiated();
  const calls = [], discoveries = [];
  const writes = Promise.withResolvers();
  const existing = { id: "a", enabled: true, protocol: "openai-chat",
    options: { baseURL: "https://example.invalid", apiKey: { source: "none" } } };
  let provider, model, mainRef = state === "missing" ? "" : item.model;
  window.__TAURI_INTERNALS__ = { async invoke(method, data) {
    calls.push(method);
    if (method === "config_get") return { state, saved_revision, main: mainRef,
      provider: data.params.provider_id === existing.id && state === "editable" ? existing : data.params.provider_id === provider?.id ? provider : undefined,
      model: model && data.params.model_key === model ? {} : undefined, runtime_revision: state === "missing" ? null : saved_revision };
    if (method === "config_catalog") return data.params.view === "running" ? { view: "running", basis: "running", main: mainRef, items: [] } : page();
    if (method === "official_models_discover") {
      const call = data.__TAURI_TO_IPC_KEY__();
      if (call.prepare) return "c".repeat(32);
      if (call.cancel) return;
      discoveries.push(call.params);
      return { product: call.params.product, programs: [], models: [], state: "missing", checked_at: "2026-12-01T00:00:00Z" };
    }
    if (method === "config_apply") {
      const command = data.__TAURI_TO_IPC_KEY__();
      if (command.prepare) return "b".repeat(32);
      const result = await writes.promise;
      const { ops } = JSON.parse(command.params);
      provider = { id: ops[0].provider_id, enabled: ops[0].fields.enabled ?? true };
      model = ops.find(op => op.op === "put_model")?.model_key;
      mainRef = ops.find(op => op.slot === "main")?.ref ?? mainRef;
      saved_revision = result.saved_revision;
      return result;
    }
    throw new Error(method);
  } };
  return { panel, get, owner, select, left, input, writes, calls, discoveries, storage };
}

const officialLevels = ["low", "medium", "high", "xhigh", "max", "ultra", "persistent", "Future.v2-A_b"];

function officialWindow(driver, storage) {
  const env = settingsWindow("editable", storage);
  window.setTimeout = (...args) => setTimeout(...args).unref();
  const revision = "d".repeat(64), installation = "b".repeat(64);
  const provider = { id: "work", driver, auth_mode: "local", executable: driver, enabled: true,
    model_ids: ["vendor/m", "other"], permission_mode: "approval", supported_efforts: { "vendor/m": ["low"], other: ["high"] } };
  const model = "work/vendor/m";
  const config = { state: "editable", saved_revision: revision, runtime_revision: revision, main: model, provider };
  const capabilities = Object.fromEntries(["root", "resume", "handoff", "child", "host_tasks", "plan", "explore", "web", "worktree"]
    .map(key => [key, { state: "allowed", reason: "supported" }]));
  const row = { model, provider_id: provider.id, driver, manual: true, capabilities, efforts: ["low"] };
  const report = { provider_id: provider.id, product: driver, expected_revision: revision, installation_id: installation,
    programs: [{ id: installation, source: "configured", state: "verified", version: "1.2.3", executable: driver }],
    models: [{ id: "vendor/m", efforts: [...officialLevels], default_effort: "medium" }, { id: "other", efforts: ["low"] }],
    state: "ok", checked_at: new Date(Date.now()).toISOString() };
  const reports = new Map([[provider.id, report]]);
  const queries = [], started = [];
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    env.calls.push(method);
    if (method === "config_get") return structuredClone({ ...config, provider: data.params.provider_id === provider.id ? provider : undefined });
    if (method === "config_catalog") return { view: data.params.view, basis: data.params.view, main: model, items: [structuredClone(row)] };
    const call = data.__TAURI_TO_IPC_KEY__();
    if (method === "official_models_discover") {
      if (call.prepare) return "c".repeat(32);
      if (call.cancel) return;
      queries.push(call.params);
      const result = call.params.provider_id ? reports.get(call.params.provider_id) : report;
      return { ...structuredClone(result), checked_at: new Date(Date.now()).toISOString() };
    }
    if (["official_cli_check", "official_account_read", "official_quota_read"].includes(method)) {
      if (call.prepare) return "detail" + env.calls.length;
      if (call.cancel) return;
      const base = { product: driver, provider_id: call.params.provider_id, saved_revision: config.saved_revision,
        checked_at: new Date(Date.now()).toISOString() };
      if (method === "official_quota_read") return { ...base, state: "ok", groups: [] };
      if (method === "official_account_read") return { ...base, state: "ok", auth_type: "chatgpt", plan: "plus" };
      const version = report.programs[0].version;
      return { ...base, local: { state: "detected", version, sha256: "match", verification: "known_sha256" },
        verified_version: version, compatibility: "verified", upstream: { state: "available", version }, update_available: false };
    }
    if (method === "start_turn") {
      if (call.prepare) return "e".repeat(32);
      started.push(JSON.parse(call.params));
      throw { code: "invalid_selection", request_id: call.ticket };
    }
    throw new Error(method);
  };
  return { ...env, model, provider, row, report, reports, config, queries, started, guard: { ack: env.owner, current } };
}

for (const driver of ["codex", "claude"]) {
  test(driver + " raw options survive projection and bridge validation without granting a manual value", async () => {
    const { owner, report, model } = officialWindow(driver);
    const { validOfficialModels, providerFieldsAllowed, profileSaveAllowed, validTurnOverrides } = await source("bridge",
      "export { validOfficialModels, providerFieldsAllowed, profileSaveAllowed, validTurnOverrides };");
    const params = { product: driver, provider_id: "work", expected_revision: report.expected_revision };
    const accepts = row => validOfficialModels(params, { ...report, models: [row] });
    const acceptsList = efforts => providerFieldsAllowed(owner, { driver, supported_efforts: { "vendor/m": efforts } }, true);
    assert.ok(accepts(report.models[0]) && acceptsList(officialLevels));
    assert.ok(!accepts({ ...report.models[0], default_effort: "Medium" }));
    assert.ok(!accepts({ id: "vendor/m", default_effort: "high" }));
    assert.ok(!validOfficialModels(params, { ...report, models: [report.models[0], report.models[0]] }));
    assert.ok(!validOfficialModels(params, { ...report, provider_id: "other" }));
    const max = Array.from({ length: 32 }, (_, i) => "Level" + i);
    assert.ok(accepts({ id: "m", efforts: max }) && acceptsList(max));
    for (const efforts of [[...max, "more"], ["low", "low"]]) {
      assert.equal(accepts({ id: "m", efforts }), false);
      assert.equal(acceptsList(efforts), false);
    }
    const good = [...officialLevels, "a".repeat(64)];
    for (const effort of [...good, "", "--flag", ".x", " bad", "bad\n", "a".repeat(65), "中", "a/b"]) {
      const expected = good.includes(effort);
      assert.equal(accepts({ id: "m", efforts: [effort] }), expected);
      assert.equal(acceptsList([effort]), expected);
      assert.equal(providerFieldsAllowed(owner, { model_efforts: { "vendor/m": effort } }, true), expected);
      assert.equal(validTurnOverrides({ driver, model, effort }), expected);
      assert.equal(profileSaveAllowed(owner, { profile: { binding: { driver, model }, fallbacks: [{ driver, model: "work/other", effort }] } }), expected);
    }
  });

  test(driver + " keeps other preferences and support lists when editing one reported model", async () => {
    const { owner, provider, config, queries, calls } = officialWindow(driver);
    provider.model_ids.reverse();
    provider.model_efforts = { "vendor/m": "Obsolete.v1", other: "high" };
    const { createOfficialModels } = await catalogSource(owner, "official-models");
    const editor = createOfficialModels(provider, config, () => owner, () => "workspace");
    assert.deepEqual(queries, []);
    await editor.live.update();
    editor.live.root.querySelector("button").click();
    await tick();
    assert.equal(queries.length, 1);
    const controls = editor.fields.querySelectorAll("select");
    const select = controls.find(node => node.getAttribute("aria-label")?.startsWith("vendor/m "));
    assert.equal(select.value, "Obsolete.v1");
    assert.ok(select.options.at(-1).disabled && select.options.at(-1).textContent.includes("未核实"));
    assert.deepEqual(select.options.slice(1, -1).map(option => option.value), officialLevels);
    assert.deepEqual(select.options.slice(1, -1).map(option => option.textContent),
      ["low", "medium · 程序默认", "high", "xhigh", "max", "ultra", "persistent", "Future.v2-A_b"]);
    assert.match(select.options.at(-1).textContent, /Obsolete\.v1/);
    assert.equal(editor.operations(), undefined);
    select.value = officialLevels.at(-1);
    select.oninput();
    assert.deepEqual(editor.operations(), [{ op: "put_provider", provider_id: provider.id, fields: {
      model_efforts: { "vendor/m": select.value, other: "high" }, supported_efforts: { "vendor/m": officialLevels, other: ["high"] },
    } }]);
    assert.equal(calls.includes("config_apply"), false);
  });

  test(driver + " composer sends the exact reported turn level without a save, and retains it after withdrawal", async () => {
    const { owner, get, model, report, config, queries, started, calls } = officialWindow(driver);
    window.__STARSCODE_SYSTEM_LANGUAGE__ = "en";
    const { createComposer, refreshInspection } = await catalogSource(owner, "composer");
    await refreshInspection({ ack: owner, id: "work", revision: config.saved_revision }, "models");
    const session = { workspace: "workspace", selectedTree: "", generation: 1, caughtUp: true, isRemoved: () => false, allows: () => false,
      connection: { status: "connected", negotiated: owner } };
    const composer = createComposer(session, new Element("button"), new Element("button"));
    composer.update();
    await tick();
    const stage = get("compose-stage"), menu = stage.querySelector(".model-picker");
    menu.showPopover();
    await tick();
    assert.equal(queries.length, 1);
    menu.querySelector(".model-sidebar").querySelectorAll("button").find(b => b.textContent === "work").click();
    await tick();
    assert.deepEqual(queries, [{ product: driver, provider_id: "work", expected_revision: config.saved_revision, timeout_ms: 10000 }]);
    const choice = menu.querySelectorAll(".choice-model").find(node => node.dataset.model === model);
    choice.focus();
    const steps = menu.querySelector(".model-efforts").querySelectorAll("button");
    assert.deepEqual(steps.slice(1).map(b => b.title), officialLevels);
    assert.deepEqual(steps.slice(1).map(b => b.textContent), ["low", "medium · Program default", "high", "xhigh", "max", "ultra", "persistent", "Future.v2-A_b"]);
    assert.equal(steps[0].getAttribute("aria-current"), "true");
    steps.at(-1).click();
    const input = stage.querySelector("#draft"), send = stage.querySelector(".send");
    input.value = "draft";
    input.oninput();
    assert.ok(!send.disabled);
    send.click();
    await tick();
    assert.equal(started.length, 1);
    assert.deepEqual(started[0], { driver, model, provider: "work", effort: "Future.v2-A_b", input: "draft", workspace: "workspace",
      mode: "agent", permission_tier: "full", prompt_language: "en" });
    assert.equal(queries.length, 1);
    assert.equal(input.value, "draft");
    menu.showPopover();
    await tick();
    assert.equal(menu.querySelector(".model-efforts").querySelectorAll("button").at(-1).title, "Future.v2-A_b");
    report.models = [];
    report.state = "empty";
    await refreshInspection({ ack: owner, id: "work", revision: config.saved_revision }, "models");
    composer.update();
    assert.ok(menu.open);
    assert.equal(menu.querySelector(".model-efforts").querySelectorAll("button").length, 1);
    assert.match(menu.querySelector(".model-efforts").querySelector("p").textContent, /Future.v2-A_b.*Unverified/);
    menu.hidePopover();
    assert.match(stage.querySelector(".model-level").textContent, /Future.v2-A_b.*Unverified/);
    send.click();
    await tick();
    assert.equal(started.length, 1);
    assert.equal(queries.length, 2);
    assert.equal(input.value, "draft");
    assert.match(stage.querySelector(".feedback").textContent, /Could not verify/);
    const recheck = stage.querySelector(".turn-recovery").querySelectorAll("button").find(button => button.textContent === "Recheck effort");
    assert.ok(recheck);
    recheck.click();
    await tick();
    assert.equal(started.length, 1);
    assert.equal(input.value, "draft");
    assert.match(stage.querySelector(".model-level").textContent, /Future.v2-A_b.*Unverified/);
    const reads = calls.length;
    owner.capabilities = ["core"];
    recheck.click();
    await tick();
    assert.equal(calls.length, reads);
    assert.equal(calls.includes("config_apply"), false);
  });
}

test("official foreground checks share one inspection and isolate revisions, installations, models and connections", async ctx => {
  const { owner, guard, model, provider, config, queries, report } = officialWindow("claude");
  const { verifyOfficialEffort, stillReported, cachedOfficial } = await catalogSource(owner, "official-effort",
    'export { cachedOfficial } from "./discovery-cache";');
  const { saved_revision: revision } = config;
  const sourceReceipt = { ack: owner, revision, basis: "running", installation: report.installation_id, model };
  const target = { driver: "claude", model, effort: "persistent" };
  const check = (changes = {}, grant = guard) => verifyOfficialEffort(grant, { ...target, ...changes });
  let now = Date.now();
  ctx.mock.method(Date, "now", () => now);
  provider.model_efforts = { "vendor/m": "persistent" };
  provider.supported_efforts["vendor/m"].push("persistent", "Forged");
  assert.equal(await check({ effort: "low" }), true);
  assert.equal(await check({ effort: "high", profile: true }), true);
  assert.equal(await check({ effort: "--flag" }), false);
  assert.equal(await check({ basis: "prospective" }), false);
  assert.equal(await check({ source: sourceReceipt }, { ack: negotiated(), current }), false);
  assert.equal(await check({ source: sourceReceipt, model: "work/other" }), false);
  assert.equal(await check({ source: { ...sourceReceipt, revision: "a".repeat(64) } }), false);
  assert.equal(await check({}, { ack: negotiated(["core", "profiles"]), current }), false);
  document.hidden = true;
  assert.equal(await check(), false);
  document.hidden = false;
  provider.enabled = false;
  assert.equal(await check(), false);
  provider.enabled = true;
  provider.auth_mode = "isolated";
  assert.equal(await check(), false);
  provider.auth_mode = "local";
  assert.deepEqual(queries, []);
  assert.deepEqual(await Promise.all([check(), check({ effort: undefined }), check({ basis: "saved", profile: true })]), [true, true, true]);
  assert.equal(queries.length, 1);
  assert.ok(stillReported(sourceReceipt, "claude", model, "persistent"));
  assert.equal(await check({ effort: "Forged" }), false);
  assert.equal(await check({ model: "work/other" }), false);
  assert.equal(await check({ source: { ...sourceReceipt, installation: "c".repeat(64) } }), false);
  assert.equal(cachedOfficial(negotiated(), "work", "claude", revision, "running"), undefined);
  assert.equal(cachedOfficial(owner, "work", "claude", revision, "prospective"), undefined);
  assert.equal(cachedOfficial(owner, "work", "codex", revision, "running"), undefined);
  assert.equal(cachedOfficial(owner, "elsewhere", "claude", revision, "saved"), undefined);
  now += 299999;
  assert.equal(await check(), true);
  assert.equal(queries.length, 1);
  now++;
  report.state = "failed";
  report.models = [];
  assert.equal(stillReported(sourceReceipt, "claude", model, "persistent"), false);
  assert.equal(await check(), false);
  assert.equal(queries.length, 2);
  now += 29999;
  assert.equal(await check(), false);
  assert.equal(queries.length, 3);
  now++;
  report.state = "empty";
  assert.equal(await check(), false);
  now += 299999;
  assert.equal(await check(), false);
  assert.equal(queries.length, 4);
  now++;
  report.state = "ok";
  report.models = [{ id: "vendor/m", efforts: ["persistent"] }];
  assert.equal(await check({ source: sourceReceipt }), true);
  assert.equal(queries.length, 5);
});

test("a changed revision drops old replies while leaving a view keeps the shared inspection alive", async () => {
  const { guard, owner, config, model, report } = officialWindow("claude");
  const { verifyOfficialEffort, watchInspection, cachedOfficial, observeCatalogRevision } = await catalogSource(owner, "official-effort",
    'export { cachedOfficial } from "./discovery-cache"; export { watchInspection } from "./foreground-inspections";');
  const replies = [], cancelled = [];
  const invoke = window.__TAURI_INTERNALS__.invoke;
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method !== "official_models_discover") return invoke(method, data);
    const call = data.__TAURI_TO_IPC_KEY__();
    if (call.prepare) return "fetch" + replies.length;
    if (call.cancel) return cancelled.push(call.cancel);
    const reply = Promise.withResolvers();
    replies.push(reply);
    return reply.promise;
  };
  const verify = () => verifyOfficialEffort(guard, { driver: "claude", model, effort: "persistent" });
  const read = () => cachedOfficial(owner, "work", "claude", config.saved_revision, "running");
  const first = verify();
  await tick();
  assert.equal(replies.length, 1);
  document.hidden = true;
  document.dispatchEvent(new Event("visibilitychange"));
  assert.deepEqual(cancelled, []);
  document.hidden = false;
  const old = structuredClone(report);
  config.saved_revision = config.runtime_revision = report.expected_revision = "e".repeat(64);
  observeCatalogRevision(owner, config.saved_revision, config.runtime_revision);
  assert.deepEqual(cancelled, ["fetch0"]);
  const states = [];
  const peer = watchInspection({ ack: owner, id: "work", driver: "claude", current }, "models", state => states.push(state));
  const second = peer.refresh(true);
  const third = verify();
  await tick();
  replies[0].resolve(old);
  assert.equal(await first, false);
  await tick();
  assert.equal(replies.length, 2);
  assert.equal(read(), undefined);
  peer.dispose();
  assert.deepEqual(cancelled, ["fetch0"]);
  replies[1].resolve({ ...report, models: [{ id: "vendor/m", efforts: ["persistent"] }] });
  await second;
  assert.equal(states.at(-1).status, "pending");
  assert.equal(await third, true);
  assert.deepEqual(read().models[0].efforts, ["persistent"]);
  assert.equal(replies.length, 2);
});

function foregroundClock(ctx) {
  let now = Date.now();
  const tasks = new Map();
  ctx.mock.method(Date, "now", () => now);
  window.setTimeout = (fn, delay) => {
    tasks.set(fn, now + delay);
    return fn;
  };
  window.setInterval = (fn, delay) => {
    const run = () => { tasks.set(run, now + delay); fn(); };
    tasks.set(run, now + delay);
    return run;
  };
  window.clearInterval = window.clearTimeout = fn => tasks.delete(fn);
  return {
    tasks,
    async advance(ms) {
      now += ms;
      for (const [run, due] of [...tasks]) if (due <= now && tasks.delete(run)) run();
      await tick();
    },
    async hide(hidden) {
      document.hidden = hidden;
      document.dispatchEvent(new Event("visibilitychange"));
      await tick();
    },
  };
}

test("setup reports the actual program check and discards a late result when the selected connection changes", async () => {
  const { owner, get } = settingsWindow();
  window.__STARSCODE_SYSTEM_LANGUAGE__ = "en";
  const { officialSetup } = await source("official-setup");
  const root = get("setup-check"), program = new Element("input");
  const status = root.querySelector("p");
  const checks = [];
  let connection = owner, product = "codex";
  program.value = "codex";
  window.__TAURI_INTERNALS__.invoke = async (method, args) => {
    assert.equal(method, "official_setup_check");
    const call = args.__TAURI_TO_IPC_KEY__();
    if (call.prepare) return "check" + checks.length;
    if (call.cancel) return;
    assert.deepEqual(call.params, { product, timeout_ms: 10000 });
    const reply = Promise.withResolvers();
    checks.push(reply);
    return reply.promise;
  };
  const check = officialSetup(root, () => connection, () => product, program);
  const report = (product, version, verification) => ({ product, policy: "compatible", checked_at: "2026-01-02T03:04:05Z",
    local: { state: "detected", sha256: "match", version, verification }, verified_version: version });
  const first = check.update(true);
  await tick();
  check.stop();
  connection = negotiated();
  product = "antigravity";
  program.value = "agy";
  const second = check.update(true);
  await tick();
  checks[1].resolve(report(product, "1.5.30", "windows_signature"));
  await second;
  assert.match(status.textContent, /agy 1\.5\.30.*Windows publisher signature.*does not verify sign-in/);
  const accepted = status.textContent;
  checks[0].resolve(report("codex", "0.171.0", "known_sha256"));
  await first;
  assert.equal(status.textContent, accepted);
  const failed = check.update(true);
  await tick();
  checks[2].resolve({ product, policy: "unchecked", checked_at: "2026-01-02T03:04:05Z", verified_version: "1.5.30",
    local: { state: "unknown", sha256: "mismatch" } });
  await failed;
  assert.match(status.textContent, /origin or CLI identity.*Choose a verified native CLI/);
  assert.doesNotMatch(status.textContent, /1\.5\.30|Windows publisher signature/);
  const incompatible = check.update(true);
  await tick();
  checks[3].reject({ code: "config_invalid", failure: {
    category: "version", code: "version_mismatch", source: "agentenv", stage: "initialize", retryable: false,
  } });
  await incompatible;
  assert.match(root.querySelector(".failure-summary").textContent, /version information failed validation/);
  assert.match(status.textContent, /Choose a verified native CLI/);
  assert.equal(program.value, "agy");
  check.stop();
});

test("only logged inspection methods can attach a diagnostic ID to a matched error", async () => {
  settingsWindow();
  const { invokeInspectionOnce } = await source("bridge", "export { invokeInspectionOnce };");
  const ticket = "1".repeat(32), correlation_id = "a".repeat(32);
  const error = { code: "inspection_busy", request_id: ticket };
  window.__TAURI_INTERNALS__.invoke = async (_method, args) => {
    assert.equal(args.__TAURI_TO_IPC_KEY__().ticket, ticket);
    throw { ...error, correlation_id };
  };
  for (const method of ["model_metadata_refresh", "official_cli_update_apply", "official_cli_update_preview", "official_account_read",
    "official_quota_read", "provider_probe", "acp_inspect"]) {
    const logged = ["official_quota_read", "provider_probe", "acp_inspect"].includes(method);
    await assert.rejects(invokeInspectionOnce(method, { ticket, params: {} }), failure => {
      assert.deepEqual(failure, logged ? { ...error, correlation_id } : error);
      return true;
    });
  }
});

test("both CLI bridges reject mismatched, missing and untrusted verification markers", async () => {
  const { owner } = settingsWindow();
  const { official_cli_check, official_setup_check } = await source("bridge");
  const base = { product: "codex", checked_at: "2026-01-02T03:04:05Z", verified_version: "2.9.1" };
  const request = { ack: owner, current, signal: new AbortController().signal };
  const saved = { provider_id: "work", saved_revision: "f".repeat(64), compatibility: "verified",
    upstream: { state: "not_checked", checked_at: null }, update_available: null };
  const call = () => official_cli_check({ ...request, params: { provider_id: "work", expected_revision: saved.saved_revision } });
  const setup = () => official_setup_check({ ...request, params: { product: "codex" } });
  let local = { state: "detected", version: "2.9.1", sha256: "match" };
  window.__TAURI_INTERNALS__.invoke = async (method, args) => {
    if (args.__TAURI_TO_IPC_KEY__().prepare) return "check";
    return { ...base, local, ...(method === "official_cli_check" ? saved : { policy: "compatible" }) };
  };
  for (const verification of [undefined, null, "read_failed", "private-marker"]) {
    if (verification !== undefined) local.verification = verification;
    await assert.rejects(call(), { code: "protocol_error" });
    await assert.rejects(setup(), { code: "protocol_error" });
  }
  for (const verification of ["known_sha256", "windows_signature"]) {
    local.verification = verification;
    assert.equal((await call()).local.verification, verification);
    assert.equal((await setup()).local.verification, verification);
  }
  base.product = "kimi-code";
  await assert.rejects(call(), { code: "protocol_error" });
  base.product = "codex";
  local = { state: "detected", version: "2.9.1", sha256: "not_applicable" };
  await assert.rejects(call(), { code: "protocol_error" });
  await assert.rejects(setup(), { code: "protocol_error" });
  saved.compatibility = "unknown";
  assert.equal((await call()).local.version, "2.9.1");
  local.verification = "windows_signature";
  await assert.rejects(call(), { code: "protocol_error" });
});

test("an unverified default installation leaves the path untouched even when a verified alternative exists", async () => {
  const { owner, report, queries, calls, get } = officialWindow("codex");
  const { officialDiscovery } = await source("official-discovery");
  const path = get("setup-executable"), versions = get("setup-versions");
  path.value = "codex";
  delete report.provider_id;
  delete report.expected_revision;
  delete report.installation_id;
  report.state = "unverified";
  report.models = [];
  report.failure = { source: "agentenv", stage: "initialize", category: "version", code: "digest_mismatch", retryable: false };
  report.programs[0].executable = "C:\\verified\\codex.exe";
  report.programs.unshift({ id: "c".repeat(64), state: "unverified", source: "path" });
  const live = officialDiscovery({ connection: () => owner, program: path, product: () => "codex", setup: { versions, status() {} } });
  await live.update();
  live.root.querySelector("button").click();
  await tick();
  assert.equal(path.value, "codex");
  assert.equal(live.automaticProgram(), undefined);
  const select = versions.querySelector("select");
  assert.ok(select.options[1].disabled && !select.options[2].disabled);
  assert.match(live.root.querySelector("p").textContent, /未能核实程序来源.*安装版本.*重选已校验/);
  select.value = report.programs[1].id;
  select.oninput(new InputEvent("input"));
  assert.equal(path.value, "codex");
  assert.equal(queries.length, 1);
  assert.ok(calls.every(method => method === "official_models_discover"));
  live.stop();
});

test("unsaved official setup and paused edits never own a periodic model lookup", async ctx => {
  const { owner, provider, config, queries, calls, panel } = officialWindow("codex");
  const { officialDiscovery } = await catalogSource(owner, "official-discovery");
  const clock = foregroundClock(ctx);
  const target = { connection: () => owner, product: () => "codex" };
  const setup = officialDiscovery(target);
  panel.append(setup.root);
  await setup.update();
  await clock.advance(300000);
  await clock.hide(true);
  await clock.hide(false);
  await setup.update();
  assert.deepEqual(calls, []);
  setup.stop();
  const saved = officialDiscovery({ ...target, saved: { provider, revision: config.saved_revision } });
  panel.append(saved.root);
  await saved.update();
  await saved.update();
  assert.deepEqual(queries, []);
  saved.root.querySelector("button").click();
  await tick();
  assert.equal(queries.length, 1);
  saved.pause();
  assert.ok(saved.result());
  await clock.advance(300000);
  assert.equal(queries.length, 1);
  await saved.update();
  assert.ok(saved.result());
  assert.equal(queries.length, 1);
  saved.root.querySelector("button").click();
  await tick();
  assert.equal(queries.length, 2);
  saved.stop();
  assert.equal(clock.tasks.size, 0);
  assert.ok(calls.every(method => ["config_get", "official_models_discover"].includes(method)));
});

test("hiding an existing provider with a new model draft cancels the manual preview without resuming or saving", async ctx => {
  const { owner, panel, provider, report, get, calls, queries } = officialWindow("codex");
  const clock = foregroundClock(ctx);
  provider.executable = report.programs[0].executable = "C:\\fixture\\codex.exe";
  const { createSettings, createSettingsSaves } = await settingsSource(owner);
  const invoke = window.__TAURI_INTERNALS__.invoke;
  const previews = [], cancelled = [];
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method !== "official_models_discover") return invoke(method, data);
    const call = data.__TAURI_TO_IPC_KEY__();
    if (call.prepare) return "fetch" + previews.length;
    if (call.cancel) return cancelled.push(call.cancel);
    if (call.params.provider_id) return invoke(method, data);
    const reply = Promise.withResolvers();
    previews.push(reply);
    return reply.promise;
  };
  const ui = createSettings({ add: {}, manage: {}, state: {} }, () => {}, () => {}, () => {}, () => "workspace", createSettingsSaves());
  ui.update({ status: "connected", negotiated: owner });
  await tick();
  panel.open = true;
  ui.open(false);
  await tick();
  const host = get("settings-editor");
  const fields = host.querySelector(".provider-fields");
  assert.ok(fields, get("settings-status").textContent);
  const custom = fields.querySelector(".catalog-entry");
  custom.value = "new-id";
  const event = new InputEvent("input");
  Object.defineProperty(event, "target", { value: custom });
  fields.oninput(event);
  host.dispatchEvent(event);
  const live = fields.querySelector(".official-discovery");
  const [retry, browse] = live.querySelectorAll("button");
  assert.equal(browse.hidden, false);
  browse.click();
  await tick();
  assert.equal(previews.length, 1);
  assert.equal(browse.disabled, true);
  await clock.hide(true);
  await clock.hide(false);
  previews[0].resolve({ ...report, provider_id: undefined, expected_revision: undefined,
    programs: [{ ...report.programs[0], source: "path", executable: "C:\\alternate\\codex.exe" }] });
  await tick();
  assert.deepEqual(cancelled, ["fetch0"]);
  assert.equal(browse.disabled, false);
  assert.doesNotMatch(retry.textContent, /取消/);
  assert.equal(live.querySelector("select").options.length, 0);
  assert.equal(custom.value, "new-id");
  assert.equal(fields.querySelector(".provider-executable").value, provider.executable);
  browse.click();
  await tick();
  assert.equal(previews.length, 2);
  await clock.hide(true);
  previews[1].reject({ code: "cancelled" });
  await tick();
  await clock.hide(false);
  assert.deepEqual(cancelled, ["fetch0", "fetch1"]);
  assert.equal(browse.disabled, false);
  assert.doesNotMatch(retry.textContent, /取消/);
  await clock.advance(300000);
  assert.equal(previews.length, 2);
  assert.deepEqual(queries, []);
  assert.ok(!calls.includes("config_apply"));
  ui.leave();
});

test("startup, scheduled and manual checks share successful, empty and failed results across views", async ctx => {
  const { owner, report, config, provider, queries, calls } = officialWindow("codex");
  const clock = foregroundClock(ctx);
  const { watchInspection, cachedOfficial, connectProviders, refreshProviders, setRefreshMinutes } =
    await source("foreground-inspections", [
      'export { cachedOfficial } from "./discovery-cache";',
      'export { connectProviders, refreshProviders, setRefreshMinutes } from "./provider-refresh";',
    ].join("\n"));
  connectProviders(owner);
  connectProviders(owner);
  await tick();
  assert.equal(queries.length, 1);
  assert.equal(clock.tasks.size, 1);
  const states = [], peers = [];
  const target = { ack: owner, id: "work", driver: "codex", revision: config.saved_revision, current };
  const editor = watchInspection(target, "models", state => states.push(state));
  const picker = watchInspection({ ...target, basis: "running" }, "models", state => peers.push(state));
  const evidence = () => cachedOfficial(owner, "work", "codex", config.saved_revision, "running");
  await Promise.all([editor.refresh(), picker.refresh()]);
  assert.equal(queries.length, 1);
  assert.equal(peers.at(-1).report, states.at(-1).report);
  assert.equal(evidence().models.length, 2);
  await clock.advance(30 * 60_000 - 1);
  assert.equal(queries.length, 1);
  assert.equal(evidence(), undefined);
  report.state = "empty";
  report.models = [];
  await clock.advance(1);
  assert.equal(queries.length, 2);
  assert.deepEqual(evidence().models, []);
  assert.ok(setRefreshMinutes(5));
  await clock.advance(299999);
  assert.equal(queries.length, 2);
  report.state = "failed";
  await clock.hide(true);
  await clock.advance(1);
  await clock.hide(false);
  assert.equal(queries.length, 3);
  assert.equal(evidence(), undefined);
  assert.equal(states.at(-1).report.state, "failed");
  await clock.advance(299999);
  assert.equal(queries.length, 3);
  report.state = "ok";
  report.models = [{ id: "vendor/m", efforts: ["new"] }];
  await clock.advance(1);
  assert.equal(queries.length, 4);
  assert.deepEqual(evidence().models[0].efforts, ["new"]);
  assert.ok(setRefreshMinutes(0));
  assert.equal(clock.tasks.size, 0);
  report.models[0].efforts = ["renewed"];
  await editor.refresh(true);
  assert.equal(queries.length, 5);
  assert.deepEqual(peers.at(-1).report.models[0].efforts, ["renewed"]);
  provider.auth_mode = "isolated";
  await editor.refresh(true);
  assert.equal(evidence(), undefined);
  assert.equal(peers.at(-1).status, "idle");
  provider.auth_mode = "local";
  await editor.refresh(true);
  assert.equal(queries.length, 6);
  const grant = owner.capabilities.pop();
  await editor.refresh(true);
  assert.equal(evidence(), undefined);
  assert.equal(states.at(-1).status, "idle");
  assert.equal(queries.length, 6);
  connectProviders();
  owner.capabilities.push(grant);
  connectProviders(owner);
  assert.equal(evidence(), undefined);
  await picker.refresh();
  await tick();
  assert.equal(queries.length, 7);
  provider.enabled = false;
  await refreshProviders(owner, true);
  assert.equal(evidence(), undefined);
  assert.equal(queries.length, 7);
  assert.equal(clock.tasks.size, 0);
  editor.dispose();
  picker.dispose();
  connectProviders();
  assert.ok(calls.every(method => ["config_get", "config_catalog", "official_models_discover",
    "official_cli_check", "official_account_read", "official_quota_read"].includes(method)));
});

test("the open picker follows only the chosen instance through shared A to B to A replies", async ctx => {
  const { owner, provider, config, row, report, model } = officialWindow("claude");
  const clock = foregroundClock(ctx);
  const { createModelChoice, cachedOfficial } = await catalogSource(owner, "model-choice",
    'export { cachedOfficial } from "./discovery-cache";');
  const other = { ...row, provider_id: "beta", model: "beta/vendor/m" };
  const replies = [], cancelled = [];
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method === "config_get") return { ...config, provider: { ...provider, id: data.params.provider_id } };
    if (method === "config_catalog") return { view: "running", basis: "running", main: model, items: [row, other] };
    assert.equal(method, "official_models_discover");
    const call = data.__TAURI_TO_IPC_KEY__();
    if (call.prepare) return "lookup" + replies.length;
    if (call.cancel) return cancelled.push(call.cancel);
    const pending = Promise.withResolvers();
    replies.push({ ...pending, id: call.params.provider_id });
    return pending.promise;
  };
  const field = createModelChoice({ ack: owner, view: "running", value: { model, driver: "claude" }, current,
    continuation: true, effortMode: "turn", onPick: assert.fail });
  field.menu.showPopover();
  await tick();
  const pick = id => field.menu.querySelector(".model-sidebar").querySelectorAll("button").find(b => b.textContent === id).click();
  const effort = () => field.menu.querySelector(".model-efforts").querySelectorAll("button").map(b => b.title).filter(Boolean);
  const fetch = async () => {
    const button = field.menu.querySelector(".model-context").querySelectorAll("button").find(b => b.textContent === "重新获取");
    assert.equal(button.hidden, false);
    button.click();
    await tick();
  };
  for (const row of field.menu.querySelectorAll(".model-row")) row.onpointerenter({ pointerType: "mouse" });
  field.refresh();
  await tick();
  assert.equal(replies.length, 0);
  pick("work");
  await tick();
  await fetch();
  assert.deepEqual(replies.map(r => r.id), ["work"]);
  field.menu.querySelector(".model-context").querySelector("button").click();
  await tick();
  assert.deepEqual(cancelled, []);
  assert.equal(replies.length, 1);
  pick("beta");
  await tick();
  assert.equal(replies.length, 1);
  await fetch();
  assert.deepEqual(cancelled, []);
  replies[0].resolve({ ...report, models: [{ id: "vendor/m", efforts: ["active"] }] });
  await tick();
  assert.deepEqual(replies.map(r => r.id), ["work", "beta"]);
  assert.ok(!effort().includes("active"));
  pick("work");
  await tick();
  assert.deepEqual(effort(), ["active"]);
  replies[1].resolve({ ...report, provider_id: "beta" });
  await tick();
  assert.deepEqual(replies.map(r => r.id), ["work", "beta"]);
  assert.deepEqual(effort(), ["active"]);
  await clock.advance(300000);
  assert.equal(replies.length, 2);
  await fetch();
  await clock.hide(true);
  assert.deepEqual(cancelled, []);
  await clock.hide(false);
  field.close();
  assert.deepEqual(cancelled, []);
  assert.deepEqual(replies.map(r => r.id), ["work", "beta", "work"]);
  replies[2].resolve({ ...report, checked_at: new Date(Date.now()).toISOString() });
  await tick();
  const cached = cachedOfficial(owner, "work", "claude", config.saved_revision, "running");
  assert.deepEqual(cached.models[0].efforts, officialLevels);
  assert.equal(field.menu.open, false);
  assert.equal(clock.tasks.size, 0);
});

test("queued checks revalidate the exact saved source, runtime basis, connection and method grants", async ctx => {
  const { owner, provider, report, config, queries, calls } = officialWindow("codex");
  const { watchInspection, inspectionSlot, cachedOfficial, connectCatalog, currentCatalog, clearInspections } = await catalogSource(owner, "foreground-inspections",
    'export { inspectionSlot, cachedOfficial } from "./discovery-cache";');
  const clock = foregroundClock(ctx);
  async function read(ack, driver, basis, afterQueue) {
    if (!currentCatalog(ack)) connectCatalog(ack, () => clearInspections(ack));
    const states = [];
    const watch = watchInspection({ ack, id: "work", driver, current, basis }, "models", state => states.push(state));
    const stop = Promise.withResolvers();
    void inspectionSlot("work", () => stop.promise);
    const pending = watch.refresh(true);
    await tick();
    afterQueue?.();
    stop.resolve();
    await pending;
    watch.dispose();
    return states.at(-1);
  }
  for (const ack of [negotiated(["core", "inspection"]), negotiated(["core", "profiles"]),
    negotiated(["core", "profiles", "inspection", "diagnostics"]), { ...owner, mode: "ephemeral" }]) {
    assert.deepEqual(await read(ack, "codex", "saved"), { status: "idle" });
  }
  assert.deepEqual(calls, []);
  const saved = config.saved_revision;
  const isolated = { ...provider, auth_mode: "isolated" };
  for (const next of [isolated, { ...provider, driver: "acp", acp_profile: "local-command" },
    { ...provider, driver: "acp", acp_profile: "kimi-code" }, { ...provider, enabled: false }]) {
    Object.assign(provider, next);
    await read(owner, provider.driver, "saved");
    Object.assign(provider, isolated, { auth_mode: "local", acp_profile: undefined });
  }
  config.runtime_revision = "c".repeat(64);
  await read(owner, "codex", "running");
  await read(owner, "codex", "prospective");
  config.runtime_revision = saved;
  const revoked = negotiated();
  await read(revoked, "codex", "running", () => revoked.capabilities.pop());
  const changed = negotiated();
  await read(changed, "codex", "running", () => { changed.instance_id = "c".repeat(32); });
  await read(negotiated(), "codex", "running", () => { config.saved_revision = "b".repeat(64); });
  config.saved_revision = saved;
  assert.deepEqual(queries, []);
  assert.equal((await read(owner, "codex", "saved")).status, "ready");
  config.runtime_revision = null;
  assert.equal((await read(owner, "codex", "prospective")).status, "ready");
  assert.equal(cachedOfficial(owner, "work", "codex", saved, "running"), undefined);
  config.runtime_revision = saved;
  assert.equal((await read(owner, "codex", "running")).status, "ready");
  report.models = [{ id: "vendor/m", efforts: ["reconnected"] }];
  const reconnected = negotiated();
  await read(reconnected, "codex", "running");
  assert.equal(queries.length, 4);
  assert.deepEqual(cachedOfficial(reconnected, "work", "codex", saved, "running").models[0].efforts, ["reconnected"]);
  assert.equal(cachedOfficial(owner, "work", "codex", saved, "running"), undefined);
  assert.equal(clock.tasks.size, 0);
  assert.ok(calls.every(method => ["config_get", "official_models_discover"].includes(method)));
});

function loginWindow() {
  const env = officialWindow("codex");
  const { provider, report, config, owner } = env;
  report.login = "chatgpt";
  const base = { provider_id: provider.id, saved_revision: config.saved_revision, product: provider.driver, checked_at: report.checked_at };
  const account = { ...base, state: "ok", masked_email: "a***@example.invalid", auth_type: "chatgpt", plan: "plus" };
  const quota = { ...base, state: "ok", groups: [] };
  const invoke = window.__TAURI_INTERNALS__.invoke;
  const reads = [];
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method !== "official_account_read" && method !== "official_quota_read") return invoke(method, data);
    const call = data.__TAURI_TO_IPC_KEY__();
    if (call.prepare) return "detail" + reads.length;
    if (call.cancel) return;
    reads.push(method);
    if (method === "official_account_read") return structuredClone(account);
    if (quota.failure) throw { code: "command_failed", failure: quota.failure };
    return structuredClone(quota);
  };
  const target = { ack: owner, id: provider.id, revision: config.saved_revision, driver: provider.driver };
  return { ...env, target, reads, account, quota };
}

async function loginChecks(target) {
  const { refreshInspection, inspectionSnapshot } = await catalogSource(target.ack, "foreground-inspections",
    'export { inspectionSnapshot } from "./discovery-cache";');
  return {
    refresh: operation => refreshInspection(target, operation),
    state: operation => inspectionSnapshot(target, operation)?.state,
  };
}

test("the first account check after sign-out withdraws cached models and quota, including quota alone", async () => {
  for (const models of [true, false]) {
    const { target, account } = loginWindow();
    const { refresh, state } = await loginChecks(target);
    if (models) await refresh("models");
    await refresh("quota");
    Object.assign(account, { state: "signed_out", masked_email: undefined, auth_type: "unknown", plan: "unknown" });
    await refresh("account");
    assert.equal(state("account").report.state, "signed_out");
    assert.equal(state("models"), undefined);
    assert.equal(state("quota"), undefined);
  }
});

test("verified installation changes and program failures evict quota evidence even after a transient failure", async () => {
  const { target, report, quota } = loginWindow();
  const { refresh, state } = await loginChecks(target);
  const models = () => refresh("models");
  await models();
  await refresh("quota");
  quota.failure = { category: "network", code: "timeout", source: "codex", stage: "initialize", retryable: true };
  await refresh("quota");
  assert.equal(state("quota").error.code, "command_failed");
  assert.equal(state("quota").previous.checked_at, quota.checked_at);
  delete quota.failure;
  report.installation_id = report.programs[0].id = "f".repeat(64);
  await models();
  assert.equal(state("quota"), undefined);
  await refresh("quota");
  report.programs[0].version = "1.2.4";
  await models();
  assert.equal(state("quota"), undefined);
  await refresh("quota");
  report.state = "failed";
  report.models = [];
  report.failure = { category: "version", code: "installation_changed", source: "agentenv", stage: "initialize", retryable: false };
  await models();
  assert.equal(state("quota"), undefined);
});

test("account plan and authentication changes invalidate peers in both directions without confusing API key spellings", async () => {
  const { target, report, account } = loginWindow();
  const { refresh, state } = await loginChecks(target);
  await refresh("account");
  await refresh("models");
  await refresh("quota");
  account.plan = "pro";
  await refresh("account");
  assert.equal(state("models"), undefined);
  assert.equal(state("quota"), undefined);
  report.login = "api_key";
  await refresh("models");
  assert.equal(state("account"), undefined);
  Object.assign(account, { auth_type: "apiKey", plan: "unknown", masked_email: undefined });
  await refresh("account");
  assert.equal(state("models").status, "ready");
  await refresh("quota");
  await refresh("account");
  assert.equal(state("quota").status, "ready");
  assert.equal(state("account").status, "ready");
});

test("the first signed-out model or quota result clears older login evidence", async () => {
  for (const op of ["models", "quota"]) {
    const { target, report, quota } = loginWindow();
    const { refresh, state } = await loginChecks(target);
    await refresh("account");
    const peer = op === "models" ? "quota" : "models";
    await refresh(peer);
    if (op === "models") {
      Object.assign(report, { state: "signed_out", login: "none", models: [] });
      await refresh(op);
    } else {
      quota.failure = { code: "not_authenticated", category: "authentication", source: "codex", stage: "initialize", retryable: false };
      await refresh(op);
      assert.equal(state(op).error.code, "command_failed");
    }
    assert.equal(state("account"), undefined);
    assert.equal(state(peer), undefined);
  }
});

test("a visible signed-out account stops contradictory model and quota refreshes and keeps the selected level", async ctx => {
  const { owner, provider, config, account, reads, queries, calls } = loginWindow();
  const { createOfficialModels, watchInspection } = await catalogSource(owner, "official-models",
    'export { watchInspection } from "./foreground-inspections";');
  const clock = foregroundClock(ctx);
  provider.model_efforts = { "vendor/m": "persistent" };
  const invoke = window.__TAURI_INTERNALS__.invoke;
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (reads.length + queries.length > 10) throw { code: "inspection_busy" };
    return invoke(method, data);
  };
  const editor = createOfficialModels(provider, config, () => owner, () => "workspace");
  const level = () => editor.fields.querySelectorAll("select").find(s => s.getAttribute("aria-label")?.startsWith("vendor/m "));
  const target = { ack: owner, id: provider.id, driver: provider.driver, current };
  const quotas = [], accounts = [];
  const usage = watchInspection(target, "quota", state => quotas.push(state));
  const detail = watchInspection(target, "account", state => accounts.push(state));
  await editor.live.update();
  editor.live.root.querySelector("button").click();
  await tick();
  await usage.refresh(true);
  assert.ok(editor.live.result());
  assert.equal(quotas.at(-1).status, "ready");
  const signedIn = { ...account };
  Object.assign(account, { state: "signed_out", masked_email: undefined, auth_type: "unknown", plan: "unknown" });
  await detail.refresh(true);
  await tick();
  assert.equal(accounts.at(-1).report.state, "signed_out");
  assert.equal(editor.live.result(), undefined);
  assert.equal(level().value, "persistent");
  assert.equal(level().options.at(-1).disabled, true);
  assert.equal(quotas.at(-1).status, "idle");
  await clock.advance(29999);
  assert.deepEqual(reads, ["official_quota_read", "official_account_read"]);
  assert.equal(queries.length, 1);
  Object.assign(account, signedIn);
  await detail.refresh(true);
  editor.live.root.querySelector("button").click();
  await tick();
  await usage.refresh(true);
  assert.equal(editor.live.result().login, "chatgpt");
  assert.equal(level().value, "persistent");
  assert.equal(queries.length, 2);
  assert.equal(quotas.at(-1).status, "ready");
  assert.equal(reads.length, 4);
  assert.ok(!calls.includes("config_apply"));
  usage.dispose();
  detail.dispose();
  editor.live.stop();
  assert.equal(clock.tasks.size, 0);
});

test("provider details refresh only the current version, upstream and masked local account and expire related evidence", async ctx => {
  const { owner, config, provider, queries, report, reports, calls, get } = officialWindow("codex");
  const clock = foregroundClock(ctx);
  const { createProviderManagement, createOfficialModels } = await catalogSource(owner, "provider-management",
    'export { createOfficialModels } from "./official-models";');
  const revision = config.saved_revision;
  const providers = new Map([["work", provider], ["second", { ...provider, id: "second", driver: "claude" }],
    ["separate", { ...provider, id: "separate", auth_mode: "isolated" }],
    ["adapter", { ...provider, id: "adapter", driver: "acp", acp_profile: "local-command" }]]);
  const inspected = [];
  let account = "a***@example.invalid", version = "1.2.3", failed = false;
  const invoke = window.__TAURI_INTERNALS__.invoke;
  window.__TAURI_INTERNALS__.invoke = async (method, args) => {
    if (method === "config_get") return { ...config, provider: structuredClone(providers.get(args.params.provider_id)) };
    if (method === "config_catalog") return { view: args.params.view, basis: args.params.view, main: config.main,
      items: [...providers.values()].map(({ id, driver }) => ({ provider_id: id, driver, model: id + "/vendor/m" })) };
    if (!["official_account_read", "official_cli_check"].includes(method)) return invoke(method, args);
    const call = args.__TAURI_TO_IPC_KEY__();
    if (call.prepare) return "detail" + inspected.length;
    if (call.cancel) return;
    const { provider_id, expected_revision, check_upstream } = call.params;
    inspected.push([method, provider_id, expected_revision, check_upstream]);
    const evidence = { provider_id, saved_revision: revision, product: providers.get(provider_id).driver, checked_at: report.checked_at };
    if (method === "official_account_read") {
      if (failed) throw { code: "command_failed" };
      return { ...evidence, auth_type: "chatgpt", masked_email: account, state: "ok", plan: "unknown" };
    }
    return { ...evidence, local: { state: "detected", version, sha256: "match", verification: "known_sha256" }, verified_version: version,
      compatibility: "verified", upstream: { state: "available", version, checked_at: report.checked_at }, update_available: false };
  };
  const ui = { heading: new Element("div"), actions: new Element("div"), advanced: new Element("div"), status() {}, issue() {}, saved() {} };
  const panel = createProviderManagement({ official: () => [...providers.keys()], clearVersions() {}, version() {} });
  const editor = createOfficialModels(provider, config, () => owner, () => "workspace");
  const target = { provider, ui, remove: new Element("button"), reset: new Element("button"), version: editor.version };
  panel.show(owner, revision, current);
  await tick();
  assert.deepEqual(inspected, []);
  panel.dispose();
  await editor.live.update();
  const fetch = async () => { editor.live.root.querySelector("button").click(); await tick(); };
  await fetch();
  assert.equal(queries.length, 1);
  version = report.programs[0].version = "1.2.3+1";
  report.installation_id = report.programs[0].id = "e".repeat(64);
  panel.show(owner, revision, current, target);
  await editor.live.update();
  await tick();
  assert.deepEqual(inspected, []);
  const single = ui.heading.querySelector("button");
  assert.equal(single.getAttribute("aria-label"), "重新检查版本和账户");
  single.click();
  await tick();
  assert.deepEqual(inspected, [["official_cli_check", "work", revision, true], ["official_account_read", "work", revision, undefined]]);
  assert.equal(ui.advanced.querySelector(".provider-identity").textContent, account);
  assert.equal(editor.live.result(), undefined);
  assert.equal(queries.length, 1);
  await fetch();
  assert.equal(queries.length, 2);
  panel.inspect();
  await editor.live.update();
  await clock.advance(300000);
  assert.equal(inspected.length, 2);
  failed = true;
  single.click();
  await tick();
  assert.equal(inspected.length, 4);
  assert.equal(queries.length, 2);
  failed = false;
  account = "b***@example.invalid";
  await clock.advance(30000);
  assert.equal(inspected.length, 4);
  single.click();
  await tick();
  assert.equal(inspected.length, 6);
  assert.equal(inspected.at(-1)[0], "official_account_read");
  assert.equal(ui.advanced.querySelector(".provider-identity").textContent, account);
  assert.equal(editor.live.result(), undefined);
  await fetch();
  assert.equal(queries.length, 3);
  assert.ok(editor.live.result());
  version = report.programs[0].version = "1.2.4";
  report.installation_id = report.programs[0].id = "f".repeat(64);
  single.click();
  await tick();
  assert.equal(editor.live.result(), undefined);
  await fetch();
  assert.equal(queries.length, 4);
  assert.equal(editor.live.result().installation_id, report.installation_id);
  reports.set("second", { ...report, provider_id: "second", product: "claude" });
  get("provider-check-all").click();
  await tick();
  assert.deepEqual(inspected.filter(call => call[1] !== "work"), [
    ["official_cli_check", "second", revision, true], ["official_cli_check", "separate", revision, true],
    ["official_account_read", "second", revision, undefined],
  ]);
  assert.deepEqual(queries.slice(4).map(query => query.provider_id).toSorted(), ["second", "work"]);
  const count = inspected.length;
  await clock.hide(true);
  assert.equal(clock.tasks.size, 0);
  await clock.advance(600000);
  await clock.hide(false);
  assert.equal(inspected.length, count);
  assert.equal(queries.length, 6);
  panel.dispose();
  editor.live.stop();
  assert.equal(clock.tasks.size, 0);
  assert.ok(calls.every(method => ["official_models_discover", "official_quota_read"].includes(method)));
});

test("provider check-all joins active checks and ignores another click while a slower provider is pending", async ctx => {
  const { owner, config, provider, get } = officialWindow("codex");
  const clock = foregroundClock(ctx);
  const { createProviderManagement } = await catalogSource(owner, "provider-management");
  const directory = { official: () => ["work", "next"], clearVersions() {}, version() {} };
  const management = createProviderManagement(directory);
  const queued = Promise.withResolvers(), calls = [], issues = new Map();
  const ui = { heading: new Element("div"), actions: new Element("div"), advanced: new Element("div"), status() {}, saved() {},
    issue(key, error) { issues.set(key, error); } };
  const failure = { category: "unclassified", code: "command_failed", source: "core", stage: "command", retryable: false };
  window.__TAURI_INTERNALS__.invoke = async (method, args) => {
    if (method === "config_get") return { ...config, provider: { ...provider, id: args.params.provider_id } };
    if (method === "config_catalog") return { view: args.params.view, basis: args.params.view, main: config.main,
      items: directory.official().map(id => ({ provider_id: id, driver: "codex", model: id + "/vendor/m" })) };
    const call = args.__TAURI_TO_IPC_KEY__();
    if (call.prepare) return "detail" + calls.length;
    if (call.cancel) return;
    calls.push([method, call.params.provider_id]);
    if (call.params.provider_id === "next" && method === "official_cli_check") await queued.promise;
    throw { code: method === "official_cli_check" ? "inspection_busy" : "deadline_exceeded", request_id: call.ticket, failure };
  };
  management.show(owner, config.saved_revision, current,
    { provider, ui, remove: new Element("button"), reset: new Element("button") });
  const check = get("provider-check-all");
  const single = ui.heading.querySelector("button");
  assert.equal(single.getAttribute("aria-label"), "重新检查版本和账户");
  single.click();
  check.click();
  await tick();
  assert.equal(check.ariaDisabled, "true");
  assert.equal(get("provider-checked").textContent, "正在刷新…");
  assert.match(issues.get("cli"), /并发|同时检查/);
  assert.match(issues.get("account"), /检查超时/);
  assert.match(issues.get("account"), /请求 ID/);
  assert.equal(single.ariaDisabled, "true");
  single.click();
  check.click();
  await tick();
  assert.equal(calls.length, 5);
  queued.resolve();
  await tick();
  assert.equal(check.ariaDisabled, "false");
  assert.equal(single.ariaDisabled, "false");
  for (const provider of directory.official()) {
    assert.deepEqual(calls.filter(([, id]) => id === provider).map(([command]) => command),
      ["official_cli_check", "official_account_read", "official_models_discover", "official_quota_read"]);
  }
  assert.equal(calls.length, 8);
  management.dispose();
  assert.equal(clock.tasks.size, 0);
});

test("official discovery and manual ACP checks keep the precise reason instead of an unknown failure", async ctx => {
  const { owner, config, provider } = officialWindow("codex");
  const clock = foregroundClock(ctx);
  const { officialDiscovery, commandModels, createOfficialCLICheck } = await catalogSource(owner, "official-discovery", [
    'export { commandModels } from "./acp-models";',
    'export { createOfficialCLICheck } from "./inspection-updates";',
  ].join("\n"));
  const failure = { category: "unclassified", code: "command_failed", source: "core", stage: "command", retryable: false };
  const calls = [];
  window.__TAURI_INTERNALS__.invoke = async (method, args) => {
    if (method === "config_get") return config;
    const call = args.__TAURI_TO_IPC_KEY__();
    if (call.prepare) return "task" + calls.length;
    if (call.cancel) return;
    calls.push(method);
    if (method === "acp_inspect") return { state: "failed", reason: "deadline_exceeded", failure,
      provider_id: "work", expected_revision: config.saved_revision, protocol_version: 0, options: [] };
    throw { code: "inspection_busy", failure, request_id: call.ticket, correlation_id: "f".repeat(32) };
  };
  const saved = officialDiscovery({ connection: () => owner, product: () => "codex", saved: { provider, revision: config.saved_revision } });
  await saved.update();
  saved.root.querySelector("button").click();
  await tick();
  assert.match(saved.root.querySelector("p").textContent, /同时检查.*\n请求 ID.*\n诊断关联号/);
  assert.equal(saved.root.querySelector(".failure-capsule"), undefined);
  saved.stop();
  const cli = createOfficialCLICheck({ ack: owner, provider_id: "work", expected_revision: config.saved_revision, current });
  cli.element.querySelector("button").click();
  await tick();
  assert.match(cli.element.querySelectorAll("p").find(node => node.getAttribute("role") === "status").textContent,
    /并发检查.*\n请求 ID.*\n诊断关联号/);
  assert.equal(cli.element.querySelector(".failure-capsule"), undefined);
  cli.dispose();
  Object.assign(provider, { driver: "acp", acp_profile: "local-command", executable: "example", acp_args: [] });
  const editor = commandModels(provider, config, () => owner, () => "C:\\workspace");
  editor.live.update();
  assert.deepEqual(calls, ["official_models_discover", "official_cli_check"]);
  const check = editor.fields.querySelector(".acp-actions").querySelector("button");
  check.click();
  check.click();
  await tick();
  assert.deepEqual(calls, ["official_models_discover", "official_cli_check", "acp_inspect"]);
  assert.ok(editor.fields.querySelectorAll("p").some(node => node.textContent.includes("检查超时")));
  assert.equal(editor.fields.querySelector(".failure-capsule"), undefined);
  editor.live.stop();
  assert.equal(clock.tasks.size, 0);
});

function inspectionCopies(ctx, env, genericMethods = []) {
  const writes = [], calls = [];
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { async writeText(text) { writes.push(text); } } });
  ctx.after(() => { delete navigator.clipboard; });
  const invoke = window.__TAURI_INTERNALS__.invoke;
  window.__TAURI_INTERNALS__.invoke = async (method, args) => {
    if (method === "config_get" && args.params.provider_id === "http") return { ...env.config, provider: env.http };
    if (method === "config_get" || method === "config_catalog") return invoke(method, args);
    const call = args.__TAURI_TO_IPC_KEY__();
    if (call.prepare) return "ticket-" + calls.length;
    if (call.cancel) return;
    const correlation_id = (calls.length + 1).toString(16).padStart(32, "a");
    const generic = genericMethods.includes(method);
    const code = method === "acp_inspect" ? "response_invalid" : generic ? "inspection_busy"
      : method === "official_setup_check" ? "command_failed" : "deadline_exceeded";
    const failure = generic
      ? { category: "unclassified", code: "command_failed", source: "core", stage: "command", retryable: false }
      : { category: "network", code: "timeout", source: "http", stage: "response", retryable: true };
    calls.push({ method, code, request_id: call.ticket, correlation_id });
    throw { code, request_id: call.ticket, correlation_id, detail: "PRIVATE_DETAIL", token: "PRIVATE_TOKEN",
      failure: { ...failure, stderr: "PRIVATE_ERROR" } };
  };
  return async (root, method) => {
    const call = calls.at(-1);
    assert.equal(call?.method, method);
    const button = root.querySelector(".sc-diag-copy");
    assert.ok(button, "missing copy button for " + method);
    const before = writes.length;
    button.click();
    await tick();
    assert.equal(writes.length, before + 1);
    const copied = writes.at(-1);
    for (const value of [call.request_id, call.correlation_id]) assert.equal(copied.split(value).length, 2);
    if (call.code !== "command_failed") assert.equal(copied.split(call.code).length, 2);
    if (!genericMethods.includes(method)) assert.match(copied, /细码 = timeout|Code = timeout/);
    assert.doesNotMatch(copied, /PRIVATE|command_failed|原因未确定|unknown reason/);
  };
}

test("provider console copies the matched ticket, diagnostic ID and specific code for each read-only check", async ctx => {
  const env = officialWindow("codex");
  const { owner, provider, config } = env;
  const clock = foregroundClock(ctx);
  const copied = inspectionCopies(ctx, env, ["official_models_discover", "acp_inspect"]);
  const { officialDiscovery, createProviderConsole, createHttpModels, createProviderInspection, commandModels } =
    await catalogSource(owner, "official-discovery", [
      'export { createProviderConsole } from "./provider-console";',
      'export { createHttpModels, createProviderInspection } from "./provider-inspection";',
      'export { commandModels } from "./acp-models";',
    ].join("\n"));
  const controls = { title: provider.id, toggle: assert.fail, setMain: assert.fail };
  const ui = createProviderConsole(provider, controls);
  const saved = officialDiscovery({ connection: () => owner, product: () => "codex", ui,
    saved: { provider, revision: config.saved_revision } });
  await saved.update();
  saved.root.querySelector("button").click();
  await tick();
  await copied(ui.root, "official_models_discover");
  assert.match(ui.root.querySelector(".failure-summary").textContent, /同时检查/);
  saved.stop();

  const acp = { id: "work", driver: "acp", acp_profile: "local-command", executable: "example", acp_args: [] };
  const program = createProviderConsole(acp, controls);
  const editor = commandModels(acp, { ...config, provider: acp }, () => owner, () => "C:\\workspace", "", program);
  editor.live.update();
  program.actions.querySelector("button").click();
  await tick();
  await copied(program.root, "acp_inspect");
  assert.match(program.root.querySelector(".failure-summary").textContent, /报告无效/);
  editor.live.stop();

  const http = env.http = { id: "http", protocol: "openai-chat",
    options: { baseURL: "https://api.openai.com", apiKey: { source: "literal" } } };
  const options = { ack: owner, provider_id: http.id, expected_revision: config.saved_revision, provider: http, current };
  const models = createProviderConsole(http, { ...controls, title: http.id });
  const catalog = createHttpModels({ ...options, ui: models });
  await tick();
  models.actions.querySelector("button").click();
  await tick();
  await copied(models.root, "provider_models_discover");
  catalog.dispose();
  const instance = createProviderConsole(http, { ...controls, title: http.id });
  const probe = createProviderInspection({ ...options, ui: instance });
  probe.element.querySelector("button").click();
  await tick();
  await copied(instance.root, "provider_probe");
  probe.dispose();
  await clock.advance(1500);
  assert.equal(clock.tasks.size, 0);
});

test("model candidates, setup checks and CLI checks copy the same sanitized inspection evidence", async ctx => {
  const env = officialWindow("codex");
  const { owner, get, config, model } = env;
  window.__STARSCODE_SYSTEM_LANGUAGE__ = "en";
  const clock = foregroundClock(ctx);
  const copied = inspectionCopies(ctx, env);
  const { createModelDirectory, officialSetup, setupModels, createOfficialCLICheck, refreshInspection } = await catalogSource(owner, "model-candidates", [
    'export { officialSetup } from "./official-setup";',
    'export { setupModels } from "./setup-models";',
    'export { createOfficialCLICheck } from "./inspection-updates";',
  ].join("\n"));
  const check = officialSetup(get("setup-check"), () => owner, () => "codex", new Element("input"));
  await check.update(true);
  await copied(get("setup-check"), "official_setup_check");
  check.stop();
  const form = get("setup-form");
  form.hidden = false;
  const setup = setupModels(form, () => owner, () => {}, () => undefined, () => false, () => {});
  setup.reset("openai-chat", "openai-chat");
  setup.password.value = "PRIVATE_CREDENTIAL";
  setup.password.oninput();
  get("setup-retry").click();
  await tick();
  await copied(form, "preset_models_discover");
  setup.stop();
  const cli = createOfficialCLICheck({ ack: owner, provider_id: "work", expected_revision: config.saved_revision, current });
  cli.element.querySelector("button").click();
  await tick();
  await copied(cli.element, "official_cli_check");
  cli.dispose();
  for (const selectedModel of [model, undefined]) {
    const directory = createModelDirectory({ ack: owner, view: "saved", current, selectedModel,
      row: () => new Element("button"), close: assert.fail });
    await directory.load();
    await refreshInspection({ ack: owner, id: "work", revision: config.saved_revision }, "models");
    if (!selectedModel) directory.root.querySelector(".model-sidebar").querySelectorAll("button").at(-1).click();
    await tick();
    await copied(directory.root, "official_models_discover");
    directory.close();
  }
  await clock.advance(1500);
  assert.equal(clock.tasks.size, 0);
});

test("conversation continuation, a selected handoff target and its open picker share fresh choices without sending", async ctx => {
  const { owner, get, provider, report, reports, config, row, model, queries, started, calls } = officialWindow("codex");
  const clock = foregroundClock(ctx);
  const { createComposer, connectProviders, setRefreshMinutes } = await source("composer",
    'export { connectProviders, setRefreshMinutes } from "./provider-refresh";');
  const tree = "1".repeat(32);
  const selection = { driver: "codex", provider: "work", model, role: "general", requested_mode: "agent",
    effective_mode: "agent", permission_tier: "work", permission_rules: { sha256: "a".repeat(64), restricted: false },
    effective_permission: 15, backend_ref: "source" };
  const root = { tree_id: tree, run_id: "3".repeat(32), head_seq: "9", selection, state: "completed", effort_locked: false };
  const session = { root, selectedTree: tree, workspace: "workspace", generation: 1, caughtUp: false, isRemoved: () => false,
    currentAgent: "codex", connection: { status: "connected", negotiated: owner } };
  const next = { ...row, provider_id: "other", model: "other/vendor/m" };
  reports.set("other", { ...report, provider_id: "other" });
  const invoke = window.__TAURI_INTERNALS__.invoke;
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method === "config_get" && data.params.provider_id === "other") return { ...config, provider: { ...provider, id: "other" } };
    if (method === "config_catalog") return { view: data.params.view, basis: data.params.view, main: model, items: [row, next] };
    return invoke(method, data);
  };
  connectProviders(owner);
  assert.ok(setRefreshMinutes(5));
  const composer = createComposer(session, new Element("button"), new Element("button"));
  composer.update();
  await tick();
  assert.deepEqual(queries.map(q => q.provider_id).toSorted(), ["other", "work"]);
  session.caughtUp = true;
  composer.update();
  composer.update();
  await tick();
  assert.deepEqual(queries.map(q => q.provider_id).toSorted(), ["other", "work"]);
  const menu = get("compose-stage").querySelector(".model-picker");
  menu.showPopover();
  await tick();
  menu.querySelectorAll(".choice-model").find(b => b.dataset.model === next.model).click();
  await tick();
  assert.deepEqual(queries.map(q => q.provider_id).toSorted(), ["other", "work"]);
  menu.showPopover();
  await tick();
  assert.equal(queries.length, 2);
  reports.get("other").models = [{ id: "vendor/m", efforts: ["new"] }];
  await clock.advance(300000);
  assert.deepEqual(queries.slice(2).map(q => q.provider_id).toSorted(), ["other", "work"]);
  assert.equal(menu.querySelector(".model-efforts").querySelectorAll("button").at(-1).title, "new");
  menu.hidePopover();
  get("settings-panel").open = true;
  composer.update();
  await clock.advance(300000);
  assert.deepEqual(queries.slice(4).map(q => q.provider_id).toSorted(), ["other", "work"]);
  connectProviders();
  assert.equal(clock.tasks.size, 0);
  assert.equal(started.length, 0);
  assert.ok(!calls.includes("prepare_handoff") && !calls.includes("config_apply"));
});

test("official setup preserves a draft when the rechecked program withdraws its level", async () => {
  const { owner, get, report } = officialWindow("codex");
  const { setupModels } = await source("setup-models");
  const models = setupModels(get("setup-form"), () => owner, () => {}, () => undefined, () => false, () => {});
  models.reset("codex", undefined, "codex");
  models.official(report.models);
  const list = get("setup-live-models");
  const level = () => list.querySelectorAll(".catalog-effort").find(node => node.getAttribute("aria-label")?.startsWith("vendor/m "));
  const field = level();
  field.value = "Future.v2-A_b";
  field.oninput();
  models.official([]);
  assert.equal(models.model(), "vendor/m");
  assert.equal(models.efforts.get("vendor/m"), "Future.v2-A_b");
  const pending = level();
  assert.equal(pending.value, field.value);
  assert.ok(pending.options.at(-1).disabled);
  assert.match(pending.options.at(-1).textContent, /未核实/);
  models.reset("claude", undefined, "claude");
  assert.equal(models.efforts.size, 0);
});

test("official roles, workflow starts and handoff preparation verify only their own target", async () => {
  const { guard, owner, config, provider, report, queries, calls, model } = officialWindow("claude");
  const { verifyWorkflowModels, verifyProfile, prepareTransfer, refreshInspection } = await catalogSource(owner, "workflow-model-choice", [
    'export { verifyProfile } from "./profile-bindings";', 'export { prepareTransfer } from "./handoff";',
  ].join("\n"));
  const pick = { driver: "claude", model, configured: true };
  const selected = [{ kind: "star", pick }];
  const profile = { kind: "star", mode: "agent", role: "general", permission_ceiling: ["file_write", "mcp", "shell"],
    binding: { driver: pick.driver, model, effort: "Future.v2-A_b" } };
  provider.model_efforts = { "vendor/m": profile.binding.effort };
  const sourceReceipt = { ack: owner, model, revision: config.saved_revision, installation: report.installation_id, basis: "saved" };
  const edited = [{ listedEffort: true, configured: true, effortSource: sourceReceipt }];
  assert.equal(await verifyProfile(profile, guard, [{ listedEffort: false, configured: false }]), undefined);
  assert.equal(await verifyWorkflowModels(owner, "saved", current, selected), true);
  assert.equal(await verifyWorkflowModels(owner, "running", current, [{ kind: "planet", pick }], true), true);
  assert.deepEqual(queries, []);
  assert.equal(await verifyWorkflowModels(owner, "running", current, selected), true);
  assert.equal(await verifyProfile(profile, guard, edited), undefined);
  assert.equal(queries.length, 1);
  report.models = [{ id: "other", efforts: ["Future.v2-A_b"] }];
  await refreshInspection({ ack: owner, id: "work", revision: config.saved_revision }, "models");
  assert.equal(await verifyWorkflowModels(owner, "running", current, selected), false);
  assert.match(await verifyProfile(profile, guard, edited), /重新选择/);
  await assert.rejects(prepareTransfer({ prepare: profile.binding }, {}, guard, undefined, sourceReceipt), /未能核实/);
  assert.equal(queries.length, 2);
  assert.equal(calls.includes("prepare_handoff"), false);
  assert.equal(calls.includes("start_turn"), false);
});

test("ACP mode and current-model thought levels stay distinct and offline choices start no program", async () => {
  const { guard, calls } = officialWindow("codex");
  const { option, currentLevels, verifyOfficialEffort, officialRows } = await source("agent-capabilities", [
    'export { verifyOfficialEffort } from "./official-effort";', 'export { officialRows } from "./official-list";',
  ].join("\n"));
  const options = [{ category: "model", id: "select", current_value: "Vendor/M" },
    { category: "mode", id: "mode", values: [{ value: "ordinary" }] },
    { category: "thought_level", id: "effort", values: [{ value: "Raw.Level-9" }, { value: "--bad" }] }];
  assert.equal(option({ options }, "mode").values[0].value, "ordinary");
  assert.deepEqual(currentLevels({ options }), { model: "Vendor/M", choices: ["Raw.Level-9"] });
  assert.equal(currentLevels({ options: [...options, options[0]] }), undefined);
  assert.equal(currentLevels({ options: [{ ...options[0], current_value: "@default" }, ...options.slice(1)] }), undefined);
  for (const driver of ["acp", "antigravity"]) {
    const id = "model-persistent";
    await verifyOfficialEffort(guard, { driver, model: "work/" + id });
    const rows = officialRows({ driver, models: [{ id, name: "Model (persistent)" }], efforts: new Map(),
      row: m => Object.assign(new Element("button"), { textContent: m.id }), change: assert.fail });
    assert.equal(rows[0].querySelector("select"), undefined);
    assert.equal((rows[0].querySelector("button") ?? rows[0]).textContent, id);
  }
  assert.deepEqual(calls, []);
});

async function commandSettings({ storage, revision, provider: values = {}, submit, prepare } = {}) {
  const env = officialWindow("acp", storage);
  const { config, provider, owner, panel, get } = env;
  Object.assign(provider, { acp_profile: "local-command", executable: "C:\\app\\old.exe", acp_args: [], ...values });
  owner.capabilities = ["core", "profiles"];
  config.active_file = "agent.json";
  if (revision) config.saved_revision = revision;
  const invoke = window.__TAURI_INTERNALS__.invoke;
  const writes = [];
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method !== "config_apply") return invoke(method, data);
    const call = data.__TAURI_TO_IPC_KEY__();
    if (call.prepare) return prepare?.() ?? "b".repeat(32);
    const params = JSON.parse(call.params);
    writes.push(params);
    const receipt = await submit?.(call, params);
    Object.assign(provider, params.ops[0].fields);
    config.saved_revision = "c".repeat(64);
    return receipt ?? { saved_revision: config.saved_revision, restart_required: false };
  };
  const { createSettings, createSettingsSaves } = await settingsSource(owner);
  const saves = createSettingsSaves();
  const ui = createSettings({ add: {}, manage: {}, state: {} }, () => {}, () => {}, () => {}, () => "workspace", saves);
  ui.update({ status: "connected", negotiated: owner });
  await tick();
  panel.open = true;
  ui.open(false);
  await tick();
  const host = get("settings-editor");
  const fields = () => host.children.find(n => n.classList.contains("provider-fields"));
  const command = () => fields().querySelector(".acp-command");
  const trust = () => command().querySelector(".acp-trust").querySelector("input");
  const name = () => fields().querySelector(".provider-basics").querySelector("input");
  function edit(field, value, composing = false) {
    if (field.type === "checkbox") field.checked = value;
    else field.value = value;
    field.oninput?.({ isTrusted: true });
    const event = new InputEvent("input");
    Object.defineProperties(event, { target: { value: field }, isComposing: { value: composing } });
    fields().oninput(event);
    host.dispatchEvent(event);
  }
  assert.ok(fields(), get("settings-status").textContent);
  return { ...env, ui, writes, fields, command, trust, name, edit, saves,
    keep: panel.querySelectorAll("button").find(button => button.textContent === "保留输入，采用当前版本") };
}

test("ACP revocation while reserving a ticket or after refusal cannot replay a staged command", async () => {
  for (const at of ["reserving", "dispatch", "refused"]) {
    const ready = Promise.withResolvers();
    let attempts = 0;
    const env = await commandSettings({
      provider: { acp_args: ["old"] },
      prepare() { return ++attempts === 1 && at !== "refused" ? ready.promise : "b".repeat(32); },
      submit(call) { if (at === "refused" && attempts === 1) throw { code: "config_invalid", request_id: call.ticket }; },
    });
    const { edit, command, trust, name, saves, writes } = env;
    const program = command().querySelector("input"), argument = command().querySelector("textarea");
    argument.value = argument.defaultValue;
    if (at === "refused") edit(argument, "--new");
    else edit(program, "C:\\app\\new.exe");
    assert.equal(trust().checked, false);
    edit(trust(), true);
    await tick();
    assert.equal(attempts, 1);
    assert.equal(writes.length, at === "refused" ? 1 : 0);
    if (at === "dispatch") trust().checked = false;
    else edit(trust(), false);
    ready.resolve("b".repeat(32));
    await tick();
    edit(name(), "Renamed");
    saves.flush();
    await tick();
    assert.equal(attempts, 1);
    assert.equal(writes.length, at === "refused" ? 1 : 0);
    if (at === "refused") {
      edit(argument, "old");
      saves.flush();
      await tick();
      assert.deepEqual(writes.at(-1).ops[0].fields, { display_name: "Renamed" });
    } else {
      edit(trust(), true);
      await tick();
      assert.equal(writes.length, 1);
      assert.deepEqual(writes[0].ops[0].fields, { executable: "C:\\app\\new.exe", acp_args: ["old"],
        auth_mode: "local", acp_profile: "local-command", driver: "acp", display_name: "Renamed" });
    }
    assert.equal(attempts, 2);
  }
});

test("a superseded provider result stops newer queued input until comparison and a fresh edit", async () => {
  const response = Promise.withResolvers();
  const env = await commandSettings({ submit: () => env.writes.length === 1 ? response.promise : undefined });
  env.edit(env.name(), "Submitted");
  env.saves.flush();
  await tick();
  assert.equal(env.writes.length, 1);
  env.edit(env.name(), "Newer");
  env.saves.flush();
  response.resolve({ saved_revision: "d".repeat(64), restart_required: false });
  await tick();
  assert.equal(env.writes.length, 1);
  assert.equal(env.saves.pending(), false);
  assert.match(env.get("settings-result").textContent, /原请求已完成/);
  assert.equal(env.keep.hidden, false);
  assert.equal(env.fields().disabled, true);
  env.keep.click();
  await tick();
  assert.equal(env.name().value, "Newer");
  assert.equal(env.writes.length, 1);
  env.edit(env.name(), "Ready");
  env.saves.flush();
  await tick();
  assert.equal(env.writes.length, 2);
  assert.equal(env.writes[1].expected_revision, "c".repeat(64));
  assert.deepEqual(env.writes[1].ops[0].fields, { display_name: "Ready" });
});

test("keeping a provider draft after restart restores just its delta and does not authorize or write", async () => {
  const first = await commandSettings();
  first.edit(first.name(), "Editing", true);
  first.edit(first.fields().querySelector(".provider-basics").querySelectorAll("input").at(-1), false, true);
  first.ui.leave();
  const revision = "e".repeat(64);
  const next = await commandSettings({ storage: first.storage, revision, provider: { enabled: false, display_name: "External" } });
  assert.equal(next.name().value, "Editing");
  assert.equal(next.fields().querySelector(".provider-enabled").checked, false);
  assert.equal(next.fields().disabled, true);
  assert.equal(next.keep.hidden, false);
  next.keep.click();
  await tick();
  assert.equal(next.fields().disabled, false);
  assert.equal(next.name().value, "Editing");
  assert.equal(next.saves.pending(), false);
  assert.deepEqual(next.writes, []);
  next.edit(next.name(), "Ready");
  next.saves.flush();
  await tick();
  assert.deepEqual(next.writes, [{ expected_revision: revision, ops: [{ op: "put_provider", provider_id: "work",
    fields: { display_name: "Ready", usage_access: false } }] }]);
});

test("adopting a restarted ACP draft cannot fill or trust an omitted command", async () => {
  const first = await commandSettings();
  first.edit(first.command().querySelector("input"), "C:\\app\\private.exe", true);
  first.edit(first.name(), "Draft", true);
  first.ui.leave();
  assert.doesNotMatch(JSON.stringify([...first.storage]), /private\.exe/);
  const next = await commandSettings({ storage: first.storage, revision: "e".repeat(64) });
  next.keep.click();
  await tick();
  next.edit(next.name(), "Ready");
  next.saves.flush();
  await tick();
  assert.deepEqual(next.writes, []);
  next.edit(next.command().querySelector("input"), "C:\\app\\new.exe");
  next.saves.flush();
  await tick();
  assert.deepEqual(next.writes, []);
  next.edit(next.trust(), true);
  await tick();
  assert.equal(next.writes.length, 1);
  assert.equal(next.writes[0].ops[0].fields.executable, "C:\\app\\new.exe");
});

async function settings(state, storage, revision) {
  const env = settingsWindow(state, storage, revision);
  const { owner, panel } = env;
  const { createSettings, createSettingsSaves } = await settingsSource(owner);
  let refreshes = 0;
  const ui = createSettings({ add: {}, manage: {}, state: {} }, () => refreshes++, () => {}, () => {}, () => "workspace", createSettingsSaves());
  ui.update({ status: "connected", negotiated: owner });
  await tick();
  panel.open = true;
  ui.open(true);
  await tick();
  return { ui, ...env, refreshes: () => refreshes };
}

test("first setup and saved connections share all 14 products with local search and explicit discovery", async () => {
  const groups = {
    "官方 Agent": ["codex", "claude", "antigravity", "kimi-code"],
    "直连 API": ["openai-responses", "openai-chat", "anthropic", "gemini", "deepseek", "custom"],
    "其他 ACP": ["opencode", "github-copilot", "gemini-cli", "local-command"],
  };
  const ids = Object.values(groups).flat();
  for (const state of ["missing", "editable"]) {
    const { get, ui, calls, discoveries } = await settings(state);
    const directory = get("provider-list"), filter = get("provider-search");
    const sections = directory.querySelectorAll("section");
    assert.deepEqual(sections.map(section => section.querySelector("h3").textContent), Object.keys(groups));
    assert.deepEqual(sections.map(section => section.querySelectorAll(".provider-row").length), Object.values(groups).map(group => group.length));
    const visible = () => directory.querySelectorAll(".provider-row").filter(button => !button.closest("[hidden]"));
    const search = text => { filter.focus(); filter.value = text; filter.oninput(new InputEvent("input")); };
    const entries = visible();
    assert.equal(entries.length, ids.length);
    assert.equal(get("setup-provider-name").textContent, "Codex");
    const inspections = () => calls.filter(method => !["config_get", "config_catalog"].includes(method));
    assert.deepEqual(inspections(), []);
    const expected = [];
    const caption = button => button.querySelector("bdi").textContent;
    for (const [i, name] of entries.map(caption).entries()) {
      search(name.toUpperCase());
      const entry = visible().find(button => caption(button) === name);
      assert.ok(entry, name);
      assert.equal(entry.querySelector("svg").getAttribute("aria-hidden"), "true");
      entry.click();
      await tick();
      if (state === "editable" && ids[i] === "custom") {
        const connections = get("settings-editor").querySelector(".connection-instances");
        assert.deepEqual(connections.options.map(option => option.value), ["a", ""]);
        assert.equal(connections.value, "a");
        connections.value = "";
        connections.onchange({ isTrusted: true, stopPropagation() {} });
        await tick();
      }
      assert.deepEqual(discoveries, expected);
      assert.equal(inspections().length, 2 * expected.length);
      assert.equal(get("settings-directory").hidden, false);
      assert.equal(visible().find(button => caption(button) === name).getAttribute("aria-pressed"), "true");
      assert.equal(get("setup-provider-name").textContent, name);
      assert.ok(get("setup-detail").contains(document.activeElement), name);
      const base = ids[i] === "custom" ? "http" : ids[i];
      assert.ok(state === "missing" ? get("setup-id").value === base : get("setup-id").value.startsWith(base + "-"), base);
      assert.equal(get("setup-main-label").hidden, state === "missing");
      assert.equal(get("setup-main").checked, false);
      if (["codex", "claude", "antigravity"].includes(ids[i])) {
        get("setup-detail").querySelector(".official-discovery").querySelector("button").click();
        await tick();
        expected.push({ product: ids[i], timeout_ms: 10000 });
        assert.deepEqual(discoveries, expected);
      }
      assert.equal(filter.value, name.toUpperCase());
    }
    search("Gemini");
    assert.deepEqual(visible().map(caption), ["Antigravity CLI · Gemini", "Google Gemini API", "Gemini CLI"]);
    search("no-such-method");
    assert.deepEqual(visible(), []);
    assert.equal(ui.goBack(true), false);
    assert.equal(document.activeElement, filter);
    search("");
    assert.deepEqual(visible().map(caption), entries.map(caption));
    if (state === "editable") {
      assert.equal(ui.goBack(), true);
      await tick();
      assert.equal(get("settings-editor").querySelector(".connection-instances").value, "a");
    }
    assert.deepEqual(discoveries, expected);
    assert.deepEqual(inspections(), Array(2 * expected.length).fill("official_models_discover")); // reserve, then submit
  }
});

test("ACP presets only prefill arguments and a program without trust cannot submit", async () => {
  const { get, calls, select } = await settings("missing");
  select("GitHub Copilot");
  const command = get("setup-form").querySelector(".acp-command");
  const program = command.querySelector("input"), trust = command.querySelector(".acp-trust").querySelector("input");
  const args = command.querySelector(".acp-arguments").querySelectorAll("textarea");
  assert.deepEqual(args.map(input => input.defaultValue), ["--acp", "--stdio"]);
  args.forEach(input => { input.value = input.defaultValue; });
  program.value = "C:\\test\\copilot.exe";
  program.oninput();
  let rejected = false;
  trust.reportValidity = () => { rejected = true; };
  get("settings-save").click();
  await tick();
  assert.ok(rejected && !trust.checked);
  assert.ok(calls.every(method => ["config_get", "config_catalog"].includes(method)));
});

test("first setup and add-provider drafts can keep a new baseline without creating or filling omitted credentials", async () => {
  for (const state of ["missing", "editable"]) {
    const original = await settings(state);
    original.select("DeepSeek");
    original.get("setup-id").value = "my-provider";
    original.input(original.get("setup-id"));
    original.get("setup-password").value = "example-value";
    original.input(original.get("setup-password"));
    original.ui.leave();
    assert.doesNotMatch(JSON.stringify([...original.storage]), /example-value/);
    const next = await settings(state, original.storage, "new-revision");
    next.select("DeepSeek");
    const keep = next.panel.querySelectorAll("button").find(item => item.textContent === "保留输入，采用当前版本");
    assert.equal(keep.hidden, false);
    assert.equal(next.get("setup-fields").disabled, true);
    assert.match(next.get("settings-status").textContent, /rev.*new-revision/);
    keep.click();
    await tick();
    assert.equal(next.get("setup-fields").disabled, false);
    assert.equal(next.get("setup-id").value, "my-provider");
    assert.equal(next.get("setup-password").value, "");
    assert.match(next.get("settings-draft").textContent, /API 密钥/);
    next.get("setup-models").children.at(-1).selected = true;
    next.get("setup-model").value = "deepseek-v4-flash";
    next.input(next.get("setup-model"));
    next.get("settings-save").click();
    await tick();
    assert.ok(next.calls.every(method => ["config_get", "config_catalog"].includes(method)));
    assert.equal(document.activeElement, next.get("setup-password"));
  }
});

test("setup retains the key only for the original source and permits the next nested addition", async () => {
  for (const state of ["missing", "editable"]) {
    const { ui, get, select, left, input, calls, discoveries, owner } = await settings(state);
    select("DeepSeek");
    get("setup-password").value = "discard";
    input(get("setup-password"));
    const original = get("setup-id").value, key = get("setup-key").value;
    get("setup-id").value = "another";
    input(get("setup-id"));
    assert.equal(get("setup-password").value, "");
    get("setup-id").value = original;
    input(get("setup-id"));
    assert.equal(get("setup-password").value, "discard");
    assert.equal(get("setup-key").value, key);
    select("OpenCode");
    left();
    select("DeepSeek");
    assert.equal(get("setup-password").value, "discard");
    assert.equal(get("setup-key").value, key);
    assert.equal(get("settings-directory").hidden, false);
    select("Codex");
    await tick();
    get("setup-model").value = "discard";
    if (state === "missing") {
      assert.equal(get("settings-dismiss").textContent, "稍后配置");
      ui.leave();
    } else {
      assert.ok(ui.goBack());
      await tick();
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
      left();
      assert.equal(canceled, i + 1);
    }
    assert.deepEqual(discoveries, []);
    assert.deepEqual(calls.filter(method => !["config_get", "config_catalog"].includes(method)), []);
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
  assert.equal(ui.goBack(), false);
  assert.equal(calls.filter(c => c === "get_command_receipt").length, 1);
  const invoke = window.__TAURI_INTERNALS__.invoke;
  const saved_revision = "c".repeat(64);
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method === "get_command_receipt") {
      assert.deepEqual(data.params, { method: "config_apply", request_id: "b".repeat(32), origin_instance: owner.instance_id });
      return { command_receipt: { state: "done", reply: JSON.stringify({ kind: "result", request_id: data.params.request_id,
        value: { config_write: { saved_revision, restart_required: false } } }) } };
    }
    const result = await invoke(method, data);
    return method === "config_get" ? { ...result, saved_revision, provider: { id: data.params.provider_id, enabled: true }, model: data.params.model_key ? {} : undefined } : result;
  };
  get("settings-refresh").click();
  await tick();
  assert.match(get("settings-result").textContent, /已核实原回执/);
  assert.equal(calls.filter(c => c === "config_apply").length, 2);
});

test("a setup receipt for the same revision still requires the original credential destination", async () => {
  const { get, select, input, calls, writes, storage } = await settings();
  select("DeepSeek");
  get("setup-key").value = "ORIGINAL_KEY";
  input(get("setup-key"));
  get("setup-password").value = "example-value";
  input(get("setup-password"));
  get("settings-save").click();
  await tick();
  writes.reject(Error("lost"));
  await tick();
  const invoke = window.__TAURI_INTERNALS__.invoke;
  const saved_revision = "e".repeat(64);
  let key = "CHANGED_KEY";
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method === "get_command_receipt") return { command_receipt: { state: "done",
      reply: JSON.stringify({ kind: "result", request_id: data.params.request_id,
        value: { config_write: { saved_revision, restart_required: false } } }) } };
    const result = await invoke(method, data);
    if (method !== "config_get") return result;
    return { ...result, saved_revision, provider: { id: data.params.provider_id, enabled: true,
      options: { apiKey: { source: "env", key, local_set: false } } }, model: data.params.model_key ? {} : undefined };
  };
  get("settings-refresh").click();
  await tick();
  assert.equal(get("settings-back").disabled, true);
  assert.equal(get("setup-password").value, "example-value");
  key = "ORIGINAL_KEY";
  get("settings-refresh").click();
  await tick();
  assert.match(get("settings-result").textContent, /已核实原回执/);
  assert.equal(calls.includes("credential_set"), false);
  assert.doesNotMatch(JSON.stringify([...storage]), /example-value|ORIGINAL_KEY/);
});

for (const lost of [false, true]) test(lost
  ? "a completed but superseded setup ticket releases the lock without sending the credential"
  : "a direct superseded setup result refreshes the comparison without sending the credential", async () => {
  const { get, select, input, panel, calls, writes } = await settings();
  select("DeepSeek");
  get("setup-password").value = "example-value";
  input(get("setup-password"));
  get("settings-save").click();
  await tick();
  const invoke = window.__TAURI_INTERNALS__.invoke;
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method === "get_command_receipt") return { command_receipt: { state: "done",
      reply: JSON.stringify({ kind: "result", request_id: data.params.request_id,
        value: { config_write: { saved_revision: "d".repeat(64), restart_required: false } } }) } };
    const result = await invoke(method, data);
    return method === "config_get" ? { ...result, saved_revision: "e".repeat(64) } : result;
  };
  if (lost) {
    writes.reject(Error("lost"));
    await tick();
    get("settings-refresh").click();
  } else writes.resolve({ saved_revision: "d".repeat(64), restart_required: false });
  await tick();
  assert.match(get("settings-result").textContent, /原请求已完成/);
  assert.match(get("settings-status").textContent, /rev.*eeee/);
  assert.equal(get("settings-back").disabled, false);
  assert.equal(get("settings-save").disabled, true);
  assert.equal(panel.querySelectorAll("button").find(button => button.textContent === "放弃草稿").hidden, false);
  assert.equal(calls.filter(method => method === "config_apply").length, 2);
  assert.equal(calls.includes("credential_set"), false);
});

test("a failed duplicate read retains the key in the original window and Back allows another addition without a write receipt", async () => {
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
  assert.equal(get("setup-password").value, "discard");
  assert.equal(get("settings-back").disabled, false);
  get("settings-back").click();
  await tick();
  assert.equal(get("settings-directory").hidden, false);
  assert.doesNotMatch(get("settings-status").textContent, /未提交新连接/);
  ui.open(true);
  await tick();
  assert.equal(get("settings-directory").hidden, false);
  select("Codex");
  assert.ok(ui.goBack());
  await tick();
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

test("saved model suggestions require a fresh explicit choice and only fill unset limits", async () => {
  const { get } = settingsWindow();
  const { createModelEditor, config_get } = await source("model-editor", "export { config_get };");
  const params = { provider_id: "p", model_key: "custom", include_budget: true, include_candidates: true };
  const suggestion = { basis: "alias", provider_id: "deepseek", model_id: "deepseek-flash",
    canonical_id: "deepseek/deepseek-v4.1-flash-1214", context_window: "8192", max_tokens: "2048" };
  const view = { state: "editable", main: "p/custom", active_file: "agent.json", saved_revision: "rev",
    runtime_revision: null, restart_required: false, provider: { id: "p", protocol: "openai-chat",
      enabled: true, options: { baseURL: "https://example.invalid" } }, model: { id: "deepseek-flash", limit: { context: 8192 } },
    budget: { context_source: "limit", output_source: "fallback", catalog_matched: false,
      context_window: "8192", max_tokens: "2048", clipped_by: "window" }, candidates: [suggestion] };
  window.__TAURI_INTERNALS__ = { async invoke(method) { assert.equal(method, "config_get"); return view; } };
  await assert.rejects(config_get({ params: { ...params, include_budget: false } }), { code: "invalid_argument" });
  const fallback = { provider_id: "p", model_key: "custom", include_budget: true, prefixed_key: true };
  for (const change of [{ prefixed_key: false }, { include_budget: false }, { model_key: " m" }]) {
    await assert.rejects(config_get({ params: { ...fallback, ...change } }), { code: "invalid_argument" });
  }
  await assert.rejects(config_get({ params: { ...params, include_candidates: false } }), { code: "protocol_error" });
  for (const rows of [[], null, [suggestion, suggestion], ...[{ extra: true }, { context_window: "16384" }, { max_tokens: "4097" },
    { max_tokens: 2048 }, { max_tokens: "02048" }, { provider_id: "sk-example-token" }, { model_id: "another" }]
    .map(extra => [{ ...suggestion, ...extra }])]) {
    view.candidates = rows;
    await assert.rejects(config_get({ params }), { code: "protocol_error" });
  }
  const changes = [];
  function open() {
    const editor = createModelEditor("p", "custom", view, { saveLimits(origin, change) {
      assert.equal(origin, view);
      changes.push(change);
      editor.showBudget();
    } });
    get("settings-editor").replaceChildren(editor.fields);
    return { editor, choose: editor.fields.querySelector(".model-limit-choice").querySelector("button") };
  }
  view.candidates = [suggestion];
  await config_get({ params });
  const first = open();
  first.editor.showBudget();
  first.choose.click();
  const stale = open();
  stale.editor.fields.querySelectorAll("input").find(field => field.value === "deepseek-flash").value = "other";
  stale.choose.click();
  const ready = open();
  assert.equal(changes.length, 0);
  ready.choose.click();
  ready.choose.click();
  assert.deepEqual(changes, [{ provider_id: "p", expected_revision: "rev",
    ops: [{ op: "put_model", provider_id: "p", model_key: "custom", fields: { maxTokens: 2048 } }] }]);
  view.model = { id: "deepseek-flash", maxTokens: 5000 };
  view.budget = { ...view.budget, context_source: "fallback", output_source: "explicit", max_tokens: "5000" };
  delete view.budget.clipped_by;
  view.candidates = [{ ...suggestion, max_tokens: "5000" }];
  await config_get({ params });
  open().choose.click();
  assert.deepEqual(changes[1].ops[0].fields, { contextWindow: 8192 });
  view.candidates[0].context_window = "9007199254740993";
  assert.equal(open().choose, undefined);
});

test("limits follow the selected model across alias lookup, refresh, switching and save readback", async () => {
  const { owner, panel, get } = settingsWindow();
  const { createSettings, createSettingsSaves } = await settingsSource(owner);
  owner.capabilities = ["core", "profiles"];
  const model = "deepseek-v4-flash", key = "lab/" + model;
  const provider = { id: "lab", protocol: "openai-chat", enabled: true,
    options: { baseURL: "https://token.sensenova.cn/v1", apiKey: { source: "none" } } };
  const writes = [], queries = [];
  let shadowed = false;
  window.__TAURI_INTERNALS__.invoke = async (method, args) => {
    if (method === "config_catalog") return { view: "saved", basis: "saved", main: key,
      items: [key, "lab/" + key].map(model => ({ model, provider_id: "lab", driver: "native", manual: false })) };
    if (method === "config_get") {
      const p = args.params;
      const view = { state: "editable", main: key, active_file: "agent.json", runtime_revision: null,
        saved_revision: shadowed ? "changed" : writes.length ? "saved" : "rev", restart_required: false };
      if (p.provider_id) view.provider = provider;
      if (!p.model_key) return view;
      queries.push(p);
      const via = p.prefixed_key && p.model_key === model && !shadowed;
      if (!via && p.model_key !== key) return view;
      view.model = writes[0]?.ops[0].fields ?? {};
      if (!p.include_budget) return view;
      const limits = { context_window: "1000000", max_tokens: via ? "65536" : "250000" };
      const source = writes.length ? "explicit" : "catalog";
      view.budget = { ...limits, context_source: source, output_source: source, catalog_matched: true };
      view.candidates = [{ ...limits, model_id: model, ...(via ? { basis: "endpoint", provider_id: "sensenova" } : { basis: "segment" }) }];
      return view;
    }
    assert.equal(method, "config_apply");
    const call = args.__TAURI_TO_IPC_KEY__();
    if (call.prepare) return "b".repeat(32);
    writes.push(JSON.parse(call.params));
    return { saved_revision: "saved", restart_required: false };
  };
  const ui = createSettings({ add: {}, manage: {}, state: {} }, () => {}, () => {}, () => {}, () => "workspace", createSettingsSaves());
  ui.update({ status: "connected", negotiated: owner });
  await tick();
  panel.open = true;
  ui.open(false);
  await tick();
  const host = get("settings-editor");
  const button = () => host.querySelector(".model-limit-choice").querySelector("button");
  const open = async ref => {
    const manual = get("provider-list").querySelector("details");
    manual.querySelector("input").value = ref;
    manual.querySelector("button").click();
    await tick();
  };
  host.querySelectorAll("button").find(b => b.title === "高级编辑 · " + key).click();
  await tick();
  const original = button();
  assert.match(original.getAttribute("aria-label"), /sensenova/);
  get("settings-refresh").click();
  await tick();
  assert.equal(queries.at(-1).prefixed_key, true);
  await open("lab/" + key);
  assert.match(button().getAttribute("aria-label"), /250,000/);
  original.click();
  assert.deepEqual(writes, []);
  await open(key);
  const apply = button();
  apply.click();
  apply.click();
  await tick();
  assert.deepEqual(writes, [{ expected_revision: "rev", ops: [{ op: "put_model", provider_id: "lab",
    model_key: key, fields: { contextWindow: 1000000, maxTokens: 65536 } }] }]);
  assert.deepEqual(queries.slice(-2), [{ provider_id: "lab", model_key: key },
    { provider_id: "lab", model_key: model, prefixed_key: true, include_budget: true, include_candidates: true }]);
  const fields = host.querySelector(".provider-fields");
  const input = fields.querySelectorAll("input").find(field => field.inputMode === "decimal");
  input.value = "1e-";
  const event = new InputEvent("input");
  Object.defineProperties(event, { target: { value: input }, isComposing: { value: true } });
  fields.oninput(event);
  host.dispatchEvent(event);
  shadowed = true;
  get("settings-refresh").click();
  await tick();
  assert.equal(host.querySelector(".provider-fields"), fields);
  assert.ok(fields.disabled && fields.querySelector(".model-budget").hidden);
  assert.equal(input.value, "1e-");
  apply.click();
  assert.equal(writes.length, 1);
});

test("an unfinished numeric field reopens exactly and a corrected patch preserves explicit false", async () => {
  const { get, owner } = settingsWindow();
  const ui = await source("model-editor", 'export { configEdit, captureFields, hydrateFields } from "./settings-draft";');
  const view = { state: "editable", main: "p/chat", active_file: "agent.json", saved_revision: "rev",
    provider: { id: "p", protocol: "openai-chat", enabled: true, options: { baseURL: "https://example.invalid" } },
    model: { temperature: 1, imageInput: true } };
  function open() {
    const editor = ui.createModelEditor("p", "chat", view);
    get("settings-editor").replaceChildren(editor.fields);
    const edit = ui.configEdit(owner, "project", view, "provider", JSON.stringify(["p", "chat"]));
    if (edit.read()) ui.hydrateFields(editor.fields, edit.read().raw);
    const temperature = editor.fields.querySelectorAll("input").find(node => node.inputMode === "decimal");
    return { editor, edit, temperature };
  }
  const first = open();
  first.temperature.value = "1e-";
  first.editor.fields.querySelectorAll("select").find(node => node.value === "true").value = "false";
  const draft = ui.captureFields(first.editor.fields);
  first.edit.change(draft.raw, draft.safe);
  assert.equal(first.editor.operations(), undefined);
  const next = open();
  assert.equal(next.temperature.value, "1e-");
  assert.equal(next.editor.operations(), undefined);
  next.temperature.value = "0.5";
  assert.deepEqual(next.editor.operations(), [{ op: "put_model", provider_id: "p", model_key: "chat",
    fields: { temperature: 0.5, imageInput: false } }]);
});

for (const superseded of [false, true]) test(superseded
  ? "registration retains the draft without selecting or resubmitting after a superseded receipt"
  : "registration restores an unfinished role and never picks on an unverified write", async () => {
  const { owner: ack } = settingsWindow();
  const { createRoleChoice } = await source("role-choice");
  const owner = {}, selected = [];
  let roles = [], writes = 0, revision = "a".repeat(64), done = false;
  const ticket = "b".repeat(32);
  window.__TAURI_INTERNALS__ = { async invoke(method, data) {
    if (method === "config_get") return { state: "editable", active_file: "agent.json", roles: roles.slice(), saved_revision: revision };
    if (method === "config_apply") {
      const command = data.__TAURI_TO_IPC_KEY__();
      if (command.prepare) return ticket;
      writes++;
      assert.deepEqual(JSON.parse(command.params), { expected_revision: revision, ops: [{ op: "add_role", role: "writer" }] });
      roles = ["writer"];
      revision = "c".repeat(64);
      throw Error("receipt lost");
    }
    if (method === "get_command_receipt") return { command_receipt: done ? { state: "done", reply: JSON.stringify({
      kind: "result", request_id: ticket, value: { config_write: { saved_revision: superseded ? "b".repeat(64) : revision, restart_required: false } },
    }) } : { state: "pending" } };
    throw Error(method);
  } };
  const role = createRoleChoice({ ack, owner, objectId: "composer:new", workspace: "project", current,
    value: "general", onPick: value => selected.push(value) });
  const find = text => role.menu.querySelectorAll("button").find(button => button.textContent === text);
  role.menu.showPopover();
  await tick();
  find("新建职责").click();
  const field = role.menu.querySelectorAll("input").at(-1);
  field.value = "writer";
  field.oninput();
  role.menu.hidePopover();
  role.menu.showPopover();
  await tick();
  assert.equal(role.menu.querySelectorAll("input").at(-1).value, "writer");
  assert.equal(writes, 0);
  find("登记并选用").click();
  await tick();
  assert.equal(writes, 1);
  assert.equal(owner.roleRegistration.pending, true);
  find("重读职责").click();
  await tick();
  assert.equal(owner.roleRegistration.pending, true);
  done = true;
  find("重读职责").click();
  await tick();
  if (superseded) {
    assert.deepEqual(owner.roleRegistration, { value: "writer", pending: false });
    find("放弃此稿").click();
  }
  assert.equal(owner.roleRegistration, undefined);
  assert.deepEqual(selected, []);
  assert.equal(writes, 1);
});

test("first setup creates once, verifies the exact binding and preserves a refused key without recreating", async () => {
  for (const [occupied, lost] of [[false, false], [true, false], [false, true]]) {
    const { get, select, input, owner } = await settings("missing");
    owner.capabilities = ["core", "profiles"];
    const invoke = window.__TAURI_INTERNALS__.invoke;
    let saved, writes = [];
    const key = "TEST_PRIVATE_KEY";
    window.__TAURI_INTERNALS__.invoke = async (method, data) => {
      if (method === "get_command_receipt") {
        assert.deepEqual(data.params, { method: "credential_set", request_id: "c".repeat(32), origin_instance: owner.instance_id });
        return { command_receipt: { state: "done", reply: JSON.stringify({ kind: "error", request_id: data.params.request_id,
          code: "credential_in_use" }) } };
      }
      if (method === "config_get" && saved) return structuredClone(saved);
      if (method === "config_init" || method === "credential_set") {
        const call = data.__TAURI_TO_IPC_KEY__();
        if (call.prepare) return (method === "config_init" ? "a" : "c").repeat(32);
        writes.push(method);
        if (method === "credential_set") {
          assert.equal(call.params.expected_revision, "r2");
          assert.equal(call.params.key, key);
          assert.equal(call.params.value, "private-example");
          if (lost && writes.length === 2) throw Error("lost reply");
          throw { code: "credential_in_use", request_id: call.ticket };
        }
        const params = JSON.parse(call.params);
        assert.equal(params.expected_revision, "rev");
        assert.equal(params.provider.fields.options.apiKey, "{env:" + key + "}");
        saved = { state: "editable", saved_revision: "r2", active_file: "agent.json", main: params.main,
          provider: { id: params.provider.id, enabled: true, options: { apiKey: { source: "env", key, local_set: occupied, process_override: false } } } };
        return { saved_revision: "r2", restart_required: false };
      }
      return invoke(method, data);
    };
    select("DeepSeek");
    get("setup-models").children.at(-1).selected = true;
    get("setup-model").value = "deepseek-v4-flash";
    get("setup-key").value = key;
    get("setup-password").value = "private-example";
    input(get("setup-password"));
    assert.deepEqual(writes, []);
    get("settings-save").click();
    get("settings-save").click();
    await tick();
    assert.deepEqual(writes, occupied ? ["config_init"] : ["config_init", "credential_set"]);
    if (lost) {
      assert.match(get("settings-result").textContent, /凭据保存结果未知/);
      get("settings-refresh").click();
      await tick();
      assert.deepEqual(writes, ["config_init", "credential_set"]);
    }
    assert.match(get("settings-result").textContent, /配置已保存，凭据未保存/);
    assert.doesNotMatch(get("settings-result").textContent, /private-example/);
    const fields = get("settings-editor").querySelector(".credential-fields");
    assert.equal(fields.querySelector("input").value, "private-example");
    assert.equal(get("settings-save").hidden, true);
    const retry = fields.querySelectorAll("button").find(node => node.textContent.includes(occupied ? "确认替换" : "确认添加"));
    retry.click();
    await tick();
    assert.equal(writes.filter(method => method === "config_init").length, 1);
    assert.equal(writes.filter(method => method === "credential_set").length, occupied ? 1 : 2);
  }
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

test("initial setup offers an explicit project picker only after a confirmed config_init", async () => {
  const { get, owner, panel, select } = settingsWindow("missing");
  const { createSettings, createSettingsSaves } = await settingsSource(owner);
  let opened = 0, saved;
  const ui = createSettings({ add: {}, manage: {}, state: {} }, () => {}, () => {}, () => {},
    () => "", createSettingsSaves(), event => { assert.ok(event.isTrusted); opened++; }, assert.fail);
  const invoke = window.__TAURI_INTERNALS__.invoke;
  const writes = [];
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method === "config_get" && saved) return saved;
    if (method !== "config_init") return invoke(method, data);
    const call = data.__TAURI_TO_IPC_KEY__();
    if (call.prepare) return "c".repeat(32);
    const params = JSON.parse(call.params);
    writes.push(method);
    assert.equal(params.main, "deepseek/vendor/Chat");
    saved = { state: "editable", saved_revision: "r2", main: params.main, active_file: "agent.json",
      provider: { id: params.provider.id, enabled: true, options: {} } };
    return { saved_revision: "r2", restart_required: false };
  };
  panel.open = true;
  ui.update({ status: "connected", negotiated: owner });
  await tick();
  ui.open(false);
  await tick();
  const open = panel.querySelectorAll("button").find(node => node.textContent === "打开项目");
  assert.ok(open.hidden);
  select("DeepSeek");
  get("setup-key").value = "";
  get("setup-models").children.at(-1).selected = true;
  get("setup-model").value = "vendor/Chat";
  get("settings-save").click();
  await tick();
  assert.deepEqual(writes, ["config_init"]);
  assert.equal(opened, 0);
  assert.equal(open.hidden, false);
  open.click();
  assert.equal(opened, 1);
});

async function draftWindow() {
  const env = settingsWindow();
  const { createComposer, createControlCenter } = await catalogSource(env.owner, "control-center", 'export { createComposer } from "./composer";');
  const selection = { driver: "native", provider: "a", model: item.model, role: "general", requested_mode: "agent",
    effective_mode: "agent", permission_tier: "full", permission_rules: { sha256: "a".repeat(64), restricted: false },
    effective_permission: 15, backend_ref: "source" };
  const root = { tree_id: "1".repeat(32), run_id: "2".repeat(32), head_seq: "9", selection, state: "completed", effort_locked: false };
  const session = { root, selectedTree: root.tree_id, workspace: "workspace", generation: 1, caughtUp: true, isRemoved: () => false,
    currentAgent: "native", connection: { status: "connected", negotiated: env.owner } };
  const composer = createComposer(session, new Element("button"), new Element("button"));
  const update = createControlCenter(session, composer, assert.fail, assert.fail);
  composer.update();
  update();
  await tick();
  const stage = env.get("compose-stage"), input = stage.querySelector("#draft");
  const edit = (field, value) => { field.value = value; field.oninput(); };
  edit(input, "original text");
  return { ...env, session, composer, stage, input, edit };
}

test("quoting a change edits only the current Agent draft and never sends it", async () => {
  const { composer, session, input, calls } = await draftWindow();
  // The test EventTarget does not dispatch DOM oninput properties.
  input.addEventListener("input", input.oninput);
  const quote = "lib/a.ts +4\n> let x = 1;";
  assert.equal(composer.insertQuote(quote), "");
  composer.update();
  const expected = "original text\n" + quote;
  assert.equal(input.value, expected);
  assert.match(composer.insertQuote("x".repeat(1 << 20)), /1 MiB/);
  input.dispatchEvent(new Event("compositionstart"));
  assert.ok(composer.insertQuote(quote));
  input.dispatchEvent(new Event("compositionend"));
  session.selectedTree = "a".repeat(32);
  assert.ok(composer.insertQuote(quote));
  session.selectedTree = session.root.tree_id;
  session.deleteBlocked = true;
  assert.ok(composer.insertQuote(quote));
  assert.equal(input.value, expected);
  assert.ok(calls.every(method => ["config_get", "config_catalog"].includes(method)));
});

test("Add model only returns to the initiating draft and never changes its selection or sends", async () => {
  for (const stale of [false, true]) {
    const { get, session, composer, stage, input, select, panel, writes, calls } = await draftWindow();
    const trigger = stage.querySelector(".model-trigger");
    stage.querySelector(".model-picker").showPopover();
    await tick();
    composer.modelLinks.add.click();
    await tick();
    select("DeepSeek");
    get("setup-key").value = "";
    get("setup-models").children.at(-1).selected = true;
    get("setup-model").value = "vendor/m";
    get("settings-save").click();
    await tick();
    assert.equal(calls.filter(method => method === "config_apply").length, 2);
    if (stale) session.generation += 2;
    writes.resolve({ saved_revision: "next", restart_required: false });
    await tick();
    assert.equal(panel.open, stale);
    if (!stale) assert.equal(document.activeElement, trigger);
    assert.equal(input.value, "original text");
    assert.match(trigger.title, /原绑定续聊.*native.*a\/vendor\/m/);
    assert.ok(!calls.includes("start_turn"));
  }
});

test("composer identifies the full recipient and distinguishes Native switches from driver and instance handoffs", async () => {
  const { stage, composer, session, edit, input, calls } = await draftWindow();
  const recipient = stage.querySelector(".editor").querySelector(".turn-recipient");
  const trigger = stage.querySelector(".model-trigger");
  const fields = stage.querySelector(".manual-binding");
  const driver = fields.querySelector("select");
  const model = fields.querySelectorAll("input").find(node => node.placeholder === "provider/model");
  assert.match(trigger.title, /原绑定续聊.*native.*a\/vendor\/m.*继承/);
  assert.ok(trigger.getAttribute("aria-label").includes(trigger.title));
  assert.equal(recipient.parentElement, stage.querySelector(".editor"));
  assert.equal(trigger.dataset.visualHint, "");
  assert.ok(trigger.querySelector(".model-level").hidden && recipient.hidden);
  edit(driver, "native");
  edit(model, "b/vendor/m");
  await tick();
  assert.equal(trigger.title, recipient.textContent);
  assert.match(recipient.textContent, /当前.*native.*a\/vendor\/m.*\nNative 换模并发送.*native.*b\/vendor\/m/);
  assert.equal(recipient.parentElement, stage.querySelector(".editor"));
  assert.ok(trigger.querySelector(".model-level").hidden && !recipient.hidden);
  edit(driver, "codex");
  assert.match(recipient.textContent, /交接文字并发送.*codex.*b\/vendor\/m/);
  session.root.selection.driver = "codex";
  composer.update();
  assert.equal(trigger.title, recipient.textContent);
  assert.match(recipient.textContent, /当前.*codex.*a\/vendor\/m.*\n交接文字并发送.*codex.*b\/vendor\/m/);
  assert.equal(input.value, "original text");
  assert.ok(!calls.some(method => ["start_turn", "prepare_handoff"].includes(method)));
});

test("handoff suggestions follow hover and focus without fetching or sending, including no-effort favorites and recents", async () => {
  const { stage, input, session, composer, calls } = await draftWindow();
  const allowed = { state: "allowed", reason: "supported" };
  const capabilities = { root: allowed, resume: allowed, plan: allowed, handoff: allowed };
  const target = { driver: "acp", provider_id: "b", model: "b/other", capabilities };
  const blocked = { ...target, model: "b/blocked",
    capabilities: { ...capabilities, handoff: { state: "blocked", reason: "handoff_unsupported" } } };
  const invoke = window.__TAURI_INTERNALS__.invoke;
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method !== "config_catalog") return invoke(method, data);
    calls.push(method);
    return { view: "running", basis: "running", main: item.model, items: [{ ...item, capabilities }, target, blocked] };
  };
  const menu = stage.querySelector(".model-picker");
  const option = model => menu.querySelectorAll(".choice-model").find(node => node.dataset.model === model);
  const highlight = node => {
    const count = calls.length;
    node.parentElement.onpointerenter({ pointerType: "mouse" });
    assert.equal(node.dataset.highlight, "true");
    assert.ok(node.classList.contains("handoff-option"));
    assert.match(node.getAttribute("aria-description"), /选中不会发送.*无法核实原线程.*本对话的文字.*新线程/);
    assert.equal(node.getAttribute("aria-description"), menu.querySelector(".handoff-hint").textContent);
    node.focus();
    assert.equal(node.dataset.highlight, "true");
    assert.equal(calls.length, count);
  };
  menu.showPopover();
  await tick();
  assert.ok(!option(item.model).classList.contains("handoff-option"));
  assert.ok(option(blocked.model).disabled && !option(blocked.model).classList.contains("handoff-option"));
  assert.equal(option(target.model).parentElement.querySelector(".model-more"), undefined);
  highlight(option(target.model));
  option(item.model).focus();
  option(target.model).focus();
  assert.equal(option(target.model).dataset.highlight, "true");
  option(target.model).parentElement.querySelector(".model-favorite").click();
  const group = text => menu.querySelector(".model-sidebar").querySelectorAll("button").find(b => b.textContent.includes(text)).click();
  group("收藏");
  highlight(option(target.model));
  option(target.model).click();
  assert.equal(document.activeElement, input);
  assert.match(stage.querySelector("#turn-hint").textContent, /选中不会发送.*新线程/);
  menu.showPopover();
  await tick();
  group("最近");
  highlight(option(target.model));
  session.root.effort_locked = true;
  composer.update();
  assert.doesNotMatch(stage.querySelector("#turn-hint").textContent, /选中不会发送.*新线程/);
  menu.showPopover();
  await tick();
  assert.ok(!option(target.model).classList.contains("handoff-option"));
  assert.equal(input.value, "original text");
  assert.ok(!calls.some(method => ["prepare_handoff", "get_turn_handoff", "start_turn"].includes(method)));
});

function continuityForHandoff() {
  const yes = { state: "allowed", reason: "supported" };
  const no = reason => ({ state: "blocked", reason });
  return { resume: no("resume_unavailable"), progress_proof: no("progress_proof_unsupported"),
    text_context: yes, delivery_receipt: yes, structured_history: no("structured_history_unsupported"),
    context_recall: no("context_recall_unsupported") };
}

test("handoff catalog highlights actual limits without sending, probing or reusing an earlier connection", async () => {
  const { stage, owner, session, composer, calls } = await draftWindow();
  owner.handoff_continuity = true;
  const continuity = continuityForHandoff();
  const yes = continuity.text_context;
  const conditional = { state: "conditional", reason: "acp_resume_required", conditions: ["acp_resume_required"] };
  const capabilities = { root: yes, resume: continuity.resume, plan: yes, handoff: yes, continuity };
  const simple = { driver: "acp", provider_id: "b", model: "b/local", capabilities };
  const limited = { ...simple, model: "b/limited", capabilities: { ...capabilities, resume: conditional, handoff: conditional,
    continuity: { ...continuity, resume: conditional, text_context: conditional, delivery_receipt: conditional } } };
  const blocked = { ...simple, model: "b/blocked", capabilities: { ...capabilities, handoff: { state: "blocked", reason: "handoff_unsupported" },
    continuity: { ...continuity, delivery_receipt: { state: "blocked", reason: "delivery_receipt_unsupported" } } } };
  const invoke = window.__TAURI_INTERNALS__.invoke;
  window.__TAURI_INTERNALS__.invoke = async (method, data) => method === "config_catalog"
    ? { view: "running", basis: "running", main: item.model, items: [simple, limited, blocked] } : invoke(method, data);
  const menu = stage.querySelector(".model-picker");
  menu.showPopover();
  await tick();
  const option = row => menu.querySelectorAll(".choice-model").find(node => node.dataset.model === row.model);
  const hint = menu.querySelector(".handoff-hint");
  option(simple).focus();
  assert.match(hint.textContent, /选中不会发送.*无法恢复原会话.*确认新开线程/);
  assert.match(option(simple).title, /接收结构化历史 · 不可用/);
  option(limited).parentElement.onpointerenter({ pointerType: "mouse" });
  assert.match(hint.textContent, /程序须先声明.*接收文字上下文.*确认投递/);
  assert.ok(option(blocked).disabled);
  assert.match(option(blocked).querySelector(".model-info").textContent, /无法确认投递/);
  option(simple).click();
  assert.match(stage.querySelector("#turn-hint").textContent, /无法恢复原会话/);
  session.connection = { status: "connected", negotiated: negotiated() };
  composer.update();
  assert.match(stage.querySelector("#turn-hint").textContent, /未协商交接能力/);
  assert.ok(!calls.some(method => ["prepare_handoff", "get_turn_handoff", "start_turn"].includes(method)));
});

test("a negotiated target without ordinary resume offers a read-only handoff even when it is already active", async ctx => {
  const { stage, owner, session, composer, input } = await draftWindow();
  owner.handoff_continuity = true;
  session.currentAgent = "local-command";
  const { selection } = session.root;
  selection.driver = "acp";
  const continuity = continuityForHandoff();
  const yes = continuity.text_context;
  const row = { ...item, driver: selection.driver, capabilities: { root: yes, resume: continuity.resume, handoff: yes, plan: yes, continuity } };
  const starts = [], prepares = [];
  const invoke = window.__TAURI_INTERNALS__.invoke;
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method === "config_catalog") return { view: "running", basis: "running", main: row.model, items: [row] };
    if (method === "prepare_handoff") {
      prepares.push(JSON.parse(data.__TAURI_TO_IPC_KEY__().params));
      const target = { ...selection };
      delete target.backend_ref;
      return { source: { seq: "1", selection }, target, base_seq: "9", body: "text", bytes: 4,
        sha256: createHash("sha256").update("text").digest("hex"), confirmation_sha256: "b".repeat(64), continuity,
        plan: { action: "replace", reason: "resume_unavailable", sent: [], skipped: [], omitted_count: 0, import: { mode: "local", refs: [] } } };
    }
    if (method === "start_turn") {
      const call = data.__TAURI_TO_IPC_KEY__();
      if (call.prepare) return "4".repeat(32);
      starts.push(JSON.parse(call.params));
      return { tree_id: session.root.tree_id, run_id: "5".repeat(32) };
    }
    return invoke(method, data);
  };
  composer.update();
  const menu = stage.querySelector(".model-picker");
  menu.showPopover();
  await tick();
  const active = menu.querySelector(".choice-model");
  assert.ok(active && !active.disabled);
  active.click();
  assert.equal(input.value, "original text");
  assert.equal(prepares.length + starts.length, 0);
  assert.match(stage.querySelector(".send").title, /准备交接/);
  stage.querySelector(".send").click();
  const card = document.body.querySelector(".handoff");
  await ctx.waitFor(() => assert.equal(card?.querySelector(".warning")?.textContent, "继续切换并发送"));
  assert.equal(prepares.length, 1);
  assert.equal(starts.length, 0);
  assert.equal(prepares[0].model, selection.model);
  assert.ok(!("fresh" in prepares[0].context));
  card.querySelector(".warning").click();
  await ctx.waitFor(() => assert.equal(starts.length, 1));
  assert.equal(starts[0].handoff.confirm_new, true);
});

test("resume_unavailable prepares the original question once and only explicit confirmation starts a new thread", async ctx => {
  for (const change of ["confirm", "cold", "cancel", "kimi", "unknown-agent", "unnegotiated", "permission", "head", "draft",
    "mismatch", "unknown", "failure", "identity", "new-root", "profile-during-prepare", "leave-during-prepare"]) {
    const { stage, owner, session, composer, input, edit } = await draftWindow();
    const { root } = session;
    const { tree_id, selection } = root;
    if (change !== "unnegotiated") owner.handoff_continuity = true;
    session.currentAgent = change === "kimi" ? "kimi-code" : change === "unknown-agent" ? "unknown"
      : change === "cold" || change.endsWith("-during-prepare") ? "acp" : "local-command";
    selection.driver = "acp";
    composer.update();
    document.hasFocus = () => true;
    input.focus();
    const prepares = [], starts = [];
    const invoke = window.__TAURI_INTERNALS__.invoke;
    window.__TAURI_INTERNALS__.invoke = async (method, data) => {
      if (method === "start_turn") {
        const call = data.__TAURI_TO_IPC_KEY__();
        if (call.prepare) return String(starts.length + 4).repeat(32);
        starts.push(JSON.parse(call.params));
        if (starts.length > 1) return { tree_id, run_id: "6".repeat(32) };
        if (change === "permission") owner.capabilities.pop();
        if (change === "identity") selection.backend_ref = "changed";
        if (change === "new-root") session.root = { ...root, selection: { ...selection, backend_ref: "changed" } };
        if (change === "head") root.head_seq = "10";
        if (change === "draft") edit(input, "new draft");
        throw { code: change === "unknown" ? "run_unresolved" : "resume_unavailable", request_id: call.ticket,
          ...(change === "failure" && { failure: {} }) };
      }
      if (method === "prepare_handoff") {
        prepares.push(JSON.parse(data.__TAURI_TO_IPC_KEY__().params));
        if (change === "profile-during-prepare") session.currentAgent = "kimi-code";
        if (change === "leave-during-prepare") composer.leaveView();
        const target = { ...selection };
        delete target.backend_ref;
        if (change === "mismatch") target.effective_permission = 7;
        return { source: { seq: "1", selection }, target, base_seq: "9", body: "text", bytes: 4,
          sha256: createHash("sha256").update("text").digest("hex"), confirmation_sha256: "b".repeat(64),
          continuity: continuityForHandoff(), plan: { action: "replace", reason: "resume_unavailable",
            sent: [], skipped: [], omitted_count: 1, import: { mode: "local", refs: ["2:2:1"] } } };
      }
      return invoke(method, data);
    };
    const send = stage.querySelector(".send");
    send.click();
    await ctx.waitFor(() => assert.equal(starts.length, 1, change));
    const dialog = () => document.body.querySelector(".handoff");
    if (!["confirm", "cold", "cancel"].includes(change)) {
      await ctx.waitFor(() => assert.notEqual(send.getAttribute("aria-label"), "发送中 (Enter)"));
      assert.equal(prepares.length, change === "mismatch" || change.endsWith("-during-prepare") ? 1 : 0, change);
      assert.equal(starts.length, 1, change);
      if (["unknown", "failure", "unnegotiated", "kimi", "unknown-agent", "identity", "new-root", "permission"].includes(change)) {
        assert.ok(send.disabled && stage.querySelector(".model-trigger").disabled, change);
      }
      assert.ok(!dialog()?.open, change);
      assert.equal(input.value, change === "draft" ? "new draft" : "original text");
      continue;
    }
    await ctx.waitFor(() => assert.ok(dialog()?.open));
    assert.equal(starts.length, 1);
    assert.equal(prepares.length, 1);
    assert.equal(prepares[0].tree_id, tree_id);
    assert.equal(prepares[0].model, selection.model);
    assert.equal(prepares[0].driver, "acp");
    assert.deepEqual(prepares[0].context, { input_bytes: 13, input_sha256: createHash("sha256").update("original text").digest("hex") });
    const card = dialog();
    assert.match(card.querySelector(".handoff-reason").textContent, /本轮未发送.*同一模型.*新开后端线程/);
    assert.match(card.querySelector(".handoff-capabilities").textContent, /查回历史 · 不可用/);
    assert.ok(card.querySelectorAll("p").some(p => /本轮不能查回.*发送前选入.*明确排除/.test(p.textContent)));
    const confirm = card.querySelector(".primary");
    assert.equal(confirm.textContent, "继续切换并发送");
    if (change === "cancel") {
      card.querySelectorAll("button").find(b => b.textContent === "取消").click();
      confirm.click();
      await tick();
      assert.equal(input.value, "original text");
      assert.equal(starts.length, 1);
    } else {
      confirm.click();
      confirm.click();
      await ctx.waitFor(() => assert.equal(starts.length, 2));
      assert.equal(starts[1].input, starts[0].input);
      assert.equal(starts[1].model, selection.model);
      assert.equal(starts[1].handoff.confirm_new, true);
      assert.deepEqual(starts[1].handoff.context, prepares[0].context);
      assert.equal(selection.backend_ref, "source");
    }
  }
});

async function switchWindow({ action = "replace", reason = "resume_unsupported", empty = false, local = false, wait, reserve, refusal } = {}) {
  const env = await draftWindow();
  const { stage, edit, session, input } = env;
  document.hasFocus = () => true;
  const fields = stage.querySelector(".manual-binding");
  const model = fields.querySelectorAll("input").find(node => node.placeholder === "provider/model");
  const { selection, tree_id } = session.root;
  const driver = reason === "handoff_history_unverified" ? "codex" : "acp";
  const target = { ...selection, driver, provider: "b", model: "b/other" };
  if (action !== "resume") delete target.backend_ref;
  edit(fields.querySelector("select"), target.driver);
  edit(model, target.model);
  input.focus();
  const prepares = [], starts = [];
  const invoke = window.__TAURI_INTERNALS__.invoke;
  const refs = empty ? [] : ["2:2:1"];
  const send = stage.querySelector(".send");
  const dialog = () => document.body.querySelector(".handoff");
  const enter = () => input.dispatchEvent(Object.assign(new Event("keydown", { cancelable: true }), { key: "Enter" }));
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method === "config_get" && data.params.provider_id === target.provider) {
      return { ...await invoke(method, data), provider: { id: target.provider, driver, auth_mode: "local" } };
    }
    if (method === "prepare_handoff") {
      const params = JSON.parse(data.__TAURI_TO_IPC_KEY__().params);
      prepares.push(params);
      if (wait) await wait;
      if (refusal) throw { code: refusal };
      const body = params.body ?? "reviewed text";
      return { source: { seq: "1", selection }, target, base_seq: "9", body, bytes: Buffer.byteLength(body),
        sha256: createHash("sha256").update(body).digest("hex"), confirmation_sha256: String(prepares.length).repeat(64),
        plan: { action, sent: action === "replace" ? [] : refs, skipped: ["3:3:1"], omitted_count: 2,
          ...(action === "replace" && { reason, import: empty ? { mode: "local", reason: "empty", refs }
            : local ? { mode: "local", refs } : { mode: "model", model: "summary/compact", refs } }) } };
    }
    if (method === "start_turn") {
      const call = data.__TAURI_TO_IPC_KEY__();
      if (call.prepare) {
        if (reserve) await reserve();
        return "4".repeat(32);
      }
      starts.push(JSON.parse(call.params));
      return { tree_id, run_id: "5".repeat(32) };
    }
    return invoke(method, data);
  };
  return { ...env, model, send, enter, dialog, prepares, starts };
}

test("an unknown handoff never resubmits, unlocks or changes targets until the matching command and delivery receipts",
  ctx => checkUnknownHandoff(ctx));

test("the first verified handoff run survives automatic recovery and late manual reads across views", async ctx => {
  await checkUnknownHandoff(ctx, "automatic");
  await checkUnknownHandoff(ctx, "manual");
});

test("a late unsent handoff receipt cannot unlock a changed head until the original request is checked again",
  ctx => checkUnknownHandoff(ctx, "not_sent"));

async function checkUnknownHandoff(ctx, first) {
  const { stage, session, owner, composer, input, send, enter, prepares } = await switchWindow({ action: "open" });
  const { tree_id, selection } = session.root;
  const invoke = window.__TAURI_INTERNALS__.invoke;
  const request_id = "4".repeat(32), run_id = "5".repeat(32);
  const starts = [], queries = [], lookups = [];
  const target = { ...selection, driver: "acp", provider: "b", model: "b/other", backend_ref: "assigned" };
  const body = "reviewed text";
  const applied = { source: { seq: "1", selection }, target, base_seq: "9", bytes: Buffer.byteLength(body),
    sha256: createHash("sha256").update(body).digest("hex"), confirmation_sha256: "1".repeat(64),
    state: "applied", effective_binding: { seq: "11", selection: target } };
  session.openTree = () => {};
  let receipt, delivery;
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method === "start_turn") {
      const call = data.__TAURI_TO_IPC_KEY__();
      if (call.prepare) return request_id;
      starts.push(JSON.parse(call.params));
      throw { code: "run_unresolved", request_id, ...(first === "automatic" && { accepted_run_id: run_id }) };
    }
    if (method === "get_command_receipt") {
      queries.push(data.params);
      return { command_receipt: receipt };
    }
    if (method === "get_turn_handoff") {
      lookups.push(JSON.parse(data.__TAURI_TO_IPC_KEY__().params));
      return delivery;
    }
    return invoke(method, data);
  };
  enter();
  const check = () => stage.querySelectorAll("button").find(b => b.textContent === "核实交接回执");
  await ctx.waitFor(() => assert.ok(check()));
  const locked = () => {
    composer.update();
    assert.ok(send.disabled && stage.querySelector(".model-trigger").disabled);
    assert.equal(input.value, "original text");
    enter();
    assert.equal(starts.length, 1);
    assert.equal(prepares.length, 1);
  };
  locked();
  session.generation++;
  session.connection = { status: "connected", negotiated: { ...owner, capabilities: ["core"] } };
  locked();
  await check().onclick();
  assert.equal(queries.length, 0);
  session.connection = { status: "connected", negotiated: { ...owner } };
  const done = (value, id = request_id) => ({ state: "done", reply: JSON.stringify({ kind: "result", request_id: id, value }) });
  if (first === "not_sent") {
    receipt = done({ tree_id, run_id });
    session.root = { ...session.root, run_id, start_seq: "10", head_seq: "12", state: "failed", handoff_state: "unconfirmed" };
    const unsent = { ...applied, state: "unconfirmed", reason: "handoff_not_sent", effective_binding: applied.source };
    const delayed = Promise.withResolvers();
    delivery = delayed.promise;
    const checking = check().onclick();
    await ctx.waitFor(() => assert.equal(lookups.length, 1));
    session.root = { ...session.root, head_seq: "13" };
    delayed.resolve(unsent);
    await checking;
    locked();
    delivery = unsent;
    await check().onclick();
    assert.ok(!send.disabled && !stage.querySelector(".model-trigger").disabled);
    assert.equal(input.value, "original text");
    assert.deepEqual(lookups, [{ tree_id, run_id }, { tree_id, run_id }]);
    assert.equal(starts.length, 1);
    assert.equal(prepares.length, 1);
    return;
  }
  if (first) {
    const { root } = session;
    receipt = done({ tree_id, run_id });
    const pending = first === "manual" ? check().onclick() : undefined;
    composer.leaveView();
    session.generation++;
    session.selectedTree = "7".repeat(32);
    session.root = { ...root, tree_id: session.selectedTree };
    composer.update();
    await pending;
    assert.equal(input.value, "");
    session.generation++;
    session.selectedTree = tree_id;
    session.root = root;
    locked();
    delivery = applied;
    const refusal = { state: "done", reply: JSON.stringify({ kind: "error", request_id, code: "head_conflict" }) };
    for (receipt of [done({ tree_id, run_id: "6".repeat(32) }), refusal]) {
      await check().onclick();
      locked();
    }
    assert.equal(queries.length, first === "manual" ? 3 : 2);
    assert.equal(lookups.length, 0);
  }
  const prior = queries.length;
  for (receipt of [undefined, { state: "pending" }, { state: "unknown" }, done({}), done({ tree_id: run_id, run_id }), done({ tree_id, run_id }, run_id)]) {
    locked();
    await check().onclick();
  }
  assert.equal(lookups.length, 0);
  receipt = done({ tree_id, run_id });
  for (delivery of [null, { ...applied, confirmation_sha256: "d".repeat(64) },
    { ...applied, state: "pending", effective_binding: applied.source },
    { ...applied, state: "unconfirmed", effective_binding: applied.source, reason: "handoff_delivery_unconfirmed" }]) {
    await check().onclick();
    locked();
  }
  delivery = applied;
  await check().onclick();
  assert.equal(input.value, "");
  assert.equal(starts.length, 1);
  assert.equal(queries.length - prior, 11);
  assert.equal(lookups.length, 5);
  for (const query of queries) assert.deepEqual(query, { method: "start_turn", request_id, origin_instance: owner.instance_id });
  for (const lookup of lookups) assert.deepEqual(lookup, { tree_id, run_id });
}

test("a live replacement uses the original scope, asks once and submits only on explicit confirmation", async ctx => {
  const { session, stage, send, enter, dialog, prepares, starts } = await switchWindow();
  assert.match(stage.querySelector("#turn-hint").textContent, /切回.*新线程/);
  send.focus();
  send.click();
  enter();
  send.onclick({ detail: 2 });
  await ctx.waitFor(() => assert.ok(dialog()?.open));
  assert.equal(prepares.length, 1);
  assert.equal(starts.length, 0);
  const card = dialog();
  assert.ok(card.querySelector("button").autofocus);
  assert.equal(card.querySelector("button").getAttribute("aria-label"), "关闭");
  assert.equal(card.querySelector("button").textContent, "");
  assert.ok(card.querySelector("button").querySelector("svg"));
  assert.equal(card.querySelector(".handoff-material").open, false);
  assert.match(card.querySelector("strong").textContent, /acp.*b\/other/);
  assert.match(card.querySelector(".handoff-reason").textContent, /原线程末轮.*新开后端线程.*StarsCode 对话保留.*保留草稿/);
  assert.match(card.querySelector(".handoff-scope").textContent, /导入范围 1 片.*排除 1.*省略 2/);
  assert.ok(card.querySelectorAll("p").some(p => /summary\/compact.*完整编号片段.*另行计费/.test(p.textContent)));
  const confirm = card.querySelector(".primary");
  assert.equal(confirm.textContent, "继续切换并发送");
  confirm.click();
  confirm.click();
  await ctx.waitFor(() => assert.equal(starts.length, 1));
  assert.equal(prepares.length, 1);
  assert.equal(starts[0].input, "original text");
  assert.equal(starts[0].model, "b/other");
  assert.deepEqual(starts[0].handoff, { confirmed: true, action: "replace", confirm_new: true, base_seq: "9",
    body: "reviewed text", confirmation_sha256: "1".repeat(64), context: prepares[0].context });
  assert.equal(session.root.selection.model, item.model);
});

test("withdrawn context with no fragments keeps the warning and cancelling leaves the unsent selection and text", async ctx => {
  const { input, model, enter, dialog, starts, prepares } = await switchWindow({ reason: "context_withdrawn", empty: true });
  enter();
  enter();
  await ctx.waitFor(() => assert.ok(dialog()?.open));
  const card = dialog();
  assert.match(card.querySelector(".handoff-reason").textContent, /撤回.*外部副本/);
  assert.match(card.querySelector(".handoff-scope").textContent, /导入范围 0 片/);
  assert.ok(card.querySelectorAll("p").some(p => /未选入历史片段.*不调用压缩模型/.test(p.textContent)));
  card.querySelectorAll("button").find(b => b.textContent === "取消").click();
  card.querySelector(".primary").click();
  await tick();
  assert.ok(!dialog());
  assert.equal(input.value, "original text");
  assert.equal(model.value, "b/other");
  assert.equal(prepares.length, 1);
  assert.equal(starts.length, 0);
  enter();
  await ctx.waitFor(() => assert.equal(dialog().querySelector(".warning")?.textContent, "继续切换并发送"));
  assert.equal(dialog().querySelector(".handoff-material").open, true);
  assert.equal(prepares.length, 2);
  assert.deepEqual(prepares[1], prepares[0]);
  assert.equal(starts.length, 0);
  dialog().querySelector("button").click();
  assert.ok(!dialog());
  assert.equal(input.value, "original text");
  assert.equal(starts.length, 0);
});

test("manual replacement shows delivered Codex history warnings and local compaction without repeating the preview notice", async ctx => {
  const { get, dialog, prepares, starts } = await switchWindow({ reason: "handoff_history_unverified", local: true });
  get("turn-tools").querySelector(".preview-handoff").click();
  await ctx.waitFor(() => assert.equal(dialog()?.querySelector(".warning")?.textContent, "继续切换并发送"));
  assert.match(dialog().querySelector(".handoff-reason").textContent, /已送达 Codex.*历史未通过核验.*请勿重发原问题/);
  const method = dialog().querySelectorAll("p").find(p => p.textContent.includes("本地精简")).textContent;
  assert.match(method, /不调用压缩模型.*手写文字和新问题只发给接手方/);
  assert.doesNotMatch(method, /预览不调用模型/);
  assert.equal(prepares.length, 1);
  assert.equal(starts.length, 0);
});

test("a replacement cannot be confirmed once the grant changes or the connection goes away", async ctx => {
  for (const change of ["permissions", "connection", "access"]) {
    const { enter, dialog, owner, session, starts } = await switchWindow();
    enter();
    await ctx.waitFor(() => assert.ok(dialog()?.open));
    const confirm = dialog().querySelector(".primary");
    if (change === "permissions") owner.capabilities = ["core"];
    if (change === "connection") session.connection = { status: "disconnected" };
    if (change === "access") session.deleteBlocked = true;
    confirm.click();
    await tick();
    assert.equal(starts.length, 0, change);
  }
});

test("editing a replacement invalidates the old confirmation until the reviewed text has been prepared again", async ctx => {
  const { enter, dialog, edit, prepares, starts } = await switchWindow();
  enter();
  await ctx.waitFor(() => assert.ok(dialog()?.open));
  const card = dialog(), confirm = card.querySelector(".primary");
  card.querySelector(".handoff-material").open = true;
  edit(card.querySelector(".handoff-material").querySelector("textarea"), "new material");
  assert.ok(confirm.disabled);
  confirm.onclick({ detail: 1 });
  assert.equal(starts.length, 0);
  card.querySelectorAll("button").find(b => b.textContent === "重新准备").click();
  await ctx.waitFor(() => assert.ok(!confirm.disabled));
  assert.equal(prepares.length, 2);
  confirm.click();
  await ctx.waitFor(() => assert.equal(starts.length, 1));
  assert.equal(starts[0].handoff.body, "new material");
  assert.equal(starts[0].handoff.confirmation_sha256, "2".repeat(64));
});

test("late replacements cannot steal focus or authorize another draft, panel, dialog, tree or grant", async ctx => {
  for (const changed of ["focus", "blur", "draft", "model", "panel", "overlay", "tree", "grants"]) {
    const wait = Promise.withResolvers();
    const { stage, get, owner, session, input, edit, model, enter, composer, dialog, prepares, starts } = await switchWindow({ wait: wait.promise });
    enter();
    await ctx.waitFor(() => assert.equal(prepares.length, 1));
    if (changed === "focus") stage.querySelector(".model-trigger").focus();
    if (changed === "blur") window.dispatchEvent(new Event("blur"));
    if (changed === "draft") edit(input, "newer");
    if (changed === "model") edit(model, "b/updated");
    if (changed === "panel") composer.leaveView();
    if (changed === "overlay") get("settings-panel").open = true;
    if (changed === "tree") session.generation++;
    if (changed === "grants") owner.capabilities = ["core"];
    const original = document.activeElement;
    wait.resolve();
    await ctx.waitFor(() => assert.ok(!stage.querySelector(".send").disabled));
    assert.ok(!dialog(), changed);
    assert.equal(document.activeElement, original, changed);
    assert.equal(input.value, changed === "draft" ? "newer" : "original text");
    assert.equal(starts.length, 0);
    if (changed === "focus") {
      get("turn-tools").querySelector(".preview-handoff").click();
      await ctx.waitFor(() => assert.equal(prepares.length, 2));
      assert.ok(dialog()?.open);
    }
  }
});

test("leaving the chat invalidates a handoff before submission, including while reserving its ticket", async ctx => {
  for (const action of ["open", "resume", "replace"]) {
    for (const step of ["prepare", "ticket"]) {
      const wait = Promise.withResolvers();
      let reserving = false;
      const { input, model, send, enter, composer, dialog, prepares, starts } = await switchWindow({
        action, wait: step === "prepare" ? wait.promise : undefined,
        reserve() { reserving = true; return wait.promise; },
      });
      enter();
      await ctx.waitFor(() => assert.equal(prepares.length, 1));
      if (step === "ticket") {
        if (action === "replace") {
          await ctx.waitFor(() => assert.ok(dialog()?.open));
          dialog().querySelector(".primary").click();
        }
        await ctx.waitFor(() => assert.ok(reserving));
      }
      composer.leaveView();
      wait.resolve();
      await ctx.waitFor(() => assert.ok(!send.disabled || starts.length));
      assert.equal(starts.length, 0, action + " " + step);
      assert.equal(reserving, step === "ticket");
      assert.ok(!dialog()?.open);
      assert.equal(input.value, "original text");
      assert.equal(model.value, "b/other");
    }
  }
});

test("open and resume keep direct delivery while unsupported and unconfirmed handoffs never auto-retry", async ctx => {
  const blocked = await switchWindow();
  blocked.owner.capabilities = [];
  blocked.composer.update();
  assert.ok(blocked.send.disabled && blocked.get("turn-tools").querySelector(".preview-handoff").hidden);
  blocked.enter();
  await tick();
  assert.ok(!blocked.dialog() && !blocked.prepares.length && !blocked.starts.length);
  for (const action of ["open", "resume"]) {
    const { enter, dialog, prepares, starts } = await switchWindow({ action });
    enter();
    await ctx.waitFor(() => assert.equal(starts.length, 1));
    assert.ok(!dialog());
    assert.equal(prepares.length, 1);
    assert.equal(starts[0].handoff.action, action);
    assert.ok(!("confirm_new" in starts[0].handoff));
  }
  for (const refusal of ["handoff_unsupported", "handoff_delivery_unconfirmed", "permission_unsupported"]) {
    const { send, dialog, prepares, starts, input } = await switchWindow({ refusal });
    send.click();
    await ctx.waitFor(() => assert.equal(prepares.length, 1));
    await tick();
    assert.ok(!dialog());
    assert.equal(starts.length, 0);
    assert.equal(input.value, "original text");
  }
});

test("a verified unsent handoff restores the original request for preview without overwriting a newer draft", async ctx => {
  const { ThreadProjection } = await source("projection");
  for (const action of ["open", "resume"]) {
    const { session, composer, stage, input, edit, enter, dialog, prepares, starts, get } = await switchWindow({ action });
    const { tree_id, selection } = session.root;
    const run_id = "5".repeat(32);
    const receipt = Promise.withResolvers();
    const invoke = window.__TAURI_INTERNALS__.invoke;
    const lookups = [];
    window.__TAURI_INTERNALS__.invoke = async (method, data) => {
      if (method === "get_turn_handoff") {
        lookups.push(JSON.parse(data.__TAURI_TO_IPC_KEY__().params));
        return receipt.promise;
      }
      const result = await invoke(method, data);
      if (method === "prepare_handoff") result.base_seq = session.root.head_seq;
      if (method === "start_turn" && starts.length === 2) return { tree_id, run_id: "6".repeat(32) };
      return result;
    };
    enter();
    await ctx.waitFor(() => assert.ok(starts.length === 1 && input.value === ""));
    const { handoff } = starts[0];
    const target = { ...selection, driver: "acp", provider: "b", model: "b/other",
      backend_ref: action === "open" ? "assigned" : selection.backend_ref };
    const source = { seq: "1", selection };
    const metadata = { source, base_seq: handoff.base_seq, confirmation_sha256: handoff.confirmation_sha256,
      bytes: Buffer.byteLength(handoff.body), sha256: createHash("sha256").update(handoff.body).digest("hex") };
    const projection = new ThreadProjection({ ...session.root, start_seq: "1" });
    projection.apply({ seq: "10", type: "run.started", payload: { run_id, task_id: tree_id, selection: target, handoff: metadata } });
    session.root = projection.view;
    composer.update();
    projection.apply({ seq: "11", type: "task.state", payload: { run_id, task_id: tree_id, state: "running" } });
    projection.apply({ seq: "12", type: "run.finished", payload: { run_id, task_id: tree_id, state: "failed" } });
    session.root = projection.view;
    composer.update();
    if (action === "resume") edit(input, "newer draft");
    receipt.resolve({ ...metadata, target, effective_binding: source, state: "unconfirmed", reason: "handoff_not_sent" });
    if (action === "resume") {
      const restore = () => stage.querySelectorAll("button").find(b => !b.hidden && b.textContent === "恢复原问题和选排");
      await ctx.waitFor(() => assert.ok(restore()?.disabled));
      assert.equal(input.value, "newer draft");
      edit(input, "");
      restore().click();
    }
    const preview = get("turn-tools").querySelector(".preview-handoff");
    await ctx.waitFor(() => assert.ok(!preview.hidden && !preview.disabled && input.value === "original text"));
    assert.deepEqual(lookups, [{ tree_id, run_id }]);
    assert.equal(starts.length, 1);
    assert.equal(prepares.length, 1);
    assert.ok(!dialog());
    enter();
    const confirm = () => dialog()?.querySelectorAll("button").find(b => b.textContent === "确认交接并发送");
    await ctx.waitFor(() => assert.ok(dialog()?.open && prepares.length === 2 && confirm() && !confirm().disabled));
    assert.deepEqual(prepares[1], { ...prepares[0], context: { ...handoff.context, exclude: ["3:3:1"] } });
    assert.equal(starts.length, 1);
    assert.equal(session.root.selection, selection);
    confirm().click();
    await ctx.waitFor(() => assert.equal(starts.length, 2));
    assert.deepEqual(starts[1].handoff, { ...handoff, context: prepares[1].context, base_seq: "12", confirmation_sha256: "2".repeat(64) });
  }
});

test("a refusal offers the exact credential target, while unknown delivery freezes selection and never retries", async () => {
  for (const code of ["credential_unavailable", "handoff_delivery_unconfirmed"]) {
    const { stage, input, composer, session, edit } = await draftWindow();
    const invoke = window.__TAURI_INTERNALS__.invoke;
    let sends = 0, request;
    composer.modelLinks.locate = target => { request = target; };
    window.__TAURI_INTERNALS__.invoke = async (method, data) => {
      if (method !== "start_turn") return invoke(method, data);
      const call = data.__TAURI_TO_IPC_KEY__();
      if (call.prepare) return "3".repeat(32);
      sends++;
      throw { code, request_id: call.ticket };
    };
    const send = stage.querySelector(".send");
    send.click();
    await tick();
    const recovery = stage.querySelector(".turn-recovery");
    assert.equal(input.value, "original text");
    if (code === "credential_unavailable") {
      const locate = recovery.querySelectorAll("button").find(button => button.textContent === "定位凭据 · a");
      locate.click();
      assert.ok(request.current() && request.credentials);
      assert.equal(request.provider_id, "a");
      assert.equal(request.driver, "native");
      request = undefined;
      session.generation += 2;
      locate.click();
      assert.equal(request, undefined);
      edit(input, "new text");
      assert.equal(recovery.hidden, true);
    } else {
      assert.ok(send.disabled && !composer.canChooseModel() && recovery.hidden);
      assert.match(stage.querySelector(".model-trigger").title, /投递待核实/);
      send.click();
    }
    assert.equal(sends, 1);
  }
});

test("credential repair focuses the chosen instance and ignores a changed driver or an expired project", async () => {
  for (const scenario of ["match", "driver", "project"]) {
    const { composer, session, get, input, calls } = await draftWindow();
    const invoke = window.__TAURI_INTERNALS__.invoke;
    const visits = [];
    window.__TAURI_INTERNALS__.invoke = async (method, data) => {
      if (method !== "config_get" || !data.params.provider_id) return invoke(method, data);
      visits.push(data.params.provider_id);
      const provider = { id: "a", enabled: true, options: { apiKey: { source: "env", key: "TEST_KEY", local_set: false, process_override: false },
        baseURL: "https://example.invalid" }, protocol: "openai-chat" };
      if (scenario === "driver") provider.driver = "codex";
      return { state: "editable", provider, main: item.model, saved_revision: "rev", active_file: "agent.json" };
    };
    composer.modelLinks.locate({ current: () => session.generation === 1, driver: "native", provider_id: "a", credentials: true });
    if (scenario === "project") session.generation += 2;
    await tick();
    assert.deepEqual(visits, ["a", "a"]); // repair target and local product grouping
    if (scenario === "match") {
      assert.ok(get("settings-editor").contains(document.activeElement), get("settings-status").textContent);
      assert.equal(document.activeElement.textContent, "管理本地凭据");
    } else {
      assert.match(get("settings-status").textContent, /重新核对实例/);
      assert.equal(get("settings-editor").querySelector(".settings-manage"), undefined);
    }
    assert.equal(input.value, "original text");
    assert.ok(calls.every(method => ["config_get", "config_catalog"].includes(method)));
  }
});

test("a live Codex acknowledgement is checked once more at a failed finish without resending", async () => {
  for (const [state, reason] of [["failed", "handoff_history_unverified"], ["cancelled"], ["failed"]]) {
    const { owner, get, calls } = settingsWindow();
    const { createComposer } = await source("composer");
    const selection = { driver: "native", provider: "a", model: item.model, role: "general", requested_mode: "agent",
      effective_mode: "agent", permission_tier: "work", permission_rules: { sha256: "a".repeat(64), restricted: false },
      effective_permission: 15, backend_ref: "source" };
    const target = { ...selection, driver: "codex", provider: "b", model: "b/other", backend_ref: "previous" };
    const root = { tree_id: "1".repeat(32), run_id: "2".repeat(32), start_seq: "10", head_seq: "12",
      selection: target, handoff_state: "applied", state: "running" };
    const session = { root, selectedTree: root.tree_id, workspace: "workspace", generation: 1, caughtUp: true,
      isRemoved: () => false, currentAgent: "codex", connection: { status: "connected", negotiated: owner } };
    const invoke = window.__TAURI_INTERNALS__.invoke;
    const reads = [];
    window.__TAURI_INTERNALS__.invoke = async (method, data) => {
      if (method !== "get_turn_handoff") return invoke(method, data);
      reads.push(root.state);
      return { source: { seq: "1", selection }, target, base_seq: "9", bytes: 4, sha256: "c".repeat(64),
        confirmation_sha256: "a".repeat(64), state: "applied", effective_binding: { seq: "12", selection: target },
        ...(root.state !== "running" && reason && { reason }) };
    };
    const composer = createComposer(session, new Element("button"), new Element("button"));
    composer.update();
    await tick();
    const notice = get("compose-stage").querySelector(".notice-summary");
    assert.doesNotMatch(notice.children[0].textContent, /已送达 Codex/);
    let warning;
    notice.classList.toggle = (name, value) => { if (name === "warning") warning = value; };
    root.state = state;
    root.head_seq = "13";
    composer.update();
    await tick();
    composer.update();
    assert.deepEqual(reads, ["running", state]);
    assert.equal(calls.includes("start_turn"), false);
    assert.equal(/已送达 Codex.*请勿重发/.test(notice.children[0].textContent), !!reason);
    if (reason) assert.ok(!notice.hidden && warning);
  }
});

test("only model changes invalidate a recoverable handoff, and a nested save rechecks the target", async ctx => {
  const { owner, get, panel, select, left, writes } = settingsWindow();
  // Both components must share the model creator registered by the control center.
  const { createComposer, createControlCenter } = await catalogSource(owner, "control-center", 'export { createComposer } from "./composer";');
  const tree_id = "1".repeat(32), run_id = "2".repeat(32);
  const selection = { driver: "native", provider: "a", model: item.model, role: "general", requested_mode: "agent",
    effective_mode: "agent", permission_tier: "work", permission_rules: { sha256: "a".repeat(64), restricted: false },
    effective_permission: 15, backend_ref: "source" };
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
  const catalogViews = [];
  window.__TAURI_INTERNALS__.invoke = async (method, data) => {
    if (method === "config_catalog") catalogViews.push(data.params.view);
    if (method === "config_get") {
      if (!revision) throw { code: "config_io_error" };
      return { ...await invoke(method, data), saved_revision: revision,
        ...(data.params.provider_id === target.provider && { provider: { id: target.provider, driver: target.driver, auth_mode: "local" } }) };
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
  const handoff = () => document.body.querySelector(".handoff");
  const handoffActions = () => handoff().querySelector(".sent").parentElement.children
    .find(node => node.classList?.contains("line") && (node.querySelector(".primary") || node.querySelector(".warning")));
  const confirm = () => handoffActions().querySelector(".primary") ?? handoffActions().querySelector(".warning");
  const preview = get("turn-tools").querySelector(".preview-handoff");
  preview.click();
  await ctx.waitFor(() => assert.equal(confirm().disabled, false));
  assert.ok(handoff().open);
  assert.equal(confirm().className, "primary");
  const details = handoff().querySelector(".shared-plan").querySelector("details");
  details.open = true;
  details.ontoggle();
  await tick();
  const [first, second] = handoff().querySelectorAll(".shared-row");
  first.querySelectorAll("button")[0].click();
  second.querySelectorAll("button")[1].click();
  assert.ok(confirm().disabled);
  handoffActions().querySelectorAll("button").find(button => button.textContent === "重新准备").click();
  await ctx.waitFor(() => assert.equal(confirm().disabled, false));
  confirm().click();
  await ctx.waitFor(() => assert.equal(started.length, 1));
  assert.deepEqual(started[0].handoff.context, { ...prepared[0].context, include, exclude });
  session.root = { ...root, run_id, start_seq: "10", head_seq: "12", state: "failed", handoff_state: "unconfirmed" };
  composer.update();
  edit(input, "newer");
  receipt.resolve({ ...metadata, state: "unconfirmed", effective_binding: metadata.source, reason: "handoff_resume_unverified" });
  await tick();
  const restore = stage.querySelector(".activity").querySelectorAll("button").find(b => !b.hidden && b.disabled);
  assert.ok(restore && !restore.hidden && restore.disabled);
  const menu = stage.querySelector(".model-picker");
  const cancel = () => panel.oncancel({ target: panel, preventDefault() {} });
  for (const [route, exit] of [
    ["add", () => get("settings-dismiss").click()], ["add", cancel], ["add", () => get("settings-close").click()],
    ["manage", () => get("settings-back").click()], ["ordinary", cancel],
    ["nested", () => get("settings-back").click()], ["nested", cancel],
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
    if (route === "manage" || route === "ordinary") assert.equal(get("settings-directory").hidden, false);
    select("DeepSeek");
    get("setup-password").value = "discard";
    exit();
    left();
    if (route === "manage") {
      await tick();
      assert.ok(panel.open && !get("settings-directory").hidden);
      cancel();
    }
    assert.equal(panel.open, false, route);
    assert.equal(get("setup-password").value, "");
    assert.equal(input.value, "newer");
    assert.ok(!restore.hidden && restore.disabled, route);
    assert.equal(prepared.length, 2);
  }
  edit(input, "");
  assert.equal(restore.disabled, false);
  restore.click();
  assert.equal(handoff(), undefined);
  assert.equal(prepared.length, 2);
  assert.equal(started.length, 1);
  assert.ok(!preview.hidden && !preview.disabled);
  preview.click();
  await ctx.waitFor(() => assert.equal(confirm().disabled, false));
  assert.equal(input.value, "original");
  assert.equal(driver.value, target.driver);
  assert.equal(model.value, target.model);
  assert.deepEqual(prepared[2], { ...prepared[0], context: { ...prepared[0].context, fresh: true, include, exclude } });
  assert.ok(confirm().classList.contains("warning"));
  assert.equal(confirm().className, "warning");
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
  assert.equal(handoff(), undefined);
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
  const before = catalogViews.length;
  get("settings-save").click();
  await tick();
  assert.equal(catalogViews.length, before);
  revision = "saved";
  writes.resolve({ saved_revision: revision, restart_required: false });
  await tick();
  assert.equal(panel.open, false);
  assert.deepEqual(catalogViews.slice(before).toSorted(), ["running", "saved"]);
  assert.match(stage.querySelector(".feedback").textContent, /准入条件无法核实/);
  assert.equal(model.value, target.model);
  assert.equal(input.value, "original");
  assert.equal(started.length, 1);
});

for (const reference of ["apiKey", "header:X-Auth"]) {
  test("failed HTTP autosave retains the draft and Keep omits the literal " + reference + " on retry", async () => {
    const { owner, panel, get } = settingsWindow();
    const { createSettings, createSettingsSaves } = await settingsSource(owner);
    owner.capabilities = ["core", "profiles"];
    const provider = { id: "a", protocol: "openai-chat", options: { baseURL: "https://example.invalid", url_redacted: false,
      apiKey: { source: "literal" }, headers: { "X-Auth": { source: "literal" } } } };
    const writes = [];
    const invoke = window.__TAURI_INTERNALS__.invoke;
    window.__TAURI_INTERNALS__.invoke = async (method, args) => {
      if (method === "config_get") {
        const view = await invoke(method, args);
        if (writes.length === 2) view.saved_revision = "next";
        if (args.params.provider_id) view.provider = structuredClone(provider);
        return view;
      }
      if (method !== "config_apply") return invoke(method, args);
      const data = args.__TAURI_TO_IPC_KEY__();
      if (data.prepare) return String(writes.length + 1).repeat(32);
      writes.push(JSON.parse(data.params));
      if (writes.length === 1) throw { code: "config_invalid", request_id: data.ticket };
      provider.display_name = writes.at(-1).ops[0].fields.display_name;
      return { saved_revision: "next", restart_required: false };
    };
    const saves = createSettingsSaves();
    const ui = createSettings({ add: {}, manage: {}, state: {} }, () => {}, () => {}, () => {}, () => "workspace", saves);
    ui.update({ status: "connected", negotiated: owner });
    await tick();
    panel.open = true;
    ui.open(false);
    await tick();
    const host = get("settings-editor");
    const fields = host.querySelector(".provider-fields");
    assert.ok(fields, get("settings-status").textContent);
    const name = fields.querySelector(".provider-basics").querySelector("input");
    const action = fields.querySelectorAll(".provider-reference").find(n => n.dataset.reference === reference).querySelector("select");
    function edit(field, value) {
      field.value = value;
      field.oninput?.();
      const event = new InputEvent("input");
      Object.defineProperty(event, "target", { value: field });
      fields.oninput(event);
      host.dispatchEvent(event);
    }
    edit(name, "Retained");
    edit(action, "clear");
    await tick();
    const confirm = panel.querySelector(".provider-draft");
    assert.ok(confirm?.open);
    assert.equal(writes.length, 0);
    confirm.querySelector(".danger").click();
    await tick();
    const patch = fields => ({ expected_revision: "rev", ops: [{ op: "put_provider", provider_id: "a", fields }] });
    const options = reference === "apiKey" ? { apiKey: "" } : { headers: { "X-Auth": "" } };
    assert.deepEqual(writes, [patch({ display_name: "Retained", options })]);
    assert.equal(get("settings-save-status").dataset.state, "error");
    assert.ok(host.children.includes(fields) && !fields.disabled);
    assert.equal(name.value, "Retained");
    assert.equal(action.value, "clear");
    edit(action, "keep");
    await tick();
    assert.equal(writes.length, 2);
    assert.equal(get("settings-save").hidden, true);
    assert.ok(!panel.querySelector(".provider-draft"));
    assert.deepEqual(writes.slice(1), [patch({ display_name: "Retained" })]);
    assert.equal(get("settings-saved-revision").textContent, "next");
    assert.equal(get("settings-save-status").dataset.state, "saved");
  });
}

const presetKey = "starscode.turn-presets.v1";
const presetModel = { driver: "native", model: "b/vendor/m" };
const presetChild = { driver: "native", model: "a/vendor/child" };
const preset = { id: "first", name: "Apply these", main: presetModel, child: presetChild, effort: "high" };
const project = { project_id: "one", project_root: "C:/one/demo" };
const presetStore = (items = [preset], defaults = {}) => new Map([[presetKey, JSON.stringify({ items, defaults })]]);

async function presetWindow(storage = new Map(), { language = "zh", mode = "persistent", before, workspace = project.project_root } = {}) {
  const env = settingsWindow("editable", storage);
  window.__STARSCODE_SYSTEM_LANGUAGE__ = language;
  window.setTimeout = (...args) => setTimeout(...args).unref();
  env.owner.capabilities = ["core", "profiles", "media"];
  env.owner.mode = mode;
  const { createComposer, checkPreset } = await catalogSource(env.owner, "composer", 'export { checkPreset } from "./turn-preset-check";');
  const session = {
    workspace, workspaceProject: project, indexedKey: () => undefined, selectedTree: "", generation: 1, caughtUp: true, isArchived: () => false,
    isRemoved: () => false, allows: () => false, connection: { status: "connected", negotiated: env.owner },
  };
  const allowed = { state: "allowed", reason: "supported" };
  const rows = [item, presetModel, presetChild, { driver: "codex", model: "official/vendor/m" }].map(row => ({
    model: row.model, provider_id: row.model.split("/")[0], driver: row.driver, efforts: ["low", "high"], manual: false,
    capabilities: { root: allowed, handoff: allowed, resume: allowed, child: allowed, plan: allowed, explore: allowed },
  }));
  const ref = { scope: "global", profile_id: "shared", revision: "e".repeat(64) };
  const profile = { kind: "star", profile_id: ref.profile_id, display_name: "Private name", role: "general",
    input_modalities: ["text"], output_modalities: ["text"], initial_prompt: "private star prompt", permission_ceiling: [],
    mode: "agent", binding: { slot: "default" }, worktree: "inherit", state: "active" };
  const selection = { model: item.model, driver: "native", provider: "a", role: "general", effective_permission: 0,
    requested_mode: "agent", effective_mode: "agent", permission_rules: { restricted: false }, backend_ref: "verified" };
  const view = { tree_id: "1".repeat(32), run_id: "2".repeat(32), state: "completed", head_seq: "2",
    start_seq: "1", selection, effort_locked: false };
  const data = { rows, ref, profile, view, selection, roles: ["reviewer"], sends: [], accesses: [] };
  const getItem = localStorage.getItem, setItem = localStorage.setItem;
  localStorage.getItem = key => { if (key === presetKey) data.accesses.push("read"); return getItem(key); };
  localStorage.setItem = (key, value) => { if (key === presetKey) data.accesses.push("write"); setItem(key, value); };
  before?.(data, session);
  window.__TAURI_INTERNALS__.invoke = async (method, args) => {
    env.calls.push(method);
    if (method === "config_catalog") {
      return { view: "running", basis: "running", main: item.model, items: structuredClone(data.rows) };
    }
    if (method === "config_get") {
      await data.delay;
      const revision = createHash("sha256").update(JSON.stringify(data.rows)).digest("hex");
      return { state: "editable", main: item.model, roles: data.roles, saved_revision: revision, runtime_revision: revision };
    }
    if (method === "profiles_list") return { profiles: [{ ...ref, kind: "star", state: "active", display_name: profile.display_name }] };
    if (method === "profile_get") return { scope: ref.scope, profile, revision: ref.revision };
    if (method === "profile_preflight") return { ref: { ...ref }, basis: "running", state: "allowed", reason: "supported",
      permission_ceiling: 0, selection, ...data.preflight };
    if (method === "start_turn") {
      const call = args.__TAURI_TO_IPC_KEY__();
      if (call.prepare) return "a".repeat(32);
      data.sends.push(JSON.parse(call.params));
      throw { code: data.refusal ?? "invalid_selection", request_id: call.ticket };
    }
    throw new Error(method);
  };
  const ui = createComposer(session, new Element("button"), new Element("button"));
  ui.update();
  await tick();
  const stage = env.get("compose-stage"), settings = stage.querySelector("#turn-settings");
  const presets = settings.querySelector(".turn-presets"), list = presets.querySelector("select");
  const field = settings.querySelector(".manual-binding");
  const main = field.querySelectorAll("input").find(node => node.placeholder === "provider/model");
  const prompt = settings.querySelector("#turn-prompt").querySelector("textarea");
  const child = settings.querySelector("#turn-subtasks").querySelector("input");
  const input = stage.querySelector("#draft");
  const button = label => settings.querySelectorAll("button").find(b => b.textContent === label);
  const edit = (field, value) => { field.value = value; field.oninput(); };
  const select = id => { list.value = id; list.onchange(); };
  const choose = async () => { button("切换到此组合").click(); await tick(); };
  async function save(action, value, replace = false) {
    button(action).click();
    presets.querySelector("input").value = value;
    if (replace) presets.querySelector(".preset-form").querySelector("select").value = "draft";
    button("保存组合").click();
    await tick();
  }
  async function visit(workspace, project, root) {
    Object.assign(session, { workspace, workspaceProject: project, root, selectedTree: root?.tree_id ?? "" });
    session.generation++;
    ui.update();
    await tick();
  }
  return { ...env, ui, stage, settings, session, presets, list, main, prompt, child, input, data, field, button, edit, select, choose, save, visit,
    checkPreset, stored: () => JSON.parse(storage.get(presetKey)), clear: () => button("清除本轮选择").click(),
    status: () => presets.querySelector(".preset-status").textContent };
}

test("turn presets save only selected fields, copy and edit by independent IDs, and leave the original draft intact", async () => {
  const { edit, field, input, child, prompt, main, save, stored, clear, select, choose, list, stage, button, data, ui, calls } = await presetWindow();
  edit(field.querySelector("select"), "native");
  edit(main, presetModel.model);
  edit(child, presetChild.model);
  edit(input, "private body");
  edit(prompt, "temporary system prompt");
  input.onpaste({ preventDefault() {}, clipboardData: { items: [{ kind: "file", getAsFile: () =>
    new File(["0000ftyp1234"], "private-attachment.mp4", { type: "video/mp4" }) }] } });
  await tick();
  const file = stage.querySelector(".image-file");
  assert.ok(file);
  await save("用本轮选择新建", "Original");
  const id = list.value;
  assert.ok(id);
  assert.deepEqual(stored().items, [{ id, name: "Original", main: presetModel, child: presetChild }]);
  await save("复制", "Second");
  const copy = list.value;
  assert.notEqual(copy, id);
  edit(main, item.model);
  edit(field.querySelector("select"), "native");
  edit(child, "");
  await save("编辑", "Edited copy", true);
  assert.deepEqual(stored().items, [{ id, name: "Original", main: presetModel, child: presetChild },
    { id: copy, name: "Edited copy", main: { driver: "native", model: item.model } }]);
  select(id);
  button("设为项目默认").click();
  assert.equal(main.value, item.model);
  assert.deepEqual(stored().defaults, { "id:one": id });
  await choose();
  assert.equal(main.value, presetModel.model);
  assert.equal(child.value, presetChild.model);
  button("删除").click();
  button("确认删除").click();
  assert.equal(main.value, presetModel.model);
  assert.deepEqual(stored().defaults, {});
  assert.deepEqual(stored().items.map(p => p.id), [copy]);
  clear();
  assert.equal(main.value, "");
  assert.equal(child.value, "");
  assert.equal(input.value, "private body");
  assert.equal(prompt.value, "temporary system prompt");
  assert.equal(stage.querySelector(".image-file"), file);
  assert.equal(ui.updateCheckpoint().blockers.length, 2);
  assert.deepEqual(data.sends, []);
  assert.ok(calls.every(method => ["config_catalog", "config_get"].includes(method)));
});

test("turn presets fill only fresh Agent drafts, share project defaults with worktrees and clear without reapplying", async () => {
  const storage = presetStore([preset], { "id:one": preset.id });
  const { ui, main, child, visit, stage, clear, button, stored } = await presetWindow(storage);
  assert.equal(main.value, presetModel.model);
  assert.equal(child.value, presetChild.model);
  assert.equal(stage.querySelector(".model-level").textContent, "high");
  assert.equal(ui.updateIdle(), false);
  const other = { project_root: "C:/two/demo", project_id: "two" };
  await visit(other.project_root, other);
  assert.equal(main.value, "");
  const hidden = ui.updateCheckpoint().blockers;
  assert.equal(hidden.length, 1);
  assert.deepEqual(hidden[0].target, { kind: "conversation", workspace: "c:\\one\\demo", tree: "" });
  await visit("C:/work/checkout", { ...project, worktree_id: "checkout" });
  assert.equal(main.value, presetModel.model);
  clear();
  ui.update();
  await tick();
  assert.equal(main.value, "");
  await visit(project.project_root, project);
  assert.equal(main.value, presetModel.model);
  clear();
  await visit("C:/work/checkout", { ...project, worktree_id: "checkout" });
  assert.equal(main.value, "");
  assert.equal(ui.updateIdle(), true);
  assert.deepEqual(ui.updateCheckpoint().blockers, []);
  button("清除项目默认").click();
  assert.deepEqual(stored().defaults, {});
  button("设为项目默认").click();
  ui.update();
  assert.equal(main.value, "");
});

test("turn presets never replace restored text, later edits or a stale A to B to A draft", async () => {
  const storage = presetStore([preset], { "id:one": preset.id });
  const id = JSON.stringify(["c:\\one\\demo", "__new__"]);
  storage.set("starscode.composer.drafts.v1", JSON.stringify({ [id]: { text: "restored", updatedAt: Date.now() } }));
  const { input, main, child, field, edit, data, visit, button } = await presetWindow(storage);
  assert.equal(input.value, "restored");
  assert.equal(main.value, "");
  edit(input, "");
  assert.equal(main.value, "");
  const hold = Promise.withResolvers();
  data.delay = hold.promise;
  button("切换到此组合").click();
  await visit("C:/other", { project_id: "other" });
  await visit(project.project_root, project);
  hold.resolve();
  await tick();
  assert.equal(main.value, "");
  const slow = Promise.withResolvers();
  data.delay = slow.promise;
  await visit("C:/work/new", { ...project, worktree_id: "new" });
  edit(field.querySelector("select"), "native");
  edit(main, item.model);
  slow.resolve();
  await tick();
  assert.equal(main.value, item.model);
  assert.equal(child.value, "");
  assert.deepEqual(data.sends, []);
});

test("turn presets reject missing, disabled, changed or locked choices as a unit and keep the sender’s selection", async () => {
  const role = { ...preset, role: "reviewer" };
  const { session, main, child, field, prompt, input, stage, data, edit, choose, visit, status, owner, calls } = await presetWindow(presetStore([role]));
  const [original, model, assistant] = data.rows;
  await visit(session.workspace, project, data.view);
  edit(field.querySelector("select"), "native");
  edit(main, item.model);
  edit(child, original.model);
  edit(prompt, "keep the prompt");
  edit(input, "keep the message");
  const check = async pattern => {
    await choose();
    assert.match(status(), pattern);
    assert.equal(main.value, item.model);
    assert.equal(child.value, original.model);
    assert.ok(stage.querySelector(".model-level").hidden);
    assert.match(stage.querySelector(".model-trigger").title, /继承$/);
    assert.equal(prompt.value, "keep the prompt");
    assert.equal(input.value, "keep the message");
    assert.deepEqual(data.sends, []);
  };
  model.efforts = ["low"];
  await check(/强度.*high/);
  model.efforts.push("high");
  data.view.effort_locked = true;
  await check(/强度.*锁定/);
  data.view.effort_locked = false;
  assistant.capabilities.child = { state: "blocked", reason: "instance_disabled" };
  await check(/临时子任务模型.*a\/vendor\/child/);
  assistant.capabilities.child = original.capabilities.child;
  model.driver = "codex";
  await check(/主模型.*b\/vendor\/m/);
  model.driver = "native";
  model.enabled = false;
  await check(/主模型.*b\/vendor\/m/);
  model.enabled = true;
  model.capabilities.resume = { state: "blocked", reason: "permission_unsupported" };
  await check(/主模型.*权限/);
  model.capabilities.resume = original.capabilities.resume;
  data.roles = [];
  await check(/职责.*reviewer/);
  data.roles = ["reviewer"];
  owner.capabilities = ["core"];
  await check(/目录或轮次权限/);
  owner.capabilities = ["core", "profiles"];
  await choose();
  assert.equal(main.value, model.model);
  assert.equal(child.value, assistant.model);
  assert.equal(stage.querySelector(".model-level").textContent, "high");
  assert.match(stage.querySelector(".turn-recipient").textContent, /Native 换模并发送/);
  assistant.enabled = false;
  stage.querySelector(".send").click();
  await tick();
  assert.equal(calls.includes("start_turn"), false);
  assert.match(stage.querySelector(".feedback").textContent, /临时子任务模型/);
  assert.equal(input.value, "keep the message");
});

test("turn presets preserve automatic stars by exact reference and rerun preflight before sending", async () => {
  const { ui, data, stored, stage, main, input, edit, choose, clear, save, status, calls } = await presetWindow();
  stage.querySelector(".profile-trigger").click();
  await tick();
  const picker = stage.querySelector(".profile-picker");
  picker.querySelector("ul").querySelector("button").click();
  await tick();
  assert.equal(picker.querySelector(".primary").disabled, false);
  picker.querySelector(".primary").click();
  assert.match(stage.querySelector(".turn-recipient").textContent, /自动选模/);
  await save("用本轮选择新建", "Star");
  const saved = stored().items[0];
  assert.deepEqual(saved, { id: saved.id, name: "Star", star: { ref: data.ref } });
  clear();
  edit(input, "new message");
  edit(main, presetModel.model);
  await tick();
  const revision = data.ref.revision;
  data.ref.revision = "b".repeat(64);
  await choose();
  assert.match(status(), /恒星.*shared.*版本已变化/);
  assert.equal(main.value, presetModel.model);
  data.ref.revision = revision;
  data.preflight = { state: "blocked", reason: "permission_escalation" };
  await choose();
  assert.match(status(), /恒星.*permission_escalation/);
  assert.equal(main.value, presetModel.model);
  data.preflight = undefined;
  await choose();
  assert.equal(main.value, "");
  assert.equal(input.value, "new message");
  assert.match(stage.querySelector(".turn-recipient").textContent, /自动选模/);
  assert.deepEqual(data.sends, []);
  const before = calls.filter(k => k === "profile_preflight").length;
  stage.querySelector(".send").click();
  await tick();
  assert.equal(calls.filter(k => k === "profile_preflight").length, before + 1);
  assert.deepEqual(data.sends, [{ workspace: project.project_root, profile_ref: data.ref, input: "new message", prompt_language: "zh" }]);
  assert.ok(ui.updateCheckpoint().blockers.length);
});

test("turn presets enforce workspace star scope, project identity, and frozen conversation constraints", async () => {
  const star = { profile_id: "shared", revision: "e".repeat(64), scope: "workspace" };
  const local = { ...preset, star: { ref: star, origin: "workspace:c:\\one\\demo" } };
  const projectStar = { ...preset, id: "shared", name: "Project star",
    star: { ref: { ...star, scope: "project" }, origin: "id:one" } };
  const { stage, main, child, choose, visit, status, data, select, checkPreset, session, owner } =
    await presetWindow(presetStore([local, projectStar]));
  data.ref.scope = "workspace";
  await visit("C:/worktree", { ...project, worktree_id: "worktree" });
  await choose();
  assert.match(status(), /其他项目或工作区/);
  assert.equal(main.value, "");
  assert.equal(child.value, "");
  data.ref.scope = "project";
  select("shared");
  await choose();
  assert.equal(main.value, presetModel.model);
  assert.match(stage.querySelector(".model-trigger").title, /b\/vendor\/m/);
  await visit("C:/two/demo", { project_id: "two" });
  select("shared");
  await choose();
  assert.match(status(), /其他项目或工作区/);
  await visit(project.project_root, project, data.view);
  await choose();
  assert.match(status(), /已有会话不能更换恒星/);
  const problem = await checkPreset(session, { ...preset, role: "reviewer" }, { edits: {} }, owner, true, () => true);
  assert.match(problem, /保留会话的恒星职责/);
  assert.equal(main.value, "");
  assert.equal(child.value, "");
  assert.deepEqual(data.sends, []);
});

test("turn presets keep the handoff role, freeze on unknown delivery and never prepare or send on selection", async () => {
  const official = { driver: "codex", model: "official/vendor/m" };
  const first = { id: "same", name: "Same role", main: official };
  const other = { ...first, id: "other", name: "Changed role", role: "reviewer" };
  const { session, stage, data, main, choose, visit, select, status, calls, input, edit, clear, button, ui } =
    await presetWindow(presetStore([first, other]));
  await visit(session.workspace, project, data.view);
  edit(input, "handoff message");
  select("other");
  await choose();
  assert.match(status(), /交接须保留当前职责/);
  assert.equal(main.value, "");
  select("same");
  await choose();
  assert.equal(main.value, official.model);
  assert.match(stage.querySelector(".turn-recipient").textContent, /交接文字并发送.*codex.*official\/vendor\/m/);
  assert.ok(!calls.includes("prepare_handoff") && !calls.includes("start_turn"));
  session.root.handoff_state = "unconfirmed";
  ui.update();
  await tick();
  clear();
  select("other");
  await choose();
  assert.equal(main.value, official.model);
  assert.ok(button("清除本轮选择").disabled && !ui.canChooseModel());
  assert.ok(ui.updateCheckpoint().blockers.some(row => /交接回执/.test(row.reason)));
  assert.ok(!calls.includes("prepare_handoff") && !calls.includes("start_turn"));
  assert.equal(input.value, "handoff message");
});

test("turn presets keep a failed project default visible until explicit reselection or clearing", async () => {
  const { input, edit, child, main, stage, clear, ui, data } =
    await presetWindow(presetStore([{ ...preset, effort: "obsolete" }], { "id:one": preset.id }));
  assert.equal(main.value, "");
  assert.equal(child.value, "");
  edit(input, "do not silently reroute");
  assert.match(stage.querySelector("#turn-hint").textContent, /强度.*obsolete/);
  assert.equal(stage.querySelector(".send").disabled, true);
  clear();
  assert.equal(input.value, "do not silently reroute");
  assert.equal(stage.querySelector(".send").disabled, false);
  ui.update();
  assert.equal(main.value, "");
  assert.deepEqual(data.sends, []);
});

test("turn presets skip ephemeral storage and give bilingual feedback on damage, secret syntax and failed writes", async () => {
  const storage = presetStore([preset], { "id:one": preset.id });
  const temp = await presetWindow(storage, { mode: "ephemeral" });
  assert.equal(temp.presets.hidden, true);
  assert.deepEqual(temp.data.accesses, []);
  assert.equal(temp.main.value, "");
  const bad = presetStore([{ ...preset, permission_tier: "full", system_prompt: "no" }], { "id:one": preset.id });
  const damaged = await presetWindow(bad, { language: "en" });
  assert.equal(damaged.main.value, "");
  assert.equal(damaged.child.value, "");
  assert.match(damaged.presets.querySelector(".feedback").textContent, /Couldn’t read presets/);
  assert.equal(damaged.list.length, 0);
  const env = await presetWindow();
  await env.save("用本轮选择新建", "token=private-value");
  assert.match(env.status(), /密钥或凭据/);
  assert.equal(env.storage.has(presetKey), false);
  env.button("取消").click();
  localStorage.setItem = () => {};
  env.edit(env.main, presetModel.model);
  await tick();
  await env.save("用本轮选择新建", "Window only");
  assert.match(env.presets.querySelector(".feedback").textContent, /仅在本窗口/);
  assert.equal(env.storage.has(presetKey), false);
  env.clear();
  await env.choose();
  assert.equal(env.main.value, presetModel.model);
});


test("turn presets keep the exact reported level, without saving evidence or launching discovery, and reject a withdrawn level", async () => {
  const choice = { id: "program", name: "Program", main: { driver: "codex", model: "work/vendor/m" }, effort: "Future.v2-A_b" };
  const storage = presetStore([choice]);
  const { owner, get, report, config, queries, calls, started } = officialWindow("codex", storage);
  window.__STARSCODE_SYSTEM_LANGUAGE__ = "en";
  const { createComposer, refreshInspection } = await catalogSource(owner, "composer");
  await refreshInspection({ ack: owner, id: "work", revision: config.saved_revision }, "models");
  const session = { workspace: "workspace", selectedTree: "", generation: 1, caughtUp: true, isRemoved: () => false, allows: () => false,
    connection: { status: "connected", negotiated: owner } };
  const ui = createComposer(session, new Element("button"), new Element("button"));
  ui.update();
  await tick();
  const stage = get("compose-stage"), settings = stage.querySelector("#turn-settings");
  const menu = settings.querySelector(".turn-presets");
  const button = text => settings.querySelectorAll("button").find(node => node.textContent === text);
  assert.equal(queries.length, 1);
  button("Apply preset").click();
  await tick();
  assert.equal(stage.querySelector(".model-level").textContent, choice.effort);
  assert.equal(queries.length, 1);
  button("New from this turn").click();
  menu.querySelector("input").value = "Exact";
  button("Save preset").click();
  await tick();
  const copy = JSON.parse(storage.get(presetKey)).items[1];
  assert.deepEqual(copy, { ...choice, id: copy.id, name: "Exact" });
  button("Clear this turn’s choices").click();
  report.models = [];
  report.state = "empty";
  await refreshInspection({ ack: owner, id: "work", revision: config.saved_revision }, "models");
  button("Apply preset").click();
  await tick();
  assert.match(menu.querySelector(".preset-status").textContent, /Effort.*Future\.v2-A_b.*unavailable/);
  assert.notEqual(stage.querySelector(".model-level").textContent, choice.effort);
  assert.equal(queries.length, 2);
  assert.ok(!calls.includes("config_apply"));
  assert.deepEqual(started, []);
});

test("turn presets send only after explicit submission, keep Full or read-only as appropriate and freeze uncertain requests", async () => {
  for (const role of ["explore", undefined]) {
    const { stage, button, input, prompt, child, main, edit, choose, clear, data, ui } =
      await presetWindow(presetStore([{ ...preset, role }]));
    edit(input, "original input");
    edit(prompt, "original prompt");
    await choose();
    assert.deepEqual(data.sends, []);
    assert.equal(stage.querySelector("#turn-settings").querySelectorAll("button").some(b => /权限/.test(b.textContent)), false);
    data.refusal = "run_unresolved";
    const send = stage.querySelector(".send");
    send.click();
    await tick();
    assert.deepEqual(data.sends, [{ workspace: project.project_root, input: "original input", system_prompt: "original prompt",
      ...presetModel, provider: "b", effort: "high", subagent_model: presetChild.model, prompt_language: "zh",
      ...(role ? { role, mode: "plan", permission_tier: "plan" } : { mode: "agent", permission_tier: "full" }) }]);
    clear();
    await choose();
    send.click();
    await tick();
    assert.ok(send.disabled && button("清除本轮选择").disabled);
    assert.equal(main.value, presetModel.model);
    assert.equal(child.value, presetChild.model);
    assert.equal(data.sends.length, 1);
    assert.ok(ui.updateCheckpoint().blockers.some(row => /结果未知/.test(row.reason)));
  }
});

test("turn presets retire late saves and pending defaults and reject duplicate names without changing existing data", async () => {
  const { ui, data, presets, edit, save, main, button, status, stored, visit } = await presetWindow(presetStore());
  edit(main, presetModel.model);
  await tick();
  await save("用本轮选择新建", preset.name.toUpperCase());
  assert.match(status(), /同名/);
  const delayed = Promise.withResolvers();
  data.delay = delayed.promise;
  await save("用本轮选择新建", "Late");
  edit(presets.querySelector("input"), "Renamed");
  delayed.resolve();
  await tick();
  assert.deepEqual(stored().items, [preset]);
  button("取消").click();
  button("设为项目默认").click();
  const hold = Promise.withResolvers();
  data.delay = hold.promise;
  await visit("C:/worktree", { ...project, worktree_id: "worktree" });
  assert.ok(ui.updateCheckpoint().blockers.some(row => /核对常用组合/.test(row.reason)));
  button("清除项目默认").click();
  hold.resolve();
  await tick();
  assert.equal(main.value, "");
  assert.deepEqual(stored().defaults, {});
});


test("turn presets apply inherited choices to the original binding and preserve an explicit takeover review", async () => {
  const inherited = { id: "inherit", name: "Keep binding" };
  const { visit, session, checkPreset, owner, main, stage, input, child, edit, choose, data, calls } =
    await presetWindow(presetStore([inherited]));
  const view = { ...data.view, selection: { ...data.selection, ...presetModel, provider: "b", role: "explore" } };
  await visit(session.workspace, project, view);
  edit(input, "keep this");
  edit(main, item.model);
  edit(child, item.model);
  await tick();
  await choose();
  assert.equal(main.value, "");
  assert.equal(child.value, "");
  assert.match(stage.querySelector(".model-trigger").title, /原绑定续聊.*b\/vendor\/m/);
  assert.ok(!calls.includes("prepare_handoff") && !calls.includes("start_turn"));
  const target = { ...inherited, main: { driver: "native", model: item.model } };
  const checked = await checkPreset(session, target, { edits: {}, takeover: true }, owner, false, current);
  assert.equal(checked.next.takeover, true);
  assert.match(await checkPreset(session, { ...target, role: "general" }, { edits: {}, takeover: true }, owner, false, current),
    /交接须保留当前职责/);
  stage.querySelector(".send").click();
  await tick();
  assert.deepEqual(data.sends, [{ workspace: project.project_root, input: "keep this", session_id: view.tree_id, prompt_language: "zh" }]);
});

test("turn presets bind unindexed project defaults to the main directory and indexed workspace stars to their own key", async () => {
  const storage = presetStore([preset], { "path:c:\\one\\demo": preset.id });
  const { session, main, visit, data, clear, save, choose, stored, status, stage, input, edit, button } =
    await presetWindow(storage, { before(_, session) { session.workspaceProject = undefined; } });
  assert.equal(main.value, presetModel.model);
  await visit("C:/two/demo", undefined);
  assert.equal(main.value, "");
  await visit("C:/new-tree", { ...project, worktree_id: "tree" });
  assert.equal(main.value, presetModel.model);
  clear();
  session.indexedKey = () => "workspace-A";
  data.ref.scope = "workspace";
  stage.querySelector(".profile-trigger").click();
  await tick();
  const picker = stage.querySelector(".profile-picker");
  picker.querySelector("ul").querySelector("button").click();
  await tick();
  picker.querySelector(".primary").click();
  await save("用本轮选择新建", "Local");
  assert.deepEqual(stored().items[1].star, { ref: data.ref, origin: "workspace:workspace-A" });
  clear();
  await choose();
  assert.match(stage.querySelector(".turn-recipient").textContent, /自动选模/);
  session.indexedKey = () => "workspace-B";
  edit(input, "workspace changed");
  assert.match(stage.querySelector("#turn-hint").textContent, /其他项目或工作区/);
  assert.equal(stage.querySelector(".send").disabled, true);
  await save("用本轮选择新建", "Moved");
  assert.match(status(), /其他项目或工作区/);
  assert.equal(stored().items.length, 2);
  button("取消").click();
  clear();
  await choose();
  assert.match(status(), /其他项目或工作区/);
  assert.equal(main.value, "");
});
