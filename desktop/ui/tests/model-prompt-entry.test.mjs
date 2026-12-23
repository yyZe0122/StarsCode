import assert from "node:assert/strict";
import { test } from "node:test";
import { source, starsDOM, StarsElement } from "./test-bundle.mjs";

const tick = () => new Promise(resolve => setImmediate(resolve));
const extras = [
  'export { connectCatalog } from "./provider-catalog";',
  'export { clearInspections } from "./discovery-cache";',
  'export { createModelPicker } from "./model-picker";',
  'export { createTaskOptions } from "./task-options";',
  'export { createAgentOptions } from "./agent-options";',
  'export { createHandoff } from "./handoff";',
  'export { profileModels } from "./profile-models";',
  'export { workflowModelChoice } from "./workflow-model-choice";',
].join("\n");
// Keep the real picker, menu, Settings navigation, prompt editor and save queue.
const otherPages = {
  about: "export const createAbout = () => () => {};",
  appearance: "export const createAppearance = () => ({});",
  diagnostics: "export const createDiagnostics = () => ({ trigger: {}, connectionChanged() {} });",
  output: "export const loadedTurns = () => [];",
  "mcp-settings": "export const createMCPSettings = () => ({ writing: () => false });",
  "session-actions": "export const createSessionActions = () => ({ archived: { entry: document.createElement('button'), page: document.createElement('section') } });",
  settings: "export const createSettings = () => ({ update() {}, closed() {}, workspaceChanged() {}, writing: () => false });",
};
const a = "alpha/vendor/Chat", b = "beta/vendor/Chat";
const row = model => ({ model, provider_id: model.split("/")[0], driver: "native", manual: true,
  efforts: ["high"], name: "Chat", capabilities: Object.fromEntries(["root", "resume", "plan", "child", "host_tasks", "handoff"]
    .map(key => [key, { state: "allowed", reason: "supported" }])) });
const button = (root, label) => root.querySelectorAll("button").find(item => item.textContent === label);

class PromptElement extends StarsElement {
  matches(key) {
    if (key === "button:enabled") return this.tag === "button" && !this.disabled;
    if (key === "button:not([hidden])" || key === "section:not([hidden])") return key === this.tag + ":not([hidden])" && !this.hidden;
    return super.matches(key);
  }
}

