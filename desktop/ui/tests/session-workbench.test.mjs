import assert from "node:assert/strict";
import { test } from "node:test";
import { source, productionOutput, markup, menuItems } from "./test-bundle.mjs";

// Keep controllers that share session state in one module instance.
const controllers = [
  'export { ThreadSession } from "./session";',
  'export { createNavigation } from "./navigation";',
  'export { createCommandPalette } from "./command-palette";',
  'export { createSessionActions } from "./session-actions";',
  'export { createWorkspaceStatus } from "./workspace-status";',
  'export { createWorkspacePicker } from "./workspace-picker";',
  'export { createWorkflowProgress } from "./workflow-progress";',
  'export { createWorkflowRuns } from "./workflow-runs";',
  'export { createMCPSettings } from "./mcp-settings";',
  'export { createHttpModels } from "./provider-inspection";',
  'export { connectProviders, refreshProviders, setRefreshMinutes, settingsRevision } from "./provider-refresh";',
  'export { savedCatalog } from "./settings-choices";',
  'export { clearInspections, httpCredentialsReady, inspectionSlot } from "./discovery-cache";',
  'export { createSessionQuota, mountQuotas } from "./official-quotas";',
  'export { createUsageCenter } from "./usage-center";',
  'export { createModelUsage } from "./model-usage";',
  'export { createProfileUsage } from "./profile-usage";',
  'export { validMainConnection, supportsMethod } from "./protocol-helpers";',
  'export { capabilityGroups } from "./types";',
].join("\n");
const settle = () => new Promise(resolve => setImmediate(resolve));
const workspace = "C:\\project", tree_id = "1".repeat(32), run_id = "2".repeat(32), instance_id = "a".repeat(32);
const at = "2026-01-01T00:00:00Z";
const row = { tree_id, title: "First", head_seq: "9", updated_at: at, agent: "native", state: "completed" };
const target = { workspace, tree_id, base_head_seq: row.head_seq };
const primary = "b".repeat(32);
let instance = 0;

// Only the DOM operations used by these controllers. Clicks bubble to the delegated row handler.
class Element {
  constructor(tag, className = "") { this.tag = tag; this.className = className; }
  children = []; attributes = {}; dataset = {}; style = {}; events = {};
  hidden = false; disabled = false; open = false; scrollTop = 0; value = "";
  get isConnected() { return document.body.contains(this); }
  get childElementCount() { return this.children.filter(node => node instanceof Element).length; }
  get firstElementChild() { return this.children[0]; }
  get nextElementSibling() { return this.parentElement.children[this.parentElement.children.indexOf(this) + 1]; }
  get selectedIndex() { return this.children.findIndex(option => option.value === this.value); }
  get options() { return this.children; }
  get validity() { return { badInput: false }; }
  get textContent() { return this.children.map(n => n.textContent ?? n).join(""); }
  set textContent(text) { this.replaceChildren(...(text ? [text] : [])); }
  classList = {
    contains: key => this.className.split(" ").includes(key),
    add: key => { if (!this.classList.contains(key)) this.className += " " + key; },
    remove: key => { this.className = this.className.split(" ").filter(k => k !== key).join(" "); },
    toggle: (key, on) => on ? this.classList.add(key) : this.classList.remove(key),
  };
  setAttribute(key, value) { this.attributes[key] = value; }
  getAttribute(key) { return this.attributes[key]; }
  removeAttribute(key) { delete this.attributes[key]; }
  hasAttribute(key) { return key in this.attributes; }
  getBoundingClientRect() { return { top: 0, bottom: 100, left: 0, right: 100, width: 100, height: 100 }; }
  getClientRects() { return this.hidden ? [] : [{}]; }
  setCustomValidity(message) { this.validationMessage = message; }
  focus() { document.activeElement = this; }
  select() { this.focus(); }
  show() { this.open = true; }
  scrollIntoView() {}
  addEventListener(name, listener) { this.events[name] = listener; }
  click() {
    if (this.disabled) return;
    const event = { target: this, detail: 1, preventDefault() {} };
    for (let node = this; node; node = node.parentElement) {
      node.onclick?.(event);
      node.events.click?.(event);
    }
  }
  showModal() { this.open = true; }
  showPopover() { this.onbeforetoggle?.({ newState: "open" }); this.open = true; }
  hidePopover() { this.open = false; this.onbeforetoggle?.({ newState: "closed" }); }
  close() { this.open = false; this.onclose?.(); }
  contains(node) { return !!node && (node === this || this.contains(node.parentElement)); }
  matches(key) {
    if (key === '[role="tab"]') return this.attributes.role === "tab";
    if (key.includes(", ")) return key.split(", ").some(selector => this.matches(selector));
    if (key === "[hidden]") return this.hidden;
    if (key === "[inert]") return !!this.inert;
    if (key === "button:enabled") return this.tag === "button" && !this.disabled;
    if (key === "*") return true;
    if (key === ".session-quick button") return this.tag === "button" && this.parentElement.matches(".session-quick");
    if (key === "dialog:modal") return this.tag === "dialog" && this.open;
    if (key === "dialog:modal:not(#settings-panel)") return this.matches("dialog:modal") && this.id !== "settings-panel";
    if (key === ":popover-open") return this.open;
    if (key === ":disabled") return this.disabled;
    return key.startsWith(".") ? this.classList.contains(key.slice(1)) : key.startsWith("#") ? this.id === key.slice(1) : this.tag === key;
  }
  closest(key) { return this.matches(key) ? this : this.parentElement?.closest(key); }
  querySelectorAll(key) {
    return this.children.filter(n => n instanceof Element).flatMap(n => [...(n.matches(key) ? [n] : []), ...n.querySelectorAll(key)]);
  }
  querySelector(key) { return this.querySelectorAll(key)[0]; }
  remove() {
    if (this.parentElement) this.parentElement.children.splice(this.parentElement.children.indexOf(this), 1);
    this.parentElement = null;
  }
  insertBefore(node, before) {
    if (node instanceof Element) { node.remove(); node.parentElement = this; }
    this.children.splice(before ? this.children.indexOf(before) : this.children.length, 0, node);
    if (this.tag === "select" && this.children.length === 1) this.value = node.value;
  }
  add(node) { this.insertBefore(node, null); }
  append(...nodes) { nodes.forEach(node => this.add(node)); }
  prepend(node) { this.insertBefore(node, this.children[0]); }
  before(...nodes) { nodes.forEach(node => this.parentElement.insertBefore(node, this)); }
  after(node) { this.parentElement.insertBefore(node, this.nextElementSibling); }
  replaceWith(node) { this.before(node); this.remove(); }
  replaceChildren(...nodes) {
    for (const node of this.children) if (node instanceof Element) node.parentElement = null;
    this.children = [];
    if (this.tag === "select") this.value = "";
    this.append(...nodes);
  }
}

function environment(ctx, capabilities, language) {
  const body = new Element("body"), main = new Element("main"), ids = new Map();
  main.dataset.panel = "agent";
  body.append(main);
  function get(id, tag = "section") {
    if (!ids.has(id)) {
      const node = Object.assign(new Element(tag), { id });
      ids.set(id, node);
      main.append(node);
    }
    return ids.get(id);
  }
  const timers = new Set(), calls = [];
  const requests = name => calls.filter(c => c.method === name).map(c => c.params);
  const handlers = {
    connection_state: () => ({ status: "connected", negotiated: { major: 2, minor: 0, mode: "persistent", instance_id,
      capabilities } }),
    list_workspaces: () => ({ workspaces: [], truncated: false }),
    list_sessions: () => ({ sessions: [row], truncated: false }),
    root_view: () => ({ tree_id, run_id, head_seq: row.head_seq, start_seq: "1", state: "completed",
      selection: { driver: "native", provider: "alpha" }, tree_state: [], pending: [] }),
    subscribe_open: (params, data) => {
      handlers.frame = data.subscription_frame.onmessage;
      handlers.frame({ kind: "boundary", subscription_id: primary, after_seq: params.after_seq, boundary: { head_seq: params.after_seq, mode: "replay" } });
      return primary;
    },
  };
  const globals = {
    Element, HTMLElement: Element, HTMLButtonElement: Element, isTauri: true,
    HTMLSelectElement: class { static [Symbol.hasInstance](node) { return node.tag === "select"; } },
    Option: class extends Element { constructor(text, value) { super("option"); this.textContent = text; this.value = value; } },
    innerWidth: 1920, innerHeight: 1080, MouseEvent: class extends Event {},
    MutationObserver: class { observe() {} disconnect() {} }, ResizeObserver: class { observe() {} disconnect() {} },
    matchMedia: () => ({ matches: true }),
    document: { body, addEventListener() {}, removeEventListener() {}, getElementById: get, createElement: tag => new Element(tag),
      createElementNS: (_, tag) => new Element(tag), createDocumentFragment: () => new Element("fragment"),
      querySelector: key => key === "main" ? main : key === "#compose-stage > .composer" ? get("compose-stage").querySelector(".composer")
        : key.startsWith("#") ? get(key.slice(1)) : body.querySelector(key),
      querySelectorAll: key => body.querySelectorAll(key) },
    window: { addEventListener() {}, removeEventListener() {}, getSelection() {}, __STARSCODE_SYSTEM_LANGUAGE__: language, setTimeout(fn) { timers.add(fn); return fn; },
      clearTimeout(fn) { timers.delete(fn); }, setInterval(fn) { timers.add(fn); return fn; }, clearInterval(fn) { timers.delete(fn); },
      __TAURI_INTERNALS__: { transformCallback: () => ++instance, async invoke(method, args) {
        const data = args.__TAURI_TO_IPC_KEY__?.() ?? args;
        if (data.prepare) return (++instance).toString(16).padStart(32, "0");
        const params = typeof data.params === "string" ? JSON.parse(data.params) : data.params ?? data;
        calls.push({ method, params });
        return handlers[method]?.(params, data) ?? null;
      } } },
  };
  Object.assign(globalThis, globals);
  ctx.after(() => { for (const key of Object.keys(globals)) delete globalThis[key]; });
  return { get, body, handlers, requests, timers };
}

async function setup(ctx, capabilities = ["core"], language = "zh") {
  const env = environment(ctx, capabilities, language);
  const ui = await source("inspector", controllers);
  const session = new ui.ThreadSession(event => env.handlers.render?.(event), () => {});
  await session.connect();
  await settle(); // Let the initial project index finish before choosing a workspace.
  session.workspace = workspace;
  return { ui, session, ...env };
}

function sidebarMarkup({ get, body }) {
  const scroll = get("project-tree", "div");
  scroll.className = "nav-scroll";
  body.append(scroll);
  const tools = get("current-project-actions", "div");
  tools.className = "project-actions";
  tools.append(get("open-editor", "button"), get("create-worktree", "button"), get("new-thread", "button"));
  scroll.before(get("session-search", "input"), get("session-search-info", "p"));
  scroll.append(tools, get("project-info", "p"), get("project-list", "ul"), get("project-more", "button"));
  get("compose-stage").append(new Element("form", "composer"));
}

function sidebar(env) {
  const { ui, session, handlers } = env;
  sidebarMarkup(env);
  const actions = ui.createSessionActions(session);
  const materials = new Element("button");
  materials.hidden = true;
  actions.addSharedContext(materials);
  const nav = ui.createNavigation(session, path => session.openWorkspace(path), path => session.openWorkspace(path),
    (id, { workspace: path }) => path === session.workspace ? session.openTree(id) : session.openWorkspace(path, id), actions.bindRow, assert.fail);
  handlers.render = () => { nav.render(false); actions(); };
  handlers.render();
  return actions;
}

const otherWorkspace = "D:\\source\\project";
const branchPath = "D:\\checkouts\\topic";
const otherTree = "3".repeat(32);
const branchTree = "4".repeat(32);
const starsTree = "5".repeat(32);
const directory = (workspace, key, extra = {}) => ({
  workspace, workspace_key: key.repeat(64), project_id: key.repeat(64), project_root: workspace,
  tree_count: 6, updated_at: at, ...extra,
});
const firstProject = directory(workspace, "1");
const secondProject = directory(otherWorkspace, "2", { branch: "main" });
const branchProject = directory(branchPath, "3", {
  project_id: secondProject.project_id, project_root: otherWorkspace, branch: "topic", worktree_id: "a".repeat(32), worktree_state: "active",
});
const otherRow = { ...row, tree_id: otherTree, title: "Research" };
const branchRow = { ...row, tree_id: branchTree, title: "Topic note", pinned_at: at };
const workflowRow = { ...secondProject, tree_id: starsTree, head_seq: "18", title: "Review", workflow_name: "Review flow", status: "completed" };
const index = (...workspaces) => ({ workspaces, truncated: false });
const page = (...sessions) => ({ sessions, truncated: false });
const findProject = (env, path) => env.get("project-list").querySelectorAll(".project-row").find(button => button.value === path);
const findChat = (env, id) => env.get("project-list").querySelectorAll(".session-row").find(button => button.value === id);

test("Agent model column is opt-in, refreshes visible rows and ignores retired pages and older bindings", async ctx => {
  const env = await setup(ctx, ["core"], "en");
  const { session, handlers, requests } = env;
  const old = Promise.withResolvers();
  handlers.list_workspaces = () => index(firstProject);
  handlers.list_sessions = () => page(row);
  await session.loadProjects();
  await session.loadSessions();
  sidebar(env);
  const chat = () => findChat(env, tree_id);
  const model = () => chat().querySelector(".chat-model").textContent;
  assert.deepEqual(requests("list_sessions"), [{ workspace }]);
  assert.equal(model(), "");
  handlers.list_sessions = () => old.promise;
  session.showSessionModels = true;
  await settle();
  assert.deepEqual(requests("list_sessions").at(-1), { workspace, include_model: true });
  session.showSessionModels = false;
  await settle();
  assert.equal(requests("list_sessions").length, 2);
  handlers.list_sessions = () => page({ ...row, model_ref: "test/vendor/main" });
  session.showSessionModels = true;
  await settle();
  old.resolve(page({ ...row, model_ref: "old/wrong" }));
  await settle();
  assert.equal(model(), "vendor/main");
  assert.match(chat().getAttribute("aria-label"), /test\/vendor\/main/);
  assert.equal(requests("root_view").length, 0);
  assert.equal(requests("turn_usage").length, 0);
  handlers.root_view = () => ({ tree_id, run_id, head_seq: "10", start_seq: "1", state: "completed",
    selection: { driver: "native", model: "other/live", provider: "other" }, tree_state: [], pending: [] });
  await session.openTree(tree_id);
  await settle();
  assert.equal(model(), "live");
  assert.equal(session.sidebarModel(otherWorkspace, { ...row, head_seq: "10", model_ref: "test/vendor/main" }), "test/vendor/main");
  assert.equal(session.sidebarModel(workspace, { ...row, head_seq: "11" }), undefined);
  assert.equal(session.sidebarModel(workspace, { ...row, head_seq: "11", model_ref: "newer/choice" }), "newer/choice");
  session.connection = { status: "disconnected", error: null };
  handlers.render();
  assert.equal(model(), "Last · live");
  session.showSessionModels = false;
  assert.equal(model(), "");
  assert.doesNotMatch(chat().getAttribute("aria-label"), /other\/live/);
});

test("independent project expansion, paged worktrees, loaded-only search and direct cross-directory open", async ctx => {
  const env = await setup(ctx);
  const { session, handlers, get, requests } = env;
  const pending = Promise.withResolvers();
  handlers.list_workspaces = ({ after_key }) => after_key ? index(branchProject)
    : { workspaces: [firstProject, secondProject], truncated: true, next_after_key: secondProject.workspace_key };
  handlers.list_sessions = params => params.workspace === workspace ? page(row)
    : params.workspace === otherWorkspace ? pending.promise : page(branchRow);
  await session.loadProjects();
  await session.loadSessions();
  await session.openTree(tree_id);
  const generation = session.generation;
  const original = session.sessions;
  sidebar(env);
  assert.equal(get("project-list").querySelectorAll(".project-row").length, 2);
  assert.equal(findProject(env, otherWorkspace).querySelector(".nav-name").textContent, otherWorkspace);
  findProject(env, otherWorkspace).click();
  await settle();
  assert.equal(session.sessionsFor(otherWorkspace).busy, true);
  get("project-more").click();
  await settle();
  assert.equal(get("project-list").querySelectorAll(".project-row").length, 2);
  assert.equal(findChat(env, branchTree).getAttribute("aria-current"), "false");
  pending.resolve(page(otherRow, { ...row, tree_id: starsTree, title: "Stars only", tree_kind: "workflow" }));
  await settle();
  assert.deepEqual(get("project-list").querySelectorAll(".session-row").map(button => button.value), [tree_id, branchTree, otherTree]);
  assert.equal(findChat(env, tree_id).getAttribute("aria-current"), "true");
  findProject(env, otherWorkspace).click();
  const search = get("session-search");
  for (const query of ["research", otherTree, "TOPIC", "D:\\source"]) {
    search.value = query;
    search.oninput();
    assert.equal(findProject(env, otherWorkspace).getAttribute("aria-expanded"), "true");
    assert.equal(findProject(env, workspace).closest("li").hidden, true);
    assert.ok(findChat(env, query === "TOPIC" ? branchTree : otherTree));
  }
  search.value = "";
  search.oninput();
  assert.equal(findProject(env, otherWorkspace).getAttribute("aria-expanded"), "false");
  assert.equal(findProject(env, workspace).getAttribute("aria-expanded"), "true");
  assert.equal(session.generation, generation);
  assert.equal(session.sessions, original);
  assert.equal(session.selectedTree, tree_id);
  assert.equal(requests("root_view").length, 1);
  assert.equal(requests("subscribe_open").length, 1);
  assert.equal(requests("unsubscribe").length, 0);
  assert.deepEqual(requests("list_sessions").map(p => p.workspace), [workspace, otherWorkspace, branchPath]);
  findProject(env, otherWorkspace).click();
  handlers.root_view = params => ({ ...params, run_id, head_seq: "9", start_seq: "1", state: "completed",
    selection: { driver: "native" }, tree_state: [], pending: [] });
  findChat(env, branchTree).click();
  await settle();
  assert.equal(session.workspace, branchPath);
  assert.equal(session.sessions, session.sessionsFor(branchPath));
  assert.equal(session.selectedTree, branchTree);
  assert.deepEqual(requests("root_view").at(-1), { workspace: branchPath, tree_id: branchTree });
  assert.equal(requests("subscribe_open").length, 2);
  assert.equal(requests("unsubscribe").length, 1);
  assert.equal(findChat(env, branchTree).getAttribute("aria-current"), "true");
});

test("a workflow-only page keeps its directory cursor and recent fallback never changes the selected list", async ctx => {
  const env = await setup(ctx, ["core"], "en");
  const { session, handlers, get, requests } = env;
  handlers.list_workspaces = () => index(firstProject, secondProject, branchProject);
  handlers.list_sessions = ({ workspace: path, after_id }) => {
    if (path === workspace) return page(row);
    if (path === branchPath) throw { code: "storage_error" };
    return after_id ? page({ ...otherRow, tree_id: "6".repeat(32) })
      : { sessions: [{ ...row, tree_id: starsTree, tree_kind: "workflow" }], truncated: true, next_after_id: starsTree };
  };
  handlers.list_roots = () => ({ roots: [{ root_id: branchTree, updated_at: at }], truncated: false });
  await session.loadProjects();
  await session.loadSessions();
  sidebar(env);
  const group = findProject(env, otherWorkspace).closest("li");
  findProject(env, otherWorkspace).click();
  await settle();
  assert.equal(group.querySelector(".session-row"), undefined);
  assert.equal(session.sessionsFor(otherWorkspace).next, starsTree);
  assert.match(group.textContent, /Partial list/);
  const source = group.querySelectorAll(".session-source").find(button => !button.hidden);
  source.click();
  await settle();
  assert.deepEqual(requests("list_roots"), [{ workspace: branchPath }]);
  assert.equal(session.sessions.recent, false);
  assert.equal(session.sessionsFor(branchPath).recent, true);
  assert.equal(session.sessionsFor(otherWorkspace).next, starsTree);
  group.querySelectorAll(".more").find(button => !button.hidden).click();
  await settle();
  assert.deepEqual(requests("list_sessions").at(-1), { workspace: otherWorkspace, after_id: starsTree });
  assert.equal(group.querySelectorAll(".session-row").length, 2);
  assert.equal(get("session-search").hidden, false);
  assert.equal(session.workspace, workspace);
  assert.equal(requests("root_view").length, 0);
});

test("compact rows label state and controls in English and command results retain the real directory", async ctx => {
  const env = await setup(ctx, ["core"], "en");
  const { session, ui, handlers, get, body } = env;
  handlers.list_workspaces = () => index(firstProject, secondProject);
  handlers.list_sessions = ({ workspace: path }) => path === workspace ? page(row)
    : page({ ...otherRow, state: "running", pinned_at: at });
  await session.loadProjects();
  await session.loadSessions();
  await session.loadDirectory(otherWorkspace);
  sidebar(env);
  findProject(env, otherWorkspace).click();
  const chat = findChat(env, otherTree);
  assert.match(chat.title, /Research.*Pinned.*Running/);
  assert.ok(chat.getAttribute("aria-label").includes(otherWorkspace));
  assert.equal(chat.textContent.includes("Running"), false);
  const [archive, pin, more] = chat.closest("li").querySelectorAll(".session-quick button");
  assert.ok(archive.disabled && pin.disabled);
  assert.equal(pin.getAttribute("aria-pressed"), "true");
  for (const button of [archive, pin, more]) {
    assert.ok(button.title && button.getAttribute("aria-label").includes("Research"));
  }
  const calls = [];
  document.documentElement = new Element("html");
  ui.createCommandPalette(session, { workflow: false }, { canNavigate: () => true, toWorkbench: fn => fn() },
    { canChooseModel: () => false }, { canReadTurn: false }, {}, { openTree: (...args) => calls.push(args) });
  assert.match(get("command-trigger").getAttribute("aria-label"), /Search commands.*Ctrl\+K/);
  assert.ok(get("command-trigger").querySelector("svg"));
  for (const query of ["Research", otherTree]) {
    if (query === otherTree) session.workspace = "";
    get("command-trigger").click();
    const overlay = body.querySelector("#command-palette");
    const search = overlay.querySelector("input");
    search.value = query;
    search.oninput({ stopPropagation() {} });
    const result = overlay.querySelector("li");
    assert.ok(result.textContent.includes(otherWorkspace));
    result.click();
  }
  assert.deepEqual(calls, Array(2).fill([otherTree, { workspace: otherWorkspace }]));
});

test("unselected row writes use its own project, reject stale menus and undo only the original +1 archive", async ctx => {
  const env = await setup(ctx);
  const { session, handlers, body, requests } = env;
  const other = { ...otherRow, head_seq: "9007199254740993" };
  handlers.list_workspaces = () => index(firstProject, secondProject);
  handlers.list_sessions = ({ workspace: path }) => path === workspace ? page(row) : page({ ...other });
  await session.loadProjects();
  await session.loadSessions();
  await session.openTree(tree_id);
  const selected = session.root;
  session.markWorktreeCleaned();
  session.rememberProject(workspace, { ...firstProject, worktree_state: "cleaned" });
  sidebar(env);
  findProject(env, otherWorkspace).click();
  await settle();
  const rowButton = findChat(env, otherTree);
  const trigger = rowButton.closest("li").querySelector(".context-trigger");
  const pin = () => menuItems(trigger).find(item => item.textContent === "置顶");
  const stale = pin();
  other.head_seq = "9007199254740994";
  await session.loadDirectory(otherWorkspace);
  stale.click();
  await settle();
  assert.deepEqual(requests("set_root_pinned"), []);
  pin().click();
  await settle();
  const params = { workspace: otherWorkspace, tree_id: otherTree, base_head_seq: other.head_seq };
  assert.deepEqual(requests("set_root_pinned"), [{ ...params, pinned: true }]);
  rowButton.closest("li").querySelector(".session-quick").querySelector("button").click();
  await settle();
  assert.deepEqual(requests("set_root_archived"), [{ ...params, archived: true }]);
  assert.equal(findChat(env, otherTree), undefined);
  assert.equal(session.root, selected);
  assert.equal(session.workspace, workspace);
  assert.equal(requests("subscribe_open").length, 1);
  handlers.root_view = () => ({ tree_id: otherTree, archived_at: at, head_seq: "9007199254740997" });
  body.querySelector(".session-flash").querySelector("button").click();
  await settle();
  assert.equal(requests("set_root_archived").length, 1);
  assert.deepEqual(requests("root_view").at(-1), { workspace: otherWorkspace, tree_id: otherTree });
  assert.equal(session.root, selected);
});

test("a changed query never overwrites a newer page, restored pin or confirmed removal", async ctx => {
  const { session, handlers } = await setup(ctx);
  const delayed = Promise.withResolvers();
  handlers.list_sessions = () => delayed.promise;
  const retired = session.loadDirectory(otherWorkspace);
  handlers.list_sessions = () => page({ ...otherRow, head_seq: "100", title: "Newer", pinned_at: at });
  await session.loadDirectory(otherWorkspace);
  delayed.resolve(page({ ...otherRow, head_seq: "99" }));
  await retired;
  const list = session.sessionsFor(otherWorkspace);
  assert.equal(list.items.get(otherTree).title, "Newer");
  handlers.list_sessions = () => page({ ...otherRow, head_seq: "99" });
  await session.loadDirectory(otherWorkspace);
  assert.equal(list.items.get(otherTree).pinned_at, at);
  assert.equal(list.items.get(otherTree).head_seq, "100");
  session.removeTree({ workspace: otherWorkspace, tree_id: otherTree, base_head_seq: "100" });
  await settle();
  assert.equal(list.items.has(otherTree), false);
  assert.equal(session.sessions, null);
});

test("cross-project F2 keeps the actual row focused and renames only the opened tree", async ctx => {
  const env = await setup(ctx);
  const { session, handlers, requests, body } = env;
  handlers.list_workspaces = () => index(firstProject, secondProject);
  handlers.list_sessions = ({ workspace: path }) => path === workspace ? page(row) : page(otherRow);
  await session.loadProjects();
  await session.loadSessions();
  await session.openTree(tree_id);
  sidebar(env);
  findProject(env, otherWorkspace).click();
  await settle();
  handlers.root_view = () => ({ tree_id: otherTree, run_id, head_seq: otherRow.head_seq, start_seq: "1", state: "completed",
    selection: { driver: "native" }, tree_state: [], pending: [] });
  const chat = findChat(env, otherTree);
  chat.focus();
  chat.onkeydown({ key: "F2", preventDefault() {} });
  await settle();
  assert.equal(session.workspace, otherWorkspace);
  assert.equal(session.selectedTree, otherTree);
  assert.equal(findChat(env, otherTree), chat);
  const title = chat.closest("li").querySelector("textarea");
  assert.equal(title.value, otherRow.title);
  assert.equal(document.activeElement, title);
  title.value = "x".repeat(100);
  title.oninput();
  const rename = title.closest(".session-rename");
  rename.onkeydown({ key: "Escape", preventDefault() {}, stopPropagation() {} });
  chat.onkeydown({ key: "F2", preventDefault() {} });
  await settle();
  assert.equal(title.value, "x".repeat(100));
  assert.equal(title.getAttribute("aria-invalid"), "true");
  assert.match(rename.textContent, /标题最多 64 个 Unicode 码点、256 个 UTF-8 字节/);
  assert.equal(requests("rename_root").length, 0);
  title.value = "Changed in B";
  title.oninput({ isComposing: true });
  title.onkeydown({ key: "Enter", isComposing: true });
  assert.equal(requests("rename_root").length, 0);
  assert.equal(body.querySelector(".session-rename").querySelector(".primary"), undefined);
  title.oninput();
  title.onkeydown({ key: "Enter", preventDefault() {} });
  await settle();
  assert.deepEqual(requests("rename_root"), [{ workspace: otherWorkspace, tree_id: otherTree, base_head_seq: "9", title: "Changed in B" }]);
  assert.equal(document.activeElement, chat);
});

