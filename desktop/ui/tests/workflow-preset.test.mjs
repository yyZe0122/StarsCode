import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { test } from "node:test";
import { source, starsDOM, menuItems, enterKey } from "./test-bundle.mjs";

globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: "en", setTimeout, clearTimeout });
starsDOM();
const { workflowPresets, presetGraph } = await source("workflow-presets");
const { newProfile, roleMatch, readPresetRoles } = await source("workflow-preset-roles");
const { presetGuard, presetIssue, createPresetBatch } = await source("workflow-preset-batch");
const { allows, supports } = (await source("session")).ThreadSession.prototype;
const { findPresetGraphs } = await source("workflow-preset-matches");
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

function presetStore(ctx) {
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

test("restarting a partially created preset restores its safe input and steps, never replays the unknown role or completed roles", async ctx => {
  const data = presetStore(ctx);
  const env = setup();
  const initial = await catalog(env);
  initial.enter("A safe task");
  const input = initial.host.querySelector("input");
  input.value = "independent-chain";
  input.oninput();
  env.reply = (receipt, i) => i === 2 ? null : receipt;
  initial.button(confirm).click();
  await tick();
  assert.equal(env.writes.length, 2);
  assert.equal(initial.starts.direct.locks.size, 1);
  const prior = env.calls.length;
  const reopened = await catalog(env);
  assert.equal(reopened.host.querySelector("textarea").value, "A safe task");
  assert.equal(env.writes.length, 2);
  assert.ok(!env.calls.slice(prior).some(item => item.method === "get_command_receipt"));
  const started = env.calls.length;
  reopened.button("Check original receipt").click();
  await tick();
  assert.deepEqual(env.calls[started], { method: "get_command_receipt", params: { method: "profile_save",
    request_id: ticket(2), origin_instance: env.ack.instance_id } });
  assert.equal(reopened.starts.direct.locks.size, 0);
  reopened.button(retry).click();
  await tick();
  assert.equal(reopened.host.querySelector("input").value, "independent-chain");
  assert.equal(env.writes.length, 2);
  reopened.button(confirm).click();
  await tick();
  assert.deepEqual(env.writes.map(item => item.method), ["profile_save", "profile_save", "workflow_save"]);
  assert.equal(env.writes.at(-1).params.workflow.workflow_id, "independent-chain");
  assert.equal(env.writes.at(-1).params.workflow.nodes[0].profile_ref.revision, revision(1));
  assert.equal(env.writes.at(-1).params.workflow.nodes[1].profile_ref.revision, revision(2));
  assert.ok(![...data.keys()].some(key => key.includes("workflow-preset") || key.includes("preset:")));
  assert.ok([...data.values()].some(value => value.includes("A safe task")));
});

test("discarding the preset in Settings cannot strand its role or chain receipt after a restart and file removal", async ctx => {
  const data = presetStore(ctx);
  for (const [n, original] of [[1, workspace], [3, workspace], [1, ""]]) {
    data.clear();
    const env = setup();
    env.session.workspace = original;
    env.reply = (receipt, i) => i === n ? null : receipt;
    const first = await catalog(env);
    first.enter("Discard this task only");
    first.button(confirm).click();
    await tick();
    first.button("Hide for now").click();
    assert.ok(first.retainedEdits().find(item => !item.ticket).discard());
    assert.deepEqual(first.retainedEdits().map(item => [item.ticket, item.locked]), [[ticket(n), true]]);
    env.files.clear();
    const at = env.calls.length;
    env.session.workspace = workspace;
    env.session.generation++;
    const current = await catalog(env);
    assert.ok(!env.calls.slice(at).some(row => row.method === "get_command_receipt"));
    assert.equal(current.host.querySelector("textarea").value, "");
    const done = env.receipt;
    for (const state of ["pending", "unknown"]) {
      env.receipt = () => ({ state });
      current.button("Check original receipt").click();
      await tick();
      assert.ok(current.retainedEdits().find(item => item.ticket === ticket(n)).locked);
    }
    env.receipt = done;
    const start = env.calls.length;
    current.button("Check original receipt").click();
    await tick();
    const { method, params } = env.writes[n - 1];
    const kind = n === 1 ? "profile" : "workflow";
    assert.deepEqual(env.calls.slice(start), [
      { method: "get_command_receipt", params: { method, origin_instance: env.ack.instance_id, request_id: ticket(n) } },
      { method: kind + "_get", params: { ...(original && { workspace: original }), scope: params.scope, [kind + "_id"]: params[kind + "_id"] } },
    ]);
    assert.equal(current.button("Check original receipt"), undefined);
    assert.ok(!current.retainedEdits().some(item => item.ticket));
    assert.equal(env.writes.length, n);
    assert.equal(env.reservations.length, n);
  }
});

test("discarding a shared launch draft in Settings clears the task and main model in an open preset too", async ctx => {
  presetStore(ctx);
  const env = setup();
  await env.save(plan());
  const { host, button, enter, retainedEdits, starts } = await catalog(env);
  const count = env.writes.length;
  enter("Discard shared input");
  const model = () => host.querySelector(".preset-form").querySelector("select");
  model().value = "a/default";
  model().onchange();
  assert.equal(button(startTask).disabled, false);
  assert.equal(retainedEdits()[0].discard(), true);
  await tick();
  assert.equal(host.querySelector("textarea").value, "");
  assert.equal(model().value, "");
  assert.equal(button(startTask).disabled, true);
  assert.equal(retainedEdits().length, 0);
  assert.deepEqual(starts.updateBlockers(), []);
  assert.equal(env.writes.length, count);
});

test("checking an orphaned preset step in the same window releases its live lock without repeating any writes", async ctx => {
  presetStore(ctx);
  const { env, button, choose, starts, retainedEdits } = await catalog();
  env.reply = () => null;
  button(confirm).click();
  await tick();
  button("Hide for now").click();
  assert.equal(starts.direct.locks.size, 1);
  assert.equal(retainedEdits().find(item => !item.ticket).discard(), true);
  await choose();
  button("Check original receipt").click();
  await tick();
  assert.equal(starts.direct.locks.size, 0);
  assert.ok(!retainedEdits().some(item => item.ticket));
  assert.equal(env.reservations.length, 1);
  assert.equal(env.writes.length, 1);
});

test("a completed preset step whose file changed pauses for review without reusing the new version or launching", async ctx => {
  const data = presetStore(ctx);
  for (const n of [1, 3]) {
    data.clear();
    const env = setup();
    env.reply = (receipt, i) => i === n ? null : receipt;
    const { button, host, enter, starts, retainedEdits } = await catalog(env);
    enter("Keep this input");
    button(run).click();
    await tick();
    const { params } = env.writes[n - 1];
    env.files.get(params.profile_id ?? params.workflow_id).revision = revision(99);
    button("Check original receipt").click();
    await tick();
    assert.match(host.textContent, /Original request completed, current revision changed/);
    assert.ok(host.textContent.includes(revision(n)));
    assert.ok(!retainedEdits().some(item => item.ticket));
    assert.equal(starts.direct.locks.size, 0);
    button(retry).click();
    await tick();
    assert.equal(host.querySelector("textarea").value, "Keep this input");
    if (n === 1) assert.equal(host.querySelector(".preset-role").querySelector("select").value, "");
    assert.equal(button(confirm).disabled, true);
    assert.equal(env.writes.length, n);
    assert.equal(env.reservations.length, n);
  }
});

test("preparation task text is filtered before persistence, including credentials in JSON", async ctx => {
  const data = new Map();
  ctx.after(() => { delete globalThis.localStorage; });
  globalThis.localStorage = {
    getItem: key => data.get(key) ?? null, setItem: (key, value) => data.set(key, value),
    removeItem: key => data.delete(key),
  };
  const { enter, env, host } = await catalog();
  enter('{"api_key":"do-not-store-this"}');
  const input = host.querySelector("input");
  input.value = "safe-chain";
  input.oninput();
  assert.equal(env.writes.length, 0);
  assert.ok(!JSON.stringify([...data]).includes("do-not-store-this"));
  const restored = await catalog(env);
  assert.equal(restored.host.querySelector("textarea").value, "");
  assert.equal(restored.host.querySelector("input").value, "safe-chain");
  assert.equal(restored.button(run).disabled, true);
  assert.equal(env.writes.length, 0);
});

// Exercise the real WebView bridge including its single-use serializer and
// receipt checks. The only replacement is the local Tauri invocation.
function checkedPlan(env, { workspace, workflow_ref, permission_intents = [], share_task_reports = false, review_sharing, main_model }, graph) {
  const nodes = [], grants = [];
  for (const { node_id, kind, profile_ref } of graph.nodes) {
    if (kind === "human_gate") {
      nodes.push({ node_id, state: "conditional", reason: "human_approval_required" });
      continue;
    }
    const { profile } = env.files.get(profile_ref.profile_id);
    const star = kind === "star";
    const intent = permission_intents.find(i => i.node_id === node_id)?.intent;
    const driver = env.driver?.(node_id) ?? "native";
    const model = star && main_model || (driver === "native" ? "a/default" : driver + "/code");
    const read = intent === "strict_read_only" || intent === "prefer_read_only" && driver === "native"
      || !intent && profile.mode === "plan";
    if (driver !== "native" && read) {
      nodes.push({ node_id, driver, state: "blocked", reason: "strict_plan_unsupported" });
      continue;
    }
    const permissions = read ? star ? ["task"] : [] : driver === "native" && !(star && env.parentGrant)
      ? [...profile.permission_ceiling].sort() : ["file_write", "mcp", "shell", ...(star ? ["task"] : [])];
    nodes.push({ node_id, driver, state: star ? "allowed" : "conditional", reason: star ? "supported" : "parent_call_required" });
    grants.push({ node_id, driver, model, ...(intent && { intent }), mode: read ? "plan" : "agent", permissions,
      added_permissions: permissions.filter(p => !profile.permission_ceiling.includes(p)),
      read_only: read ? "enforced" : intent === "prefer_read_only" ? "instruction" : "none" });
  }
  const result = { workflow_ref, basis: "running", nodes };
  if ((review_sharing || permission_intents.length || share_task_reports) && !nodes.some(n => n.state === "blocked")) {
    const share_scope = createHash("sha256").update(JSON.stringify([workspace, workflow_ref, main_model, grants, env.connection])).digest("hex");
    result.permission_plan = { digest: env.digest ?? revision(777), share_scope, requires_confirmation: grants.some(n => n.added_permissions.length),
      share_task_reports, nodes: grants };
  }
  return result;
}

function setup() {
  const ack = { major: 2, minor: 0, mode: "persistent", instance_id: ticket(42), capabilities: [...capabilities] };
  const session = { allows, supports, projectFor() {}, workspace, generation: 1, isRemoved: () => false, marked: [],
    markWorkflowTree(id) { this.marked.push(id); }, refreshRoots() {}, loadProjects() {}, connection: { status: "connected", negotiated: ack } };
  const env = { ack, session, calls: [], reservations: [], writes: [], files: new Map(), locks: new Map() };
  env.guard = () => presetGuard(session, () => true);
  env.receipt = ({ request_id, method }) => {
    const n = env.writes.findIndex(write => write.ticket === request_id && write.method === method);
    if (n < 0) return { state: "unknown" };
    const { params } = env.writes[n];
    const kind = method === "workflow_save" ? "workflow" : "profile";
    const id = kind + "_id";
    const value = { [kind + "_write"]: { scope: params.scope, [id]: params[id], revision: revision(n + 1), state: "active" } };
    return { state: "done", reply: JSON.stringify({ kind: "result", request_id, value }) };
  };
  env.save = async draft => {
    const batch = createPresetBatch(draft, env.locks);
    await batch.confirm(env.guard());
    return batch;
  };
  window.__TAURI_INTERNALS__ = { async invoke(method, args) {
    const data = args.__TAURI_TO_IPC_KEY__?.() ?? args;
    const params = typeof data.params === "string" ? JSON.parse(data.params) : data.params;
    env.calls.push({ method, params });
    if (method === "get_command_receipt") return { command_receipt: await env.receipt(params) };
    if (method === "list_workspaces") return { workspaces: [], partial: false, truncated: false };
    if (method === "pick_workspace") return env.pick();
    if (method === "workflow_global_workspace") return { path: "C:\\Local\\StarsCode\\Workspaces\\" + revision(1), exists: !!env.exists };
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
    if (method === "config_get" && env.config) return env.config(params);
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
      return checkedPlan(env, params, graph);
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
      const batch = await env.save(plan());
      const { result } = batch;
      assert.equal(env.writes.length, n);
      assert.equal(env.reservations.length, n);
      assert.equal(result.unresolved.request, ticket(n));
      assert.equal(result.unresolved.state, "unknown");
      assert.equal(result.unresolved.revision, undefined);
      assert.equal(env.calls.at(-1).method, n === 3 ? "workflow_save" : "profile_save");
      assert.equal(result.report, undefined);
      assert.equal(env.calls.some(c => c.method === "workflow_preflight"), false);
      const second = await env.save(plan());
      assert.equal(second.result.unresolved.request, ticket(n));
      await new Promise(done => batch.checkUnknown(env.guard(), done));
      assert.equal(result.unresolved, undefined);
      assert.equal(result.steps[n - 1].revision, revision(n));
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
  for (const driver of ["codex", "claude"]) {
    assert.equal(roleMatch(spec, { ...base, binding: { driver, model: "p/a" } }, ack), "explicit");
  }
  assert.equal(roleMatch(spec, { ...base, initial_prompt: "Custom prompt" }, ack), "explicit");
  const lead = draft.roles[0];
  assert.equal(roleMatch(lead.spec, { ...lead.draft, mode: "agent", permission_ceiling: ["task", "shell"] }, ack), "explicit");
  for (const patch of [{ state: "archived" }, { kind: "star" }, { worktree: "isolated" }, { role: "general" },
    { output_modalities: ["image"] }, { input_modalities: ["video"] }, { permission_ceiling: ["task"] },
    { binding: { driver: "acp", model: "p/a" } }, { binding: { driver: "native", model: "a" } }]) {
    assert.equal(roleMatch(spec, { ...base, ...patch }, ack), undefined);
  }
  lead.draft.permission_ceiling = [];
  assert.match(presetIssue(draft, ack), /Required permissions missing/);
});

async function catalog(env = setup(), template = workflowPresets[0], selectProject = true) {
  const { panel, host, directory, get, catalog } = starsDOM();
  const { createWorkflows, createWorkflowStart, createWorkflowHome, retainedEdits, editConnection } = await source("workflows", `
    export { createWorkflowStart } from "./workflow-start";
    export { createWorkflowHome } from "./workflow-home";
    export { retainedEdits, editConnection } from "./edit-queue";`);
  if (globalThis.localStorage?.key) editConnection(env.ack.mode);
  const form = get("workflow-launch");
  const followed = [], started = [];
  const starts = createWorkflowStart(env.session, (id, workspace) => { followed.push(id); env.opened = workspace; });
  // Seed the explicit project choice used by these save and launch scenarios.
  if (selectProject && env.session.workspace) {
    const data = await starts.targets.resolve(() => true);
    const picker = starts.targets.controls(data, form, () => true, () => {});
    document.body.append(picker);
    const select = picker.querySelector("select");
    select.value = select.options.find(item => item.title === env.session.workspace).value;
    select.onchange();
    picker.remove();
  }
  starts.onStarted((workspace, treeId, ref) => started.push({ workspace, treeId, ref }));
  const showRun = () => { catalog.dataset.view = "console"; };
  createWorkflowHome(env.session, starts, showRun);
  const ui = createWorkflows(env.session, starts, showRun, { unfinished: () => [], loading: false }, assert.fail);
  ui.update();
  ui.open();
  await tick();
  async function choose(preset = workflowPresets[0]) {
    const entries = menuItems(get("new-workflow")).slice(2);
    assert.deepEqual(entries.map(item => item.textContent), workflowPresets.map(item => item.name));
    entries.find(entry => entry.textContent === preset.name).click();
    await tick();
    const match = host.querySelector(".preset-match");
    if (match && !match.querySelector("select") && !host.querySelector("textarea")) {
      match.querySelector("button").click();
      await tick();
    }
  }
  if (template) await choose(template);
  function button(name) {
    const actions = host.querySelector("footer")?.querySelectorAll("button") ?? [];
    if (name === confirm) return actions.find(b => !b.classList.contains("primary"));
    if (name === run || name === startTask) {
      if (actions.length !== (name === run ? 2 : 1)) return undefined;
      return actions.find(b => b.classList.contains("primary"));
    }
    return panel.querySelectorAll("button").find(b => b.textContent === name);
  }
  const dialog = () => host.hidden ? undefined : host;
  const enter = text => {
    const input = host.querySelector("textarea");
    input.value = text;
    input.oninput();
    return input;
  };
  return { env, button, panel, ui, dialog, get, host, starts, started, followed, enter, form, choose, directory, retainedEdits };
}

const confirm = Symbol("create");
const run = Symbol("create and run");
const startTask = Symbol("run existing chain");
const launchButton = form => form.querySelector("footer").querySelector(".primary");
const retry = "Review again";
async function confirmLaunch(button) {
  button("Confirm launch").click();
  await tick();
}

async function importTarget(env, host, path) {
  env.pick = () => path;
  const select = host.querySelector(".workflow-workspace").querySelector("select");
  select.value = "add";
  select.onchange({ isTrusted: true });
  await tick();
}

test("a preset uses the same default global folder and explicit project preference as manual preparation", async () => {
  const env = setup();
  env.exists = true;
  const { host, starts, form, button, enter } = await catalog(env, workflowPresets[0], false);
  const global = "C:\\Local\\StarsCode\\Workspaces\\" + revision(1);
  const picker = box => box.querySelector(".workflow-workspace").querySelector("select");
  assert.equal(picker(host).value, global);
  const other = "D:\\Projects\\Other";
  await importTarget(env, host, other);
  assert.equal(picker(host).value, other);
  enter("Work only in the chosen project");
  button(confirm).click();
  await tick();
  assert.ok(env.writes.length && env.writes.every(write => write.params.workspace === other));
  const file = [...env.files.values()].find(item => item.workflow);
  host.querySelector(".preset-close").click();
  starts.direct.use({ scope: file.scope, revision: file.revision, workflow_id: file.workflow.workflow_id });
  await tick();
  assert.equal(picker(form).value, other);
  assert.equal(env.session.workspace, workspace);
  assert.equal(env.writes.some(write => write.method === "workflow_start"), false);
});

test("switching folders in a new preset isolates task and model and binds every save and launch to the chosen folder", async () => {
  const { env, enter, host, button, started, followed, choose } = await catalog();
  const other = "project-B";
  const model = () => host.querySelector(".preset-form").querySelector("select");
  const task = () => host.querySelector(".preset-content").querySelector("textarea");
  enter("First task");
  model().value = "a/default";
  model().onchange();
  await importTarget(env, host, other);
  assert.equal(task().value, "");
  assert.equal(model().value, "");
  enter("Second task");
  await importTarget(env, host, workspace);
  assert.equal(task().value, "First task");
  assert.equal(model().value, "a/default");
  env.calls.length = 0;
  await importTarget(env, host, other);
  assert.equal(task().value, "Second task");
  assert.equal(model().value, "");
  button(run).click();
  await tick();
  await confirmLaunch(button);
  assert.equal(env.session.workspace, workspace);
  for (const method of ["profiles_list", "profile_get", "workflow_get", "workflow_preflight"]) {
    const paths = env.calls.filter(c => c.method === method).map(c => c.params.workspace);
    assert.ok(paths.length && paths.every(path => path === other), method);
  }
  assert.ok(env.writes.every(write => (write.method === "workflow_start" ? write.params.params : write.params).workspace === other));
  const launch = env.writes.at(-1);
  assert.equal(launch.method, "workflow_start");
  assert.equal(launch.params.params.input, "Second task");
  assert.equal(launch.params.params.main_model, undefined);
  assert.equal(started[0].workspace, other);
  assert.deepEqual(followed, [ticket(88)]);
  assert.equal(env.opened, other);
  await choose();
  assert.equal(host.querySelector(".workflow-workspace").querySelector("select").value, other);
  await importTarget(env, host, workspace);
  await choose();
  assert.equal(task().value, "First task");
  assert.equal(model().value, "a/default");
});

test("a matching preset switched to another folder retains the original ref and blocks a different effective revision", async () => {
  const { env, saved } = await installed();
  const { enter, host, starts, form } = await catalog(env);
  const ref = { scope: saved.scope, workflow_id: saved.workflow.workflow_id, revision: saved.revision };
  assert.equal(host.querySelector(".preset-match").querySelector("select"), undefined);
  enter("Private to A");
  env.get = ({ workspace, workflow_id }, file) => workspace === "project-B" && workflow_id
    ? { ...saved, revision: revision(88) } : file;
  await importTarget(env, host, "project-B");
  assert.equal(starts.direct.draftFor(workspace, ref).input, "Private to A");
  assert.equal(form.querySelector("textarea").value, "");
  assert.match(form.textContent, /workflow_conflict/);
  assert.equal(launchButton(form).disabled, true);
  assert.equal(env.session.workspace, workspace);
  assert.equal(env.writes.length, 0);
});

test("empty effective catalog previews all presets, selects a physical layer and requires each permission", async () => {
  const { env, dialog, button, host, choose } = await catalog();
  assert.equal(dialog().querySelector("nav"), undefined);
  assert.equal(dialog().querySelector("dialog"), undefined);
  assert.equal(button(run).disabled, true);
  const select = dialog().querySelector(".preset-content").querySelector("select");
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
  host.querySelector(".preset-close").click();
  await choose();
  assert.equal(env.reservations.length, 0);
  const restored = dialog().querySelectorAll("input").find(input => input.type === "checkbox");
  assert.equal(restored.checked, false);
  restored.checked = true;
  restored.onchange();
  const write = button(confirm);
  write.click();
  write.onclick();
  await tick();
  assert.equal(env.writes.length, 3);
  assert.ok(env.writes.every(w => w.params.scope === "project"));
  assert.match(dialog().textContent, /Node preflight/);
  host.querySelector(".preset-close").click();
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

test("an unknown receipt survives dismissal and a failed read, then reuses only the verified version", async () => {
  const { env, dialog, button, choose } = await catalog();
  env.reply = () => { throw new Error("disconnected"); };
  env.get = (_, file) => { throw { code: file ? "profile_io_error" : "not_found" }; };
  button(confirm).click();
  await tick();
  assert.equal(button(retry), undefined);
  assert.equal(button("Verified current files"), undefined);
  button("Hide for now").click();
  await choose();
  assert.ok(dialog().textContent.includes(ticket(1)));
  button("Check original receipt").click();
  await tick();
  assert.equal(button(retry), undefined);
  delete env.get;
  button("Check original receipt").click();
  await tick();
  assert.ok(dialog().textContent.includes(revision(1)));
  button(retry).click();
  await tick();
  assert.equal(button(confirm).disabled, false);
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
    const { env, button, enter, started, followed, panel } = await catalog(setup(), template);
    assert.equal(env.reservations.length, 0);
    assert.match(panel.textContent, /Available across projects\. Regular tasks can also use these planets\./);
    enter(" \t ");
    assert.equal(button(run).disabled, true);
    const input = enter(key);
    const start = button(run);
    assert.equal(input.getAttribute("aria-keyshortcuts"), "Enter");
    assert.equal(enterKey(input, { shiftKey: true }), false);
    assert.equal(enterKey(input, { isComposing: true }), false);
    assert.equal(env.reservations.length, 0);
    assert.equal(enterKey(input), true);
    start.onclick();
    await tick();
    assert.equal(env.writes.at(-1).method, "workflow_save");
    assert.match(panel.textContent, /Recipient star.*a\/default.*Sending planets and text ports.*a\/default/);
    await confirmLaunch(button);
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
    const preflight = env.calls.find(c => c.method === "workflow_preflight").params;
    assert.deepEqual(params.workflow_ref, preflight.workflow_ref);
    assert.equal(params.share_task_reports, true);
    assert.equal(params.accepted_permission_digest, revision(777));
    assert.deepEqual(params.permission_intents, preflight.permission_intents);
    assert.deepEqual(params.permission_intents, ["coordinator", ...template.path.filter(id => id !== "approval")].map(node_id => ({
      node_id, intent: ["findings", "review", "research"].includes(node_id)
        || node_id === "coordinator" && ["quick", "review"].includes(template.key) ? "prefer_read_only" : "execute",
    })));
    assert.deepEqual(started, [{ workspace, treeId: ticket(88), ref: params.workflow_ref }]);
    assert.deepEqual(followed, [ticket(88)]);
    assert.deepEqual(env.session.marked, followed);
    assert.equal(panel.parentElement.dataset.view, "console");
  }
});

async function installed(index = 0) {
  const env = setup();
  const draft = plan(index);
  draft.scope = "global";
  const saved = (await env.save(draft)).result.saved;
  assert.ok(saved);
  env.calls.length = env.reservations.length = env.writes.length = 0;
  return { env, saved, draft };
}

test("bilingual presets cover standalone duties, evidence and route-specific handoffs without promising an unregistered tool", async ctx => {
  const oldLanguage = window.__STARSCODE_SYSTEM_LANGUAGE__;
  ctx.after(() => { window.__STARSCODE_SYSTEM_LANGUAGE__ = oldLanguage; });
  for (const [index, language] of ["zh", "en"].entries()) {
    window.__STARSCODE_SYSTEM_LANGUAGE__ = language;
    const { presets } = await source("profile-presets");
    const { workflowPresets: templates } = await source("workflow-presets");
    const check = (text, zh, en) => assert.match(text, index ? en : zh);
    assert.equal(presets.length, 12);
    assert.equal(presets.filter(p => p.kind === "star").length, 4);
    for (const spec of [...presets, templates[3].roles[2]]) {
      assert.equal(spec.prompt, spec.prompts[index]);
      assert.doesNotMatch(spec.prompt, /task_notebook|task_summary|changes_requested|approved|review_feedback|星链|行星|workflow/);
    }
    check(presets[0].prompt, /核实.*证据.*未验证/, /check.*evidence.*open checks/);
    check(presets[1].prompt, /范围.*验收条件/, /scope.*acceptance/);
    check(presets[2].prompt, /模块边界.*取舍.*实施顺序/, /module boundaries.*trade-offs.*order/);
    check(presets[3].prompt, /依赖.*反馈.*剩余额度.*停止重试/, /dependency.*feedback.*budget.*stop retrying/);
    check(presets[10].prompt, /获准.*未验证/, /authorized.*unverified/);
    const stars = templates.map(p => p.roles[0].prompt);
    assert.equal(new Set(stars).size, 6);
    for (const [i, text] of stars.entries()) {
      check(text, /仅在本轮注册了 task_notebook.*处理新增要求.*plan.*data.*notes/, /task_notebook only when registered.*new requirements.*plan.*data.*notes/);
      assert.equal(text.match(/task_notebook/g).length, 1);
      if (i < 2) check(text, /只读.*禁止修改/, /read-only.*no changes/);
      assert.deepEqual(templates[i].roles.map(r => r.prompt), templates[i].roles.map(r => r.prompts[index]));
    }
    check(stars[0], /入口.*触发条件.*假设/, /entry point.*trigger.*hypotheses/);
    check(stars[1], /阻断.*正常交付分级报告.*不发结构化退回/, /severity-ranked.*blocking findings.*no rework edge.*Do not issue/);
    check(stars[2], /根因.*同类影响.*回归证据.*退回修复/, /root cause.*related paths.*regression.*fixer/);
    check(stars[3], /验收条件.*改动.*审查证据.*退回开发.*待验/, /criterion.*change.*review evidence.*development.*outstanding/);
    check(stars[4], /接口样例.*异常.*后端.*前端.*返工对象/, /interface examples.*error.*backend.*frontend.*responsible/);
    check(stars[5], /一手来源.*适用版本.*未证实.*人工验收.*禁止代替/, /primary sources.*versions.*unverified.*human approval.*Never approve/);
  }
});

async function earlier(index = 3, language = 1) {
  const { env, saved, draft } = await installed(index);
  const profiles = draft.roles.map(({ spec, draft }) => {
    const profile = env.files.get(draft.profile_id).profile;
    profile.initial_prompt = spec.previous[language];
    return profile;
  });
  const ref = { scope: saved.scope, workflow_id: saved.workflow.workflow_id, revision: saved.revision };
  return { env, saved, template: draft.template, profiles, ref };
}

const command = (root, text) => root.querySelectorAll("button").find(item => item.textContent === text);
async function openUpdate(root) {
  const trigger = command(root, "View preset update");
  assert.ok(trigger && !trigger.disabled);
  trigger.click();
  await tick();
  const dialog = root.querySelector(".preset-update-dialog");
  assert.ok(dialog?.open);
  return dialog;
}

test("both languages and all six earlier graphs retain exact launch suggestions, but new chains never auto-select old prompts", async () => {
  const { savedPermissions } = await source("workflow-permissions");
  for (const index of workflowPresets.keys()) for (const language of [0, 1]) {
    const { env, saved, profiles, template } = await earlier(index, language);
    const source = await savedPermissions(env.session, env.guard(), saved, workspace);
    assert.deepEqual(source.map(n => n.suggested), profiles.map(p => p.mode === "plan" ? "prefer_read_only" : "execute"));
    const roles = await readPresetRoles(env.session, env.ack, () => true, template, "global", workspace);
    assert.ok(roles.roles.every(r => r.selected === "new"));
    const matches = await findPresetGraphs(env.session, env.guard(), template);
    assert.equal(matches.matches.length, 1);
    assert.equal(matches.matches[0].automatic, false);
    assert.equal(matches.updates.length, 1);
    assert.equal(env.reservations.length, 0);
  }
});

test("manual delivery can compare and keep the original with no writes, then use a checked copy with the same explicit limits", async ctx => {
  const data = presetStore(ctx);
  const { env, saved, template, profiles, ref } = await earlier(3, 0);
  env.driver = () => "codex";
  const before = structuredClone(env.files);
  const { starts, form } = await catalog(env, null);
  starts.direct.use(ref, workspace);
  await tick();
  assert.deepEqual(instructions(form).map(i => i.value), ["execute", "prefer_read_only", "execute", "prefer_read_only", "execute"]);
  const initialStorage = structuredClone(data);
  const first = await openUpdate(form);
  assert.equal(first.querySelectorAll(".preset-comparison-columns").length, 5);
  const displaysRevision = (root, revision) => {
    const label = root.querySelectorAll("p").find(row => row.title === revision);
    assert.ok(label?.textContent.endsWith(revision.slice(0, 12)));
    assert.ok(!root.textContent.includes(revision));
  };
  displaysRevision(first, saved.revision);
  for (const [i, p] of profiles.entries()) {
    const section = first.querySelectorAll(".preset-comparison-columns")[i];
    displaysRevision(section, env.files.get(p.profile_id).revision);
    assert.ok(section.textContent.includes(p.initial_prompt));
    assert.ok(section.textContent.includes(template.roles[i].prompts[0]));
    assert.ok(section.textContent.includes(p.mode));
  }
  command(first, "Keep current version").click();
  assert.deepEqual(data, initialStorage);
  assert.equal(env.reservations.length, 0);
  typeTask(form, "Keep the original draft");
  const review = instructions(form)[3];
  review.value = "strict_read_only";
  review.onchange();
  await tick();
  const dialog = await openUpdate(form);
  const save = command(dialog, "Save updated copy");
  save.click();
  save.click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), [...Array(5).fill("profile_save"), "workflow_save"]);
  assert.ok(env.writes.every(w => w.params.expected_revision === "absent"));
  assert.deepEqual(env.writes.slice(0, -1).map(w => w.params.profile.initial_prompt), template.roles.map(s => s.prompts[0]));
  for (const [id, old] of before) assert.deepEqual(env.files.get(id), old);
  const copy = env.writes.at(-1).params.workflow;
  assert.notEqual(copy.workflow_id, ref.workflow_id);
  assert.deepEqual(copy.nodes.map(n => n.profile_ref.revision), [1, 2, 3, 4, 5].map(revision));
  assert.equal(lastCheck(env).workflow_ref.workflow_id, copy.workflow_id);
  assert.equal(lastCheck(env).permission_intents[3].intent, "strict_read_only");
  assert.equal(lastCheck(env).accepted_permission_digest, undefined);
  command(dialog, "Use updated copy").click();
  await tick();
  assert.equal(instructions(form)[3].value, "strict_read_only");
  assert.equal(form.querySelector("textarea").value, "Keep the original draft");
  assert.equal(starts.direct.draftFor(workspace, ref).input, "Keep the original draft");
  assert.equal(command(form, "View preset update"), undefined);
  assert.ok(!env.writes.some(w => w.method === "workflow_start"));
});

test("updates copy the actual route by node ID and preserve overrides, fixed candidates, user prompts and revoked grants", async () => {
  const { env, saved, template, profiles, ref } = await earlier();
  const [star, explorer, developer, reviewer, verifier] = profiles;
  star.binding = { driver: "codex", model: "special/main", effort: "high" };
  star.fallbacks = [{ driver: "claude", model: "backup/code", effort: "medium" }];
  explorer.initial_prompt = "Hand-written strict plan. Preserve me.";
  developer.permission_ceiling = ["file_write"];
  reviewer.initial_prompt = template.roles[3].prompt;
  verifier.display_name = "My verification role";
  const graph = saved.workflow;
  graph.workflow_preset = "quick";
  graph.limits.max_total_attempts = 49;
  graph.edges.at(-1).max_reworks = 1;
  graph.nodes.reverse();
  graph.nodes[0].model = "a/default";
  graph.nodes[0].max_retries = 4;
  graph.nodes[0].layout = { x: 641, y: 11 };
  const snapshot = structuredClone(env.files);
  const { starts, form } = await catalog(env, null);
  starts.inline(ref, form, workspace);
  await tick();
  assert.equal(lastCheck(env).permission_intents, undefined);
  const dialog = await openUpdate(form);
  assert.match(dialog.textContent, /special\/main.*backup\/code/);
  assert.match(dialog.textContent, /Keep custom role.*Hand-written strict plan/);
  assert.match(dialog.textContent, /View preset defaults \(not applied\)/);
  assert.ok(dialog.textContent.includes(template.roles[1].prompt));
  command(dialog, "Save updated copy").click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), ["profile_save", "profile_save", "workflow_save"]);
  const [a, b, c] = env.writes.map(w => w.params);
  assert.deepEqual(a.profile.binding, star.binding);
  assert.deepEqual(a.profile.fallbacks, star.fallbacks);
  assert.equal(b.profile.display_name, verifier.display_name);
  const copy = c.workflow;
  assert.deepEqual(copy.limits, graph.limits);
  assert.deepEqual(copy.edges, graph.edges);
  assert.deepEqual(copy.nodes.slice(1, 4), graph.nodes.slice(1, 4));
  assert.deepEqual(copy.nodes[0], { ...graph.nodes[0], profile_ref: { scope: "global", profile_id: b.profile_id, revision: revision(2) } });
  assert.equal(lastCheck(env).permission_intents, undefined);
  for (const [id, old] of snapshot) assert.deepEqual(env.files.get(id), old);
});

