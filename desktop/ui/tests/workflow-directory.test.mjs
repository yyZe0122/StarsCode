import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { build } from "vite";

async function source(name) {
  const entry = fileURLToPath(new URL("../src/" + name + ".ts", import.meta.url));
  const result = await build({ root: fileURLToPath(new URL("..", import.meta.url)),
    configFile: false, envDir: false, publicDir: false, logLevel: "silent",
    build: { write: false, minify: false, lib: { entry, formats: ["es"] } } });
  const chunk = [result].flat()[0].output.find(item => item.isEntry);
  return import("data:text/javascript;base64," + Buffer.from(chunk.code).toString("base64"));
}

globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: "en", setTimeout, clearTimeout });
const { createWorkflows } = await source("workflows");
const { allows, supports } = (await source("session")).ThreadSession.prototype;
const { createWorkflowRuns } = await source("workflow-runs");
const { createWorkflowHome } = await source("workflow-home");
const { createWorkflowStart } = await source("workflow-start");
const { createWorkflowDraft } = await source("workflow-draft");
const { createWorkflowGraphEditor } = await source("workflow-graph-editor");
const { createWorkflowControls } = await source("workflow-controls");
const { budgetRecovery } = await source("workflow-decision");
const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
const tick = () => new Promise(resolve => setImmediate(resolve));
const button = (box, label) => box.querySelectorAll("button").find(node => node.textContent === label);

class Element extends EventTarget {
  constructor(tag) { super(); this.tag = tag; }
  children = []; className = ""; dataset = {}; style = {}; attrs = {}; text = "";
  get value() { return this.currentValue ?? ""; }
  set value(value) {
    this.currentValue = this.tag === "select" && this.querySelector("optgroup")
      && !this.querySelectorAll("option").some(option => option.value === value) ? "" : value;
  }
  selectedIndex = -1; hidden = false; disabled = false; isConnected = true;
  get options() { return this.children; }
  get length() { return this.children.length; }
  set length(n) { this.children.length = n; }
  get textContent() { return this.text + this.children.map(n => n.textContent).join(""); }
  set textContent(text) { this.replaceChildren(); this.text = text; }
  classList = {
    contains: key => this.className.split(" ").includes(key),
    add: key => { this.className += " " + key; },
    remove: key => { this.className = this.className.split(" ").filter(item => item !== key).join(" "); },
    toggle: (key, on) => on ? this.classList.add(key) : this.classList.remove(key),
  };
  setAttribute(key, value) { this.attrs[key] = value; }
  getAttribute(key) { return this.attrs[key]; }
  removeAttribute(key) { delete this.attrs[key]; }
  setCustomValidity() {}
  focus() { document.activeElement = this; }
  scrollIntoView() {}
  show() { this.open = true; }
  showModal() { this.show(); }
  close() {
    if (!this.open) return;
    this.open = false;
    this.dispatchEvent(new Event("close"));
    this.onclose?.();
  }
  click() { if (!this.disabled) this.onclick({ detail: 1, target: this, currentTarget: this }); }
  matches(key) {
    if (key === '[role="tab"]') return this.attrs.role === "tab";
    if (key === "[hidden]") return this.hidden;
    if (key === ":disabled") return this.disabled;
    if (key === '#catalog[data-view="chains"]') return this.id === "catalog" && this.dataset.view === "chains";
    return key === this.tag || key === "#" + this.id || key.startsWith(".") && this.classList.contains(key.slice(1));
  }
  closest(key) { return this.matches(key) ? this : this.parentElement?.closest(key); }
  contains(node) { return node === this || !!node?.parentElement && this.contains(node.parentElement); }
  querySelectorAll(key) { return this.children.flatMap(n => [...(n.matches(key) ? [n] : []), ...n.querySelectorAll(key)]); }
  querySelector(key) { return this.querySelectorAll(key)[0]; }
  before(...items) { this.parentElement.append(...items); }
  after(...items) { this.parentElement.append(...items); }
  remove() { if (this.parentElement) this.parentElement.children = this.parentElement.children.filter(item => item !== this); }
  add(item) { this.append(item); }
  prepend(...items) { this.replaceChildren(...items, ...this.children); }
  append(...items) {
    for (const item of items) {
      const node = typeof item === "string" ? Object.assign(new Element("text"), { text: item }) : item;
      node.parentElement = this;
      this.children.push(node);
    }
  }
  replaceChildren(...items) { this.children = []; this.text = ""; this.append(...items); }
}
globalThis.HTMLElement = Element;
globalThis.HTMLButtonElement = Element;
globalThis.Option = class extends Element {
  constructor(text, value) { super("option"); this.text = text; this.value = value; }
};
globalThis.MutationObserver = class { observe() {} disconnect() {} };

const revision = "a".repeat(64);
const globalPath = "C:\\Local\\StarsCode\\Workspaces\\" + "8".repeat(64);
const ref = { scope: "workspace", workflow_id: " 方案 / 🪐 ", revision };
const empty = { workflows: [], truncated: false };
const row = { ...ref, state: "active", display_name: "Test" };
function graph() {
  return { schema_version: 1, state: "active", workflow_id: ref.workflow_id, display_name: "Test",
    nodes: ["star", "planet"].map(kind => ({ kind, node_id: kind, profile_ref: { scope: "global", profile_id: kind, revision } })),
    edges: [{ edge_id: "e", kind: "delegate", from: "star", to: "planet" }], terminal_ids: ["planet"],
    limits: { default_node_retries: 0, max_reworks_per_edge: 2, max_total_attempts: 64 } };
}