async function setup({ workspace = "C:/payments", data = new Map(), language = "en" } = {}) {
  const { get } = starsDOM();
  document.createElement = tag => new PromptElement(tag);
  globalThis.MouseEvent = class extends Event {
    constructor() { super("contextmenu", { cancelable: true }); this.button = 2; this.clientX = 55; this.clientY = 100; }
  };
  globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: language, setTimeout, clearTimeout, getSelection() {} });
  globalThis.localStorage = { get length() { return data.size; }, key: i => [...data.keys()][i],
    getItem: key => data.get(key) ?? null, setItem: (key, value) => data.set(key, value), removeItem: key => data.delete(key) };
  const panel = get("settings-panel"), nav = get("settings-home"), page = get("prompts-page");
  const badge = get("settings-save-status");
  page.hidden = get("appearance-page").hidden = true;
  nav.append(get("settings-prompts"), get("settings-permissions"), get("settings-appearance"), get("settings-edit-bindings"));
  get("settings-content").append(page, get("appearance-page"));
  panel.append(get("settings-close"), nav, get("settings-title"), badge, get("settings-content"));
  document.body.append(panel);
  const ui = await source("control-center", extras, otherPages);
  const ack = { major: 2, minor: 0, mode: "persistent", capabilities: ["core", "profiles", "workflows"], instance_id: "a".repeat(32) };
  ui.connectCatalog(ack, () => ui.clearInspections(ack));
  const session = { connection: { status: "connected", negotiated: ack }, workspace, generation: 1, selectedTree: "tree",
    caughtUp: true, root: { run_id: "run", effort_locked: false, selection: { provider: "alpha", driver: "native", model: a, backend_ref: "source" } } };
  const draft = { edits: { input: { value: "unfinished" }, model: { value: a }, role: { value: "general" } }, revision: 2,
    effort: { driver: "native", model: a, value: "high" }, attachment: [{ name: "draft.png" }] };
  const calls = [], state = { items: [row(a), row(b)], revision: "r1" };
  window.__TAURI_INTERNALS__ = { async invoke(method, args) {
    const call = args.__TAURI_TO_IPC_KEY__?.() ?? args;
    if (call.prepare) return "b".repeat(32);
    const params = typeof call.params === "string" ? JSON.parse(call.params) : call.params;
    calls.push({ method, params });
    if (method === "config_get") return { state: "editable", saved_revision: state.revision, runtime_revision: state.revision,
      main: a, ...(params.provider_id && { provider: state.provider }) };
    if (method === "config_catalog") {
      if (params.view === "saved" && state.lookup) await state.lookup;
      return { view: params.view, basis: params.view, main: a,
        items: structuredClone(params.view === "saved" ? state.saved ?? state.items : state.items) };
    }
    if (method === "profiles_list") return { profiles: [] };
    if (method === "model_rule_get") {
      const reply = { ...params, driver: "native", mapped: true, text: params.scope + " " + params.model,
        revision: "c".repeat(64), ...state.savedPrompt };
      if (state.wait) await state.wait;
      return reply;
    }
    if (method === "model_rule_preview") return { expected_revision: params.expected_revision, role: "general", bytes: 12,
      sources: [], overrides: [], preview_revision: "d".repeat(64) };
    if (method === "model_rule_save") {
      if (state.error) throw { code: state.error, request_id: call.ticket };
      await state.writing;
      state.savedPrompt = { text: params.draft.text, revision: "e".repeat(64) };
      return { preview_revision: params.preview_revision, revision: state.savedPrompt.revision };
    }
    if (method === "get_command_receipt") return { command_receipt: state.receipt ?? { state: "unknown" } };
    assert.fail(method);
  } };
  const picker = ui.createModelPicker(session, () => draft, new Set(), new StarsElement("textarea"),
    assert.fail, assert.fail, () => undefined, assert.fail, assert.fail, () => false);
  document.body.append(picker.trigger, picker.menu);
  const handoff = ui.createHandoff(session, new StarsElement("textarea"), assert.fail, assert.fail, assert.fail);
  const update = ui.createControlCenter(session, { modelLinks: picker.links, attachDefaults: () => () => {},
    update: () => handoff.update(false, false), refreshModels: assert.fail }, assert.fail);
  update();
  const menu = async (field = picker) => { field.menu.showPopover(); await tick(); return field.menu; };
  const action = (menu, model = b, keyboard = false) => {
    const target = menu.querySelectorAll(".choice-model").find(node => node.dataset.model === model);
    const event = keyboard ? Object.assign(new Event("keydown", { cancelable: true }), { shiftKey: true, key: "F10" }) : new MouseEvent();
    target.parentElement.dispatchEvent(event);
    assert.ok(event.defaultPrevented);
    return button(menu.querySelector(".context-menu"), language === "en" ? "Edit prompt" : "编辑提示词");
  };
  const open = async (field, model) => { action(await menu(field), model).click(); await tick(); };
  const close = () => get("settings-close").click();
  const body = page.querySelector(".mp-edit").querySelector("textarea");
  return { ...ui, session, draft, state, calls, panel, page, nav, badge, ack, picker, handoff, body, data, menu, action, open, close, update };
}

test("the visible prompt button verifies the exact saved model and returns without choosing or sending", async () => {
  const ui = await setup();
  const before = structuredClone(ui.draft);
  const menu = await ui.menu();
  const target = menu.querySelectorAll(".choice-model").find(node => node.dataset.model === b);
  assert.match(target.textContent, /beta\/vendor\/Chat.*native.*Switch Native model and send.*Inherit/);
  assert.match(menu.querySelectorAll(".choice-model").find(node => node.dataset.model === a).textContent,
    /alpha\/vendor\/Chat.*native.*Continue with current binding.*high/);
  const edit = target.parentElement.querySelector(".model-edit-prompt");
  assert.equal(edit.getAttribute("aria-label"), "Edit prompt · " + b);
  edit.click();
  await tick();
  assert.equal(ui.body.value, "global " + b);
  assert.equal(ui.badge.textContent, "Saved");
  ui.close();
  assert.equal(document.activeElement, ui.picker.trigger);
  assert.deepEqual(ui.draft, before);
  ui.ack.mode = "ephemeral";
  assert.equal((await ui.menu()).querySelector(".model-edit-prompt"), undefined);
  assert.ok(ui.calls.every(call => ["config_get", "config_catalog", "model_rule_get", "profiles_list"].includes(call.method)));
});