test("an exact latest role is reused without a write, changed and shadowed references stop the copy before the first ticket", async () => {
  for (const drift of ["none", "graph", "role", "scope"]) {
    const { env, saved, template, profiles } = await earlier(1);
    const current = newProfile(template.roles[1], "Ready explorer");
    env.files.set(current.profile_id, { scope: "global", revision: revision(51), profile: current });
    const { host } = await catalog(env, template);
    const dialog = await openUpdate(host);
    assert.match(dialog.textContent, /Reuse updated role/);
    if (drift === "graph") env.files.set(saved.workflow.workflow_id, { ...saved, revision: revision(90) });
    if (drift === "role") env.files.get(profiles[1].profile_id).revision = revision(95);
    if (drift === "scope") env.files.get(profiles[1].profile_id).scope = "project";
    command(dialog, "Save updated copy").click();
    await tick();
    if (drift === "none") {
      assert.deepEqual(env.writes.map(w => w.method), ["profile_save", "profile_save", "workflow_save"]);
      assert.equal(env.writes.at(-1).params.workflow.nodes[1].profile_ref.revision, revision(51));
    } else {
      assert.equal(env.reservations.length, 0);
      assert.match(dialog.textContent, /conflict|Review again/);
    }
  }
});

test("preset update only offers an unchanged route with actual older roles, even after a rename or a misleading origin", async () => {
  for (const change of ["rename", "route", "manual", "revoked", "latest"]) {
    const { env, saved, ref, template, profiles } = await earlier(1);
    const graph = saved.workflow;
    if (change === "rename") {
      graph.display_name = "Completely different title";
      graph.workflow_preset = "delivery";
      profiles[0].display_name = "Renamed coordinator";
    }
    if (change === "route") graph.edges.pop();
    if (change === "manual") profiles.forEach(p => { p.initial_prompt = "Strict. Keep exactly."; });
    if (change === "revoked") profiles.forEach(p => { p.permission_ceiling = ["file_write"]; });
    if (change === "latest") profiles.forEach((p, i) => { p.initial_prompt = template.roles[i].prompt; });
    const { starts, form } = await catalog(env, null);
    starts.direct.use(ref, workspace);
    await tick();
    assert.equal(!!command(form, "View preset update"), change === "rename");
    if (change === "route") assert.equal(lastCheck(env).permission_intents, undefined);
    if (change === "manual" || change === "revoked") assert.deepEqual(instructions(form).map(x => x.value), Array(3).fill("strict_read_only"));
    assert.equal(env.reservations.length, 0);
  }
});