function setup(workspace = "A", capabilities = ["core", "workflows"], createWorkbench) {
  const ids = new Map();
  function get(id) {
    if (!ids.has(id)) {
      const tag = html.match(new RegExp('<(\\w+)[^>]* id="' + id + '"'))?.[1];
      assert.ok(tag, id);
      ids.set(id, Object.assign(new Element(tag), { id }));
    }
    return ids.get(id);
  }
  globalThis.document = { body: new Element("body"), getElementById: get, querySelector: key => get(key.slice(1)),
    createElement: tag => new Element(tag), createElementNS: (_, tag) => new Element(tag) };
  const panel = get("workflows-panel");
  panel.hidden = true;
  panel.append(get("workflows-context"), get("workflows-mine"), get("workflow-presets-host"));
  get("workflows-mine").append(get("workflows-list"), get("workflow-detail"));
  const ack = { major: 2, minor: 0, mode: "persistent", instance_id: "b".repeat(32), capabilities };
  const session = { allows, supports, generation: 1, workspace, selectedTree: "", connection: { status: "connected", negotiated: ack },
    isRemoved: () => false, markWorkflowTree: id => env.marked.push(id), refreshRoots() {}, loadProjects() {} };
  const calls = [], writes = [];
  const env = { page: () => empty, saved: () => ({ scope: ref.scope, revision, workflow: graph() }),
    preflight: ({ workflow_ref }) => ({ workflow_ref, basis: "running",
      nodes: ["star", "planet"].map(node_id => ({ node_id, state: "allowed", driver: "native", reason: "supported" })) }),
    runs: () => ({ runs: [], partial: false }),
    exists: false, opened: [], marked: [], followed: [], pick: () => null,
    folder(action) {
      if (action === "prepare") env.exists = true;
      return { path: globalPath, exists: env.exists };
    } };
  window.__TAURI_INTERNALS__ = { async invoke(method, args = {}) {
    const data = args.__TAURI_TO_IPC_KEY__?.() ?? args;
    const params = typeof data.params === "string" ? JSON.parse(data.params) : data.params;
    calls.push({ method, params: method === "workflow_global_workspace" ? data : params });
    if (method === "workflow_global_workspace") return env.folder(data.action);
    if (method === "pick_workspace") return env.pick();
    if (method === "list_workflow_runs") return env.runs(params);
    if (method === "workflow_preflight") return env.preflight(params);
    if (method === "media_stat") return env.stat(params);
    if (method === "workflow_decide") {
      if (data.prepare) return env.prepare ? env.prepare() : "c".repeat(32);
      writes.push({ method, params, ticket: data.ticket });
      return env.decide ? env.decide(data.ticket) : null;
    }
    if (method === "workflow_start") {
      if (data.prepare) return env.prepare ? env.prepare() : "c".repeat(32);
      writes.push({ method, params: params.params, ticket: data.ticket });
      return env.submit(params.params);
    }
    if (method === "workflows_list") return env.page(params);
    if (method === "workflow_get") return env.saved(params);
    if (method === "profiles_list") return env.roles(params);
    if (method === "profile_get") throw { code: "not_found" };
    if (method === "profile_save") {
      if (data.prepare) return "d".repeat(32);
      writes.push({ method, params });
      return env.save(data.ticket);
    }
    if (method === "workflow_save" || method === "workflow_archive") {
      if (data.prepare) return env.prepare ? env.prepare() : "c".repeat(32);
      writes.push({ method, params });
      if (env.conflict && writes.length === 1) throw { code: "workflow_conflict", request_id: data.ticket };
      return { ...ref, revision: "d".repeat(64), state: method === "workflow_save" ? "active" : "archived" };
    }
    assert.fail(method);
  } };
  const starts = createWorkflowStart(session, id => env.followed.push(id), path => {
    env.opened.push(path);
    session.generation++;
    session.workspace = path;
    starts.update();
    ui.update();
    env.changed?.();
  });
  const catalog = get("catalog");
  catalog.dataset.view = "chains";
  catalog.append(panel);
  get("workflow-history").append(get("runs-notice"), get("runs-list"));
  if (createWorkbench) {
    const main = new Element("main");
    document.querySelector = key => key === "main" ? main : get(key.slice(1));
    main.append(get("workflow-home"), get("thread"), get("compose-stage"));
    get("workflow-home").append(get("workflow-desk"), catalog);
    get("workflow-desk").append(get("workflow-launch"), get("workflow-live"));
    get("workflow-live").append(get("workflow-feed"));
    get("workflow-history").hidden = true;
    document.hidden = true;
    const usage = get("usage-home");
    usage.hidden = get("profiles-panel").hidden = get("workflow-home").hidden = true;
    const tabs = html.split('id="usage-home"')[1].split("</div>")[0];
    for (const [, tab, view] of tabs.matchAll(/role="tab" id="([\w-]+)" aria-controls="([\w-]+)"/g)) {
      get(tab).setAttribute("role", "tab");
      get(tab).setAttribute("aria-controls", view);
      get(view).hidden = true;
      usage.append(get(tab), get(view));
    }
    get("profiles-panel").append(new Element("header"), Object.assign(new Element("div"), { className: "profiles-layout" }), get("profiles-refresh"));
    get("open-agent").append(new Element("span"));
    get("panel-heading").append(new Element("h2"));
    get("open-workflows").append(new Element("span"));
  }
  const ui = createWorkbench ? createWorkbench(session, assert.fail, starts, id => env.followed.push(id), assert.fail,
    () => { get("workflow-history").hidden = !ui.workflow; }, undefined, () => {}, assert.fail, () => {})
    : createWorkflows(session, starts, assert.fail);
  ui.update();
  return { env, ui, starts, panel, session, ack, get, calls, writes, list: get("workflows-list"), mine: get("workflows-tab-mine"),
    presets: get("workflows-tab-presets"), host: get("workflow-presets-host"), create: get("workflows-create") };
}

test("Stars opens the console, with no project required for presets or global chain management", async () => {
  const { createWorkbench } = await source("workbench");
  const { get, host, calls, panel, create, ui } = setup("", readRun, createWorkbench);
  get("open-workflows").click();
  await tick();
  assert.ok(ui.workflow);
  assert.equal(get("show-runs").attrs["aria-selected"], "true");
  assert.equal(get("workflow-desk").hidden, false);
  assert.equal(get("catalog").hidden, true);
  assert.match(get("workflow-launch").textContent, /Choose a project or use the global folder/);
  get("manage-workflows").click();
  await tick();
  assert.equal(get("catalog").dataset.view, "chains");
  get("workflows-tab-presets").click();
  assert.equal(host.hidden, false);
  assert.equal(host.querySelector(".preset-list").querySelectorAll("button").length, 6);
  assert.equal(host.querySelector(".scope-choice"), undefined);
  assert.deepEqual(calls.splice(0), [{ method: "workflow_global_workspace", params: { action: "preview" } },
    { method: "workflows_list", params: { scope: "global" } }]);
  get("workflows-tab-mine").click();
  await tick();
  assert.deepEqual(calls, [{ method: "workflows_list", params: { scope: "global" } }]);
  assert.equal(get("workflows-advanced").hidden, true);
  create.click();
  assert.match(panel.querySelector("dialog").textContent, /Global/);
  assert.doesNotMatch(panel.querySelector("dialog").textContent, /Save in/);
});

const globalRef = { ...ref, scope: "global" };
const enabled = { ...row, ...globalRef };
const project = "D:\\Projects\\目录 A";
const receipt = { tree_id: "6".repeat(32), run_id: "7".repeat(32) };
const readRun = ["core", "workflows"];
const trusted = { detail: 1, isTrusted: true };
const dialog = () => document.body.querySelector("dialog");
const inline = () => document.getElementById("workflow-launch").querySelector(".inline-start");
const start = "Start task →";
function task(text) {
  const input = inline().querySelector("textarea");
  input.value = text;
  input.oninput();
  return input;
}
async function overview(workspace = "", grants = readRun) {
  const context = setup(workspace, [...grants]);
  const { env, session, starts, get } = context;
  const home = createWorkflowHome(session, starts, () => { session.selectedTree = ""; });
  const runs = createWorkflowRuns(session, id => env.followed.push(id), () => {});
  env.changed = () => home.update(true);
  env.page = () => ({ workflows: [enabled], truncated: false });
  env.saved = () => ({ scope: "global", revision, workflow: graph() });
  env.submit = () => receipt;
  const screen = get("workflow-launch");
  home.update(true);
  await tick();
  const run = async () => {
    await home.reload();
    await tick();
    return inline();
  };
  return { ...context, home, runs, run, screen, selector: screen.querySelector("select") };
}

