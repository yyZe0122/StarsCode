import assert from "node:assert/strict";
import { test } from "node:test";
import { menuItems, source, starsDOM, StarsElement } from "./test-bundle.mjs";

const storageKey = "starscode.workbench.v1";
const extras = [
  "export { sessionRow };",
  'export { createWorkbenchPreferences } from "./preference-page";',
  'export { shortcutKey } from "./workbench-preferences";',
  'export { createCommandPalette } from "./command-palette";',
  'export { createWorkflowSessionList } from "./workflow-session-list";',
].join("\n");
const node = (tag, className = "") => Object.assign(new StarsElement(tag), { className });
const button = (box, label) => box.querySelectorAll("button").find(item => item.getAttribute("aria-label") === label);
const change = (field, value) => { field.value = value; field.onchange(); };
const check = (field, checked) => { field.checked = checked; field.onchange(); };

async function setup({ mode = "persistent", language = "en", data = new Map(), throughSettings = false } = {}) {
  const { get } = starsDOM();
  const reads = [], writes = [], calls = [];
  const wide = { matches: true };
  const storage = { getItem(key) { reads.push(key); return key === "starscode.language" ? language : data.get(key) ?? null; },
    setItem(key, value) {
      writes.push(key);
      if (storage.blocked) throw Error("storage blocked");
      if (!storage.dropped) data.set(key, value);
    } };
  globalThis.localStorage = storage;
  globalThis.window = Object.assign(new EventTarget(), { setTimeout() {}, getSelection() {} });
  globalThis.matchMedia = name => { assert.equal(name, "(min-width: 68rem)"); return wide; };
  document.documentElement = node("html");
  const main = node("main");
  main.dataset.panel = "agent";
  const nav = get("navigation"), page = get("preferences-page"), settings = get("settings-home");
  const editor = node("div", "editor"), actions = node("div", "actions"), draft = node("textarea");
  draft.id = "draft";
  draft.value = "unfinished message";
  const attach = node("button", "image-pick"), steer = node("button", "steer-toggle");
  const options = node("button", "task-options-trigger"), models = node("div", "model-choice");
  options.id = "task-options";
  for (const [control, name] of [[attach, "Attach"], [steer, "Guidance"], [options, "Options"]]) {
    control.setAttribute("aria-label", name);
    control.onclick = () => calls.push(name);
  }
  const send = node("div", "send-group");
  send.append(node("button", "send"), node("button", "stop"));
  models.append(node("button", "model-trigger staged"), options);
  actions.append(attach, models, steer, send);
  editor.append(draft, actions);
  main.append(editor, get("activity-panel"), get("command-trigger"), get("subtask-summary"), get("guidance-trigger"));
  settings.append(get("settings-workbench"));
  document.body.append(nav, main, settings, page);
  page.hidden = true;
  document.querySelectorAll = selector => selector.startsWith("#settings-home button")
    ? settings.children : document.body.querySelectorAll(selector);
  const ui = await source("navigation", extras, { output: "export function loadedTurns() { return []; }" });
  const connected = mode => ({ status: "connected", negotiated: { mode, capabilities: ["core"], major: 2, minor: 0 } });
  const session = { connection: connected(mode), workspace: "C:/private/Example", generation: 3, selectedTree: "",
    directoryKey: value => value, loadedSessions: [], supports: () => false, projectFor: () => ({}),
    isWorkflow: () => false, canManage: () => false };
  let dock = { open: true, width: null };
  const panels = { dock: () => ({ ...dock }), setDock(value) { dock = value; calls.push(value); },
    setNavigation(open) { nav.hidden = !open; } };
  const composer = { enabled: true, canChooseModel: () => composer.enabled, chooseModel: () => calls.push("model"),
    modelLinks: { add: {}, manage: {}, navigate: run => run }, attachDefaults: () => () => {}, update() {} };
  let center;
  if (throughSettings) {
    const { createControlCenter } = await source("control-center", "", {
      about: "export const createAbout = () => () => {};",
      appearance: "export const createAppearance = () => () => {};",
      diagnostics: "export const createDiagnostics = () => ({ trigger: {}, connectionChanged() {} });",
      "mcp-settings": "export const createMCPSettings = () => ({ writing: () => false });",
      "session-actions": "export const createSessionActions = () => ({ archived: { entry: document.createElement('button'), page: document.createElement('section') } });",
      settings: "export const createSettings = () => ({ update() {}, closed() {}, writing: () => false });",
    });
    get("settings-workbench").textContent = "Workbench";
    settings.append(get("settings-permissions"));
    nav.append(get("open-settings"));
    get("retry").hidden = true;
    get("settings-content").append(page);
    const panel = get("settings-panel");
    panel.append(get("settings-title"), get("settings-close"), settings, get("settings-content"));
    document.body.append(panel);
    center = createControlCenter(session, composer, assert.fail, assert.fail, panels);
    center();
  }
  const prefs = center?.preferences ?? ui.createWorkbenchPreferences(session, panels);
  const sync = mode => { session.connection = connected(mode); prefs.sync(); };
  const show = () => { page.hidden = false; prefs.show(); };
  const desk = { workflow: false, show: id => calls.push(id), agent: () => calls.push("agent") };
  const updatePalette = ui.createCommandPalette(session, desk, center ?? { preferences: prefs, canNavigate: () => true, toWorkbench: run => run() },
    composer, {}, {}, { focusDraft: () => draft.focus(), newConversation: () => calls.push("new") });
  const dispatch = (key, options = {}) => {
    const event = Object.assign(new Event("keydown", { cancelable: true }), { key, ...options });
    window.dispatchEvent(event);
    return event.defaultPrevented;
  };
  const hotkey = (key, options) => dispatch(key, { ctrlKey: true, shiftKey: true, ...options });
  const overlay = get("command-palette");
  const search = query => {
    if (!overlay.open) dispatch("k", { ctrlKey: true });
    const field = overlay.querySelector("input");
    field.value = query;
    field.oninput(new Event("input"));
    return overlay.querySelectorAll("li");
  };
  const saved = () => JSON.parse(data.get(storageKey));
  get("command-trigger").focus();
  return { ui, session, main, prefs, panels, nav, editor, actions, draft, attach, steer, models, options, send, page,
    data, storage, reads, writes, calls, saved, wide, sync, show, get, dispatch, hotkey, search, overlay, composer, updatePalette };
}

