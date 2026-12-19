import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { build } from "vite";

async function source(name) {
  const entry = fileURLToPath(new URL(`../src/${name}.ts`, import.meta.url));
  const bundle = await build({ root: fileURLToPath(new URL("..", import.meta.url)),
    configFile: false, publicDir: false, envDir: false, logLevel: "silent",
    build: { write: false, minify: false, lib: { entry, formats: ["es"] } } });
  const code = [bundle].flat()[0].output.find(item => item.isEntry).code;
  return import("data:text/javascript;base64," + Buffer.from(code).toString("base64"));
}

globalThis.window = { __STARSCODE_SYSTEM_LANGUAGE__: "zh" };
const { workflow_preflight } = await source("bridge");
const { workflowReport } = await source("workflow-diagnostics");
const { connectTaskSummary } = await source("workflow-summary");
const { createWorkflows } = await source("workflows");
const { allows } = (await source("session")).ThreadSession.prototype;
const { createWorkflowStart } = await source("workflow-start");
const revision = "a".repeat(64);
const ref = { workflow_id: " 群星 / 🚀 ", scope: "workspace", revision };
const ack = { major: 2, minor: 0, mode: "persistent", instance_id: "b".repeat(32), capabilities: ["core", "workflows"] };
const workspace = "project";
const folder = { path: "C:\\Local\\StarsCode\\Workspaces\\" + "a".repeat(64), exists: false };
const star = "需求规划";
const planet = "验证 e\u0301";
const blocked = [
  { node_id: planet, driver: "native", state: "blocked", reason: "parent_delegation_blocked" },
  { node_id: star, driver: "native", state: "blocked", reason: "star_task_missing" },
];
const narrowed = [
  { ...blocked[0], state: "conditional", reason: "parent_permission_narrowed" },
  { ...blocked[1], state: "allowed", reason: "supported" },
];
const report = (nodes = blocked) => ({ workflow_ref: ref, basis: "prospective", nodes });
const tick = () => new Promise(resolve => setImmediate(resolve));
function graph() {
  return { schema_version: 1, workflow_id: ref.workflow_id, display_name: "检查", state: "active",
    nodes: [star, planet].map((node_id, i) => ({ node_id, kind: i ? "planet" : "star",
      profile_ref: { scope: "global", profile_id: i ? "测试验证" : "规划", revision } })),
    edges: [{ edge_id: "delegate", kind: "delegate", from: star, to: planet }], terminal_ids: [planet],
    limits: { default_node_retries: 0, max_reworks_per_edge: 1, max_total_attempts: 2 } };
}

test("the WebView accepts only workflow reasons in the right state for the exact graph", async () => {
  let answer;
  window.__TAURI_INTERNALS__ = { async invoke(method, data) {
    assert.equal(method, "workflow_preflight");
    const params = typeof data.params === "string" ? JSON.parse(data.params) : data.params;
    assert.deepEqual(params.workflow_ref, ref);
    return answer;
  } };
  const run = () => workflow_preflight({ ack, params: { workspace, workflow_ref: ref }, expected_node_ids: [star, planet] });
  for (answer of [report(), report(narrowed), ...["tree_depth_limit", "tree_node_limit", "task_disabled", "host_tasks_unsupported"]
    .map(reason => report([blocked[0], { ...blocked[1], reason }]))]) assert.deepEqual(await run(), answer);
  for (answer of [
    ...["scope", "revision", "workflow_id"].map(k => ({ ...report(), workflow_ref: { ...ref, [k]: "different" } })),
    report([blocked[0]]), report([blocked[1], blocked[1]]), report([{ ...blocked[0], node_id: planet.normalize() }, blocked[1]]),
    ...[{ reason: "unknown_reason" }, { reason: "constructor" }, { state: "conditional" }, { reason: "parent_permission_narrowed" },
      { reason: "human_approval_required", state: "conditional" }, { detail: "private" }]
      .map(extra => report([{ ...blocked[0], ...extra }, blocked[1]])),
  ]) await assert.rejects(run, { code: "protocol_error" });
});