test("a preset copy leaves an intervening creation alone and proposes a free ID after a refused step", async ctx => {
  presetStore(ctx);
  const { env, ref, template } = await earlier(0);
  const { starts, form } = await catalog(env, null);
  starts.direct.use(ref, workspace);
  await tick();
  const dialog = await openUpdate(form);
  env.reject = 2;
  command(dialog, "Save updated copy").click();
  await tick();
  const taken = env.writes[1].params.profile_id;
  const profile = { ...newProfile(template.roles[1], taken), initial_prompt: "Unrelated changes." };
  env.files.set(taken, { scope: "global", revision: revision(77), profile });
  command(dialog, "Review again").click();
  await tick();
  assert.equal(env.writes.length, 2);
  command(dialog, "Save updated copy").click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), ["profile_save", "profile_save", "profile_save", "workflow_save"]);
  assert.notEqual(env.writes[2].params.profile_id, taken);
  assert.equal(env.files.get(taken).revision, revision(77));
  assert.equal(env.writes.at(-1).params.workflow.nodes[0].profile_ref.revision, revision(1));
});

test("a preset copy retries only missing steps after partial refusal, rechecks confirmed copies and does not alter the source", async ctx => {
  const data = presetStore(ctx);
  const { env, saved, ref } = await earlier(1);
  const old = structuredClone(saved);
  env.reject = 2;
  const first = await catalog(env, null);
  first.starts.direct.use(ref, workspace);
  await tick();
  const original = await openUpdate(first.form);
  command(original, "Save updated copy").click();
  await tick();
  assert.equal(env.writes.length, 2);
  assert.match(original.textContent, /Created.*Rejected.*Not submitted/);
  assert.ok(![...data.values()].some(value => value.includes("task_notebook") || value.includes("Delegate in dependency order")));
  command(original, "Keep current version").click();
  const next = await catalog(env, null);
  next.starts.direct.use(ref, workspace);
  await tick();
  const retry = await openUpdate(next.form);
  command(retry, "Save updated copy").click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), ["profile_save", "profile_save", "profile_save", "profile_save", "workflow_save"]);
  assert.equal(env.writes[1].params.profile_id, env.writes[2].params.profile_id);
  assert.deepEqual(env.writes.at(-1).params.workflow.nodes.map(node => node.profile_ref.revision), [1, 3, 4].map(revision));
  assert.deepEqual(saved, old);
});