test("temporary subagent selection filters child admission, survives offline manual entry and rejects stale drafts", async () => {
  const ui = await setup();
  ui.session.allows = () => false;
  ui.state.items[0].capabilities.child.state = "blocked";
  ui.state.items[1].driver = "codex";
  const blocked = { ...row("beta/gpt-5.4"), driver: "codex" };
  blocked.capabilities.child.state = "blocked";
  ui.state.items.push(blocked);
  const before = structuredClone(ui.draft);
  const parent = new StarsElement("div");
  parent.popover = "auto";
  const roles = { trigger: new StarsElement("button"), clear: new StarsElement("button") };
  const trigger = new StarsElement("button");
  const options = ui.createTaskOptions(ui.session, () => ui.draft, () => { ui.draft.revision++; options.update(false); },
    roles, parent, trigger);
  const { subtasks } = options;
  ui.createAgentOptions(parent, trigger, { model: new StarsElement("section"), prompt: options.temporary,
    subtasks, presets: new StarsElement("section") }, () => true, options.updateChild);
  document.body.append(trigger, parent);
  options.update(false);
  parent.showPopover();
  button(parent, "Subtasks").click();
  const field = subtasks.querySelector("input");
  field.addEventListener("input", field.oninput);
  const menu = subtasks.querySelector(".model-picker");
  menu.showPopover();
  await tick();
  const choices = menu.querySelectorAll(".choice-model");
  assert.deepEqual(choices.map(node => node.dataset.model), [b]);
  const stale = choices[0];
  ui.session.generation += 2; // left and returned to the original workspace
  stale.click();
  assert.deepEqual(ui.draft, before);
  options.update(false);
  const current = subtasks.querySelector(".model-picker");
  current.showPopover();
  await tick();
  current.querySelector(".model-sidebar").querySelectorAll("button").find(tab => tab.title === "Codex · beta")
    .onclick({ isTrusted: true, detail: 1 });
  await tick();
  assert.ok(!current.querySelectorAll(".choice-model").some(node => node.dataset.model === blocked.model));
  current.querySelector(".choice-model").click();
  assert.deepEqual(ui.draft, { ...before, revision: 3, subagent_model: b });
  ui.ack.capabilities = ["core"];
  options.update(false);
  assert.equal(subtasks.querySelector(".model-picker"), undefined);
  field.value = "offline/vendor/Chat";
  field.oninput();
  assert.deepEqual(ui.draft, { ...before, revision: 4, subagent_model: field.value });
  button(subtasks, "Clear").click();
  assert.deepEqual(ui.draft, { ...before, revision: 5 });
  assert.ok(ui.calls.every(call => ["config_get", "config_catalog"].includes(call.method)));
  assert.ok(ui.calls.filter(call => call.method === "config_catalog").every(call => call.params.view === "running"));
});

test("a different instance's favorite and recent row load just that prompt without selecting, sending or editing", async () => {
  const data = new Map(["favorites", "recent"].map(key => ["starscode.models." + key, JSON.stringify([JSON.stringify(["native", b])])]));
  const ui = await setup({ data });
  const before = structuredClone({ data, draft: ui.draft, session: ui.session });
  for (const section of ["★ Favorites", "Recent"]) {
    const menu = await ui.menu();
    button(menu, section).onclick({ isTrusted: true, detail: 1 });
    const action = ui.action(menu, b, section === "Recent");
    assert.ok(!ui.panel.open);
    action.click();
    await tick();
    assert.ok(ui.panel.open && ui.nav.inert && !ui.page.hidden && !menu.open);
    assert.equal(ui.body.value, "global " + b);
    assert.equal(ui.page.querySelector(".choice-trigger").getAttribute("aria-label"),
      "Choose configured model · StarsCode native agent · " + b);
    assert.deepEqual(ui.calls.findLast(call => call.method === "model_rule_get").params,
      { model: b, scope: "global", workspace: ui.session.workspace });
    ui.close();
    assert.equal(document.activeElement, ui.picker.trigger);
    assert.ok(!ui.panel.open && !ui.nav.inert);
    assert.deepEqual({ data, draft: ui.draft, session: ui.session }, before);
  }
  assert.deepEqual(ui.calls.filter(call => call.method === "model_rule_get").map(call => call.params.model), [b, b]);
  assert.ok(ui.calls.every(call => ["config_get", "config_catalog", "model_rule_get", "profiles_list"].includes(call.method)));
});

