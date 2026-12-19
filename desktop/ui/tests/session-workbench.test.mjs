import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { build } from "vite";

// Bundle the same controllers together so the sidebar, stream and actions share one session.
const entry = fileURLToPath(new URL("../src/inspector.ts", import.meta.url));
const bundle = await build({ root: fileURLToPath(new URL("..", import.meta.url)),
  configFile: false, envDir: false, publicDir: false, logLevel: "silent",
  plugins: [{ name: "test-entry", transform(code, id) {
    if (id === entry.replaceAll("\\", "/")) return code + "\n" + [
      'export { ThreadSession } from "./session";',
      'export { createNavigation } from "./navigation";',
      'export { createSessionActions } from "./session-actions";',
      'export { createWorkspaceStatus } from "./workspace-status";',
      'export { createWorkspacePicker } from "./workspace-picker";',
      'export { createWorkflowProgress } from "./workflow-progress";',
      'export { createMCPSettings } from "./mcp-settings";',
      'export { createHttpModels } from "./provider-inspection";',
      'export { httpCredentialsReady } from "./discovery-cache";',
      'export { validMainConnection, supportsMethod } from "./protocol-helpers";',
      'export { capabilityGroups } from "./types";',
    ].join("\n");
  } }],
  build: { write: false, minify: false, lib: { entry, formats: ["es"] } } });
const chunk = [bundle].flat()[0].output.find(item => item.isEntry);
const source = "data:text/javascript;base64," + Buffer.from(chunk.code).toString("base64");
const html = await readFile(new URL("../index.html", import.meta.url), "utf8");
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
  getBoundingClientRect() { return { top: 0, bottom: 100 }; }
  getClientRects() { return this.hidden ? [] : [{}]; }
  setCustomValidity(message) { this.validationMessage = message; }
  focus() { document.activeElement = this; }
  addEventListener(name, listener) { this.events[name] = listener; }
  click() {
    if (this.disabled) return;
    const event = { target: this, detail: 1 };
    for (let node = this; node; node = node.parentElement) {
      node.onclick?.(event);
      node.events.click?.(event);
    }
  }
  showModal() { this.open = true; }
  showPopover() { this.onbeforetoggle?.({ newState: "open" }); this.open = true; }
  hidePopover() { this.open = false; }
  close() { this.open = false; this.onclose?.(); }
  contains(node) { return !!node && (node === this || this.contains(node.parentElement)); }
  matches(key) {
    if (key === "*") return true;
    if (key === ".session-quick button") return this.tag === "button" && this.parentElement.matches(".session-quick");
    if (key === "dialog:modal") return this.tag === "dialog" && this.open;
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
    Option: class extends Element { constructor(text, value) { super("option"); this.textContent = text; this.value = value; } },
    MutationObserver: class { observe() {} }, matchMedia: () => ({ matches: true }),
    document: { body, getElementById: get, createElement: tag => new Element(tag),
      createElementNS: (_, tag) => new Element(tag), createDocumentFragment: () => new Element("fragment"),
      querySelector: key => key === "main" ? main : key === "#compose-stage > .composer" ? get("compose-stage").querySelector(".composer")
        : key.startsWith("#") ? get(key.slice(1)) : body.querySelector(key),
      querySelectorAll: key => body.querySelectorAll(key) },
    window: { __STARSCODE_SYSTEM_LANGUAGE__: language, setTimeout(fn) { timers.add(fn); return fn; },
      setInterval(fn) { timers.add(fn); return fn; }, clearInterval(fn) { timers.delete(fn); },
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
  const ui = await import(source + "#" + ++instance);
  const session = new ui.ThreadSession(event => env.handlers.render?.(event), () => {});
  await session.connect();
  await settle(); // Let the initial project index finish before choosing a workspace.
  session.workspace = workspace;
  return { ui, session, ...env };
}

function sidebarMarkup({ get, body }) {
  const scroll = new Element("div", "nav-scroll");
  body.append(scroll);
  scroll.append(get("project-children"), get("projects"));
  get("project-children").append(get("sessions"));
  for (const [section, list, more] of [["sessions", "roots", "session-more"], ["projects", "project-list", "project-more"]]) {
    get(more, "button").className = "more";
    get(section).append(new Element("p"), get(list, "ul"), get(more));
  }
  get("compose-stage").append(new Element("form", "composer"));
}

function sidebar(env) {
  const { ui, session, handlers } = env;
  sidebarMarkup(env);
  const nav = ui.createNavigation(session, () => {}, () => {}, id => session.openTree(id));
  const actions = ui.createSessionActions(session);
  handlers.render = () => { nav.render(); actions(); };
  handlers.render();
  return actions;
}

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
  const roots = get("roots");
  const css = await readFile(new URL("../src/session-actions.css", import.meta.url), "utf8");
  assert.match(css, /#roots li:is\([^)]*:hover[^)]*\) \.session-quick\s*\{[^}]*opacity:\s*1/);
  assert.deepEqual(roots.querySelectorAll(".session-row").map(b => b.value), ids());
  for (const item of roots.children) {
    const buttons = item.querySelectorAll("button");
    assert.deepEqual(buttons.map(b => b.dataset.action), [undefined, "pin", "archive"]);
    assert.ok(!item.querySelector(".session-quick").hidden && buttons.every(b => !b.hidden));
    for (const node of [item, ...item.querySelectorAll("*")]) assert.doesNotMatch(node.title ?? node.attributes.title ?? "", /[\r\n]/);
  }
  assert.equal(roots.querySelector(".session-quick").querySelector("button").title, "取消置顶");
  get("session-more").click();
  await settle();
  assert.deepEqual(requests("list_sessions").map(p => p.after_id), [undefined, tree_id, pinned.tree_id, undefined, tree_id, pinned.tree_id, tree_id]);
  assert.equal(session.sessions.next, pinned.tree_id);
  assert.deepEqual(ids(), [pinned.tree_id, newest.tree_id, tree_id, later.tree_id]);
  roots.querySelector(".session-quick").querySelector("button").click();
  await settle();
  assert.deepEqual(requests("set_root_pinned"), [{ ...target, tree_id: pinned.tree_id, pinned: false }]);
});