test("a preset copy retains unknown role and graph receipts across restarts and querying them never triggers a save or a launch", async ctx => {
  const data = presetStore(ctx);
  for (const lost of [1, 3]) {
    const { env, ref } = await earlier(0);
    env.reply = (receipt, i) => i === lost ? null : receipt;
    const first = await catalog(env, null);
    first.starts.direct.use(ref, workspace);
    await tick();
    const dialog = await openUpdate(first.form);
    command(dialog, "Save updated copy").click();
    await tick();
    assert.equal(env.writes.length, lost);
    assert.match(dialog.textContent, /Outcome unknown/);
    command(dialog, "Keep current version").click();
    const second = await catalog(env, null);
    second.starts.direct.use(ref, workspace);
    await tick();
    const pending = await openUpdate(second.form);
    assert.equal(command(pending, "Save updated copy"), undefined);
    const receipt = env.receipt;
    env.receipt = () => ({ state: "unknown" });
    command(pending, "Check original receipt").click();
    await tick();
    assert.equal(env.reservations.length, lost);
    assert.equal(env.calls.at(-1).params.request_id, ticket(lost));
    env.receipt = receipt;
    command(pending, "Check original receipt").click();
    await tick();
    assert.equal(env.reservations.length, lost);
    command(pending, lost === 1 ? "Save updated copy" : "Verify saved copy").click();
    await tick();
    assert.deepEqual(env.writes.map(w => w.method), ["profile_save", "profile_save", "workflow_save"]);
    assert.equal(lastCheck(env).workflow_ref.revision, revision(3));
    assert.ok(![...data.keys()].some(key => key.includes("workflow-preset-update") || key.includes("preset:")));
  }
});

test("preset updates on a project switch, lost rights and an ephemeral connection cannot write to the new target", async ctx => {
  const data = presetStore(ctx);
  for (const reason of ["project", "ephemeral", "revoked"]) {
    const { env, ref } = await earlier(1);
    if (reason === "ephemeral") env.ack.mode = "ephemeral";
    const { starts, form } = await catalog(env, null);
    starts.direct.use(ref, workspace);
    await tick();
    const dialog = await openUpdate(form);
    const action = command(dialog, "Save updated copy");
    const response = Promise.withResolvers();
    env.reply = receipt => response.promise.then(() => receipt);
    if (reason === "ephemeral") assert.equal(action.disabled, true);
    if (reason === "revoked") env.ack.capabilities = ["core", "workflows"];
    action.click();
    await tick();
    if (reason === "project") {
      assert.equal(env.writes.length, 1);
      starts.direct.use(ref, "project-B");
      await tick();
      response.resolve();
      await tick();
      assert.equal(env.writes.length, 1);
      assert.equal(env.writes[0].params.workspace, workspace);
      assert.equal(command(await openUpdate(form), "Save updated copy").disabled, true);
    } else assert.equal(env.writes.length, 0);
    data.clear();
  }
});

test("a preset update resumes after the library checked its original receipt outside the comparison dialog", async ctx => {
  presetStore(ctx);
  const { env, ref, template } = await earlier(0);
  env.reply = (receipt, i) => i === 1 ? null : receipt;
  const initial = await catalog(env, null);
  initial.starts.direct.use(ref, workspace);
  await tick();
  const dialog = await openUpdate(initial.form);
  command(dialog, "Save updated copy").click();
  await tick();
  command(dialog, "Keep current version").click();
  const library = await catalog(env, template);
  command(library.host, "Check original receipt").click();
  await tick();
  assert.equal(env.writes.length, 1);
  assert.equal(env.calls.filter(c => c.method === "get_command_receipt").at(-1).params.request_id, ticket(1));
  const next = await openUpdate(library.host);
  command(next, "Save updated copy").click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), ["profile_save", "profile_save", "workflow_save"]);
  assert.equal(env.writes.at(-1).params.workflow.nodes[0].profile_ref.revision, revision(1));
});

test("a preset copy retains mixed role layers and rechecks a saved graph after a failed preflight without repeating writes", async ctx => {
  presetStore(ctx);
  const { env, ref, saved } = await earlier(1);
  ref.scope = saved.scope = "project";
  for (const [i, node] of saved.workflow.nodes.entries()) {
    const scope = ["workspace", "global", "project"][i];
    env.files.get(node.profile_ref.profile_id).scope = node.profile_ref.scope = scope;
  }
  const first = await catalog(env, null);
  first.starts.direct.use(ref, workspace);
  await tick();
  const dialog = await openUpdate(first.form);
  env.preflight = () => { throw { code: "storage_error" }; };
  command(dialog, "Save updated copy").click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.params.scope), ["workspace", "global", "project", "project"]);
  const copy = env.writes.at(-1).params.workflow;
  assert.deepEqual(copy.nodes.map(n => n.profile_ref.scope), ["workspace", "global", "project"]);
  command(dialog, "Keep current version").click();
  delete env.preflight;
  const next = await catalog(env, null);
  next.starts.direct.use(ref, workspace);
  await tick();
  const retry = await openUpdate(next.form);
  command(retry, "Verify saved copy").click();
  await tick();
  assert.equal(env.reservations.length, 4);
  assert.deepEqual(lastCheck(env).workflow_ref, { workflow_id: copy.workflow_id, revision: revision(4), scope: "project" });
});

const approve = "Allow extra permissions and start";
const share = host => host.querySelector(".workflow-share").querySelector("input");
const noShare = host => host.querySelector(".workflow-share").querySelectorAll("input")[1];
async function chooseSharing(host, value) {
  const input = value ? share(host) : noShare(host);
  assert.equal(input.disabled, false);
  input.checked = true;
  input.onchange();
  await tick();
}
const instructions = host => host.querySelector(".workflow-permission-nodes").querySelectorAll("select");
const lastCheck = env => {
  const { include_budget, ...launchFields } = env.calls.filter(item => item.method === "workflow_preflight").at(-1).params;
  assert.equal(include_budget, true);
  return launchFields;
};
function typeTask(host, message = key) {
  const input = host.querySelector("textarea");
  input.value = message;
  input.oninput();
}

const sharingEntries = storage => [...storage].filter(([k]) => k.startsWith("starscode.workflow-sharing."));

test("strict acceptance is confirmed for this launch only, outside sharing, preflight and saved templates", async ctx => {
  const store = presetStore(ctx);
  const strict = host => host.querySelector(".workflow-strict-acceptance").querySelector("input");
  const fresh = await catalog();
  const { env, host, enter, button } = fresh;
  enter("Verify this delivery");
  assert.equal(strict(host).checked, false);
  strict(host).checked = true;
  button(run).click();
  await tick();
  assert.equal(strict(host).disabled, true);
  assert.match(host.querySelector(".workflow-permission-confirm").textContent, /Strict acceptance is on/);
  assert.ok(env.writes.every(w => !JSON.stringify(w.params).includes("strict_acceptance")));
  assert.equal("strict_acceptance" in lastCheck(env), false);
  await confirmLaunch(button);
  const launch = env.writes.at(-1).params.params;
  assert.equal(launch.strict_acceptance, true);
  assert.equal(launch.share_task_reports, true);
  const manual = await catalog(env, null);
  const { starts, form } = manual;
  starts.inline(launch.workflow_ref, form, workspace);
  await tick();
  assert.equal(strict(form).checked, false);
  await chooseSharing(form, false);
  typeTask(form);
  const before = env.calls.length;
  strict(form).checked = true;
  strict(form).onchange();
  assert.equal(env.calls.length, before);
  launchButton(form).click();
  await tick();
  assert.deepEqual(env.writes.at(-1).params.params, {
    ...lastCheck(env), input: key, strict_acceptance: true, accepted_permission_digest: revision(777),
  });
  assert.equal("strict_acceptance" in lastCheck(env), false);
  assert.deepEqual(sharingEntries(store).map(([, value]) => value), ["off"]);
});