test("toolbar archive keeps the selected root and subscription, even before the archive event", async ctx => {
  const env = await setup(ctx);
  const { session, requests, body } = env;
  await session.loadSessions();
  await session.openTree(tree_id);
  sidebar(env);
  const generation = session.generation;
  const selected = session.root;
  menuItems(body.querySelector(".session-trigger")).find(button => button.textContent === "归档").click();
  await settle();
  assert.deepEqual(requests("set_root_archived"), [{ ...target, archived: true }]);
  assert.equal(session.selectedTree, tree_id);
  assert.equal(session.generation, generation);
  assert.equal(session.root, selected);
  assert.equal(requests("unsubscribe").length, 0);
  assert.equal(findChat(env, tree_id), undefined);
  assert.equal(env.get("compose-stage").querySelector(".composer").inert, true);
  assert.match(env.get("compose-stage").querySelector(".session-banner").textContent, /归档 · 当前只读 · 正在同步/);
});

test("Stars uses the row directory and the shared locks for pin, archive, undo and restored open", async ctx => {
  const env = await setup(ctx, ["core", "workflows"]);
  const { session, handlers, requests, body } = env;
  handlers.list_workspaces = () => index(firstProject, secondProject);
  await session.loadProjects();
  await session.openTree(tree_id);
  const actions = sidebar(env);
  const updates = [];
  actions.onWorkflowRefresh(target => updates.push(target));
  const target = { workspace: otherWorkspace, tree_id: starsTree, base_head_seq: workflowRow.head_seq };
  const actionsFor = (extra = {}) => actions.workflowActions({ ...workflowRow, ...extra }, () => true);
  assert.equal(actionsFor({ status: "running" }).archive, undefined);
  assert.equal(actionsFor({ status: "needs_decision" }).archive, undefined);
  assert.equal(actionsFor({ status: "waiting" }).items.some(item => item.label === "置顶"), false);
  const pin = actionsFor().items.find(item => item.label === "置顶");
  pin.run();
  await settle();
  assert.deepEqual(requests("set_root_pinned"), [{ ...target, pinned: true }]);
  const latest = { head_seq: "19", pinned_at: at, status: "terminated" };
  const archive = actionsFor(latest).archive;
  archive();
  archive();
  await settle();
  assert.deepEqual(requests("set_root_archived"), [{ ...target, base_head_seq: "19", archived: true }]);
  assert.equal(session.selectedTree, tree_id);
  assert.equal(session.workspace, workspace);
  assert.equal(updates.length, 2);
  handlers.root_view = () => ({ tree_id: starsTree, head_seq: "20", archived_at: at, tree_kind: "workflow" });
  body.querySelector(".session-flash").querySelector("button").click();
  await settle();
  assert.deepEqual(requests("set_root_archived").at(-1), { ...target, base_head_seq: "20", archived: false });
  assert.equal(actionsFor(latest).current(), false);
  assert.equal(session.selectedTree, tree_id);
  body.querySelector(".session-flash").querySelector("button").click();
  assert.equal(session.selectedTree, starsTree);
  assert.equal(session.workspace, otherWorkspace);
  assert.equal(session.workflowTree, true);
  assert.deepEqual(requests("root_view").at(-1), { workspace: otherWorkspace, tree_id: starsTree });
  await settle();
});

test("a cleaned directory and a lost query can never submit a Stars row mutation", async ctx => {
  const env = await setup(ctx, ["core", "workflows"]);
  const { session, requests } = env;
  const actions = sidebar(env);
  let visible = true;
  const live = actions.workflowActions(workflowRow, () => visible);
  live.archive();
  visible = false;
  await settle();
  assert.deepEqual(requests("set_root_archived"), []);
  const clean = actions.workflowActions({ ...workflowRow, worktree_state: "cleaned" }, () => true);
  assert.equal(clean.archive, undefined);
  assert.equal(clean.items.some(item => item.label === "置顶"), false);
  assert.equal(session.canManage(), true);
  assert.equal(session.canManage(otherWorkspace), false);
  assert.equal(clean.current(), true);
  const newer = actions.workflowActions({ ...workflowRow, head_seq: "19", worktree_state: "cleaned" }, () => true);
  assert.equal(clean.current(), false);
  assert.equal(newer.current(), true);
  session.observe({ status: "connected", negotiated: { ...session.connection.negotiated, capabilities: ["core"] } });
  await settle();
  assert.equal(newer.current(), false);
  assert.deepEqual(actions.workflowActions(workflowRow, () => true).items, []);
});

test("an unknown Stars delete stays locked across Settings and can continue only the verified original cleanup", async ctx => {
  const env = await setup(ctx, ["core", "workflows"]);
  const { session, body, handlers, requests } = env;
  const archivedRow = { ...workflowRow, archived_at: at };
  handlers.list_workspaces = () => index(firstProject, secondProject);
  handlers.list_sessions = params => params.archived && params.workspace === otherWorkspace
    ? page({ ...row, tree_id: starsTree, tree_kind: "workflow", head_seq: archivedRow.head_seq, archived_at: at }) : page();
  await session.loadProjects();
  await session.openTree(tree_id);
  const actions = sidebar(env);
  const workflowMenu = () => actions.workflowActions(archivedRow, () => true);
  const deleteItem = () => workflowMenu().items.find(item => item.danger);
  let request_id;
  handlers.delete_root = (_, data) => {
    request_id = data.ticket;
    throw { code: "run_unresolved", request_id };
  };
  deleteItem().run();
  const dialog = body.querySelector("dialog:modal");
  assert.match(dialog.textContent, /永久删除/);
  assert.ok(dialog.textContent.includes(otherWorkspace) && dialog.textContent.includes(starsTree));
  assert.equal(dialog.querySelector("label").hidden, true);
  dialog.querySelector(".danger").click();
  await settle();
  const original = { workspace: otherWorkspace, tree_id: starsTree, base_head_seq: "18" };
  assert.deepEqual(requests("delete_root"), [original]);
  assert.ok(session.deletingTree(starsTree));
  assert.ok(deleteItem().disabled);
  assert.equal(session.selectedTree, tree_id);
  assert.equal(session.deleteBlocked, false);
  const { archived } = actions;
  body.append(archived.page);
  archived.page.hidden = false;
  archived.open();
  await settle();
  const project = archived.page.querySelector("select");
  project.value = otherWorkspace;
  project.onchange();
  await settle();
  assert.equal(archived.page.querySelector(".primary").disabled, true);
  assert.ok(menuItems(archived.page.querySelector(".context-trigger")).every(item => item.disabled));
  const verify = archived.receipts.querySelector(".session-receipt").querySelector("button");
  for (const result of [{ state: "pending" }, { state: "unknown" },
    { state: "done", reply: JSON.stringify({ kind: "result", request_id: "stale", value: {} }) }]) {
    handlers.get_command_receipt = () => ({ command_receipt: result });
    verify.click();
    await settle();
    assert.ok(session.deletingTree(starsTree));
    assert.equal(session.isRemoved(starsTree), false);
    assert.deepEqual(requests("get_command_receipt").at(-1), { method: "delete_root", request_id, origin_instance: instance_id });
    assert.deepEqual(requests("delete_root"), [original]);
  }
  handlers.get_command_receipt = () => ({ command_receipt: { state: "done",
    reply: JSON.stringify({ kind: "error", request_id, code: "delete_incomplete" }) } });
  verify.click();
  await settle();
  assert.ok(session.isRemoved(starsTree));
  assert.equal(workflowMenu().current(), false);
  assert.equal(archived.page.querySelector("li"), undefined);
  project.value = workspace;
  project.onchange();
  await settle();
  session.rememberProject(otherWorkspace, { ...secondProject, worktree_state: "cleaned" });
  handlers.delete_root = () => null;
  verify.click();
  const cleanup = body.querySelector("dialog:modal");
  assert.match(cleanup.textContent, /继续清理已移出/);
  assert.ok(cleanup.textContent.includes(otherWorkspace) && cleanup.textContent.includes(starsTree));
  const check = cleanup.querySelector("input");
  assert.ok(cleanup.querySelector(".danger").disabled);
  check.checked = true;
  check.onchange();
  cleanup.querySelector(".danger").click();
  await settle();
  assert.deepEqual(requests("delete_root"), [original, original]);
  assert.equal(session.workspace, workspace);
  assert.equal(session.selectedTree, tree_id);
  assert.equal(requests("subscribe_open").length, 1);
});

test("an open archive confirmation expires when the original workspace becomes read-only or the head advances", async ctx => {
  const env = await setup(ctx, ["core", "workflows"]);
  const { session, body, handlers, requests } = env;
  handlers.list_workspaces = () => index(firstProject, secondProject);
  await session.loadProjects();
  const actions = sidebar(env);
  const remove = () => actions.workflowActions({ ...workflowRow, archived_at: at }, () => true).items.find(item => item.danger);
  remove().run();
  const dialog = body.querySelector("dialog:modal");
  session.rememberHead({ ...workflowRow, head_seq: "19" });
  actions();
  assert.equal(dialog.open, false);
  assert.equal(remove(), undefined);
  const next = { ...workflowRow, head_seq: "20", archived_at: at };
  actions.workflowActions(next, () => true).items.find(item => item.danger).run();
  assert.equal(dialog.open, true);
  session.rememberProject(otherWorkspace, { ...secondProject, worktree_state: "cleaned" });
  dialog.querySelector(".danger").click();
  actions();
  assert.equal(dialog.open, false);
  await settle();
  assert.deepEqual(requests("delete_root"), []);
});

test("initial load and refresh sort pins across pages while Load more keeps its own cursor", async ctx => {
  const env = await setup(ctx);
  const { session, handlers, get, requests } = env;
  const later = { ...row, tree_id: "3".repeat(32), title: "Later" };
  const pinned = { ...row, tree_id: "4".repeat(32), title: "Pinned", pinned_at: at };
  const newest = { ...row, tree_id: "5".repeat(32), title: "Newest", pinned_at: "2026-01-01T00:00:00.1Z" };
  handlers.list_sessions = ({ after_id }) => !after_id
    ? { sessions: [{ ...row, updated_at: "2026-02-01T00:00:00Z" }], truncated: true, next_after_id: tree_id }
    : after_id === tree_id ? { sessions: [later, { ...pinned }], truncated: true, next_after_id: pinned.tree_id }
    : { sessions: [newest], truncated: false };
  await session.loadSessions();
  const ids = () => [...session.sessions.items.keys()];
  assert.deepEqual(ids(), [newest.tree_id, pinned.tree_id, tree_id]);
  assert.equal(session.sessions.next, tree_id);
  pinned.pinned_at = "2026-01-02T00:00:00Z";
  await session.loadSessions();
  assert.deepEqual(ids(), [pinned.tree_id, newest.tree_id, tree_id]);
  assert.equal(session.sessions.next, tree_id);
  sidebar(env);
  const roots = get("project-list").querySelector(".session-rows");
  assert.deepEqual(roots.querySelectorAll(".session-row").map(b => b.value), ids());
  for (const item of roots.children) {
    const buttons = item.querySelectorAll("button");
    assert.equal(item.querySelector(".context-trigger").getAttribute("aria-haspopup"), "menu");
    assert.equal(item.querySelector(".session-row").getAttribute("aria-keyshortcuts"), "F2");
    assert.ok(!item.querySelector(".session-quick").hidden && buttons.every(b => !b.hidden));
    for (const node of [item, ...item.querySelectorAll("*")]) assert.doesNotMatch(node.title ?? node.attributes.title ?? "", /[\r\n]/);
  }
  assert.equal(roots.querySelector(".pinned-mark").hidden, false);
  get("project-list").querySelector(".more").click();
  await settle();
  assert.deepEqual(requests("list_sessions").map(p => p.after_id), [undefined, tree_id, pinned.tree_id, undefined, tree_id, pinned.tree_id, tree_id]);
  assert.equal(session.sessions.next, pinned.tree_id);
  assert.deepEqual(ids(), [pinned.tree_id, newest.tree_id, tree_id, later.tree_id]);
  const trigger = roots.querySelector(".context-trigger");
  trigger.click();
  assert.equal(trigger.getAttribute("aria-expanded"), "true");
  const menu = env.body.querySelector(".context-menu");
  assert.equal(menu.getAttribute("role"), "menu");
  const items = menu.querySelectorAll("button");
  assert.ok(items.every(item => item.getAttribute("role") === "menuitem"));
  menu.onkeydown({ key: "ArrowDown", preventDefault() {}, stopPropagation() {} });
  assert.equal(document.activeElement, items[1]);
  items[1].click();
  assert.equal(trigger.getAttribute("aria-expanded"), "false");
  await settle();
  assert.equal(env.body.querySelector(".session-flash"), undefined);
  assert.deepEqual(requests("set_root_pinned"), [{ ...target, tree_id: pinned.tree_id, pinned: false }]);
});

test("shared context is reachable from both conversation menus and stale menu actions are ignored", async ctx => {
  const env = await setup(ctx);
  const { body, get, session } = env;
  await session.loadSessions();
  await session.openTree(tree_id);
  const actions = sidebar(env);
  const shared = new Element("button");
  shared.textContent = "shared-action";
  shared.onclick = ctx.mock.fn();
  actions.addSharedContext(shared);
  const row = get("project-list").querySelector(".session-row");
  const menuAction = () => body.querySelector(".context-menu").querySelectorAll("button")
    .find(button => button.textContent === shared.textContent);
  body.querySelector(".session-trigger").click();
  menuAction().click();
  assert.equal(shared.onclick.mock.callCount(), 1);
  row.parentElement.events.contextmenu({ target: row, preventDefault() {} });
  menuAction().click();
  assert.equal(shared.onclick.mock.callCount(), 2);
  row.parentElement.events.contextmenu({ target: row, preventDefault() {} });
  const stale = menuAction();
  session.newThread();
  stale.click();
  assert.equal(shared.onclick.mock.callCount(), 2);
});

test("sidebar archive is immediate and Undo restores the newly archived head", async ctx => {
  const env = await setup(ctx);
  const { session, handlers, get, body, requests } = env;
  await session.loadSessions();
  sidebar(env);
  handlers.list_sessions = () => ({ sessions: [], truncated: false });
  handlers.root_view = () => ({ tree_id, head_seq: "10", archived_at: at });
  const archive = get("project-list").querySelector(".session-quick").querySelector("button");
  assert.ok(archive.getAttribute("aria-label").includes(row.title));
  archive.click();
  await settle();
  assert.equal(body.querySelector("dialog:modal"), undefined);
  assert.deepEqual(requests("set_root_archived"), [{ ...target, archived: true }]);
  assert.equal(session.sessions.items.has(tree_id), false);
  assert.match(body.querySelector(".session-flash").textContent, /已归档，将长期保留/);
  const undo = body.querySelector(".session-flash").querySelector("button");
  assert.equal(undo.textContent, "撤销");
  undo.click();
  await settle();
  assert.deepEqual(requests("root_view"), [{ workspace, tree_id }]);
  assert.deepEqual(requests("set_root_archived"), [{ ...target, archived: true }, { ...target, base_head_seq: "10", archived: false }]);
});

test("archived conversations filter by project, restore and require a separate confirmation for deletion", async ctx => {
  const env = await setup(ctx);
  const { session, handlers, requests, body } = env;
  const other = "C:\\other";
  const second = { ...row, tree_id: "3".repeat(32), title: "Other", archived_at: at };
  handlers.list_workspaces = () => ({ workspaces: [{ workspace_key: "other", workspace: other, tree_count: 2, updated_at: at }] });
  handlers.list_sessions = params => ({ sessions: !params.archived ? [] : params.workspace === other
    ? [{ ...row, archived_at: at }, second] : [{ ...row, title: "Original", archived_at: at }] });
  const { archived } = sidebar(env);
  const { page } = archived;
  body.append(page);
  page.hidden = false;
  archived.open();
  await settle();
  const filter = page.querySelector("select");
  assert.deepEqual(filter.children.map(item => item.value), [workspace, other]);
  assert.match(page.textContent, /归档会话长期保留，可随时恢复。只有确认永久删除后才会清理。/);
  assert.doesNotMatch(page.textContent, /14 天|回收站/);
  assert.match(page.textContent, /Original/);
  filter.value = other;
  filter.onchange();
  await settle();
  assert.deepEqual(requests("list_sessions").map(p => [p.workspace, p.archived]), [[workspace, true], [other, true]]);
  assert.doesNotMatch(page.textContent, /Original/);
  page.querySelector("li").querySelector(".primary").click();
  await settle();
  assert.deepEqual(requests("set_root_archived"), [{ ...target, workspace: other, archived: false }]);
  assert.deepEqual(page.querySelectorAll("strong").map(n => n.textContent), [second.title]);
  const archivedRow = page.querySelector("li");
  assert.deepEqual(archivedRow.querySelectorAll("button").map(button => button.textContent), ["恢复", ""]);
  assert.match(archivedRow.querySelector(".context-trigger").getAttribute("aria-label"), /^归档会话操作 · /);
  assert.ok(archivedRow.querySelector(".context-trigger").querySelector("svg"));
  const actions = menuItems(archivedRow.querySelector(".context-trigger"));
  assert.deepEqual(actions.map(button => button.textContent), ["恢复", "永久删除…"]);
  assert.ok(actions[1].classList.contains("danger"));
  actions[1].click();
  const dialog = body.querySelector("dialog:modal");
  assert.match(dialog.textContent, /永久删除此会话/);
  assert.ok(dialog.textContent.includes(other) && dialog.textContent.includes(second.tree_id));
  dialog.querySelector("button").click();
  await settle();
  assert.deepEqual(requests("delete_root"), []);
  archivedRow.events.contextmenu({ target: archivedRow, preventDefault() {} });
  body.querySelector(".context-menu").querySelector(".danger").click();
  body.querySelector("dialog:modal").querySelector(".danger").click();
  await settle();
  assert.deepEqual(requests("delete_root"), [{ ...target, workspace: other, tree_id: second.tree_id }]);
  assert.ok(session.isRemoved(second.tree_id));
  archived.close();
});

test("core projects pin and archive metadata in delivery order and acknowledges each batch", async ctx => {
  const { session, handlers, requests } = await setup(ctx);
  await session.openTree(tree_id);
  const applied = [];
  const pending = Promise.withResolvers();
  handlers.subscribe_applied = ({ seq }) => seq === "11" ? pending.promise : null;
  handlers.render = event => {
    if (event) applied.push([event.seq, session.root.pinned_at, session.root.archived_at]);
  };
  const event = (seq, type) => ({ seq, type, at, payload: {} });
  const push = (...events) => handlers.frame({ kind: "events_batch", subscription_id: primary, tree_id, events });
  push(event("10", "root.pinned"), event("11", "root.archived"));
  push(event("12", "root.unarchived"));
  await settle();
  assert.deepEqual(applied, [["10", at, undefined], ["11", undefined, at]]);
  assert.deepEqual(requests("subscribe_applied"), [{ subscription_id: primary, seq: "11" }]);
  pending.resolve();
  await settle();
  assert.deepEqual(applied, [["10", at, undefined], ["11", undefined, at], ["12", undefined, undefined]]);
  assert.equal(session.root.head_seq, "12");
  assert.deepEqual(requests("subscribe_applied"), [{ subscription_id: primary, seq: "11" }, { subscription_id: primary, seq: "12" }]);
});

test("an archived live conversation shows a read-only banner and disables its composer", async ctx => {
  const env = await setup(ctx);
  const { session, handlers, get } = env;
  await session.openTree(tree_id);
  sidebar(env);
  handlers.frame({ kind: "events_batch", subscription_id: primary, tree_id, events: [{ seq: "10", type: "root.archived", at, payload: {} }] });
  await settle();
  const stage = get("compose-stage"), banner = stage.querySelector(".session-banner");
  assert.equal(banner.hidden, false);
  assert.match(banner.textContent, /归档 · 当前只读.*归档时间.*恢复会话.*永久删除/);
  assert.equal(stage.querySelector(".composer").inert, true);
  await settle();
});

for (const state of ["failed", "cancelled"]) {
  test("lost regular turn requires confirmation, then locks an unknown " + state + " receipt", async ctx => {
    const env = await setup(ctx);
    const { session, handlers, get, body, requests } = env;
    handlers.root_view = () => { throw { code: "run_unresolved" }; };
    handlers.list_sessions = () => ({ sessions: [{ ...row, state: "unresolved" }] });
    handlers.resolve_root_run = (_, data) => { throw { code: "run_unresolved", request_id: data.ticket }; };
    await session.loadSessions();
    await session.openTree(tree_id);
    sidebar(env);
    const resolve = get("compose-stage").querySelector(".session-banner").querySelectorAll(".primary")
      .find(button => button.getAttribute("aria-haspopup") === "dialog");
    assert.ok(!resolve.hidden && !resolve.disabled);
    resolve.click();
    const dialog = body.querySelector("dialog:modal");
    const outcome = dialog.querySelector("select"), check = dialog.querySelector("input"), submit = dialog.querySelector(".primary");
    assert.deepEqual(outcome.children.map(option => option.value), ["failed", "cancelled"]);
    assert.equal(outcome.value, "failed");
    outcome.value = state;
    assert.ok(submit.disabled);
    submit.click();
    await settle();
    assert.deepEqual(requests("resolve_root_run"), []);
    check.checked = true;
    check.onchange();
    submit.click();
    await settle();
    assert.ok(!dialog.open && resolve.disabled);
    assert.match(body.querySelector(".session-flashes").textContent, /结果未知.*勿重复提交/);
    resolve.click();
    get("project-list").querySelector(".session-quick").querySelector("button").click();
    await settle();
    assert.equal(body.querySelector("dialog:modal"), undefined);
    assert.deepEqual(requests("resolve_root_run"), [{ ...target, state, confirmed: true }]);
    session.markWorkflowTree(tree_id);
    assert.ok(resolve.hidden);
  });
}

const quotaAccess = ["core", "profiles", "inspection"];
const saved_revision = "d".repeat(64);
const genericInspection = { category: "unclassified", code: "command_failed", source: "core", stage: "command", retryable: false };

function quotaClock(ctx) {
  let now = Date.now();
  ctx.mock.method(Date, "now", () => now);
  const target = new EventTarget(), tasks = new Map(), intervals = new Map();
  const prefs = new Map();
  globalThis.localStorage = { getItem: key => prefs.get(key) ?? null, setItem: (key, value) => prefs.set(key, value) };
  ctx.after(() => { delete globalThis.localStorage; });
  document.addEventListener = target.addEventListener.bind(target);
  document.removeEventListener = target.removeEventListener.bind(target);
  window.setTimeout = (fn, delay) => { tasks.set(fn, now + delay); return fn; };
  window.clearTimeout = fn => tasks.delete(fn);
  window.setInterval = (fn, delay) => { intervals.set(fn, { due: now + delay, delay }); return fn; };
  window.clearInterval = fn => intervals.delete(fn);
  return {
    tasks, intervals,
    async advance(ms) {
      now += ms;
      for (const [fn, due] of [...tasks]) if (due <= now && tasks.delete(fn)) fn();
      for (const [fn, timer] of [...intervals]) if (timer.due <= now) {
        timer.due += timer.delay;
        fn();
      }
      await settle();
    },
    async hide(hidden) {
      document.hidden = hidden;
      target.dispatchEvent(new Event("visibilitychange"));
      await settle();
    },
  };
}

function quotaCenter({ get, session, ui }, snapshot = () => {}) {
  const panel = get("usage-home");
  panel.hidden = true;
  for (const id of ["quota", "models", "roles"]) {
    const tab = get(id + "-tab", "button");
    tab.setAttribute("role", "tab");
    tab.setAttribute("aria-controls", id + "-home");
    panel.append(tab, get(id + "-home"));
  }
  const center = ui.createUsageCenter(session, { reset() {}, panel: get("roles-home") }, snapshot);
  document.querySelector("main").dataset.panel = "usage";
  center.select(0);
  const host = get("quota-home");
  return { center, list: host.querySelector(".quota-list"), all: host.querySelector("button"), status: host.querySelector(".quota-progress") };
}

function quotaResponses(handlers, ids = ["alpha"]) {
  const main = "alpha/model";
  const saved = { revision: saved_revision, providers: Object.fromEntries(ids.map(id =>
    [id, { driver: "codex", auth_mode: "local", enabled: true, usage_access: true }])) };
  handlers.config_get = ({ provider_id: id }) => ({ state: "editable", main, saved_revision: saved.revision,
    runtime_revision: saved.revision, ...(id && { provider: { id, ...saved.providers[id] } }) });
  handlers.config_catalog = ({ view }) => ({ view, basis: view, main,
    items: Object.entries(saved.providers).map(([provider_id, { driver, enabled, usage_access }]) =>
      ({ provider_id, driver, enabled, usage_access })) });
  const source = ({ provider_id }) => ({ provider_id, saved_revision: saved.revision,
    product: saved.providers[provider_id].driver, checked_at: at });
  handlers.official_cli_check = params => ({ ...source(params), compatibility: "verified", verified_version: "1.0.0",
    local: { state: "detected", version: "1.0.0", sha256: "match", verification: "known_sha256" },
    upstream: { state: "available", version: "1.0.0", checked_at: at }, update_available: false });
  handlers.official_account_read = params => ({ ...source(params), state: "ok", auth_type: "unknown", plan: "unknown" });
  const installation_id = "1".repeat(64);
  handlers.official_models_discover = ({ provider_id, product }) => ({
    provider_id, expected_revision: saved.revision, product, checked_at: at, state: "empty", installation_id, models: [],
    programs: [{ id: installation_id, source: "path", state: "verified", version: "1.0.0", executable: product }],
  });
  handlers.official_quota_read = ({ provider_id }) => ({
    provider_id, saved_revision: saved.revision, product: "codex", state: "ok", checked_at: new Date(Date.now()).toISOString(),
    groups: [{ group_name: "Codex", buckets: [{ bucket_id: "main", label: "Chat", window: "primary",
      remaining_percent: provider_id === "alpha" ? 70 : 25, resets_at: new Date(Date.now() + 60000).toISOString() }] }],
  });
  return saved;
}