test("global chain selector skips archived pages, keeps raw IDs and preflights only the selected chain", async () => {
  const { env, home, screen, calls, writes, selector } = await overview(globalPath);
  calls.length = 0;
  const broken = { ...enabled, workflow_id: "🪐", diagnostic: { field: "profile_ref", reason: "profile_conflict" } };
  env.page = ({ after_id }) => after_id === " !"
    ? { workflows: [enabled], truncated: true, next_after_id: enabled.workflow_id }
    : after_id ? { workflows: [broken], truncated: false }
      : { workflows: [{ ...enabled, workflow_id: " !", state: "archived" }], truncated: true, next_after_id: " !" };
  await home.reload();
  await tick();
  assert.ok(screen.textContent.includes(globalPath));
  const [saved, presets] = selector.querySelectorAll("optgroup");
  assert.deepEqual(saved.children.map(n => n.value), [enabled, broken].map(row => "global/" + row.workflow_id));
  assert.equal(presets.children.length, 6);
  assert.equal(selector.value, saved.children[0].value);
  assert.match(screen.textContent, /Local preflight/);
  selector.value = saved.children[1].value;
  selector.onchange();
  assert.match(screen.textContent, /invalid or overridden/);
  assert.equal(button(screen, start), undefined);
  assert.deepEqual(calls.filter(c => c.method === "workflows_list"), [undefined, " !", enabled.workflow_id].map(id => ({
    method: "workflows_list", params: id ? { scope: "global", after_id: id } : { scope: "global" },
  })));
  assert.deepEqual(calls.filter(c => c.method === "workflow_get").map(c => c.params.workflow_id), [enabled.workflow_id]);
  assert.deepEqual(writes, []);
  assert.deepEqual(env.opened, []);
});

test("an inaccessible, failed, stalled or empty catalog stays separate from the runs list", async () => {
  const { ack, env, calls, home, runs, screen, selector, get } = await overview(project, ["core"]);
  const history = get("workflow-history");
  await runs.reload();
  assert.match(screen.textContent, /cannot start an automation/);
  assert.match(history.textContent, /Workflow progress unavailable/);
  assert.ok(!calls.some(c => c.method === "workflows_list"));
  ack.capabilities.push("workflows");
  for (const page of [() => Promise.reject({ code: "storage_error" }),
    () => ({ workflows: [enabled], truncated: true, next_after_id: enabled.workflow_id })]) {
    env.page = page;
    await Promise.all([home.reload(), runs.reload()]);
    assert.match(screen.textContent, /Could not load chains/);
    assert.ok(selector.disabled);
    assert.match(history.textContent, /No automations yet/);
  }
  env.page = () => empty;
  await home.reload();
  assert.equal(selector.querySelectorAll("optgroup")[0].children.length, 0);
  assert.equal(selector.querySelectorAll("optgroup")[1].children.length, 6);
  assert.match(history.textContent, /No automations yet/);
  env.runs = () => Promise.reject({ code: "storage_error" });
  env.page = () => ({ workflows: [enabled], truncated: false });
  await Promise.all([home.reload(), runs.reload()]);
  assert.ok(!selector.disabled);
  assert.match(history.textContent, /Could not read runs/);
  assert.ok(calls.filter(c => c.method === "workflows_list" || c.method === "list_workflow_runs")
    .every(c => c.params.workspace === project && !c.params.scope));
});

test("opening a global task is read-only until the explicit create action, then uses one manual launch and one ticket", async () => {
  const { env, calls, writes, starts, session, screen, selector } = await overview();
  assert.ok(screen.textContent.includes(globalPath));
  assert.ok(selector.disabled);
  assert.equal(button(screen, start), undefined);
  assert.ok(!calls.some(c => c.method === "workflow_get"));
  const create = button(screen, "Create and use this folder");
  create.click();
  assert.equal(env.exists, false);
  create.onclick(trusted);
  create.onclick(trusted);
  await tick();
  assert.equal(session.workspace, globalPath);
  assert.deepEqual(env.opened, [globalPath]);
  assert.equal(calls.filter(c => c.params?.action === "prepare").length, 1);
  assert.deepEqual(calls.filter(c => c.method === "workflow_get").map(c => c.params),
    [{ workspace: globalPath, workflow_id: enabled.workflow_id }]);
  assert.ok(calls.filter(c => c.method === "workflows_list").every(c => c.params.scope === "global" && !c.params.workspace));
  const form = inline();
  assert.match(form.textContent, /Local preflight/);
  assert.deepEqual(calls.filter(c => c.method === "workflow_preflight").map(c => c.params.workflow_ref), [globalRef]);
  const input = task("Run this");
  const key = { target: input, key: "Enter", ctrlKey: true, preventDefault() {} };
  form.onkeydown({ ...key, isComposing: true });
  form.onkeydown({ ...key, repeat: true });
  assert.ok(!calls.some(c => c.method === "workflow_start"));
  form.onkeydown(key);
  button(form, start).onclick(trusted);
  await tick();
  assert.equal(calls.filter(c => c.method === "workflow_start").length, 2);
  assert.equal(writes.length, 1);
  assert.deepEqual(writes[0].params, { workspace: globalPath, workflow_ref: globalRef, input: "Run this", prompt_language: "en" });
  assert.deepEqual(env.followed, [receipt.tree_id]);
  const original = starts.direct.draftFor(globalPath, globalRef);
  assert.equal(original.input, "");
  assert.equal(original.receipts[0].run_id, receipt.run_id);
});

test("project selection requires a trusted click, ignores cancellation and late A-B-A results, and never reopens the same target", async () => {
  const { env, screen, session, calls, home } = await overview(project);
  const pick = () => button(screen, "Choose project…");
  pick().click();
  assert.ok(!calls.some(c => c.method === "pick_workspace"));
  pick().onclick(trusted);
  await tick();
  env.pick = () => project;
  pick().onclick(trusted);
  await tick();
  env.pick = () => project.replaceAll("\\", "/") + "/";
  pick().onclick(trusted);
  await tick();
  const late = Promise.withResolvers();
  env.pick = () => late.promise;
  pick().onclick(trusted);
  pick().onclick(trusted);
  for (const workspace of ["C:\\Other", project]) {
    session.generation++;
    session.workspace = workspace;
    await home.reload();
  }
  late.resolve("C:\\Late");
  await tick();
  assert.equal(calls.filter(c => c.method === "pick_workspace").length, 4);
  assert.deepEqual(env.opened, []);
  button(screen, "Switch to global").onclick(trusted);
  button(screen, "Cancel").click();
  assert.equal(env.exists, false);
  assert.equal(session.workspace, project);
});

