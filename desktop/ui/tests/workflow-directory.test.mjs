import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { beforeEach, test } from "node:test";
import { source, markup, starsDOM, StarsElement as Element, menuItems, enterKey } from "./test-bundle.mjs";

globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: "en", setTimeout, clearTimeout });
starsDOM();
let createWorkflows, createWorkflowStart, retainedEdits, checkpoint, editConnection;
async function freshWindow() {
  ({ createWorkflows, createWorkflowStart, retainedEdits, checkpoint, editConnection } = await source("workflows",
    'export { createWorkflowStart } from "./workflow-start"; export { retainedEdits, checkpoint, editConnection } from "./edit-queue";'));
}
beforeEach(freshWindow);
const { ThreadSession } = await source("session");
const { allows, supports } = ThreadSession.prototype;
const { createWorkflowHome } = await source("workflow-home");
const { createWorkflowDraft } = await source("workflow-draft");
const { createWorkflowGraphEditor } = await source("workflow-graph-editor");
const { createWorkflowControls } = await source("workflow-controls");
const { budgetRecovery } = await source("workflow-decision");
const tick = () => new Promise(resolve => setImmediate(resolve));
const button = (box, label) => box.querySelectorAll("button").find(node => node.textContent === label);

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
  const { get, panel, catalog, directory, host } = starsDOM();
  const ack = { major: 2, minor: 0, mode: "persistent", instance_id: "b".repeat(32), capabilities };
  const directories = new ThreadSession(assert.fail, assert.fail);
  const session = { allows, supports, projectFor() {}, generation: 1, workspace, selectedTree: "", connection: { status: "connected", negotiated: ack },
    directoryKey: path => directories.directoryKey(path), indexedKey: path => directories.indexedKey(path),
    isRemoved: () => false, markWorkflowTree: id => env.marked.push(id), refreshRoots() {}, loadProjects() {} };
  const calls = [], writes = [];
  const env = { page: () => empty, saved: () => ({ scope: ref.scope, revision, workflow: graph() }),
    preflight: ({ workflow_ref, review_sharing, main_model }) => ({ workflow_ref, basis: "running",
      nodes: [{ node_id: "star", state: "allowed", driver: "native", reason: "supported" },
        { node_id: "planet", state: "conditional", driver: "native", reason: "parent_call_required" }],
      ...(review_sharing && { permission_plan: { digest: revision, share_scope: "d".repeat(64), share_task_reports: false, requires_confirmation: false,
        nodes: ["star", "planet"].map(node_id => ({ node_id, driver: "native", model: main_model ?? "a/default", mode: "agent",
          read_only: "none", permissions: node_id === "star" ? ["task"] : [], added_permissions: [] })) } }) }),
    runs: () => ({ workflow_sessions: [], partial: false }),
    exists: false, opened: [], marked: [], followed: [], pick: () => null,
    projects: () => ({ workspaces: [], partial: false, truncated: false }),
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
    if (method === "list_workspaces") return env.projects(params);
    if (method === "list_workflow_sessions") return env.runs(params);
    if (method === "workflow_preflight") return env.preflight(params);
    if (method === "media_upload") return data.prepare ? "d".repeat(32) : env.upload(params);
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
    if (method === "workflows_list") {
      const page = await env.page(params);
      return params.scope && page.workflows ? { ...page, workflows: page.workflows.filter(row => row.scope === params.scope) } : page;
    }
    if (method === "get_command_receipt") return { command_receipt: await env.receipt(params) };
    if (method === "workflow_get") {
      const item = env.applied;
      if (item && item.workflow_id === params.workflow_id && item.scope === params.scope) {
        if (!item.workflow) throw { code: "not_found" };
        return item;
      }
      return env.saved(params);
    }
    if (method === "config_catalog") return {
      view: "running", basis: "running", main: "a/default",
      items: [{ model: "a/default", provider_id: "a", driver: "native", capabilities: { host_tasks: { state: "allowed" } } }],
    };
    if (method === "profiles_list") return env.roles(params);
    if (method === "profile_get") {
      if (env.profile) return env.profile(params);
      throw { code: "not_found" };
    }
    if (method === "profile_save") {
      if (data.prepare) return "d".repeat(32);
      writes.push({ method, params });
      return env.save(data.ticket);
    }
    if (["workflow_save", "workflow_archive", "workflow_delete"].includes(method)) {
      if (data.prepare) return env.prepare ? env.prepare() : "c".repeat(32);
      writes.push({ method, params });
      if (env.conflict && writes.length === 1) throw { code: "workflow_conflict", request_id: data.ticket };
      const saved = { workflow_id: params.workflow_id, scope: params.scope };
      const next = "d".repeat(64);
      const workflow = method === "workflow_save" ? params.workflow
        : method === "workflow_archive" ? { ...graph(), state: "archived" } : undefined;
      env.applied = { ...saved, revision: next, workflow };
      const result = !workflow ? { ...saved, revision: "absent" } : { ...saved, revision: next, state: workflow.state };
      return env.reply ? env.reply(result) : result;
    }
    assert.fail(method);
  } };
  const starts = createWorkflowStart(session, (id, path) => {
    env.opened.push(path);
    env.followed.push(id);
  });
  const history = { unfinished: () => env.unfinished ?? [], get loading() { return !!env.loadingRuns; } };
  get("workflow-history").append(get("runs-notice"), get("runs-list"));
  if (!createWorkbench) document.body.append(get("workflow-history"));
  if (createWorkbench) {
    const main = new Element("main");
    document.body.append(main);
    main.append(get("workflow-home"), get("thread"), get("compose-stage"));
    get("workflow-home").append(get("workflow-desk"), catalog);
    get("workflow-desk").append(get("workflow-overview"), get("workflow-launch"), get("workflow-live"));
    get("workflow-overview").append(get("tasks-heading"), get("tasks-filter"), get("tasks-notice"), get("tasks-list"));
    get("workflow-live").append(get("workflow-feed"));
    get("stars-navigation").hidden = true;
    document.hidden = true;
    const usage = get("usage-home");
    usage.hidden = get("profiles-panel").hidden = get("workflow-home").hidden = true;
    for (const id of ["quota-tab", "models-tab", "roles-tab"]) {
      const tab = get(id);
      const view = get(tab.getAttribute("aria-controls"));
      view.hidden = true;
      usage.append(tab, view);
    }
    get("profiles-panel").append(get("profile-detail"), get("profile-library"));
    catalog.append(get("profiles-panel"));
    document.body.append(usage, get("stars-navigation"));
    get("stars-navigation").append(directory, get("profiles-directory"), get("workflow-history"));
    get("open-agent").append(new Element("span"));
    get("panel-heading").append(new Element("h2"));
    get("open-workflows").append(new Element("span"));
  }
  const ui = createWorkbench ? createWorkbench(session, assert.fail, starts, id => env.followed.push(id), assert.fail,
    () => {}, undefined, { workspace, restore: () => env.restore() }, { workflowActions: assert.fail, onWorkflowRefresh() {} },
    () => {}, assert.fail, path => env.browse(path))
    : createWorkflows(session, starts, assert.fail, history, id => env.followed.push(id));
  ui.update();
  const list = directory.querySelector(".stars-list"), create = get("new-workflow");
  return { env, ui, starts, panel, session, ack, get, calls, writes, list, host, create, directory };
}

test("Stars opens current tasks with permanent conversation and keyboard-accessible catalog controls", async () => {
  const { createWorkbench } = await source("workbench");
  const { get, host, calls, panel, ui, env } = setup("", ["core", "workflows", "profiles"], createWorkbench);
  env.roles = () => ({ profiles: [], truncated: false });
  get("open-workflows").click();
  await tick();
  assert.ok(ui.workflow);
  assert.equal(markup.has("stars-tabs"), false);
  assert.equal(markup.has("workflows-tab-presets"), false);
  assert.equal(markup.has("show-runs"), false);
  const tabs = ["manage-workflows", "manage-profiles"].map(get);
  assert.equal(get("workflow-overview").hidden, false);
  assert.equal(get("tasks-filter").hidden, true);
  assert.match(get("tasks-list").textContent, /Choose a chain/);
  assert.deepEqual(calls.filter(c => c.method === "list_workflow_sessions").map(c => c.params), [{ view: "active" }, { view: "ended" }]);
  assert.equal(tabs[0].getAttribute("aria-expanded"), "true");
  assert.equal(get("workflows-directory").hidden, false);
  button(get("tasks-list"), "Choose a chain").click();
  assert.equal(document.activeElement, get("runs-search"));
  assert.equal(get("workflow-overview").hidden, false);
  tabs[0].click();
  assert.equal(tabs[0].getAttribute("aria-expanded"), "false");
  assert.ok(get("workflows-directory").hidden && !get("new-workflow").hidden);
  assert.equal(get("workflow-overview").hidden, false);
  const choices = menuItems(get("new-workflow"));
  await tick();
  assert.equal(tabs[0].getAttribute("aria-expanded"), "true");
  assert.equal(get("workflows-directory").hidden, false);
  assert.equal(get("workflow-desk").hidden, false);
  assert.equal(host.hidden, true);
  assert.deepEqual(calls.filter(c => c.method === "workflows_list").map(c => c.params), [{ scope: "global" }]);
  assert.equal(choices.length, 8);
  choices[0].click();
  assert.equal(get("workflow-desk").hidden, true);
  const editor = panel.querySelector(".workflow-management");
  assert.ok(editor.open && editor.querySelector(".workflow-title").querySelector("select").hidden);
  tabs[0].onkeydown({ key: "End", preventDefault() {} });
  await tick();
  assert.equal(tabs[1].getAttribute("aria-pressed"), "true");
  assert.equal(get("workflow-history").hidden, false);
  get("stars-back").click();
  assert.equal(get("workflow-desk").hidden, false);
  assert.equal(get("workflow-overview").hidden, false);
  assert.equal(get("workflow-launch").hidden, true);
  assert.ok(!calls.some(call => call.method.endsWith("_save")));
});

test("only a complete empty active list offers presets, and picking one stops at preview", async () => {
  const { createWorkbench } = await source("workbench");
  const { get, host, calls, writes, env } = setup("", ["core", "workflows", "profiles"], createWorkbench);
  const waiting = Promise.withResolvers();
  const complete = { workflow_sessions: [], partial: false };
  env.roles = () => ({ profiles: [], truncated: false });
  env.runs = ({ view }) => view === "active" ? waiting.promise : complete;
  get("open-workflows").click();
  await tick();
  const list = get("tasks-list");
  assert.equal(list.querySelector(".overview-empty"), undefined);
  waiting.reject({ code: "storage_error" });
  await tick();
  assert.equal(list.querySelector(".overview-empty"), undefined);
  env.runs = () => ({ ...complete, partial: true });
  get("tasks-refresh").click();
  await tick();
  assert.equal(list.querySelector(".overview-empty"), undefined);
  env.runs = () => complete;
  get("tasks-refresh").click();
  await tick();
  assert.ok(button(list, "Choose a chain"));
  const trigger = button(list, "Start from a preset");
  assert.equal(trigger.getAttribute("aria-haspopup"), "menu");
  const click = new Event("click");
  Object.defineProperties(click, { target: { value: trigger }, detail: { value: 1 } });
  list.dispatchEvent(click);
  const choices = document.body.querySelector(".context-menu").querySelectorAll("button");
  assert.equal(choices.length, 6);
  choices[0].click();
  await tick();
  assert.ok(!host.hidden && host.querySelector("textarea") && host.querySelector(".preset-close"));
  assert.deepEqual(writes, []);
  assert.ok(!calls.some(call => call.method.endsWith("_save") || call.method === "workflow_start"));
});