async function overviewFixture(ctx, { saved, temporary = false, broken = false, language = "zh", capabilities = ["core"] } = {}) {
  const env = await setup(ctx, capabilities, language);
  const { body, get, session, ui } = env;
  const media = { matches: true }, style = new Map(), writes = [], reads = [];
  const drawer = get("drawer"), overview = get("status-card"), summary = get("workspace-status");
  const close = get("close-inspector"), back = get("drawer-back");
  const toolbar = new Element("header");
  toolbar.append(back, get("drawer-title"), close);
  drawer.append(toolbar, overview, get("diff-panel"), get("task-card"));
  drawer.hidden = overview.hidden = get("task-card").hidden = get("diff-panel").hidden = true;
  get("task-card").append(new Element("summary"), get("inspector"));
  get("inspector").append(new Element("h2"), get("tasks"));
  get("diff-view").append(new Element("p"));
  get("diff-panel").append(get("diff-view"));
  get("turn-tools").append(get("pending"), get("subtask-summary"));
  get("pending").append(get("inspect-pending"));
  const width = () => parseInt(style.get("--task-width") ?? "304");
  drawer.getBoundingClientRect = () => ({ width: width() });
  body.style = { setProperty: (name, value) => style.set(name, value), removeProperty: name => style.delete(name) };
  globalThis.matchMedia = () => media;
  let resize;
  window.addEventListener = (event, callback) => { if (event === "resize") resize = callback; };
  globalThis.localStorage = {
    getItem(key) { reads.push(key); return saved ?? null; },
    setItem(key, data) {
      writes.push({ key, data });
      if (!broken) saved = data;
    },
  };
  ctx.after(() => { delete globalThis.localStorage; });
  if (temporary) session.connection.negotiated.mode = "ephemeral";
  const inspector = ui.createInspector(session, () => {});
  inspector.update();
  const handle = drawer.querySelector(".drawer-resize");
  const reset = drawer.querySelector(".drawer-reset");
  function screen(pixels) {
    globalThis.innerWidth = pixels;
    const wide = pixels >= 1088;
    if (media.matches !== wide) {
      media.matches = wide;
      media.onchange();
    }
    resize();
  }
  return { ...env, inspector, drawer, overview, summary, close, back, handle, reset, screen, width, writes, reads };
}

test("overview docking keeps explicit collapse across renders, sessions, floating panels and Stars", async ctx => {
  const { inspector, drawer, overview, summary, back, close, session, get, screen, writes } = await overviewFixture(ctx);
  assert.deepEqual(inspector.dock(), { open: true, width: null });
  assert.ok(!drawer.hidden && !overview.hidden);
  overview.scrollTop = 123;
  close.focus();
  close.click();
  assert.equal(document.activeElement, summary);
  assert.equal(summary.getAttribute("aria-expanded"), "false");
  assert.deepEqual(JSON.parse(writes[0].data), { open: false, width: null });
  inspector.update();
  await session.openTree(tree_id);
  inspector.update();
  assert.ok(drawer.hidden);
  screen(800);
  inspector.setPending("open");
  summary.click();
  assert.equal(overview.scrollTop, 123);
  assert.equal(document.activeElement, overview);
  assert.ok(!drawer.classList.contains("docked") && !drawer.hidden && get("pending-view").hidden);
  assert.ok(drawer.contains(get("pending")));
  const tree = new Element("button");
  overview.append(tree);
  inspector.showTree(tree);
  back.click();
  assert.equal(document.activeElement, tree);
  close.click();
  assert.ok(drawer.hidden && !get("pending-view").hidden);
  assert.ok(get("turn-tools").contains(get("pending")));
  summary.click();
  screen(1280);
  assert.ok(drawer.hidden && drawer.classList.contains("docked"));
  assert.equal(document.activeElement, summary);
  assert.equal(writes.length, 1);
  summary.click();
  assert.equal(document.activeElement, overview);
  assert.equal(summary.getAttribute("aria-expanded"), "true");
  assert.deepEqual(inspector.dock(), { open: true, width: null });
  const main = document.querySelector("main");
  main.dataset.panel = "workflow";
  main.dataset.view = "console";
  inspector.update();
  assert.ok(drawer.hidden);
  inspector.showOverview();
  close.click();
  main.dataset.view = "chains";
  screen(800);
  screen(1280);
  inspector.update();
  assert.ok(drawer.hidden);
  main.dataset.panel = "agent";
  inspector.update();
  assert.ok(!drawer.hidden && !overview.hidden);
  assert.equal(writes.length, 2);
});

test("overview resizing previews a drag, commits once, cancels cleanly and retains the preferred width across breakpoints", async ctx => {
  const { inspector, drawer, handle, reset, screen, width, writes, get } = await overviewFixture(ctx,
    { saved: '{"open":true,"width":416}', language: "en" });
  assert.equal(handle.getAttribute("role"), "separator");
  assert.equal(handle.getAttribute("aria-orientation"), "vertical");
  assert.equal(handle.getAttribute("aria-controls"), "drawer");
  assert.match(handle.title, /Left and Right/);
  assert.equal(width(), 416);
  handle.setPointerCapture = id => assert.equal(id, 7);
  const down = () => handle.onpointerdown({ button: 0, isPrimary: true, pointerId: 7, clientX: 864, preventDefault() {} });
  down();
  handle.onpointermove({ pointerId: 8, clientX: 777 });
  assert.equal(width(), 416);
  handle.onpointermove({ pointerId: 7, clientX: 800 });
  assert.equal(width(), 480);
  assert.equal(writes.length, 0);
  handle.onpointercancel();
  assert.equal(width(), 416);
  down();
  handle.onpointerup({ pointerId: 7, clientX: 800 });
  assert.equal(writes.length, 1);
  assert.equal(writes[0].key, "starscode.inspector.dock");
  assert.deepEqual(JSON.parse(writes[0].data), { open: true, width: 480 });
  screen(1100);
  assert.equal(width(), 440);
  assert.equal(handle.getAttribute("aria-valuenow"), "440");
  assert.equal(inspector.dock().width, 480);
  screen(800);
  inspector.showOverview();
  assert.ok(handle.hidden && reset.hidden);
  inspector.setDock({ open: false, width: 300 });
  screen(1280);
  assert.equal(width(), 480);
  assert.ok(!drawer.hidden && !handle.hidden && !reset.hidden);
  assert.equal(writes.length, 1);
  const key = (key, more = {}) => handle.onkeydown({ key, preventDefault() {}, ...more });
  key("ArrowLeft", { isComposing: true });
  key("ArrowRight", { ctrlKey: true });
  assert.equal(writes.length, 1);
  key("ArrowLeft");
  assert.equal(width(), 496);
  key("ArrowRight");
  assert.equal(width(), 480);
  key("End");
  assert.equal(width(), 512);
  key("Home");
  assert.equal(width(), 288);
  key("Enter");
  assert.ok(reset.hidden && inspector.dock().width === null);
  const draft = get("draft");
  draft.focus();
  inspector.setDock({ open: false, width: 520 });
  assert.ok(drawer.hidden);
  inspector.setDock({ open: true, width: 520 });
  assert.equal(document.activeElement, draft);
  assert.equal(width(), 512);
  key("ArrowLeft");
  assert.equal(inspector.dock().width, 520);
  screen(1600);
  assert.equal(width(), 520);
  reset.click();
  assert.equal(document.activeElement, handle);
  assert.deepEqual(inspector.dock(), { open: true, width: null });
});

test("overview temporary sessions use no saved layout even after disconnect", async ctx => {
  const { inspector, drawer, session, close, reads, writes } = await overviewFixture(ctx,
    { saved: '{"open":false,"width":350}', temporary: true });
  assert.ok(!drawer.hidden);
  inspector.setDock({ open: true, width: 450 });
  session.connection = { status: "disconnected", error: null };
  inspector.update();
  close.click();
  assert.deepEqual(inspector.dock(), { open: false, width: 450 });
  assert.equal(reads.length, 0);
  assert.equal(writes.length, 0);
});

test("overview rejects damaged preferences, keeps unsaved changes in the window and announces storage errors", async ctx => {
  const { body, inspector, drawer } = await overviewFixture(ctx, { saved: '{"open":false,"width":-20}', broken: true });
  assert.deepEqual(inspector.dock(), { open: true, width: null });
  assert.match(body.querySelector(".dock-notice").textContent, /无法读取/);
  inspector.setDock({ open: false, width: 422 });
  inspector.update();
  assert.deepEqual(inspector.dock(), { open: false, width: 422 });
  assert.ok(drawer.hidden);
  assert.match(body.querySelector(".dock-notice").textContent, /未能保存/);
});

test("overview details preserve task history position and do not reopen a collapsed panel on session change", async ctx => {
  const { inspector, drawer, get, screen, session, writes } = await overviewFixture(ctx,
    { saved: '{"open":false,"width":370}' });
  await session.openTree(tree_id);
  inspector.update();
  assert.ok(drawer.hidden);
  const origin = get("command-trigger");
  inspector.showTree(origin);
  get("inspector").scrollTop = 157;
  inspector.setPending("open");
  get("pending-view").focus();
  screen(800);
  assert.equal(document.activeElement, get("inspect-pending"));
  screen(1280);
  assert.equal(document.activeElement, get("pending-view"));
  assert.ok(!get("task-card").hidden && !drawer.hidden);
  assert.equal(get("inspector").scrollTop, 157);
  get("drawer-back").focus();
  drawer.onkeydown({ key: "Escape", target: get("drawer-back"), preventDefault() {} });
  assert.ok(drawer.hidden);
  assert.equal(document.activeElement, origin);
  inspector.showTree(origin);
  assert.equal(get("inspector").scrollTop, 157);
  get("drawer-back").click();
  assert.ok(!get("status-card").hidden);
  session.newThread();
  inspector.update();
  assert.ok(drawer.hidden);
  assert.deepEqual(inspector.dock(), { open: false, width: 370 });
  assert.equal(writes.length, 0);
});

test("overview moves unavailable information into details and keeps the tree, pending and real failures actionable", async ctx => {
  const { ui, session, get, body, handlers, requests } = await setup(ctx);
  globalThis.localStorage = { getItem: () => null };
  ctx.after(() => { delete globalThis.localStorage; });
  handlers.list_external_editors = () => [];
  await session.openTree(tree_id);
  const visits = [];
  const status = ui.createWorkspaceStatus(session, { showTree: () => visits.push("tree"), showFailure: () => visits.push("failure") }, () => visits.push("quota"));
  status.update();
  await settle();
  const notes = body.querySelector(".overview-notes");
  assert.match(notes.textContent, /Git 摘要.*官方配额.*暂无上下文数据/);
  assert.equal(notes.open, false);
  assert.equal(get("status-context").hidden, true);
  assert.equal(get("status-editor").querySelector("input").hidden, true);
  assert.equal(get("status-editor").querySelector("select").value, "folder");
  assert.equal(get("status-quota").textContent, "");
  assert.equal(get("git-summary").textContent, "");
  assert.equal(requests("official_quota_read").length + requests("workspace_git_summary").length, 0);
  const tasks = get("status-tasks");
  assert.equal(tasks.textContent, "任务树 ›");
  tasks.firstElementChild.click();
  get("all-quotas").click();
  const root = session.root;
  session.projection.view = { ...root, pending: [{ kind: "question" }], tree_state: [
    { task_id: "1", parent_task_id: tree_id, state: "failed" },
    { task_id: "2", parent_task_id: tree_id, state: "completed" },
  ] };
  status.update();
  assert.match(tasks.textContent, /2 个子任务.*失败 1.*待处理 1/);
  assert.doesNotMatch(tasks.textContent, /等待 0|运行中 0/);
  tasks.querySelector(".status-failed").click();
  tasks.querySelector(".status-pending").click();
  assert.equal(document.activeElement, get("pending-view"));
  assert.deepEqual(visits, ["tree", "quota", "failure"]);
  session.projection.view = { ...root, handoff_state: "unconfirmed" };
  status.update();
  assert.match(get("status-quota").textContent, /交接投递未确认/);
  assert.doesNotMatch(tasks.textContent, /失败|待处理/);
});

test("overview preserves visible Git failure and retry, clean branches omit zero untracked counts", async ctx => {
  const { ui, session, get, handlers } = await setup(ctx, quotaAccess, "en");
  handlers.workspace_git_summary = () => { throw { code: "git_error" }; };
  const status = ui.createWorkspaceStatus(session, {}, () => {});
  status.update();
  await settle();
  const summary = get("git-summary");
  assert.match(summary.textContent, /Couldn’t read Git/);
  assert.ok(summary.classList.contains("status-failed"));
  handlers.workspace_git_summary = () => ({ head_state: "branch", branch: "main", short_sha: "abc1234", additions: 0, deletions: 0,
    untracked_count: 0, incomplete: false, incomplete_reasons: [], subrepos: [] });
  get("git-refresh").click();
  await settle();
  assert.ok(!summary.classList.contains("status-failed"));
  assert.equal(summary.querySelector(".git-row").textContent, "main+0−0");
});

test("only an entirely completed subtask summary may yield its row to an attachment question", async ctx => {
  const { get } = environment(ctx, ["core"], "zh");
  const { renderTree } = await source("tree");
  const summary = get("subtask-summary");
  let previous = null;
  for (const state of ["completed", "waiting", "queued", "running", "failed", "cancelled", "completed"]) {
    const current = { tree_id, run_id, state: "running", pending: [], tree_state: [
      { task_id: tree_id, parent_task_id: "", state: "running" },
      { task_id: "1", parent_task_id: tree_id, state: "completed" },
      { task_id: "2", parent_task_id: tree_id, state },
    ] };
    renderTree(current, previous);
    assert.equal(summary.hidden, false);
    assert.equal(summary.classList.contains("all-completed"), state === "completed");
    assert.equal(summary.classList.contains("has-failures"), state === "failed");
    assert.doesNotMatch(summary.title, /失败 0/);
    assert.equal(get("task-active").textContent, "已完成 " + (state === "completed" ? 2 : 1)
      + " · 活动 " + (["completed", "failed", "cancelled"].includes(state) ? 0 : 1));
    previous = current;
  }
});

test("docked overview shows current project, tools, tasks, workflow, quota and context, with per-repository diffs", async ctx => {
  const prefs = new Map();
  globalThis.localStorage = { getItem: key => prefs.get(key) ?? null, setItem: (key, value) => prefs.set(key, value),
    removeItem: key => prefs.delete(key) };
  ctx.after(() => { delete globalThis.localStorage; });
  const { ui, session, get, handlers, requests } = await setup(ctx,
    [...quotaAccess, "workflows"]);
  const stats = { head_state: "branch", branch: "main", short_sha: "abc1234", additions: 5, deletions: 2,
    untracked_count: 1, incomplete: false, incomplete_reasons: [] };
  handlers.workspace_git_summary = () => ({ ...stats, subrepos: [{ ...stats, branch: "feature", path: "child",
    incomplete: true, incomplete_reasons: ["binary", "truncated"] }] });
  handlers.workspace_diff = () => ({ staged: [], unstaged: [], untracked: [], truncated: false });
  handlers.list_external_editors = () => [{ id: "vscode", label: "VS Code" }];
  quotaResponses(handlers);
  ui.connectProviders(session.connection.negotiated);
  const view = handlers.root_view;
  handlers.root_view = () => ({ ...view(), selection: { driver: "codex", provider: "alpha" } });
  await session.openTree(tree_id);
  session.root.state = "running";
  session.root.tree_state = ["running", "queued", "failed"].map((state, i) => ({ task_id: String(i), parent_task_id: tree_id, state }));
  session.root.snapshots = new Map([[tree_id, { context_usage: { run_id, binding_seq: "1", used_tokens: "100", window_tokens: "400", at } }]]);
  session.markWorkflowTree(tree_id);

  const drawer = get("drawer"), overview = get("status-card"), back = get("drawer-back");
  assert.equal(markup.get("drawer-back").tag, "button");
  for (const id of ["status-project", "status-path", "open-folder", "status-editor", "git-summary", "status-tasks",
    "inspect-workflow", "status-quota", "status-context"]) {
    assert.ok(markup.get(id).index > markup.get("status-card").index && markup.get(id).index < markup.get("diff-panel").index, id);
    overview.append(get(id));
  }
  drawer.hidden = overview.hidden = true;
  drawer.append(back, overview, get("diff-panel"), get("task-card"));
  get("diff-view").append(new Element("p"));
  get("diff-panel").append(get("diff-view"));
  get("task-card").append(new Element("summary"), get("inspector"));
  get("inspector").append(new Element("h2"));
  const inspector = ui.createInspector(session, () => {});
  const status = ui.createWorkspaceStatus(session, inspector, () => {});
  get("workflow-gate").append(new Element("p"), new Element("button"));
  get("workflow-identity").append(new Element("div"));
  const workflow = ui.createWorkflowProgress(session, { element: new Element("div"), updateReceipt() {}, update() {} },
    { progress() {} }, () => {}, inspector, () => undefined, assert.fail);
  inspector.update();
  workflow.update();
  status.update();
  await settle();
  assert.ok(drawer.classList.contains("docked") && !drawer.hidden && !overview.hidden);
  assert.equal(get("status-project").textContent, "project");
  assert.equal(get("status-path").textContent, workspace);
  get("open-folder").click();
  const select = get("status-editor").querySelector("select");
  assert.equal(select.value, "vscode");
  assert.equal(select.children[select.selectedIndex].textContent, "VS Code");
  const editor = get("status-editor").querySelector("button");
  assert.equal(editor.textContent, "打开");
  editor.click();
  await settle();
  assert.deepEqual(requests("open_workspace_folder"), [{ workspace }]);
  assert.deepEqual(requests("open_in_external_editor"), [{ workspace, tree_id, expected_instance: instance_id, editor_id: "vscode" }]);
  const path = get("status-editor").querySelector("input");
  assert.equal(get("status-editor").querySelectorAll("button").length, 1);
  select.value = "custom";
  select.onchange();
  const storage = "starscode.editor.executable";
  for (const [value, expected] of [["D:/Tools/Test.exe", "D:/Tools/Test.exe"], ["not a path", "D:/Tools/Test.exe"],
    ["D:/Tools/*.exe", "D:/Tools/Test.exe"], ["D:/Tools/../Test.exe", "D:/Tools/Test.exe"], ["", undefined]]) {
    path.value = value;
    path.oninput({});
    path.onblur();
    await settle();
    assert.equal(prefs.get(storage), expected);
    assert.equal(requests("open_in_external_editor").length, 1);
  }
  assert.match(get("status-tasks").textContent, /3 个子任务 · 已完成 0 · 活动 2.*失败 1/);
  const treeButton = get("status-tasks").firstElementChild;
  assert.match(treeButton.title, /本轮 3 个子任务 · 已完成 0 · 活动 2 · 失败 1 · 运行中 1 · 排队中 1/);
  assert.equal(treeButton.getAttribute("aria-label"), treeButton.title);
  assert.equal(get("inspect-workflow").hidden, false);
  assert.equal(get("inspect-workflow").textContent, "群星进度 ›");
  assert.equal(get("workflow-progress").hidden, true);
  get("workflow-toggle").click();
  assert.equal(get("workflow-progress").hidden, false);
  assert.equal(get("workflow-toggle").getAttribute("aria-expanded"), "true");
  get("workflow-toggle").click();
  assert.equal(get("workflow-progress").hidden, true);
  assert.deepEqual(requests("workflow_view"), [{}, { workspace, tree_id }]);
  assert.match(get("status-quota").textContent, /70% 剩余/);
  assert.equal(get("status-context").querySelector(".context-meter").attributes["aria-valuenow"], "25");

  const [root, child] = get("git-summary").querySelectorAll(".git-row");
  assert.match(root.textContent, /main\+5−2/);
  assert.match(child.textContent, /child · feature/);
  assert.match(child.textContent, /1 未跟踪.*不完整.*二进制文件.*截断/);
  assert.match(child.title, /child · feature.*净增删.*二进制文件.*截断/);
  assert.doesNotMatch(root.title, /不完整/);
  child.events.contextmenu({ target: child, preventDefault() {} });
  assert.deepEqual(requests("workspace_diff"), []);
  const menu = document.body.querySelector(".context-menu");
  assert.match(menu.textContent, /复制路径.*复制分支名/);
  menu.querySelector("button").click();
  await settle();
  assert.equal(get("drawer-title").textContent, "child · 只读 Diff");
  assert.ok(overview.hidden && !back.hidden && !get("diff-panel").hidden);
  assert.match(get("diff-status").textContent, /没有改动/);
  back.click();
  assert.ok(!overview.hidden && back.hidden && get("diff-panel").hidden);
  assert.equal(document.activeElement, child);
  root.click();
  await settle();
  assert.deepEqual(requests("workspace_diff"), [{ workspace: workspace + "\\child" }, { workspace }]);
  drawer.onkeydown({ key: "Escape", target: get("diff-view"), preventDefault() {} });
  assert.ok(!drawer.hidden && !overview.hidden && back.hidden && get("diff-panel").hidden);
  assert.equal(document.activeElement, root);
});

test("overview follows synced targets without new reads, expires windows and rechecks access on manual refresh", async ctx => {
  const { ui, session, get, handlers, requests } = await setup(ctx, quotaAccess);
  const clock = quotaClock(ctx);
  const saved = quotaResponses(handlers, ["alpha", "beta"]);
  ui.connectProviders(session.connection.negotiated);
  const normal = handlers.root_view;
  let provider = "alpha";
  handlers.root_view = () => ({ ...normal(), selection: { driver: "codex", provider } });
  handlers.list_external_editors = () => [];
  const status = ui.createWorkspaceStatus(session, {}, () => {});
  handlers.render = () => status.update();
  const quota = get("status-quota"), refresh = get("quota-refresh");
  const reads = () => requests("official_quota_read").map(p => [p.provider_id, p.refresh]);
  const sync = async id => {
    provider = id;
    await session.openTree(tree_id);
    await settle();
  };
  status.update();
  const subscribe = handlers.subscribe_open;
  let catchUp;
  handlers.subscribe_open = (params, data) => {
    catchUp = () => subscribe(params, data);
    return primary;
  };
  await sync("alpha");
  assert.deepEqual(reads(), [["alpha", false], ["beta", false]]);
  assert.equal(quota.textContent, "");
  assert.ok(refresh.disabled);
  handlers.subscribe_open = subscribe;
  catchUp();
  await settle();
  assert.match(quota.textContent, /70% 剩余/);
  await sync("alpha");
  status.update(true);
  assert.match(quota.textContent, /70% 剩余/);
  await sync("beta");
  assert.match(quota.textContent, /25% 剩余/);
  await sync("alpha");
  assert.doesNotMatch(quota.textContent, /25%/);
  await clock.advance(61000);
  assert.doesNotMatch(quota.textContent, /70%/);
  assert.equal(quota.querySelector(".usage-meter"), undefined);
  assert.doesNotMatch(quota.querySelector(".usage-toggle").title, /70%/);
  assert.match(quota.querySelector(".usage-toggle").title, /已到重置时间/);
  assert.equal(get("workspace-status").querySelector(".status-remaining").textContent, "");
  assert.deepEqual(reads(), [["alpha", false], ["beta", false]]);
  refresh.click();
  await settle();
  assert.match(quota.textContent, /70% 剩余/);
  saved.providers.alpha.usage_access = false;
  refresh.click();
  await settle();
  assert.match(quota.textContent, /允许用量访问/);
  assert.doesNotMatch(quota.textContent, /70%/);
  assert.equal(quota.querySelector(".usage-toggle"), undefined);
  refresh.click();
  await settle();
  assert.deepEqual(reads(), [["alpha", false], ["beta", false], ["alpha", true]]);
});

test("floating overview keeps Escape reachable across quota refresh, access loss and context invalidation", async ctx => {
  const { ui, session, get, handlers, inspector, drawer, overview, screen, summary } =
    await overviewFixture(ctx, { capabilities: quotaAccess });
  const refresh = get("quota-refresh", "button"), all = get("all-quotas", "button");
  const quota = get("status-quota"), context = get("status-context");
  overview.append(refresh, quota, all, context);
  const view = handlers.root_view;
  handlers.root_view = () => ({ ...view(), selection: { driver: "codex", provider: "alpha" } });
  handlers.list_external_editors = () => [];
  quotaResponses(handlers);
  ui.connectProviders(session.connection.negotiated);
  await session.openTree(tree_id);
  screen(800);
  summary.click();
  const status = ui.createWorkspaceStatus(session, inspector, assert.fail);
  status.update();
  await settle();
  function escape() {
    const target = document.activeElement;
    assert.ok(drawer.contains(target) && !target.disabled && !target.closest("[hidden]"));
    drawer.onkeydown({ key: "Escape", target, preventDefault() {} });
    assert.ok(drawer.hidden);
    assert.equal(document.activeElement, summary);
  }
  const read = handlers.official_quota_read;
  const late = Promise.withResolvers();
  handlers.official_quota_read = () => late.promise;
  quota.querySelector(".usage-toggle").focus();
  refresh.click();
  assert.equal(document.activeElement, refresh);
  assert.equal(refresh.ariaDisabled, "true");
  await settle();
  escape();
  late.resolve(read({ provider_id: "alpha" }));
  await settle();
  assert.equal(document.activeElement, summary);
  summary.click();
  quota.querySelector(".usage-toggle").focus();
  ui.clearInspections(session.connection.negotiated, "alpha", "quota");
  assert.equal(document.activeElement, refresh);
  assert.equal(quota.querySelector(".usage-toggle"), undefined);
  session.projection.view = { ...session.root, handoff_state: "unconfirmed" };
  status.update();
  assert.ok(refresh.disabled && refresh.hidden);
  assert.equal(document.activeElement, all);
  escape();
  summary.click();
  handlers.official_quota_read = read;
  const context_usage = { run_id, binding_seq: "1", used_tokens: "10", window_tokens: "100", at };
  session.projection.view = { ...session.root, handoff_state: undefined, snapshots: new Map([[tree_id, { context_usage }]]) };
  status.update();
  refresh.click();
  await settle();
  context.querySelector(".usage-toggle").focus();
  session.projection.view = { ...session.root, snapshots: new Map() };
  status.update();
  assert.equal(document.activeElement, all);
  escape();
  summary.click();
  quota.querySelector(".usage-toggle").focus();
  session.connection = { status: "disconnected", error: null };
  ui.connectProviders();
  status.update();
  assert.equal(document.activeElement, all);
  escape();
});

test("overview readings separate zero, unknown and expired windows and retire context hints with the binding", async ctx => {
  const { ui, session, get, handlers, requests } = await setup(ctx, quotaAccess, "en");
  const now = Date.now();
  ctx.mock.method(Date, "now", () => now);
  const view = handlers.root_view;
  handlers.root_view = () => ({ ...view(), selection: { driver: "codex", provider: "alpha" } });
  handlers.list_external_editors = () => [];
  quotaResponses(handlers);
  const report = handlers.official_quota_read({ provider_id: "alpha" });
  const window = report.groups[0].buckets[0];
  report.groups[0].buckets = [
    { ...window, remaining_percent: 0, window_duration_mins: 2 },
    { ...window, bucket_id: "unknown", remaining_percent: null },
    { ...window, bucket_id: "due", resets_at: at },
    { ...window, bucket_id: "no-clock", resets_at: undefined, remaining_percent: 0.001 },
    { ...window, bucket_id: "bad-cycle", resets_at: new Date(now + 120000).toISOString(), window_duration_mins: 1 },
  ];
  handlers.official_quota_read = () => report;
  ui.connectProviders(session.connection.negotiated);
  await session.openTree(tree_id);
  const status = ui.createWorkspaceStatus(session, {}, () => {});
  const context = get("status-context");
  function read(used_tokens, binding_seq = "1") {
    const context_usage = { run_id, binding_seq, used_tokens, window_tokens: "100000", at };
    session.projection.view = { ...session.root, snapshots: new Map([[tree_id, { context_usage }]]) };
    status.update();
  }
  read("0");
  await settle();
  const [zero, unknown, expired, noClock, badCycle] = get("status-quota").querySelectorAll(".usage-toggle");
  assert.match(zero.getAttribute("aria-label"), /2 min$/);
  assert.equal(zero.querySelector(".usage-meter").getAttribute("aria-valuenow"), "0");
  assert.equal(zero.querySelector("i").style.left, "50%");
  assert.match(zero.title, /Checked.*\nResets .*\n.*\nMarker.*50%/);
  assert.match(unknown.title, /Remaining quota unknown/);
  assert.match(expired.title, /Reset due/);
  for (const toggle of [unknown, expired]) assert.equal(toggle.querySelector(".usage-meter"), undefined);
  assert.match(noClock.title, /0\.001% left.*\n.*\nReset time unknown/);
  assert.equal(noClock.querySelector("i"), undefined);
  assert.equal(badCycle.querySelector("i"), undefined);
  assert.doesNotMatch(badCycle.title, /Marker/);
  assert.equal(get("workspace-status").querySelector(".status-remaining").textContent, "Left 0%");
  const used = context.querySelector(".usage-toggle");
  assert.match(used.title, /Context used 0 \/ 100,000 tokens/);
  for (const toggle of [zero, used]) {
    assert.equal(toggle.getAttribute("aria-expanded"), "false");
    toggle.click();
    assert.equal(toggle.getAttribute("aria-expanded"), "true");
    assert.equal(toggle.nextElementSibling.textContent, toggle.title);
  }
  used.focus();
  read("12345");
  assert.equal(context.querySelector(".usage-toggle"), document.activeElement);
  assert.match(used.title, /12,345 \/ 100,000 tokens/);
  assert.equal(used.getAttribute("aria-label"), "Context used 12.35%");
  assert.match(used.textContent, /12.35%/);
  read("12345", "2");
  assert.ok(context.hidden);
  assert.equal(context.querySelector(".usage-toggle"), undefined);
  assert.equal(document.activeElement, get("all-quotas"));
  get("status-path").focus();
  read("0");
  read("0", "2");
  assert.equal(document.activeElement, get("status-path"));
  assert.equal(requests("official_quota_read").length, 1);
});