test("an alternate spelling of the global folder stays global without reopening or rewriting the launch path", async () => {
  const path = globalPath.replaceAll("\\", "/") + "/";
  const { env, screen, calls, writes, session } = await overview(path);
  button(screen, "Create and use this folder").onclick(trusted);
  await tick();
  assert.equal(button(screen, "Create and use this folder"), undefined);
  assert.deepEqual(env.opened, []);
  assert.equal(session.workspace, path);
  assert.deepEqual(calls.filter(c => c.method === "workflows_list").map(c => c.params), [{ scope: "global" }, { scope: "global" }]);
  const form = inline();
  task("Run here");
  button(form, start).click();
  await tick();
  assert.equal(calls.find(c => c.method === "workflow_get").params.workspace, path);
  assert.deepEqual(writes.map(w => w.params.workspace), [path]);
});

test("a missing or refused global directory never falls back to a project or submits the old preflight", async () => {
  const { env, home, screen, calls, starts } = await overview();
  const folder = env.folder;
  env.folder = action => action === "prepare" ? Promise.reject({ code: "denied" }) : folder(action);
  button(screen, "Create and use this folder").onclick(trusted);
  await tick();
  assert.match(screen.textContent, /global folder is unavailable/);
  assert.deepEqual(env.opened, []);
  env.exists = true;
  await home.reload();
  button(screen, "Use this folder").onclick(trusted);
  await tick();
  const form = inline();
  task("Preserve");
  env.exists = false;
  button(form, start).click();
  await tick();
  assert.match(form.textContent, /invalid_workspace/);
  assert.deepEqual(env.opened, [globalPath]);
  assert.equal(starts.direct.draftFor(globalPath, globalRef).input, "Preserve");
  assert.ok(!calls.some(c => c.method === "workflow_start"));
});

test("folder changes recheck the remembered chain and preserve separate project and global drafts", async () => {
  const { env, home, screen, selector, calls, starts, writes } = await overview(project);
  env.exists = true;
  await home.reload();
  await tick();
  calls.length = 0;
  task("Keep A");
  button(screen, "Switch to global").onclick(trusted);
  await tick();
  assert.equal(inline().querySelector("textarea").value, "");
  task("Global task");
  env.pick = () => project;
  button(screen, "Choose project…").onclick(trusted);
  await tick();
  assert.equal(inline().querySelector("textarea").value, "Keep A");
  assert.equal(starts.direct.draftFor(globalPath, globalRef).input, "Global task");
  assert.deepEqual(calls.filter(c => c.method === "workflow_get").map(c => c.params.workspace), [globalPath, project]);
  assert.equal(writes.length, 0);
  env.page = ({ scope }) => ({ workflows: [scope === "global" ? enabled : row], truncated: false });
  env.saved = ({ workspace }) => ({ scope: workspace === globalPath ? "global" : row.scope, revision, workflow: graph() });
  await home.reload();
  assert.match(screen.textContent, /Chain unavailable/);
  assert.equal(selector.value, "");
  assert.equal(button(screen, start), undefined);
  selector.value = "workspace/" + row.workflow_id;
  selector.onchange();
  await tick();
  const scoped = task("Workspace");
  env.pick = () => project.replaceAll("\\", "/") + "\\";
  button(screen, "Choose project…").onclick(trusted);
  await tick();
  assert.ok(inline().querySelector("textarea") === scoped);
  button(screen, "Switch to global").onclick(trusted);
  await tick();
  assert.equal(selector.value, "global/" + globalRef.workflow_id);
  assert.equal(inline().querySelector("textarea").value, "Global task");
  assert.equal(starts.direct.draftFor(project, ref).input, "Workspace");
  assert.equal(calls.filter(c => c.method === "workflow_get").length, 4);
});

test("drafts and preset writes share UNC separator rules without merging directory names, IDs or scopes", async () => {
  const { presetLockKey } = await source("workflow-presets");
  const { direct } = setup().starts;
  const first = "//server/share/Project", same = "\\\\server\\share\\Project\\", other = "//server/share/project";
  const draft = direct.draftFor(first, ref);
  assert.equal(direct.draftFor(same, ref), draft);
  assert.notEqual(direct.draftFor(other, ref), draft);
  assert.notEqual(direct.draftFor(same, globalRef), draft);
  assert.notEqual(direct.draftFor(same, { ...ref, workflow_id: ref.workflow_id.trim() }), draft);
  assert.notEqual(direct.draftFor(same, { ...ref, revision: "b".repeat(64) }), draft);
  for (const kind of ["profile", "workflow"]) {
    const key = (path, scope) => presetLockKey(path, scope, kind, "a/b");
    for (const scope of ["workspace", "project"]) {
      assert.equal(key(first, scope), key(same, scope));
      assert.notEqual(key(first, scope), key(other, scope));
    }
    assert.equal(key(first, "global"), key(other, "global"));
  }
});

test("a late home receipt survives drive letter and separator changes without following a new view", async () => {
  const first = "d:/Projects/A", reopened = "D:\\Projects\\A\\", other = "D:\\Projects\\B";
  const { env, starts, run, writes } = await overview(first);
  const pending = Promise.withResolvers();
  env.submit = () => pending.promise;
  const form = await run();
  task("Original");
  button(form, start).click();
  await tick();
  starts.targets.use(other);
  await tick();
  assert.ok(starts.records.hidden);
  const second = await run();
  assert.equal(second.querySelector("textarea").value, "");
  task("Another project");
  assert.ok(!button(second, start).disabled);
  starts.targets.use(reopened);
  await tick();
  const resumed = await run();
  assert.equal(resumed.querySelector("textarea").value, "Original");
  assert.ok(button(resumed, start).disabled);
  task("Later edit");
  pending.resolve(receipt);
  await tick();
  assert.deepEqual(env.followed, []);
  assert.ok(inline() === resumed);
  assert.equal(resumed.querySelector("textarea").value, "Later edit");
  assert.deepEqual(writes.map(w => w.params.workspace), [first]);
  starts.records.click();
  assert.ok(dialog().textContent.includes(receipt.tree_id));
  assert.equal(dialog().querySelector("textarea").value, "Later edit");
  dialog().close();
  assert.equal(starts.direct.draftFor(other, globalRef).input, "Another project");
  assert.equal(starts.direct.draftFor(other, globalRef).receipts.length, 0);
  env.prepare = () => "d".repeat(32);
  env.submit = () => ({ tree_id: "8".repeat(32), run_id: "9".repeat(32) });
  button(await run(), start).click();
  await tick();
  assert.equal(writes[1].params.workspace, reopened);
  assert.equal(writes[1].params.input, "Later edit");
});