test("sidebar archive is immediate and Undo restores the newly archived head", async ctx => {
  const env = await setup(ctx);
  const { session, handlers, get, body, requests } = env;
  await session.loadSessions();
  sidebar(env);
  handlers.list_sessions = () => ({ sessions: [], truncated: false });
  handlers.root_view = () => ({ tree_id, head_seq: "10", archived_at: at });
  const archive = get("roots").querySelector(".session-quick").querySelectorAll("button")[1];
  assert.equal(archive.title, "归档");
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
  const remove = page.querySelector(".danger-outline");
  remove.click();
  const dialog = body.querySelector("dialog:modal");
  assert.match(dialog.textContent, /永久删除此会话/);
  assert.ok(dialog.textContent.includes(other) && dialog.textContent.includes(second.tree_id));
  dialog.querySelector("button").click();
  await settle();
  assert.deepEqual(requests("delete_root"), []);
  remove.click();
  dialog.querySelector(".danger").click();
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
    const resolve = get("compose-stage").querySelectorAll("button").find(b => b.textContent.includes("人工裁决"));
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
    get("roots").querySelector(".session-quick").querySelectorAll("button")[1].click();
    await settle();
    assert.equal(body.querySelector("dialog:modal"), undefined);
    assert.deepEqual(requests("resolve_root_run"), [{ ...target, state, confirmed: true }]);
    session.markWorkflowTree(tree_id);
    assert.ok(resolve.hidden);
  });
}

const quotaAccess = ["core", "profiles", "inspection"];
const saved_revision = "d".repeat(64);
function quotaResponses(handlers) {
  const allowed = new Set(["alpha", "beta"]);
  handlers.config_get = ({ provider_id }) => ({ state: "editable", saved_revision,
    provider: { id: provider_id, driver: "codex", auth_mode: "local", enabled: true, usage_access: allowed.has(provider_id) } });
  handlers.official_quota_read = ({ provider_id }) => ({
    provider_id, saved_revision, product: "codex", state: "ok", checked_at: new Date(Date.now()).toISOString(),
    groups: [{ group_name: "Codex", buckets: [{ bucket_id: "main", label: "Chat", window: "primary",
      remaining_percent: provider_id === "alpha" ? 70 : 25, resets_at: new Date(Date.now() + 60000).toISOString() }] }],
  });
  return allowed;
}