test("quota cards return focus only from replaced readings and leave the user's new focus alone", async ctx => {
  const { ui, session, handlers, get } = await setup(ctx, quotaAccess);
  const saved = quotaResponses(handlers, ["alpha", "beta"]);
  ui.connectProviders(session.connection.negotiated);
  const list = new Element("div", "quota-list");
  get("quota-home").append(list);
  const tab = get("quota-tab", "button");
  const close = ui.mountQuotas(session, list, () => true, {}, () => {});
  await settle();
  const [alpha, beta] = list.children;
  const first = alpha.querySelector("button"), second = beta.querySelector("button");
  first.click();
  second.click();
  await settle();
  const late = Promise.withResolvers();
  const read = handlers.official_quota_read;
  handlers.official_quota_read = () => late.promise;
  alpha.querySelector(".usage-toggle").focus();
  first.click();
  assert.equal(document.activeElement, first);
  assert.equal(first.ariaDisabled, "true");
  await settle();
  const other = beta.querySelector(".usage-toggle");
  other.focus();
  late.resolve(read({ provider_id: "alpha" }));
  await settle();
  assert.equal(document.activeElement, other);
  ui.clearInspections(session.connection.negotiated, "beta", "quota");
  assert.equal(document.activeElement, second);
  assert.equal(beta.querySelector(".usage-toggle"), undefined);
  saved.providers.alpha.usage_access = false;
  alpha.querySelector(".usage-toggle").focus();
  first.click();
  await settle();
  assert.equal(document.activeElement, first);
  assert.equal(alpha.querySelector(".usage-toggle"), undefined);
  assert.match(alpha.textContent, /用量访问/);
  close();
  assert.equal(document.activeElement, tab);
});

test("startup and scheduled checks read authorized local quotas without a project and share them across views", async ctx => {
  const { ui, session, body, get, handlers, requests } = await setup(ctx, quotaAccess);
  const clock = quotaClock(ctx);
  const normal = handlers.root_view;
  handlers.root_view = () => ({ ...normal(), selection: { driver: "codex", provider: "alpha", model: "alpha/model" } });
  const { providers } = quotaResponses(handlers);
  Object.assign(providers, {
    beta: { driver: "antigravity" }, remote: { ...providers.alpha, auth_mode: "isolated" },
    off: { ...providers.alpha, enabled: false }, blocked: { ...providers.alpha, usage_access: false },
    editor: { driver: "claude", auth_mode: "local" }, command: { driver: "acp", acp_profile: "local-command" },
  });
  const base = handlers.official_quota_read;
  const delayed = Promise.withResolvers();
  handlers.official_quota_read = ({ provider_id: id }) => id === "alpha" ? delayed.promise :
    { provider_id: id, saved_revision, product: "antigravity", state: "ok", checked_at: at, groups: [] };
  const reads = () => requests("official_quota_read").map(q => [q.provider_id, q.refresh]);
  session.workspace = "";
  ui.connectProviders(session.connection.negotiated);
  await settle();
  assert.deepEqual(reads().sort(), [["alpha", false], ["beta", false]]);
  const inspected = method => requests(method).map(p => p.provider_id).sort();
  assert.deepEqual(inspected("official_cli_check"), ["alpha", "beta", "blocked", "editor", "remote"]);
  assert.deepEqual(inspected("official_account_read"), ["alpha", "blocked", "editor"]);
  assert.deepEqual(inspected("official_models_discover"), ["alpha", "beta", "blocked", "editor"]);
  assert.deepEqual(requests("config_catalog").map(p => p.view).sort(), ["running", "saved"]);
  assert.equal(clock.intervals.size, 1);
  const list = new Element("div");
  body.append(list);
  const overview = ui.createSessionQuota(session, new Element("span"));
  const mount = (refresh = false) => ui.mountQuotas(session, list, () => true, { refresh }, overview.snapshot);
  let close = mount();
  await settle();
  assert.deepEqual(reads().sort(), [["alpha", false], ["beta", false]]);
  assert.equal(get("status-quota").textContent, "");
  session.workspace = workspace;
  await session.openTree(tree_id);
  overview.update();
  await settle();
  assert.deepEqual(reads().sort(), [["alpha", false], ["beta", false]]);
  assert.equal(list.children.length, 3);
  assert.match(list.children[2].textContent, /暂无读数.*本机登录/);
  delayed.resolve(base({ provider_id: "alpha" }));
  await settle();
  const replies = handlers.official_quota_read;
  handlers.official_quota_read = request => request.provider_id === "alpha" ? base(request) : replies(request);
  assert.match(list.textContent, /70%/);
  assert.match(get("status-quota").textContent, /70%/);
  const manual = list.children[1].querySelector("button");
  manual.click();
  await settle();
  assert.deepEqual(reads().slice(2), [["beta", true]]);
  close();
  close = mount(true);
  await settle();
  assert.deepEqual(reads().slice(3), [["alpha", true], ["beta", true]]);
  assert.match(list.children[2].textContent, /允许用量访问/);
  close();
  await clock.advance(30 * 60_000 - 1);
  assert.equal(reads().length, 5);
  await clock.advance(1);
  assert.equal(reads().length, 7);
  assert.deepEqual(reads().slice(-2).sort(), [["alpha", false], ["beta", false]]);
  session.root.handoff_state = "pending";
  overview.update();
  close = mount();
  await settle();
  assert.equal(reads().length, 7);
  assert.match(list.textContent, /70%/);
  assert.doesNotMatch(get("status-quota").textContent, /70%/);
  close();
});

test("refresh all joins pending config and tickets in place, follows the catalog and settles every active card", async ctx => {
  const env = await setup(ctx, quotaAccess, "en");
  const { ui, session, handlers, requests } = env;
  const saved = quotaResponses(handlers, ["alpha", "beta"]);
  ui.connectProviders(session.connection.negotiated);
  const { center, list, all, status } = quotaCenter(env);
  await settle();
  const [alpha, beta] = list.children;
  const first = alpha.querySelector("button"), second = beta.querySelector("button");
  const config = handlers.config_get, base = handlers.official_quota_read;
  const check = Promise.withResolvers(), reply = Promise.withResolvers();
  let hold = true;
  handlers.config_get = params => {
    if (params.provider_id === "alpha" && hold) {
      hold = false;
      return check.promise;
    }
    return config(params);
  };
  const reads = () => requests("official_quota_read").map(({ provider_id, refresh }) => [provider_id, refresh]);
  first.click();
  first.click();
  await settle();
  assert.equal(first.ariaDisabled, "true");
  assert.equal(first.getAttribute("aria-busy"), "true");
  assert.equal(all.ariaDisabled, "false");
  all.focus();
  all.click();
  all.click();
  await settle();
  assert.equal(status.getAttribute("role"), "status");
  assert.match(status.textContent, /Reading quotas.*1\/2/);
  assert.equal(second.ariaDisabled, "true");
  assert.equal(all.ariaDisabled, "true");
  assert.deepEqual(reads(), [["alpha", false], ["beta", false], ["beta", true]]);
  await session.openTree(tree_id);
  center.update(false, false);
  session.projection.view = { ...session.root, handoff_state: "unconfirmed" };
  center.update(false, false);
  assert.equal(list.children[0], alpha);
  assert.equal(list.children[1], beta);
  assert.equal(document.activeElement, all);
  check.resolve(config({ provider_id: "alpha" }));
  await settle();
  assert.deepEqual(reads().slice(2), [["beta", true], ["alpha", true]]);
  assert.equal(status.textContent, "");
  assert.equal(all.ariaDisabled, "false");
  assert.equal(second.ariaDisabled, "false");
  handlers.official_quota_read = params => params.provider_id === "alpha" ? reply.promise : base(params);
  first.click();
  await settle();
  const directory = Promise.withResolvers();
  handlers.config_get = params => params.provider_id ? config(params) : directory.promise;
  all.click();
  await settle();
  reply.resolve(base({ provider_id: "alpha" }));
  await settle();
  assert.equal(all.ariaDisabled, "true");
  handlers.config_get = config;
  directory.resolve(config({}));
  await settle();
  assert.equal(list.children[0], alpha);
  assert.deepEqual(reads().slice(4), [["alpha", true], ["beta", true]]);
  assert.equal(requests("config_catalog").length, 2);
  saved.providers.gamma = saved.providers.beta;
  delete saved.providers.beta;
  saved.revision = "e".repeat(64);
  ui.settingsRevision(session.connection.negotiated, saved.revision);
  await settle();
  assert.equal(alpha.isConnected, false);
  assert.match(list.children[1].textContent, /gamma/);
  assert.equal(beta.isConnected, false);
  assert.doesNotMatch(list.textContent, /70%|25%/);
  assert.equal(reads().length, 6);
  handlers.official_quota_read = base;
  all.click();
  await settle();
  assert.deepEqual(reads().slice(6), [["alpha", true], ["gamma", true]]);
  assert.equal(requests("config_catalog").length, 4);
  const current = list.children[0];
  session.workspace = otherWorkspace;
  center.update(true, false);
  await settle();
  assert.equal(requests("config_catalog").length, 4);
  assert.notEqual(list.children[0], current);
  assert.match(list.children[0].textContent, /alpha.*70%/);
  assert.match(list.children[1].textContent, /gamma.*25%/);
  assert.equal(reads().length, 8);
  center.hide();
});

for (const method of ["config_get", "config_catalog"]) {
  test("failed " + method + " waits for the global interval and the quota page can retry manually", async ctx => {
    const env = await setup(ctx, quotaAccess, "en");
    const { ui, session, handlers, get, requests } = env;
    const clock = quotaClock(ctx);
    quotaResponses(handlers);
    const checks = () => requests(method).filter(p => p.view !== "running").length;
    const original = handlers[method];
    handlers[method] = () => { throw { code: "deadline_exceeded", failure: genericInspection }; };
    ui.connectProviders(session.connection.negotiated);
    await settle();
    assert.equal(checks(), 1);
    const { center, list, all, status } = quotaCenter(env);
    await settle();
    assert.match(list.textContent, /Check timed out/);
    assert.equal(status.textContent, "");
    assert.equal(all.ariaDisabled, "false");
    assert.equal(clock.tasks.size, 0);
    assert.equal(checks(), 2);
    await clock.advance(30 * 60_000 - 1);
    assert.equal(checks(), 2);
    await clock.advance(1);
    assert.equal(checks(), 3);
    assert.equal(clock.intervals.size, 1);
    assert.deepEqual(requests("official_quota_read"), []);
    list.querySelector(".sc-diag-copy").focus();
    handlers[method] = original;
    all.click();
    all.click();
    await settle();
    assert.match(list.textContent, /70% left/);
    assert.equal(document.activeElement, get("quota-tab"));
    assert.deepEqual(requests("official_quota_read").map(p => p.refresh), [true]);
    center.hide();
    assert.equal(clock.tasks.size, 0);
    assert.equal(clock.intervals.size, 1);
  });
}

test("failed refresh-all access checks hide readings and reopening the page rejoins the live ticket", async ctx => {
  const env = await setup(ctx, quotaAccess);
  const { ui, session, handlers, requests, get } = env;
  const clock = quotaClock(ctx);
  quotaResponses(handlers, ["alpha", "beta"]);
  ui.connectProviders(session.connection.negotiated);
  const { center, list, all } = quotaCenter(env);
  await settle();
  const [alpha, beta] = list.children;
  const late = Promise.withResolvers(), base = handlers.official_quota_read;
  handlers.official_quota_read = (p, call) => call.cancel ? undefined : p.provider_id === "alpha" ? late.promise : base(p);
  alpha.querySelector("button").click();
  await settle();
  beta.querySelector(".usage-toggle").focus();
  const config = handlers.config_get;
  handlers.config_get = p => {
    if (!p.provider_id) throw { code: "deadline_exceeded" };
    return config(p);
  };
  all.click();
  await settle();
  const reads = () => requests("official_quota_read").map(p => [p.provider_id, p.refresh]);
  assert.deepEqual(reads(), [["alpha", false], ["beta", false], ["alpha", true]]);
  assert.equal(document.activeElement, get("quota-tab"));
  assert.equal(all.ariaDisabled, "false");
  assert.ok(!alpha.isConnected && !beta.isConnected);
  assert.doesNotMatch(list.textContent, /70%|25%/);
  assert.match(list.textContent, /检查超时/);
  handlers.config_get = config;
  await clock.advance(30000);
  assert.match(list.textContent, /检查超时/);
  center.hide();
  center.openQuotas();
  await settle();
  assert.equal(list.children[0].querySelector("button").ariaDisabled, "true");
  assert.match(list.children[0].textContent, /正在读取配额/);
  assert.match(list.children[1].textContent, /25%/);
  late.resolve(base({ provider_id: "alpha" }));
  await settle();
  assert.equal(list.children[0].querySelector("button").ariaDisabled, "false");
  assert.equal(requests("config_catalog").length, 2);
  assert.match(list.textContent, /70%/);
  assert.doesNotMatch(list.textContent, /检查超时|正在读取配额/);
  assert.equal(reads().length, 3);
  center.hide();
  assert.equal(clock.tasks.size, 0);
});

test("scheduled refresh withdraws every old quota card before the replacement catalog arrives", async ctx => {
  const env = await setup(ctx, quotaAccess);
  const { ui, session, handlers, requests, get } = env;
  const clock = quotaClock(ctx);
  const saved = quotaResponses(handlers, ["alpha", "beta"]);
  const catalog = handlers.config_catalog, base = handlers.official_quota_read;
  const pages = () => requests("config_catalog").filter(p => p.view === "saved").length;
  handlers.official_quota_read = p => {
    if (p.provider_id === "alpha" && saved.revision === saved_revision) throw { code: "inspection_busy" };
    const report = base(p);
    report.groups[0].buckets[0].resets_at = new Date(Date.now() + 10 * 60_000).toISOString();
    return report;
  };
  ui.connectProviders(session.connection.negotiated);
  assert.equal(ui.setRefreshMinutes(5), true);
  const { center, list, all } = quotaCenter(env);
  await settle();
  assert.match(list.textContent, /25%/);
  list.querySelector(".usage-toggle").focus();
  const directory = Promise.withResolvers();
  handlers.config_catalog = async p => { await directory.promise; return catalog(p); };
  saved.revision = "e".repeat(64);
  saved.providers.gamma = saved.providers.beta;
  delete saved.providers.beta;
  await clock.advance(300000);
  assert.doesNotMatch(list.textContent, /beta|25%/);
  assert.equal(document.activeElement, get("quota-tab"));
  assert.equal(all.ariaDisabled, "true");
  assert.equal(pages(), 2);
  directory.resolve();
  await settle();
  assert.match(list.children[0].textContent, /alpha.*70%/);
  assert.match(list.children[1].textContent, /gamma.*25%/);
  await clock.advance(30000);
  assert.equal(pages(), 2);
  assert.deepEqual(requests("official_quota_read").map(p => [p.provider_id, p.expected_revision]),
    [["alpha", saved_revision], ["beta", saved_revision], ["alpha", saved.revision], ["gamma", saved.revision]]);
  saved.providers.alpha.usage_access = saved.providers.gamma.usage_access = false;
  saved.revision = "f".repeat(64);
  handlers.config_catalog = catalog;
  await clock.advance(270000);
  assert.equal(pages(), 3);
  assert.match(list.textContent, /尚未授权/);
  await clock.advance(300000);
  assert.equal(requests("official_quota_read").length, 4);
  assert.equal(clock.tasks.size, 0);
  center.hide();
});

test("quota revocation during a ticket retires the old revision before the page can read settings again", async ctx => {
  const env = await setup(ctx, quotaAccess);
  const { ui, session, handlers, get, requests } = env;
  const clock = quotaClock(ctx);
  const saved = quotaResponses(handlers, ["alpha", "beta"]);
  const config = handlers.config_get, base = handlers.official_quota_read;
  const page = Promise.withResolvers(), late = Promise.withResolvers();
  handlers.config_get = p => {
    if (!p.provider_id && saved.revision !== saved_revision) return page.promise;
    return config(p);
  };
  ui.connectProviders(session.connection.negotiated);
  const { center, list, all } = quotaCenter(env);
  await settle();
  handlers.official_quota_read = p => p.provider_id === "alpha" ? late.promise : base(p);
  list.children[0].querySelector("button").click();
  await settle();
  const previous = base({ provider_id: "alpha" });
  list.children[1].querySelector(".usage-toggle").focus();
  saved.providers.alpha.usage_access = false;
  saved.revision = "e".repeat(64);
  late.resolve(previous);
  await settle();
  assert.equal(document.activeElement, get("quota-tab"));
  assert.equal(all.ariaDisabled, "true");
  assert.doesNotMatch(list.textContent, /70%|25%/);
  page.resolve(config({}));
  await settle();
  assert.match(list.textContent, /beta.*暂无读数/);
  assert.doesNotMatch(list.textContent, /alpha|70%|25%/);
  assert.equal(requests("official_quota_read").length, 3);
  all.click();
  await settle();
  assert.match(list.textContent, /beta.*25%/);
  assert.doesNotMatch(list.textContent, /alpha/);
  await clock.advance(30000);
  assert.equal(requests("config_catalog").length, 3);
  assert.deepEqual(requests("official_quota_read").slice(3),
    [{ provider_id: "beta", expected_revision: saved.revision, refresh: true }]);
  center.hide();
});

test("turning off the interval keeps manual quota recovery and reconnect checks available", async ctx => {
  const env = await setup(ctx, quotaAccess);
  const { ui, session, handlers, get, requests } = env;
  const clock = quotaClock(ctx);
  quotaResponses(handlers);
  const catalog = handlers.config_catalog;
  const pages = () => requests("config_catalog").filter(p => p.view === "saved").length;
  const settings = get("settings-panel");
  let update;
  globalThis.MutationObserver = class {
    constructor(callback) { this.callback = callback; }
    observe(node) { if (node === settings) update = this.callback; }
  };
  handlers.config_catalog = () => { throw { code: "deadline_exceeded" }; };
  ui.connectProviders(session.connection.negotiated);
  assert.equal(ui.setRefreshMinutes(0), true);
  await settle();
  const { center, list, all } = quotaCenter(env);
  await settle();
  assert.match(list.textContent, /检查超时/);
  assert.equal(pages(), 2);
  settings.open = true;
  settings.setAttribute("open", "");
  update();
  await clock.advance(30 * 60_000);
  assert.equal(pages(), 2);
  assert.equal(clock.tasks.size, 0);
  assert.equal(clock.intervals.size, 0);
  settings.open = false;
  settings.removeAttribute("open");
  update();
  await settle();
  assert.equal(pages(), 3);
  handlers.config_catalog = catalog;
  all.focus();
  all.click();
  await settle();
  assert.match(list.textContent, /70%/);
  assert.equal(document.activeElement, all);
  await clock.advance(30 * 60_000);
  assert.equal(pages(), 4);
  assert.deepEqual(requests("official_quota_read").map(p => p.refresh), [true]);
  center.hide();
  assert.equal(clock.tasks.size, 0);
  ui.connectProviders();
  session.connection = handlers.connection_state();
  ui.connectProviders(session.connection.negotiated);
  await settle();
  assert.equal(clock.intervals.size, 0);
  assert.deepEqual(requests("official_quota_read").map(p => p.refresh), [true, false]);
});

test("visibility changes do not retry quota reads and stale page requests cannot cross projects or connections", async ctx => {
  const env = await setup(ctx, quotaAccess);
  const { ui, handlers, session, requests } = env;
  const clock = quotaClock(ctx);
  quotaResponses(handlers);
  const config = handlers.config_get, catalog = handlers.config_catalog;
  const directory = Promise.withResolvers();
  handlers.config_catalog = () => { throw { code: "transport_error" }; };
  ui.connectProviders(session.connection.negotiated);
  await settle();
  const { center, list, all } = quotaCenter(env);
  await settle();
  assert.equal(requests("config_catalog").length, 3);
  await clock.hide(true);
  await clock.advance(60000);
  await clock.hide(false);
  assert.equal(requests("config_catalog").length, 3);
  handlers.config_catalog = () => directory.promise;
  all.click();
  await settle();
  assert.equal(requests("config_catalog").length, 4);
  assert.equal(clock.tasks.size, 0);
  handlers.config_get = () => { throw { code: "unsupported_command" }; };
  session.workspace = otherWorkspace;
  center.update(true, false);
  await settle();
  handlers.config_get = config;
  directory.resolve(catalog({ view: "saved" }));
  await clock.advance(60000);
  assert.equal(requests("config_catalog").length, 4);
  assert.match(list.textContent, /不支持/);
  assert.deepEqual(requests("official_quota_read"), []);
  handlers.config_catalog = catalog;
  for (const override of [{ capabilities: ["core", "profiles"] }, { mode: "ephemeral" }]) {
    session.connection = handlers.connection_state();
    Object.assign(session.connection.negotiated, override);
    ui.connectProviders(session.connection.negotiated);
    center.update(true, false);
    await settle();
    assert.match(list.textContent, /当前连接不支持官方配额查询/);
    all.click();
    await clock.advance(30 * 60_000);
    assert.deepEqual(requests("official_quota_read"), []);
  }
  center.hide();
  assert.equal(clock.tasks.size, 0);
  assert.equal(clock.intervals.size, 0);
});

test("overview and quota page hand off the same in-flight read in both directions", async ctx => {
  const env = await setup(ctx, quotaAccess);
  const { session, handlers, requests, ui, get } = env;
  quotaResponses(handlers);
  const old = handlers.root_view;
  handlers.root_view = () => ({ ...old(), selection: { driver: "codex", provider: "alpha" } });
  await session.openTree(tree_id);
  const base = handlers.official_quota_read, wait = Promise.withResolvers();
  handlers.official_quota_read = () => wait.promise;
  ui.connectProviders(session.connection.negotiated);
  const overview = ui.createSessionQuota(session, new Element("span"));
  overview.update();
  await settle();
  const { center, list } = quotaCenter(env, overview.snapshot);
  await settle();
  assert.match(list.textContent, /正在读取配额/);
  assert.equal(get("status-quota").textContent, "");
  document.querySelector("main").dataset.panel = "agent";
  center.hide();
  await settle();
  assert.equal(requests("official_quota_read").length, 1);
  wait.resolve(base({ provider_id: "alpha" }));
  await settle();
  assert.match(get("status-quota").textContent, /70%/);
  assert.equal(list.textContent, "");
  assert.equal(requests("official_quota_read").length, 1);
});

test("global quota refresh keeps a two-read limit across visibility changes and skips revoked queued cards", async ctx => {
  const env = await setup(ctx, quotaAccess);
  const { ui, session, handlers, requests } = env;
  const clock = quotaClock(ctx);
  const saved = quotaResponses(handlers, ["alpha", "beta", "gamma", "delta", "epsilon"]);
  const base = handlers.official_quota_read;
  const outstanding = new Map();
  let maximum = 0;
  handlers.official_quota_read = (params, data) => {
    if (data.cancel) return;
    const gate = Promise.withResolvers();
    outstanding.set(data.ticket, () => gate.resolve(base(params)));
    maximum = Math.max(maximum, outstanding.size);
    return gate.promise.finally(() => outstanding.delete(data.ticket));
  };
  async function drain(total) {
    while (outstanding.size) {
      for (const release of outstanding.values()) release();
      await settle();
    }
    assert.equal(maximum, 2);
    assert.equal(requests("official_quota_read").filter(p => p.provider_id).length, total);
    assert.equal(requests("official_quota_read").some(p => p.provider_id === "gamma"), false);
  }
  ui.connectProviders(session.connection.negotiated);
  assert.equal(ui.setRefreshMinutes(5), true);
  const { center, list } = quotaCenter(env);
  await settle();
  assert.equal(outstanding.size, 2);
  saved.providers.gamma.usage_access = false;
  await drain(4);
  assert.match(list.children[2].textContent, /允许用量访问/);
  await clock.hide(true);
  assert.equal(clock.intervals.size, 1);
  await clock.advance(10000);
  await clock.hide(false);
  await drain(4);
  await clock.advance(289999);
  assert.equal(outstanding.size, 0);
  await clock.advance(1);
  assert.equal(outstanding.size, 2);
  await drain(8);
  await clock.hide(true);
  await clock.advance(300000);
  assert.equal(outstanding.size, 2);
  await clock.hide(false);
  assert.equal(outstanding.size, 2);
  await clock.advance(300000);
  assert.equal(requests("official_quota_read").length, 10);
  await drain(12);
  await clock.advance(300000);
  await clock.hide(true);
  assert.equal(requests("official_quota_read").filter(p => p.cancel).length, 0);
  assert.equal(outstanding.size, 2);
  session.connection = { status: "disconnected", error: null };
  ui.connectProviders();
  center.update(true, false);
  assert.equal(requests("official_quota_read").filter(p => p.cancel).length, 2);
  await drain(14);
  assert.doesNotMatch(list.textContent, /70%|25%/);
  await clock.hide(false);
  await clock.advance(300000);
  await drain(14);
  center.hide();
  assert.equal(clock.tasks.size, 0);
  assert.equal(clock.intervals.size, 0);
});