test("returning from Chains refreshes the console and losing access invalidates a pending open", async () => {
  const { createWorkbench } = await source("workbench");
  const { get, env, writes, ack, calls } = setup(project, [...readRun], createWorkbench);
  get("open-workflows").click();
  await tick();
  const home = get("workflow-launch");
  const selector = home.querySelector("select");
  const saved = () => selector.querySelectorAll("optgroup")[0].children;
  assert.equal(saved().length, 0);
  get("manage-workflows").click();
  await tick();
  assert.ok(home.hidden);
  env.page = () => ({ workflows: [enabled], truncated: false });
  env.saved = () => ({ scope: "global", revision, workflow: graph() });
  get("show-runs").click();
  await tick();
  assert.equal(saved().length, 1);
  selector.value = "global/" + enabled.workflow_id;
  selector.onchange();
  await tick();
  assert.match(home.textContent, /Local preflight/);
  const folder = Promise.withResolvers();
  const original = env.folder;
  env.folder = () => folder.promise;
  button(home, "Refresh").click();
  ack.capabilities = ["core"];
  folder.resolve(original("preview"));
  await tick();
  assert.ok(selector.disabled);
  assert.equal(button(home, start), undefined);
  assert.equal(calls.filter(c => c.method === "workflow_get").length, 1);
  env.folder = original;
  ack.capabilities = [...readRun];
  get("manage-workflows").click();
  env.page = () => empty;
  get("show-runs").click();
  await tick();
  assert.equal(saved().length, 0);
  assert.equal(button(home, start), undefined);
  assert.equal(writes.length, 0);
});

test("a seed change while reserving a ticket invalidates the original task without starting it", async () => {
  const { env, ack, calls, writes, starts, run } = await overview(project, [...readRun, "media"]);
  const media = { media_id: "1".repeat(32), bytes: 12, sha256: "e".repeat(64), mime: "image/png" };
  env.stat = () => ({ ...media, workspace_key: revision, state: "staged" });
  const saved = env.saved();
  saved.workflow.nodes[0].outputs = [{ port_id: "picture", modality: "image", type_id: "seed" }];
  env.saved = () => saved;
  const original = project.replaceAll("\\", "/") + "/";
  const draft = starts.direct.draftFor(original, globalRef);
  draft.attachment = { instance: ack.instance_id, file: { name: "sample.png", size: media.bytes, type: media.mime },
    staged: { scope: { workspace: original }, receipt: media } };
  const pending = Promise.withResolvers();
  env.prepare = () => pending.promise;
  const form = await run();
  task("Inspect");
  button(form, start).click();
  await tick();
  assert.deepEqual(calls.slice(-2).map(c => c.method), ["media_stat", "workflow_start"]);
  assert.equal(calls.at(-2).params.workspace, original);
  const remove = form.querySelector(".image-remove");
  assert.equal(remove.getAttribute("aria-label"), "Remove attachment · 1 · sample.png");
  assert.ok(remove.disabled);
  remove.click();
  assert.equal(draft.attachment.file.name, "sample.png");
  // The picker is locked, but the ticket guard must independently reject a changed shared draft.
  const replacement = { ...draft.attachment, file: { ...draft.attachment.file, name: "replacement.png" } };
  draft.attachment = replacement;
  pending.resolve("e".repeat(32));
  await tick();
  assert.equal(writes.length, 0);
  assert.equal(draft.input, "Inspect");
  assert.equal(draft.attachment, replacement);
  assert.equal(draft.failure.code, "write_not_submitted");
  const current = form.querySelector(".image-remove");
  assert.equal(current.getAttribute("aria-label"), "Remove attachment · 1 · replacement.png");
  assert.equal(current.disabled, false);
  current.click();
  assert.equal(draft.attachment, undefined);
});

test("overrides, role conflicts, changed revisions, preset write locks and incomplete preflights cannot launch from home", async () => {
  const { env, screen, starts, home, calls, run } = await overview(project, readRun);
  const diagnostic = { node_id: "star", field: "profile_ref", reason: "profile_conflict" };
  env.page = () => ({ workflows: [{ ...enabled, diagnostic }], truncated: false });
  await home.reload();
  assert.equal(button(screen, start), undefined);
  assert.match(screen.textContent, /invalid or overridden/);
  env.page = () => ({ workflows: [enabled], truncated: false });
  calls.length = 0;
  const saved = env.saved();
  for (const extra of [{ scope: "project" }, { revision: "2".repeat(64) }, { diagnostic },
    { workflow: { ...graph(), state: "archived" } }]) {
    env.saved = () => ({ ...saved, ...extra });
    const form = await run();
    task("Job");
    assert.match(form.textContent, /workflow_conflict/);
    assert.ok(button(form, start).disabled);
  }
  env.saved = () => saved;
  const { presetLockKey } = await source("workflow-presets");
  for (const [kind, id] of [["workflow", ref.workflow_id], ["profile", "planet"]]) {
    starts.direct.locks.set(presetLockKey("other", "global", kind, id), {});
    const form = await run();
    assert.match(form.textContent, /pending preset write/);
    assert.ok(button(form, start).disabled);
    starts.direct.locks.clear();
  }
  assert.ok(!calls.some(c => c.method === "workflow_preflight"));
  const star = { node_id: "star", state: "allowed", driver: "native", reason: "supported" };
  for (const nodes of [[star], [star, star], [star, { ...star, node_id: "planet", state: "blocked", reason: "worktree_invalid_repository" }]]) {
    env.preflight = () => ({ workflow_ref: globalRef, basis: "running", nodes });
    const form = await run();
    assert.match(form.textContent, /protocol_error|worktree_invalid_repository/);
    assert.ok(button(form, start).disabled);
  }
  assert.ok(!calls.some(c => c.method === "workflow_start"));
});

test("a lost ticket response, editing back, a changed ACK and a deleted tree cannot cause an automatic replay", async () => {
  for (const change of ["edit", "rights", "ack", "delete", "lost", "removed", "late"]) {
    const { env, ack, session, starts, writes, run, panel, screen } = await overview(project, readRun);
    env.preflight = () => ({ workflow_ref: globalRef, basis: "running", nodes: [
      { node_id: "star", state: "allowed", driver: "native", reason: "supported" },
      { node_id: "planet", state: "conditional", driver: "native", reason: "parent_call_required" },
    ] });
    const form = await run();
    assert.match(form.textContent, /parent_call_required/);
    task("Keep me");
    const pending = Promise.withResolvers();
    const waiting = ["lost", "removed", "late"].includes(change);
    if (waiting) env.submit = () => pending.promise;
    else env.prepare = () => pending.promise;
    const send = button(form, start);
    send.click();
    send.onclick(trusted);
    await tick();
    if (change === "edit") { task("Other"); task("Keep me"); }
    if (change === "rights") ack.capabilities = ["core"];
    if (change === "ack") session.connection.negotiated = { ...ack };
    if (change === "delete") session.deleteBlocked = true;
    if (change === "removed") session.isRemoved = () => true;
    if (change === "late") {
      task("New draft");
      session.generation += 2;
      starts.update();
    }
    if (change === "lost") {
      session.workspace = project.replaceAll("\\", "/") + "/";
      session.generation++;
      starts.update();
      pending.reject(new Error("disconnected"));
    } else pending.resolve(waiting ? receipt : "f".repeat(32));
    await tick();
    assert.equal(writes.length, Number(waiting), change);
    assert.deepEqual(env.followed, [], change);
    const draft = starts.direct.draftFor(project, globalRef);
    assert.equal(draft.input, change === "late" ? "New draft" : change === "removed" ? "" : "Keep me", change);
    assert.equal(draft.receipts.length, Number(change === "late"), change);
    if (change !== "lost") continue;
    assert.equal(starts.direct.locked(draft), true);
    assert.equal(draft.failure.request_id, "c".repeat(32));
    assert.equal(starts.records.hidden, false);
    assert.equal(starts.records.textContent, "Verify workflow launch");
    starts.mount({ ref: globalRef, saved: env.saved(), workspace: session.workspace, current: () => true, effective: env.saved },
      panel, () => 0, () => {});
    button(panel, "Use this chain →").click();
    await tick();
    assert.ok(button(screen, start).disabled);
    assert.equal(panel.querySelector("dialog"), undefined);
    starts.records.click();
    assert.ok(dialog().textContent.includes(draft.failure.request_id));
    button(dialog(), "I checked the original project or another client · Unlock launch").click();
    assert.equal(starts.direct.locked(draft), false);
    assert.equal(draft.input, "Keep me");
    assert.equal(writes.length, 1);
  }
});