const globalRef = { ...ref, scope: "global" };
const enabled = { ...row, ...globalRef };
const project = "D:\\Projects\\目录 A";
const receipt = { tree_id: "6".repeat(32), run_id: "7".repeat(32) };
const readRun = ["core", "workflows"];
test("one Stars search and archive toggle reset on return to Agent and project browsing stays explicit", async () => {
  const { createWorkbench } = await source("workbench");
  const { env, get, list, calls, session, ui } = setup(project, readRun, createWorkbench);
  const other = "D:\\Projects\\Other";
  const previous = { ...enabled, workflow_id: "old", state: "archived", display_name: "Former" };
  const local = { ...row, workflow_id: "current", display_name: "Local chain" };
  env.page = ({ workspace }) => ({ workflows: [...(workspace === other ? [local] : []), enabled, previous], truncated: false });
  env.projects = () => ({ workspaces: [{ workspace: other, workspace_key: "2" }], truncated: false, partial: false });
  const browsed = [];
  env.browse = path => { browsed.push(path); session.workspace = path; session.generation++; ui.update(); };
  env.restore = () => { session.workspace = project; session.generation++; ui.update(); };
  get("open-workflows").click();
  await tick();
  assert.equal(markup.has("stars-projects"), false);
  assert.equal(get("project-links").hidden, true);
  assert.equal(get("panel-project").hidden, true);
  assert.equal(get("workflows-directory").querySelector("input"), undefined);
  assert.equal(list.querySelectorAll(".stars-row").length, 1);
  const search = get("runs-search");
  search.value = "Former";
  search.oninput();
  assert.equal(list.querySelector(".stars-row"), undefined);
  assert.match(get("runs-list").textContent, /No matching tasks/);
  assert.equal(calls.some(call => call.params?.view === "archived"), false);
  get("stars-archive").click();
  await tick();
  assert.equal(list.querySelector(".stars-row").textContent, "Former");
  assert.equal(calls.filter(call => call.params?.view === "archived").length, 1);
  get("open-agent").click();
  assert.equal(get("project-links").hidden, false);
  assert.equal(get("stars-navigation").hidden, true);
  assert.equal(get("stars-archive").getAttribute("aria-pressed"), "false");
  assert.equal(search.value, "");
  get("open-workflows").click();
  get("stars-manage").click();
  await tick();
  assert.deepEqual(browsed, []);
  const scope = get("stars-source");
  assert.deepEqual(scope.options.map(option => option.value), [project, other]);
  scope.value = other;
  scope.onchange();
  await tick();
  assert.deepEqual(browsed, [other]);
  assert.deepEqual(list.querySelectorAll(".stars-row").map(node => node.textContent), ["Test", "Local chain"]);
  env.saved = () => ({ scope: local.scope, revision, workflow: { ...graph(), workflow_id: local.workflow_id } });
  list.querySelectorAll(".stars-row")[1].click();
  await tick();
  assert.equal(folderChoice(get("workflow-launch")).value, other);
  assert.equal(calls.findLast(c => c.method === "workflow_get").params.workspace, other);
  get("open-agent").click();
  assert.equal(session.workspace, project);
});

test("Stars prepares from the initial directory, keeps editing explicit and guards the suspended draft", async () => {
  const { createWorkbench } = await source("workbench");
  const { env, get, list, panel, calls, writes } = setup(project, readRun, createWorkbench);
  env.exists = true;
  env.page = () => ({ workflows: [enabled], truncated: false });
  env.saved = () => ({ scope: "global", revision, workflow: graph() });
  get("open-workflows").click();
  await tick();
  const row = list.querySelector(".stars-row");
  assert.equal(row.title, enabled.display_name);
  assert.ok(!get("workflow-overview").hidden && !get("workflows-directory").hidden);
  assert.ok(!calls.some(call => call.method === "workflow_get"));
  row.click();
  await tick();
  assert.ok(!get("workflow-launch").hidden && get("catalog").hidden && !get("workflows-directory").hidden);
  assert.equal(calls.filter(call => call.method === "workflow_get").length, 1);
  assert.equal(folderChoice(get("workflow-launch")).value, globalPath);
  assert.equal(calls.find(call => call.method === "workflow_get").params.workspace, globalPath);
  assert.deepEqual(get("workflow-launch").querySelectorAll(".workflow-launch-stage").map(node => node.textContent), ["star", "planet"]);
  assert.ok(get("workflow-launch").querySelector(".workflow-start-options").querySelector(".workflow-model"));
  assert.equal(inline().querySelector(".workflow-model"), undefined);
  task("Draft saved in the original workspace");
  get("stars-back").click();
  assert.ok(!get("workflow-overview").hidden && !get("workflows-directory").hidden);
  menuItems(list.querySelector(".context-trigger")).find(item => item.textContent === "Edit").click();
  await tick();
  const editor = panel.querySelector(".workflow-management");
  assert.ok(!get("catalog").hidden && editor.open);
  editor.querySelector(".workflow-name").click();
  const name = editor.querySelector(".workflow-rename");
  name.value = "  ";
  name.oninput();
  get("stars-back").click();
  assert.ok(!get("resume-workflow").hidden && get("catalog").hidden);
  row.click();
  assert.equal(editor.open, false);
  await tick();
  assert.ok(!get("workflow-launch").hidden && get("catalog").hidden);
  assert.equal(inline().querySelector("textarea").value, "Draft saved in the original workspace");
  get("stars-back").click();
  menuItems(list.querySelector(".context-trigger")).find(item => item.textContent === "Edit").click();
  await tick();
  const restored = panel.querySelector(".workflow-management");
  restored.querySelector(".workflow-name").click();
  assert.equal(restored.querySelector(".workflow-rename").value, "  ");
  assert.match(restored.textContent, /Enter a display name/);
  assert.deepEqual(writes, []);
});

test("a global workflow can enter preparation straight from Stars without selecting any project", async () => {
  const { createWorkbench } = await source("workbench");
  const { env, get, list, calls, writes } = setup("", readRun, createWorkbench);
  env.page = () => ({ workflows: [enabled], truncated: false });
  get("open-workflows").click();
  await tick();
  list.querySelector(".stars-row").click();
  await tick();
  assert.ok(!get("workflow-launch").hidden && !get("workflows-directory").hidden && get("catalog").hidden);
  assert.ok(get("workflow-launch").querySelector("select"));
  assert.ok(!calls.some(call => call.method === "workflow_get"));
  get("stars-back").click();
  assert.ok(!get("workflow-overview").hidden && !get("workflows-directory").hidden);
  assert.deepEqual(writes, []);
});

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
  const started = [];
  starts.onStarted((workspace, treeId, ref) => started.push({ workspace, treeId, ref }));
  env.page = () => ({ workflows: [enabled], truncated: false });
  env.saved = () => ({ scope: "global", revision, workflow: graph() });
  env.submit = () => receipt;
  const screen = get("workflow-launch");
  home.use(globalRef, workspace, enabled.display_name);
  await tick();
  const run = async () => {
    await home.reload();
    await tick();
    return inline();
  };
  return { ...context, home, started, run, screen };
}

const folderChoice = screen => screen.querySelector(".workflow-workspace").querySelector("select");
function addProject(screen, event = trusted) {
  const input = folderChoice(screen);
  input.value = "add";
  input.onchange(event);
}
async function selectFolder(screen, path) {
  const input = folderChoice(screen);
  assert.ok(input.options.some(option => option.value === path), "Expected a listed folder " + path);
  input.value = path;
  input.onchange();
  await tick();
}

test("an active row prepares once by its full reference without a second chain selector, while Edit guards its unsaved canvas", async () => {
  const { ui, env, panel, list, screen, calls, writes, home } = await overview(project);
  home.clear();
  env.exists = true;
  ui.open();
  await tick();
  calls.length = 0;
  list.querySelector(".stars-row").click();
  await tick();
  assert.equal(home.preparing, true);
  assert.equal(screen.querySelectorAll("h2").filter(node => node.textContent === enabled.display_name).length, 1);
  assert.equal(screen.querySelector("optgroup"), undefined);
  assert.equal(button(screen, "Refresh"), undefined);
  assert.equal(inline().querySelector("details").open, false);
  assert.equal(panel.querySelector(".workflow-management"), undefined);
  assert.deepEqual(calls.filter(c => c.method === "workflow_get").map(c => c.params),
    [{ workspace: globalPath, workflow_id: globalRef.workflow_id }]);
  assert.equal(calls.filter(c => c.method === "workflow_preflight").length, 1);
  assert.deepEqual(writes, []);
  assert.deepEqual(env.opened, []);
  home.clear();
  menuItems(list.querySelector(".context-trigger")).find(item => item.textContent === "Edit").click();
  await tick();
  const editor = panel.querySelector(".workflow-management");
  editor.querySelector(".workflow-name").click();
  const name = editor.querySelector(".workflow-rename");
  name.value = "  ";
  name.oninput();
  list.querySelector(".stars-row").click();
  assert.equal(editor.open, false);
  assert.equal(home.preparing, true);
  assert.deepEqual(writes, []);
});

test("workflow pins follow physical source across revisions, with no persistent reads or writes in ephemeral mode", async t => {
  const original = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
  t.after(() => {
    if (original) Object.defineProperty(globalThis, "localStorage", original);
    else delete globalThis.localStorage;
  });
  const data = new Map(), io = [];
  Object.defineProperty(globalThis, "localStorage", { configurable: true, value: {
    getItem(key) { io.push("read"); return data.get(key); },
    setItem(key, value) { io.push("write"); data.set(key, value); },
  } });
  const { env, ui, session, ack, list, get, create } = setup(project);
  const local = { ...row, workflow_id: "b", display_name: "Shared" };
  const global = { ...enabled, workflow_id: "c", display_name: "Shared" };
  env.page = () => ({ workflows: [{ ...row, workflow_id: "a" }, local, global], truncated: false });
  ui.open();
  await tick();
  assert.equal(create.title, create.getAttribute("aria-label"));
  assert.equal(create.textContent, "");
  const rows = () => list.querySelectorAll(".stars-row");
  const ids = () => rows().map(button => JSON.parse(button.value)[1]);
  const pin = id => {
    const item = rows()[ids().indexOf(id)].closest(".stars-item");
    menuItems(item.querySelector(".context-trigger")).find(entry => entry.textContent === "Pin").click();
  };
  assert.deepEqual(ids(), ["a", "b", "c"]);
  assert.deepEqual(rows().map(row => !!row.querySelector("small")), [false, true, true]);
  const search = get("runs-search");
  search.value = "shared";
  ui.filter(false);
  assert.deepEqual(ids(), ["b", "c"]);
  search.value = "b";
  ui.filter(false);
  assert.deepEqual(ids(), ["b"]);
  assert.equal(rows()[0].querySelector("small"), undefined);
  search.value = "";
  ui.filter(false);
  pin("b");
  pin("c");
  assert.deepEqual(ids(), ["b", "c", "a"]);
  local.revision = "b".repeat(64);
  session.workspace = project.replaceAll("\\", "/");
  ui.update();
  await tick();
  assert.deepEqual(ids(), ["b", "c", "a"]);
  session.workspace = "B";
  ui.update();
  await tick();
  assert.deepEqual(ids(), ["c", "a", "b"]);
  assert.deepEqual(io, ["read", "write", "read", "write", "read"]);
  ack.mode = "ephemeral";
  ui.update();
  await tick();
  assert.deepEqual(ids(), ["a", "b", "c"]);
  pin("b");
  assert.deepEqual(ids(), ["b", "a", "c"]);
  assert.deepEqual(io, ["read", "write", "read", "write", "read"]);
});

test("global chains remember only explicit choices per configuration and ephemeral mode never touches storage", async ctx => {
  const data = memoryStore(ctx);
  const first = await overview(project);
  first.env.exists = true;
  first.home.use(globalRef);
  await tick();
  assert.equal(folderChoice(first.screen).value, globalPath);
  assert.equal([...data.keys()].some(key => key.startsWith("starscode.workflow-target.")), false);
  await selectFolder(first.screen, project);
  assert.equal(first.session.workspace, project);
  const other = "D:\\Other";
  first.home.use(globalRef, other);
  await tick();
  assert.equal(folderChoice(first.screen).value, other);
  await freshWindow();
  const next = await overview(other);
  next.env.exists = true;
  next.home.use(globalRef);
  await tick();
  assert.equal(folderChoice(next.screen).value, project);
  assert.equal(next.session.workspace, other);
  const second = globalPath.replace(/8{64}$/, "9".repeat(64));
  next.env.folder = () => ({ path: second, exists: true });
  next.home.use(globalRef);
  await tick();
  assert.equal(folderChoice(next.screen).value, second);
  const io = [];
  for (const method of ["getItem", "setItem"]) {
    const call = localStorage[method];
    localStorage[method] = (key, ...args) => {
      if (key.startsWith("starscode.workflow-target.")) io.push(method);
      return call(key, ...args);
    };
  }
  next.ack.mode = "ephemeral";
  next.env.folder = () => ({ path: globalPath, exists: true });
  next.home.use(globalRef);
  await tick();
  assert.equal(folderChoice(next.screen).value, globalPath);
  await selectFolder(next.screen, other);
  next.home.use(globalRef);
  await tick();
  assert.equal(folderChoice(next.screen).value, other);
  assert.deepEqual(io, []);
  assert.deepEqual(next.writes, []);
});

