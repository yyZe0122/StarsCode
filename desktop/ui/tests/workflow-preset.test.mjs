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

globalThis.window = { __STARSCODE_SYSTEM_LANGUAGE__: "en" };
const { workflowPresets, presetGraph } = await source("workflow-presets");
const { newProfile, roleMatch, readPresetRoles } = await source("workflow-preset-roles");
const { presetGuard, presetIssue, createPresetBatch } = await source("workflow-preset-batch");
const { allows } = (await source("session")).ThreadSession.prototype;
const { createWorkflowStart } = await source("workflow-start");
const { findPresetGraphs } = await source("workflow-preset-matches");
const { createWorkflows } = await source("workflows");
const { hasTaskSummary } = await source("workflow-summary");
const tick = () => new Promise(resolve => setImmediate(resolve));
const key = " 代理/e\u0301🚀 ";
const workspace = "project-A";
const scope = "workspace";
const revision = n => n.toString(16).padStart(64, "0");
const ticket = n => revision(n).slice(-32);
const capabilities = ["core", "profiles", "workflows"];
function plan(index = 0) {
  const template = workflowPresets[index];
  const roles = template.roles.map((spec, i) => ({
    spec, selected: "new", matches: [], draft: newProfile(spec, i ? spec.name : key),
  }));
  return { template, workspace, scope, id: " 💫/组图 ", name: template.name, roles, occupied: new Set() };
}

test("all six routes have a single terminal, distinct text inputs and exact per-edge returns", () => {
  const paths = ["findings", "findings review", "findings fix verification", "findings implementation review verification",
    "backend frontend verification", "research document approval"];
  const returns = [[], [], ["verification-fix"], ["review-implementation", "verification-implementation"],
    ["verification-backend", "verification-frontend"], ["approval-document"]];
  assert.equal(workflowPresets.length, 6);
  for (const [index, template] of workflowPresets.entries()) {
    const refs = template.roles.map((spec, i) => ({ scope, profile_id: spec.name, revision: revision(i) }));
    const graph = presetGraph(template, scope, key, template.name, refs);
    const [star, ...stages] = graph.nodes;
    assert.equal(star.kind, "star");
    assert.deepEqual(stages.map(n => n.node_id), paths[index].split(" "));
    assert.deepEqual(graph.terminal_ids, [stages.at(-1).node_id]);
    assert.deepEqual(star.outputs, [{ port_id: "task_summary", type_id: "task_summary", modality: "text" }]);
    assert.ok(graph.nodes.every(n => !("model" in n)));
    assert.deepEqual(graph.nodes.flatMap(n => n.profile_ref ?? []), refs);
    const grants = new Set(["task"]);
    for (const [i, node] of stages.entries()) {
      assert.equal(node.required, true);
      if (node.node_id === "approval") {
        assert.equal(node.kind, "human_gate");
        assert.ok(!("outputs" in node) && !("profile_ref" in node));
      } else {
        assert.ok(hasTaskSummary(graph, star, node));
        assert.deepEqual(node.outputs, [{ port_id: node.node_id, type_id: node.node_id, modality: "text" }]);
        const permissions = node.node_id === "verification" ? ["shell"] : node.node_id === "document" ? ["file_write"]
          : ["review", "findings", "research"].includes(node.node_id) ? [] : ["file_write", "shell"];
        assert.deepEqual(template.roles[i + 1].permissions, permissions);
        permissions.forEach(p => grants.add(p));
      }
      if (i) {
        const from = stages[i - 1];
        assert.deepEqual(node.inputs.at(-1), from.outputs[0]);
        assert.ok(graph.edges.some(e => e.kind === "artifact" && e.from === from.node_id && e.to === node.node_id
          && e.output_port === from.node_id && e.input_port === from.node_id));
      }
      assert.equal(new Set(node.inputs.map(p => p.port_id)).size, node.inputs.length);
    }
    assert.deepEqual(new Set(template.roles[0].permissions), grants);
    assert.equal(plan(index).roles[0].draft.mode, grants.size > 1 ? "agent" : "plan");
    const edges = graph.edges.filter(e => e.kind === "rework");
    assert.deepEqual(edges.map(e => e.from + "-" + e.to), returns[index]);
    assert.ok(edges.every(e => e.on === "changes_requested" && e.max_reworks === 2));
    assert.deepEqual(graph.limits, { default_node_retries: 2, max_reworks_per_edge: edges.length ? 4 : 0, max_total_attempts: 128 });
    assert.ok(graph.limits.max_total_attempts >= (edges.length + 1) * graph.nodes.length);
  }
});

// Exercise the real WebView bridge including its single-use serializer and
// receipt checks. The only replacement is the local Tauri invocation.
function setup() {
  const ack = { major: 2, minor: 0, mode: "persistent", instance_id: ticket(42), capabilities: [...capabilities] };
  const session = { allows, workspace, generation: 1, isRemoved: () => false, marked: [],
    markWorkflowTree(id) { this.marked.push(id); }, refreshRoots() {}, loadProjects() {}, connection: { status: "connected", negotiated: ack } };
  const env = { ack, session, calls: [], reservations: [], writes: [], files: new Map(), locks: new Map() };
  env.guard = () => presetGuard(session, () => true);
  env.save = async draft => {
    const batch = createPresetBatch(draft, env.locks);
    await batch.confirm(env.guard());
    return batch;
  };
  window.__TAURI_INTERNALS__ = { async invoke(method, args) {
    const data = args.__TAURI_TO_IPC_KEY__?.() ?? args;
    const params = typeof data.params === "string" ? JSON.parse(data.params) : data.params;
    env.calls.push({ method, params });
    if (method === "workflow_global_workspace") return { path: "C:\\Local\\StarsCode\\Workspaces\\" + revision(1), exists: false };
    if (data.prepare) {
      const value = ticket(env.reservations.length + 1);
      env.reservations.push({ method, instance: data.prepare, ticket: value });
      env.prepare?.(method);
      return value;
    }
    const kind = method.startsWith("profile") ? "profile" : "workflow";
    const id = kind + "_id";
    if (data.ticket) {
      env.writes.push({ method, params, ticket: data.ticket });
      const n = env.writes.length;
      if (method === "workflow_start") {
        if (env.launch) return env.launch(params, data.ticket);
        return { tree_id: ticket(88), run_id: ticket(89) };
      }
      const receipt = { scope: params.scope, [id]: params[id], revision: revision(n), state: "active" };
      if (env.reject === n) throw { code: kind + "_conflict", request_id: data.ticket };
      env.files.set(params[id], { scope: params.scope, revision: receipt.revision, [kind]: params[kind] });
      return env.reply ? env.reply(receipt, n) : receipt;
    }
    if (method === "workflows_list") {
      if (env.workflows) return env.workflows(params);
      const workflows = [...env.files.values()].filter(row => row.workflow && (!params.scope || params.scope === row.scope))
        .map(({ scope, revision, workflow }) => ({ scope, revision, workflow_id: workflow.workflow_id, state: workflow.state, display_name: workflow.display_name }));
      return { workflows, truncated: false };
    }
    if (method === "config_catalog") return env.catalog ? env.catalog(params) : {
      view: "running", basis: "running", main: "a/default",
      items: [{ model: "a/default", provider_id: "a", driver: "native", capabilities: { host_tasks: { state: "allowed" } } }],
    };
    if (method === "profiles_list") {
      if (env.list) return env.list(params);
      const profiles = Array.from(env.files.values()).filter(row => row.profile && (!params.scope || row.scope === params.scope))
        .map(({ scope, revision, profile }) => ({ scope, revision, profile_id: profile.profile_id, state: profile.state, display_name: profile.display_name }));
      return { profiles, truncated: false };
    }
    if (method.endsWith("_get")) {
      const file = env.files.get(params[id]);
      if (env.get) return env.get(params, file);
      if (!file || params.scope && file.scope !== params.scope) throw { code: "not_found" };
      return file;
    }
    if (method === "workflow_preflight") {
      const { workflow_ref } = params;
      const graph = env.files.get(workflow_ref.workflow_id).workflow;
      if (env.preflight) return env.preflight(params, graph);
      return { workflow_ref, basis: "running",
        nodes: graph.nodes.map(n => ({ node_id: n.node_id, state: "allowed", reason: "supported", driver: "native" })) };
    }
    throw Error("Unexpected " + method);
  } };
  return env;
}