test("only a confirmed empty first effective page selects presets, keyboard can stay on the empty catalog", async () => {
  const { ui, host, mine, presets, get, env } = setup();
  ui.open();
  await tick();
  assert.equal(presets.attrs["aria-selected"], "true");
  assert.equal(document.activeElement, presets);
  presets.onkeydown({ key: "ArrowRight", preventDefault() {} });
  await tick();
  assert.equal(mine.tabIndex, 0);
  assert.equal(host.hidden, true);
  assert.match(get("workflows-list").textContent, /No workflows/);
  for (const page of [() => Promise.reject({ code: "storage_error" }), () => ({ workflows: [] }),
    () => ({ workflows: [], truncated: true, next_after_id: "a" })]) {
    ui.dismiss();
    env.page = page;
    ui.open();
    await tick();
    assert.equal(host.hidden, true);
    assert.match(get("workflows-page").textContent, /Could not load|Page 1/);
  }
});

test("leaving a dirty preset asks the same owner before switching tabs, creating or closing", async () => {
  const { env, ui, host, mine, create, panel, writes } = setup("A", ["core", "workflows", "profiles"]);
  env.roles = () => ({ profiles: [], truncated: false });
  ui.open("presets");
  await tick();
  const task = host.querySelector("textarea");
  task.value = "Keep this draft";
  task.oninput();
  for (const leave of [() => mine.click(), () => create.click(), () => assert.equal(ui.dismiss(), false)]) {
    leave();
    assert.equal(panel.hidden, false);
    assert.equal(host.hidden, false);
    assert.equal(panel.querySelector("dialog"), undefined);
    button(host, "Keep editing").click();
    assert.equal(host.querySelector("textarea").value, task.value);
  }
  mine.click();
  button(host, "Discard draft").click();
  await tick();
  assert.equal(host.hidden, true);
  assert.deepEqual(writes, []);
});

test("a suspended preset survives switching Stars tabs and reconnecting without resubmitting", async () => {
  const { createWorkbench } = await source("workbench");
  const { ui, get, panel, host, env, ack, session, writes, calls } = setup("A",
    ["core", "workflows", "profiles"], createWorkbench);
  const catalog = get("catalog");
  const receipt = Promise.withResolvers();
  env.roles = () => ({ profiles: [], truncated: false });
  env.saved = () => { throw { code: "not_found" }; };
  env.save = ticket => receipt.promise.then(() => { throw { code: "run_unresolved", request_id: ticket }; });
  get("open-workflows").click();
  get("manage-workflows").click();
  await tick();
  assert.equal(catalog.dataset.view, "chains");
  const task = host.querySelector("textarea");
  task.value = "Only for project A";
  task.oninput();
  button(host, "Enable only").click();
  await tick();
  assert.equal(writes.length, 1);
  session.connection = { status: "disconnected" };
  ui.update();
  get("show-runs").click();
  assert.equal(catalog.hidden, true);
  assert.equal(host.querySelector("textarea"), undefined);
  receipt.resolve();
  await tick();
  get("manage-workflows").click();
  assert.match(host.textContent, /Reconnect/);
  assert.equal(button(host, "Discard draft"), undefined);
  button(host, "Hide for now").click();
  assert.ok(document.activeElement === button(panel, "View action"));
  assert.equal(host.hidden, true);
  get("show-runs").click();
  assert.equal(catalog.hidden, true);
  session.connection = { status: "connected", negotiated: { ...ack, instance_id: "e".repeat(32) } };
  const before = calls.length;
  ui.update();
  await tick();
  get("manage-workflows").click();
  await tick();
  assert.equal(catalog.hidden, false);
  assert.equal(host.hidden, true);
  assert.match(panel.textContent, /pending verification/);
  button(panel, "View action").click();
  assert.equal(host.querySelector("textarea").value, task.value);
  assert.ok(host.textContent.includes("d".repeat(32)));
  get("show-runs").click();
  get("manage-workflows").click();
  assert.equal(host.querySelector("textarea").value, task.value);
  assert.ok(calls.slice(before).some(call => call.method === "list_workflow_runs"));
  assert.ok(!calls.slice(before).some(call => call.method.endsWith("_save") || call.method === "workflow_start"));
  button(host, "Reload original target").click();
  await tick();
  assert.match(host.textContent, /Outcome unknown.*Original scope.*Absent.*Effective now.*Absent/);
  button(host, "Verified current files").click();
  button(host, "Keep draft and review").click();
  await tick();
  assert.equal(host.querySelector("textarea").value, task.value);
  assert.equal(button(host, "Enable only").disabled, false);
  assert.equal(writes.length, 1);
});

test("a late empty page cannot displace an explicit selection or a new project generation", async () => {
  const { env, ui, host, session, list, mine } = setup();
  const first = Promise.withResolvers(), second = Promise.withResolvers();
  env.page = () => first.promise;
  ui.open();
  mine.click();
  first.resolve(empty);
  await tick();
  assert.equal(host.hidden, true);
  ui.dismiss();
  env.page = () => second.promise;
  ui.open();
  env.page = () => ({ workflows: [row], truncated: false });
  for (const workspace of ["B", "A"]) {
    session.workspace = workspace;
    session.generation++;
    ui.update();
  }
  second.resolve(empty);
  await tick();
  assert.match(list.textContent, /Test/);
  assert.equal(host.hidden, true);
});