test("returning from the prompt editor keeps a valid handoff confirmation and its reviewed text", async () => {
  const ui = await setup();
  const { draft, session, handoff } = ui;
  delete draft.attachment;
  const { root, selectedTree: tree_id, workspace } = session;
  Object.assign(root, { tree_id, head_seq: "9" });
  Object.assign(root.selection, { driver: "codex", model: "work/base", provider: "work", role: "general",
    permission_rules: { sha256: "a".repeat(64), restricted: false }, effective_permission: 15 });
  const prepare = { tree_id, workspace, model: a, driver: "native", effort: "high" };
  const target = { ...prepare, provider: "alpha", role: "general", permission_rules: root.selection.permission_rules };
  handoff.preview({ input: draft.edits.input.value, prepare }, draft, { record: { target, base_seq: root.head_seq,
    source: { selection: root.selection, seq: "1" }, body: "reviewed", bytes: 8, sha256: "c".repeat(64), confirmation_sha256: "d".repeat(64) } });
  const card = document.body.querySelector(".handoff");
  const confirm = card.querySelector(".primary");
  await ui.open();
  assert.ok(ui.panel.open);
  ui.close();
  assert.ok(handoff.reviewing && card.open && !confirm.disabled && card.contains(confirm));
  assert.equal(card.querySelector("textarea").value, "reviewed");
  assert.ok(!ui.calls.some(call => call.method === "prepare_handoff" || call.method === "start_turn"));
});

test("unconfigured manual keys, read-only connections, missing and stale saved catalogs cannot enter editing", async () => {
  const ui = await setup();
  const menu = await ui.menu();
  const search = menu.querySelector(".model-center").querySelector("input");
  search.value = "beta/not-saved";
  search.oninput({ stopPropagation() {} });
  assert.equal(ui.action(menu, search.value), undefined);
  search.value = "";
  search.oninput({ stopPropagation() {} });
  let revision = 1;
  async function editWithSavedCatalog(saved) {
    menu.hidePopover();
    ui.state.revision = "r" + ++revision;
    ui.state.saved = saved;
    return ui.action(await ui.menu());
  }
  for (const saved of [[row(a)], [{ ...row(b), driver: "claude" }], [{ ...row(b), enabled: false }], []]) {
    const action = await editWithSavedCatalog(saved);
    const start = ui.calls.length;
    action.click();
    await tick();
    assert.ok(ui.calls.slice(start).some(call => call.method === "config_catalog" && call.params.view === "saved"));
    assert.ok(!ui.panel.open && menu.open);
  }
  const stale = await editWithSavedCatalog([row(b)]);
  ui.state.revision = "r" + ++revision;
  stale.click();
  await tick();
  const revoked = ui.action(menu);
  ui.ack.capabilities = ["core"];
  revoked.click();
  await tick();
  menu.hidePopover();
  ui.ack.capabilities.push("profiles");
  ui.ack.mode = "ephemeral";
  assert.equal(ui.action(await ui.menu()), undefined);
  menu.hidePopover();
  ui.state.items = [];
  assert.equal((await ui.menu()).querySelectorAll(".choice-model").length, 0);
  assert.ok(!ui.calls.some(call => call.method.startsWith("model_rule")));
});

test("leaving a selector while verifying the saved catalog cannot open Settings on a later reply", async () => {
  const ui = await setup();
  const delayed = Promise.withResolvers();
  ui.state.lookup = delayed.promise;
  const menu = await ui.menu();
  ui.action(menu).click();
  await tick();
  assert.ok(ui.calls.some(call => call.method === "config_catalog" && call.params.view === "saved"));
  menu.hidePopover();
  await ui.menu();
  delayed.resolve();
  await tick();
  assert.ok(menu.open && !ui.panel.open);
  assert.ok(!ui.calls.some(call => call.method === "model_rule_get"));
});

test("offline suggestions are not editable even when the same instance has an editable saved model", async () => {
  const ui = await setup();
  ui.state.provider = { id: "beta", driver: "codex", auth_mode: "local" };
  ui.state.items[1].driver = "codex";
  const menu = await ui.menu();
  menu.querySelector(".model-sidebar").querySelectorAll("button").find(tab => tab.title === "Codex · beta")
    .onclick({ isTrusted: true, detail: 1 });
  await tick();
  const suggested = menu.querySelectorAll(".choice-model").find(item => item.dataset.model !== b);
  assert.ok(suggested.dataset.model.startsWith("beta/"));
  assert.equal(ui.action(menu, suggested.dataset.model), undefined);
  assert.ok(ui.action(menu, b));
  assert.ok(!ui.calls.some(call => call.method.startsWith("model_rule") || call.method.endsWith("_discover")));
});