test("sharing choices persist in both directions only after success, across launch forms without granting permissions", async ctx => {
  const store = presetStore(ctx);
  const { env, saved } = await installed();
  env.driver = () => "codex";
  const ref = { scope: saved.scope, workflow_id: saved.workflow.workflow_id, revision: saved.revision };
  const manual = await catalog(env, null);
  manual.starts.inline(ref, manual.form, workspace);
  await tick();
  assert.equal(share(manual.form).checked, false);
  assert.equal(noShare(manual.form).checked, false);
  assert.match(manual.form.textContent, /Off if unselected.*Star preview.*codex\/code.*findings/);
  assert.match(manual.form.textContent, /codex\/code.*As the star, this model may write files directly/);
  typeTask(manual.form, "Private task");
  await chooseSharing(manual.form, true);
  launchButton(manual.form).click();
  await tick();
  const panel = manual.form.querySelector(".workflow-permission-confirm");
  assert.deepEqual(sharingEntries(store), []);
  panel.querySelector(".primary").click();
  await tick();
  const [[key, value]] = sharingEntries(store);
  assert.match(key, /^starscode\.workflow-sharing\.[a-f0-9]{64}$/);
  assert.equal(value, "on");
  const preset = await catalog(env);
  assert.equal(share(preset.host).checked, true);
  assert.equal(lastCheck(env).share_task_reports, true);
  preset.enter("Check again");
  preset.button(startTask).click();
  await tick();
  assert.ok(preset.button(approve));
  preset.button("Cancel").click();
  await tick();
  await chooseSharing(preset.host, false);
  preset.button(startTask).click();
  await tick();
  assert.deepEqual(sharingEntries(store), [[key, "on"]]);
  preset.button(approve).click();
  await tick();
  assert.deepEqual(sharingEntries(store), [[key, "off"]]);
  assert.deepEqual(env.writes.map(w => !!w.params.params.share_task_reports), [true, false]);
  const next = await catalog(env, null);
  next.starts.inline(ref, next.form, workspace);
  await tick();
  assert.equal(noShare(next.form).checked, true);
  assert.match(next.form.textContent, /Last choice prefilled/);
  env.connection = "another endpoint";
  next.starts.inline(ref, next.form, workspace);
  await tick();
  assert.equal(noShare(next.form).checked, false);
  assert.equal(share(next.form).checked, false);
  assert.match(next.form.textContent, /Scope changed/);
  typeTask(next.form);
  assert.equal(launchButton(next.form).disabled, true);
});

test("workflow sharing clears a prefill if the automatic preview and pinned recipient differ", async ctx => {
  const store = presetStore(ctx);
  const { env, saved } = await installed();
  saved.workflow.limits.max_total_attempts++;
  const ref = { scope: saved.scope, workflow_id: saved.workflow.workflow_id, revision: saved.revision };
  const first = await catalog(env, null);
  first.starts.inline(ref, first.form, workspace);
  await tick();
  assert.equal(lastCheck(env).review_sharing, true);
  assert.equal(lastCheck(env).permission_intents, undefined);
  assert.match(first.form.textContent, /Automatic selection.*Codex or Claude Code.*write files directly/);
  await chooseSharing(first.form, true);
  typeTask(first.form);
  launchButton(first.form).click();
  await tick();
  assert.equal(sharingEntries(store)[0][1], "on");

  const next = await catalog(env, null);
  const checked = [];
  env.preflight = (params, graph) => {
    checked.push(!!params.share_task_reports);
    const result = checkedPlan(env, params, graph);
    if (checked.length > 1) {
      result.permission_plan.share_scope = revision(123);
      result.permission_plan.nodes[0].model = "b/backup";
    }
    return result;
  };
  next.starts.inline(ref, next.form, workspace);
  await tick();
  typeTask(next.form);
  assert.deepEqual(checked, [false, true, false]);
  assert.match(next.form.textContent, /Scope changed.*Star preview.*b\/backup/);
  assert.equal(share(next.form).checked, false);
  assert.equal(noShare(next.form).checked, false);
  assert.equal(launchButton(next.form).disabled, true);
  assert.equal(env.reservations.length, 1);
});

test("new preset sharing defaults and cancelled, rejected or unresolved launches never save a choice", async ctx => {
  const store = presetStore(ctx);
  const fresh = await catalog();
  fresh.enter("New");
  fresh.button(run).click();
  await tick();
  assert.equal(share(fresh.host).checked, true);
  assert.equal(fresh.env.writes.length, 3);
  await confirmLaunch(fresh.button);
  assert.equal(fresh.env.writes.at(-1).params.params.share_task_reports, true);
  assert.deepEqual(sharingEntries(store), []);
  for (const outcome of ["cancel", "rejected", "unknown"]) {
    store.clear();
    const { env } = await installed();
    if (outcome === "cancel") env.driver = () => "codex";
    env.launch = (_, request_id) => {
      if (outcome === "rejected") throw { code: "permission_escalation", request_id };
      throw Error("disconnected");
    };
    const view = await catalog(env);
    await chooseSharing(view.host, true);
    view.enter(outcome);
    view.button(startTask).click();
    await tick();
    if (outcome === "cancel") {
      view.button("Cancel").click();
      await tick();
    }
    assert.equal(env.writes.length, outcome === "cancel" ? 0 : 1);
    assert.deepEqual(sharingEntries(store), []);
  }
});

test("five official nodes use one inline approval, cancel keeps all creations and the next run does not re-save", async () => {
  const env = setup();
  env.driver = () => "codex";
  env.catalog = ({ view }) => ({ view, basis: view, main: "codex/code", items: [
    { model: "codex/code", provider_id: "codex", driver: "codex", capabilities: { host_tasks: { state: "allowed" } } },
  ] });
  env.config = () => ({ state: "editable", provider: { id: "codex", driver: "codex" }, runtime_revision: revision(10), saved_revision: revision(10) });
  const { host, button, enter, followed } = await catalog(env, workflowPresets[3]);
  assert.equal(share(host).checked, true);
  const model = host.querySelector(".preset-form").querySelector("select");
  model.value = "codex/code";
  model.onchange();
  enter("Do not change the original templates");
  button(run).click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), [...Array(5).fill("profile_save"), "workflow_save"]);
  assert.equal(env.reservations.length, 6);
  const warning = host.querySelector(".workflow-permission-review").querySelectorAll(".workflow-start-warning");
  assert.equal(warning.length, 1);
  assert.match(warning[0].textContent, /codex\/code.*As the star, this model may write files directly/);
  assert.match(warning[0].textContent, /codex\/code.*Codex.*Code explorer, Code reviewer.*may write files/);
  assert.doesNotMatch(warning[0].textContent, /Feature developer|Test engineer|MCP/);
  assert.equal(host.querySelector("dialog"), undefined);
  assert.equal(document.activeElement, button("Cancel"));
  assert.match(host.querySelector(".workflow-permission-confirm").textContent, /Feature developer.*MCP.*Code reviewer.*Shell/);
  const stale = button(approve);
  button("Cancel").click();
  await tick();
  stale.click();
  assert.equal(env.writes.length, 6);
  assert.equal(host.querySelector("textarea").value, "Do not change the original templates");
  assert.equal(share(host).checked, false);
  assert.equal(noShare(host).checked, false);
  await chooseSharing(host, true);
  assert.ok(button(startTask));
  button(startTask).click();
  await tick();
  const allow = button(approve);
  allow.click();
  allow.click();
  await tick();
  assert.equal(env.writes.length, 7);
  assert.equal(env.reservations.length, 7);
  assert.deepEqual(followed, [ticket(88)]);
  const actual = env.writes.at(-1).params.params;
  assert.deepEqual(actual, { ...lastCheck(env), input: "Do not change the original templates", accepted_permission_digest: revision(777) });
  assert.equal(actual.main_model, "codex/code");
  assert.equal(env.writes[1].params.profile.role, "explore");
  assert.equal(env.writes[1].params.profile.mode, "plan");
  assert.deepEqual(env.writes[1].params.profile.permission_ceiling, []);
});

test("manual launch and preset reuse share only an approved digest and keep the warning until the user forgets it", async ctx => {
  const store = presetStore(ctx);
  const { env, saved } = await installed(3);
  env.driver = id => id === "findings" || id === "review" ? "claude" : "native";
  env.parentGrant = true;
  env.digest = revision(888);
  const original = structuredClone(saved);
  const { starts, form } = await catalog(env, null);
  const ref = { scope: saved.scope, workflow_id: saved.workflow.workflow_id, revision: saved.revision };
  const manual = async (folder = workspace) => { starts.inline(ref, form, folder); await tick(); typeTask(form); };
  await manual();
  assert.equal(share(form).checked, false);
  assert.equal("share_task_reports" in lastCheck(env), false);
  assert.deepEqual(instructions(form).map(node => node.value), ["execute", "prefer_read_only", "execute", "prefer_read_only", "execute"]);
  launchButton(form).click();
  await tick();
  const panel = form.querySelector(".workflow-permission-confirm");
  assert.ok(panel);
  assert.match(panel.textContent, /a\/default.*MCP/);
  panel.querySelector("input").checked = true;
  const stale = panel.querySelector(".primary");
  typeTask(form, "modified");
  typeTask(form);
  stale.click();
  await tick();
  assert.equal(env.reservations.length, 0);
  launchButton(form).click();
  await tick();
  const fresh = form.querySelector(".workflow-permission-confirm");
  fresh.querySelector("input").checked = true;
  fresh.querySelector(".primary").click();
  await tick();
  assert.equal(env.writes.length, 1);
  assert.equal(env.writes[0].params.params.accepted_permission_digest, env.digest);
  const memory = () => [...store].filter(([k]) => k.startsWith("starscode.workflow-permission."));
  assert.deepEqual(memory(), [["starscode.workflow-permission." + env.digest, env.digest]]);
  const reuse = await catalog(env, workflowPresets[3]);
  assert.ok(reuse.button("Forget permissions for this chain"));
  assert.match(reuse.host.querySelector(".workflow-permission-review").textContent, /claude\/code.*Code explorer, Code reviewer/);
  reuse.enter("Second");
  reuse.button(startTask).click();
  await tick();
  assert.equal(reuse.button(approve), undefined);
  assert.deepEqual(env.writes.map(w => w.method), ["workflow_start", "workflow_start"]);
  assert.deepEqual(saved, original);
  env.digest = revision(889);
  const other = await catalog(env, workflowPresets[3]);
  other.enter("Changed plan");
  other.button(startTask).click();
  await tick();
  assert.ok(other.button(approve));
  other.button("Cancel").click();
  await tick();
  env.digest = revision(888);
  const next = await catalog(env, workflowPresets[3]);
  next.button("Forget permissions for this chain").click();
  assert.deepEqual(memory(), []);
  next.enter("Third");
  next.button(startTask).click();
  await tick();
  assert.ok(next.button(approve));
  assert.equal(env.reservations.length, 2);
  next.button("Cancel").click();
  await tick();
});