test("Ctrl+K opens the real Workbench category and closing Settings can return to the hidden sidebar's toggle", async () => {
  const { get, search, page, hotkey, nav, calls, saved } = await setup({ throughSettings: true });
  const entry = get("settings-workbench");
  assert.equal(entry.getAttribute("aria-controls"), page.id);
  search("shortcuts")[0].click();
  assert.ok(get("settings-panel").open);
  assert.equal(entry.getAttribute("aria-current"), "page");
  assert.equal(page.hidden, false);
  change(page.querySelectorAll("select")[2], "M");
  assert.equal(saved().keys.model, "M");
  assert.equal(hotkey("m"), false);
  assert.deepEqual(calls, []);
  button(page, "Apply · Focus").click();
  assert.ok(nav.hidden);
  document.body.focus();
  get("settings-close").click();
  assert.equal(get("settings-panel").open, false);
  assert.equal(document.activeElement, get("expand"));
});

test("13 actions accept 15 number-row and mnemonic choices, explain conflicts, clear and reset", async () => {
  const { prefs, show, page, saved, ui, writes } = await setup();
  prefs.sync();
  show();
  const controls = page.querySelectorAll("select");
  assert.equal(controls.length, 13);
  const keys = [..."123456789AEFGHM"];
  assert.deepEqual(controls[0].children.slice(1).map(option => option.value), keys);
  assert.match(page.textContent, /A, E, F, G, H, M/);
  controls.forEach((control, index) => change(control, keys[index]));
  assert.deepEqual(Object.values(saved().keys), keys.slice(0, controls.length));
  const field = controls[1], error = field.parentElement.querySelector(".field-error");
  const record = (key, extra = {}) => field.onkeydown({ ctrlKey: true, shiftKey: true, key, preventDefault() {}, ...extra });
  record("!", { code: "Digit1" });
  assert.match(error.textContent, /Ctrl\+Shift\+1.*New conversation/);
  assert.equal(field.value, "2");
  record("k");
  assert.match(error.textContent, /Reserved/);
  record("m", { isComposing: true });
  record("m", { repeat: true });
  assert.equal(writes.length, controls.length);
  record("m");
  assert.equal(saved().keys.draft, "M");
  for (const key of keys) {
    const code = key <= "9" ? "Digit" + key : "Key" + key;
    assert.equal(ui.shortcutKey({ ctrlKey: true, shiftKey: true, key, code }), key);
  }
  change(field, "");
  assert.equal("draft" in saved().keys, false);
  page.querySelectorAll("button").find(button => button.textContent === "Reset all shortcuts").click();
  assert.deepEqual(saved().keys, {});
  assert.ok(controls.every(control => control.value === ""));
  assert.deepEqual([...new Set(writes)], [storageKey]);
});