test("transient quota failures keep a marked zero until reset, clear the summary and allow manual retry", async ctx => {
  const { session, handlers, requests, ui, get } = await setup(ctx, quotaAccess, "en");
  const clock = quotaClock(ctx);
  quotaResponses(handlers);
  const old = handlers.root_view;
  handlers.root_view = () => ({ ...old(), selection: { driver: "codex", provider: "alpha" } });
  await session.openTree(tree_id);
  const base = handlers.official_quota_read;
  const zero = base({ provider_id: "alpha" });
  zero.groups[0].buckets[0].remaining_percent = 0;
  zero.groups[0].buckets[0].resets_at = new Date(Date.now() + 45000).toISOString();
  handlers.official_quota_read = () => zero;
  ui.connectProviders(session.connection.negotiated);
  const summary = new Element("span");
  const overview = ui.createSessionQuota(session, summary);
  overview.update();
  await settle();
  assert.equal(summary.textContent, "Left 0%");
  const quota = get("status-quota");
  await clock.advance(1000);
  const correlation = "b".repeat(32);
  let request;
  handlers.official_quota_read = (_, { ticket }) => {
    request = ticket;
    throw { code: "inspection_busy", request_id: ticket, correlation_id: correlation, detail: "PRIVATE", failure: genericInspection };
  };
  get("quota-refresh").click();
  get("quota-refresh").click();
  await settle();
  assert.equal(requests("official_quota_read").length, 2);
  assert.match(quota.textContent, /concurrency limit/);
  assert.match(quota.textContent, /Stale reading/);
  assert.match(quota.textContent, /0% left/);
  assert.equal(quota.querySelector("time").dateTime, zero.checked_at);
  assert.equal(summary.textContent, "");
  assert.ok(quota.textContent.includes("Request ID  " + request));
  assert.ok(quota.textContent.includes("Diagnostic ID  " + correlation));
  assert.doesNotMatch(quota.textContent, /PRIVATE|command_failed|unknown reason/);
  const copy = ctx.mock.fn(async () => {});
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: copy } });
  ctx.after(() => { delete navigator.clipboard; });
  quota.querySelector(".sc-diag-copy").click();
  await settle();
  const [copied] = copy.mock.calls[0].arguments;
  assert.match(copied, /inspection_busy/);
  assert.ok(copied.includes(request) && copied.includes(correlation));
  assert.doesNotMatch(copied, /PRIVATE|command_failed/);
  await clock.advance(30000);
  assert.equal(requests("official_quota_read").length, 2);
  handlers.official_quota_read = (_, { ticket }) => {
    throw { code: "deadline_exceeded", request_id: ticket, correlation_id: "A".repeat(32), failure: genericInspection };
  };
  get("quota-refresh").click();
  await settle();
  assert.equal(requests("official_quota_read").length, 3);
  assert.match(quota.textContent, /Check timed out/);
  assert.doesNotMatch(quota.textContent, /Diagnostic ID|unknown reason/);
  assert.match(quota.textContent, /0% left/);
  assert.equal(quota.querySelector("time").dateTime, zero.checked_at);
  await clock.advance(14000);
  assert.doesNotMatch(quota.textContent, /0% left/);
  assert.equal(quota.querySelector(".usage-meter"), undefined);
  handlers.official_quota_read = base;
  await clock.advance(16000);
  assert.equal(requests("official_quota_read").length, 3);
  get("quota-refresh").click();
  await settle();
  assert.deepEqual(requests("official_quota_read").map(p => p.refresh), [false, true, true, true]);
  assert.equal(summary.textContent, "Left 70%");
  assert.doesNotMatch(quota.textContent, /Stale reading|Check timed out/);
});

test("quota failures reject mismatched receipts, invalid login, changed source and unconfirmed revisions", async ctx => {
  const { session, handlers, ui, get, requests } = await setup(ctx, quotaAccess);
  quotaResponses(handlers);
  ui.connectProviders(session.connection.negotiated);
  const old = handlers.root_view;
  handlers.root_view = () => ({ ...old(), selection: { driver: "codex", provider: "alpha" } });
  await session.openTree(tree_id);
  const quota = get("status-quota"), note = new Element("p");
  const overview = ui.createSessionQuota(session, new Element("span"), note);
  const base = handlers.official_quota_read, config = handlers.config_get;
  const refresh = async () => { get("quota-refresh").click(); await settle(); };
  overview.update();
  await settle();
  const busy = { code: "inspection_busy", failure: genericInspection };
  const auth = { category: "authentication", code: "not_authenticated", stage: "initialize", source: "codex", retryable: false };
  for (const [error, reason] of [
    [{ code: "auth_required", failure: genericInspection }, /账号已变化/],
    [{ code: "command_failed", failure: auth }, /未登录/],
    [{ code: "auth_required", failure: auth }, /未登录/],
    [{ code: "auth_required", failure: { ...auth, category: "network", code: "timeout" } }, /账号已变化.*网络请求超时/],
    [{ code: "forbidden", failure: genericInspection }, /允许用量访问/],
    [{ code: "unsupported_driver", failure: genericInspection }, /不支持此后端/],
    [{ code: "command_failed", failure: { ...auth, category: "version", code: "installation_changed" } }, /安装已变化/],
    [{ ...busy, request_id: "another", correlation_id: "a".repeat(32) }, /未能取得检查结果/],
  ]) {
    assert.match(quota.textContent, /70%/);
    handlers.official_quota_read = (_, { ticket }) => { throw { request_id: ticket, ...error }; };
    await refresh();
    assert.match(quota.textContent, reason);
    assert.doesNotMatch(quota.textContent, /70%|401|another|诊断关联号|原因未确定/);
    handlers.official_quota_read = () => { throw busy; };
    await refresh();
    assert.doesNotMatch(quota.textContent, /70%/);
    handlers.official_quota_read = base;
    await refresh();
  }
  handlers.official_quota_read = () => { throw busy; };
  handlers.config_get = params => ({ ...config(params), provider: { ...config(params).provider, executable: "different" } });
  await refresh();
  assert.doesNotMatch(quota.textContent, /70%/);
  handlers.official_quota_read = base;
  await refresh();
  assert.match(quota.textContent, /70%/);
  handlers.official_quota_read = () => {
    handlers.config_get = params => ({ ...config(params), saved_revision: "e".repeat(64), runtime_revision: null });
    throw busy;
  };
  await refresh();
  assert.doesNotMatch(quota.textContent, /70%/);
  assert.match(note.textContent, /暂无读数.*手动刷新/);
  handlers.config_get = config;
  handlers.official_quota_read = base;
  await refresh();
  assert.match(quota.textContent, /70%/);
  session.connection = { status: "disconnected", error: null };
  ui.connectProviders();
  overview.update();
  const before = requests("official_quota_read").length;
  handlers.official_quota_read = () => { throw busy; };
  session.connection = handlers.connection_state();
  ui.connectProviders(session.connection.negotiated);
  overview.update();
  await settle();
  assert.equal(requests("official_quota_read").length, before + 1);
  assert.match(quota.textContent, /同时检查/);
  assert.doesNotMatch(quota.textContent, /70%/);
});

test("quota revocation while queued or in flight cannot publish a stale account or trigger a late read", async ctx => {
  const { ui, session, get, handlers, requests } = await setup(ctx, quotaAccess);
  const clock = quotaClock(ctx);
  const normal = handlers.root_view;
  handlers.root_view = () => ({ ...normal(), selection: { driver: "codex", provider: "alpha" } });
  const { providers } = quotaResponses(handlers);
  const blocked = Promise.withResolvers();
  void ui.inspectionSlot("alpha", () => blocked.promise);
  ui.connectProviders(session.connection.negotiated);
  await session.openTree(tree_id);
  const overview = ui.createSessionQuota(session, new Element("span"));
  overview.update();
  await settle();
  assert.match(get("status-quota").textContent, /正在读取配额/);
  providers.alpha.usage_access = false;
  blocked.resolve();
  await settle();
  assert.deepEqual(requests("official_quota_read"), []);
  providers.alpha.usage_access = true;
  const base = handlers.official_quota_read;
  const reply = Promise.withResolvers();
  handlers.official_quota_read = () => reply.promise;
  get("quota-refresh").click();
  await settle();
  providers.alpha.usage_access = false;
  reply.resolve(base({ provider_id: "alpha" }));
  await settle();
  assert.doesNotMatch(get("status-quota").textContent, /70%/);
  await clock.advance(30 * 60_000);
  assert.equal(requests("official_quota_read").length, 1);
  assert.match(get("status-quota").textContent, /允许用量访问/);
  session.connection = { status: "disconnected", error: null };
  ui.connectProviders();
  overview.update();
  assert.ok(get("quota-refresh").disabled);
});

test("model graphs weight cache hits across pages and keep costs and missing token counts distinct", async ctx => {
  const { ui, session, get, handlers, requests } = await setup(ctx, quotaAccess);
  const sample = { provider_id: "alpha", model_ref: "alpha/model", model_id: "model", purpose: "chat", calls: "1",
    usage_reported_calls: "1", cache_sample_calls: "1", cache_sample_read_tokens: "8", cache_sample_denominator_tokens: "10",
    uncached_input_tokens: "2", cache_read_tokens: "8", cache_write_tokens: "0", output_tokens: "0", reasoning_tokens: null,
    total_tokens: "10", costs_micros: { USD: "100001" } };
  const cursor = "r" + tree_id;
  handlers.model_usage = ({ after_id }) => after_id
    ? { model_usage: [{ ...sample, cache_sample_read_tokens: "0", cache_sample_denominator_tokens: "90", uncached_input_tokens: "90",
      cache_read_tokens: "0", total_tokens: "90", costs_micros: { CNY: "700000" } }], partial: true }
    : { model_usage: [sample], partial: false, next_after_id: cursor };
  const host = get("models-home");
  const models = ui.createModelUsage(session, host);
  models.open(() => true);
  await settle();
  const chart = host.querySelector(".usage-chart");
  const detail = host.querySelector(".model-breakdown");
  assert.ok(detail.hidden);
  assert.match(host.textContent, /统计不完整/);
  assert.match(host.querySelector(".model-metrics").textContent, /CNY 0\.7 · \$0\.100001/);
  assert.equal(chart.querySelectorAll(".usage-meter")[2].getAttribute("aria-valuenow"), "8");
  assert.match(chart.title, /加权缓存命中率 8% · 8 \/ 100 Token/);
  chart.click();
  assert.equal(detail.hidden, false);
  assert.match(detail.textContent, /缓存写0输出0推理—总 Token100/);
  assert.deepEqual(requests("model_usage"), [{}, { after_id: cursor }]);
  const refresh = () => host.querySelector("form").onsubmit({ preventDefault() {} });
  handlers.model_usage = () => { throw { code: "command_failed" }; };
  refresh();
  await settle();
  assert.match(host.textContent, /仍显示上次查询结果/);
  assert.equal(host.querySelector(".usage-chart"), chart);
  handlers.model_usage = () => { throw { code: "forbidden" }; };
  refresh();
  await settle();
  assert.equal(host.querySelector(".usage-chart"), undefined);
  models.reset();
  assert.equal(host.querySelector(".usage-chart"), undefined);
});

test("role share uses all recorded executions, leaves a zero denominator blank and preserves the edit action", async ctx => {
  const { ui, session, get, handlers } = await setup(ctx, quotaAccess, "en");
  const role = { scope: "global", profile_id: "writer", kind: "star", state: "active", display_name: "Writer" };
  handlers.profiles_list = ({ scope }) => ({ profiles: scope === "global" ? [role] : [], truncated: false });
  handlers.profile_usage = () => ({ usage: [], partial: false });
  const visits = [];
  const roles = ui.createProfileUsage(session, target => visits.push(target));
  const host = get("profile-home");
  await roles.reload();
  assert.equal(host.querySelector(".share-track"), undefined);
  handlers.profile_usage = () => ({ usage: [
    { ...role, calls: "3", reported_calls: "2", total_tokens: "0" },
    { ...role, profile_id: "helper", calls: "1", reported_calls: "0" },
  ], partial: false });
  await roles.reload();
  const writer = host.querySelector(".role-identity").parentElement;
  assert.equal(writer.querySelector(".share-track").getAttribute("aria-valuenow"), "75");
  assert.match(writer.getAttribute("aria-label"), /^Writer · .+ · writer$/);
  assert.match(writer.textContent, /0Partial/);
  assert.match(writer.title, /3 \/ 4 executions\nReported tokens 0\nCoverage 2 \/ 3 executions/);
  assert.match(host.querySelector("summary").title, /75%/);
  writer.click();
  assert.deepEqual(visits, [role]);
});

test("English Archive action keeps conversations indefinitely and permanent deletion separate", async ctx => {
  const env = await setup(ctx, ["core"], "en");
  await env.session.loadSessions();
  const { archived } = sidebar(env);
  const actions = env.get("project-list").querySelector(".session-quick").querySelectorAll("button");
  const archive = actions.find(button => !button.hasAttribute("aria-haspopup"));
  assert.equal(archive.title, "Archive");
  assert.match(archive.attributes["aria-label"], /Archive.*First/);
  assert.match(archived.page.textContent, /kept indefinitely.*confirm permanent deletion/);
  assert.doesNotMatch(archived.page.textContent, /14 days|Trash/);
});

test("the sidebar groups worktrees under their project and cleanup survives a stale index", async ctx => {
  const env = await setup(ctx);
  const { body, session, handlers, get, requests } = env;
  const worktree_id = "9".repeat(32);
  const dir = "C:\\checkouts\\root-" + worktree_id;
  const project = { project_id: "a".repeat(64), project_root: workspace, updated_at: at };
  const branch = { ...project, workspace_key: "b".repeat(64), workspace: dir, worktree_id, worktree_state: "active",
    branch: "feature", base_ref: "refs/heads/main", base_oid: "d".repeat(40), tree_count: 3 };
  handlers.list_workspaces = () => ({ workspaces: [branch,
    { ...project, workspace_key: project.project_id, workspace, branch: "main", tree_count: 2 }], truncated: false });
  handlers.root_worktree_clean = () => ({ worktree_id, worktree_state: "cleaned" });
  await session.loadProjects();
  session.openWorkspace(dir);
  await session.openTree(tree_id);
  sidebar(env);
  assert.equal(get("project-list").querySelector(".project-row").title, workspace);
  const children = get("project-list").querySelector(".project-children");
  assert.match(children.querySelector(".workspace-branches").textContent, /Worktree · feature/);
  assert.match(children.querySelector(".branch-siblings").textContent, /主目录 · main/);
  const create = get("create-worktree"), chat = get("new-thread");
  assert.equal(create.parentElement, chat.parentElement);
  assert.ok(!chat.hidden && !create.hidden && create.getAttribute("aria-label"));
  assert.ok(session.canManage());
  const more = children.querySelector(".workspace-branches").querySelector(".context-trigger");
  more.click();
  assert.match(body.querySelector(".context-menu").textContent, /复制路径.*复制分支名/);
  body.querySelector(".context-menu").querySelector(".danger").click();
  const dialog = body.querySelector(".worktree-dialog");
  assert.ok(dialog.open && dialog.textContent.includes(dir));
  assert.match(dialog.textContent, /未被忽略的未跟踪文件会阻止清理.*被忽略的文件不阻止清理.*先移走/);
  assert.deepEqual(requests("root_worktree_clean"), []);
  dialog.querySelector(".danger").click();
  await settle();
  assert.deepEqual(requests("root_worktree_clean"), [{ worktree_id }]);
  assert.ok(!dialog.open && session.worktreeCleaned);
  more.click();
  assert.equal(body.querySelector(".context-menu").querySelector(".danger"), undefined);
  assert.equal(session.canManage(), false);
  assert.match(children.querySelector(".workspace-branches").textContent, /已清理/);
  assert.equal(session.selectedTree, tree_id);
  assert.equal(session.root.head_seq, "9");
  session.newThread();
  assert.equal(session.selectedTree, "");
  assert.equal(session.worktreeCleaned, true);
  assert.equal(session.canManage(), false);
  session.openWorkspace("C:\\another");
  await settle();
  const rows = get("project-list").querySelectorAll(".project-row");
  assert.deepEqual(rows.map(b => b.value), ["C:\\another", workspace]);
  // The index total includes archived and workflow trees. Only loaded,
  // distinct Agent conversations contribute to the displayed chat count.
  assert.equal(rows[1].querySelector(".tree-count").textContent, "1");
});

test("slow_consumer replaces only the affected stream, acknowledging the snapshot before covered batches", async ctx => {
  const { ui, session, handlers, requests } = await setup(ctx);
  const unaffected = new ui.ThreadSession(() => {}, () => {});
  await unaffected.connect();
  unaffected.workspace = workspace;
  const otherTree = "3".repeat(32);
  const ids = [primary, "c".repeat(32), "d".repeat(32)];
  const channels = [];
  const view = handlers.root_view;
  handlers.root_view = params => ({ ...view(), tree_id: params.tree_id });
  handlers.subscribe_open = (params, data) => {
    const subscription_id = ids[channels.length];
    const send = frame => data.subscription_frame.onmessage({ ...frame, subscription_id });
    channels.push(send);
    send({ kind: "boundary", after_seq: params.after_seq, boundary: channels.length === 3
      ? { mode: "snapshot", head_seq: "12" } : { mode: "replay", head_seq: "9" } });
    return subscription_id;
  };
  await session.openTree(tree_id);
  await unaffected.openTree(otherTree);
  const generation = unaffected.generation;
  channels[0]({ kind: "ended", error: { code: "slow_consumer" } });
  await settle();
  assert.deepEqual(requests("unsubscribe"), [{ subscription_id: primary }]);
  assert.deepEqual(requests("subscribe_open").map(q => q.tree_id), [tree_id, otherTree, tree_id]);
  assert.equal(session.caughtUp, false);
  const event = (seq, type) => ({ seq, type, at, payload: {} });
  channels[0]({ kind: "events_batch", tree_id, events: [event("10", "root.archived")] });
  channels[1]({ kind: "events_batch", tree_id: otherTree, events: [event("10", "root.pinned")] });
  await settle();
  assert.ok(unaffected.caughtUp && unaffected.root.pinned_at === at);
  assert.equal(unaffected.generation, generation);
  assert.equal(session.root.archived_at, undefined);
  channels[2]({ kind: "snapshot", snapshot: { tree_id, snapshot_seq: "12", tree_state: [], pending: [], partial_text: [] },
    root_view: { ...view(), head_seq: "14" } });
  await settle();
  assert.equal(session.caughtUp, true);
  assert.equal(session.root.head_seq, "14");
  assert.deepEqual(requests("subscribe_applied"), [
    { subscription_id: ids[1], seq: "10" }, { subscription_id: ids[2], seq: "12" },
  ]);
  channels[2]({ kind: "events_batch", tree_id, events: [event("13", "root.archived"), event("14", "root.unarchived")] });
  await settle();
  assert.equal(session.root.archived_at, undefined);
  assert.equal(requests("subscribe_applied").at(-1).seq, "14");
  channels[2]({ kind: "events_batch", tree_id, events: [event("15", "root.pinned")] });
  await settle();
  assert.equal(session.root.pinned_at, at);
  assert.deepEqual(requests("subscribe_applied").at(-1), { subscription_id: ids[2], seq: "15" });
  assert.equal(channels.length, 3);
});

const savedRevision = "e".repeat(64);
const reader = { type: "stdio", command: "old", enabled: true, args_set: true, url_redacted: false,
  env: { TOKEN: { source: "literal", local_set: false, process_override: false } } };

async function mcpPanel(ctx, servers = { reader }) {
  const { ui, session, get, handlers, requests } = await setup(ctx, ["core", "profiles", "inspection"], "en");
  const root = get("mcp-root");
  const saved = { state: "editable", saved_revision: savedRevision, restart_required: false,
    runtime_revision: null, active_file: null, main: "", mcp: { enabled: true, servers } };
  handlers.config_get = () => structuredClone(saved);
  handlers.config_apply = ({ ops: [{ op, server_id, fields }] }) => {
    saved.saved_revision = saved.saved_revision === savedRevision ? "f".repeat(64) : "a".repeat(64);
    if (op === "set_mcp") saved.mcp.enabled = fields.enabled;
    if (op === "put_mcp_server") {
      const { args, ...visible } = fields;
      servers[server_id] = { url_redacted: false, ...servers[server_id], ...visible,
        args_set: args ? args.length > 0 : servers[server_id].args_set };
    }
    return { saved_revision: saved.saved_revision, restart_required: false };
  };
  const panel = ui.createMCPSettings(root, () => session.connection.negotiated, () => session.workspace);
  panel.open();
  await settle();
  assert.deepEqual(requests("config_get"), [{ mcp: true }]);
  assert.deepEqual(requests("mcp_probe"), []);
  assert.deepEqual(requests("config_apply"), []);
  const button = label => root.querySelectorAll("button").find(node => node.textContent === label);
  const input = placeholder => root.querySelectorAll("input").find(node => node.placeholder === placeholder);
  return { panel, root, button, input, handlers, requests, session };
}

test("MCP adds a stdio server, checking JSON arguments before saving both tool filters", async ctx => {
  const { panel, root, button, input, requests } = await mcpPanel(ctx, {});
  button("Add server").click();
  const editor = root.querySelector(".mcp-editor");
  input("my_server").value = "reader";
  input("npx").value = "node";
  const [args, allow, deny] = editor.querySelectorAll("textarea");
  args.value = '["--mode", 1]';
  allow.value = "read_*\nlist_*";
  deny.value = "*_private";
  editor.oninput();
  assert.match(root.querySelector(".mcp-status").textContent, /JSON array/);
  assert.equal(panel.close(), true);
  panel.open();
  await settle();
  button("Add server").click();
  assert.equal(root.querySelector("textarea").value, args.value);
  assert.equal(requests("config_apply").length, 0);
  root.querySelector("textarea").value = '["--mode", "read"]';
  root.querySelector(".mcp-editor").oninput();
  assert.equal(requests("config_apply").length, 0);
  button("Confirm and create server").click();
  button("Confirm and create server").click();
  await settle();
  assert.deepEqual(requests("config_apply"), [{ expected_revision: savedRevision, ops: [{
    op: "put_mcp_server", server_id: "reader", fields: { type: "stdio", enabled: true, command: "node",
      args: ["--mode", "read"], allow_tools: ["read_*", "list_*"], deny_tools: ["*_private"] },
  }] }]);
  assert.equal(input("my_server").readOnly, true);
  assert.equal(input("npx").value, "node");
  assert.equal(root.querySelector("textarea").closest("label").hidden, true);
  assert.equal(panel.close(), true);
});

test("MCP toggles keep hidden credentials and arguments, and global changes use the reloaded revision", async ctx => {
  const { root, button, requests } = await mcpPanel(ctx);
  const editor = root.querySelector(".mcp-editor");
  const enabled = editor.querySelector(".mcp-toggle").querySelector("input");
  enabled.checked = false;
  editor.oninput({ target: enabled });
  assert.equal(button("Disable MCP").disabled, true);
  await settle();
  assert.equal(button("Probe tools").disabled, true);
  assert.ok(root.querySelector(".mcp-binding"));
  assert.ok(root.querySelector("textarea").closest("label").hidden);
  button("Disable MCP").click();
  await settle();
  assert.deepEqual(requests("config_apply"), [
    { expected_revision: savedRevision, ops: [{ op: "put_mcp_server", server_id: "reader",
      fields: { type: "stdio", command: "old", enabled: false, allow_tools: [], deny_tools: [] } }] },
    { expected_revision: "f".repeat(64), ops: [{ op: "set_mcp", fields: { enabled: false } }] },
  ]);
  assert.ok(button("Confirm enabling MCP"));
  assert.equal(button("Probe tools").disabled, true);
});

test("MCP unlocks a completed superseded ticket while retaining its unsent draft for comparison", async ctx => {
  const { root, button, requests, handlers } = await mcpPanel(ctx);
  let ticket;
  handlers.config_apply = (_, data) => {
    ticket = data.ticket;
    throw { code: "run_unresolved", request_id: ticket };
  };
  handlers.get_command_receipt = () => ({ command_receipt: { state: "done", reply: JSON.stringify({
    kind: "result", request_id: ticket, value: { config_write: { saved_revision: "a".repeat(64), restart_required: false } },
  }) } });
  const editor = root.querySelector(".mcp-editor");
  const enabled = editor.querySelector(".mcp-toggle").querySelector("input");
  enabled.checked = false;
  editor.oninput({ target: enabled });
  await settle();
  assert.equal(root.querySelector(".mcp-body").disabled, true);
  button("Reload to verify").click();
  await settle();
  assert.equal(root.querySelector(".mcp-body").disabled, false);
  assert.match(root.querySelector(".mcp-status").textContent, /original request completed/i);
  assert.equal(root.querySelector(".mcp-editor").querySelector(".mcp-toggle").querySelector("input").checked, false);
  button("Discard changes").click();
  await settle();
  assert.equal(root.querySelector(".mcp-editor").querySelector(".mcp-toggle").querySelector("input").checked, true);
  assert.equal(requests("config_apply").length, 1);
});

test("MCP changing the program clears hidden arguments and environment references before dispatch", async ctx => {
  const { root, input, button, requests } = await mcpPanel(ctx);
  const editor = root.querySelector(".mcp-editor");
  const args = editor.querySelector("textarea");
  const command = input("npx");
  assert.equal(args.closest("label").hidden, true);
  assert.ok(editor.querySelector(".mcp-binding"));
  command.value = "new";
  command.oninput();
  editor.oninput();
  assert.equal(args.closest("label").hidden, false);
  assert.equal(editor.querySelector(".mcp-warning").hidden, false);
  assert.ok(!editor.querySelector(".mcp-binding"));
  assert.equal(requests("config_apply").length, 0);
  button("Confirm changes").click();
  await settle();
  assert.deepEqual(requests("config_apply"), [{ expected_revision: savedRevision, ops: [{
    op: "put_mcp_server", server_id: "reader", fields: { type: "stdio", command: "new", enabled: true,
      allow_tools: [], deny_tools: [], args: [], env: {} },
  }] }]);
  assert.equal(input("npx").value, "new");
  assert.ok(!root.querySelector(".mcp-binding"));
  assert.equal(root.querySelector("textarea").closest("label").hidden, false);
});

test("MCP rejects broken globs and waits for confirmation before clearing an allowlist", async ctx => {
  const { root, button, requests } = await mcpPanel(ctx, { reader: { ...reader, allow_tools: ["read_*"] } });
  const editor = root.querySelector(".mcp-editor"), allow = editor.querySelectorAll("textarea")[1];
  for (const pattern of ["[", "[]", "[a-]"]) {
    allow.value = pattern;
    editor.oninput({ target: allow });
    editor.events.focusout({});
    await settle();
    assert.match(root.querySelector(".mcp-status").textContent, /glob/);
    assert.equal(requests("config_apply").length, 0);
  }
  allow.value = "";
  editor.oninput({ target: allow });
  editor.events.focusout({});
  await settle();
  assert.equal(requests("config_apply").length, 0);
  assert.equal(button("Confirm changes").hidden, false);
  button("Confirm changes").click();
  await settle();
  assert.deepEqual(requests("config_apply")[0].ops[0].fields.allow_tools, []);
  assert.deepEqual(requests("mcp_probe"), []);
});

test("MCP previews the saved directory in its workspace and drops late or dirty probe results", async ctx => {
  const { root, button, handlers, session, requests } = await mcpPanel(ctx);
  const report = { status: "ok", workspace, server_id: "reader", tools: [
    { name: "read_file", allowed: true }, { name: "read_private", allowed: false },
  ] };
  handlers.mcp_probe = () => report;
  assert.ok(root.textContent.includes(workspace));
  button("Probe tools").click();
  await settle();
  assert.deepEqual(requests("mcp_probe"), [{ server_id: "reader", workspace, expected_revision: savedRevision }]);
  const directory = root.querySelector(".mcp-directory");
  assert.match(directory.textContent, /1 of 2 tools allowed/);
  assert.deepEqual(directory.querySelectorAll("li").map(n => n.textContent), ["read_fileAllowed", "read_privateFiltered"]);
  const late = Promise.withResolvers();
  handlers.mcp_probe = () => late.promise;
  button("Probe tools").click();
  await settle();
  session.workspace = "C:\\other";
  late.resolve(report);
  await settle();
  assert.ok(root.textContent.includes(session.workspace));
  assert.ok(!root.querySelector(".mcp-directory"));
  root.querySelector(".mcp-editor").querySelectorAll("textarea")[1].value = "safe_*";
  root.querySelector(".mcp-editor").oninput();
  assert.equal(button("Probe tools").disabled, true);
  assert.equal(requests("mcp_probe").length, 2);
});