test("one confirmation reserves each write separately, binds exact receipts and preflights only the effective graph", async () => {
  const env = setup();
  const draft = plan(4);
  const batch = createPresetBatch(draft, env.locks);
  await Promise.all([batch.confirm(env.guard()), batch.confirm(env.guard())]);
  const { result } = batch;
  assert.equal(result.error, undefined);
  assert.deepEqual(env.writes.map(w => w.method), [...draft.roles.map(() => "profile_save"), "workflow_save"]);
  assert.deepEqual(env.reservations, env.writes.map(({ method }, i) => ({ method, ticket: ticket(i + 1), instance: env.ack.instance_id })));
  assert.deepEqual(env.writes.map(w => w.ticket), env.reservations.map(r => r.ticket));
  assert.ok(env.writes.every(w => w.params.expected_revision === "absent" && w.params.scope === scope && w.params.workspace === workspace));
  assert.equal(env.writes[0].params.profile_id, key);
  assert.deepEqual(env.writes.at(-1).params.workflow.nodes.map(n => n.profile_ref),
    draft.roles.map(({ draft }, i) => ({ profile_id: draft.profile_id, revision: revision(i + 1), scope })));
  assert.deepEqual(result.report.workflow_ref, { scope, workflow_id: draft.id, revision: result.steps.at(-1).revision });
  assert.deepEqual(env.calls.slice(-3).map(c => c.method), ["workflow_get", "workflow_get", "workflow_preflight"]);
  assert.ok(!env.calls.some(c => c.method.includes("start") || c.method.startsWith("config")));
});

test("both save methods require the original scope, raw ID, lowercase SHA-256 and active state", async () => {
  for (const [n, id] of [[1, "profile_id"], [3, "workflow_id"]]) {
    for (const change of [r => ({ ...r, scope: "global" }), r => ({ ...r, [id]: r[id].trim() }),
      r => ({ ...r, revision: "a".repeat(63) }), r => ({ ...r, revision: "A".repeat(64) }),
      r => ({ ...r, revision: "g".repeat(64) }), r => ({ ...r, state: "archived" }), r => ({ ...r, extra: true }), () => null]) {
      const env = setup();
      env.reply = (receipt, index) => index === n ? change(receipt) : receipt;
      const { result } = await env.save(plan());
      assert.equal(env.writes.length, n);
      assert.equal(env.reservations.length, n);
      assert.equal(result.unresolved.request, ticket(n));
      assert.equal(result.unresolved.state, "unknown");
      assert.equal(result.unresolved.revision, undefined);
      assert.equal(result.evidence.physical.revision, revision(n));
      assert.equal(result.evidence.effective.revision, revision(n));
      assert.equal(result.report, undefined);
      assert.equal(env.calls.some(c => c.method === "workflow_preflight"), false);
      const second = await env.save(plan());
      assert.equal(second.result.unresolved.request, ticket(n));
      assert.equal(env.writes.length, n);
    }
  }
});

test("explicit refusal, not submitted, prerequisite drift and graph conflicts stop at their first failure", async () => {
  for (const n of [2, 3]) {
    const env = setup();
    env.reject = n;
    const { result } = await env.save(plan());
    assert.deepEqual(result.steps.map(s => s.state), n === 2 ? ["created", "rejected", "unsubmitted"] : ["created", "created", "rejected"]);
    assert.equal(env.files.size, n - 1);
    assert.equal(result.steps[n - 1].request, ticket(n));
    assert.equal(result.unresolved, undefined);
  }
  for (const fail of [e => e.ack.capabilities.splice(1, 1), e => e.session.connection = structuredClone(e.session.connection),
    e => { e.session.workspace = "B"; e.session.generation++; e.session.workspace = workspace; }]) {
    const env = setup();
    env.prepare = () => fail(env);
    const { result } = await env.save(plan());
    assert.equal(env.writes.length, 0);
    assert.ok(result.steps.every(step => step.state === "unsubmitted"));
  }
  const env = setup();
  env.reply = (receipt, i) => {
    if (i === 2) env.files.get(key).revision = revision(99);
    return receipt;
  };
  const { result } = await env.save(plan());
  assert.equal(result.error.code, "profile_conflict");
  assert.equal(env.writes.length, 2);
});

test("reused roles need no writes and the workflow group covers preflight", async () => {
  const env = setup();
  const draft = plan();
  for (const [i, role] of draft.roles.entries()) env.files.set(role.draft.profile_id,
    { scope: "global", revision: revision(i + 10), profile: role.draft });
  Object.assign(draft, await readPresetRoles(env.session, env.ack, env.guard().current, draft.template, scope));
  assert.ok(draft.roles.every(r => r.selected.ref.scope === "global"));
  const { result } = await env.save(draft);
  assert.deepEqual(result.steps.map(s => s.state), ["reused", "reused", "created"]);
  assert.deepEqual(env.writes.map(w => w.method), ["workflow_save"]);
  assert.ok(result.report);
  for (const missing of ["workflows", "profiles"]) {
    const absent = setup();
    absent.ack.capabilities = capabilities.filter(c => c !== missing);
    await absent.save(plan());
    assert.equal(absent.writes.length, 0);
  }
});