// Minimal DOM for the real catalog, launch form and report callbacks.
class Element extends EventTarget {
  constructor(tag) { super(); this.tagName = tag; }
  children = [];
  dataset = {};
  style = {};
  selectedIndex = -1;
  classList = { contains: () => false, add() {}, remove() {}, toggle() {} };
  get isConnected() { return true; }
  get options() { return this.children; }
  get length() { return this.children.length; }
  set length(value) { this.children.length = value; }
  add(node) { this.append(node); }
  get textContent() { return this.children.map(n => typeof n === "string" ? n : n.textContent).join(""); }
  set textContent(text) { this.replaceChildren(...(text ? [text] : [])); }
  append(...items) {
    for (const item of items) if (item instanceof Element) item.parentElement = this;
    this.children.push(...items);
  }
  prepend(...items) { this.replaceChildren(...items, ...this.children); }
  replaceChildren(...items) { this.children = []; this.append(...items); }
  before(...items) { this.parentElement.append(...items); }
  after(...items) { this.parentElement.append(...items); }
  contains(node) { return this === node || !!node?.parentElement && this.contains(node.parentElement); }
  matches(key) { return key === this.tagName || key === "#" + this.id || key === "." + this.className; }
  closest(key) { return this.matches(key) ? this : this.parentElement?.closest(key); }
  querySelectorAll(key) {
    return this.children.filter(n => n instanceof Element).flatMap(n => [...(n.matches(key) ? [n] : []), ...n.querySelectorAll(key)]);
  }
  querySelector(key) { return this.querySelectorAll(key)[0]; }
  setAttribute(key, value) { if (key === "class") this.className = value; }
  removeAttribute(key) { delete this[key]; }
  setCustomValidity() {}
  focus() { document.activeElement = this; }
  scrollIntoView() {}
  show() { this.open = true; }
  close() { this.open = false; this.dispatchEvent(new Event("close")); }
}
globalThis.HTMLDetailsElement = Element;
const ids = new Map();
function get(id) {
  if (!ids.has(id)) ids.set(id, new Element("section"));
  return ids.get(id);
}
globalThis.document = { getElementById: get, createElement: tag => new Element(tag), createElementNS: (_, tag) => new Element(tag) };
globalThis.MutationObserver = class { observe() {} disconnect() {} };
globalThis.Option = class extends Element {
  constructor(text, value) { super("option"); this.textContent = text; this.value = value; }
};
const button = (root, text) => root.querySelectorAll("button").find(node => node.textContent.includes(text));

test("diagnostics use the original nodes and offer targeted repairs without changing the graph", () => {
  const g = graph();
  const original = structuredClone(g);
  const locations = [];
  const render = nodes => workflowReport(report(nodes), g, where => locations.push(where));
  const view = render(blocked);
  assert.match(view.textContent, /工作区.*角色版本.*保存.*重新预检/);
  assert.match(view.textContent, /只补 Task.*general \+ agent.*Shell/);
  assert.match(view.textContent, /测试验证.*parent_delegation_blocked/);
  button(view, "star_task_missing").onclick();
  button(view, "补任务摘要").onclick();
  assert.deepEqual(g, original);
  for (const reason of ["profile_conflict", "host_tasks_unsupported", "strict_plan_unsupported"]) {
    button(render([blocked[0], { ...blocked[1], reason }]), reason).onclick();
  }
  assert.deepEqual(locations, [{ node_id: star, field: "profile_ref" }, { node_id: planet, field: "edges" },
    { node_id: star, field: "profile_ref" }, { node_id: star, field: "model" }, { node_id: star, field: "model" }]);
  connectTaskSummary(g, ...g.nodes);
  assert.doesNotMatch(render(blocked).textContent, /补任务摘要/);
  g.nodes[1].inputs[0].type_id = "other";
  assert.match(render(narrowed).textContent, /角色上限不保证生效.*补任务摘要/);
});