for (const edit of ["rename", "layout"]) test(edit + " without a lower-scope workflow saves once directly with the original revision, scope and source", async () => {
  const { ui, list, panel, env, writes, calls } = setup();
  env.page = () => ({ workflows: [row], truncated: false });
  env.saved = ({ scope }) => {
    if (scope === "global") throw { code: "not_found" };
    return { scope: ref.scope, revision, workflow: { ...graph(), workflow_preset: "review" } };
  };
  ui.open();
  await tick();
  list.querySelector("button").click();
  await tick();
  assert.equal(ui.scope, undefined);
  button(panel, "Edit").click();
  const editor = panel.querySelector("dialog");
  assert.doesNotMatch(editor.textContent, /Save in/);
  const expected = { ...graph(), workflow_preset: "review" };
  if (edit === "rename") {
    const name = editor.querySelector("textarea");
    name.value = expected.display_name = "Renamed";
    name.oninput();
  } else {
    editor.querySelector(".workflow-card").onkeydown({ key: "ArrowRight", shiftKey: true, preventDefault() {} });
    expected.nodes[0].layout = { x: 1, y: 0 };
  }
  const save = button(editor, "Save");
  save.click();
  save.click();
  await tick();
  assert.equal(button(editor, "Confirm · Save"), undefined);
  assert.deepEqual(writes, [{ method: "workflow_save", params: { workspace: "A", scope: ref.scope, workflow_id: ref.workflow_id,
    expected_revision: revision, workflow: expected } }]);
  assert.deepEqual(calls.filter(x => x.method === "workflow_get").map(x => x.params.scope), [undefined, undefined, "global", "workspace", undefined]);
});

test("physical archive recovery keeps the selected revision and stops at a revoked ticket", async () => {
  const { ui, list, panel, env, writes, get, session, ack } = setup();
  env.page = ({ scope }) => scope ? { workflows: [{ ...row, state: "archived" }], truncated: false } : Promise.reject({ code: "workflow_invalid" });
  env.saved = () => ({ scope: ref.scope, revision, workflow: { ...graph(), state: "archived" } });
  ui.open();
  await tick();
  const filter = get("workflows-filter");
  filter.value = "workspace";
  filter.onchange();
  await tick();
  list.querySelector("button").click();
  await tick();
  button(panel, "Restore…").click();
  const editor = panel.querySelector("dialog");
  assert.ok(editor.textContent.includes(revision));
  const ticket = Promise.withResolvers();
  env.prepare = () => ticket.promise;
  button(editor, "Confirm · Restore").click();
  session.connection = { status: "connected", negotiated: { ...ack, capabilities: ["core"] } };
  ui.update();
  ticket.resolve("c".repeat(32));
  await tick();
  assert.deepEqual(writes, []);
  assert.equal(get("workflows-create").hidden, true);
  assert.equal(ui.selected, undefined);
});

test("retaining a conflicted edit takes only the updated physical revision and source, including an absent source", async () => {
  for (const [before, after] of [[{}, { workflow_preset: "quick" }], [{ workflow_preset: "quick" }, { workflow_preset: "docs" }],
    [{ workflow_preset: "docs" }, {}]]) {
    const { ui, env, list, panel, writes } = setup();
    const latest = "e".repeat(64);
    env.page = () => ({ workflows: [row], truncated: false });
    env.saved = ({ scope }) => scope
      ? { scope, revision: latest, workflow: { ...graph(), ...after, display_name: "External" } }
      : { scope: ref.scope, revision, workflow: { ...graph(), ...before } };
    env.conflict = true;
    ui.open();
    await tick();
    list.querySelector("button").click();
    await tick();
    button(panel, "Edit").click();
    const editor = panel.querySelector("dialog");
    const name = editor.querySelector("textarea");
    name.value = "My changes";
    name.oninput();
    button(editor, "Save").click();
    await tick();
    assert.equal(writes.length, 0);
    assert.match(editor.textContent, /may override a lower-scope workflow/);
    const confirm = button(editor, "Confirm · Save");
    confirm.click();
    confirm.click();
    await tick();
    assert.equal(writes.length, 1);
    button(editor, "Reload original target").click();
    await tick();
    button(editor, "Keep draft and edit this version").click();
    assert.equal(writes.length, 1);
    button(editor, "Save").click();
    assert.equal(writes.length, 1);
    button(editor, "Confirm · Save").click();
    await tick();
    assert.equal(writes.length, 2);
    assert.deepEqual(writes[1].params, { workspace: "A", scope: ref.scope, workflow_id: ref.workflow_id,
      expected_revision: latest, workflow: { ...graph(), ...after, display_name: "My changes" } });
  }
});

test("archived and overridden versions remain reachable from the advanced filter", async () => {
  for (const state of ["archived", "active"]) {
    const { ui, env, list, panel, writes, get } = setup();
    env.page = ({ scope }) => scope ? { workflows: [{ ...row, state, ...(state === "active" && { shadowed_by: "project" }) }],
      truncated: false } : empty;
    env.saved = () => ({ scope: ref.scope, revision, workflow: { ...graph(), state } });
    ui.open();
    await tick();
    get("workflows-tab-mine").click();
    const filter = get("workflows-filter");
    filter.value = ref.scope;
    filter.onchange();
    await tick();
    list.querySelector("button").click();
    await tick();
    const action = state === "active" ? "Archive" : "Restore";
    assert.equal(button(panel, "Use this chain →"), undefined);
    button(panel, action + "…").click();
    button(panel.querySelector("dialog"), "Confirm · " + action).click();
    await tick();
    assert.deepEqual(writes, [{ method: state === "active" ? "workflow_archive" : "workflow_save",
      params: { workspace: "A", scope: ref.scope, workflow_id: ref.workflow_id, expected_revision: revision,
        ...(state === "archived" && { workflow: graph() }) } }]);
  }
});

test("changing a blank draft's scope preserves fields, rechecks role winners and ignores stale checks", async () => {
  const { session, env, ui, panel, create, get } = setup("A", ["core", "workflows", "profiles"]);
  env.page = () => ({ workflows: [row], truncated: false });
  ui.open();
  get("workflows-filter").value = "workspace";
  get("workflows-filter").onchange();
  create.click();
  const dialog = panel.querySelector("dialog");
  const choice = dialog.querySelectorAll("label").find(n => n.textContent.startsWith("Save in")).querySelector("select");
  assert.equal(choice.value, "global");
  const name = dialog.querySelector("textarea");
  name.value = "Keep";
  name.oninput();
  choice.value = "project";
  choice.onchange();
  assert.equal(name.value, "Keep");
  assert.equal(dialog.querySelector(".workflow-edit-note").hidden, false);
  assert.match(dialog.querySelector("header").textContent, /Project/);
  const draft = createWorkflowDraft("global");
  assert.deepEqual(draft.graph.limits, { default_node_retries: 2, max_reworks_per_edge: 4, max_total_attempts: 128 });
  const editor = createWorkflowGraphEditor(draft, session, () => true);
  dialog.append(editor.fields);
  Object.assign(draft.graph, graph());
  const first = Promise.withResolvers();
  const roles = graph().nodes.map(node => ({ ...node.profile_ref, state: "active" }));
  env.roles = ({ scope }) => scope === "project" ? first.promise : { profiles: scope === "global" ? roles : [], truncated: false };
  draft.setScope("project");
  assert.equal(editor.read(), undefined);
  draft.setScope("global");
  await tick();
  first.resolve({ profiles: [{ ...roles[0], scope: "project" }], truncated: false });
  await tick();
  assert.deepEqual(editor.read(), graph());
  draft.setScope("project");
  await tick();
  assert.equal(editor.read(), undefined);
  assert.deepEqual(draft.graph, graph());
  assert.match(editor.fields.querySelector(".workflow-graph-problem").textContent, /overridden/);
});