test("same-name projects remain distinct and retired worktree identities require explicit reselection", async () => {
  const { env, home, screen, calls, session } = await overview(project);
  const a = "D:\\Projects\\App", b = "C:\\Projects\\App", tree = "D:\\Trees\\Review";
  let state = "active", id = "first";
  env.exists = true;
  env.projects = () => ({ workspaces: [
    { workspace: a, workspace_key: "1" },
    { workspace: tree, workspace_key: "2", project_root: b, worktree_state: state, worktree_id: id, branch: "review" },
  ], partial: false, truncated: false });
  home.use(globalRef);
  await tick();
  const names = folderChoice(screen).options.map(option => option.textContent);
  assert.ok(names.includes("App · " + a) && names.includes("App · " + b) && names.includes("App · review"));
  await selectFolder(screen, tree);
  assert.equal(folderChoice(screen).value, tree);
  assert.equal(screen.querySelector(".workflow-workspace").querySelector("bdi").textContent, tree);
  assert.equal(session.workspace, project);
  calls.length = 0;
  for (state of ["cleaned", "active"]) {
    if (state === "active") id = "replacement";
    home.use(globalRef);
    await tick();
    assert.equal(folderChoice(screen).value, "");
    assert.match(screen.textContent, /worktree is unavailable/);
    assert.equal(screen.querySelector("textarea"), undefined);
    assert.equal(calls.some(c => c.method === "workflow_get" || c.method === "workflow_start"), false);
  }
  await selectFolder(screen, b);
  assert.equal(calls.findLast(c => c.method === "workflow_get").params.workspace, b);
  home.use(globalRef);
  await tick();
  session.projectFor = path => path === b ? { worktree_state: "cleaned" } : undefined;
  home.update(true);
  await tick();
  assert.equal(folderChoice(screen).value, "");
  assert.match(screen.textContent, /worktree is unavailable/);
  assert.equal(screen.querySelector("textarea"), undefined);
});

test("a malformed saved choice cannot silently substitute the global directory", async ctx => {
  const data = memoryStore(ctx);
  const { home, screen, env, calls } = await overview(project);
  env.exists = true;
  calls.length = 0;
  for (const value of ["{", JSON.stringify({ path: "../Other" })]) {
    data.set("starscode.workflow-target." + "8".repeat(64), value);
    home.use(globalRef);
    await tick();
    assert.equal(folderChoice(screen).value, "");
    assert.match(screen.textContent, /Choose another/);
    assert.equal(screen.querySelector("textarea"), undefined);
  }
  assert.ok(!calls.some(c => c.method === "workflow_get"));
  await selectFolder(screen, globalPath);
  assert.equal(calls.findLast(c => c.method === "workflow_get").params.workspace, globalPath);
});

test("paginated run folders include main directories and active checkouts, skipping cleaned history and flagging partial lists", async () => {
  const { env, calls, home, screen, session, writes } = await overview(project);
  const main = "D:\\Other\\App", tree = "D:\\Trees\\App", old = "D:\\Cleaned";
  env.projects = ({ after_key }) => after_key
    ? { workspaces: [{ workspace: tree, workspace_key: "3", worktree_state: "active", worktree_id: "t", branch: "dev" }],
      truncated: false, partial: false }
    : { workspaces: [{ workspace: main, workspace_key: "1" },
        { workspace: old, workspace_key: "2", worktree_state: "cleaned", worktree_id: "old" }],
      truncated: true, next_after_key: "2", partial: true };
  calls.length = 0;
  home.reload();
  await tick();
  assert.deepEqual(calls.filter(c => c.method === "list_workspaces").map(c => c.params), [{}, { after_key: "2" }]);
  assert.deepEqual(folderChoice(screen).options.map(o => o.value), [globalPath, main, tree, project, "add"]);
  assert.match(screen.textContent, /dev.*Project list incomplete/);
  await selectFolder(screen, tree);
  assert.equal(session.workspace, project);
  assert.equal(session.generation, 1);
  assert.equal(calls.filter(c => c.method === "workflow_preflight").at(-1).params.workspace, tree);
  assert.deepEqual(writes, []);
  env.projects = () => ({ truncated: true, workspaces: [], next_after_key: "2" });
  home.reload();
  await tick();
  assert.match(screen.textContent, /Project list incomplete/);
  env.projects = () => Promise.reject({ code: "storage_error" });
  home.reload();
  await tick();
  assert.match(screen.textContent, /Project list incomplete/);
  assert.equal(folderChoice(screen).options.at(-1).value, "add");
  assert.deepEqual(env.opened, []);
});

test("a revoked launch grant and late folder pages cannot expose a stale form", async () => {
  const { env, ack, calls, home, screen, writes } = await overview(project, ["core"]);
  assert.match(screen.textContent, /cannot start workflows/);
  assert.ok(!calls.some(c => c.method === "workflow_get"));
  const late = Promise.withResolvers();
  env.projects = () => late.promise;
  ack.capabilities.push("workflows");
  home.update(true);
  assert.equal(screen.querySelector("textarea"), undefined);
  ack.capabilities = ["core"];
  home.update(true);
  late.resolve({ workspaces: [{ workspace: "private-folder", workspace_key: "1" }], truncated: false });
  await tick();
  assert.equal(screen.querySelector("textarea"), undefined);
  assert.ok(!screen.textContent.includes("private-folder"));
  assert.deepEqual(writes, []);
});

test("opening a global task is read-only until the explicit create action, then uses one manual launch and one ticket", async () => {
  const { env, calls, writes, starts, session, screen } = await overview();
  assert.ok(screen.textContent.includes(globalPath));
  assert.equal(folderChoice(screen).disabled, false);
  assert.equal(button(screen, start), undefined);
  assert.ok(!calls.some(c => c.method === "workflow_get"));
  const create = button(screen, "Create and use this folder");
  create.click();
  assert.equal(env.exists, false);
  create.onclick(trusted);
  create.onclick(trusted);
  await tick();
  assert.equal(session.workspace, "");
  assert.deepEqual(env.opened, []);
  assert.equal(calls.filter(c => c.params?.action === "prepare").length, 1);
  assert.deepEqual(calls.filter(c => c.method === "workflow_get").map(c => c.params),
    [{ workspace: globalPath, workflow_id: enabled.workflow_id }]);
  assert.ok(!calls.some(c => c.method === "workflows_list"));
  const form = inline();
  assert.match(form.textContent, /Node preflight/);
  assert.deepEqual(calls.filter(c => c.method === "workflow_preflight").map(c => c.params.workflow_ref), [globalRef]);
  const input = task("Run this");
  assert.equal(input.getAttribute("aria-keyshortcuts"), "Enter");
  for (const modifiers of [{ shiftKey: true }, { ctrlKey: true }, { isComposing: true }, { keyCode: 229 }]) {
    assert.equal(enterKey(input, modifiers), false);
  }
  enterKey(input, { repeat: true });
  assert.ok(!calls.some(c => c.method === "workflow_start"));
  assert.equal(enterKey(input), true);
  button(form, start).onclick(trusted);
  await tick();
  assert.equal(calls.filter(c => c.method === "workflow_start").length, 2);
  assert.equal(writes.length, 1);
  assert.deepEqual(writes[0].params, { workspace: globalPath, workflow_ref: globalRef, input: "Run this", prompt_language: "en",
    review_sharing: true, accepted_permission_digest: revision });
  assert.deepEqual(env.followed, [receipt.tree_id]);
  assert.deepEqual(env.opened, [globalPath]);
  const original = starts.direct.draftFor(globalPath, globalRef);
  assert.equal(original.input, "");
  assert.equal(original.receipts[0].run_id, receipt.run_id);
});

test("project selection requires a trusted click, ignores cancellation and late A-B-A results, and never reopens the same target", async () => {
  const { env, screen, session, calls, home } = await overview(project);
  addProject(screen, { isTrusted: false });
  assert.ok(!calls.some(c => c.method === "pick_workspace"));
  addProject(screen);
  await tick();
  env.pick = () => project;
  addProject(screen);
  await tick();
  env.pick = () => project.replaceAll("\\", "/") + "/";
  addProject(screen);
  await tick();
  const late = Promise.withResolvers();
  env.pick = () => late.promise;
  addProject(screen);
  addProject(screen);
  for (const workspace of ["C:\\Other", project]) {
    session.generation++;
    session.workspace = workspace;
    await home.reload();
  }
  late.resolve("C:\\Late");
  await tick();
  assert.equal(calls.filter(c => c.method === "pick_workspace").length, 4);
  assert.deepEqual(env.opened, []);
  await selectFolder(screen, globalPath);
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
  assert.ok(!calls.some(c => c.method === "workflows_list"));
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
  await tick();
  await selectFolder(screen, globalPath);
  const form = inline();
  task("Preserve");
  env.exists = false;
  button(form, start).click();
  await tick();
  assert.match(form.textContent, /invalid_workspace/);
  assert.deepEqual(env.opened, []);
  assert.equal(starts.direct.draftFor(globalPath, globalRef).input, "Preserve");
  assert.ok(!calls.some(c => c.method === "workflow_start"));
});

test("folder changes recheck the remembered chain and preserve separate project and global drafts", async () => {
  const { env, home, screen, calls, starts, writes } = await overview(project);
  env.exists = true;
  await home.reload();
  await tick();
  calls.length = 0;
  task("Keep A");
  await selectFolder(screen, globalPath);
  assert.equal(inline().querySelector("textarea").value, "");
  task("Global task");
  env.pick = () => project;
  addProject(screen);
  await tick();
  assert.equal(inline().querySelector("textarea").value, "Keep A");
  assert.equal(starts.direct.draftFor(globalPath, globalRef).input, "Global task");
  assert.deepEqual(calls.filter(c => c.method === "workflow_get").map(c => c.params.workspace), [globalPath, project]);
  assert.equal(writes.length, 0);
  env.page = ({ scope }) => ({ workflows: [scope === "global" ? enabled : row], truncated: false });
  env.saved = ({ workspace }) => ({ scope: workspace === globalPath ? "global" : row.scope, revision, workflow: graph() });
  await home.reload();
  await tick();
  assert.match(screen.textContent, /workflow_conflict/);
  assert.ok(button(screen, start).disabled);
  home.use(ref, project);
  await tick();
  assert.equal(inline().querySelector("textarea").value, "");
  const scoped = task("Workspace");
  env.pick = () => project.replaceAll("\\", "/") + "\\";
  addProject(screen);
  await tick();
  assert.ok(inline().querySelector("textarea") === scoped);
  await selectFolder(screen, globalPath);
  assert.ok(button(screen, start).disabled);
  assert.equal(inline().querySelector("textarea").value, "");
  home.use(globalRef, globalPath);
  await tick();
  assert.equal(inline().querySelector("textarea").value, "Global task");
  assert.equal(starts.direct.draftFor(project, ref).input, "Workspace");
  assert.equal(calls.filter(c => c.method === "workflow_get").length, 6);
});