test("hotkeys and pinned commands recheck live availability and guard editing, dialogs, IME and held keys", async () => {
  const { prefs, show, page, draft, overlay, composer, search, dispatch, hotkey, calls, get, saved } = await setup();
  prefs.sync();
  show();
  const controls = page.querySelectorAll("select");
  change(controls[2], "M");
  change(controls[8], "1");
  page.hidden = true;
  const original = get("command-trigger");
  assert.equal(hotkey("m"), true);
  assert.deepEqual(calls.splice(0), ["agent", "model"]);
  assert.equal(hotkey("!", { code: "Digit1" }), true);
  assert.deepEqual(calls.splice(0), ["usage"]);
  for (const options of [{ repeat: true }, { keyCode: 229 }, { isComposing: true }, { shiftKey: false },
    { altKey: true }, { metaKey: true }, { ctrlKey: false }]) assert.equal(hotkey("m", options), false);
  for (const key of ["Enter", "Escape", "F4", "F12", ..."KCRPUSOIJVZX"]) assert.equal(hotkey(key), false);
  assert.equal(hotkey("1", { code: "Numpad1" }), false);
  window.dispatchEvent(new Event("compositionstart"));
  assert.equal(hotkey("m"), false);
  window.dispatchEvent(new Event("compositionend"));
  for (const target of [draft, node("input"), node("select")]) {
    target.focus();
    assert.equal(hotkey("m"), false);
  }
  original.focus();
  const dialog = node("dialog"), popup = node("div");
  popup.popover = "auto";
  document.body.append(dialog, popup);
  dialog.showModal();
  assert.equal(hotkey("m"), false);
  dialog.close();
  popup.showPopover();
  assert.equal(hotkey("m"), false);
  popup.hidePopover();
  search("Switch model");
  assert.equal(hotkey("m"), false);
  const pin = overlay.querySelector(".command-pin");
  dispatch("Tab");
  assert.equal(document.activeElement, pin);
  dispatch("Enter");
  assert.ok(overlay.open);
  assert.deepEqual(saved().pins, ["model"]);
  assert.equal(pin.getAttribute("aria-pressed"), "true");
  const first = search("")[0];
  assert.match(first.textContent, /^Switch model.*Ctrl\+Shift\+M/);
  assert.ok(first.querySelector(".pinned"));
  composer.enabled = false;
  first.click();
  assert.equal(overlay.open, false);
  assert.equal(hotkey("m"), false);
  assert.equal(search("Switch model").some(item => item.textContent.startsWith("Switch model")), false);
  composer.enabled = true;
  const item = search("Switch model")[0];
  item.onclick({ detail: 1, target: item.querySelector(".command-pin-hit") });
  assert.deepEqual(saved().pins, []);
  search("Example");
  assert.equal(pin.hidden, true, "a project path cannot be pinned");
  dispatch("k", { ctrlKey: true });
  assert.equal(document.activeElement, original);
  assert.deepEqual(calls, []);
  assert.equal(draft.value, "unfinished message");
});