test("HTTP inline first model creation previews all five assignments and merges keys only once", async ctx => {
  const { ui, session, body, requests } = await setup(ctx, ["core", "profiles"], "en");
  const provider = { id: "a", protocol: "openai-chat",
    options: { baseURL: "https://example.invalid", url_redacted: false, apiKey: { source: "none" } } };
  const view = { provider, state: "editable", saved_revision: savedRevision, main: "a/shared",
    models: { subagent: "a/worker", web: "a/vendor/web", compact: "a/shared", image: "a/draw" } };
  const catalog = { read: async () => ({ ...view, items: [
    { provider_id: "a", driver: "native", manual: true, model: view.main },
  ] }) };
  const writes = [];
  const http = ui.createHttpModels({ ack: session.connection.negotiated, provider_id: "a", provider,
    expected_revision: savedRevision, view, catalog, selecting: true, current: () => true, onApply: plan => writes.push(plan) });
  body.append(http.element);
  await settle();
  const search = http.element.querySelector("input");
  search.value = "vendor/web";
  search.oninput();
  search.onkeydown({ key: "Enter", preventDefault() {} });
  const dialog = http.element.querySelector("dialog");
  assert.equal(dialog.open, true);
  assert.deepEqual(dialog.querySelector(".warning").querySelectorAll("p").slice(-4).map(n => n.textContent),
    ["shared · Main / Compression", "worker · Subtasks", "vendor/web · Web", "draw · Drawing"]);
  const confirm = dialog.querySelector(".primary");
  confirm.onclick({ isTrusted: false, detail: 1 });
  assert.deepEqual(writes, []);
  confirm.onclick({ isTrusted: true, detail: 1 });
  confirm.onclick({ isTrusted: true, detail: 2 });
  assert.deepEqual(writes, [{ provider_id: "a", expected_revision: savedRevision, selectModel: "a/vendor/web",
    ops: ["vendor/web", "shared", "worker", "draw"].map(model_key => ({ op: "put_model", provider_id: "a", model_key, fields: {} })) }]);
  assert.deepEqual(requests("provider_models_discover"), []);
  http.dispose();
});

test("HTTP details share global discovery for exact ready presets and keep custom discovery manual", async ctx => {
  const { ui, session, body, handlers, requests } = await setup(ctx, quotaAccess);
  const clock = quotaClock(ctx);
  const active = { id: "direct", protocol: "openai-chat", options: {
    baseURL: "https://api.openai.com", url_redacted: false, apiKey: { source: "env", key: "KEY", local_set: true },
  } };
  const ack = session.connection.negotiated, main = "direct/default";
  let provider = active, revision = saved_revision;
  let state = "complete";
  handlers.config_get = ({ provider_id }) => ({ state: "editable", main, ...(provider_id && { provider }),
    saved_revision: revision, runtime_revision: revision });
  handlers.config_catalog = ({ view }) => ({ view, basis: view, main, models: {},
    items: [{ provider_id: "direct", driver: "native", enabled: provider.enabled, manual: true, model: main }] });
  handlers.provider_models_discover = () => ({ state, provider_id: provider.id, saved_revision: revision, checked_at: at,
    ids: state === "complete" ? ["vendor/foo"] : [] });
  const reads = () => requests("provider_models_discover");
  async function mount() {
    const panel = ui.createHttpModels({ ack, provider_id: "direct", provider, expected_revision: revision,
      current: () => true, view: handlers.config_get({ provider_id: "direct" }), onApply: assert.fail,
      catalog: ui.savedCatalog(revision, () => ack) });
    body.append(panel.element);
    await settle();
    return { ...panel, refresh: panel.element.querySelector(".icon") };
  }
  ui.connectProviders(ack);
  await settle();
  assert.deepEqual(reads(), [{ provider_id: "direct", expected_revision: saved_revision }]);
  const preset = await mount();
  assert.equal(reads().length, 1);
  assert.match(preset.element.textContent, /vendor\/foo/);
  state = "unsupported";
  preset.refresh.onclick({ detail: 1, isTrusted: true });
  await settle();
  assert.equal(reads().length, 2);
  assert.doesNotMatch(preset.element.textContent, /vendor\/foo/);
  preset.dispose();
  state = "complete";
  let version = 0;
  async function change(next) {
    const before = reads().length;
    provider = next;
    revision = (++version).toString(16).padStart(64, "0");
    ui.settingsRevision(ack, revision);
    await settle();
    assert.deepEqual(await ui.refreshProviders(ack, true), { checked: 0, failed: 0 });
    const panel = await mount();
    assert.equal(reads().length, before);
    assert.doesNotMatch(panel.element.textContent, /vendor\/foo/);
    return panel;
  }
  for (const options of [{ apiKey: { source: "none" } }, { apiKey: { source: "env", key: "KEY" } },
    { url_redacted: true }, { baseURL: "https://api.openai.com/" }, { completionPath: "/alternate" },
    { headers: { "X-Custom": { source: "literal" } } }]) {
    const panel = await change({ ...active, options: { ...active.options, ...options } });
    panel.dispose();
  }
  const disabled = await change({ ...active, enabled: false });
  assert.ok(disabled.refresh.disabled);
  disabled.dispose();
  const custom = await change({ ...active, options: { ...active.options, baseURL: "https://example.invalid" } });
  custom.refresh.onclick({ detail: 1, isTrusted: true });
  await ctx.waitFor(() => assert.match(custom.element.textContent, /vendor\/foo/));
  assert.deepEqual(reads().slice(2), [{ provider_id: "direct", expected_revision: revision }]);
  custom.dispose();
  const reopened = await mount();
  assert.match(reopened.element.textContent, /vendor\/foo/);
  assert.equal(reads().length, 3);
  reopened.dispose();
  const switched = await change({ ...active, options: { ...active.options, baseURL: "https://other.invalid" } });
  switched.dispose();
  assert.equal(clock.tasks.size, 0);
  assert.equal(clock.intervals.size, 1);
  assert.deepEqual(requests("config_apply"), []);
});

test("HTTP discovery accepts a ready custom authentication header, but metadata and missing references cannot authorize it", async ctx => {
  const { ui } = await setup(ctx);
  const ready = (headers, enabled = true) => ui.httpCredentialsReady({ enabled, options: { apiKey: { source: "none" }, headers } });
  const auth = { source: "env", key: "SERVICE_TOKEN", local_set: true };
  const meta = { "X-Region": { source: "literal" }, "OpenAI-Project": { source: "file" }, "X-LC_ALL": { source: "literal" } };
  assert.equal(ready(meta), false);
  assert.equal(ready({ ...meta, "X-Service-Token": auth }), true);
  assert.equal(ready({ "X-Service-Token": { ...auth, local_set: false, process_override: true } }), true);
  assert.equal(ready({ "X-Service-Token": auth, "X-Other": { ...auth, local_set: false } }), false);
  assert.equal(ready({ "X-Service-Token": auth }, false), false);
});

test("IPC 2.0 grants method groups by mode and keeps diagnostics off the main connection", async ctx => {
  const { ui, session } = await setup(ctx);
  const groups = ["core", "media", "workflows", "profiles", "inspection", "diagnostics"];
  assert.deepEqual(ui.capabilityGroups, groups);
  const ack = { ...session.connection.negotiated, capabilities: groups.slice(0, -1) };
  assert.ok(ui.validMainConnection(ack));
  assert.ok(ui.validMainConnection({ ...ack, tool_call_sequences: true }));
  for (const tool_call_sequences of [false, null, "true", 1]) {
    assert.equal(ui.validMainConnection({ ...ack, tool_call_sequences }), false);
  }
  for (const invalid of [{ minor: 1 }, { mode: undefined }, { mode: "other" }, { capabilities: groups },
    { capabilities: ["media"] }, { capabilities: ["core", "core"] }, { capabilities: ["core", "other"] }]) {
    assert.equal(ui.validMainConnection({ ...ack, ...invalid }), false);
  }
  const ephemeral = { ...ack, mode: "ephemeral" };
  assert.ok(ui.validMainConnection(ephemeral));
  for (const [group, method, allowed] of [["core", "root_turn_items", true], ["media", "media_upload_begin", true],
    ["workflows", "workflow_gate_answer", true], ["profiles", "config_apply", false], ["inspection", "mcp_probe", false]]) {
    assert.equal(ui.supportsMethod(ack, method), true);
    assert.equal(ui.supportsMethod({ ...ack, capabilities: ack.capabilities.filter(name => name !== group) }, method), false);
    assert.equal(ui.supportsMethod(ephemeral, method), allowed);
  }
  assert.equal(ui.supportsMethod(ack, "logs_query"), false);
  assert.equal(ui.supportsMethod({ ...ack, capabilities: ["diagnostics"] }, "logs_query"), true);
});

test("numbered tool history reopens at a fresh head when the same Core changes its projection", async ctx => {
  const { session, handlers, requests } = await setup(ctx);
  const changes = requests("connection_state")[0].connection_changed.onmessage;
  const old = handlers.connection_state();
  const numbered = { ...old, negotiated: { ...old.negotiated, tool_call_sequences: true } };
  await session.openTree(tree_id);
  for (const [connection, count] of [[numbered, 2], [numbered, 2], [old, 3]]) {
    changes({ status: "connecting" });
    changes(connection);
    await settle();
    assert.equal(requests("root_view").length, count);
    assert.equal(requests("subscribe_open").length, count);
  }
});

test("the desktop ships all six controllers in one Vite entry chunk alongside one stylesheet", async () => {
  const output = await productionOutput();
  const chunks = output.filter(file => file.type === "chunk");
  assert.equal(chunks.length, 1);
  assert.ok(chunks[0].isEntry);
  assert.match(chunks[0].fileName, /\.js$/);
  assert.equal(output.filter(file => file.fileName.endsWith(".css")).length, 1);
  const modules = Object.entries(chunks[0].modules).filter(([, info]) => info.renderedLength > 0)
    .map(([id]) => id.replaceAll("\\", "/"));
  for (const name of ["composer", "control-center", "workbench", "inspector", "workflow-start", "interactions", "context-menu", "draft-store", "stars-directory"]) {
    assert.ok(modules.some(id => id.endsWith("/src/" + name + ".ts")), name);
  }
});

test("sidebar add-project button opens the native folder picker directly and falls back to manual input on error", async ctx => {
  assert.ok(!("popovertarget" in markup.get("project").attrs));
  const { ui, session, get, handlers } = await setup(ctx);
  const input = get("workspace", "input");
  const error = get("workspace-picker-error", "p");
  const projectButton = get("project", "button");
  const opened = [];
  let errors = 0;
  handlers.pick_workspace = () => "D:\\Projects\\Demo";
  const handler = ui.createWorkspacePicker(session, input, path => opened.push(path), () => { errors++; });
  await handler({ isTrusted: true, currentTarget: projectButton });
  assert.deepEqual(opened, ["D:\\Projects\\Demo"]);
  assert.equal(errors, 0);
  assert.equal(error.hidden, true);
  assert.equal(projectButton.hasAttribute("aria-busy"), false);

  handlers.pick_workspace = () => { throw { code: "picker_failed" }; };
  await handler({ isTrusted: true, currentTarget: projectButton });
  assert.equal(errors, 1);
  assert.equal(opened.length, 1);
});

// Run the actual entry, connection renderer, workbench, navigation and picker.
// Unrelated views only need to accept the initial render and panel changes.
const otherViews = {
  output: "RootOutput", "media-view": "MediaViewer",
  "task-cancel": "createTaskCancel", "task-history": "createTaskHistory",
  "workflow-controls": "createWorkflowControls", "workflow-progress": "createWorkflowProgress",
  "workspace-status": "createWorkspaceStatus", composer: "createComposer", "control-center": "createControlCenter",
  inspector: "createInspector", "workflow-start": "createWorkflowStart", interactions: "createInteractions",
  "profile-usage": "createProfileUsage", "usage-center": "createUsageCenter", profiles: "createProfiles",
  "workflow-home": "createWorkflowHome", workflows: "createWorkflows",
};
const stubs = Object.fromEntries(Object.entries(otherViews).map(([name, view]) => [
  name, view === "createProfiles" ? "export const createProfiles = window.inactiveView, layers = {};"
    : view === "createWorkflowStart" ? "export const createWorkflowStart = window.workflowStart;"
    : 'export const ' + view + ' = window.inactiveView;',
]));
stubs["shared-context"] = "export const sharedUpdateBlockers = () => [];";
stubs.output += " export const loadedTurns = () => [];";

async function desktop(ctx, language = "zh", error, withPending = false) {
  const env = environment(ctx, ["core", "workflows"], language);
  const { get, handlers } = env;
  document.documentElement = new Element("html");
  document.addEventListener = window.addEventListener = () => {};
  window.inactiveView = function () {
    return Object.assign(() => {}, { update() {}, render() {}, reset() {}, clear() {}, leaveView() {}, select() {}, hide() {},
      available: () => false, canNavigate: () => true, toWorkbench: run => run(), canChooseModel: () => false,
      updateIdle: () => true, updateCheckpoint: () => ({ generation: 0, blockers: [] }), updateBlockers: () => [],
      open() {}, refresh() {}, filter() {}, onStarted() {}, rememberPosition() {}, workflowTasks() {}, workflowFinished() {},
      direct: { use() {} }, targets: { globalTarget: () => false } });
  };
  window.workflowStart = (_, started) => {
    env.started = started;
    return window.inactiveView();
  };
  sidebarMarkup(env);
  get("workflow-history").append(get("runs-search", "input"), get("runs-list"), get("runs-notice"));
  get("workflow-home").append(get("workflow-desk"), get("catalog"));
  get("workflow-desk").append(get("workflow-overview"), get("workflow-live"));
  get("workflow-overview").append(get("tasks-filter", "button"), get("tasks-list"), get("tasks-notice"));
  get("workflow-live").append(get("workflow-feed"));
  get("output-scroll").append(get("transcript"));
  get("activity-panel").append(new Element("div", "all-clear"), get("problem"));
  get("panel-heading").append(new Element("h2"), get("panel-project", "button"));
  get("open-usage", "button");
  get("open-settings", "button").append(get("settings-badge", "span"));
  get("open-workflows").append(new Element("span"));
  get("open-agent").append(new Element("span"));
  get("open-agent").setAttribute("aria-current", "page");
  get("navigation").append(get("open-agent"), get("open-workflows"), get("project-links"), get("stars-navigation"));
  get("stars-navigation").append(get("manage-workflows"), get("manage-profiles"), get("workflow-history"));
  get("stars-navigation").hidden = get("workflows-panel").hidden = true;
  get("project-links").append(get("project", "button"), get("workspace-form", "form"));
  get("workspace-form").append(get("workspace", "input"), get("workspace-picker-error", "p"));
  get("workspace-picker-error").hidden = get("expand", "button").hidden = true;
  if (error) handlers.connection_state = () => ({ status: "disconnected", error });
  if (withPending) {
    const views = { ...stubs };
    delete views.interactions;
    delete views["workflow-progress"];
    views.inspector = "export const createInspector = window.inspector;";
    window.inspector = () => ({ ...window.inactiveView(), reviewButton() {},
      setPending(state) { get("pending-view").hidden = state !== "open"; } });
    delete views["workflow-controls"];
    get("pending-view").append(get("pending-summary"), get("collapse-pending", "button"), get("items"));
    get("thread").append(get("pending-view"), get("inspect-pending", "button"), get("output-scroll"));
    get("workflow-gate").append(new Element("p"), new Element("button"));
    get("workflow-identity").append(new Element("div"));
    env.events = {};
    window.addEventListener = (name, listener) => { env.events[name] = listener; };
    Object.assign(env, await source("main", "export { session, interactions, workflowControls, updateControlCenter };", views));
  } else Object.assign(env, await source("main", "export { session, composer, progress };", stubs));
  await settle();
  return env;
}

test("a late handshake echo does not replace the update watch but a physical reconnect on the same Core does", async ctx => {
  const { handlers, requests } = await desktop(ctx);
  const changes = requests("connection_state")[0].connection_changed.onmessage;
  for (let index = 1; index <= 2; index++) {
    changes({ status: "connecting" });
    changes(handlers.connection_state());
    await settle();
    assert.equal(requests("desktop_update").length, index);
  }
});

test("update blockers navigate to the original worktree, new conversation, workflow progress and receipt without submitting", async ctx => {
  const { get, handlers, requests, composer, progress, session } = await desktop(ctx);
  const watch = requests("desktop_update")[0];
  watch.events.onmessage({ kind: "state", lease: primary, mode: "check_only", checked_at: null, retry_at: null, unavailable: null });
  watch.events.onmessage({ kind: "available", ticket: instance_id, current: "2.3.0", latest: "2.4.0", summary: "" });
  const read = Promise.withResolvers();
  handlers.root_view = () => read.promise;
  const checkout = "D:\\Checkouts\\Topic";
  const project = { ...branchProject, workspace: checkout };
  handlers.list_sessions = ({ workspace }) => workspace === checkout ? page(branchRow) : page();
  const receipt = new Element("div");
  get("activity-panel").append(receipt);
  const reveal = progress.reveal = ctx.mock.fn();
  session.indexWorkspace(project);
  handlers.list_workspaces = () => index(firstProject, project);
  await session.loadProjects();
  await session.loadDirectory(checkout);
  function locate(target) {
    composer.updateCheckpoint = () => ({ generation: 1, blockers: [{ target, location: "unrelated · label", reason: "review" }] });
    get("open-update").click();
    get("install-update").onclick({ isTrusted: true, detail: 1 });
    const button = get("update-status").querySelector("button");
    if (target.kind === "conversation" && target.tree) assert.match(button.getAttribute("aria-label"), /Topic note · 444444…4444/);
    button.onclick({ isTrusted: true, detail: 1 });
  }
  locate({ kind: "conversation", workspace: checkout.toLowerCase(), tree: branchTree });
  assert.deepEqual(requests("root_view").at(-1), { workspace: checkout, tree_id: branchTree });
  locate({ kind: "conversation", workspace, tree: "" });
  assert.equal(session.workspace, workspace);
  assert.equal(session.selectedTree, "");
  locate({ kind: "progress", workspace: otherWorkspace, tree: starsTree });
  assert.deepEqual(requests("root_view").at(-1), { workspace: otherWorkspace, tree_id: starsTree });
  assert.equal(reveal.mock.callCount(), 1);
  locate({ kind: "receipts", workspace: checkout, tree: branchTree, row: () => receipt });
  await settle(); // Let the directory and workflow pages publish before the DOM is released.
  assert.equal(session.selectedTree, branchTree);
  assert.ok(get("activity-panel").open);
  assert.equal(document.activeElement, receipt);
  assert.equal(requests("desktop_update").length, 1);
  assert.equal(requests("start_turn").length, 0);
});

for (const [language, settings, usage, notices] of [
  ["zh", "设置", "用量与配额", "通知与回执"], ["en", "Settings", "Usage & Quotas", "Notifications and receipts"],
]) test("toolbar and footer icons preserve localized names, current page and settings badge · " + language, async ctx => {
  const { get, requests } = await desktop(ctx, language);
  const watches = requests("desktop_update");
  assert.equal(watches.length, 1);
  assert.equal(watches[0].action, "watch");
  assert.equal(watches[0].language, language);
  assert.equal(get("open-update").hidden, true);
  watches[0].events.onmessage({ kind: "state", lease: "b".repeat(32), mode: "auto_download", checked_at: null, retry_at: null, unavailable: null });
  watches[0].events.onmessage({ kind: "available", ticket: "a".repeat(32), current: "2.9.0", latest: "2.10.0", summary: "" });
  assert.equal(get("open-update").hidden, false);
  assert.equal(get("open-update").getAttribute("aria-label"), get("open-update").title);
  assert.match(get("open-update").title, language === "zh" ? /新版/ : /Update/);
  for (const [id, label] of [["open-settings", settings], ["open-usage", usage], ["activity-trigger", notices]]) {
    const button = get(id);
    assert.ok(button.title.startsWith(label));
    assert.equal(button.getAttribute("aria-label"), button.title);
    assert.equal(button.querySelector("svg").getAttribute("aria-hidden"), "true");
    assert.equal(button.textContent, "");
  }
  get("settings-badge").textContent = "1";
  assert.equal(get("open-settings").textContent, "1");
  assert.equal(markup.get("open-settings").attrs["aria-describedby"], "settings-badge");
  get("open-usage").click();
  assert.equal(get("open-usage").getAttribute("aria-current"), "page");
  assert.equal(get("panel-heading").querySelector("h2").textContent, usage);
  get("open-agent").click();
  assert.ok(!get("open-usage").hasAttribute("aria-current"));
});

test("the desktop opens a row directly and restores each project's own tree or empty draft", async ctx => {
  const env = await desktop(ctx);
  const { get, handlers, requests } = env;
  handlers.list_workspaces = () => index(firstProject, secondProject);
  handlers.list_sessions = ({ workspace: path }) => path === workspace ? page(row) : page(otherRow);
  handlers.root_view = () => new Promise(() => {});
  get("project-refresh").click();
  await settle();
  for (const path of [workspace, otherWorkspace]) findProject(env, path).click();
  await settle();
  assert.deepEqual(requests("root_view"), []);
  for (const id of [tree_id, otherTree]) {
    findChat(env, id).click();
    await settle();
    assert.equal(findChat(env, id).getAttribute("aria-current"), "true");
  }
  async function switchTo(path) {
    const trigger = findProject(env, path).closest("li").querySelector(".context-trigger");
    menuItems(trigger).find(item => item.textContent === "切换到此项目").click();
    await settle();
  }
  // A project default belongs to the first opening of a blank draft. A
  // transient blank view consumes it, and another reset retires the check.
  const blank = new Set();
  env.composer.update = () => {
    if (!env.session.selectedTree) blank.add(env.session.generation);
  };
  await switchTo(workspace);
  assert.equal(blank.size, 0);
  get("new-thread").click();
  blank.clear();
  await switchTo(otherWorkspace);
  assert.equal(blank.size, 0);
  await switchTo(workspace);
  assert.deepEqual([...blank], [env.session.generation]);
  assert.equal(findChat(env, tree_id).getAttribute("aria-current"), "false");
  assert.equal(findProject(env, workspace).getAttribute("aria-current"), "true");
  assert.deepEqual(requests("root_view").map(({ workspace, tree_id }) => [workspace, tree_id]),
    [[workspace, tree_id], [otherWorkspace, otherTree], [workspace, tree_id], [otherWorkspace, otherTree]]);
});

test("Agent and Stars split history, and launches and history clicks both open the original Stars messages", async ctx => {
  const { get, handlers, requests, started } = await desktop(ctx);
  assert.equal(markup.get("open-agent").attrs["aria-controls"], "compose-stage");
  assert.equal(markup.get("open-workflows").attrs["aria-controls"], "workflow-home");
  assert.equal(markup.has("open-diagnostics"), false);
  assert.equal(markup.get("settings-diagnostics").tag, "button");
  assert.equal(get("status").dataset.state, "connected");
  assert.equal(get("connection").getAttribute("aria-label"), get("connection").title);
  const run = { ...row, tree_id: "4".repeat(32), tree_kind: "workflow", title: "Automation" };
  const launched = "5".repeat(32);
  const read = Promise.withResolvers();
  handlers.list_sessions = () => ({ sessions: [row, run], truncated: false });
  handlers.list_workflow_sessions = ({ view }) => ({
    workflow_sessions: view === "active" ? [{ ...workflowRow, ...firstProject, tree_id: run.tree_id, title: run.title, status: "running" }] : [],
    partial: false,
  });
  handlers.root_view = () => read.promise;
  get("workspace").value = workspace;
  get("workspace-form").onsubmit({ preventDefault() {} });
  await settle();
  assert.match(get("project-list").textContent, /First/);
  assert.doesNotMatch(get("project-list").textContent, /Automation/);
  get("expand").click();
  get("open-workflows").click();
  await settle();
  assert.equal(get("workflow-overview").hidden, false);
  assert.equal(get("compose-stage").inert, true);
  assert.deepEqual(requests("root_view"), []);
  const runs = get("runs-list").querySelectorAll(".run-link");
  assert.deepEqual(runs.map(b => b.value), [run.tree_id]);
  runs[0].click();
  for (const id of [run.tree_id, launched]) {
    if (id === launched) started(id);
    await settle();
    assert.equal(requests("root_view").at(-1).tree_id, id);
    assert.equal(get("open-workflows").getAttribute("aria-current"), "page");
    assert.equal(get("workflow-overview").hidden, true);
    assert.equal(get("workflow-live").hidden, false);
    assert.ok(get("thread").parentElement === get("workflow-feed"));
    get("expand").click();
    get("manage-workflows").click();
    assert.ok(get("workflows-directory").hidden && !get("workflow-live").hidden);
    get("manage-workflows").click();
    assert.ok(!get("workflows-directory").hidden && !get("workflow-live").hidden);
    assert.ok(get("thread").parentElement === get("workflow-feed"));
  }
  get("open-agent").click();
  read.resolve(null);
  await settle();
  assert.equal(get("open-agent").getAttribute("aria-current"), "page");
  assert.equal(get("compose-stage").inert, false);
  assert.equal(get("stars-navigation").hidden, true);
  assert.ok(get("thread").parentElement === document.querySelector("main"));
});

const workflowsPage = (...workflow_sessions) => ({ workflow_sessions, partial: false });
const starSummary = (project, key, status, extra = {}) => ({ ...workflowRow, ...project,
  tree_id: key.repeat(32), title: "Task " + key, workflow_name: "Chain " + key, status, ...extra });
const starRows = box => box.querySelectorAll(".run-link").filter(button => !button.closest("[hidden]"));

function commandsFor({ get, body }, query) {
  get("command-trigger").click();
  const overlay = body.querySelector("#command-palette");
  const search = overlay.querySelector("input");
  search.value = query;
  search.oninput({ stopPropagation() {} });
  return overlay.querySelectorAll("li");
}

function pendingRoot(id, ...items) {
  const pending = items.map(([kind, key, task_id = id]) => ({ task_id, kind, id: key }));
  return { tree_id: id, run_id, head_seq: "19", start_seq: "1", state: "running",
    selection: { driver: "native", provider: "alpha", model: "local", permission_rules: { sha256: saved_revision } },
    tree_state: [{ task_id: id, parent_task_id: "", state: pending.length ? "waiting" : "running" },
      ...pending.filter(item => item.task_id !== id).map(({ task_id }) => ({ task_id, parent_task_id: id, state: "waiting" }))],
    pending };
}

function pendingDetail(item) {
  const lineage = [{ task_id: item.tree_id, admission_seq: "1" }];
  if (item.task_id !== item.tree_id) lineage.push({ task_id: item.task_id, admission_seq: String(BigInt(item.id) - 3n) });
  return { ...item, run_id, lineage,
    ...(item.kind === "approval" ? { effects: 1, summary: "Allow?" }
      : item.id === "5" ? { questions: [{ key: "a", question: "First page" }, { key: "b", question: "Second page" }] }
      : { question: "Separate request" }) };
}