test("strict coordinator and revoked permissions survive rechecks, model changes and draft restoration", async ctx => {
  presetStore(ctx);
  const { env, saved } = await installed();
  env.driver = () => "codex";
  const { form, starts } = await catalog(env, null);
  const ref = { scope: saved.scope, workflow_id: saved.workflow.workflow_id, revision: saved.revision };
  starts.inline(ref, form, workspace);
  await tick();
  typeTask(form);
  const [star] = instructions(form);
  star.value = "strict_read_only";
  star.onchange();
  await tick();
  assert.equal(lastCheck(env).permission_intents[0].intent, "strict_read_only");
  assert.match(form.textContent, /strict_plan_unsupported/);
  assert.equal(launchButton(form).disabled, true);
  assert.equal(share(form).disabled, true);
  share(form).checked = true;
  share(form).onchange();
  await tick();
  assert.equal(lastCheck(env).share_task_reports, undefined);
  assert.equal(launchButton(form).disabled, true);
  const reopened = await catalog(env);
  assert.equal(instructions(reopened.host)[0].value, "strict_read_only");
  const model = reopened.host.querySelector(".preset-form").querySelector("select");
  model.value = "a/default";
  model.onchange();
  await tick();
  assert.equal(lastCheck(env).permission_intents[0].intent, "strict_read_only");
  assert.equal(lastCheck(env).main_model, "a/default");
  assert.equal(env.reservations.length, 0);
  const fresh = await catalog(setup(), workflowPresets[3]);
  const grant = fresh.host.querySelector(".preset-role").querySelectorAll("input").at(-1);
  grant.checked = true;
  grant.onchange();
  grant.checked = false;
  grant.onchange();
  assert.equal(instructions(fresh.host)[0].value, "template");
  fresh.button(confirm).click();
  await tick();
  assert.ok(!lastCheck(fresh.env).permission_intents.some(n => n.node_id === "coordinator"));
  assert.ok(fresh.env.writes.every(w => w.method !== "workflow_start"));
});

test("manual custom graphs use no inferred grants, allow sharing alone, and separate two nodes using one role", async () => {
  const { env, saved } = await installed();
  const graph = saved.workflow;
  graph.nodes.push({ ...structuredClone(graph.nodes[1]), node_id: "independent" });
  graph.edges.push({ ...structuredClone(graph.edges[0]), edge_id: "extra", to: "independent" });
  const { form, starts } = await catalog(env, null);
  const ref = { scope: saved.scope, workflow_id: graph.workflow_id, revision: saved.revision };
  starts.inline(ref, form, workspace);
  await tick();
  assert.equal(lastCheck(env).permission_intents, undefined);
  assert.equal(lastCheck(env).share_task_reports, undefined);
  assert.match(form.querySelector(".workflow-permission-review").textContent, /Automatic selection may pick another candidate.*Codex or Claude Code as the star may write files directly/);
  share(form).checked = true;
  share(form).onchange();
  await tick();
  assert.match(form.querySelector(".workflow-permissions").textContent, /independent/);
  assert.equal(form.querySelector(".workflow-permission-review").querySelector(".workflow-start-warning"), undefined);
  typeTask(form);
  launchButton(form).click();
  await tick();
  assert.deepEqual(env.writes[0].params.params, { ...lastCheck(env), input: key, accepted_permission_digest: revision(777) });
  starts.inline(ref, form, workspace);
  await tick();
  const [, first, second] = instructions(form);
  first.value = "prefer_read_only";
  first.onchange();
  second.value = "strict_read_only";
  second.onchange();
  await tick();
  assert.deepEqual(lastCheck(env).permission_intents, [{ node_id: "findings", intent: "prefer_read_only" },
    { node_id: "independent", intent: "strict_read_only" }]);
  assert.equal(lastCheck(env).share_task_reports, undefined);
  assert.equal(env.reservations.length, 1);
});

test("an already authorized model still warns once with the two distinct node IDs, without confirming again", async () => {
  const { env, saved } = await installed(1);
  const [star, first, second] = saved.workflow.nodes;
  second.profile_ref = first.profile_ref;
  for (const node of [star, first]) {
    const { profile } = env.files.get(node.profile_ref.profile_id);
    profile.mode = "agent";
    profile.role = "general";
    profile.permission_ceiling = ["file_write", "mcp", "shell", ...(node === star ? ["task"] : [])];
  }
  env.driver = () => "codex";
  const { starts, form } = await catalog(env, null);
  starts.inline({ scope: saved.scope, workflow_id: saved.workflow.workflow_id, revision: saved.revision }, form, workspace);
  await tick();
  for (const select of instructions(form).slice(1)) {
    select.value = "prefer_read_only";
    select.onchange();
  }
  await tick();
  const warnings = form.querySelector(".workflow-permission-review").querySelectorAll(".workflow-start-warning");
  assert.equal(warnings.length, 1);
  assert.match(warnings[0].textContent, /Code explorer \(findings\), Code explorer \(review\).*may write files/);
  typeTask(form);
  assert.equal(launchButton(form).disabled, true);
  await chooseSharing(form, false);
  launchButton(form).click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), ["workflow_start"]);
  assert.equal(lastCheck(env).share_task_reports, undefined);
  assert.equal(lastCheck(env).accepted_permission_digest, undefined);
  assert.deepEqual(env.writes[0].params.params, { ...lastCheck(env), input: key, accepted_permission_digest: revision(777) });
});

test("a recovered first star candidate cannot replace the displayed report recipient on the same click", async () => {
  const { env, saved } = await installed();
  const star = env.files.get(saved.workflow.nodes[0].profile_ref.profile_id).profile;
  star.binding = { driver: "native", model: "a/primary" };
  star.fallbacks = [{ driver: "native", model: "b/backup" }];
  const original = structuredClone(star);
  let recovered = false;
  env.preflight = (params, graph) => {
    const result = checkedPlan(env, params, graph);
    result.permission_plan.nodes[0].model = recovered ? star.binding.model : star.fallbacks[0].model;
    result.permission_plan.share_scope = revision(recovered ? 103 : 102);
    result.permission_plan.digest = revision(recovered ? 12 : params.share_task_reports ? 11 : 10);
    return result;
  };
  const { host, enter, button, followed } = await catalog(env);
  enter(key);
  share(host).checked = true;
  share(host).onchange();
  await tick();
  const review = host.querySelector(".workflow-permission-review");
  assert.match(review.textContent, /Recipient star.*b\/backup/);
  const checks = () => env.calls.filter(item => item.method === "workflow_preflight").length;
  const before = checks();
  recovered = true;
  button(startTask).click();
  await tick();
  assert.equal(checks(), before + 2);
  assert.equal(env.reservations.length, 0);
  assert.equal(env.writes.length, 0);
  assert.deepEqual(followed, []);
  assert.match(review.textContent, /Star preview.*a\/primary/);
  assert.doesNotMatch(review.textContent, /b\/backup/);
  assert.equal(host.querySelector("textarea").value, key);
  assert.match(host.textContent, /Scope changed. Choose again/);
  assert.equal(share(host).checked, false);
  assert.equal(noShare(host).checked, false);
  assert.equal(button(startTask).disabled, true);
  assert.equal(button(approve), undefined);
  button(startTask).onclick({ detail: 2 });
  await tick();
  assert.equal(checks(), before + 2);
  assert.equal(env.reservations.length, 0);
  await chooseSharing(host, true);
  assert.match(review.textContent, /Recipient star.*a\/primary/);
  button(startTask).click();
  await tick();
  assert.equal(checks(), before + 4);
  assert.deepEqual(env.writes.map(w => w.method), ["workflow_start"]);
  assert.equal(lastCheck(env).main_model, undefined);
  assert.equal(lastCheck(env).share_task_reports, true);
  assert.deepEqual(env.writes[0].params.params, { ...lastCheck(env), input: key, accepted_permission_digest: revision(12) });
  assert.deepEqual(star, original);
});

test("a preset stops on a changed read-only guarantee before either a direct launch or an extra grant", async () => {
  for (const extra of [false, true]) {
    const { env, saved } = await installed();
    if (!extra) {
      for (const node of saved.workflow.nodes) {
        const { profile } = env.files.get(node.profile_ref.profile_id);
        profile.mode = "agent";
        profile.role = "general";
        profile.permission_ceiling = ["file_write", "mcp", "shell", ...(node.kind === "star" ? ["task"] : [])];
      }
    }
    const { host, enter, button } = await catalog(env);
    const planet = instructions(host)[1];
    planet.value = "prefer_read_only";
    planet.onchange();
    enter(key);
    await tick();
    await chooseSharing(host, false);
    assert.equal(lastCheck(env).share_task_reports, undefined);
    assert.doesNotMatch(host.textContent, /may write files/);
    env.driver = id => extra || id === "findings" ? "claude" : "native";
    env.digest = revision(999);
    button(startTask).click();
    await tick();
    assert.equal(env.reservations.length, 0);
    assert.equal(button(approve), undefined);
    assert.match(host.querySelector(".workflow-permission-review").textContent, /claude\/code.*may write files.*start again/);
    assert.equal(button(startTask).disabled, true);
    assert.equal(noShare(host).checked, false);
    await chooseSharing(host, false);
    button(startTask).click();
    await tick();
    if (extra) {
      assert.equal(env.reservations.length, 0);
      button(approve).click();
      await tick();
    }
    assert.deepEqual(env.writes.map(w => w.method), ["workflow_start"]);
    assert.equal(lastCheck(env).share_task_reports, undefined);
    assert.deepEqual(env.writes[0].params.params, { ...lastCheck(env), input: key, accepted_permission_digest: env.digest });
  }
});

test("a pending preset preview cannot authorize the recheck or replace it when it arrives late", async () => {
  const { env } = await installed();
  const { host, enter, button } = await catalog(env);
  enter(key);
  const pending = Promise.withResolvers();
  let old;
  env.preflight = (params, graph) => {
    const report = checkedPlan(env, params, graph);
    if (old) return report;
    old = report;
    old.permission_plan.nodes[0].model = "b/old";
    old.permission_plan.digest = revision(10);
    return pending.promise;
  };
  share(host).checked = true;
  share(host).onchange();
  button(startTask).click();
  await tick();
  assert.equal(env.reservations.length, 0);
  assert.match(host.textContent, /Recipient star.*a\/default.*start again/);
  pending.resolve(old);
  await tick();
  assert.doesNotMatch(host.textContent, /b\/old/);
  assert.equal(env.reservations.length, 0);
  button(startTask).click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), ["workflow_start"]);
  assert.equal(env.writes[0].params.params.accepted_permission_digest, revision(777));
});

test("ephemeral approvals stay in the current window and an unknown start remains locked after approval", async ctx => {
  const store = presetStore(ctx);
  const { env, saved } = await installed();
  store.clear();
  env.ack.mode = "ephemeral";
  env.driver = () => "codex";
  const ref = { scope: saved.scope, workflow_id: saved.workflow.workflow_id, revision: saved.revision };
  const { starts, form } = await catalog(env, null);
  const load = async () => { starts.inline(ref, form, workspace); await tick(); typeTask(form); };
  await load();
  launchButton(form).click();
  await tick();
  const confirm = form.querySelector(".workflow-permission-confirm");
  assert.match(confirm.textContent, /in this window/);
  confirm.querySelector("input").checked = true;
  confirm.querySelector(".primary").click();
  await tick();
  assert.equal(env.writes.length, 1);
  await load();
  assert.match(form.querySelector(".workflow-permission-review").textContent, /Forget permissions/);
  env.launch = () => { throw new Error("disconnected"); };
  launchButton(form).click();
  await tick();
  assert.equal(env.writes.length, 2);
  assert.equal(starts.direct.locked(starts.direct.draftFor(workspace, ref)), true);
  starts.inline(ref, form, workspace);
  await tick();
  assert.equal(launchButton(form).disabled, true);
  assert.equal(env.reservations.length, 2);
  assert.deepEqual([...store], []);
  const next = await catalog(env, null);
  next.starts.inline(ref, next.form, workspace);
  await tick();
  assert.doesNotMatch(next.form.querySelector(".workflow-permission-review").textContent, /Forget permissions/);
});