test("role and workflow dialogs keep their original fields, selection and focus, with only global scope outside a project", async () => {
  const ui = await setup({ workspace: "", language: "zh" });
  const dialog = new StarsElement("dialog");
  document.body.append(dialog);
  dialog.showModal();
  const profile = { kind: "star", role: "general", mode: "plan", permission_ceiling: [], binding: { driver: "native", model: a, effort: "high" } };
  const current = () => dialog.open;
  const role = ui.profileModels(profile, { ack: ui.ack, current }, () => profile, assert.fail);
  const workflow = ui.workflowModelChoice({ ack: ui.ack, current, view: "saved", kind: "star", label: "节点模型",
    generation: () => 1, value: () => profile.binding, change: assert.fail });
  dialog.append(role.root, workflow.root);
  for (const root of [role.root, workflow.root]) {
    const trigger = root.querySelector(".choice-trigger");
    await ui.open({ menu: root.querySelector(".choice-menu") });
    assert.ok(dialog.open && ui.panel.open);
    assert.equal(ui.body.value, "global " + b);
    assert.ok(button(ui.page.querySelector(".mp-scopes"), "当前项目").disabled);
    ui.panel.oncancel({ target: ui.panel, preventDefault() {} });
    assert.equal(document.activeElement, trigger);
    assert.ok(dialog.open && !ui.panel.open && !role.dirty());
  }
  assert.ok(!ui.calls.some(({ method, params }) => method === "profiles_list" || params.workspace));
});

test("the prompt page uses its own chooser in place and preserves the project scope", async () => {
  const ui = await setup();
  await ui.open();
  const scope = button(ui.page.querySelector(".mp-scopes"), "Current project");
  scope.click();
  assert.equal(ui.badge.textContent, "Loading…");
  await tick();
  assert.equal(ui.body.value, "project " + b);
  assert.equal(scope.getAttribute("aria-pressed"), "true");
  ui.page.querySelector(".mp-more").open = true;
  await ui.open({ menu: ui.page.querySelector(".choice-menu") }, a);
  assert.equal(ui.body.value, "project " + a);
  assert.equal(ui.badge.textContent, "Saved");
  ui.state.savedPrompt = { model: b };
  button(ui.page, "Reload").click();
  await tick();
  assert.equal(ui.badge.textContent, "Load failed");
  assert.equal(ui.page.querySelector(".mp-stats").querySelector("span").textContent, "Load failed");
  assert.equal(ui.body.value, "project " + a);
  ui.state.savedPrompt = { text: "", mapped: false };
  button(ui.page, "Reload").click();
  await tick();
  assert.equal(ui.badge.textContent, "Not set");
  assert.equal(ui.body.value, "");
  assert.equal(ui.data.size, 0);
  ui.close();
  assert.ok(!ui.panel.open);
  assert.equal(document.activeElement, ui.picker.trigger);
});

test("closing, switching projects, pages or models, revoking access and replacing a catalog reject late prompt reads", async () => {
  for (const change of ["close", "move", "disconnect", "revoke", "revision", "detach", "page", "model"]) {
    const ui = await setup();
    const delayed = Promise.withResolvers();
    ui.state.wait = delayed.promise;
    if (change === "page") {
      ui.nav.querySelector("#settings-prompts").click();
      await tick();
    } else await ui.open();
    assert.ok(ui.panel.open && ui.page.querySelector(".mp-edit").hidden);
    assert.equal(ui.badge.textContent, "Loading…");
    if (change === "page") ui.nav.querySelector("#settings-appearance").click();
    if (change === "model") {
      const target = ui.page.querySelector(".mp-list").querySelectorAll("button").find(node => node.title === a);
      assert.ok(!target.closest("[hidden]") && !target.disabled);
      ui.state.wait = undefined;
      target.click();
      await tick();
      assert.equal(ui.body.value, "global " + a);
      ui.body.value = "unfinished prompt";
      ui.body.oninput({ isComposing: true });
    }
    if (change === "move") ui.session.workspace = "C:/another";
    if (change === "disconnect") ui.session.connection = { status: "closed" };
    if (change === "revoke") ui.ack.capabilities = ["core"];
    if (change === "detach") ui.picker.trigger.remove();
    if (change === "revision") ui.state.revision = "r2";
    if (change === "close") {
      ui.close();
      ui.state.wait = undefined;
      await ui.open(ui.picker, a);
    }
    ui.update();
    delayed.resolve();
    await tick();
    assert.equal(ui.panel.open, ["close", "revision", "page", "model"].includes(change), change);
    if (change === "model") {
      assert.equal(ui.body.value, "unfinished prompt");
      assert.equal(ui.badge.dataset.state, "draft");
      assert.ok(!ui.calls.some(call => call.method === "model_rule_save"));
    } else assert.equal(ui.body.value, change === "close" ? "global " + a : "", change);
    if (change === "revision") {
      assert.ok(ui.page.querySelector(".mp-edit").hidden);
      assert.equal(ui.badge.textContent, "Load failed");
    }
    if (change === "page") {
      assert.ok(ui.page.hidden);
      assert.equal(ui.badge.textContent, "Applied");
    }
  }
});