test("pending command unfolds, steps by request and wraps without submitting or replacing drafts", async ctx => {
  const env = await desktop(ctx, "zh", undefined, true);
  const { session, handlers, requests, get, events, interactions } = env;
  assert.deepEqual(commandsFor(env, "pending"), []);
  get("command-trigger").click();
  handlers.root_view = () => pendingRoot(tree_id, ["question", "5", otherTree], ["approval", "6", branchTree], ["question", "7", starsTree]);
  handlers.get_interaction = pendingDetail;
  session.openWorkspace(workspace, tree_id);
  await settle();
  const active = () => get("items").children.find(item => !item.hidden);
  const editor = () => active().querySelector("textarea");
  const panel = get("pending-view");
  const jump = () => commandsFor(env, "待处理")[0].click();
  for (const keyword of ["子任务", "任务历史", "历次执行", "历次调用", "subtask", "task history", "call history"]) {
    assert.ok(commandsFor(env, keyword).some(row => row.textContent.startsWith("打开任务树")), keyword);
    get("command-trigger").click();
  }
  for (const keyword of ["待审批", "待回答", "待决", "待决交互", "待答", "审批", "提问", "approval", "question"]) {
    assert.ok(commandsFor(env, keyword).some(row => row.textContent.startsWith("跳到下一个待处理项")), keyword);
    get("command-trigger").click();
  }
  get("draft").value = "composer";
  active().querySelector(".primary").click();
  editor().value = "  keep this answer  ";
  editor().oninput();
  get("collapse-pending").click();
  assert.ok(panel.hidden);
  const options = commandsFor(env, "");
  assert.ok(options[0].textContent.startsWith("打开项目"));
  assert.equal(options[1].textContent, "跳到下一个待处理项当前会话");
  options[1].click();
  assert.equal(document.activeElement, panel);
  assert.match(active().textContent, /Second page/);
  jump();
  assert.match(active().textContent, /Separate request/);
  commandsFor(env, "pending");
  const enter = Object.assign(new Event("keydown", { cancelable: true }), { key: "Enter" });
  events.keydown(enter);
  assert.ok(enter.defaultPrevented);
  assert.equal(document.activeElement, panel);
  assert.match(active().textContent, /Allow\?/);
  jump();
  assert.equal(editor().value, "  keep this answer  ");
  assert.equal(get("draft").value, "composer");
  get("draft").focus();
  const stale = commandsFor(env, "pending")[0];
  session.root.pending = session.root.pending.slice(0, 1);
  interactions.update();
  stale.click();
  assert.equal(document.activeElement, get("draft"));
  assert.match(active().textContent, /Second page/);
  jump();
  assert.equal(document.activeElement, panel);
  assert.equal(editor().value, "  keep this answer  ");
  session.root.pending = [];
  interactions.update();
  for (const keyword of ["待处理", "待决", "待答", "待审批", "待回答"]) assert.deepEqual(commandsFor(env, keyword), []);
  assert.equal(requests("root_view").length, 1);
  assert.equal(requests("get_interaction").length, 3);
  for (const method of ["answer_question", "answer_approval", "workflow_gate_answer", "cancel_run"]) assert.deepEqual(requests(method), []);
});

test("pending command cycles loaded projects, lost Agent turns and protected Stars summaries without retrying progress", async ctx => {
  const env = await desktop(ctx, "en", undefined, true);
  const { session, handlers, requests, get, body } = env;
  const stars = ["needs_decision", "lost_run", "unknown", "running", "between_turns"].map((status, i) =>
    starSummary(secondProject, String(5 + i), status));
  handlers.list_workspaces = () => index(firstProject, secondProject);
  handlers.list_sessions = params => params.workspace === workspace ? page({ ...row, state: "waiting" })
    : page({ ...otherRow, state: "unresolved" }, { ...row, tree_id: starsTree, state: "waiting", tree_kind: "workflow" });
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? workflowsPage(...stars) : workflowsPage();
  handlers.root_view = ({ tree_id: id }) => {
    if (id === otherTree) throw { code: "run_unresolved" };
    return id === tree_id ? pendingRoot(id, ["question", "7"]) : { ...pendingRoot(id), tree_kind: "workflow" };
  };
  handlers.workflow_view = () => { throw { code: "not_found" }; };
  handlers.get_interaction = pendingDetail;
  await session.loadProjects();
  await session.loadDirectory(workspace);
  await session.loadDirectory(otherWorkspace);
  get("open-workflows").click();
  await settle();
  const jump = async (id, path) => {
    const [option] = commandsFor(env, "待处理");
    assert.ok(option.textContent.startsWith("Jump to next pending item"));
    option.click();
    await settle();
    assert.deepEqual(requests("root_view").at(-1), { workspace: path, tree_id: id });
  };
  await jump(tree_id, workspace);
  assert.equal(document.activeElement, get("pending-view"));
  const next = commandsFor(env, "pending")[0];
  assert.match(next.textContent, /project · main · Research$/);
  next.click();
  await settle();
  assert.equal(session.selectedTree, otherTree);
  assert.equal(document.activeElement, body.querySelector(".session-banner").querySelector("p"));
  assert.equal(body.querySelector("dialog:modal"), undefined);
  for (const row of stars.slice(0, 3)) {
    await jump(row.tree_id, otherWorkspace);
    assert.equal(get("workflow-live").hidden, false);
    assert.equal(get("workflow-progress").hidden, false);
    assert.equal(document.activeElement, get("workflow-toggle"));
  }
  const checks = requests("workflow_view").length;
  get("workflow-toggle").click();
  commandsFor(env, "pending")[0].click();
  assert.equal(get("workflow-progress").hidden, false);
  assert.equal(requests("workflow_view").length, checks);
  await jump(tree_id, workspace);
  assert.equal(requests("root_view").length, 6);
  for (const method of ["resolve_root_run", "workflow_decide", "workflow_resolve_run", "answer_question"]) assert.deepEqual(requests(method), []);
});

test("pending command rechecks the row, modal, archive and connection, and cancels late focus on input", async ctx => {
  const env = await desktop(ctx, "zh", undefined, true);
  const { session, handlers, requests, events, get } = env;
  const read = Promise.withResolvers();
  handlers.root_view = () => read.promise;
  handlers.get_interaction = pendingDetail;
  handlers.list_sessions = () => page({ ...otherRow, state: "waiting" });
  await session.loadDirectory(otherWorkspace);
  const option = () => commandsFor(env, "pending")[0];
  const stale = option();
  await session.loadDirectory(otherWorkspace);
  stale.click();
  const reindexed = option();
  session.indexWorkspace(secondProject);
  reindexed.click();
  const deleting = option();
  session.blockForDelete(otherTree, true);
  deleting.click();
  session.blockForDelete(otherTree, false);
  const covered = option();
  const dialog = get("confirm", "dialog");
  dialog.showModal();
  covered.click();
  assert.deepEqual(commandsFor(env, "pending"), []);
  get("command-trigger").click();
  dialog.close();
  const archived = option();
  session.rememberHead({ tree_id: otherTree, head_seq: "10", archived_at: at });
  archived.click();
  assert.deepEqual(requests("root_view"), []);
  assert.equal(option(), undefined);
  get("command-trigger").click();
  handlers.list_sessions = () => page({ ...row, state: "waiting" });
  await session.loadDirectory(workspace);
  option().click();
  assert.equal(document.activeElement, get("output-scroll"));
  events.pointerdown();
  read.resolve(pendingRoot(tree_id, ["approval", "6"]));
  await settle();
  assert.equal(document.activeElement, get("output-scroll"));
  assert.equal(get("pending-view").hidden, false);
  const offline = option();
  requests("connection_state")[0].connection_changed.onmessage({ status: "disconnected", error: null });
  offline.click();
  assert.equal(option(), undefined);
  assert.equal(requests("root_view").length, 1);
  assert.deepEqual(requests("answer_approval"), []);
});

test("pending command ignores a superseded Settings continuation and an item retired before the tree catches up", async ctx => {
  const env = await desktop(ctx, "zh", undefined, true);
  const { session, handlers, requests, get, events, updateControlCenter } = env;
  handlers.list_sessions = () => page({ ...row, state: "waiting" });
  await session.loadDirectory(workspace);
  let resume;
  updateControlCenter.toWorkbench = run => { resume = run; };
  commandsFor(env, "pending")[0].click();
  events.input();
  resume();
  assert.deepEqual(requests("root_view"), []);
  updateControlCenter.toWorkbench = run => run();
  const detail = Promise.withResolvers();
  handlers.get_interaction = () => detail.promise;
  handlers.root_view = () => pendingRoot(tree_id, ["question", "7"]);
  session.openWorkspace(workspace, tree_id);
  await settle();
  get("draft").focus();
  const pending = commandsFor(env, "pending")[0];
  detail.reject({ code: "interaction_not_pending" });
  await settle();
  pending.click();
  assert.equal(document.activeElement, get("draft"));
  assert.deepEqual(commandsFor(env, "pending"), []);
  assert.equal(requests("get_interaction").length, 1);
  assert.equal(requests("root_view").length, 1);
});

function starsProgress(handlers, head_seq, decision) {
  const star = { node_id: "star", task_id: starsTree, run_id, admission_seq: "1", attempt_no: 1,
    status: decision ? "completed" : "running" };
  const state = { total_attempts: 1, remaining_attempts: 2 };
  handlers.workflow_view = params => !params.tree_id ? "page" : { tree_id: starsTree, head_seq, state_seq: head_seq, items: [
    { key: "graph", graph: { profiles: [], nodes: [{ node_id: "star", kind: "star" }],
      limits: { max_total_attempts: 3 }, terminal_ids: ["star"], edges: [] } },
    { key: "node/star", node: star },
    ...(decision ? [{ key: "pending", pending: { kind: "needs_decision", pending_id: primary,
      reason: "no_progress", run_id, actions: ["continue", "amend"] } }] : []),
    { key: "state", state: decision ? state : { ...state, run_id } },
  ] };
  handlers.workflow_subscribe = (_, { frames }) => {
    const subscription_id = "d".repeat(32);
    frames.onmessage({ subscription_id, tree_id: starsTree, kind: "boundary", after_state_seq: head_seq });
    return subscription_id;
  };
}

async function openStarsDecision(ctx, root) {
  const env = await desktop(ctx, "zh", undefined, true);
  const { handlers, get } = env;
  const summary = starSummary(secondProject, "5", "needs_decision", { head_seq: "20" });
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? workflowsPage(summary) : workflowsPage();
  handlers.list_sessions = () => page();
  handlers.root_view = () => root ?? { ...pendingRoot(starsTree), tree_kind: "workflow", head_seq: "20", state: "completed", tree_state: [] };
  starsProgress(handlers, "20", true);
  get("open-workflows").click();
  await settle();
  commandsFor(env, "pending")[0].click();
  await settle();
  assert.equal(get("workflow-follow").dataset.phase, "following");
  return env;
}

test("a completed workflow in loaded history releases its hidden next input without reopening the tree", async ctx => {
  const { handlers, requests, get, workflowControls: controls } = await openStarsDecision(ctx);
  controls.shortcuts.querySelectorAll("button").find(button => button.textContent === "调整参数").click();
  const node = controls.element.querySelectorAll("select").at(-1);
  node.value = "star";
  node.onchange();
  const input = controls.element.querySelector("textarea");
  input.value = "Wait for my review";
  input.oninput();
  assert.equal(controls.updateBlockers().length, 1);
  handlers.list_workflow_sessions = () => workflowsPage();
  get("open-workflows").click();
  await settle();
  assert.equal(controls.updateBlockers().length, 1);
  handlers.list_workflow_sessions = ({ view }) => view === "ended"
    ? workflowsPage({ ...workflowRow, head_seq: "21", status: "completed" }) : workflowsPage();
  get("tasks-refresh").click();
  await settle();
  assert.deepEqual(controls.updateBlockers(), []);
  assert.equal(requests("root_view").length, 1);
  assert.equal(requests("workflow_subscribe").length, 1);
  assert.deepEqual(requests("workflow_decide"), []);
});

for (const status of ["terminated", "running", "needs_decision"]) test("pending command drops a displayed decision on a newer " + status + " summary", async ctx => {
  const env = await openStarsDecision(ctx);
  const { handlers, requests, get } = env;
  get("workflow-toggle").click();
  get("runs-title").focus();
  const old = commandsFor(env, "pending")[0];
  handlers.list_workflow_sessions = ({ view }) => view === (status === "terminated" ? "ended" : "active")
    ? workflowsPage({ ...workflowRow, head_seq: "21", status }) : workflowsPage();
  get("tasks-refresh").click();
  await settle();
  old.click();
  assert.equal(get("workflow-progress").hidden, true);
  assert.equal(document.activeElement, get("runs-title"));
  assert.equal(commandsFor(env, "pending").length, status === "needs_decision" ? 1 : 0);
  get("command-trigger").click();
  handlers.list_workflow_sessions = () => workflowsPage();
  get("tasks-refresh").click();
  await settle();
  assert.equal(commandsFor(env, "pending").length, 0, "a page gap cannot revive the superseded graph");
  assert.equal(requests("root_view").length, 1);
  assert.equal(requests("workflow_subscribe").length, 1);
});

test("pending command drops a displayed decision when the root has started the next turn", async ctx => {
  const read = Promise.withResolvers();
  const env = await openStarsDecision(ctx, read.promise);
  const { get, session } = env;
  get("workflow-toggle").click();
  const old = commandsFor(env, "pending")[0];
  read.resolve({ ...pendingRoot(starsTree), tree_kind: "workflow", head_seq: "21", start_seq: "21", run_id: otherTree });
  await settle();
  assert.equal(session.caughtUp, true);
  old.click();
  assert.equal(get("workflow-progress").hidden, true);
  assert.equal(commandsFor(env, "pending").length, 0);
});

test("pending command returns from node history to a live decision even without a list row", async ctx => {
  const env = await openStarsDecision(ctx);
  const { handlers, requests, get } = env;
  get("workflow-execution").querySelector("button").click();
  handlers.list_workflow_sessions = () => workflowsPage();
  get("tasks-refresh").click();
  await settle();
  get("inspect-workflow").click();
  assert.equal(get("workflow-progress-body").hidden, true);
  assert.ok(get("workflow-progress").querySelector(".progress-history"));
  commandsFor(env, "pending")[0].click();
  assert.equal(get("workflow-progress-body").hidden, false);
  assert.equal(get("workflow-progress").querySelector(".progress-history"), undefined);
  assert.equal(document.activeElement, get("workflow-toggle"));
  assert.equal(requests("workflow_subscribe").length, 1);
  assert.equal(requests("task_history").length, 1);
  assert.deepEqual(requests("workflow_decide"), []);
});

for (const change of ["new decision", "ended summary", "revoked access", "missing row"]) test("pending command checks the first Stars card against " + change, async ctx => {
  const env = await desktop(ctx, "zh", undefined, true);
  const { handlers, requests, get, session } = env;
  const read = Promise.withResolvers();
  handlers.root_view = () => read.promise;
  handlers.get_interaction = pendingDetail;
  handlers.list_sessions = () => page();
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? workflowsPage(starSummary(secondProject, "5", "waiting")) : workflowsPage();
  const decision = change === "new decision";
  starsProgress(handlers, decision ? "20" : "18", decision);
  get("open-workflows").click();
  await settle();
  commandsFor(env, "pending")[0].click();
  await settle();
  assert.equal(get("workflow-follow").dataset.phase, "following");
  assert.equal(document.activeElement, get("workflow-toggle"));
  handlers.list_workflow_sessions = ({ view }) => change === "ended summary" && view === "ended"
    ? workflowsPage({ ...workflowRow, head_seq: "20" }) : workflowsPage();
  get("tasks-refresh").click();
  await settle();
  if (change === "revoked access") session.connection.negotiated.capabilities = ["core"];
  read.resolve({ ...pendingRoot(starsTree, ["question", "7"]), tree_kind: "workflow" });
  await settle();
  assert.equal(session.caughtUp, true);
  assert.equal(document.activeElement.id, change === "missing row" ? "pending-view" : "workflow-toggle");
  assert.equal(requests("root_view").length, 1);
  assert.equal(requests("workflow_subscribe").length, 1);
  assert.deepEqual(requests("answer_question"), []);
});

test("pending command does not focus a delayed Agent question after a newer completed session row", async ctx => {
  const env = await desktop(ctx, "zh", undefined, true);
  const { handlers, session, requests } = env;
  const read = Promise.withResolvers();
  handlers.root_view = () => read.promise;
  handlers.get_interaction = pendingDetail;
  handlers.list_sessions = () => page({ ...row, state: "waiting" });
  await session.loadDirectory(workspace);
  commandsFor(env, "pending")[0].click();
  handlers.list_sessions = () => page({ ...row, head_seq: "20", state: "completed" });
  await session.loadDirectory(workspace);
  read.resolve(pendingRoot(tree_id, ["question", "7"]));
  await settle();
  assert.equal(document.activeElement.id, "output-scroll");
  assert.equal(commandsFor(env, "pending").length, 0);
  assert.equal(requests("root_view").length, 1);
});

for (const finishElsewhere of [false, true]) test(finishElsewhere
  ? "a verified terminal summary releases hidden gate feedback without touching the current question"
  : "pending command checks Stars ownership and follows a live gate through decision and completion", async ctx => {
  const env = await desktop(ctx, "zh", undefined, true);
  const { session, handlers, requests, get } = env;
  const row = starSummary(secondProject, "5", "waiting");
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? workflowsPage(row) : workflowsPage();
  handlers.list_sessions = () => page();
  handlers.root_view = () => ({ ...pendingRoot(starsTree, ["approval", "6"]), tree_kind: "workflow" });
  handlers.get_interaction = pendingDetail;
  const star = { node_id: "star", task_id: starsTree, run_id, admission_seq: "1", attempt_no: 1, status: "running" };
  const gate = { ...star, node_id: "gate", attempt_no: 0, status: "waiting", interaction_id: "6", valid: false };
  const state = { total_attempts: 1, remaining_attempts: 2 };
  handlers.workflow_view = params => !params.tree_id ? "page" : { tree_id: starsTree, head_seq: "19", state_seq: "19", items: [
    { key: "graph", graph: { nodes: [{ node_id: "star", kind: "star" }, { node_id: "gate", kind: "human_gate" }],
      limits: { max_total_attempts: 3 }, terminal_ids: ["gate"], edges: [] } },
    { key: "node/gate", node: gate }, { key: "node/star", node: star },
    { key: "state", state: { ...state, run_id, in_flight: "gate" } },
  ] };
  let push;
  const stream = { subscription_id: "d".repeat(32), tree_id: starsTree };
  handlers.workflow_subscribe = (_, { frames }) => {
    push = frame => frames.onmessage({ ...stream, ...frame });
    push({ kind: "boundary", after_state_seq: "19" });
    return stream.subscription_id;
  };
  get("open-workflows").click();
  await settle();
  const option = () => commandsFor(env, "pending")[0];
  const expired = option();
  get("tasks-refresh").click();
  await settle();
  expired.click();
  const revoked = option();
  session.connection.negotiated.capabilities = ["core"];
  revoked.click();
  assert.equal(option(), undefined);
  get("command-trigger").click();
  assert.deepEqual(requests("root_view"), []);
  session.connection.negotiated.capabilities.push("workflows");
  option().click();
  await settle();
  assert.equal(document.activeElement, get("pending-view"));
  assert.match(get("pending-summary").textContent, /人工门/);
  const feedback = get("items").querySelector("textarea");
  feedback.value = "Keep this review";
  feedback.oninput();
  get("collapse-pending").click();
  option().click();
  assert.equal(feedback.value, "Keep this review");
  const gateRoot = handlers.root_view;
  handlers.root_view = params => params.tree_id === tree_id ? pendingRoot(tree_id, ["question", "7"]) : gateRoot();
  handlers.list_sessions = ({ workspace: path }) => path === workspace
    ? page({ ...otherRow, tree_id, state: "waiting", head_seq: "19" }) : page();
  await session.loadDirectory(workspace);
  const jump = async () => {
    env.events.keydown(Object.assign(new Event("keydown"), { ctrlKey: true, key: "k" }));
    const search = document.activeElement;
    search.value = "待处理";
    search.oninput({ stopPropagation() {} });
    env.events.keydown(Object.assign(new Event("keydown"), { key: "Enter" }));
    await settle();
  };
  feedback.focus();
  await jump();
  assert.equal(session.selectedTree, tree_id);
  assert.equal(get("items").querySelector("textarea").value, "");
  if (finishElsewhere) {
    const blocked = tree => env.interactions.updateBlockers().some(b => b.location.includes(tree));
    assert.ok(blocked(starsTree) && blocked(tree_id));
    handlers.list_workflow_sessions = () => workflowsPage();
    get("open-workflows").click();
    await settle();
    const homeSelection = session.selectedTree;
    assert.notEqual(homeSelection, starsTree);
    assert.ok(blocked(starsTree), "a page gap is not evidence of completion");
    handlers.list_workflow_sessions = ({ view }) => view === "active"
      ? workflowsPage({ ...row, status: "between_turns", head_seq: "20" }) : workflowsPage();
    get("tasks-refresh").click();
    await settle();
    assert.ok(blocked(starsTree), "the end of a turn is not a terminal workflow");
    handlers.list_workflow_sessions = ({ view }) => view === "ended"
      ? workflowsPage({ ...row, status: "completed", head_seq: "19" }) : workflowsPage();
    get("tasks-refresh").click();
    await settle();
    assert.ok(blocked(starsTree), "an older summary cannot retire a draft");
    handlers.list_workflow_sessions = ({ view }) => view === "ended"
      ? workflowsPage({ ...row, status: "terminated", head_seq: "21" }) : workflowsPage();
    get("tasks-refresh").click();
    await settle();
    assert.equal(blocked(starsTree), false);
    assert.ok(blocked(tree_id));
    assert.equal(session.selectedTree, homeSelection);
    assert.deepEqual(requests("root_view").map(p => p.tree_id), [starsTree, tree_id]);
    for (const method of ["workflow_gate_answer", "answer_approval", "answer_question", "workflow_decide"]) assert.deepEqual(requests(method), []);
    return;
  }
  await jump();
  assert.equal(session.selectedTree, starsTree);
  assert.equal(document.activeElement, get("pending-view"));
  const restored = get("items").querySelector("textarea");
  assert.notEqual(restored, feedback);
  assert.equal(restored.value, "Keep this review");
  handlers.list_sessions = () => page();
  await session.loadDirectory(workspace);
  get("workflow-toggle").click();
  const oldGate = option();
  push({ kind: "delta", prev_state_seq: "19", state_seq: "20", changes: [
    { key: "node/gate", node: { ...gate, status: "approved", valid: true } },
    { key: "node/star", node: { ...star, status: "completed" } },
    { key: "pending", pending: { kind: "needs_decision", reason: "no_progress", run_id, actions: ["continue"] } },
    { key: "state", state },
  ] });
  oldGate.click();
  assert.equal(get("workflow-progress").hidden, true);
  option().click();
  assert.equal(document.activeElement, get("workflow-toggle"));
  push({ kind: "delta", prev_state_seq: "20", state_seq: "21", changes: [
    { key: "pending", deleted: true }, { key: "state", state: { ...state, completed: true } },
  ] });
  await settle();
  assert.equal(option(), undefined);
  assert.deepEqual(requests("root_view").map(p => p.tree_id), [starsTree, tree_id, starsTree]);
  for (const method of ["workflow_gate_answer", "answer_approval", "answer_question", "workflow_decide"]) assert.deepEqual(requests(method), []);
});

for (const original of [true, false]) test("the palette opens a Stars-only row and creates the advertised Agent draft with "
  + (original ? "an existing Agent tree" : "no original project in temporary mode"), async ctx => {
  const env = await desktop(ctx);
  const { handlers, requests, get } = env;
  const remote = starSummary(directory("D:\\Build", "7"), "6", "running", { title: "Nightly build" });
  const { workspace: path, tree_id: id } = remote;
  if (!original) {
    delete remote.project_id;
    delete remote.project_root;
    delete remote.branch;
    const temp = handlers.connection_state();
    temp.negotiated.mode = "ephemeral";
    temp.negotiated.instance_id = "d".repeat(32);
    requests("connection_state")[0].connection_changed.onmessage(temp);
    await settle();
  }
  handlers.list_workspaces = () => original ? index(firstProject, remote) : index(remote);
  handlers.list_sessions = p => p.workspace === workspace ? page(row) : page({ ...row, tree_id: id, tree_kind: "workflow", title: remote.title });
  handlers.root_view = () => new Promise(() => {});
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? workflowsPage(remote) : workflowsPage();
  get("project-refresh").click();
  if (original) {
    get("workspace").value = workspace;
    get("workspace-form").onsubmit({ preventDefault() {} });
    await settle();
    findChat(env, tree_id).click();
  }
  get("open-workflows").click();
  await settle();
  assert.ok(!requests("list_sessions").some(p => p.workspace === path));
  const before = requests("root_view").length;
  const stale = commandsFor(env, remote.title)[0];
  assert.ok(stale.textContent.includes(path));
  get("tasks-refresh").click();
  await settle();
  stale.click();
  assert.equal(requests("root_view").length, before);
  const options = commandsFor(env, original ? remote.title : id);
  assert.equal(options.length, 1);
  assert.ok(options[0].textContent.includes(path));
  options[0].click();
  await settle();
  assert.deepEqual(requests("root_view").at(-1), { workspace: path, tree_id: id });
  assert.equal(get("workflow-live").hidden, false);
  const duplicate = commandsFor(env, original ? id : remote.title);
  assert.equal(duplicate.length, 1, "a loaded ordinary directory must not duplicate the Stars result");
  duplicate[0].click();
  const create = commandsFor(env, "新对话")[0];
  assert.equal(create.textContent, "新对话Build");
  create.click();
  await settle();
  assert.equal(get("open-agent").getAttribute("aria-current"), "page");
  assert.equal(get("thread").hidden, true);
  assert.equal(get("workspace").value, path);
  assert.equal(requests("root_view").length, before + 1, "new chat never reopens the return tree");
  if (original) {
    const trigger = findProject(env, workspace).closest("li").querySelector(".context-trigger");
    menuItems(trigger).find(item => item.textContent === "切换到此项目").click();
    await settle();
    assert.deepEqual(requests("root_view").at(-1), { workspace, tree_id });
  }
});

test("a loaded Stars palette route expires on access loss and a cleaned worktree has no new-chat action", async ctx => {
  const env = await desktop(ctx);
  const { handlers, requests, get } = env;
  const cleaned = starSummary({ ...branchProject, worktree_state: "cleaned" }, "5", "terminated");
  handlers.list_sessions = () => page();
  handlers.root_view = () => new Promise(() => {});
  handlers.list_workflow_sessions = ({ view }) => view === "ended" ? workflowsPage(cleaned) : workflowsPage();
  get("open-workflows").click();
  await settle();
  commandsFor(env, cleaned.title)[0].click();
  await settle();
  assert.equal(get("new-thread").disabled, true);
  assert.deepEqual(commandsFor(env, "新对话"), []);
  get("command-trigger").click();
  const stale = commandsFor(env, cleaned.tree_id)[0];
  const ack = handlers.connection_state();
  ack.negotiated.capabilities = ["core"];
  requests("connection_state")[0].connection_changed.onmessage(ack);
  await settle();
  const before = requests("root_view").length;
  stale.click();
  assert.equal(requests("root_view").length, before);
  assert.deepEqual(commandsFor(env, cleaned.title), []);
});