test("toolbar reorders live actions, keeps the model and send group, and rechecks menu availability", async () => {
  const { prefs, show, page, actions, models, options, attach, steer, send, session, calls, draft, saved } = await setup();
  prefs.sync();
  show();
  const more = actions.querySelector(".composer-more");
  assert.ok(more.hidden);
  button(page, "Move up · Agent options").click();
  assert.deepEqual(actions.children, [models, attach, steer, more, send]);
  assert.equal(document.activeElement.title, "Move down · Agent options");
  const controls = page.querySelectorAll("input").slice(5);
  for (const box of controls) check(box, false);
  assert.equal(more.hidden, false);
  assert.ok([attach, options, steer].every(button => button.classList.contains("in-action-menu")));
  assert.ok(!models.querySelector(".model-trigger").classList.contains("in-action-menu"));
  assert.deepEqual(saved().order, ["options", "attach", "steer"]);
  assert.deepEqual(send.children.map(button => button.className), ["send", "stop"]);
  page.hidden = true;
  const advanced = node("section");
  advanced.popover = "auto";
  actions.parentElement.append(advanced);
  options.popoverTargetElement = advanced;
  const original = options.onclick;
  options.onclick = () => { original(); advanced.showPopover(); };
  const menu = menuItems(more);
  assert.deepEqual(menu.map(item => item.textContent), ["Options", "Attach", "Guidance"]);
  menu[0].click();
  assert.equal(document.activeElement, advanced);
  advanced.hidePopover();
  menuItems(more)[1].click();
  const stale = menuItems(more)[2];
  session.generation++;
  stale.click();
  const blocked = menuItems(more)[1];
  attach.disabled = true;
  blocked.click();
  steer.hidden = true;
  assert.deepEqual(menuItems(more).map(item => item.textContent), ["Options", "Attach"]);
  more.click();
  options.classList.add("info-dot");
  assert.deepEqual(menuItems(more).map(item => item.textContent), ["Attach"]);
  assert.deepEqual(calls, ["Options", "Attach"]);
  assert.equal(draft.value, "unfinished message");
});

test("optional sidebar fields use existing Agent and workflow records and never replace attention states or titles", async () => {
  const { prefs, show, page, saved, session, ui, get } = await setup({ language: "zh" });
  prefs.sync();
  show();
  assert.match(page.textContent, /A、E、F、G、H、M/);
  const controls = page.querySelectorAll("input");
  [false, false, true, true].forEach((enabled, index) => check(controls[index], enabled));
  assert.deepEqual(saved().fields, { time: false, branch: false, agent: true, workflow: true, model: false });
  for (const [name, shown] of Object.entries(saved().fields)) assert.equal(document.body.classList.contains("show-chat-" + name), shown);
  let state = "failed";
  Object.assign(session, { sessionsFor: () => ({}), statusFor: () => ({ state, agent: "codex" }),
    unresolvedTree: () => state === "unresolved", pinnedAt: () => false });
  const row = ui.sessionRow("id", session.workspace, assert.fail, session, () => {});
  const updated_at = "2026-05-01T00:00:00Z";
  row.update({ title: "保留标题", updated_at }, "main", false);
  for (state of ["failed", "waiting", "unresolved"]) {
    row.sync();
    assert.equal(row.item.querySelector(".session-indicator").dataset.state, state);
    assert.equal(row.item.querySelector(".session-indicator").hidden, false);
    assert.equal(row.item.querySelector(".chat-agent").textContent, "Codex");
    assert.match(row.item.querySelector("button").title, /保留标题.*Codex.*main/);
  }
  const list = ui.createWorkflowSessionList(session, assert.fail, assert.fail, assert.fail, assert.fail);
  const flow = { tree_id: "flow", workspace: session.workspace, workspace_key: "w", title: "待审", branch: "topic",
    workflow_name: "评审工作流", updated_at, status: "needs_decision", head_seq: "9" };
  list.render({ active: { pages: 1 }, ended: {}, archived: {} }, new Map([["flow", flow]]), true, () => true);
  const run = get("runs-list").querySelector(".run-link");
  assert.equal(run.querySelector(".chat-workflow").textContent, flow.workflow_name);
  assert.equal(run.querySelector(".session-indicator").title, "待决策");
  assert.match(run.title, /待审.*\n评审工作流.*\n.*topic/);
  assert.equal(get("workflow-pending").textContent, "1");
});

test("the optional model column preserves saved fields, keys and layout and stays in memory in temporary mode", async () => {
  const { prefs, session, show, page, data, sync, saved, writes } = await setup();
  prefs.sync();
  show();
  change(page.querySelectorAll("select")[2], "M");
  check(page.querySelectorAll("input")[1], false);
  button(page, "Save current · Review").click();
  const prior = saved();
  delete prior.fields.model;
  data.set(storageKey, JSON.stringify(prior));
  sync("ephemeral");
  sync("persistent");
  assert.equal(session.showSessionModels, false);
  assert.equal(page.querySelectorAll("input")[4].checked, false);
  check(page.querySelectorAll("input")[4], true);
  assert.equal(session.showSessionModels, true);
  assert.deepEqual(saved(), { ...prior, fields: { ...prior.fields, model: true } });
  const count = writes.length;
  sync("ephemeral");
  assert.equal(session.showSessionModels, false);
  check(page.querySelectorAll("input")[4], true);
  check(page.querySelectorAll("input")[4], false);
  assert.equal(writes.length, count);
  sync("persistent");
  assert.equal(session.showSessionModels, true);
  assert.ok(document.body.classList.contains("show-chat-model"));
});