test("short pages, shadowed IDs, archived roles and ambiguous exact matches", async () => {
  const env = setup();
  const draft = plan();
  const { spec } = draft.roles[1];
  const row = (profile_id, scope, n, state = "active") => ({ profile_id, display_name: spec.name, scope, revision: revision(n), state });
  const global = [row("a", "global", 1), row("b", "global", 2), row("c", "global", 3), row(key, "global", 4)];
  const local = [row("a", "workspace", 5), row("b", "workspace", 6, "archived"), row("d", "workspace", 7, "archived")];
  const live = [row("a", "project", 8), global[1], row("c", "project", 9), global[3]];
  env.list = ({ scope, after_id }) => {
    const rows = (scope === "global" ? global : scope ? local : live).filter(r => !after_id || r.profile_id > after_id)
      .sort((a, b) => a.profile_id < b.profile_id ? -1 : 1);
    return { profiles: rows.slice(0, 1), truncated: rows.length > 1, ...(rows.length > 1 && { next_after_id: rows[0].profile_id }) };
  };
  for (const r of global) env.files.set(r.profile_id, { scope: r.scope, revision: r.revision, profile: newProfile(spec, r.profile_id) });
  const { roles, occupied } = await readPresetRoles(env.session, env.ack, env.guard().current, draft.template, scope);
  assert.deepEqual(roles[1].matches.map(m => m.ref.profile_id), [key, "b"]);
  assert.equal(roles[1].selected, "new");
  live[2] = row("c", "global", 9);
  await assert.rejects(readPresetRoles(env.session, env.ack, env.guard().current, draft.template, scope), { code: "profile_conflict" });
  assert.ok(occupied.has("d"));
  assert.deepEqual(env.calls.filter(c => c.method === "profile_get").map(c => c.params.profile_id), [key, "b", key, "b"]);
});

test("role checks keep extra grants and fixed models explicit and reject incompatible bindings", () => {
  const { ack } = setup();
  const draft = plan();
  const { spec, draft: base } = draft.roles[1];
  assert.equal(roleMatch(spec, base, ack), "automatic");
  assert.equal(roleMatch(spec, { ...base, binding: { driver: "native", model: "a/x/y" } }, ack), "explicit");
  assert.equal(roleMatch(spec, { ...base, initial_prompt: "Custom prompt" }, ack), "explicit");
  const lead = draft.roles[0];
  assert.equal(roleMatch(lead.spec, { ...lead.draft, mode: "agent", permission_ceiling: ["task", "shell"] }, ack), "explicit");
  for (const patch of [{ state: "archived" }, { kind: "star" }, { worktree: "isolated" }, { role: "general" },
    { output_modalities: ["image"] }, { input_modalities: ["video"] }, { permission_ceiling: ["task"] },
    { binding: { driver: "codex", model: "p/a" } }, { binding: { driver: "native", model: "a" } }]) {
    assert.equal(roleMatch(spec, { ...base, ...patch }, ack), undefined);
  }
  lead.draft.permission_ceiling = [];
  assert.match(presetIssue(draft, ack), /Required permissions missing/);
});

// Only the catalog and dialog elements exercised by the scenarios below.
class Element extends EventTarget {
  children = [];
  className = "";
  dataset = {};
  constructor(tag) { super(); this.tagName = tag; }
  get parentElement() { return this.parent; }
  get isConnected() { return document.body.contains(this); }
  get textContent() { return this.children.map(n => typeof n === "string" ? n : n.textContent).join(""); }
  set textContent(value) { this.replaceChildren(value); }
  append(...items) {
    for (const item of items) {
      if (item instanceof Element) item.parent = this;
      this.children.push(item);
    }
  }
  replaceChildren(...items) { this.children = []; this.append(...items); }
  before(...items) {
    for (const item of items) item.parent = this.parent;
    this.parent.children.splice(this.parent.children.indexOf(this), 0, ...items);
  }
  after(...items) { this.parent.append(...items); }
  remove() { this.parent.children = this.parent.children.filter(n => n !== this); }
  contains(node) { return node === this || this.children.some(c => c instanceof Element && c.contains(node)); }
  querySelectorAll(tag) {
    return this.children.filter(c => c instanceof Element).flatMap(c =>
      [...(c.tagName === tag || c.className === tag.slice(1) ? [c] : []), ...c.querySelectorAll(tag)]);
  }
  querySelector(tag) { return this.querySelectorAll(tag)[0]; }
  classList = { contains: () => false, add() {}, remove() {}, toggle() {} };
  setAttribute() {}
  prepend(...items) { this.replaceChildren(...items, ...this.children); }
  matches(key) { return key === this.tagName || key === "#" + this.id || key === "." + this.className; }
  closest(key) {
    if (key === "[hidden]" && this.hidden) return this;
    if (key === '#catalog[data-view="chains"]' && this.id === "catalog" && this.dataset.view === "chains") return this;
    return this.matches(key) ? this : this.parent?.closest(key);
  }
  removeAttribute(name) { delete this[name]; }
  showModal() { this.show(); }
  focus() { document.activeElement = this; }
  show() { this.open = true; }
  close() { this.open = false; this.dispatchEvent(new Event("close")); }
  click() { assert.ok(!this.disabled); this.onclick({ detail: 1, target: this, currentTarget: this }); }
}

async function catalog(env = setup(), tab) {
  const ids = new Map();
  function get(id) {
    if (!ids.has(id)) ids.set(id, Object.assign(new Element("section"), { id }));
    return ids.get(id);
  }
  globalThis.document = { getElementById: get, body: new Element("body"), createElement: name => new Element(name), createElementNS: (_, name) => new Element(name) };
  globalThis.Option = class extends Element {
    constructor(text, value) { super("option"); this.textContent = text; this.value = value; }
  };
  globalThis.HTMLDetailsElement = Element;
  globalThis.MutationObserver = class { observe() {} disconnect() {} };
  const panel = get("workflows-panel");
  panel.hidden = true;
  const mine = get("workflows-mine");
  mine.append(get("workflows-filter"), get("workflows-refresh"), get("workflows-list"), get("workflow-detail"));
  const host = get("workflow-presets-host");
  panel.append(get("workflows-tab-presets"), get("workflows-tab-mine"), get("workflows-create"), get("workflows-context"), mine, host);
  const catalog = get("catalog");
  catalog.dataset.view = "chains";
  catalog.append(panel);
  const form = get("workflow-launch");
  document.body.append(catalog, form);
  const followed = [];
  const starts = createWorkflowStart(env.session, id => followed.push(id));
  starts.onUse(ref => starts.inline(ref, form));
  const ui = createWorkflows(env.session, starts, () => { catalog.dataset.view = "console"; });
  ui.update();
  ui.open(tab);
  await tick();
  function button(name) {
    return panel.querySelectorAll("button").find(b => b.textContent === name);
  }
  const dialog = () => host.hidden ? undefined : host;
  const enter = text => {
    const input = host.querySelector("textarea");
    input.value = text;
    input.oninput();
    return input;
  };
  return { env, button, panel, ui, dialog, get, host, starts, followed, enter, form };
}

const confirm = "Enable only";
const run = "Enable and start →";
const startTask = "Start task →";
const useChain = "Use this chain →";
const launchButton = form => form.querySelectorAll("button").find(b => b.textContent === startTask);
const retry = "Keep draft and review";
test("empty effective catalog previews all presets, selects a physical layer and requires each permission", async () => {
  const { env, dialog, button, ui, get } = await catalog();
  assert.equal(ui.scope, undefined);
  assert.equal(dialog().querySelector("nav").querySelectorAll("button").length, 6);
  assert.equal(dialog().querySelector("dialog"), undefined);
  assert.equal(button(run).disabled, true);
  const select = dialog().querySelector("select");
  assert.equal(select.value, "global");
  select.value = "project";
  select.onchange();
  await tick();
  assert.match(dialog().textContent, /Git/);
  const permission = dialog().querySelectorAll("input").find(input => input.type === "checkbox");
  assert.equal(permission.checked, true);
  permission.checked = false;
  permission.onchange();
  assert.equal(button(confirm).disabled, true);
  get("workflows-tab-mine").click();
  button("Keep editing").click();
  assert.equal(env.reservations.length, 0);
  permission.checked = true;
  permission.onchange();
  const write = button(confirm);
  write.click();
  write.onclick();
  await tick();
  assert.equal(env.writes.length, 3);
  assert.ok(env.writes.every(w => w.params.scope === "project"));
  assert.match(dialog().textContent, /Node preflight/);
  button("Back to catalog").click();
  assert.equal(dialog(), undefined);
});