test("a matching title and origin cannot adapt a hand-written plan or grant permission to an unrelated graph", async () => {
  const { env, saved, draft } = await installed();
  const profile = env.files.get(draft.roles[1].draft.profile_id).profile;
  profile.initial_prompt = "Keep my hand-written read-only instructions";
  const { starts, form } = await catalog(env, null);
  const ref = { scope: saved.scope, workflow_id: saved.workflow.workflow_id, revision: saved.revision };
  starts.inline(ref, form, workspace);
  await tick();
  assert.equal(instructions(form)[1].value, "strict_read_only");
  assert.deepEqual(lastCheck(env).permission_intents[1], { node_id: "findings", intent: "strict_read_only" });
  profile.initial_prompt = draft.roles[1].draft.initial_prompt;
  saved.workflow.limits.max_total_attempts++;
  starts.inline(ref, form, workspace);
  await tick();
  assert.equal(lastCheck(env).permission_intents, undefined);
  assert.equal(share(form).checked, false);
  assert.equal(env.reservations.length, 0);
  typeTask(form);
  await chooseSharing(form, false);
  launchButton(form).click();
  await tick();
  assert.deepEqual(env.writes.map(w => w.method), ["workflow_start"]);
  assert.equal(lastCheck(env).review_sharing, true);
  assert.deepEqual(env.writes[0].params.params, { ...lastCheck(env), input: key, accepted_permission_digest: revision(777) });
});

test("strict, disabled MCP, approval and worktree failures never prompt, reserve a start ticket or retry on their own", async () => {
  for (const reason of ["strict_plan_unsupported", "permission_unsupported", "official_permission_unavailable",
    "approval_unavailable", "worktree_invalid_repository"]) {
    const { env } = await installed();
    env.preflight = ({ workflow_ref }, graph) => ({ workflow_ref, basis: "running",
      nodes: graph.nodes.map(({ node_id }) => ({ node_id, state: "blocked", reason })) });
    const { host, enter, button } = await catalog(env);
    enter(key);
    assert.equal(button(startTask).disabled, true);
    button(startTask).onclick();
    await tick();
    assert.equal(host.querySelector(".workflow-permission-confirm"), undefined);
    assert.equal(env.reservations.length, 0);
    assert.equal(env.calls.filter(c => c.method === "workflow_preflight").length, 1);
  }
});

test("fixed official profiles and a later candidate reach Core without relaxing normal role validation", async () => {
  const { bindingProblem } = await source("profile-bindings");
  for (const fallback of [false, true]) {
    const { env, draft } = await installed();
    env.driver = () => "claude";
    env.catalog = ({ view }) => ({ view, basis: view, main: "claude/code", items: [
      { model: "claude/code", provider_id: "claude", driver: "claude", capabilities: { host_tasks: { state: "allowed" } } },
    ] });
    env.config = () => ({ state: "editable", provider: { id: "claude", driver: "claude" }, runtime_revision: revision(1), saved_revision: revision(1) });
    for (const role of draft.roles) {
      const profile = env.files.get(role.draft.profile_id).profile;
      const choice = { driver: "claude", model: "claude/code" };
      profile.binding = fallback ? { driver: "codex", model: "inactive/gpt" } : choice;
      if (fallback) profile.fallbacks = [choice];
      assert.ok(bindingProblem(profile, env.ack, "claude"));
    }
    const { button, enter, host } = await catalog(env);
    enter(key);
    button(startTask).click();
    await tick();
    assert.match(host.querySelector(".workflow-permission-review").textContent, /claude\/code.*Claude Code/);
    assert.equal(env.reservations.length, 0);
    button(approve).click();
    await tick();
    assert.deepEqual(env.writes.map(w => w.method), ["workflow_start"]);
    assert.equal(env.writes[0].params.params.accepted_permission_digest, revision(777));
  }
});

async function oldBudget() {
  const env = setup();
  const draft = plan(3);
  draft.scope = "global";
  const saved = (await env.save(draft)).result.saved;
  const graph = saved.workflow;
  graph.limits = { default_node_retries: 0, max_reworks_per_edge: 1, max_total_attempts: 64 };
  for (const node of graph.nodes) if (node.kind === "planet") node.max_retries = 0;
  for (const edge of graph.edges) if (edge.kind === "rework") edge.max_reworks = 1;
  Object.assign(graph.nodes[2], { max_retries: 5, model: "p/custom", layout: { x: 11, y: 13 } });
  env.calls.length = env.reservations.length = env.writes.length = 0;
  return { env, draft, saved, graph };
}

test("a lost budget receipt is checkable without its upgrade offer or catalog row, only from the original project with access", async ctx => {
  presetStore(ctx);
  const { env, draft, saved } = await oldBudget();
  env.reply = () => null;
  const first = await catalog(env, draft.template);
  first.button("Update budget…").click();
  await tick();
  first.button("Confirm budget update").click();
  await tick();
  assert.equal(env.writes.length, 1);
  assert.equal(env.writes[0].params.expected_revision, saved.revision);
  const current = await catalog(env, null);
  const stale = current.button("Check original receipt");
  assert.ok(stale);
  assert.ok(current.panel.textContent.includes(saved.revision));
  env.session.workspace = "project-B";
  env.session.generation++;
  current.ui.update();
  stale.click();
  await tick();
  env.session.workspace = workspace;
  env.session.generation++;
  env.ack.capabilities = ["core"];
  current.ui.update();
  stale.click();
  await tick();
  assert.ok(!env.calls.some(row => row.method === "get_command_receipt"));
  env.files.clear();
  env.ack.capabilities = [...capabilities];
  current.ui.update();
  await tick();
  const done = env.receipt;
  env.receipt = params => {
    const result = done(params);
    const frame = JSON.parse(result.reply);
    frame.value.workflow_write.scope = "project";
    return { state: "done", reply: JSON.stringify(frame) };
  };
  current.button("Check original receipt").click();
  await tick();
  assert.ok(current.retainedEdits().find(item => item.ticket === ticket(1)).locked);
  env.receipt = done;
  const start = env.calls.length;
  current.button("Check original receipt").click();
  await tick();
  assert.deepEqual(env.calls.slice(start, start + 2), [
    { method: "get_command_receipt", params: { method: "workflow_save", origin_instance: env.ack.instance_id, request_id: ticket(1) } },
    { method: "workflow_get", params: { workspace, scope: saved.scope, workflow_id: saved.workflow.workflow_id } },
  ]);
  assert.ok(!current.retainedEdits().some(item => item.ticket));
  assert.equal(env.writes.length, 1);
  assert.equal(env.reservations.length, 1);
});