test("layout previews describe the saved panels and let touch users check them without applying", async () => {
  const { prefs, show, page, panels, calls, writes, wide } = await setup({ language: "zh" });
  prefs.sync();
  show();
  const info = page.querySelectorAll("button").find(item => item.textContent === "说明");
  const descriptions = page.querySelectorAll(".layout-details");
  assert.equal(info.getAttribute("aria-controls"), descriptions.map(item => item.id).join(" "));
  assert.equal(info.getAttribute("aria-expanded"), "false");
  assert.ok(descriptions.every(item => item.hidden));
  info.click();
  assert.equal(info.getAttribute("aria-expanded"), "true");
  assert.ok(descriptions.every(item => !item.hidden));
  const [focus, daily, review] = page.querySelectorAll(".apply-layout");
  for (const [index, control] of [focus, daily, review].entries()) {
    control.focus();
    assert.equal(control.dataset.visualHint, "");
    assert.equal(control.title, control.getAttribute("aria-label") + " · " + descriptions[index].textContent);
    assert.equal(control.getAttribute("aria-description"), descriptions[index].textContent);
    assert.equal(control.querySelector(".layout-preview").getAttribute("aria-hidden"), "true");
    assert.equal(control.querySelectorAll("button").length, 0);
  }
  assert.match(focus.title, /切换 · 专注.*左栏收起.*右栏收起/);
  assert.match(daily.title, /切换 · 日常.*左栏展开.*右栏展开.*自动宽度/);
  assert.match(review.title, /切换 · 审阅.*560 px/);
  const columns = control => control.querySelector(".layout-preview").style.gridTemplateColumns;
  assert.equal(columns(focus), "0fr 1920fr 0fr");
  assert.equal(columns(daily), "320fr 1216fr 384fr");
  assert.equal(columns(review), "320fr 1040fr 560fr");
  assert.deepEqual([calls, writes], [[], []]);
  panels.setNavigation(false);
  panels.setDock({ open: true, width: 412 });
  const save = button(page, "保存当前 · 审阅");
  save.focus();
  save.click();
  assert.equal(document.activeElement, save);
  assert.equal(columns(review), "0fr 1508fr 412fr");
  assert.ok(review.querySelector(".preview-nav").hidden);
  assert.match(descriptions[2].textContent, /左栏收起.*右栏展开.*412 px/);
  panels.setDock({ open: false, width: 412 });
  save.click();
  assert.ok(review.querySelector(".preview-dock").hidden);
  assert.match(review.title, /右栏收起.*412 px/);
  wide.matches = false;
  wide.onchange();
  assert.equal(document.activeElement, review);
  assert.ok(save.disabled);
  button(page, "恢复默认 · 审阅").click();
  assert.equal(columns(review), "320fr 1040fr 560fr");
  assert.match(review.title, /左栏展开.*右栏展开.*560 px/);
  assert.equal(panels.dock().open, false);
  info.click();
  assert.ok(descriptions.every(item => item.hidden));
  assert.equal(calls.length, 2);
});