test("a refused second role preserves edited IDs, reuses the successful first role and only submits missing items", async () => {
  const { env, dialog, button } = await catalog();
  const [id, star] = dialog().querySelectorAll("input");
  id.value = " 🌟 "; id.oninput();
  star.value = key; star.oninput();
  env.reject = 2;
  button(confirm).click();
  await tick();
  assert.match(dialog().textContent, /Created.*Rejected.*Not submitted/);
  button(retry).click();
  await tick();
  assert.equal(dialog().querySelector("input").value, id.value);
  assert.match(dialog().textContent, new RegExp(revision(1)));
  assert.equal(env.writes.length, 2);
  button(confirm).click();
  await tick();
  assert.equal(env.writes.length, 4);
  assert.equal(env.writes.filter(w => w.params.profile_id === key).length, 1);
  assert.equal(env.writes.at(-1).params.workflow.workflow_id, id.value);
  assert.deepEqual(env.writes.at(-1).params.workflow.nodes[0].profile_ref, { profile_id: key, revision: revision(1), scope: "global" });
});

test("an unknown receipt blocks retry across suspension and a failed read, then requires an explicit role choice", async () => {
  const { env, dialog, button } = await catalog();
  env.reply = () => { throw new Error("disconnected"); };
  env.get = (_, file) => { throw { code: file ? "profile_io_error" : "not_found" }; };
  button(confirm).click();
  await tick();
  assert.equal(button(retry), undefined);
  assert.equal(button("Verified current files"), undefined);
  button("Hide for now").click();
  button("View action").click();
  assert.ok(dialog().textContent.includes(ticket(1)));
  delete env.get;
  button("Reload original target").click();
  await tick();
  assert.ok(dialog().textContent.includes("Effective now"));
  button("Verified current files").click();
  button(retry).click();
  await tick();
  assert.equal(button(confirm).disabled, true);
  assert.equal(env.writes.length, 1);
});

test("switching A to B to A while a role is in flight never resumes the old batch", async () => {
  const { env, button, ui, dialog } = await catalog();
  let finish;
  env.reply = receipt => new Promise(resolve => finish = () => resolve(receipt));
  button(confirm).click();
  await tick();
  env.session.workspace = "B";
  ui.update();
  finish();
  await tick();
  assert.ok(!dialog().textContent.includes(revision(1)));
  env.session.workspace = workspace;
  ui.update();
  assert.equal(env.writes.length, 1);
  assert.equal(env.reservations.length, 1);
  assert.equal(button(confirm), undefined);
  assert.ok(button(retry));
});

test("effective graph drift, diagnostics and a lost use grant never start preflight", async () => {
  for (const mode of ["scope", "revision", "state", "diagnostic", "permission"]) {
    const env = setup();
    const draft = plan();
    env.get = (params, file) => {
      if (!file) throw { code: "not_found" };
      if (!file.workflow || params.scope) return file;
      if (mode === "scope") return { ...file, scope: "project" };
      if (mode === "revision") return { ...file, revision: revision(123) };
      if (mode === "state") return { ...file, workflow: { ...file.workflow, state: "archived" } };
      if (mode === "diagnostic") return { ...file, diagnostic: { field: "profile_ref", reason: "conflict" } };
      env.ack.capabilities = capabilities.filter(c => c !== "workflows");
      return file;
    };
    const { result } = await env.save(draft);
    assert.equal(result.steps.at(-1).state, "created");
    assert.equal(result.saved, undefined);
    assert.equal(env.calls.some(c => c.method === "workflow_preflight"), false);
  }
});

test("all six presets enable and run once, tagging only new items and binding the same preflight version", async () => {
  for (const template of workflowPresets) {
    const { env, button, enter, followed, panel } = await catalog(setup(), "presets");
    if (template !== workflowPresets[0]) {
      button(template.name).click();
      await tick();
    }
    assert.equal(env.reservations.length, 0);
    assert.match(panel.textContent, /Available across projects\. Regular tasks can also use these planets\./);
    enter(" \t ");
    assert.equal(button(run).disabled, true);
    enter(key);
    const start = button(run);
    start.click();
    start.onclick();
    await tick();
    assert.deepEqual(env.writes.map(row => row.method),
      [...template.roles.map(() => "profile_save"), "workflow_save", "workflow_start"]);
    assert.equal(env.writes.length, env.reservations.length);
    for (const { params } of env.writes.slice(0, -1)) {
      assert.equal(params.scope, "global");
      assert.equal((params.workflow ?? params.profile).workflow_preset, template.key);
      assert.equal(params.expected_revision, "absent");
    }
    const params = env.writes.at(-1).params.params;
    assert.equal(params.input, key);
    assert.deepEqual(params.workflow_ref, env.calls.find(c => c.method === "workflow_preflight").params.workflow_ref);
    assert.deepEqual(followed, [ticket(88)]);
    assert.deepEqual(env.session.marked, followed);
    assert.equal(panel.parentElement.dataset.view, "console");
  }
});

async function installed() {
  const env = setup();
  const draft = plan();
  draft.scope = "global";
  const saved = (await env.save(draft)).result.saved;
  assert.ok(saved);
  env.calls.length = env.reservations.length = env.writes.length = 0;
  return { env, saved, draft };
}

test("old preset budgets require review and an exact revision, preserving custom limits, models and layout", async () => {
  const env = setup();
  const draft = plan(3);
  draft.scope = "global";
  const saved = (await env.save(draft)).result.saved;
  const graph = saved.workflow;
  graph.limits = { default_node_retries: 0, max_reworks_per_edge: 1, max_total_attempts: 64 };
  for (const node of graph.nodes) if (node.kind === "planet") node.max_retries = 0;
  for (const edge of graph.edges) if (edge.kind === "rework") edge.max_reworks = 1;
  Object.assign(graph.nodes[2], { max_retries: 5, model: "p/custom", layout: { x: 11, y: 13 } });
  const before = structuredClone(graph);
  env.calls.length = env.reservations.length = env.writes.length = 0;
  const { button, host } = await catalog(env, "presets");
  button(draft.template.name).click();
  await tick();
  assert.match(host.textContent, /Updated preset budget available.*Retries 2.*Reworks 2–4.*Total 128/);
  button("Update budget…").click();
  await tick();
  assert.equal(env.reservations.length, 0);
  assert.deepEqual(graph, before);
  button("Confirm · Save").click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), ["workflow_save"]);
  const { params } = env.writes[0];
  assert.equal(params.expected_revision, saved.revision);
  assert.equal(params.scope, saved.scope);
  assert.deepEqual(params.workflow.limits, { default_node_retries: 2, max_reworks_per_edge: 4, max_total_attempts: 128 });
  assert.equal(params.workflow.nodes[1].max_retries, 2);
  assert.deepEqual(params.workflow.nodes[2], before.nodes[2]);
  assert.ok(params.workflow.edges.filter(e => e.kind === "rework").every(e => e.max_reworks === 2));
  assert.deepEqual(graph, before);
});