test("catalog, launch and physical editor share diagnostics, blocking only rejected results and preserving input", async () => {
  const panel = get("workflows-panel");
  panel.id = "workflows-panel";
  const scope = get("workflows-filter");
  panel.hidden = true;
  panel.append(scope, get("workflows-refresh"), get("workflows-context"), get("workflows-list"), get("workflow-detail"));
  const negotiated = structuredClone(ack);
  const session = { allows, workspace, generation: 1, connection: { status: "connected", negotiated } };
  const calls = [];
  let answer = report();
  window.__TAURI_INTERNALS__ = { async invoke(method) {
    calls.push(method);
    if (method === "workflow_global_workspace") return folder;
    if (method === "workflows_list") return { workflows: [{ ...ref, display_name: "检查", state: "active" }], truncated: false };
    if (method === "workflow_get") return { scope: ref.scope, revision, workflow: graph() };
    if (method === "workflow_preflight") return answer;
    assert.fail(method);
  } };
  const starts = createWorkflowStart(session, assert.fail);
  const form = get("workflow-launch");
  let consoleSelected = false;
  starts.onUse(selected => {
    assert.equal(consoleSelected, true);
    assert.deepEqual(selected, ref);
    starts.inline(selected, form);
  });
  const ui = createWorkflows(session, starts, () => { consoleSelected = true; });
  ui.update();
  ui.open();
  await tick();
  get("workflows-list").querySelector("button").onclick();
  await tick();
  await button(panel, "预检").onclick();
  button(panel, "star_task_missing").onclick();
  assert.match(document.activeElement.textContent, /全局.*规划/);
  button(panel, "使用此星链 →").onclick();
  await tick();
  assert.equal(panel.querySelector("dialog"), undefined);
  const input = form.querySelector("textarea");
  input.value = "检查";
  input.oninput();
  assert.match(form.textContent, /star_task_missing/);
  assert.ok(form.querySelector("details").open);
  assert.ok(button(form, "启动任务 →").disabled);
  answer = report(narrowed);
  button(form, "重新预检").onclick();
  await tick();
  assert.match(form.textContent, /parent_permission_narrowed.*补任务摘要/);
  assert.equal(input.value, "检查");
  assert.equal(button(form, "启动任务 →").disabled, false);
  starts.reset();
  assert.equal(starts.direct.draftFor(workspace, ref).input, "检查");
  scope.value = "workspace";
  scope.onchange();
  await tick();
  get("workflows-list").querySelector("button").onclick();
  await tick();
  button(get("workflow-detail"), "编辑").onclick();
  const editor = panel.querySelector(".workflow-management");
  button(editor, "预检").onclick({ detail: 1 });
  await tick();
  const output = editor.querySelector(".workflow-report");
  button(output, "parent_permission_narrowed").onclick();
  assert.equal(document.activeElement.textContent, "重选行星");
  button(output, "补任务摘要").onclick();
  assert.match(editor.querySelector(".workflow-summary-repair").textContent, /#2/);
  assert.deepEqual(calls.filter(name => !["workflows_list", "workflow_get"].includes(name)),
    Array(6).fill("workflow_preflight"));
});

test("without the workflow group the saved graph cannot open a launch or request preflight", async () => {
  const negotiated = { ...ack, capabilities: ["core"] };
  const session = { allows, workspace, generation: 1, connection: { status: "connected", negotiated } };
  const saved = { scope: ref.scope, revision, workflow: graph() };
  const panel = Object.assign(new Element("section"), { id: "workflows-panel" });
  const ui = createWorkflowStart(session, assert.fail);
  const calls = [];
  window.__TAURI_INTERNALS__ = { async invoke(method) { calls.push(method); return folder; } };
  ui.mount({ workspace, ref, saved, current: () => true, effective: async () => saved }, panel, () => 0, assert.fail);
  const run = button(panel, "使用此星链 →");
  assert.ok(run.disabled);
  assert.equal(run.onclick, undefined);
  assert.equal(panel.querySelector("dialog"), undefined);
  assert.deepEqual(calls, []);
});