test("Back waits for the edited prompt's preview, save and verified readback before restoring the original focus", async () => {
  const ui = await setup();
  const delayed = Promise.withResolvers();
  ui.state.writing = delayed.promise;
  await ui.open();
  ui.body.value = "Test retries after timeouts.";
  ui.body.oninput({});
  ui.close();
  await tick();
  assert.ok(ui.panel.open);
  assert.equal(ui.calls.at(-1).method, "model_rule_save");
  assert.equal(ui.badge.dataset.state, "saving");
  delayed.resolve();
  await tick();
  assert.ok(!ui.panel.open);
  assert.equal(document.activeElement, ui.picker.trigger);
  assert.equal(ui.data.size, 0);
  const rules = ui.calls.filter(call => call.method.startsWith("model_rule"));
  assert.deepEqual(rules.map(call => call.method), ["model_rule_get", "model_rule_preview", "model_rule_save", "model_rule_get"]);
  assert.deepEqual(rules[2].params.draft.target, rules[0].params);
  assert.equal(rules[2].params.draft.expected_revision, "c".repeat(64));
  assert.equal(rules[2].params.preview_revision, "d".repeat(64));
  assert.equal(ui.draft.edits.model.value, a);
});

test("a failed or unknown prompt save stays on its original model and restoring it never resubmits", async () => {
  async function includeProject(page, checked) {
    const toggle = page.querySelector(".mp-context").querySelector("input");
    assert.ok(!toggle.disabled);
    toggle.checked = checked;
    toggle.onchange();
    await tick();
  }
  for (const [error, included] of [["invalid_input", true], ["run_unresolved", true], ["run_unresolved", false]]) {
    const ui = await setup();
    ui.state.error = error;
    await ui.open();
    if (!included) await includeProject(ui.page, false);
    ui.body.value = "changed instructions";
    ui.body.oninput({});
    ui.body.onblur({});
    await tick();
    if (error === "run_unresolved") {
      assert.equal(ui.badge.textContent, "Needs verification");
      assert.equal(ui.body.readOnly, true);
      assert.ok(!button(ui.page, "Check original receipt").disabled);
    } else assert.equal(ui.badge.textContent, "Not applied");
    ui.close();
    const writes = ui.calls.filter(call => call.method === "model_rule_save");
    assert.equal(writes.length, 1);
    assert.deepEqual(writes[0].params.draft.target, { model: b, scope: "global", ...(included && { workspace: ui.session.workspace }) });
    const next = await setup({ data: ui.data });
    await next.open();
    if (error === "run_unresolved") {
      if (included) await includeProject(next.page, false);
      assert.equal(next.badge.textContent, "Needs verification");
      assert.equal(next.body.readOnly, true);
      assert.equal(next.body.value, "global " + b);
      assert.match(next.page.querySelector(".mp-warning").textContent,
        included ? /enable “Include current project in preview”/ : /disable “Include current project in preview”/);
      assert.equal(button(next.page, "Check original receipt"), undefined);
      await includeProject(next.page, included);
    }
    assert.equal(next.body.value, "changed instructions");
    assert.equal(next.body.readOnly, error === "run_unresolved");
    assert.equal(next.badge.textContent, next.body.readOnly ? "Needs verification" : "Draft");
    if (next.body.readOnly) {
      assert.deepEqual(next.calls.findLast(call => call.method === "model_rule_get").params, writes[0].params.draft.target);
      button(next.page, "Check original receipt").click();
      await tick();
      assert.equal(next.calls.at(-1).method, "get_command_receipt");
      assert.equal(next.calls.at(-1).params.request_id, "b".repeat(32));
      assert.equal(next.badge.textContent, "Needs verification");
    }
    next.close();
    if (error === "run_unresolved") {
      next.session.workspace = "C:/another";
      next.update();
      await next.open();
      assert.equal(next.badge.textContent, "Needs verification");
      assert.equal(next.body.readOnly, true);
      assert.equal(next.body.value, "global " + b);
      assert.deepEqual(next.calls.findLast(call => call.method === "model_rule_get").params,
        { model: b, scope: "global", workspace: "C:/another" });
      assert.match(next.page.querySelector(".mp-warning").textContent, /original project/);
      assert.equal(button(next.page, "Check original receipt"), undefined);
      button(next.page, "Current project").click();
      await tick();
      assert.equal(next.badge.textContent, "Saved");
      assert.equal(next.body.readOnly, false);
      next.close();
      await next.open(next.picker, a);
      assert.equal(next.badge.textContent, "Saved");
      assert.equal(next.body.readOnly, false);
      assert.equal(next.calls.filter(call => call.method === "get_command_receipt").length, 1);
      next.close();
    }
    assert.ok(!next.calls.some(call => call.method === "model_rule_save" || call.method === "model_rule_preview"));
  }
});