test("Stars requests models on its own pages, updates immediately and never adds a column to the home lists", async ctx => {
  const { get, handlers, requests, session } = await desktop(ctx);
  const task = starSummary(firstProject, "1", "running");
  const wait = Promise.withResolvers();
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? wait.promise : workflowsPage();
  get("expand").click();
  get("open-workflows").click();
  await settle();
  assert.ok(requests("list_workflow_sessions").every(p => !("include_model" in p)));
  const before = requests("list_workflow_sessions").length;
  handlers.list_workflow_sessions = ({ view }) => view === "active"
    ? workflowsPage({ ...task, model_ref: "test/vendor/main" }) : workflowsPage();
  session.showSessionModels = true;
  await settle();
  wait.resolve(workflowsPage(task));
  await settle();
  const queried = requests("list_workflow_sessions").slice(before);
  assert.deepEqual(queried, [{ view: "active", include_model: true }, { view: "ended", include_model: true }]);
  const button = () => starRows(get("runs-list"))[0];
  assert.equal(button().querySelector(".chat-model").textContent, "vendor/main");
  assert.match(button().getAttribute("aria-label"), /test\/vendor\/main/);
  assert.equal(starRows(get("tasks-list"))[0].querySelector(".chat-model"), undefined);
  session.showSessionModels = false;
  await settle();
  assert.equal(button().querySelector(".chat-model").textContent, "");
  assert.doesNotMatch(button().title, /vendor\/main/);
  assert.equal(requests("list_workflow_sessions").length, before + 2);
  assert.equal(requests("turn_usage").length, 0);
});

test("Agent and Stars menus expose the full row on tap, including same-key models and offline snapshots", async ctx => {
  const env = await desktop(ctx, "en");
  const { get, handlers, requests, session, body } = env;
  const title = "<literal> " + "A".repeat(54);
  const updated_at = "2026-05-01T03:04:37Z";
  const fullTime = new Intl.DateTimeFormat("en-US", { dateStyle: "short", timeStyle: "medium", hour12: false }).format(new Date(updated_at));
  const alpha = { title, updated_at, model_ref: "alpha/model" };
  const beta = { ...alpha, model_ref: "beta/model" };
  session.showSessionModels = true;
  handlers.list_workspaces = () => index(firstProject);
  handlers.list_sessions = () => page({ ...row, ...alpha }, { ...otherRow, ...beta });
  handlers.list_workflow_sessions = ({ view }) => view === "active"
    ? workflowsPage(starSummary(firstProject, "5", "needs_decision", alpha), starSummary(firstProject, "6", "running", beta))
    : workflowsPage();
  get("project-refresh").click();
  get("workspace").value = workspace;
  get("workspace-form").onsubmit({ preventDefault() {} });
  await settle();
  get("expand").click();
  const menu = () => body.querySelector(".context-menu");
  function inspect(button, ref, state, first, offline = false) {
    const more = button.closest("li").querySelector(".context-trigger");
    assert.equal(button.disabled, offline);
    assert.ok(!more.disabled);
    assert.equal(button.querySelector(".chat-model").textContent, offline ? "Last · model" : "model");
    const items = menuItems(more);
    const note = menu().querySelector(".context-description");
    assert.equal(note.textContent, button.title);
    assert.equal(note.childElementCount, 0);
    for (const text of [title, fullTime, state, ref]) assert.ok(note.textContent.includes(text), text);
    assert.equal(document.activeElement, items[0]);
    assert.equal(items[0].textContent, first);
    if (offline) {
      assert.equal(items.length, 1);
      button.click();
    }
    menu().onkeydown({ key: first === "Close" ? "Enter" : "Escape", preventDefault() {}, stopPropagation() {} });
    assert.equal(document.activeElement, more);
    assert.equal(menu().textContent, "");
  }
  inspect(findChat(env, tree_id), alpha.model_ref, "Completed", "RenameF2");
  inspect(findChat(env, otherTree), beta.model_ref, "Completed", "RenameF2");
  const stale = menuItems(findChat(env, tree_id).closest("li").querySelector(".context-trigger")).at(-1);
  get("open-workflows").click();
  await settle();
  assert.ok(!menu().open && !menu().textContent);
  stale.click();
  const star = id => starRows(get("runs-list")).find(button => button.value === id.repeat(32));
  inspect(star("5"), alpha.model_ref, "Decision needed", "View messages");
  inspect(star("6"), beta.model_ref, "Running", "View messages");
  requests("connection_state")[0].connection_changed.onmessage({ status: "disconnected", error: null });
  await settle();
  inspect(star("5"), alpha.model_ref, "Last · Decision needed", "Close", true);
  get("open-agent").click();
  await settle();
  inspect(findChat(env, otherTree), beta.model_ref, "Last · Completed", "Copy tree ID", true);
  session.showSessionModels = false;
  const more = findChat(env, otherTree).closest("li").querySelector(".context-trigger");
  more.click();
  assert.doesNotMatch(menu().textContent, /beta\/model/);
  for (const method of ["root_view", "turn_usage", "set_root_pinned", "set_root_archived", "rename_root", "workflow_start"]) {
    assert.deepEqual(requests(method), [], method);
  }
});

test("Stars reads every active page, keeps loaded history separate and filters by the original Agent project including branches", async ctx => {
  const { get, handlers, requests } = await desktop(ctx);
  const tail = Promise.withResolvers();
  const first = starSummary(firstProject, "1", "running");
  const next = starSummary(secondProject, "2", "between_turns");
  const decision = starSummary(branchProject, "3", "needs_decision");
  const waiting = starSummary(branchProject, "4", "waiting", { pinned_at: at });
  const lost = starSummary(secondProject, "5", "lost_run", { updated_at: "2026-01-01T00:00:00.000000001Z" });
  const unknown = starSummary(firstProject, "6", "unknown");
  const complete = starSummary(firstProject, "7", "completed");
  const terminated = starSummary(secondProject, "8", "terminated");
  const archived = starSummary(secondProject, "9", "completed", { archived_at: at });
  handlers.list_workspaces = () => index(firstProject, secondProject, branchProject);
  handlers.list_sessions = () => page();
  get("project-refresh").click();
  get("workspace").value = otherWorkspace;
  get("workspace-form").onsubmit({ preventDefault() {} });
  await settle();
  handlers.list_workflow_sessions = ({ view, after_id }) => view === "active" ? after_id
    ? tail.promise : { ...workflowsPage(first), next_after_id: first.tree_id, partial: true }
    : view === "ended" ? after_id ? workflowsPage(terminated) : { ...workflowsPage(complete), next_after_id: complete.tree_id }
    : workflowsPage(archived);
  get("expand").click();
  get("open-workflows").click();
  await settle();
  assert.deepEqual(requests("list_workflow_sessions").filter(p => p.view === "active"),
    [{ view: "active" }, { view: "active", after_id: first.tree_id }]);
  assert.match(get("tasks-notice").textContent, /读取中/);
  assert.match(get("tasks-notice").textContent, /部分记录/);
  assert.deepEqual(starRows(get("tasks-list")).map(button => button.value), [first.tree_id]);
  tail.resolve(workflowsPage(next, decision, waiting, lost, unknown));
  await settle();
  const tasks = get("tasks-list"), list = get("runs-list");
  const ids = box => starRows(box).map(button => button.value);
  assert.deepEqual(ids(tasks), [lost, decision, waiting, unknown, first, next].map(row => row.tree_id));
  assert.match(get("tasks-notice").textContent, /部分记录/);
  assert.match(get("runs-notice").textContent, /尚未列全/);
  assert.equal(get("workflow-pending").textContent, "4");
  assert.ok(starRows(tasks)[1].textContent.includes("Task 3Chain 3"));
  assert.ok(starRows(tasks)[1].textContent.includes(otherWorkspace));
  assert.ok(starRows(tasks)[1].textContent.includes("topic"));
  get("tasks-filter").click();
  assert.deepEqual(ids(tasks), [lost, decision, waiting, next].map(row => row.tree_id));
  assert.equal(ids(list)[0], waiting.tree_id);
  const headings = list.querySelectorAll(".run-group");
  assert.equal(headings.length, 2);
  headings[0].click();
  headings[1].click();
  assert.equal(headings[0].querySelector(".run-attention").textContent, "3");
  assert.deepEqual(ids(list), []);
  const search = get("runs-search");
  for (const term of [waiting.tree_id, "chain 4", "topic", "Task 4", otherWorkspace]) {
    search.value = term;
    search.oninput();
    assert.ok(ids(list).includes(waiting.tree_id));
  }
  search.value = "";
  search.oninput();
  assert.deepEqual(ids(list), []);
  list.querySelector(".more").click();
  await settle();
  assert.deepEqual(requests("list_workflow_sessions").at(-1), { view: "ended", after_id: complete.tree_id });
  assert.ok(!requests("list_workflow_sessions").some(p => p.view === "archived"));
  const groups = list.querySelectorAll(".run-group");
  groups[0].click();
  assert.match(starRows(list).find(button => button.value === terminated.tree_id).title, /已终止/);
  get("stars-archive").click();
  await settle();
  assert.deepEqual(requests("list_workflow_sessions").at(-1), { view: "archived" });
  const entry = starRows(list).find(button => button.value === archived.tree_id);
  const menu = menuItems(entry.closest("li").querySelector(".context-trigger"));
  assert.ok(menu.some(item => item.textContent === "恢复"));
  assert.ok(menu.some(item => item.textContent === "永久删除…"));
  assert.deepEqual(requests("root_view"), []);
  assert.deepEqual(requests("workflow_view"), []);
  assert.deepEqual(requests("subscribe_open"), []);
});

for (const origin of ["tree", "draft", "none"]) test("Stars returns to the original Agent " + origin + " across a launch, history and usage", async ctx => {
  const env = await desktop(ctx);
  const { get, started, handlers, requests } = env;
  const launched = starSummary(secondProject, "6", "running");
  const history = starSummary(branchProject, "7", "completed");
  handlers.root_view = () => new Promise(() => {});
  handlers.list_sessions = ({ workspace: path }) => path === workspace ? page(row) : page();
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? workflowsPage(launched) : workflowsPage(history);
  if (origin !== "none") {
    get("workspace").value = workspace;
    get("workspace-form").onsubmit({ preventDefault() {} });
    await settle();
    if (origin === "tree") findChat(env, tree_id).click();
  }
  get("expand").click();
  get("open-workflows").click();
  await settle();
  started(launched.tree_id, otherWorkspace);
  await settle();
  get("expand").click();
  starRows(get("runs-list")).find(button => button.value === history.tree_id).click();
  await settle();
  get("open-usage").click();
  get("open-workflows").click();
  get("open-usage").click();
  get("open-agent").click();
  await settle();
  const original = origin === "tree" ? [{ workspace, tree_id }] : [];
  assert.deepEqual(requests("root_view"), [...original, { workspace: otherWorkspace, tree_id: launched.tree_id },
    { workspace: branchPath, tree_id: history.tree_id }, ...original]);
  assert.equal(get("workspace").value, origin === "none" ? "" : workspace);
  assert.equal(get("thread").hidden, origin !== "tree");
  assert.equal(get("compose-stage").inert, false);
  assert.equal(get("open-agent").getAttribute("aria-current"), "page");
});

test("definition protection follows Core directory identity, scope and ID across aliases, launches and revisions", async ctx => {
  const env = await setup(ctx, ["core", "workflows"]);
  const { ui, handlers, session, get } = env;
  get("stars-navigation").hidden = true;
  const runs = ui.createWorkflowRuns(session, () => {}, sidebar(env).workflowActions, assert.fail);
  const local = { scope: "workspace", workflow_id: "Build", revision: "a".repeat(64) };
  const project = { ...local, scope: "project" }, global = { ...local, scope: "global" };
  const repo = directory("D:\\Repo", "a");
  const alias = "d:/Repo/.";
  session.workspace = alias;
  runs.recordStarted(repo.workspace, tree_id, local, session.connection.negotiated);
  const revised = { ...local, revision: "b".repeat(64) };
  assert.deepEqual(runs.unfinished(revised), [tree_id], "launch protected before any index read");
  const opened = starSummary(repo, "1", "running", { workflow_ref: local });
  const scoped = starSummary(repo, "2", "waiting", { workflow_ref: project });
  const shared = starSummary(repo, "3", "running", { workflow_ref: global });
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? workflowsPage(opened, scoped, shared) : workflowsPage();
  runs.reload();
  await settle();
  assert.equal(session.directoryKey(alias), repo.workspace_key);
  assert.deepEqual(runs.unfinished(revised), [tree_id]);
  assert.deepEqual(runs.unfinished(project), [scoped.tree_id]);
  assert.deepEqual(runs.unfinished({ ...project, workflow_id: "build" }), []);
  const link = "E:\\Link";
  handlers.list_sessions = () => page({ ...row, project_root: repo.workspace, project_id: repo.project_id, tree_kind: "workflow" });
  await session.loadDirectory(link);
  session.workspace = link;
  assert.deepEqual(runs.unfinished(revised), [tree_id]);
  assert.deepEqual(runs.unfinished(project), [scoped.tree_id]);
  for (const distinct of [directory("D:\\repo", "b"), directory("E:\\Repo", "c")]) {
    session.indexWorkspace(distinct);
    session.workspace = distinct.workspace;
    for (const ref of [project, local]) assert.deepEqual(runs.unfinished(ref), []);
    assert.deepEqual(runs.unfinished(global), [shared.tree_id]);
  }
  session.workspace = alias;
  runs.recordStarted("E:\\Repo", tree_id, local, session.connection.negotiated);
  assert.deepEqual(runs.unfinished(local), [tree_id], "a late receipt cannot change an indexed owner");
});

for (const aliasFirst of [true, false]) test("a worktree-only project groups under its empty main checkout and binds the "
  + (aliasFirst ? "earlier" : "later") + " verified branch alias", async ctx => {
  const env = await setup(ctx, ["core", "workflows"]);
  const { ui, session, get, handlers } = env;
  const alias = "E:\\Checkout";
  const ref = { scope: "project", workflow_id: "Build", revision: "a".repeat(64) };
  const task = starSummary(branchProject, "5", "running", { workflow_ref: ref });
  const other = starSummary(firstProject, "6", "running");
  const { project_root, project_id, worktree_id, worktree_state, branch } = branchProject;
  const sessionRow = { ...row, tree_id: task.tree_id, project_root, project_id, worktree_id, worktree_state, branch, tree_kind: "workflow" };
  handlers.list_workspaces = () => index(branchProject);
  handlers.list_sessions = p => p.workspace === otherWorkspace ? page() : page(sessionRow);
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? workflowsPage(task, other) : workflowsPage();
  session.workspace = otherWorkspace;
  await session.loadSessions();
  if (aliasFirst) await session.loadDirectory(alias);
  await session.loadProjects();
  const runs = ui.createWorkflowRuns(session, () => {}, sidebar(env).workflowActions, assert.fail);
  runs.enter(otherWorkspace);
  await settle();
  assert.deepEqual(get("project-list").querySelectorAll(".project-row").map(button => button.value), [otherWorkspace]);
  get("tasks-filter").click();
  assert.deepEqual(starRows(get("tasks-list")).map(button => button.value), [task.tree_id]);
  assert.deepEqual(runs.unfinished(ref), [], "the main checkout owns different project files");
  if (!aliasFirst) await session.loadDirectory(alias);
  assert.equal(session.directoryKey(alias), branchProject.workspace_key);
  assert.notEqual(session.directoryKey(alias), session.directoryKey(otherWorkspace));
  assert.notEqual(session.sessionsFor(alias), session.sessionsFor(otherWorkspace));
  session.workspace = alias;
  assert.deepEqual(runs.unfinished(ref), [task.tree_id]);
  session.indexWorkspace({ ...branchProject, workspace_key: "d".repeat(64), workspace: "E:\\Other",
    worktree_id: "f".repeat(32) });
  session.workspace = "E:\\Other";
  assert.deepEqual(runs.unfinished(ref), []);
  session.indexWorkspace({ ...branchProject, worktree_state: "cleaned", workspace_key: "e".repeat(64) });
  session.indexWorkspace(branchProject);
  assert.equal(session.canManage(alias), false);
  assert.equal(session.canManage(branchPath), false);
  assert.equal(session.canManage(otherWorkspace), true);
  assert.equal(session.canManage("E:\\Other"), true);
});

for (const kind of ["question", "approval"]) test("same-head Stars waiting survives the graph before root " + kind, async ctx => {
  const env = await setup(ctx, ["core", "workflows"]);
  const { ui, session, get, handlers } = env;
  const runs = ui.createWorkflowRuns(session, () => {}, sidebar(env).workflowActions, assert.fail);
  const read = Promise.withResolvers();
  let summary = starSummary(firstProject, "5", "running", { head_seq: "9" });
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? workflowsPage(summary) : workflowsPage();
  handlers.root_view = () => read.promise;
  runs.enter(workspace);
  await settle();
  const opening = session.openTree(summary.tree_id);
  const graph = { workspace, instance_id, tree_id: summary.tree_id, head_seq: "9", state: { run_id }, nodes: new Map() };
  runs.follow(graph);
  summary = { ...summary, status: "waiting" };
  runs.reload();
  await settle();
  assert.equal(runs.summary(summary.tree_id).status, "waiting");
  assert.equal(get("workflow-pending").textContent, "1");
  assert.equal(session.caughtUp, false);
  summary = { ...summary, status: "running" };
  runs.reload();
  await settle();
  assert.equal(runs.summary(summary.tree_id).status, "waiting", "a repeated same-head read cannot clear a verified interaction");
  read.resolve({ tree_id: summary.tree_id, tree_kind: "workflow", run_id, start_seq: "1", head_seq: "9",
    state: "running", pending: [{ kind }], tree_state: [], selection: { driver: "native" } });
  await opening;
  assert.equal(session.caughtUp, true);
  runs.waiting(session.selectedTree, session.root.head_seq);
  runs.reload();
  await settle();
  assert.equal(runs.summary(summary.tree_id).status, "waiting");
  runs.follow({ ...graph, head_seq: "10" });
  await settle();
  assert.equal(runs.summary(summary.tree_id).status, "running", "an older pending root does not bind a new graph head");
  runs.follow({ ...graph, head_seq: "11", state: { completed: true } });
  runs.follow(graph);
  await settle();
  assert.equal(runs.summary(summary.tree_id).status, "completed");
  assert.equal(get("workflow-pending").hidden, true);
});

test("Stars summaries reject outdated pages, preserve active definition locks and clear on either permission loss", async ctx => {
  const env = await setup(ctx, ["core", "workflows"]);
  const { get, ui, session, handlers, requests } = env;
  const ref = { scope: "global", workflow_id: "Build", revision: "a".repeat(64) };
  const ref2 = { ...ref, revision: "b".repeat(64) };
  const local = { ...ref, scope: "project" };
  const running = starSummary(secondProject, "5", "running", { workflow_ref: ref, head_seq: "9007199254740993" });
  const older = { ...running, title: "Obsolete", head_seq: "9007199254740992" };
  const held = Promise.withResolvers();
  const actions = sidebar(env);
  const runs = ui.createWorkflowRuns(session, () => {}, actions.workflowActions, assert.fail);
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? held.promise : workflowsPage();
  runs.enter(workspace);
  await settle();
  assert.equal(runs.loading, true);
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? workflowsPage(running) : workflowsPage();
  runs.reload();
  runs.reload();
  await settle();
  assert.equal(runs.loading, false);
  assert.deepEqual(runs.unfinished(ref2), [running.tree_id]);
  assert.equal(runs.workspace(running.tree_id), otherWorkspace);
  held.resolve(workflowsPage({ ...running, head_seq: "9007199254740994", status: "lost_run", title: "Stale query" }));
  await settle();
  assert.equal(requests("list_workflow_sessions").filter(p => p.view === "active").length, 2);
  assert.equal(runs.summary(running.tree_id).status, "running");
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? workflowsPage(older) : workflowsPage();
  runs.reload();
  await settle();
  assert.equal(runs.summary(running.tree_id).head_seq, running.head_seq);
  const list = get("tasks-list");
  assert.equal(list.querySelectorAll("h3").length, 1);
  assert.doesNotMatch(list.textContent, /待处理|Stale query|Obsolete/);
  runs.recordStarted(otherWorkspace, "7".repeat(32), local);
  assert.deepEqual(runs.unfinished(local), []);
  session.workspace = otherWorkspace;
  assert.deepEqual(runs.unfinished(local), ["7".repeat(32)]);
  handlers.list_workflow_sessions = () => workflowsPage();
  await settle();
  assert.deepEqual(runs.unfinished(ref), [running.tree_id], "missing rows do not prove completion");
  session.markWorkflowTree(running.tree_id);
  handlers.root_view = () => new Promise(() => {});
  void session.openTree(running.tree_id);
  handlers.list_workflow_sessions = ({ view }) => view === "active" ? workflowsPage(running) : workflowsPage();
  const graph = { workspace: otherWorkspace, instance_id, tree_id: running.tree_id, head_seq: "9007199254740995",
    state: {}, pending: { kind: "needs_decision" } };
  runs.follow(graph);
  await settle();
  assert.equal(runs.summary(running.tree_id).status, "needs_decision");
  // A live graph can be ahead of the last directory page. Reading the same
  // conversation is safe, but writes must still use a verified directory head.
  const currentRow = starRows(get("runs-list")).find(button => button.value === running.tree_id);
  const reading = menuItems(currentRow.closest("li").querySelector(".context-trigger"));
  assert.ok(reading.some(button => button.textContent === "查看消息"));
  assert.ok(reading.some(button => button.textContent === "复制标题"));
  assert.ok(!reading.some(button => /置顶|归档|删除/.test(button.textContent)));
  runs.follow({ ...graph, head_seq: "9007199254740996", pending: undefined, state: { terminated: true } });
  runs.follow(graph);
  await settle();
  assert.deepEqual(runs.unfinished(ref), []);
  assert.equal(runs.summary(running.tree_id).status, "terminated");
  assert.equal(starRows(list).length, 0);
  const late = Promise.withResolvers();
  handlers.list_workflow_sessions = () => late.promise;
  runs.reload();
  await settle();
  const before = requests("list_workflow_sessions").length;
  for (const single of ["workflows", "core"]) {
    session.connection.negotiated.capabilities = [single];
    runs.reset();
    runs.reload();
    await settle();
    assert.equal(runs.summary(running.tree_id), undefined);
    assert.deepEqual(runs.unfinished(local), []);
    assert.equal(requests("list_workflow_sessions").length, before);
    assert.match(get("runs-notice").textContent, /权限/);
  }
  late.resolve(workflowsPage(running));
  await settle();
  assert.equal(starRows(get("runs-list")).length, 0);
});

test("Stars row menus and archive use the visible terminal head, while the current Agent stays selected", async ctx => {
  const env = await setup(ctx, ["core", "workflows"]);
  const { get, ui, session, handlers, requests } = env;
  const ref = { scope: "workspace", workflow_id: "Review", revision: "f".repeat(64) };
  const prepared = [];
  const actions = sidebar(env);
  const runs = ui.createWorkflowRuns(session, () => {}, actions.workflowActions, (...args) => prepared.push(args));
  actions.onWorkflowRefresh(runs.reload);
  await session.openTree(tree_id);
  const selected = session.root;
  const cleaned = starSummary(branchProject, "4", "completed", { worktree_state: "cleaned", workflow_ref: ref });
  const ended = { ...workflowRow, workflow_ref: ref };
  handlers.list_workflow_sessions = ({ view }) => view === "ended" ? workflowsPage(cleaned, { ...ended }) : workflowsPage();
  runs.enter(workspace);
  await settle();
  const line = id => starRows(get("runs-list")).find(button => button.value === id).closest("li");
  const menu = id => menuItems(line(id).querySelector(".context-trigger"));
  assert.match(line(cleaned.tree_id).textContent, /已清理/);
  const readOnly = line(cleaned.tree_id).querySelector(".run-quick").querySelector("button");
  assert.ok(readOnly.disabled && readOnly.title.includes("已清理"));
  assert.ok(!line(starsTree).querySelector(".run-link").title.includes(starsTree));
  assert.ok(!menu(cleaned.tree_id).some(item => /归档|置顶|准备同类|删除/.test(item.textContent)));
  menu(starsTree).find(item => item.textContent === "准备同类任务").click();
  assert.deepEqual(prepared, [[ref, otherWorkspace, workflowRow.workflow_name]]);
  assert.equal(requests("workflow_start").length, 0);
  const stale = menu(starsTree).find(item => item.textContent === "归档");
  ended.head_seq = "19";
  runs.reload();
  stale.click();
  await settle();
  assert.deepEqual(requests("set_root_archived"), []);
  const delayed = Promise.withResolvers();
  handlers.list_workflow_sessions = ({ view }) => view === "ended" ? delayed.promise : workflowsPage();
  runs.reload();
  await settle();
  const old = line(starsTree);
  old.events.focusin();
  assert.ok(old.querySelector(".run-quick").querySelector("button").disabled);
  old.querySelector(".run-quick").querySelector("button").click();
  assert.deepEqual(requests("set_root_archived"), [], "another page cannot reactivate the previous query's row");
  delayed.resolve(workflowsPage(cleaned, { ...ended }));
  await settle();
  const quick = line(starsTree).querySelector(".run-quick").querySelector("button");
  quick.click();
  assert.ok(quick.disabled && quick.title.includes("回执"));
  await settle();
  assert.deepEqual(requests("set_root_archived"), [
    { workspace: otherWorkspace, tree_id: starsTree, base_head_seq: "19", archived: true },
  ]);
  assert.equal(runs.summary(starsTree), undefined);
  assert.equal(session.root, selected);
  assert.equal(session.workspace, workspace);
  assert.equal(requests("root_view").length, 1);
});

test("picker failure reopens shared navigation before showing the path form and error", async ctx => {
  const { get, handlers, requests } = await desktop(ctx);
  get("collapse").click();
  assert.ok(get("navigation").hidden);
  handlers.pick_workspace = () => { throw { code: "picker_failed" }; };
  const button = get("empty-picker");
  await button.onclick({ isTrusted: true, currentTarget: button });
  assert.equal(requests("pick_workspace").length, 1);
  assert.equal(get("open-agent").getAttribute("aria-current"), "page");
  assert.ok(!get("navigation").hidden && !get("project-links").hidden);
  assert.ok(get("workspace-form").matches(":popover-open") && !get("workspace-picker-error").hidden);
  assert.equal(document.activeElement, get("workspace"));
});

test("cancelling the header picker keeps the active panel and returns focus to the visible trigger", async ctx => {
  const { get, handlers, requests } = await desktop(ctx);
  const button = get("panel-project");
  for (const collapsed of [false, true]) {
    get("open-usage").click();
    assert.ok(!get("panel-heading").hidden && !button.disabled);
    if (collapsed) get("collapse").click();
    button.focus();
    handlers.pick_workspace = () => {
      if (collapsed) document.body.focus();
      return null;
    };
    button.onclick({ isTrusted: true, currentTarget: button });
    await settle();
    assert.equal(get("open-usage").getAttribute("aria-current"), "page");
    assert.equal(get("panel-heading").hidden, false);
    assert.ok(document.activeElement === button, "Cancelling should restore focus to the project button");
    assert.ok(!get("workspace-form").open && get("workspace-picker-error").hidden);
  }
  const other = get("expand");
  handlers.pick_workspace = () => { other.focus(); return null; };
  button.onclick({ isTrusted: true, currentTarget: button });
  await settle();
  assert.ok(document.activeElement === other);
  assert.equal(requests("pick_workspace").length, 3);
});

for (const [language, hint] of [["zh", "本机 Core 启动失败，请查看下方错误详情。"],
  ["en", "Couldn’t start the local Core. See the error details below."]]) {
  test(language + " startup failure shows the Core detail and disables project selection across panels", async ctx => {
    const error = { code: "startup_failed", detail: "Legacy platform JSONL is unsupported." };
    const { get } = await desktop(ctx, language, error);
    assert.equal(get("problem").textContent, [hint, error.code, error.detail].join("\n"));
    get("open-usage").click();
    assert.ok(get("panel-project").disabled && get("project").disabled);
    get("open-workflows").click();
    assert.equal(get("panel-project").disabled, true);
  });
}