test("each layout snapshots only requested panel values, survives restart and leaves narrow overlays alone", async () => {
  const { prefs, show, page, nav, panels, session, calls, wide, writes, saved, data, search, draft, main } = await setup();
  prefs.sync();
  show();
  const original = session.workspace;
  main.dataset.panel = "workflow";
  panels.setDock({ open: true, width: 654 });
  panels.setNavigation(false);
  prefs.navigation(false);
  button(page, "Save current · Review").click();
  assert.deepEqual(saved().layouts.review, { left: false, open: true, width: 654 });
  button(page, "Apply · Everyday").click();
  assert.deepEqual(panels.dock(), { open: true, width: null });
  assert.equal(nav.hidden, false);
  page.hidden = true;
  draft.focus();
  search("Review layout")[0].click();
  assert.equal(document.activeElement, draft);
  assert.deepEqual(panels.dock(), { open: true, width: 654 });
  assert.ok(nav.hidden);
  wide.matches = false;
  wide.onchange();
  const last = writes.length, previous = calls.length;
  show();
  button(page, "Apply · Everyday").click();
  assert.equal(nav.hidden, false);
  assert.ok(button(page, "Save current · Review").disabled);
  button(page, "Save current · Review").click();
  prefs.navigation(true);
  assert.equal(writes.length, last);
  assert.equal(calls.length, previous);
  const field = page.querySelector("select");
  field.focus();
  wide.matches = true;
  wide.onchange();
  assert.equal(document.activeElement, field);
  assert.ok(field.isConnected);
  assert.ok(nav.hidden);
  assert.deepEqual(panels.dock(), { open: true, width: 654 });
  assert.equal(session.workspace, original);
  assert.equal(main.dataset.panel, "workflow");
  assert.equal(draft.value, "unfinished message");
  assert.doesNotMatch(data.get(storageKey), /private|unfinished|Example/);
  const again = await setup({ data });
  again.prefs.sync();
  again.show();
  assert.match(button(again.page, "Apply · Review").title, /Sidebar closed.*Right panel open.*654 px/);
  assert.ok(again.nav.hidden);
  again.prefs.apply("review");
  assert.deepEqual(again.panels.dock(), { open: true, width: 654 });
  button(again.page, "Reset · Review").click();
  again.prefs.apply("review");
  assert.deepEqual(again.panels.dock(), { open: true, width: 560 });
  assert.equal(again.nav.hidden, false);
  again.prefs.apply("focus");
  assert.deepEqual(again.panels.dock(), { open: false, width: null });
  assert.ok(again.nav.hidden);
});

test("handshake gates persistence, ephemeral never reads or writes, failed storage keeps the live state", async () => {
  const { prefs, show, page, sync, session, reads, writes, data, storage, saved, search, updatePalette, overlay } = await setup({ mode: "ephemeral" });
  assert.ok(!reads.includes(storageKey));
  prefs.sync();
  show();
  prefs.togglePin("focus");
  change(page.querySelectorAll("select")[0], "F");
  prefs.apply("focus");
  assert.ok(!reads.includes(storageKey));
  assert.deepEqual(writes, []);
  assert.match(page.textContent, /this window only/);
  const prior = search("Focus layout")[0];
  sync("persistent");
  updatePalette();
  assert.equal(overlay.open, false);
  prior.click();
  assert.deepEqual(writes, []);
  assert.deepEqual(prefs.value.pins, []);
  assert.deepEqual(prefs.value.keys, {});
  prefs.togglePin("settings");
  const persisted = data.get(storageKey);
  storage.blocked = true;
  prefs.togglePin("usage");
  assert.deepEqual(prefs.value.pins, ["settings", "usage"]);
  assert.match(page.textContent, /Couldn’t save/);
  assert.equal(data.get(storageKey), persisted);
  storage.blocked = false;
  storage.dropped = true;
  prefs.togglePin("overview");
  assert.match(page.textContent, /Couldn’t save/);
  assert.deepEqual(saved().pins, ["settings"]);
  const before = [reads.length, writes.length];
  sync("ephemeral");
  assert.deepEqual(prefs.value.pins, []);
  session.connection = { status: "disconnected" };
  prefs.sync();
  prefs.togglePin("tasks");
  assert.deepEqual([reads.length, writes.length], before);
  assert.deepEqual([...data.keys()], [storageKey]);
});

test("malformed, conflicting or non-built-in preferences cannot become commands", async () => {
  const { prefs, page, data, show, sync, writes, calls, hotkey } = await setup();
  prefs.sync();
  show();
  const defaults = structuredClone(prefs.value);
  for (const broken of [
    "{", { ...defaults, keys: { model: "M", tasks: "M" } }, { ...defaults, keys: { settings: "K" } },
    { ...defaults, keys: { send: "1" } }, { ...defaults, pins: ["user-chat-id"] }, { ...defaults, hidden: ["stop"] },
    { ...defaults, order: ["attach", "attach", "options"] }, { ...defaults, token: "unexpected" },
    { ...defaults, layouts: { ...defaults.layouts, review: { left: true, open: true, width: 673 } } },
  ]) {
    sync("ephemeral");
    data.set(storageKey, typeof broken === "string" ? broken : JSON.stringify(broken));
    sync("persistent");
    assert.deepEqual(prefs.value, defaults);
    assert.match(page.textContent, /Couldn’t read/);
    assert.equal(hotkey("!", { code: "Digit1" }), false);
  }
  prefs.togglePin("delete");
  assert.deepEqual(writes, []);
  assert.deepEqual(calls, []);
});