test("switching permission presets immediately rechecks the selected official model before saving", async () => {
  const env = setup();
  env.catalog = () => ({ view: "running", basis: "running", main: "a/default", items: [
    { model: "a/default", provider_id: "a", driver: "codex", capabilities: { host_tasks: { state: "allowed" } } },
  ] });
  const { host, button, enter } = await catalog(env);
  enter(key);
  const select = name => host.querySelectorAll("label").find(label => label.textContent.startsWith(name)).querySelector("select");
  const model = select("Primary model");
  model.value = "a/default";
  model.onchange();
  assert.equal(button(run).disabled, true);
  const plan = select("Permission preset");
  plan.value = "official";
  plan.onchange();
  assert.equal(button(run).disabled, false);
  assert.match(host.textContent, /Local permission check/);
  plan.value = "defaults";
  plan.onchange();
  assert.equal(button(run).disabled, true);
  assert.equal(env.reservations.length, 0);
});

test("official CLI permissions use new executable roles and do not elevate saved explorer profiles", async () => {
  const env = setup();
  const explorer = plan().roles[1].draft;
  env.files.set(explorer.profile_id, { scope: "global", revision: revision(6), profile: explorer });
  const { host, button } = await catalog(env, "presets");
  const planSelect = host.querySelectorAll("label").find(item => item.textContent.startsWith("Permission preset")).querySelector("select");
  planSelect.value = "official";
  planSelect.onchange();
  assert.match(host.querySelector(".preset-overview").textContent, /strict read-only sandbox/);
  assert.equal(env.reservations.length, 0);
  assert.equal(button(confirm).disabled, false);
  button(confirm).click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), ["profile_save", "profile_save", "workflow_save"]);
  const [star, planet] = env.writes.map(w => w.params.profile);
  assert.deepEqual(star.permission_ceiling, ["task", "file_write", "shell", "mcp"]);
  assert.deepEqual(planet.permission_ceiling, ["file_write", "shell", "mcp"]);
  assert.equal(star.mode, "agent");
  assert.equal(planet.mode, "agent");
  assert.equal(planet.role, "general");
  assert.notEqual(planet.profile_id, explorer.profile_id);
  assert.equal(explorer.role, "explore");
  assert.deepEqual(explorer.permission_ceiling, []);
  assert.ok(env.calls.some(c => c.method === "workflow_preflight"));
});

test("cross-project reuse checks complete graphs by node ID, without trusting title, declared origin or order", async () => {
  const { env, saved } = await installed();
  const graph = saved.workflow;
  graph.workflow_preset = "docs";
  graph.display_name = "Renamed locally";
  graph.nodes.reverse();
  graph.nodes[0].max_retries = graph.limits.default_node_retries;
  delete graph.nodes[0].required;
  graph.nodes[1].inputs = [];
  graph.edges.reverse();
  env.session.workspace = "another project";
  const { enter, button, followed } = await catalog(env, "presets");
  enter("Follow the exact graph");
  assert.equal(button(confirm), undefined);
  button(startTask).click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), ["workflow_start"]);
  assert.equal(env.writes[0].params.params.workspace, env.session.workspace);
  assert.equal(env.writes[0].params.params.workflow_ref.revision, saved.revision);
  assert.equal(followed.length, 1);
  graph.workflow_preset = "quick";
  for (const edit of [g => g.edges.pop(), g => g.nodes[1].model = "a/b", g => g.terminal_ids.push("other"),
    g => g.limits.max_total_attempts++, g => g.nodes[0].inputs[0].type_id = "other", g => g.nodes[0].required = false]) {
    saved.workflow = structuredClone(graph);
    edit(saved.workflow);
    const result = await findPresetGraphs(env.session, env.guard(), workflowPresets[0]);
    assert.equal(result.matches.length, 0);
  }
});

test("all matching pages require selection and changed references or read failures do not create replacements", async () => {
  const { env, saved, draft } = await installed();
  const other = structuredClone(saved);
  other.workflow.workflow_id = "z";
  other.revision = revision(77);
  env.files.set("z", other);
  env.workflows = ({ after_id }) => {
    const item = after_id ? other : saved;
    const row = { workflow_id: item.workflow.workflow_id, scope: item.scope, revision: item.revision,
      display_name: item.workflow.display_name, state: "active" };
    return { workflows: [row], truncated: !after_id, ...(!after_id && { next_after_id: row.workflow_id }) };
  };
  const { host, button, enter } = await catalog(env, "presets");
  assert.equal(button(startTask), undefined);
  const choose = host.querySelector("select");
  choose.value = "1";
  choose.onchange();
  await tick();
  enter(key);
  env.files.get(draft.roles[1].draft.profile_id).revision = revision(91);
  button(startTask).click();
  await tick();
  assert.equal(env.reservations.length, 0);
  assert.match(host.textContent, /profile_conflict/);
  await assert.rejects(findPresetGraphs(env.session, env.guard(), workflowPresets[0]), { code: "profile_conflict" });
  env.get = () => { throw { code: "workflow_io_error" }; };
  await assert.rejects(findPresetGraphs(env.session, env.guard(), workflowPresets[0]), { code: "workflow_io_error" });
});

test("a broad delivery coordinator is never silently selected for a read-only preset", async () => {
  const env = setup();
  const lead = plan(3).roles[0].draft;
  const explorer = plan().roles[1].draft;
  for (const profile of [lead, explorer]) {
    profile.workflow_preset = "quick";
    env.files.set(profile.profile_id, { scope: "global", revision: revision(17), profile });
  }
  const { host, button, enter } = await catalog(env);
  assert.match(host.querySelector(".preset-route").textContent, /Read-only coordinatorNew.*Code explorerReuse/);
  assert.doesNotMatch(host.querySelector(".preset-effects").textContent, /Shell|write files/);
  enter(key);
  button(run).click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), ["profile_save", "workflow_save", "workflow_start"]);
  assert.equal(env.writes[0].params.profile.mode, "plan");
  assert.deepEqual(env.writes[0].params.profile.permission_ceiling, ["task"]);
  assert.equal(env.writes[1].params.workflow.nodes[1].profile_ref.revision, revision(17));
  assert.deepEqual(lead.permission_ceiling, ["task", "file_write", "shell"]);
});

test("a read-only coordinator and explorer show their usable limits without changing the saved grants", async () => {
  const env = setup();
  const star = plan(3).roles[0].draft;
  star.mode = "plan";
  const explorer = plan().roles[1].draft;
  explorer.permission_ceiling = ["file_write", "shell", "mcp"];
  for (const profile of [star, explorer]) {
    env.files.set(profile.profile_id, { scope: "global", revision: revision(17), profile });
  }
  const { host, enter, button } = await catalog(env);
  for (const role of host.querySelectorAll(".preset-role")) {
    const pick = role.querySelector("select");
    pick.value = "0";
    pick.onchange();
    assert.match(role.querySelector(".profile-description").textContent, /Shell/);
  }
  const overview = host.querySelector(".preset-overview").textContent;
  assert.match(overview, /Read-only.*Delegate tasks.*All four denied/);
  assert.doesNotMatch(overview, /Commands|Shell|[Ww]rite files|File writes|MCP/);
  enter(key);
  button(run).click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), ["workflow_save", "workflow_start"]);
  assert.deepEqual(star.permission_ceiling, ["task", "file_write", "shell"]);
  assert.deepEqual(explorer.permission_ceiling, ["file_write", "shell", "mcp"]);
});