test("a completed prompt ticket with a changed revision keeps newer text for comparison without replay", async () => {
  const ui = await setup();
  const waiting = Promise.withResolvers();
  ui.state.writing = waiting.promise;
  await ui.open();
  ui.body.value = "submitted";
  ui.body.oninput({});
  ui.body.onblur({});
  await tick();
  ui.body.value = "newer draft";
  ui.body.oninput({});
  waiting.reject({ code: "run_unresolved", request_id: "b".repeat(32) });
  await tick();
  ui.close();
  const next = await setup({ data: ui.data });
  next.state.savedPrompt = { text: "external", revision: "f".repeat(64) };
  await next.open();
  assert.equal(next.body.value, "newer draft");
  assert.equal(next.badge.textContent, "Needs verification");
  const reload = button(next.page, "Check original receipt");
  const receipt = preview_revision => ({ state: "done", reply: JSON.stringify({ kind: "result",
    request_id: "b".repeat(32), value: { model_rule_saved: { revision: "e".repeat(64), preview_revision } } }) });
  next.state.receipt = receipt("a".repeat(64));
  reload.click();
  await tick();
  assert.equal(next.body.readOnly, true);
  assert.equal(next.page.querySelector(".mp-compare").hidden, true);
  next.state.receipt = receipt("d".repeat(64));
  reload.click();
  await tick();
  const compare = next.page.querySelector(".mp-compare");
  assert.equal(compare.hidden, false);
  assert.equal(compare.querySelector("textarea").value, "external");
  assert.match(next.page.textContent, /original request completed/i);
  assert.equal(next.body.value, "newer draft");
  assert.equal(next.body.readOnly, true);
  button(compare, "Keep draft and edit against the new version").click();
  await tick();
  assert.equal(next.body.value, "newer draft");
  assert.equal(next.body.readOnly, false);
  assert.ok(!next.calls.some(call => call.method === "model_rule_save" || call.method === "model_rule_preview"));
  next.body.value = "reviewed draft";
  next.body.oninput({});
  next.body.onblur({});
  await tick();
  const writes = next.calls.filter(call => call.method === "model_rule_save");
  assert.equal(writes.length, 1);
  assert.equal(writes[0].params.draft.expected_revision, "f".repeat(64));
  assert.equal(writes[0].params.draft.text, "reviewed draft");
  assert.equal(next.badge.textContent, "Saved");
});

test("prompt text with a prefixed token is never written to WebView draft storage", async () => {
  const ui = await setup();
  await ui.open();
  ui.body.value = '{"GITLAB_TOKEN":"example-value"}';
  ui.body.oninput({ isComposing: true });
  ui.close();
  assert.doesNotMatch(JSON.stringify([...ui.data]), /example-value/);
  const next = await setup({ data: ui.data });
  await next.open();
  assert.equal(next.body.value, "global " + b);
  assert.ok(!next.calls.some(call => call.method === "model_rule_save" || call.method === "model_rule_preview"));
});