test("old preset budgets require review and an exact revision, preserving custom limits, models and layout", async () => {
  const { env, draft, saved, graph } = await oldBudget();
  const before = structuredClone(graph);
  const { button, host } = await catalog(env, draft.template);
  assert.match(host.textContent, /Updated preset budget available.*Retries 2.*Reworks 2–4.*Total 128/);
  button("Update budget…").click();
  await tick();
  assert.equal(env.reservations.length, 0);
  assert.deepEqual(graph, before);
  button("Confirm budget update").click();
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

test("a selected official model reaches workflow preflight with default or explicit execution roles", async () => {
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
  assert.equal(button(run).disabled, false);
  const plan = select("Permission preset");
  plan.value = "official";
  plan.onchange();
  assert.equal(button(run).disabled, false);
  assert.match(host.textContent, /Local permission check/);
  plan.value = "defaults";
  plan.onchange();
  assert.equal(button(run).disabled, false);
  assert.deepEqual(instructions(host).map(item => item.value), ["prefer_read_only", "prefer_read_only"]);
  assert.equal(env.reservations.length, 0);
});

test("official CLI permissions use new executable roles and do not elevate saved explorer profiles", async () => {
  const env = setup();
  const explorer = plan().roles[1].draft;
  env.files.set(explorer.profile_id, { scope: "global", revision: revision(6), profile: explorer });
  const { host, button } = await catalog(env);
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
  const { enter, button, followed } = await catalog(env);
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
  const { host, button, enter } = await catalog(env);
  assert.equal(button(startTask), undefined);
  const choose = host.querySelector(".preset-match").querySelector("select");
  choose.value = "1";
  choose.onchange();
  assert.equal(button(startTask), undefined);
  host.querySelector(".preset-match").querySelector("button").click();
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
  await confirmLaunch(button);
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
  assert.match(overview, /Read-only.*Delegate subtasks.*All four denied/);
  assert.doesNotMatch(overview, /Commands|Shell|[Ww]rite files|File writes|MCP/);
  enter(key);
  button(run).click();
  await tick();
  await confirmLaunch(button);
  assert.deepEqual(env.writes.map(w => w.method), ["workflow_save", "workflow_start"]);
  assert.deepEqual(star.permission_ceiling, ["task", "file_write", "shell"]);
  assert.deepEqual(explorer.permission_ceiling, ["file_write", "shell", "mcp"]);
});

test("a planet cannot advertise commands beyond its coordinator's file-only ceiling", async () => {
  const env = setup();
  const writer = plan(5).roles[2].draft;
  writer.permission_ceiling.push("shell");
  env.files.set(writer.profile_id, { scope: "global", revision: revision(23), profile: writer });
  const { host, button } = await catalog(env, workflowPresets[5]);
  const role = host.querySelectorAll(".preset-role")[2];
  const pick = role.querySelector("select");
  pick.value = "0";
  pick.onchange();
  assert.match(role.querySelector(".profile-description").textContent, /Shell/);
  const overview = host.querySelector(".preset-overview").textContent;
  assert.match(overview, /File writes.*Write files.*Native star delegates to authorized planets and cannot write files/);
  assert.doesNotMatch(overview, /star can also write files/);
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
    const { button, enter, host, starts, panel, form } = await catalog(env);
    enter(key);
    button(startTask).click();
    await tick();
    assert.equal(env.writes.length, 1);
    assert.ok(host.textContent.includes(ticket(1)));
    host.querySelector(".preset-close").click();
    assert.equal(host.hidden, true);
    const ref = env.writes[0].params.params.workflow_ref;
    starts.mount({ workspace, ref, saved, current: () => true, effective: async () => saved }, panel, () => 0,
      () => { panel.parentElement.dataset.view = "console"; });
    panel.querySelector(".primary").click();
    await tick();
    assert.equal(panel.parentElement.dataset.view, "console");
    assert.equal(panel.querySelector("dialog"), undefined);
    assert.equal(form.querySelector("textarea").value, key);
    assert.equal(launchButton(form).disabled, true);
    launchButton(form).onclick({ detail: 1 });
    assert.equal(env.reservations.length, 1);
  }
});

test("verified and late launch success reset the original sharing choice and preflight in either reopened form", async () => {
  for (const preset of [false, true]) for (const verify of [false, true]) {
    const { env, saved } = await installed();
    const { starts, form, host, choose, button, followed } = await catalog(env, null);
    const ref = { scope: saved.scope, workflow_id: saved.workflow.workflow_id, revision: saved.revision };
    const draft = starts.direct.draftFor(workspace, ref);
    const pending = Promise.withResolvers();
    env.launch = () => pending.promise;
    starts.inline(ref, form, workspace);
    await tick();
    const star = instructions(form)[0];
    star.value = "strict_read_only";
    star.onchange();
    await tick();
    await chooseSharing(form, true);
    typeTask(form, "Original task");
    await tick();
    launchButton(form).click();
    await tick();
    assert.equal(env.writes.length, 1);
    assert.equal(env.writes[0].params.params.share_task_reports, true);
    assert.equal(env.writes[0].params.params.permission_intents[0].intent, "strict_read_only");
    if (verify) {
      pending.reject(Error("disconnected"));
      await tick();
    }
    starts.reset();
    if (preset) await choose();
    else starts.inline(ref, form, workspace);
    await tick();
    const view = preset ? host : form;
    const start = () => preset ? button(startTask) : launchButton(form);
    assert.equal(view.querySelector("textarea").value, "Original task");
    assert.equal(share(view).checked, true);
    assert.equal(instructions(view)[0].value, "strict_read_only");
    assert.equal(start().disabled, true);
    const result = { tree_id: ticket(70), run_id: ticket(71) };
    const recheck = Promise.withResolvers();
    env.digest = revision(778);
    env.preflight = async (params, graph) => {
      await recheck.promise;
      return checkedPlan(env, params, graph);
    };
    if (verify) {
      const request_id = env.writes[0].ticket;
      const original = { method: "workflow_start", request_id, origin_instance: env.ack.instance_id };
      starts.records.click();
      const dialog = document.body.querySelector("dialog:modal");
      const check = () => dialog.querySelectorAll("button").find(b => b.textContent === "Check original receipt").click();
      env.receipt = () => ({ state: "unknown" });
      check();
      await tick();
      assert.equal(starts.direct.locked(draft), true);
      assert.equal(share(view).checked, true);
      env.receipt = () => ({ state: "done", reply: JSON.stringify({ kind: "result", request_id, value: result }) });
      check();
      await tick();
      assert.deepEqual(env.calls.filter(c => c.method === "get_command_receipt").map(c => c.params), [original, original]);
      dialog.close();
    } else {
      pending.resolve(result);
      await tick();
    }
    assert.equal(starts.direct.locked(draft), false);
    assert.equal(draft.permissions, undefined);
    assert.equal(draft.receipts[0].tree_id, result.tree_id);
    assert.equal(view.querySelector("textarea").value, "");
    assert.equal(share(view).checked, false);
    assert.equal(instructions(view)[0].value, "prefer_read_only");
    assert.doesNotMatch(view.querySelector(".workflow-permission-review").textContent, /Recipient star/);
    assert.equal(lastCheck(env).share_task_reports, undefined);
    assert.equal(lastCheck(env).permission_intents[0].intent, "prefer_read_only");
    typeTask(view, "Next task");
    if (!preset) assert.equal(start().disabled, true);
    recheck.resolve();
    await tick();
    assert.equal(env.reservations.length, 1);
    assert.deepEqual(followed, []);
    delete env.launch;
    start().click();
    await tick();
    assert.deepEqual(env.writes.map(w => w.method), ["workflow_start", "workflow_start"]);
    assert.equal(lastCheck(env).share_task_reports, undefined);
    assert.deepEqual(env.writes[1].params.params, { ...lastCheck(env), input: "Next task", accepted_permission_digest: env.digest });
    assert.deepEqual(followed, [ticket(88)]);
  }
});

test("checking the original launch receipt leaves a later edit intact and editable in the preset even after editing back", async () => {
  const { env, saved } = await installed();
  const { starts, form, host, choose, followed } = await catalog(env, null);
  const ref = { scope: saved.scope, workflow_id: saved.workflow.workflow_id, revision: saved.revision };
  starts.inline(ref, form, workspace);
  await tick();
  const pending = Promise.withResolvers();
  env.launch = () => pending.promise;
  typeTask(form);
  launchButton(form).click();
  await tick();
  typeTask(form, "Later task");
  typeTask(form);
  pending.reject(Error("disconnected"));
  await tick();
  const draft = starts.direct.draftFor(workspace, ref);
  assert.equal(starts.direct.locked(draft), true);
  assert.notEqual(draft.local.read().generation, draft.local.read().receiptGeneration);
  starts.reset();
  await choose();
  assert.equal(host.querySelector("textarea").readOnly, true);
  env.receipt = ({ request_id }) => ({ state: "done", reply: JSON.stringify({ kind: "result", request_id,
    value: { tree_id: ticket(70), run_id: ticket(71) } }) });
  starts.records.click();
  const dialog = document.body.querySelector("dialog:modal");
  dialog.querySelectorAll("button").find(b => b.textContent === "Check original receipt").click();
  await tick();
  dialog.close();
  assert.equal(starts.direct.locked(draft), false);
  assert.equal(host.querySelector("textarea").value, key);
  assert.equal(host.querySelector("textarea").readOnly, false);
  assert.equal(draft.local.read().raw.input, key);
  assert.equal(draft.local.read().receipt, undefined);
  assert.equal(env.writes.length, 1);
  assert.deepEqual(followed, []);
});

test("editing back during the first preflight keeps the draft without launching the newly saved chain", async () => {
  const { env, button, enter, host } = await catalog();
  enter(key);
  env.preflight = (params, graph) => {
    enter("changed");
    enter(key);
    return checkedPlan(env, params, graph);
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
    await confirmLaunch(button);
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
      const { button, enter, followed } = await catalog(env);
      enter(key);
      button(existing ? startTask : run).click();
      await tick();
      if (!existing) await confirmLaunch(button);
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
    if (drift.endsWith("after preflight")) env.preflight = (params, graph) => {
      changed = true;
      return checkedPlan(env, params, graph);
    };
    else changed = drift !== "none";
    button(run).click();
    await tick();
    if (drift === "none" || drift.endsWith("after preflight")) await confirmLaunch(button);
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
  for (const change of ["edit", "switch", "both", "reenter"]) {
    const { env, saved } = await installed();
    const { host, starts, ui, button, enter, started, followed } = await catalog(env);
    const launch = Promise.withResolvers();
    env.launch = () => launch.promise;
    enter(key);
    button(startTask).click();
    await tick();
    assert.equal(env.writes.length, 1);
    host.querySelector(".preset-close").click();
    assert.equal(host.hidden, false);
    if (change === "edit" || change === "both") { enter("edited"); enter(key); }
    if (change === "reenter") ui.refresh();
    if (change === "switch" || change === "both") {
      env.session.workspace = "B";
      env.session.generation++;
      ui.update();
      assert.ok(!host.textContent.includes(saved.revision));
    }
    launch.resolve({ tree_id: ticket(90), run_id: ticket(91) });
    await tick();
    assert.deepEqual(followed, []);
    assert.deepEqual(env.session.marked, [ticket(90)]);
    const ref = env.writes[0].params.params.workflow_ref;
    assert.deepEqual(started, [{ workspace, treeId: ticket(90), ref }]);
    const draft = starts.direct.draftFor(workspace, ref);
    assert.equal(draft.input, change === "switch" || change === "reenter" ? "" : key);
    assert.deepEqual(draft.receipts.map(row => [row.tree_id, row.run_id, row.request_id]), [[ticket(90), ticket(91), ticket(1)]]);
    assert.equal(env.writes.length, 1);
  }
});

test("a manual launch preflights before sending and its missing receipt blocks preset launch", async () => {
  const { env, saved } = await installed();
  env.session.workspace = "D:/Projects/A";
  const { panel, button, ui, starts, host, directory, followed, form, choose } = await catalog(env, null);
  directory.querySelector(".stars-row").click();
  await tick();
  assert.equal(panel.parentElement.dataset.view, "console");
  assert.match(form.textContent, /Node preflight/);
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
  await tick();
  await choose();
  assert.equal(host.querySelector("textarea").value, key);
  assert.ok(host.textContent.includes(ticket(1)));
  assert.equal(button(startTask).disabled, true);
  button(startTask).onclick();
  await tick();
  assert.equal(env.writes.length, 1);
  assert.deepEqual(followed, []);
  host.querySelector(".preset-close").click();
  assert.equal(host.hidden, true);
  starts.inline(env.writes[0].params.params.workflow_ref, form, env.session.workspace);
  await tick();
  assert.equal(form.querySelector("textarea").value, key);
  assert.ok(form.textContent.includes(ticket(1)));
  assert.ok(launchButton(form).disabled);
  assert.equal(env.reservations.length, 1);
  const ref = env.writes[0].params.params.workflow_ref;
  starts.inline(ref, form, "other");
  await tick();
  const other = form.querySelector("textarea");
  assert.equal(other.value, "");
  other.value = "Other task";
  other.oninput();
  assert.equal(launchButton(form).disabled, false);
  assert.equal(starts.direct.locked(starts.direct.draftFor(env.session.workspace, ref)), true);
  assert.equal(starts.direct.locked(starts.direct.draftFor("other", ref)), false);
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
  const scope = host.querySelector(".preset-content").querySelector("select");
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
  env.preflight = (params, graph) => checkedPlan(env, params, graph);
  const { button, enter, starts } = await catalog(env);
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
    const { host, button } = await catalog(env);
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
  const { button, panel, starts, ui, enter, host, get, directory, choose } = await catalog(env);
  if (scope === "project") {
    const layer = host.querySelector(".preset-content").querySelector("select");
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
  host.querySelector(".preset-close").click();
  assert.equal(host.hidden, true);
  assert.equal(host.querySelector("textarea"), undefined);
  assert.equal([...starts.direct.locks.values()][0].request, ticket(3));
  if (scope === "project") {
    env.session.workspace = "D:\\Projects\\A\\";
    env.session.generation++;
    ui.update();
  }
  ui.refresh();
  await tick();
  assert.equal(starts.direct.writePending(env.session.workspace, saved), true);
  directory.querySelector(".stars-row").click();
  assert.equal(ui.selected, undefined);
  assert.equal(get("workflow-launch").querySelector("textarea"), undefined);
  assert.equal(env.reservations.length, 3);
  panel.parentElement.dataset.view = "chains";
  await choose();
  assert.ok(host.textContent.includes(ticket(3)));
  assert.equal(host.querySelector("textarea").value, key);
  assert.equal(button(retry), undefined);
  const accepted = env.receipt;
  env.receipt = () => ({ state: "pending" });
  button("Check original receipt").click();
  await tick();
  assert.equal(starts.direct.locks.size, 1);
  assert.match(host.textContent, /Outcome unknown/);
  assert.equal(button("Verified current files"), undefined);
  env.receipt = accepted;
  button("Check original receipt").click();
  await tick();
  assert.equal(starts.direct.locks.size, 0);
  assert.ok(button(retry));
  host.querySelector(".preset-close").click();
  assert.equal(host.hidden, true);
  await tick();
  assert.equal(starts.direct.writePending(env.session.workspace, saved), false);
  directory.querySelector(".stars-row").click();
  await tick();
  const checks = env.calls.filter(c => c.method === "workflow_preflight");
  assert.ok(checks.length > 0);
  assert.ok(checks.every(c => c.params.workflow_ref.revision === saved.revision));
  assert.equal(panel.parentElement.dataset.view, "console");
  assert.match(get("workflow-launch").textContent, /Node preflight/);
  assert.equal(env.reservations.length, 3);
  assert.equal(env.writes.length, 3);
}

test("suspended writes keep the original request across project changes, restricted reads and stale verification", async () => {
  for (const [n, kind, read, wrong] of [[1, "profile", "profiles", "workflows"],
    [3, "workflow", "workflows", "profiles"]]) {
    const { env, ui, host, starts, enter, button, choose } = await catalog();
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
    const staleRead = button("Check original receipt");
    host.querySelector(".preset-close").click();
    await tick();
    assert.equal(host.hidden, true);
    assert.equal(host.querySelector("textarea"), undefined);
    await choose();
    for (const [project, rights] of [["B", capabilities], [workspace, [wrong]]]) {
      change(project, rights);
      assert.equal(host.querySelector("textarea"), undefined);
      assert.ok(!host.textContent.includes(ticket(n)));
      assert.equal(button("Check original receipt"), undefined);
      const before = calls.length;
      staleRead.onclick();
      assert.equal(calls.length, before);
      assert.equal([...locks.values()][0].request, ticket(n));
    }
    change(workspace, [read]);
    assert.equal(host.querySelector("textarea"), undefined);
    assert.ok(host.textContent.includes(ticket(n)));
    const pending = Promise.withResolvers();
    env.get = (_, file) => pending.promise.then(() => file);
    button("Check original receipt").click();
    await tick();
    change("B", capabilities);
    change(workspace, capabilities);
    pending.resolve();
    await tick();
    assert.equal(button("Verified current files"), undefined);
    assert.equal(host.querySelector("textarea").value, key);
    assert.equal([...locks.values()][0].request, ticket(n));
    change(workspace, [read]);
    await tick();
    const before = calls.length;
    button("Check original receipt").click();
    await tick();
    const id = kind + "_id";
    assert.deepEqual(calls.slice(before), [
      { method: "get_command_receipt", params: { method: kind + "_save", origin_instance: ack.instance_id, request_id: ticket(n) } },
      { method: kind + "_get", params: { workspace, scope: "global", [id]: writes.at(-1).params[id] } },
    ]);
    assert.equal(locks.size, 0);
    change(workspace, capabilities);
    assert.equal(host.querySelector("textarea").value, key);
    assert.ok(button(retry));
    assert.equal(reservations.length, n);
    assert.equal(writes.length, n);
  }
});