test("a planet cannot advertise commands beyond its coordinator's file-only ceiling", async () => {
  const env = setup();
  const writer = plan(5).roles[2].draft;
  writer.permission_ceiling.push("shell");
  env.files.set(writer.profile_id, { scope: "global", revision: revision(23), profile: writer });
  const { host, button } = await catalog(env);
  button(workflowPresets[5].name).click();
  await tick();
  const role = host.querySelectorAll(".preset-role")[2];
  const pick = role.querySelector("select");
  pick.value = "0";
  pick.onchange();
  assert.match(role.querySelector(".profile-description").textContent, /Shell/);
  const overview = host.querySelector(".preset-overview").textContent;
  assert.match(overview, /File writes.*Write files.*star can also write files/);
  assert.doesNotMatch(overview, /Shell|Commands/);
});

test("preflight blocks missing nodes and blocked results, leaving the task and completed saves for a fresh confirmation", async () => {
  for (const incomplete of [true, false]) {
    const { env, button, enter, host } = await catalog();
    env.preflight = ({ workflow_ref }, graph) => ({ workflow_ref, basis: "running", nodes: incomplete ? [] :
      graph.nodes.map(n => ({ node_id: n.node_id, state: "blocked", reason: "profile_conflict" })) });
    enter(key);
    button(run).click();
    await tick();
    assert.equal(env.writes.length, 3);
    assert.equal(host.querySelector("textarea").value, key);
    delete env.preflight;
    button(retry).click();
    await tick();
    assert.equal(host.querySelector("textarea").value, key);
    button(startTask).click();
    await tick();
    assert.equal(env.writes.length, 4);
    assert.equal(env.writes.at(-1).method, "workflow_start");
  }
});

test("preflight, launch and role management rights are required before enabling and running", async () => {
  for (const cap of ["profiles", "workflows", "ephemeral"]) {
    const env = setup();
    if (cap === "ephemeral") env.ack.mode = cap;
    else env.ack.capabilities = capabilities.filter(c => c !== cap);
    const { button, enter, host } = await catalog(env);
    if (cap !== "ephemeral") {
      assert.equal(host.querySelector("textarea"), undefined);
      assert.equal(button(run), undefined);
      assert.equal(env.reservations.length, 0);
      continue;
    }
    enter(key);
    assert.equal(button(run).disabled, true);
    button(run).onclick();
    await tick();
    assert.equal(env.reservations.length, 0);
    assert.ok(!env.calls.some(c => c.method === "workflow_preflight"));
  }
});

test("lost or malformed launch receipts lock the same draft across preset and manual starts", async () => {
  for (const launch of [() => ({ tree_id: ticket(1) }), () => { throw Error("lost"); }]) {
    const { env, saved } = await installed();
    env.launch = launch;
    const { button, enter, host, starts, panel, ui, form } = await catalog(env, "presets");
    enter(key);
    button(startTask).click();
    await tick();
    assert.equal(env.writes.length, 1);
    assert.ok(host.textContent.includes(ticket(1)));
    assert.equal(ui.dismiss(), true);
    panel.hidden = false;
    const ref = env.writes[0].params.params.workflow_ref;
    starts.mount({ workspace, ref, saved, current: () => true, effective: async () => saved }, panel, () => 0,
      () => { panel.parentElement.dataset.view = "console"; });
    button(useChain).click();
    await tick();
    assert.equal(panel.parentElement.dataset.view, "console");
    assert.equal(panel.querySelector("dialog"), undefined);
    assert.equal(form.querySelector("textarea").value, key);
    assert.equal(launchButton(form).disabled, true);
    launchButton(form).onclick({ detail: 1 });
    assert.equal(env.reservations.length, 1);
  }
});

test("editing back during the first preflight keeps the draft without launching the newly saved chain", async () => {
  const { env, button, enter, host } = await catalog();
  enter(key);
  env.preflight = ({ workflow_ref }, graph) => {
    enter("changed");
    enter(key);
    return { workflow_ref, basis: "running", nodes: graph.nodes.map(n =>
      ({ node_id: n.node_id, state: "allowed", driver: "native", reason: "supported" })) };
  };
  button(run).click();
  await tick();
  assert.deepEqual(env.reservations.map(r => r.method), ["profile_save", "profile_save", "workflow_save"]);
  assert.equal(host.querySelector("textarea").value, key);
});

test("editing back to the original task and losing a grant invalidate a pending ticket", async () => {
  for (const change of ["edit", "generation", "use"]) {
    const { env, button, enter, host, ui } = await catalog();
    enter(key);
    env.prepare = method => {
      if (method !== "workflow_start") return;
      if (change === "edit") { enter("other"); enter(key); }
      else if (change === "generation") env.session.generation++;
      else env.ack.capabilities = capabilities.filter(c => c !== "workflows");
    };
    button(run).click();
    await tick();
    assert.equal(env.writes.length, 3, change + host.textContent);
    assert.equal(env.reservations.length, 4);
    if (change === "use") {
      assert.equal(host.querySelector("textarea"), undefined);
      env.session.connection = { status: "connected", negotiated: { ...env.ack, capabilities: [...capabilities] } };
      ui.update();
      await tick();
    }
    assert.equal(host.querySelector("textarea").value, key);
    assert.match(host.textContent, /write_not_submitted/);
  }
});

test("automatic allocation lets Core choose the supervisor even when the default cannot delegate", async () => {
  for (const driver of ["acp", "antigravity"]) {
    for (const existing of [false, true]) {
      const env = existing ? (await installed()).env : setup();
      env.catalog = () => ({ view: "running", basis: "running", main: "a/default", items: [
        { model: "a/default", provider_id: "a", driver, capabilities: { host_tasks: { state: "blocked" } } },
        { model: "b/eligible", provider_id: "b", driver: "native", capabilities: { host_tasks: { state: "allowed" } } },
      ] });
      const { button, enter, followed } = await catalog(env, "presets");
      enter(key);
      button(existing ? startTask : run).click();
      await tick();
      assert.deepEqual(followed, [ticket(88)]);
      assert.equal(env.writes.filter(w => w.method === "workflow_start").length, 1);
      assert.equal("main_model" in env.calls.find(c => c.method === "workflow_preflight").params, false);
      assert.equal("main_model" in env.writes.at(-1).params.params, false);
    }
  }
});