test("drafts and preset writes share UNC separator rules without merging directory names, IDs or scopes", async () => {
  const { presetLockKey } = await source("workflow-presets");
  const { direct } = setup().starts;
  const first = "//server/share/Project", same = "\\\\server\\share\\Project\\", other = "//server/share/project";
  const draft = direct.draftFor(first, ref);
  assert.equal(direct.draftFor(same, ref), draft);
  assert.notEqual(direct.draftFor(same, ref, "ephemeral"), draft);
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

test("the folder picker blocks stale submission and a receipt from A never follows or edits the task in B", async () => {
  const { env, starts, screen, writes, session, calls, home } = await overview(project);
  const launch = Promise.withResolvers();
  const other = "D:\\Second";
  const picker = () => addProject(screen);
  const first = task("A");
  const selection = Promise.withResolvers();
  env.pick = () => selection.promise;
  picker();
  enterKey(first);
  await tick();
  assert.ok(!calls.some(c => c.method === "workflow_start"));
  selection.resolve(null);
  await tick();
  env.submit = () => launch.promise;
  enterKey(first);
  await tick();
  assert.equal(writes.length, 1);
  env.pick = () => other;
  picker();
  await tick();
  const second = task("B");
  second.focus();
  home.update(true);
  launch.resolve(receipt);
  await tick();
  assert.equal(document.activeElement, second);
  assert.equal(second.value, "B");
  assert.equal(session.workspace, project);
  assert.deepEqual(env.opened, []);
  const draft = starts.direct.draftFor(project, globalRef);
  assert.equal(draft.input, "");
  assert.equal(draft.receipts[0].tree_id, receipt.tree_id);
  starts.records.click();
  button(dialog(), "Open this tree").click();
  assert.deepEqual(env.opened, [project]);
  assert.deepEqual(env.followed, [receipt.tree_id]);
});

test("a late home receipt survives drive letter and separator changes without following a new view", async () => {
  const first = "d:/Projects/A", reopened = "D:\\Projects\\A\\", other = "D:\\Projects\\B";
  const { env, starts, run, writes, home } = await overview(first);
  const pending = Promise.withResolvers();
  env.submit = () => pending.promise;
  const form = await run();
  task("Original");
  button(form, start).click();
  await tick();
  home.use(globalRef, other);
  await tick();
  assert.ok(starts.updateBlockers().some(({ reason, location }) => reason.includes("launch receipt") && location.includes(first)));
  assert.equal(starts.records.hidden, false);
  const second = await run();
  assert.equal(second.querySelector("textarea").value, "");
  task("Another project");
  assert.ok(!button(second, start).disabled);
  home.use(globalRef, reopened);
  await tick();
  const resumed = await run();
  assert.equal(resumed.querySelector("textarea").value, "Original");
  assert.ok(button(resumed, start).disabled);
  task("Later edit");
  pending.resolve(receipt);
  await tick();
  assert.ok(!starts.updateBlockers().some(({ reason }) => reason.includes("launch receipt")));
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

test("reopening Workflows refreshes the directory and revoking access invalidates a pending preparation", async () => {
  const { createWorkbench } = await source("workbench");
  const { get, env, writes, ack, calls, list, ui } = setup(project, [...readRun], createWorkbench);
  env.exists = true;
  get("open-workflows").click();
  await tick();
  const home = get("workflow-launch");
  assert.equal(list.querySelectorAll(".stars-row").length, 0);
  get("manage-workflows").click();
  assert.ok(home.hidden);
  assert.equal(get("workflow-overview").hidden, false);
  env.page = () => ({ workflows: [enabled], truncated: false });
  env.saved = () => ({ scope: "global", revision, workflow: graph() });
  get("manage-workflows").click();
  await tick();
  assert.equal(list.querySelectorAll(".stars-row").length, 1);
  list.querySelector(".stars-row").click();
  await tick();
  assert.match(home.textContent, /Passed 1 · Conditional 1 · Blocked 0/);
  assert.equal(get("workflows-directory").hidden, false);
  const input = task("Keep this draft");
  get("manage-workflows").click();
  assert.ok(get("workflows-directory").hidden && !home.hidden);
  get("manage-workflows").click();
  await tick();
  assert.equal(inline().querySelector("textarea"), input);
  assert.equal(input.value, "Keep this draft");
  const saved = Promise.withResolvers();
  env.saved = () => saved.promise;
  list.querySelector(".stars-row").click();
  await tick();
  ack.capabilities = ["core"];
  ui.update();
  saved.resolve({ scope: "global", revision, workflow: graph() });
  await tick();
  assert.match(home.textContent, /cannot start workflows/);
  assert.equal(button(home, start), undefined);
  assert.equal(calls.filter(c => c.method === "workflow_get").length, 2);
  assert.equal(calls.filter(c => c.method === "workflow_preflight").length, 1);
  get("stars-back").click();
  ack.capabilities = [...readRun];
  env.page = () => empty;
  ui.update();
  await tick();
  assert.equal(list.querySelectorAll(".stars-row").length, 0);
  assert.equal(button(home, start), undefined);
  assert.equal(writes.length, 0);
});

test("roles, preflight, seed upload, verification, launch and the opened tree all use the selected target", async () => {
  const { env, home, ack, calls, starts, screen, started, writes, session } = await overview(project, [...readRun, "profiles", "media"]);
  const other = "D:\\Other";
  const bytes = Uint8Array.of(137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 0);
  const media = { media_id: "1".repeat(32), bytes: bytes.length, sha256: createHash("sha256").update(bytes).digest("hex"), mime: "image/png" };
  env.upload = () => media;
  env.stat = () => ({ ...media, workspace_key: revision, state: "staged" });
  env.profile = ({ profile_id }) => ({ scope: "global", revision, profile: { kind: "star", profile_id, state: "active", binding: { slot: "default" } } });
  const saved = env.saved();
  saved.workflow.nodes[0].outputs = [{ port_id: "picture", modality: "image", type_id: "seed" }];
  env.saved = () => saved;
  const first = starts.direct.draftFor(project, globalRef);
  const second = starts.direct.draftFor(other, globalRef);
  first.attachment = { instance: ack.instance_id, file: new File([bytes], "first.png", { type: media.mime }) };
  second.attachment = { instance: ack.instance_id, file: new File([bytes], "second.png", { type: media.mime }) };
  assert.equal(starts.updateBlockers().filter(({ reason }) => reason.includes("seed attachment")).length, 2);
  home.reload();
  await tick();
  task("First task");
  calls.length = 0;
  env.pick = () => other;
  addProject(screen);
  await tick();
  assert.equal(inline().querySelector("textarea").value, "");
  const launched = Promise.withResolvers();
  env.submit = () => { launched.resolve(); return receipt; };
  assert.equal(enterKey(task("Second task")), true);
  await launched.promise;
  await tick();
  for (const method of ["workflow_get", "profile_get", "workflow_preflight", "media_upload", "media_stat"]) {
    const targets = calls.filter(c => c.method === method && c.params).map(c => c.params.workspace);
    assert.ok(targets.length && targets.every(path => path === other), method);
  }
  assert.equal(writes.length, 1);
  assert.equal(writes[0].params.workspace, other);
  assert.equal(writes[0].params.input, "Second task");
  assert.deepEqual(writes[0].params.seed_attachment, { port_id: "picture", media_id: media.media_id });
  assert.deepEqual(env.opened, [other]);
  assert.deepEqual(started, [{ workspace: other, treeId: receipt.tree_id, ref: globalRef }]);
  assert.equal(session.workspace, project);
  assert.equal(second.attachment, undefined);
  assert.equal(first.attachment.file.name, "first.png");
  assert.equal(first.input, "First task");
  assert.ok(starts.updateBlockers().some(({ reason, location }) => reason.includes("seed attachment") && location.includes(project)));
  assert.doesNotMatch(JSON.stringify(starts.updateBlockers()), /First task|first\.png/);
  assert.equal(first.attachment.staged, undefined);
});

test("a failed effective read before dispatch does not create a launch lock or reuse a stale preflight", async () => {
  const { env, starts, calls, screen, writes } = await overview(project);
  env.saved = () => Promise.reject({ code: "storage_error" });
  task("Keep this draft");
  button(screen, start).click();
  await tick();
  const draft = starts.direct.draftFor(project, globalRef);
  assert.equal(draft.failure.code, "write_not_submitted");
  assert.equal(starts.direct.locked(draft), false);
  assert.equal(draft.input, "Keep this draft");
  assert.ok(!calls.some(c => c.method === "workflow_start"));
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
  env.saved = () => ({ scope: "global", revision, workflow: graph(), diagnostic });
  await home.reload();
  await tick();
  assert.ok(button(screen, start).disabled);
  assert.match(screen.textContent, /invalid or overridden/);
  env.saved = () => ({ scope: "global", revision, workflow: graph() });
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
    const form = await run();
    assert.match(form.textContent, /parent_call_required/);
    await selectFolder(screen, project);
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
    panel.querySelector(".primary").click();
    await tick();
    assert.ok(button(screen, start).disabled);
    assert.equal(panel.querySelector("dialog"), undefined);
    starts.records.click();
    assert.ok(dialog().textContent.includes(draft.failure.request_id));
    const original = draft.local.read().receipt;
    assert.deepEqual(original, { request_id: "c".repeat(32), origin_instance: ack.instance_id, method: "workflow_start" });
    for (const response of [{ state: "pending" }, { state: "unknown" },
      { state: "done", reply: JSON.stringify({ kind: "result", request_id: "a".repeat(32), value: receipt }) }]) {
      env.receipt = params => { assert.deepEqual(params, original); return response; };
      button(dialog(), "Check original receipt").click();
      await tick();
      assert.equal(starts.direct.locked(draft), true);
      assert.equal(writes.length, 1);
    }
    env.receipt = params => ({ state: "done", reply: JSON.stringify({ kind: "error", request_id: params.request_id, code: "workflow_conflict" }) });
    button(dialog(), "Check original receipt").click();
    await tick();
    assert.equal(starts.direct.locked(draft), false);
    assert.equal(draft.input, "Keep me");
    assert.equal(writes.length, 1);
  }
});

test("empty, invalid or failed catalogs never create a preset or write a file", async () => {
  for (const page of [() => empty, () => Promise.reject({ code: "storage_error" }), () => ({ workflows: [] }),
    () => ({ workflows: [], truncated: true, next_after_id: "a" })]) {
    const { ui, env, directory, host, writes } = setup();
    env.page = page;
    ui.open();
    await tick();
    assert.equal(host.hidden, true);
    assert.equal(directory.querySelectorAll(".stars-row").length, 0);
    assert.equal(document.activeElement, document.getElementById("runs-search"));
    assert.deepEqual(writes, []);
  }
});

test("closing or replacing a preset preserves its input without a save or discard prompt", async () => {
  const { env, ui, host, create, panel, writes } = setup("A", ["core", "workflows", "profiles"]);
  env.roles = () => ({ profiles: [], truncated: false });
  ui.open();
  await tick();
  menuItems(create)[2].click();
  await tick();
  const task = host.querySelector("textarea");
  task.value = "Keep this draft";
  task.oninput();
  for (const leave of [() => host.querySelector(".preset-close").click(), () => menuItems(create)[0].click()]) {
    leave();
    assert.equal(host.hidden, true);
    assert.equal(host.querySelector(".preset-discard"), undefined);
    menuItems(create)[2].click();
    await tick();
    assert.equal(panel.querySelector(".workflow-management"), undefined);
    assert.equal(host.querySelector("textarea").value, task.value);
  }
  host.querySelector(".preset-close").click();
  assert.equal(host.hidden, true);
  assert.deepEqual(writes, []);
});

test("a suspended preset survives returning to current tasks and reconnecting without resubmitting", async () => {
  const { createWorkbench } = await source("workbench");
  const { ui, get, panel, host, env, ack, session, writes, calls } = setup("A",
    ["core", "workflows", "profiles"], createWorkbench);
  const catalog = get("catalog");
  const receipt = Promise.withResolvers();
  env.roles = () => ({ profiles: [], truncated: false });
  env.saved = () => { throw { code: "not_found" }; };
  env.save = ticket => receipt.promise.then(() => { throw { code: "run_unresolved", request_id: ticket }; });
  get("open-workflows").click();
  await tick();
  assert.ok(catalog.hidden);
  menuItems(get("new-workflow"))[2].click();
  assert.equal(catalog.dataset.view, "chains");
  await tick();
  const task = host.querySelector("textarea");
  task.value = "Only for project A";
  task.oninput();
  button(host, "Create chain").click();
  await tick();
  assert.equal(writes.length, 1);
  session.connection = { status: "disconnected" };
  ui.update();
  get("stars-back").click();
  assert.equal(catalog.hidden, true);
  assert.equal(host.querySelector("textarea"), undefined);
  receipt.resolve();
  await tick();
  assert.equal(get("resume-workflow").hidden, false);
  get("resume-workflow").click();
  assert.match(host.textContent, /Connect with read access/);
  assert.equal(button(host, "Discard draft"), undefined);
  button(host, "Hide for now").click();
  assert.equal(host.querySelector("textarea"), undefined);
  assert.equal(host.hidden, true);
  get("stars-back").click();
  assert.equal(catalog.hidden, true);
  session.connection = { status: "connected", negotiated: { ...ack, instance_id: "e".repeat(32) } };
  const before = calls.length;
  ui.update();
  await tick();
  menuItems(get("new-workflow"))[2].click();
  await tick();
  assert.equal(catalog.hidden, false);
  assert.equal(host.hidden, false);
  assert.equal(host.querySelector("textarea").value, task.value);
  assert.ok(host.textContent.includes("d".repeat(32)));
  get("stars-back").click();
  get("resume-workflow").click();
  assert.equal(host.querySelector("textarea").value, task.value);
  assert.ok(calls.slice(before).some(call => call.method === "workflows_list"));
  assert.ok(!calls.slice(before).some(call => call.method.endsWith("_save") || call.method === "workflow_start"));
  env.receipt = () => ({ state: "unknown" });
  button(host, "Check original receipt").click();
  await tick();
  assert.match(host.textContent, /Outcome unknown/);
  assert.equal(button(host, "Review again"), undefined);
  assert.deepEqual(calls.findLast(c => c.method === "get_command_receipt"), { method: "get_command_receipt",
    params: { method: "profile_save", origin_instance: ack.instance_id, request_id: "d".repeat(32) } });
  env.receipt = params => ({ state: "done", reply: JSON.stringify({ kind: "error", request_id: params.request_id, code: "profile_conflict" }) });
  button(host, "Check original receipt").click();
  await tick();
  button(host, "Review again").click();
  await tick();
  assert.equal(host.querySelector("textarea").value, task.value);
  assert.equal(button(host, "Create chain").disabled, false);
  assert.equal(writes.length, 1);
});

test("a late empty page cannot displace an explicit selection or a new project generation", async () => {
  const { env, ui, host, session, list, create } = setup("A", ["core", "workflows", "profiles"]);
  env.roles = () => ({ profiles: [], truncated: false });
  const first = Promise.withResolvers(), second = Promise.withResolvers();
  env.page = () => first.promise;
  ui.open();
  menuItems(create)[2].click();
  first.resolve(empty);
  await tick();
  assert.equal(host.hidden, false);
  assert.ok(host.querySelector("textarea"));
  host.querySelector(".preset-close").click();
  assert.equal(host.hidden, true);
  env.page = () => second.promise;
  ui.refresh();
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
  menuItems(list.querySelector(".context-trigger")).find(item => item.textContent === "Edit").click();
  await tick();
  const editor = panel.querySelector(".workflow-management");
  assert.ok(editor.open);
  assert.equal(editor.querySelector(".workflow-inspector").hidden, true);
  assert.equal(editor.querySelector(".workflow-title").querySelector("select").hidden, true);
  const expected = { ...graph(), workflow_preset: "review" };
  if (edit === "rename") {
    editor.querySelector(".workflow-name").click();
    const name = editor.querySelector(".workflow-rename");
    name.value = expected.display_name = "Renamed";
    name.oninput();
  } else {
    editor.querySelector(".workflow-card").onkeydown({ key: "ArrowRight", shiftKey: true, preventDefault() {} });
    expected.nodes[0].layout = { x: 1, y: 0 };
  }
  assert.equal(button(editor, "Save"), undefined);
  editor.dispatchEvent(new Event("focusout"));
  await tick();
  assert.equal(button(editor, "Confirm changes"), undefined);
  assert.deepEqual(writes, [{ method: "workflow_save", params: { workspace: "A", scope: ref.scope, workflow_id: ref.workflow_id,
    expected_revision: revision, workflow: expected } }]);
  const reads = calls.filter(x => x.method === "workflow_get").map(x => x.params.scope);
  assert.equal(reads[0], ref.scope);
  assert.ok(reads.includes("global") && reads.includes(undefined));
  assert.equal(editor.querySelector(".workflow-title").querySelector(".workflow-muted").title, "d".repeat(64));
});

test("physical archive recovery keeps the selected revision and stops at a revoked ticket", async () => {
  const { ui, list, panel, env, writes, get, session, ack } = setup();
  env.page = ({ scope }) => scope ? { workflows: [{ ...row, state: "archived" }], truncated: false } : Promise.reject({ code: "workflow_invalid" });
  env.saved = ({ scope }) => {
    if (scope === "global") throw { code: "not_found" };
    return { scope: ref.scope, revision, workflow: { ...graph(), state: "archived" } };
  };
  ui.open();
  await tick();
  const ticket = Promise.withResolvers();
  let reserved = false;
  env.prepare = () => { reserved = true; return ticket.promise; };
  ui.filter(true);
  menuItems(list.querySelector(".context-trigger"))[0].click();
  await tick();
  assert.ok(reserved);
  session.connection = { status: "connected", negotiated: { ...ack, capabilities: ["core"] } };
  ui.update();
  ticket.resolve("c".repeat(32));
  await tick();
  assert.deepEqual(writes, []);
  assert.equal(get("manage-workflows").disabled, true);
  assert.equal(ui.selected, undefined);
});

test("retaining a conflicted edit takes only the updated physical revision and source, including an absent source", async () => {
  for (const [before, after] of [[{}, { workflow_preset: "quick" }], [{ workflow_preset: "quick" }, { workflow_preset: "docs" }],
    [{ workflow_preset: "docs" }, {}]]) {
    const { ui, env, list, panel, writes } = setup();
    const latest = "e".repeat(64);
    env.page = () => ({ workflows: [row], truncated: false });
    env.saved = ({ scope }) => scope === "global" || writes.length
      ? { scope: scope ?? ref.scope, revision: latest, workflow: { ...graph(), ...after, display_name: "External" } }
      : { scope: ref.scope, revision, workflow: { ...graph(), ...before } };
    env.conflict = true;
    ui.open();
    await tick();
    menuItems(list.querySelector(".context-trigger")).find(item => item.textContent === "Edit").click();
    await tick();
    const editor = panel.querySelector("dialog");
    editor.querySelector(".workflow-name").click();
    const name = editor.querySelector(".workflow-rename");
    name.value = "My changes";
    name.oninput();
    name.onblur();
    await tick();
    assert.equal(writes.length, 0);
    assert.match(editor.textContent, /may override a lower-scope workflow/);
    const confirm = button(editor, "Confirm changes");
    confirm.click();
    confirm.click();
    await tick();
    assert.equal(writes.length, 1);
    button(editor, "Reload original target").click();
    await tick();
    button(editor, "Keep draft and edit this version").click();
    assert.equal(writes.length, 1);
    editor.querySelector(".workflow-name").click();
    name.value = "My changes ";
    name.oninput();
    name.value = "My changes";
    name.oninput();
    name.onblur();
    await tick();
    assert.equal(writes.length, 1);
    button(editor, "Confirm changes").click();
    await tick();
    assert.equal(writes.length, 2);
    assert.deepEqual(writes[1].params, { workspace: "A", scope: ref.scope, workflow_id: ref.workflow_id,
      expected_revision: latest, workflow: { ...graph(), ...after, display_name: "My changes" } });
  }
});

test("the physical filter exposes shadowed workflows, and an archive undo uses the new revision", async () => {
  const { ui, env, list, directory, panel, writes } = setup();
  const archived = "d".repeat(64);
  env.page = () => ({ workflows: [{ ...row, shadowed_by: "project" }], truncated: false });
  ui.open();
  await tick();
  assert.equal(list.querySelector(".stars-row"), undefined);
  const layer = document.getElementById("stars-layer");
  layer.value = "workspace";
  layer.onchange();
  const owner = list.querySelector(".stars-row");
  assert.ok(owner.getAttribute("aria-keyshortcuts").includes("Delete"));
  owner.parentElement.onkeydown({ target: owner, key: "Delete", preventDefault() {} });
  await tick();
  assert.deepEqual(writes, [{ method: "workflow_archive", params: { workspace: "A", scope: ref.scope,
    workflow_id: ref.workflow_id, expected_revision: revision } }]);
  env.saved = () => ({ scope: ref.scope, revision: archived, workflow: { ...graph(), state: "archived" } });
  panel.querySelector(".stars-feedback").querySelector("button").click();
  await tick();
  assert.deepEqual(writes[1], { method: "workflow_save", params: { workspace: "A", scope: ref.scope,
    workflow_id: ref.workflow_id, expected_revision: archived, workflow: graph() } });
});

test("global archives restore without a project and never borrow a workspace", async () => {
  const { ui, env, list, calls, writes } = setup("");
  env.page = () => ({ workflows: [{ ...enabled, state: "archived" }], truncated: false });
  env.saved = () => ({ scope: "global", revision, workflow: { ...graph(), state: "archived" } });
  ui.open();
  await tick();
  ui.filter(true);
  menuItems(list.querySelector(".context-trigger"))[0].click();
  await tick();
  assert.deepEqual(writes, [{ method: "workflow_save", params: { scope: "global", workflow_id: ref.workflow_id,
    expected_revision: revision, workflow: graph() } }]);
  assert.ok(calls.filter(call => call.method === "workflow_get").every(call => !("workspace" in call.params)));
});

test("permanent deletion requires confirmation and rechecks unfinished runs before dispatch", async () => {
  for (const outcome of ["active", "checking", "cancel", "started", "delete"]) {
    const { ui, env, list, writes } = setup("A");
    env.page = () => ({ workflows: [enabled], truncated: false });
    env.unfinished = outcome === "active" ? [receipt.tree_id] : [];
    env.loadingRuns = outcome === "checking";
    ui.open();
    await tick();
    const actions = menuItems(list.querySelector(".context-trigger"));
    const remove = actions.find(item => item.classList.contains("danger"));
    if (outcome === "active" || outcome === "checking") {
      assert.ok(remove.disabled && remove.getAttribute("aria-description"));
      if (outcome === "active") {
        actions.at(-1).click();
        assert.deepEqual(env.followed, [receipt.tree_id]);
      }
      assert.deepEqual(writes, []);
      continue;
    }
    remove.click();
    await tick();
    const confirm = document.body.querySelector(".stars-confirm");
    assert.ok(confirm.open && confirm.textContent.includes(revision.slice(0, 12)));
    assert.deepEqual(writes, []);
    if (outcome === "started") env.unfinished = [receipt.tree_id];
    confirm.querySelector(outcome === "cancel" ? "button" : ".danger").click();
    await tick();
    assert.deepEqual(writes, outcome === "delete" ? [{ method: "workflow_delete", params: {
      workspace: "A", scope: "global", workflow_id: ref.workflow_id, expected_revision: revision } }] : []);
  }
});

test("the standalone role library keeps a same-name role and opens a new preset draft under an unused ID", async () => {
  const { createWorkbench } = await source("workbench");
  const { presets } = await source("profile-presets");
  const { get, env, calls } = setup("", ["core", "workflows", "profiles"],
    (session, _watch, ...args) => createWorkbench(session, () => undefined, ...args));
  const role = presets[4];
  env.roles = () => ({ profiles: [role.name, role.name + "-2"].map(profile_id => ({
    scope: "global", revision, profile_id, kind: role.kind, state: "active", display_name: role.name,
  })), truncated: false });
  get("open-workflows").click();
  await tick();
  get("manage-profiles").click();
  await tick();
  menuItems(get("profiles-directory").querySelector(".stars-new"))[2].click();
  await tick();
  const card = get("profile-library").querySelectorAll("article").find(item => item.textContent.includes(role.name));
  assert.ok(button(card, "View saved role"));
  button(card, "Create from preset…").click();
  await tick();
  const editor = get("profiles-panel").querySelector(".profile-management");
  assert.ok(editor.open);
  assert.ok(editor.querySelectorAll("input").some(field => field.value === role.name + "-3"));
  assert.ok(editor.querySelectorAll("textarea").some(field => field.value === role.prompt));
  assert.ok(!calls.some(call => call.method.endsWith("_save") || call.method === "profile_get"));
});

test("blank and basic chains stay independent of the six presets", async () => {
  for (const basic of [false, true]) {
    const { ui, panel, create, calls, writes } = setup("A", ["core", "workflows", "profiles"]);
    ui.open();
    await tick();
    menuItems(create)[Number(basic)].click();
    await tick();
    const editor = panel.querySelector(".workflow-management");
    const cards = editor.querySelectorAll(".workflow-card");
    assert.equal(cards.length, basic ? 2 : 0);
    const wires = editor.querySelectorAll("g").filter(item => item.dataset.kind);
    assert.deepEqual(wires.map(w => w.dataset.kind), basic ? ["summary"] : []);
    if (basic) {
      assert.match(cards[0].textContent, /Star/);
      assert.match(cards[1].textContent, /Planet/);
      assert.match(wires[0].textContent, /Delegate · Task summary/);
    }
    assert.ok(!calls.some(call => call.method === "profile_get" || call.method === "workflow_start"));
    assert.deepEqual(writes, []);
  }
});

test("changing a blank draft's scope preserves fields, rechecks role winners and ignores stale checks", async () => {
  const { session, env, ui, panel, create, get } = setup("A", ["core", "workflows", "profiles"]);
  env.page = () => ({ workflows: [row], truncated: false });
  ui.open();
  await tick();
  menuItems(create)[0].click();
  const dialog = panel.querySelector(".workflow-management");
  const choice = dialog.querySelector(".workflow-title").querySelector("select");
  assert.equal(choice.value, "global");
  const name = dialog.querySelector(".workflow-rename");
  name.value = "Keep";
  name.oninput();
  choice.value = "project";
  choice.onchange();
  assert.equal(name.value, "Keep");
  assert.equal(dialog.querySelector(".workflow-edit-note").hidden, false);
  assert.match(dialog.querySelector("header").textContent, /Project/);
  const draft = createWorkflowDraft("global");
  assert.deepEqual(draft.graph.limits, { default_node_retries: 2, max_reworks_per_edge: 4, max_total_attempts: 128 });
  const editor = createWorkflowGraphEditor(draft, session, () => true, { edgeState() {} });
  const attempts = editor.fields.querySelector(".workflow-settings").querySelectorAll("input").find(field => field.inputMode === "numeric");
  assert.deepEqual([attempts.min, attempts.max, attempts.step, attempts.value], ["1", "1024", "1", "128"]);
  assert.equal(attempts.getAttribute("list"), editor.fields.querySelector("datalist").id);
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
  session.isArchived = () => false;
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

test("an unconfirmed write requires a fresh effects check for shortcuts and full decisions, except termination", async () => {
  const { controls, view, writes, sync } = blocked();
  view.pending.reason = "write_unconfirmed";
  view.pending.actions = ["continue", "amend", "terminate"];
  sync();
  const box = () => controls.shortcuts.querySelector("input");
  const resume = () => button(controls.shortcuts, "Continue");
  assert.equal(resume().disabled, true);
  assert.equal(button(controls.shortcuts, "Terminate instance").disabled, false);
  const form = controls.element.querySelector("fieldset");
  const select = form.querySelector("select");
  select.value = "continue";
  select.onchange();
  form.onchange();
  const send = form.querySelector("button");
  assert.equal(send.disabled, true);
  box().checked = true;
  box().onchange();
  assert.equal(send.disabled, false);
  assert.equal(resume().disabled, false);
  view.state_seq = "51";
  sync();
  send.click();
  assert.equal(resume().disabled, true);
  assert.equal(writes.length, 0);
  box().checked = true;
  box().onchange();
  resume().click();
  await tick();
  assert.equal(writes.length, 1);
  assert.equal(writes[0].params.pending_id, view.pending.pending_id);
  assert.equal(writes[0].params.expected_state_seq, "51");
  assert.deepEqual(writes[0].params.args, {});
});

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
    assert.equal(ctx.controls.updateBlockers().length, code === "run_unresolved" ? 1 : 0);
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

function amending(t) {
  const context = blocked();
  const { controls } = context;
  document.body.append(controls.element);
  globalThis.HTMLSelectElement = class extends Element {};
  t.after(() => { delete globalThis.HTMLSelectElement; });
  document.createElement = tag => Object.assign(tag === "select" ? new HTMLSelectElement(tag) : new Element(tag),
    { validity: { badInput: false } });
  const form = controls.element.querySelector("fieldset");
  const field = text => form.querySelectorAll("label").find(n => n.textContent.startsWith(text)).querySelector("select");
  const editor = () => form.querySelector("textarea");
  const adjust = () => button(controls.shortcuts, "Adjust parameters").click();
  function select(node) {
    const target = field("Next attempt");
    target.value = node;
    target.onchange();
    form.onchange();
  }
  function type(text) {
    editor().value = text;
    editor().oninput();
    form.oninput();
  }
  return { ...context, form, field, editor, adjust, select, type,
    apply: () => button(form, "Apply changes and continue").click() };
}

test("a selected planet can raise limits without sending an empty input or model override", async t => {
  const { view, writes, adjust, select, field, apply } = amending(t);
  view.state.remaining_attempts = 3;
  adjust();
  field("Planet retries").value = "3";
  select("planet");
  apply();
  await tick();
  assert.deepEqual(writes[0].params.args, { max_retries: { planet: 3 } });
});

test("next input follows the verified decision and node across projects, actions and physical head changes without choosing a decision", t => {
  const { controls, view, session, form, field, adjust, select, type, editor, calls, sync } = amending(t);
  const original = "  private planet\ntext  ";
  const invalid = "星".repeat(43691);
  adjust();
  select("planet");
  type(original);
  select("star");
  assert.equal(editor().value, "");
  type(invalid);
  assert.ok(button(form, "Apply changes and continue").disabled);
  select("planet");
  assert.equal(editor().value, original);
  const stale = editor();
  const action = field("Handle pending decision");
  action.value = "terminate";
  action.onchange();
  form.onchange();
  stale.value = "detached";
  stale.oninput();
  adjust();
  assert.equal(editor().value, invalid);
  field("Planet retries").value = "3";
  const other = { ...view, tree_id: "f".repeat(32), workspace: "B" };
  session.workspace = other.workspace;
  session.selectedTree = other.tree_id;
  controls.update(other, assert.fail);
  adjust();
  select("planet");
  assert.equal(editor().value, "");
  type("B only");
  controls.update(undefined, assert.fail);
  const blockers = controls.updateBlockers();
  assert.equal(blockers.length, 2);
  assert.deepEqual(blockers.map(b => b.target), [view, other].map(task => ({ kind: "progress", workspace: task.workspace, tree: task.tree_id })));
  assert.ok(blockers.some(b => b.location.includes(view.tree_id) && b.location.includes("planet") && b.location.includes("star")));
  assert.doesNotMatch(JSON.stringify(blockers), /private planet|星|B only/);
  session.workspace = view.workspace;
  session.selectedTree = view.tree_id;
  const origin = new Element("button");
  origin.focus();
  view.head_seq = "54";
  sync();
  assert.equal(field("Handle pending decision").value, "");
  assert.equal(editor(), undefined);
  assert.match(controls.element.textContent, /Next input/);
  adjust();
  assert.equal(document.activeElement, origin);
  assert.equal(field("Planet retries").value, "");
  assert.equal(field("Next attempt").value, "star");
  assert.equal(editor().value, invalid);
  assert.ok(button(form, "Apply changes and continue").disabled);
  type("");
  select("planet");
  assert.equal(editor().value, original);
  type("");
  sync();
  adjust();
  assert.equal(field("Next attempt").value, "");
  assert.equal(controls.updateBlockers().length, 1);
  session.isRemoved = tree => tree === other.tree_id;
  controls.updateReceipt();
  assert.deepEqual(controls.updateBlockers(), []);
  assert.deepEqual(calls, []);
});

test("next input uses the indexed worktree owner even after a late alias registration and never recovers the chosen model", t => {
  const { controls, view, session, form, adjust, select, type, editor, sync, calls } = amending(t);
  const index = new ThreadSession(assert.fail, assert.fail);
  session.directoryKey = path => index.directoryKey(path);
  const alias = "E:\\Checkout", workspace = "D:\\Worktree";
  const branch = { project_id: "a".repeat(64), worktree_id: "b".repeat(32), worktree_state: "active" };
  index.rememberProject(alias, branch);
  view.graph.profiles = [{ default_slot: true, ref: view.graph.nodes[1].profile_ref }];
  session.workspace = view.workspace = alias;
  sync();
  adjust();
  select("planet");
  type("private branch");
  const menu = form.querySelector(".model-menu");
  menu.dispatchEvent(Object.assign(new Event("beforetoggle"), { newState: "open" }));
  menu.showPopover();
  const model = menu.querySelector("input");
  model.value = "provider/other";
  model.oninput();
  button(menu, "Use manual entry").click();
  assert.match(form.textContent, /provider\/other/);
  controls.update(undefined, assert.fail);
  session.workspace = view.workspace = workspace;
  sync();
  adjust();
  select("planet");
  assert.equal(editor().value, "");
  index.indexWorkspace({ ...branch, workspace, workspace_key: "d".repeat(64) });
  sync();
  adjust();
  assert.equal(editor().value, "private branch");
  assert.doesNotMatch(form.textContent, /provider\/other/);
  type("");
  assert.deepEqual(controls.updateBlockers(), []);
  assert.deepEqual(calls, []);
});

test("next input survives a permission gap and same-instance reconnect, and expires with the original decision or instance", t => {
  const { controls, view, session, ack, adjust, select, type, editor, sync, calls } = amending(t);
  adjust();
  select("planet");
  type("  \n ");
  session.connection = { status: "disconnected" };
  controls.update(undefined, assert.fail);
  session.connection = { status: "connected", negotiated: { ...ack, capabilities: ["core"] } };
  sync();
  assert.equal(editor(), undefined);
  assert.equal(controls.updateBlockers().length, 1);
  session.connection = { status: "connected", negotiated: { ...ack } };
  sync();
  adjust();
  assert.equal(editor().value, "  \n ");
  for (const replacement of [
    { state_seq: "51" },
    { pending: { ...view.pending, pending_id: "1".repeat(32) } },
    { pending: { ...view.pending, pending_id: "1".repeat(32), run_id: "2".repeat(32) } },
  ]) {
    type("private");
    Object.assign(view, replacement);
    sync();
    assert.deepEqual(controls.updateBlockers(), []);
    adjust();
    select("planet");
    assert.equal(editor().value, "");
  }
  type("consumed elsewhere");
  controls.update({ ...view, state_seq: "52", pending: undefined }, assert.fail);
  assert.deepEqual(controls.updateBlockers(), []);
  view.state_seq = "53";
  sync();
  adjust();
  select("planet");
  type("original instance");
  controls.update(undefined, assert.fail);
  session.connection = { status: "connected", negotiated: { ...ack, instance_id: "5".repeat(32) } };
  controls.updateReceipt();
  assert.deepEqual(controls.updateBlockers(), []);
  assert.deepEqual(calls, []);
});

test("a terminal summary releases only its own hidden next input and detaches an expired editor", t => {
  const { controls, session, view, adjust, select, type, editor, calls } = amending(t);
  adjust();
  select("star");
  type("original");
  const other = { ...view, tree_id: "f".repeat(32), workspace: "B" };
  session.workspace = other.workspace;
  session.selectedTree = other.tree_id;
  controls.update(other, assert.fail);
  adjust();
  select("planet");
  type("other");
  const field = editor();
  controls.workflowFinished(view.tree_id);
  assert.equal(editor(), field);
  assert.equal(editor().value, "other");
  assert.deepEqual(controls.updateBlockers().map(b => b.location), ["B · " + other.tree_id + " · planet"]);
  controls.workflowFinished(other.tree_id);
  field.value = "stale";
  field.oninput();
  assert.equal(editor(), undefined);
  assert.deepEqual(controls.updateBlockers(), []);
  assert.deepEqual(calls, []);
});

test("a terminal decision drops next input but keeps the in-flight and unknown receipt until verified", async t => {
  const { controls, view, env, adjust, select, type, apply, writes } = amending(t);
  const result = Promise.withResolvers();
  env.decide = () => result.promise;
  adjust();
  select("planet");
  type("private");
  apply();
  await tick();
  controls.workflowFinished(view.tree_id);
  const checkLock = () => assert.deepEqual(controls.updateBlockers().map(b => b.location), [view.workspace + " · " + view.tree_id]);
  checkLock();
  result.reject({ code: "run_unresolved", request_id: "a".repeat(32) });
  await tick();
  controls.workflowFinished(view.tree_id);
  checkLock();
  controls.update({ ...view, state_seq: "51", pending: undefined, state: { completed: true } }, assert.fail);
  assert.match(controls.element.textContent, /Outcome unknown/);
  assert.doesNotMatch(controls.element.textContent, /private/);
  button(controls.element, "I verified the original request · Unlock").click();
  assert.deepEqual(controls.updateBlockers(), []);
  assert.equal(writes.length, 1);
});

test("a decision keeps only next input across non-send, refusal and verification, then clears all nodes on success", async t => {
  const { controls, env, view, writes, form, adjust, select, type, editor, apply, sync, get } = amending(t);
  const original = "  private planet\ntext  ";
  adjust();
  select("star");
  type("not selected");
  select("planet");
  type(original);
  env.prepare = () => { throw { code: "not_connected" }; };
  apply();
  await tick();
  assert.deepEqual(writes, []);
  assert.equal(editor().value, original);
  delete env.prepare;
  env.decide = request_id => { throw { code: "invalid_input", request_id }; };
  apply();
  await tick();
  assert.equal(form.disabled, false);
  sync();
  adjust();
  assert.equal(editor().value, original);
  env.decide = request_id => { throw { code: "run_unresolved", request_id }; };
  apply();
  await tick();
  assert.ok(form.disabled);
  assert.doesNotMatch(get("interaction-receipts").textContent + JSON.stringify(controls.updateBlockers()), /private planet|not selected/);
  controls.update(undefined, assert.fail);
  let refreshed = 0;
  controls.update({ ...view }, () => refreshed++);
  assert.ok(form.disabled);
  adjust();
  assert.equal(editor(), undefined);
  assert.equal(writes.length, 2);
  button(controls.element, "I verified the original request · Unlock").click();
  adjust();
  assert.equal(editor().value, original);
  delete env.decide;
  apply();
  await tick();
  assert.equal(writes.length, 3);
  for (const { params } of writes) assert.deepEqual(params.args, { node_id: "planet", input: original });
  assert.equal(refreshed, 1);
  assert.deepEqual(controls.updateBlockers(), []);
  assert.ok(form.disabled);
});

test("an older decision graph or a late receipt cannot replace a newer input", async t => {
  const { controls, env, view, form, adjust, select, type, editor, apply, writes } = amending(t);
  const response = Promise.withResolvers();
  env.decide = () => response.promise;
  adjust();
  select("planet");
  type("original");
  const stale = editor();
  apply();
  await tick();
  const next = { ...view, state_seq: "51", pending: { ...view.pending, pending_id: "3".repeat(32) } };
  controls.update(next, assert.fail);
  assert.ok(form.disabled);
  response.resolve(null);
  await tick();
  adjust();
  select("planet");
  assert.equal(editor().value, "");
  type("newer");
  stale.value = "obsolete";
  stale.oninput();
  controls.update(view, assert.fail);
  assert.equal(editor().value, "newer");
  controls.update({ ...next }, assert.fail);
  adjust();
  assert.equal(editor().value, "newer");
  assert.equal(writes.length, 1);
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

function memoryStore(ctx) {
  const data = new Map();
  const before = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
  ctx.after(() => {
    if (before) Object.defineProperty(globalThis, "localStorage", before);
    else delete globalThis.localStorage;
  });
  Object.defineProperty(globalThis, "localStorage", { configurable: true, value: {
    get length() { return data.size; }, key: i => [...data.keys()][i],
    getItem: key => data.get(key) ?? null,
    setItem: (key, value) => data.set(key, value), removeItem: key => data.delete(key),
  } });
  return data;
}

test("a single-use launch ticket is recorded before dispatch and survives a restart without replay or automatic follow", async ctx => {
  const data = memoryStore(ctx);
  const { session, starts, env, writes, calls, ack, run } = await overview(project, readRun);
  const form = await run();
  task("Original task");
  const draft = starts.direct.draftFor(project, globalRef);
  const ticket = { method: "workflow_start", request_id: "c".repeat(32), origin_instance: ack.instance_id };
  let atDispatch;
  env.submit = () => {
    atDispatch = [...data.values()].map(value => JSON.parse(value)).find(item => item.receipt);
    throw Error("lost");
  };
  button(form, start).click();
  await tick();
  assert.deepEqual(atDispatch.receipt, ticket);
  assert.equal(atDispatch.receiptGeneration, atDispatch.generation);
  assert.equal(starts.direct.locked(draft), true);
  assert.equal(writes.length, 1);
  const prior = calls.length;
  const fresh = await source("workflow-start", 'export { editConnection, checkpoint } from "./edit-queue";');
  session.connection = { status: "connected", negotiated: { ...ack, instance_id: "e".repeat(32) } };
  fresh.editConnection("persistent");
  const restarted = fresh.createWorkflowStart(session, assert.fail);
  restarted.update();
  assert.equal(restarted.records.hidden, false);
  assert.equal(calls.length, prior);
  assert.equal(restarted.direct.draftFor(project, { ...globalRef, revision: "2".repeat(64) }).input, "");
  assert.equal(restarted.direct.draftFor("D:/B", globalRef).input, "");
  const original = restarted.direct.draftFor(project, globalRef);
  assert.equal(original.input, "Original task");
  assert.ok(restarted.direct.locked(original));
  env.receipt = value => ({ state: "done", reply: JSON.stringify({ kind: "result", request_id: value.request_id, value: receipt }) });
  restarted.records.click();
  button(dialog(), "Check original receipt").click();
  await tick();
  assert.deepEqual(calls.slice(prior), [{ method: "get_command_receipt", params: ticket }]);
  assert.equal(original.input, "");
  assert.equal(original.receipts[0].tree_id, receipt.tree_id);
  assert.equal(original.receipts[0].request_id, ticket.request_id);
  assert.equal(fresh.checkpoint().blockers.length, 0);
  assert.deepEqual(env.followed, []);
  assert.equal(writes.length, 1);
});

test("a launch cancelled during reservation has no receipt and cannot be confused with a lost dispatch", async () => {
  const { starts, env, writes, run, session } = await overview(project, readRun);
  const form = await run();
  task("Do not dispatch");
  env.prepare = () => { session.generation++; return "c".repeat(32); };
  button(form, start).click();
  await tick();
  const draft = starts.direct.draftFor(project, globalRef);
  assert.equal(draft.failure.code, "write_not_submitted");
  assert.equal(draft.local.read().receipt, undefined);
  assert.equal(draft.input, "Do not dispatch");
  assert.equal(starts.direct.locked(draft), false);
  assert.equal(writes.length, 0);
});

test("Settings and launch history discard the same input, model and seed without erasing receipts or another project", async ctx => {
  memoryStore(ctx);
  editConnection("persistent");
  const { starts, writes, run, ack } = await overview(project);
  await run();
  const draft = starts.direct.draftFor(project, globalRef);
  const other = starts.direct.draftFor("D:/Other", globalRef);
  draft.receipts.push({ ...receipt, request_id: "c".repeat(32), workspace: project, conditions: [] });
  for (const fromSettings of [true, false]) {
    const field = task("Discard me");
    draft.mainModel = { model: "a/other", driver: "native" };
    draft.attachment = { instance: ack.instance_id, file: new File(["x"], "seed.png", { type: "image/png" }) };
    starts.direct.changed(draft);
    const [discard] = retainedEdits().filter(item => item.location.includes(project));
    other.input = "Keep me";
    starts.direct.changed(other);
    assert.equal(starts.updateBlockers().length, 1);
    if (fromSettings) assert.equal(discard.discard(), true);
    else {
      starts.records.click();
      button(dialog(), "Discard this draft").click();
      assert.match(dialog().textContent, new RegExp(receipt.tree_id));
      dialog().close();
    }
    assert.equal(draft.mainModel, undefined);
    assert.equal(draft.attachment, undefined);
    assert.equal(draft.input, "");
    assert.equal(field.value, "");
    assert.equal(draft.receipts.length, 1);
    assert.equal(draft.local.read(), undefined);
    assert.equal(other.input, "Keep me");
    assert.deepEqual(starts.updateBlockers(), []);
    assert.equal(checkpoint().blockers.length, 1);
  }
  assert.equal(retainedEdits()[0].discard(), true);
  assert.equal(checkpoint().blockers.length, 0);
  assert.deepEqual(writes, []);
});

test("a stale Settings discard cannot remove a reserved, unresolved or newer launch", async ctx => {
  memoryStore(ctx);
  editConnection("persistent");
  const { starts, env, run, writes } = await overview(project);
  const form = await run();
  task("Original");
  const stale = retainedEdits()[0];
  task("Latest");
  assert.equal(stale.discard(), false);
  const before = retainedEdits()[0];
  const pending = Promise.withResolvers();
  env.prepare = () => pending.promise;
  env.submit = () => { throw Error("lost"); };
  button(form, start).click();
  await tick();
  const draft = starts.direct.draftFor(project, globalRef);
  assert.ok(draft.pending);
  assert.equal(draft.local.read().receipt, undefined);
  assert.equal(before.discard(), false);
  assert.equal(retainedEdits()[0].locked, true);
  pending.resolve("c".repeat(32));
  await tick();
  assert.equal(retainedEdits()[0].discard(), false);
  assert.equal(draft.input, "Latest");
  assert.equal(draft.local.read().receipt.request_id, "c".repeat(32));
  assert.equal(writes.length, 1);
  const reply = Promise.withResolvers();
  env.receipt = () => reply.promise;
  starts.records.click();
  button(dialog(), "Check original receipt").click();
  await tick();
  assert.equal(retainedEdits()[0].discard(), false);
  draft.input = "Newer shared input";
  draft.edit++;
  starts.direct.changed(draft);
  reply.resolve({ state: "done", reply: JSON.stringify({ kind: "result", request_id: "c".repeat(32), value: receipt }) });
  await tick();
  assert.equal(draft.input, "Newer shared input");
  assert.equal(draft.local.read().raw.input, "Newer shared input");
  assert.equal(draft.local.read().receipt, undefined);
  assert.equal(draft.receipts.length, 1);
  assert.equal(before.discard(), false);
  assert.equal(retainedEdits()[0].discard(), true);
  assert.equal(draft.receipts[0].tree_id, receipt.tree_id);
  assert.equal(writes.length, 1);
});

test("clearing input internally keeps the seed, while an explicit Settings discard also clears the live picker", async ctx => {
  const data = memoryStore(ctx);
  editConnection("persistent");
  const { starts, env, ack, run, writes } = await overview(project, [...readRun, "media"]);
  const saved = env.saved();
  saved.workflow.nodes[0].outputs = [{ port_id: "picture", modality: "image", type_id: "seed" }];
  env.saved = () => saved;
  const draft = starts.direct.draftFor(project, globalRef);
  draft.attachment = { instance: ack.instance_id, file: new File(["x"], "private.png", { type: "image/png" }) };
  const form = await run();
  task("Inspect");
  assert.ok(form.querySelector(".image-remove"));
  task("");
  assert.equal(retainedEdits().length, 0);
  assert.equal(draft.attachment.file.name, "private.png");
  assert.equal(starts.updateBlockers().length, 1);
  task("Inspect again");
  assert.ok(![...data.values()].some(value => value.includes("private.png")));
  assert.equal(retainedEdits()[0].discard(), true);
  assert.equal(form.querySelector(".image-remove"), undefined);
  assert.equal(draft.attachment, undefined);
  assert.deepEqual(starts.updateBlockers(), []);
  assert.equal(checkpoint().blockers.length, 0);
  assert.deepEqual(writes, []);
});

test("a completed delete with a recreated object is a conflict, not an unresolved ticket", async ctx => {
  memoryStore(ctx);
  const { ui, env, list, writes, panel } = setup(project);
  env.page = () => ({ workflows: [enabled], truncated: false });
  env.reply = () => {
    env.applied = { ...env.applied, revision: "e".repeat(64), workflow: graph() };
    throw Error("lost");
  };
  ui.open();
  await tick();
  menuItems(list.querySelector(".context-trigger")).find(item => item.classList.contains("danger")).click();
  await tick();
  document.body.querySelector(".stars-confirm").querySelector(".danger").click();
  await tick();
  const bar = panel.querySelector(".stars-feedback");
  env.receipt = ({ request_id }) => ({ state: "done", reply: JSON.stringify({ kind: "result", request_id,
    value: { workflow_write: { scope: "global", workflow_id: globalRef.workflow_id, revision: "absent" } } }) });
  button(bar, "Check original receipt").click();
  await tick();
  assert.match(bar.textContent, /original request completed/i);
  assert.equal(retainedEdits()[0].locked, false);
  assert.equal(retainedEdits()[0].discard(), true);
  assert.deepEqual(writes.map(item => item.method), ["workflow_delete"]);
});

test("Chinese port type search cannot flush a restored chain without a graph edit", async ctx => {
  const data = memoryStore(ctx);
  async function open() {
    const setupWindow = setup(project);
    const { ui, env, list, panel } = setupWindow;
    env.page = () => ({ workflows: [enabled], truncated: false });
    const workflow = graph();
    workflow.nodes[0].outputs = [{ port_id: "output", type_id: "report", modality: "text" }];
    env.saved = () => ({ scope: "global", revision, workflow });
    ui.open();
    await tick();
    menuItems(list.querySelector(".context-trigger")).find(item => item.textContent === "Edit").click();
    await tick();
    return { ...setupWindow, editor: panel.querySelector(".workflow-management") };
  }
  const first = await open();
  first.editor.querySelector(".workflow-name").click();
  const name = first.editor.querySelector(".workflow-rename");
  first.editor.dispatchEvent(new Event("compositionstart"));
  name.value = "保留的改动";
  name.oninput();
  await freshWindow();
  const { editor, writes } = await open();
  const previous = [...data];
  assert.match(editor.querySelector(".workflow-name").textContent, /保留的改动/);
  editor.querySelector(".workflow-card").click();
  const menu = editor.querySelector(".workflow-port-type").querySelector(".choice-menu");
  menu.showPopover();
  const search = menu.querySelector("input");
  editor.dispatchEvent(new Event("compositionstart"));
  search.value = "报告";
  search.oninput();
  editor.dispatchEvent(new Event("compositionend"));
  menu.hidePopover();
  editor.dispatchEvent(new Event("focusout"));
  await tick();
  assert.deepEqual(writes, []);
  assert.deepEqual([...data], previous);
});

test("a copied chain has independent editable identity before creation and after retaining a later conflict", async ctx => {
  const data = memoryStore(ctx);
  const { ui, panel, env, list, writes } = setup(project);
  const sourceID = "z".repeat(59) + " copy";
  env.page = () => ({ workflows: [{ ...enabled, workflow_id: sourceID, display_name: "Sample" },
    { ...enabled, workflow_id: "z".repeat(57) + " copy 2", display_name: "Sample copy 2" }]
    .sort((a, b) => a.workflow_id < b.workflow_id ? -1 : 1), truncated: false });
  env.saved = params => {
    if (params.workflow_id !== sourceID) throw { code: "not_found" };
    return { scope: "global", revision, workflow: { ...graph(), workflow_id: sourceID, display_name: "Sample", workflow_preset: "quick" } };
  };
  ui.open();
  await tick();
  const duplicate = () => {
    const menu = list.querySelectorAll(".context-trigger").at(-1);
    menuItems(menu).find(item => item.textContent === "Duplicate chain").click();
  };
  duplicate();
  await tick();
  const editor = panel.querySelector(".workflow-management");
  const id = editor.querySelector(".workflow-settings").querySelector("input");
  assert.equal(id.value, "z".repeat(57) + " copy 3");
  assert.equal(id.readOnly, false);
  const name = editor.querySelector(".workflow-rename");
  assert.equal(name.value, "Sample copy 3");
  id.value = sourceID;
  id.oninput();
  button(editor, "Create chain").click();
  await tick();
  assert.equal(writes.length, 0);
  assert.match(editor.textContent, /different chain ID/);
  id.value = "new-copy";
  id.oninput();
  name.value = "Separate";
  name.oninput();
  name.onblur();
  await tick();
  assert.equal(writes.length, 0);
  const create = button(editor, "Create chain");
  create.click();
  create.click();
  await tick();
  assert.equal(writes.length, 1);
  assert.equal(writes[0].params.expected_revision, "absent");
  assert.equal(writes[0].params.workflow_id, "new-copy");
  assert.equal(writes[0].params.workflow.display_name, "Separate");
  assert.equal(writes[0].params.workflow.workflow_preset, undefined);
  assert.equal(id.readOnly, true);
  const current = "e".repeat(64);
  env.reply = () => {
    env.applied = { ...env.applied, revision: current, workflow: { ...env.applied.workflow, display_name: "External" } };
    throw Error("lost");
  };
  editor.querySelector(".workflow-name").click();
  name.value = "My second edit";
  name.oninput();
  name.onblur();
  await tick();
  assert.equal(writes.length, 2);
  env.receipt = ({ request_id }) => ({ state: "done", reply: JSON.stringify({ kind: "result", request_id,
    value: { workflow_write: { scope: "global", workflow_id: "new-copy", revision: "d".repeat(64), state: "active" } } }) });
  button(editor, "Check original receipt").click();
  await tick();
  assert.equal(button(editor, "Check original receipt"), undefined);
  button(editor, "Reload original target").click();
  await tick();
  assert.match(editor.textContent, /External/);
  button(editor, "Keep draft and edit this version").click();
  await tick();
  assert.equal(writes.length, 2);
  const [[key, value]] = [...data].filter(([key]) => key.startsWith("starscode.edit."));
  assert.deepEqual(JSON.parse(key.slice("starscode.edit.v1.".length)), [true, project, "global", "workflow", "new-copy", ""]);
  assert.equal(JSON.parse(value).base, current);
  assert.equal(JSON.parse(value).safe.graph.display_name, name.value);
  delete env.reply;
  editor.querySelector(".workflow-name").click();
  name.value = "Third edit";
  name.oninput();
  name.onblur();
  await tick();
  assert.equal(writes[2].params.workflow_id, "new-copy");
  assert.equal(writes[2].params.expected_revision, current);
});

test("multiple missing F2 saves have independent receipt checks after a restart with no catalog rows", async ctx => {
  memoryStore(ctx);
  const first = setup(project);
  const ids = [globalRef.workflow_id, "second"];
  first.env.page = () => ({ workflows: ids.map(workflow_id => ({ ...enabled, workflow_id })), truncated: false });
  first.env.saved = ({ workflow_id }) => ({ scope: "global", revision, workflow: { ...graph(), workflow_id } });
  first.env.prepare = () => (first.writes.length ? "d" : "c").repeat(32);
  first.env.reply = () => null;
  first.ui.open();
  await tick();
  for (const row of first.list.querySelectorAll(".stars-row")) {
    row.parentElement.onkeydown({ key: "F2", target: row, preventDefault() {} });
    const field = first.list.querySelector(".stars-rename");
    field.value = "Keep the new name";
    field.oninput({ isComposing: false });
    field.onblur();
    await tick();
  }
  assert.equal(first.writes.length, 2);
  await freshWindow();
  editConnection("persistent");
  const current = setup(project);
  current.env.saved = () => { throw { code: "not_found" }; };
  current.env.receipt = ({ request_id }) => {
    const workflow_id = first.writes[Number(request_id.startsWith("d"))].params.workflow_id;
    return { state: "done", reply: JSON.stringify({ kind: "result", request_id,
      value: { workflow_write: { scope: "global", workflow_id, state: "active", revision: "d".repeat(64) } } }) };
  };
  current.ui.open();
  await tick();
  const bar = current.panel.querySelector(".stars-feedback");
  assert.equal(current.list.querySelector(".stars-row"), undefined);
  assert.ok(!current.calls.some(call => call.method === "get_command_receipt"));
  button(bar, "Next receipt").click();
  button(bar, "Check original receipt").click();
  await tick();
  assert.equal(retainedEdits().filter(item => item.locked).length, 1);
  button(bar, "Check original receipt").click();
  await tick();
  assert.match(bar.textContent, /original request completed/i);
  assert.deepEqual(current.calls.filter(row => row.method === "workflow_get").map(row => row.params),
    first.writes.toReversed().map(({ params: { workflow_id } }) => ({ workspace: project, scope: "global", workflow_id })));
  assert.equal(retainedEdits().filter(item => !item.locked && !item.ticket).length, 2);
  assert.equal(current.writes.length, 0);
});

test("directory F2 retains invalid composition and only autosaves the corrected physical declaration", async () => {
  const { ui, list, env, writes } = setup(project);
  env.page = () => ({ workflows: [{ ...enabled }], truncated: false });
  env.saved = () => ({ scope: "global", revision, workflow: graph() });
  ui.open();
  await tick();
  const rename = () => {
    const target = list.querySelector(".stars-row");
    target.parentElement.onkeydown({ key: "F2", target, preventDefault() {} });
    return list.querySelector(".stars-rename");
  };
  const field = rename();
  field.dispatchEvent(new Event("compositionstart"));
  field.value = "  ";
  field.oninput({ isComposing: true });
  field.onblur();
  await tick();
  assert.equal(writes.length, 0);
  const restored = rename();
  assert.equal(restored.value, "  ");
  restored.value = "New title";
  restored.oninput({ isComposing: false });
  restored.onblur();
  await tick();
  assert.deepEqual(writes, [{ method: "workflow_save", params: { workspace: project, scope: "global",
    workflow_id: ref.workflow_id, expected_revision: revision, workflow: { ...graph(), display_name: "New title" } } }]);
});

test("invalid budget text and an unfinished edge survive restart without publishing a partial graph", async ctx => {
  const data = memoryStore(ctx);
  async function open() {
    const env = setup(project);
    env.env.page = () => ({ workflows: [enabled], truncated: false });
    env.env.saved = () => ({ scope: "global", revision, workflow: graph() });
    env.ui.open();
    await tick();
    menuItems(env.list.querySelector(".context-trigger")).find(item => item.textContent === "Edit").click();
    await tick();
    const editor = env.panel.querySelector(".workflow-management");
    const total = editor.querySelector(".workflow-settings").querySelectorAll("input").find(field => field.inputMode === "numeric");
    return { ...env, editor, total };
  }
  const first = await open();
  first.total.value = "1e-";
  first.total.oninput();
  button(first.editor, "Connect").click();
  const pending = first.editor.querySelector(".workflow-link-form").querySelector("input");
  pending.value = "My unfinished edge";
  pending.oninput();
  first.editor.querySelector(".workflow-inspector-header").querySelector("button").click();
  assert.ok(button(first.editor, "Resume edge"));
  first.editor.dispatchEvent(new Event("focusout"));
  await tick();
  assert.deepEqual(first.writes, []);
  assert.ok([...data.values()].some(value => value.includes("My unfinished edge") && value.includes("1e-")));
  await freshWindow();
  const second = await open();
  assert.equal(second.total.value, "1e-");
  button(second.editor, "Resume edge").click();
  assert.equal(second.editor.querySelector(".workflow-link-form").querySelector("input").value, "My unfinished edge");
  button(second.editor, "Cancel addition").click();
  await tick();
  assert.equal(second.writes.length, 0);
  assert.match(second.editor.textContent, /1 to 1,024/);
  second.total.value = "129";
  second.total.oninput();
  second.editor.dispatchEvent(new Event("focusout"));
  await tick();
  assert.equal(second.writes.length, 1);
  assert.equal(second.writes[0].params.workflow.limits.max_total_attempts, 129);
  assert.deepEqual(second.writes[0].params.workflow.edges, graph().edges);
});