test("docked overview shows current project, tools, tasks, workflow, quota and context, with per-repository diffs", async ctx => {
  const { ui, session, get, handlers, requests } = await setup(ctx,
    [...quotaAccess, "workflows"]);
  const stats = { head_state: "branch", branch: "main", short_sha: "abc1234", additions: 5, deletions: 2,
    untracked_count: 1, incomplete: false, incomplete_reasons: [] };
  handlers.workspace_git_summary = () => ({ ...stats, subrepos: [{ ...stats, branch: "feature", path: "child" }] });
  handlers.workspace_diff = () => ({ staged: [], unstaged: [], untracked: [], truncated: false });
  handlers.list_external_editors = () => [{ id: "vscode", label: "VS Code" }];
  quotaResponses(handlers);
  const view = handlers.root_view;
  handlers.root_view = () => ({ ...view(), selection: { driver: "codex", provider: "alpha" } });
  await session.openTree(tree_id);
  session.root.tree_state = ["running", "queued", "failed"].map((state, i) => ({ task_id: String(i), parent_task_id: tree_id, state }));
  session.root.snapshots = new Map([[tree_id, { context_usage: { run_id, binding_seq: "1", used_tokens: "100", window_tokens: "400", at } }]]);
  session.markWorkflowTree(tree_id);

  const drawer = get("drawer"), overview = get("status-card"), back = get("drawer-back");
  assert.match(html, /id="drawer-back"[^>]*>← 概览<\/button>/);
  const card = html.slice(html.indexOf('id="status-card"'), html.indexOf('id="diff-panel"'));
  for (const id of ["status-project", "status-path", "open-folder", "status-editor", "git-summary", "status-tasks",
    "inspect-workflow", "status-quota", "status-context"]) {
    assert.ok(card.includes('id="' + id + '"'), id);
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
  assert.match(get("status-tasks").textContent, /子任务 3 · 运行中 1 · 等待 1.*失败 1/);
  assert.equal(get("inspect-workflow").hidden, false);
  assert.equal(get("inspect-workflow").textContent, "群星进度 ›");
  assert.equal(get("workflow-progress").hidden, false);
  assert.deepEqual(requests("workflow_view"), [{}, { workspace, tree_id }]);
  assert.match(get("status-quota").textContent, /70% 剩余/);
  assert.equal(get("status-context").querySelector(".context-meter").attributes["aria-valuenow"], "25");

  const [root, child] = get("git-summary").querySelectorAll(".git-row");
  assert.match(root.textContent, /main\+5−2/);
  assert.match(child.textContent, /child · feature/);
  child.click();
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

test("quota reads once per authorized provider, timers only age the display and manual refresh rechecks access", async ctx => {
  const { ui, session, get, handlers, requests, timers } = await setup(ctx, quotaAccess);
  const allowed = quotaResponses(handlers);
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
  assert.deepEqual(reads(), []);
  handlers.subscribe_open = subscribe;
  catchUp();
  await settle();
  assert.match(quota.textContent, /70% 剩余/);
  assert.deepEqual(reads(), [["alpha", false]]);
  await sync("alpha");
  status.update(true);
  assert.match(quota.textContent, /70% 剩余/);
  const now = Date.now();
  ctx.mock.method(Date, "now", () => now + 61000);
  for (const tick of [...timers]) tick();
  await settle();
  assert.doesNotMatch(quota.textContent, /70%/);
  assert.equal(get("workspace-status").querySelector(".status-remaining").textContent, "");
  assert.deepEqual(reads(), [["alpha", false]]);

  await sync("beta");
  assert.match(quota.textContent, /25% 剩余/);
  await sync("alpha");
  assert.doesNotMatch(quota.textContent, /25%/);
  assert.deepEqual(reads(), [["alpha", false], ["beta", false]]);
  refresh.click();
  await settle();
  assert.match(quota.textContent, /70% 剩余/);
  allowed.delete("alpha");
  await sync("alpha");
  assert.match(quota.textContent, /允许用量访问/);
  assert.doesNotMatch(quota.textContent, /70%/);
  refresh.click();
  await settle();
  assert.deepEqual(reads(), [["alpha", false], ["beta", false], ["alpha", true]]);
});


test("English Archive action keeps conversations indefinitely and permanent deletion separate", async ctx => {
  const env = await setup(ctx, ["core"], "en");
  await env.session.loadSessions();
  const { archived } = sidebar(env);
  const actions = env.get("roots").querySelector(".session-quick").querySelectorAll("button");
  assert.deepEqual(actions.map(b => b.dataset.action), ["pin", "archive"]);
  assert.equal(actions[1].title, "Archive");
  assert.match(actions[1].attributes["aria-label"], /Archive.*First/);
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
  assert.equal(get("project-toggle").title, workspace);
  const children = get("project-children");
  assert.match(children.querySelector(".workspace-branches").textContent, /Worktree · feature/);
  assert.match(children.querySelector(".branch-siblings").textContent, /主目录 · main/);
  const tools = children.querySelector(".branch-tools");
  assert.ok(!tools.hidden && session.canManage());
  tools.querySelectorAll("button")[1].click();
  const dialog = body.querySelector(".worktree-dialog");
  assert.ok(dialog.open && dialog.textContent.includes(dir));
  assert.deepEqual(requests("root_worktree_clean"), []);
  dialog.querySelector(".danger").click();
  await settle();
  assert.deepEqual(requests("root_worktree_clean"), [{ worktree_id }]);
  assert.ok(!dialog.open && tools.hidden && session.worktreeCleaned);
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
  assert.deepEqual(rows.map(b => b.value), [workspace]);
  assert.equal(rows[0].querySelector(".tree-count").textContent, "5");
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
  assert.equal(panel.close(), false);
  button("Save changes").click();
  assert.equal(document.activeElement, args);
  assert.equal(requests("config_apply").length, 0);
  args.value = '["--mode", "read"]';
  button("Save changes").click();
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
  editor.querySelector(".mcp-toggle").querySelector("input").checked = false;
  editor.onchange();
  assert.equal(button("Disable MCP").disabled, true);
  button("Save changes").click();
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
  assert.ok(button("Enable MCP"));
  assert.equal(button("Probe tools").disabled, true);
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
  button("Save changes").click();
  await settle();
  assert.deepEqual(requests("config_apply"), [{ expected_revision: savedRevision, ops: [{
    op: "put_mcp_server", server_id: "reader", fields: { type: "stdio", command: "new", enabled: true,
      allow_tools: [], deny_tools: [], args: [], env: {} },
  }] }]);
  assert.equal(input("npx").value, "new");
  assert.ok(!root.querySelector(".mcp-binding"));
  assert.equal(root.querySelector("textarea").closest("label").hidden, false);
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

test("the desktop ships all six controllers in one Vite entry chunk alongside one stylesheet", async () => {
  const root = fileURLToPath(new URL("..", import.meta.url));
  const result = await build({ root, configFile: false, envDir: false, publicDir: false, logLevel: "silent",
    base: "./", build: { write: false } });
  const output = [result].flat()[0].output;
  const chunks = output.filter(file => file.type === "chunk");
  assert.equal(chunks.length, 1);
  assert.ok(chunks[0].isEntry);
  assert.match(chunks[0].fileName, /\.js$/);
  assert.equal(output.filter(file => file.fileName.endsWith(".css")).length, 1);
  const modules = Object.entries(chunks[0].modules).filter(([, info]) => info.renderedLength > 0)
    .map(([id]) => id.replaceAll("\\", "/"));
  for (const name of ["composer", "control-center", "workbench", "inspector", "workflow-start", "interactions"]) {
    assert.ok(modules.some(id => id.endsWith("/src/" + name + ".ts")), name);
  }
});

test("sidebar add-project button opens the native folder picker directly and falls back to manual input on error", async ctx => {
  assert.doesNotMatch(html, /id="project"[^>]*popovertarget=/);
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
  "command-palette": "createCommandPalette", output: "RootOutput", "media-view": "MediaViewer",
  "session-actions": "createSessionActions", "task-cancel": "createTaskCancel", "task-history": "createTaskHistory",
  "workflow-controls": "createWorkflowControls", "workflow-progress": "createWorkflowProgress",
  "workspace-status": "createWorkspaceStatus", composer: "createComposer", "control-center": "createControlCenter",
  inspector: "createInspector", "workflow-start": "createWorkflowStart", interactions: "createInteractions",
  "profile-usage": "createProfileUsage", "usage-center": "createUsageCenter", profiles: "createProfiles",
  "workflow-home": "createWorkflowHome", workflows: "createWorkflows",
};
const desktopEntry = fileURLToPath(new URL("../src/main.ts", import.meta.url));
const desktopBundle = await build({ root: fileURLToPath(new URL("..", import.meta.url)),
  configFile: false, envDir: false, publicDir: false, logLevel: "silent",
  plugins: [{ name: "unrelated-views", load(id) {
    const view = otherViews[id.match(/\/([^/]+)\.ts$/)?.[1]];
    if (view === "createProfiles") return "export const createProfiles = window.inactiveView, layers = {};";
    if (view === "createWorkflowStart") return "export const createWorkflowStart = window.workflowStart;";
    if (view) return `export const ${view} = window.inactiveView;`;
  } }],
  build: { write: false, minify: false, lib: { entry: desktopEntry, formats: ["es"] },
    rolldownOptions: { output: { codeSplitting: false } } } });
const desktopCode = [desktopBundle].flat()[0].output.find(item => item.isEntry).code;

async function desktop(ctx, language = "zh", error) {
  const env = environment(ctx, ["core", "workflows"], language);
  const { get, handlers } = env;
  document.documentElement = new Element("html");
  document.addEventListener = window.addEventListener = () => {};
  window.inactiveView = function () {
    return Object.assign(() => {}, { update() {}, render() {}, reset() {}, leaveView() {}, select() {}, hide() {},
      open() {}, rememberPosition() {}, direct: { use() {} }, targets: { globalTarget: () => false } });
  };
  window.workflowStart = (_, started) => {
    env.started = started;
    return window.inactiveView();
  };
  sidebarMarkup(env);
  get("workflow-history").append(get("runs-list"), get("runs-notice"));
  get("workflow-home").append(get("workflow-desk"), get("catalog"));
  get("workflow-desk").append(get("workflow-live"));
  get("workflow-live").append(get("workflow-feed"));
  get("output-scroll").append(get("transcript"));
  get("activity-panel").append(new Element("div", "all-clear"), get("problem"));
  get("panel-heading").append(new Element("h2"), get("panel-project", "button"));
  get("open-usage").append(new Element("span"));
  get("open-workflows").append(new Element("span"));
  get("open-agent").append(new Element("span"));
  get("open-agent").setAttribute("aria-current", "page");
  get("navigation").append(get("open-agent"), get("open-workflows"), get("project-links"));
  get("project-links").append(get("project", "button"), get("workspace-form", "form"));
  get("workspace-form").append(get("workspace", "input"), get("workspace-picker-error", "p"));
  get("workspace-picker-error").hidden = get("expand", "button").hidden = true;
  if (error) handlers.connection_state = () => ({ status: "disconnected", error });
  await import("data:text/javascript;base64," + Buffer.from(desktopCode).toString("base64") + "#" + ++instance);
  await settle();
  return env;
}

test("Agent and Stars split history, and launches and history clicks both stay in the Stars console", async ctx => {
  const { get, handlers, requests, started } = await desktop(ctx);
  assert.deepEqual([...html.matchAll(/class="quiet panel-link" id="([^"]+)"/g)].map(m => m[1]), ["open-agent", "open-workflows"]);
  const run = { ...row, tree_id: "4".repeat(32), tree_kind: "workflow", title: "Automation" };
  const launched = "5".repeat(32);
  const read = Promise.withResolvers();
  handlers.list_sessions = () => ({ sessions: [row, run], truncated: false });
  handlers.list_workflow_runs = () => ({ runs: [], partial: false });
  handlers.root_view = () => read.promise;
  get("workspace").value = workspace;
  get("workspace-form").onsubmit({ preventDefault() {} });
  await settle();
  assert.match(get("roots").textContent, /First/);
  assert.doesNotMatch(get("roots").textContent, /Automation/);
  get("open-workflows").click();
  await settle();
  const runs = get("runs-list").querySelectorAll("button");
  assert.deepEqual(runs.map(b => b.value), [run.tree_id]);
  runs[0].click();
  for (const id of [run.tree_id, launched]) {
    if (id === launched) started(id);
    await settle();
    assert.equal(requests("root_view").at(-1).tree_id, id);
    assert.equal(get("open-workflows").getAttribute("aria-current"), "page");
    assert.equal(get("show-runs").getAttribute("aria-selected"), "true");
    assert.equal(get("workflow-live").hidden, false);
    assert.ok(get("thread").parentElement === get("workflow-feed"));
  }
  get("open-agent").click();
  read.resolve(null);
  await settle();
  assert.equal(get("open-agent").getAttribute("aria-current"), "page");
  assert.equal(get("workflow-history").hidden, true);
  assert.ok(get("thread").parentElement === document.querySelector("main"));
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