test("explicit selection still requires a supervisor capable of delegation", async () => {
  const env = setup();
  env.catalog = () => ({ view: "running", basis: "running", main: "a/default", items: [
    { model: "a/default", provider_id: "a", driver: "native", capabilities: { host_tasks: { state: "allowed" } } },
    { model: "b/blocked", provider_id: "b", driver: "acp", capabilities: { host_tasks: { state: "blocked" } } },
  ] });
  const { button, host, enter } = await catalog(env);
  enter(key);
  const model = host.querySelectorAll("label").find(label => label.textContent.startsWith("Primary model")).querySelector("select");
  assert.ok(!model.children.some(option => option.value === "b/blocked"));
  model.value = "b/blocked";
  model.onchange();
  assert.equal(button(run).disabled, true);
  button(run).onclick();
  await tick();
  assert.equal(env.reservations.length, 0);
});

test("the selected primary model is checked before saves and sent unchanged to preflight and launch", async () => {
  for (const drift of ["none", "default", "picked", "default after preflight", "picked after preflight"]) {
    const env = setup();
    let changed = false;
    env.catalog = () => ({ view: "running", basis: "running", main: changed ? "a/other" : "a/default",
      items: ["a/default", "a/other"].map(model => ({ model, provider_id: "a", manual: false,
        driver: changed ? "codex" : "native", capabilities: { host_tasks: { state: "allowed", reason: "supported" } } })) });
    const { button, host, enter } = await catalog(env);
    enter(key);
    const model = host.querySelectorAll("label").find(label => label.textContent.startsWith("Primary model")).querySelector("select");
    if (!drift.startsWith("default")) {
      model.value = "a/other";
      model.onchange();
    }
    if (drift.endsWith("after preflight")) env.preflight = ({ workflow_ref }, graph) => {
      changed = true;
      return { workflow_ref, basis: "running", nodes: graph.nodes.map(n =>
        ({ node_id: n.node_id, state: "allowed", driver: "native", reason: "supported" })) };
    };
    else changed = drift !== "none";
    button(run).click();
    await tick();
    assert.ok(!env.calls.some(c => c.method.includes("discover") || c.method === "config_save"));
    if (drift === "none") {
      assert.equal(env.writes.at(-1).params.params.main_model, "a/other");
      assert.equal(env.calls.find(c => c.method === "workflow_preflight").params.main_model, "a/other");
      assert.ok(env.writes.at(-2).params.workflow.nodes.every(node => !("model" in node)));
    } else {
      assert.equal(env.reservations.length, drift.endsWith("after preflight") ? 3 : 0);
      assert.equal(host.querySelector("textarea").value, key);
    }
  }
});

test("a late launch follows only the original view and never clears an intervening edit", async () => {
  for (const change of ["edit", "switch", "both"]) {
    const { env, saved } = await installed();
    const { host, starts, ui, button, enter, followed } = await catalog(env, "presets");
    const launch = Promise.withResolvers();
    env.launch = () => launch.promise;
    enter(key);
    button(startTask).click();
    await tick();
    assert.equal(env.writes.length, 1);
    assert.equal(ui.dismiss(), false);
    if (change !== "switch") { enter("edited"); enter(key); }
    if (change !== "edit") {
      env.session.workspace = "B";
      env.session.generation++;
      ui.update();
      assert.ok(!host.textContent.includes(saved.revision));
    }
    launch.resolve({ tree_id: ticket(90), run_id: ticket(91) });
    await tick();
    assert.deepEqual(followed, []);
    assert.deepEqual(env.session.marked, [ticket(90)]);
    const draft = starts.direct.draftFor(workspace, env.writes[0].params.params.workflow_ref);
    assert.equal(draft.input, change === "switch" ? "" : key);
    assert.deepEqual(draft.receipts.map(row => [row.tree_id, row.run_id, row.request_id]), [[ticket(90), ticket(91), ticket(1)]]);
    assert.equal(env.writes.length, 1);
  }
});

test("a manual launch preflights before sending and its missing receipt blocks preset launch", async () => {
  const { env, saved } = await installed();
  env.session.workspace = "D:/Projects/A";
  const { panel, button, ui, starts, host, get, followed, form } = await catalog(env, "mine");
  get("workflows-list").querySelector("button").click();
  await tick();
  button(useChain).click();
  await tick();
  assert.equal(panel.parentElement.dataset.view, "console");
  assert.match(form.textContent, /Local preflight/);
  const input = form.querySelector("textarea");
  input.value = key;
  input.oninput();
  env.launch = () => { throw Error("missing"); };
  launchButton(form).click();
  await tick();
  assert.equal(env.writes.length, 1);
  assert.equal(env.writes[0].params.params.workflow_ref.revision, saved.revision);
  assert.ok(starts.records.textContent.includes("Verify"));
  assert.ok(env.calls.some(c => c.method === "workflow_preflight"));
  starts.reset();
  panel.parentElement.dataset.view = "chains";
  env.session.workspace = "D:\\Projects\\A\\";
  env.session.generation++;
  starts.update();
  ui.update();
  assert.equal(starts.records.hidden, false);
  assert.match(starts.records.textContent, /Verify workflow launch/);
  get("workflows-tab-presets").click();
  await tick();
  assert.equal(host.querySelector("textarea").value, key);
  assert.ok(host.textContent.includes(ticket(1)));
  assert.equal(button(startTask).disabled, true);
  button(startTask).onclick();
  await tick();
  assert.equal(env.writes.length, 1);
  assert.deepEqual(followed, []);
  assert.equal(ui.dismiss(), true);
  starts.inline(env.writes[0].params.params.workflow_ref, form);
  await tick();
  assert.equal(form.querySelector("textarea").value, key);
  assert.ok(form.textContent.includes(ticket(1)));
  assert.ok(launchButton(form).disabled);
  assert.equal(env.reservations.length, 1);
});

test("scope changes keep the task, custom IDs and withdrawn permissions while rechecking references", async () => {
  const { env, host, enter, button } = await catalog();
  enter(key);
  const [id, star, permission] = host.querySelectorAll("input");
  id.value = key;
  id.oninput();
  star.value = "Custom star";
  star.oninput();
  permission.checked = false;
  permission.onchange();
  const scope = host.querySelector("select");
  scope.value = "project";
  scope.onchange();
  await tick();
  assert.equal(host.querySelector("textarea").value, key);
  assert.equal(host.querySelectorAll("input")[0].value, key);
  assert.equal(host.querySelectorAll("input")[1].value, "Custom star");
  assert.equal(host.querySelectorAll("input")[2].checked, false);
  assert.equal(button(confirm).disabled, true);
  assert.equal(button(run).disabled, true);
  assert.ok(env.calls.some(c => c.method === "profiles_list" && c.params.scope === "project"));
  assert.equal(env.reservations.length, 0);
});

test("a conditional launch records the requirements with the original receipt", async () => {
  const { env, saved } = await installed();
  env.preflight = ({ workflow_ref }, graph) => ({ workflow_ref, basis: "running", nodes: graph.nodes.map(n => n.kind === "star"
    ? { node_id: n.node_id, state: "allowed", driver: "native", reason: "supported" }
    : { node_id: n.node_id, state: "conditional", reason: "parent_call_required" }) });
  const { button, enter, starts } = await catalog(env, "presets");
  enter(key);
  button(startTask).click();
  await tick();
  const draft = starts.direct.draftFor(workspace, { workflow_id: saved.workflow.workflow_id, revision: saved.revision, scope: saved.scope });
  assert.equal(draft.input, "");
  assert.deepEqual(draft.receipts[0].conditions, ["findings · parent_call_required"]);
  assert.equal(env.writes.length, 1);
});