function blocked() {
  const ctx = setup();
  const { session, ack } = ctx;
  session.selectedTree = "d".repeat(32);
  const pending = { kind: "needs_decision", reason: "node_retries_exhausted", node_id: "planet",
    pending_id: "a".repeat(32), run_id: "e".repeat(32), actions: ["amend", "terminate"] };
  const view = { workspace: session.workspace, tree_id: session.selectedTree, instance_id: ack.instance_id,
    state_seq: "50", pending, graph: { ...graph(), profiles: [] }, state: { total_attempts: 7, remaining_attempts: 1 },
    nodes: new Map([["planet", { node_id: "planet", retries: 2, remaining_retries: 0, status: "failed", admission_seq: "49" }]]),
    edges: new Map() };
  const controls = createWorkflowControls(session);
  let refreshed = 0;
  const sync = () => controls.update(view, () => refreshed++);
  sync();
  return { ...ctx, view, controls, sync, refreshed: () => refreshed };
}

test("the retry shortcut reserves one decision, raises both absolute limits and locks the accepted pending ID", async () => {
  const { controls, view, calls, writes, sync, refreshed } = blocked();
  const retry = button(controls.shortcuts, "Add 1 retry for planet and continue (also raise the total limit to 9)");
  const send = retry.onclick;
  retry.click();
  send({ detail: 1 });
  await tick();
  assert.equal(calls.filter(call => call.method === "workflow_decide").length, 2);
  assert.equal(writes.length, 1);
  const { params } = writes[0];
  assert.equal(params.action, "amend");
  assert.deepEqual(params.args, { max_retries: { planet: 3 }, max_total_attempts: 9 });
  assert.equal(params.pending_id, view.pending.pending_id);
  assert.equal(params.expected_state_seq, view.state_seq);
  assert.equal(params.tree_id, view.tree_id);
  assert.equal(params.workspace, view.workspace);
  assert.equal(refreshed(), 1);
  sync();
  assert.equal(controls.shortcuts.disabled, true);
  controls.shortcuts.querySelector("button").click();
  assert.equal(writes.length, 1);
});

test("retry shortcuts reject stale tickets, refresh conflicts and never resend uncertain decisions", async () => {
  const stale = blocked();
  stale.env.prepare = () => { stale.view.state_seq = "51"; return "a".repeat(32); };
  stale.controls.shortcuts.querySelector("button").click();
  await tick();
  assert.equal(stale.writes.length, 0);
  for (const code of ["workflow_decision_conflict", "run_unresolved"]) {
    const ctx = blocked();
    ctx.env.decide = request_id => { throw { code, request_id }; };
    ctx.controls.shortcuts.querySelector("button").click();
    await tick();
    assert.equal(ctx.refreshed(), code === "workflow_decision_conflict" ? 1 : 0);
    assert.equal(ctx.controls.shortcuts.disabled, true);
    ctx.controls.shortcuts.querySelector("button").click();
    assert.equal(ctx.writes.length, 1);
  }
});

test("recovery respects frozen rework limits, hard caps and allowed actions", () => {
  const { view, controls, sync } = blocked();
  const recover = () => budgetRecovery(view, view.pending);
  view.state.remaining_attempts = 3;
  view.nodes.get("planet").remaining_retries = 1;
  assert.deepEqual(recover().args, { max_retries: { planet: 4 } });
  view.nodes.get("planet").retries = 7;
  assert.match(recover().notice, /8 retries/);
  view.pending.reason = "reworks_exhausted";
  delete view.pending.node_id;
  view.pending.edge_id = "return";
  view.edges.set("return", { reworks: 1, remaining_reworks: 0 });
  assert.deepEqual(recover().args, { max_reworks: { return: 2 } });
  view.graph.limits.max_reworks_per_edge = 1;
  view.pending.actions = ["terminate"];
  sync();
  assert.match(controls.shortcuts.textContent, /original rework cap/);
  assert.equal(button(controls.shortcuts, "Add 1 rework and continue"), undefined);
  button(controls.shortcuts, "Terminate instance").click();
  assert.equal(controls.element.querySelector("dialog").open, true);
  view.pending.reason = "total_attempts_exhausted";
  assert.equal(recover(), undefined);
  view.pending.actions = ["amend", "terminate"];
  view.state.remaining_attempts = 0;
  assert.deepEqual(recover().args, { max_total_attempts: 23 });
  view.state.total_attempts = 1020;
  assert.deepEqual(recover().args, { max_total_attempts: 1024 });
  view.state.total_attempts = 1024;
  assert.equal(recover().args, undefined);
});

test("a selected planet can raise limits without sending an empty input or model override", async t => {
  const { controls, view, writes } = blocked();
  view.state.remaining_attempts = 3;
  globalThis.HTMLSelectElement = class extends Element {};
  t.after(() => { delete globalThis.HTMLSelectElement; });
  document.createElement = tag => Object.assign(tag === "select" ? new HTMLSelectElement(tag) : new Element(tag),
    { validity: { badInput: false } });
  button(controls.shortcuts, "Adjust parameters").click();
  const field = text => controls.element.querySelectorAll("label").find(n => n.textContent.startsWith(text)).querySelector("select");
  field("Planet retries").value = "3";
  const target = field("Next attempt");
  target.value = "planet";
  target.onchange();
  controls.element.querySelector("fieldset").onchange();
  button(controls.element, "Apply changes and continue").click();
  await tick();
  assert.deepEqual(writes[0].params.args, { max_retries: { planet: 3 } });
});

test("workflow recovery only repeats reads, up to three reconnects and two gap rebuilds", async () => {
  const { WorkflowStream } = await source("workflow-stream");
  const { session } = setup();
  const calls = [];
  let code = "transport_error";
  window.__TAURI_INTERNALS__ = { async invoke(method, args, options) {
    if (options?.headers?.["x-starscode-workflow-open"] === "prepare") return "page";
    calls.push(method);
    throw { code };
  } };
  let failure;
  const stream = new WorkflowStream(session.workspace, "d".repeat(32), (_, phase, error) => {
    if (phase === "failed") failure = error.code;
  });
  stream.connectionChanged(session.connection);
  await tick();
  assert.equal(failure, code);
  assert.deepEqual(calls, Array(4).fill("workflow_view"));
  calls.length = 0;
  code = "cursor_expired";
  stream.refresh(true);
  await tick();
  assert.equal(failure, code);
  assert.deepEqual(calls, Array(3).fill("workflow_view"));
  stream.close();
});