test("a malformed directory never becomes an empty plan, even if management is available", async () => {
  for (const invalid of ["profiles", "workflows"]) {
    const env = setup();
    if (invalid === "profiles") env.list = () => ({ profiles: [] });
    else env.workflows = () => ({ workflows: [], truncated: true });
    const { host, button } = await catalog(env, "presets");
    assert.match(host.textContent, /protocol_error/);
    assert.equal(button(run), undefined);
    assert.equal(button(confirm), undefined);
    assert.equal(env.reservations.length, 0);
  }
});

test("a created workflow receipt arriving after a project switch keeps its task and is never resaved", async () => {
  const { env, button, host, ui, enter } = await catalog();
  const hold = Promise.withResolvers();
  env.reply = (receipt, i) => i === 3 ? hold.promise.then(() => receipt) : receipt;
  enter(key);
  button(run).click();
  await tick();
  assert.equal(env.writes.length, 3);
  env.session.workspace = "B";
  ui.update();
  hold.resolve();
  await tick();
  env.session.workspace = workspace;
  ui.update();
  assert.equal(env.writes.length, 3);
  button(retry).click();
  await tick();
  assert.equal(host.querySelector("textarea").value, key);
  button(startTask).click();
  await tick();
  assert.equal(env.writes.length, 4);
  assert.equal(env.writes.at(-1).method, "workflow_start");
});

test("a missing workflow write receipt prevents direct and manual start until verified", () => missingWorkflowWrite("global"));
test("a project write stays locked and verifiable after changing Windows separators", () => missingWorkflowWrite("project"));

async function missingWorkflowWrite(scope) {
  const env = setup();
  env.session.workspace = "D:/Projects/A";
  const { button, panel, starts, ui, enter, host, get } = await catalog(env);
  if (scope === "project") {
    const layer = host.querySelector("select");
    layer.value = scope;
    layer.onchange();
    await tick();
  }
  env.reply = (receipt, i) => i === 3 ? null : receipt;
  enter(key);
  button(run).click();
  await tick();
  const saved = env.files.get(workflowPresets[0].name);
  assert.equal(saved.scope, scope);
  assert.equal(ui.dismiss(), true);
  assert.equal(panel.hidden, true);
  assert.equal(host.querySelector("textarea"), undefined);
  assert.equal([...starts.direct.locks.values()][0].request, ticket(3));
  if (scope === "project") {
    env.session.workspace = "D:\\Projects\\A\\";
    env.session.generation++;
    ui.update();
  }
  ui.open("mine");
  await tick();
  assert.equal(document.activeElement, button("View action"));
  get("workflows-list").querySelector("button").click();
  await tick();
  assert.equal(ui.selected.saved.revision, saved.revision);
  assert.equal(button(useChain).disabled, true);
  assert.equal(button("Edit").disabled, true);
  assert.equal(get("workflows-create").disabled, true);
  button("View action").click();
  assert.ok(host.textContent.includes(ticket(3)));
  assert.equal(host.querySelector("textarea").value, key);
  assert.equal(button("Verified current files"), undefined);
  assert.equal(button(retry), undefined);
  button("Reload original target").click();
  await tick();
  assert.equal(starts.direct.locks.size, 1);
  assert.match(host.textContent, /Outcome unknown.*Original scope.*Effective now/);
  button("Verified current files").click();
  assert.equal(starts.direct.locks.size, 0);
  assert.ok(button(retry));
  assert.equal(ui.dismiss(), false);
  button("Keep editing").click();
  assert.equal(host.querySelector("textarea").value, key);
  get("workflows-tab-mine").click();
  button("Discard draft").click();
  await tick();
  get("workflows-list").querySelector("button").click();
  await tick();
  const checks = env.calls.filter(c => c.method === "workflow_preflight");
  assert.equal(checks.length, 2);
  assert.ok(checks.every(c => c.params.workflow_ref.revision === saved.revision));
  button(useChain).click();
  await tick();
  assert.equal(panel.parentElement.dataset.view, "console");
  assert.match(get("workflow-launch").textContent, /Local preflight/);
  assert.equal(env.reservations.length, 3);
  assert.equal(env.writes.length, 3);
}

test("suspended writes keep the original request across project changes, restricted reads and stale verification", async () => {
  for (const [n, kind, read, wrong] of [[1, "profile", "profiles", "workflows"],
    [3, "workflow", "workflows", "profiles"]]) {
    const { env, ui, host, get, starts, enter, button } = await catalog();
    const { session, ack, calls, writes, reservations } = env;
    const { locks } = starts.direct;
    const change = (project, rights) => {
      session.workspace = project;
      session.generation++;
      session.connection = { status: "connected", negotiated: { ...ack, capabilities: [...new Set(["core", ...rights])] } };
      ui.update();
    };
    env.reply = (receipt, i) => i === n ? null : receipt;
    enter(key);
    button(run).click();
    await tick();
    const staleRead = button("Reload original target");
    const staleConfirm = button("Verified current files");
    get("workflows-tab-mine").click();
    await tick();
    assert.equal(host.hidden, true);
    assert.equal(host.querySelector("textarea"), undefined);
    assert.equal(document.activeElement, button("View action"));
    change("B", capabilities);
    await tick();
    assert.equal(ui.dismiss(), true);
    ui.open("presets");
    for (const [project, rights] of [["B", capabilities], [workspace, [wrong]]]) {
      change(project, rights);
      assert.equal(host.querySelector("textarea"), undefined);
      assert.ok(!host.textContent.includes(ticket(n)));
      assert.equal(button("Reload original target"), undefined);
      assert.equal(button("Verified current files"), undefined);
      const before = calls.length;
      staleRead.onclick();
      staleConfirm.onclick();
      assert.equal(calls.length, before);
      assert.equal([...locks.values()][0].request, ticket(n));
      assert.equal(ui.dismiss(), true);
      ui.open("presets");
    }
    change(workspace, [read]);
    assert.equal(host.querySelector("textarea"), undefined);
    assert.ok(host.textContent.includes(ticket(n)));
    const pending = Promise.withResolvers();
    env.get = (_, file) => pending.promise.then(() => file);
    button("Reload original target").click();
    await tick();
    change("B", capabilities);
    change(workspace, capabilities);
    pending.resolve();
    await tick();
    assert.equal(button("Verified current files"), undefined);
    assert.equal(host.querySelector("textarea").value, key);
    assert.equal([...locks.values()][0].request, ticket(n));
    change(workspace, [read]);
    const before = calls.length;
    button("Reload original target").click();
    await tick();
    const id = kind + "_id";
    assert.deepEqual(calls.slice(before), ["global", undefined].map(scope => ({
      method: kind + "_get", params: { workspace, ...(scope && { scope }), [id]: writes.at(-1).params[id] },
    })));
    staleConfirm.onclick();
    assert.equal(locks.size, 1);
    button("Verified current files").click();
    assert.equal(locks.size, 0);
    change(workspace, capabilities);
    assert.equal(host.querySelector("textarea").value, key);
    assert.ok(button(retry));
    assert.equal(reservations.length, n);
    assert.equal(writes.length, n);
  }
});
