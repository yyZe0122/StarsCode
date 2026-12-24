import assert from "node:assert/strict";
import { test } from "node:test";
import { markup, source, starsDOM } from "./test-bundle.mjs";

const { protocolMajor: major, protocolMinor: minor } = await source("types");
const ack = { major, minor, mode: "ephemeral", instance_id: "1".repeat(32), capabilities: ["core", "workflows"] };
const method = "workflow_supplement";
const ticket = "a".repeat(32);
const tree = "b".repeat(32);
const other = "c".repeat(32);
const seq = "9007199254740993";
const params = { workspace: "/work", tree_id: tree, expected_state_seq: seq, input: "private requirement" };
const flush = () => new Promise(resolve => setImmediate(resolve));

function mock(invoke) {
  globalThis.window = { setTimeout, clearTimeout, __STARSCODE_SYSTEM_LANGUAGE__: "en", __TAURI_INTERNALS__: { invoke } };
}

test("supplement requires a single authorized exact request and a recognized empty receipt", async () => {
  const { workflow_supplement } = await source("bridge");
  const calls = [];
  let reply = () => null;
  mock(async (name, args) => {
    assert.equal(name, method);
    const payload = args.__TAURI_TO_IPC_KEY__();
    calls.push(payload);
    if (payload.prepare) return ticket;
    return reply(args);
  });
  const send = (p = params, overrides = {}) => workflow_supplement({ ack, params: p, current: () => true, ...overrides });
  const unsent = { code: "write_not_submitted" };
  await assert.rejects(send(params, { ack: { ...ack, capabilities: ["core"] } }), unsent);
  for (const patch of [{ input: "" }, { input: "\t" }, { input: "\ud800" }, { input: "x\0x" }, { input: "🚀".repeat(32769) },
    { input: null }, { workspace: "\0" }, { tree_id: "other" }, { prompt_language: "zh" }, { pending_id: other },
    { expected_state_seq: "01" }, { expected_state_seq: 1 }, { expected_state_seq: "9223372036854775808" }]) {
    await assert.rejects(send({ ...params, ...patch }), unsent);
  }
  assert.deepEqual(calls, []);
  await send({ ...params, input: "🚀".repeat(32768) });
  assert.equal(calls.length, 2);
  assert.deepEqual(calls[0], { prepare: ack.instance_id });
  assert.deepEqual(calls[1], { ticket, params: JSON.stringify({ ...params, input: "🚀".repeat(32768) }) });
  const conflict = { code: "workflow_decision_conflict", request_id: ticket };
  reply = () => Promise.reject(conflict);
  await assert.rejects(send(), conflict);
  for (const bad of [{ ...conflict, detail: "private" }, { ...conflict, request_id: other },
    ...["deadline_exceeded", "request_id_conflict", "storage_error", "protocol_error", "invalid_result",
      "receipt_too_large", "unknown"].map(code => ({ code, request_id: ticket }))]) {
    reply = () => Promise.reject(bad);
    await assert.rejects(send(), err => {
      assert.deepEqual(err, { code: "run_unresolved", request_id: ticket });
      return true;
    });
  }
  reply = () => ({});
  await assert.rejects(send(), { code: "run_unresolved", request_id: ticket });
  reply = args => { assert.deepEqual(args.__TAURI_TO_IPC_KEY__(), {}); return null; };
  await assert.rejects(send(), { code: "run_unresolved", request_id: ticket });
});

test("graph assembly preserves receipt-independent counts and rejects invalid state in snapshots and deltas", async () => {
  const { assemble } = await source("workflow-stream", "export { assemble };");
  const run_id = "d".repeat(32);
  const at = { workspace: params.workspace, tree_id: tree, instance_id: ack.instance_id, head_seq: seq, state_seq: seq };
  const star = { node_id: "star", task_id: tree, run_id, admission_seq: "1", attempt_no: 1, status: "running" };
  const graph = { nodes: [{ node_id: "star", kind: "star" }], edges: [], profiles: [] };
  const state = { total_attempts: 1, remaining_attempts: 2, run_id, can_supplement: true, requirements_seq: seq, pending_requirements: 1 };
  const full = (s, extra = []) => assemble(at, [{ key: "graph", graph }, { key: "node/star", node: star }, ...extra, { key: "state", state: s }]);
  const view = full(state);
  const delta = s => assemble({ ...at, state_seq: "9007199254740994" }, [{ key: "state", state: s }], view);
  const { pending_requirements, ...processed } = state;
  assert.equal(delta(processed).state.requirements_seq, seq);
  const followed = { ...processed, total_attempts: 2, remaining_attempts: 1, followup_attempts: 1 };
  assert.deepEqual(full(followed).state, followed);
  assert.deepEqual(delta(followed).state, followed);
  assert.throws(() => delta({ ...processed, total_attempts: 2 }));
  assert.throws(() => delta({ ...processed, followup_attempts: 1 }));
  assert.throws(() => assemble(at, [{ key: "state", state: processed }], full(followed)));
  const lost = [{ key: "pending", pending: { kind: "lost_run", run_id } }];
  assert.throws(() => full(state, lost));
  const { can_supplement, ...lostState } = state;
  assert.equal(full(lostState, lost).state.pending_requirements, 1);
  for (const patch of [{ can_supplement: false }, { can_supplement: null }, { pending_requirements: 0 },
    { pending_requirements: -1 }, { pending_requirements: 0.1 }, { pending_requirements: "1" },
    { requirements_seq: "01" }, { requirements_seq: "9007199254740995" }, { requirements_seq: 1 },
    { requirements_seq: "0" }, { can_complete: true }, { completed: true }, { complete_requested: true },
    { terminated: true }, { input: "private" }]) {
    assert.throws(() => full({ ...state, ...patch }));
    assert.throws(() => delta({ ...state, ...patch }));
  }
  assert.throws(() => delta({ ...state, requirements_seq: "10" }));
  const acceptance = { verified: 1, unverified: 1, failed: 0 };
  const closing = { ...processed, can_supplement: undefined, complete_requested: true, acceptance };
  delete closing.can_supplement;
  assert.deepEqual(delta(closing).state.acceptance, acceptance);
  const strict = { ...closing, strict_acceptance: true, acceptance: { ...acceptance, accepted_gaps: true } };
  assert.equal(full(strict).state.acceptance.accepted_gaps, true);
  assert.throws(() => delta(strict));
  assert.throws(() => full({ ...strict, acceptance }));
  for (const patch of [{ strict_acceptance: "true" }, { complete_requested: false }, { acceptance: null },
    ...[{ verified: -1 }, { unverified: 0.5 }, { failed: "0" }, { accepted_gaps: true }, { basis: "private" }]
      .map(change => ({ acceptance: { ...acceptance, ...change } }))]) {
    assert.throws(() => full({ ...closing, ...patch }));
    assert.throws(() => delta({ ...closing, ...patch }));
  }
  const stopped = { ...state, run_id: undefined };
  star.status = "completed";
  for (const reason of ["supervisor_request", "write_unconfirmed"]) {
    const pending = { kind: "needs_decision", reason, run_id, pending_id: ticket, actions: ["continue", "terminate"] };
    const decision = p => full(stopped, [{ key: "pending", pending: p }]);
    assert.equal(decision(pending).pending.reason, reason);
    assert.throws(() => decision({ ...pending, issue: "private" }));
    assert.throws(() => decision({ ...pending, reason: "private" }));
  }
});

test("graph assembly pins a recovered seed across turns and checks every consumer", async () => {
  const { assemble } = await source("workflow-stream", "export { assemble };");
  const at = n => ({ workspace: params.workspace, tree_id: tree, instance_id: ack.instance_id, head_seq: String(n), state_seq: String(n) });
  const port = { port_id: "seed", type_id: "doc", modality: "text" };
  const output = { ...port, bytes: 5, sha256: "a".repeat(64) };
  const input = { node_id: "star", output_port: "seed", input_port: "in", type_id: "doc", modality: "text",
    bytes: output.bytes, sha256: output.sha256, attempt_no: 2 };
  const graph = { nodes: [
    { node_id: "planet", kind: "planet", inputs: [{ ...port, port_id: "in" }], outputs: [port] },
    { node_id: "star", kind: "star", outputs: [port] },
  ], edges: [
    { edge_id: "d", kind: "delegate", from: "star", to: "planet" },
    { edge_id: "e", kind: "artifact", from: "star", to: "planet", output_port: "seed", input_port: "in" },
  ], profiles: [] };
  const star = { node_id: "star", task_id: tree, run_id: "d".repeat(32), admission_seq: "4", attempt_no: 2, status: "running", valid: true };
  const seeded = { ...star, outputs: [output], output_attempt_no: 2 };
  const resumed = { ...seeded, run_id: "e".repeat(32), admission_seq: "9", attempt_no: 3 };
  const planet = { node_id: "planet", task_id: other, run_id: star.run_id, admission_seq: "6", attempt_no: 2,
    status: "completed", valid: true, inputs: [input], outputs: [output], output_attempt_no: 2 };
  const state = (s, p) => ({ key: "state", state: { run_id: s.status === "running" ? s.run_id : undefined,
    total_attempts: s.attempt_no + p.attempt_no, can_seed: s.status === "running" && !s.outputs } });
  const idle = { node_id: "planet", attempt_no: 0, status: "pending", valid: false };
  const full = (s, p = idle) => assemble(at(10), [
    ...graph.edges.map(({ edge_id }) => ({ key: `edge/${edge_id}`, edge: { edge_id, traversed: !!p.admission_seq } })),
    { key: "graph", graph }, { key: "node/planet", node: p }, { key: "node/star", node: s }, state(s, p),
  ]);
  const update = (base, s) => assemble(at(Number(base.state_seq) + 1), [{ key: "node/star", node: s }, state(s, idle)], base);
  const published = update(full(star), seeded);
  assert.equal(published.nodes.get("star").output_attempt_no, 2);
  assert.equal(update(published, resumed).nodes.get("star").output_attempt_no, 2);
  assert.equal(full(resumed, planet).nodes.get("planet").inputs[0].attempt_no, 2);
  full({ ...seeded, attempt_no: 1, output_attempt_no: 1 }, { ...planet, inputs: [{ ...input, attempt_no: 1 }] });
  const error = { code: "protocol_error" };
  const first = { ...star, run_id: ticket, admission_seq: "1", attempt_no: 1 };
  const failed = full({ ...star, status: "failed" });
  assert.throws(() => update(full(star), { ...seeded, output_attempt_no: 1 }), error);
  assert.throws(() => update(failed, resumed), error);
  assert.throws(() => update(full(star), first), error);
  assert.throws(() => update(failed, star), error);
  assert.equal(update(full(star), resumed).nodes.get("star").output_attempt_no, 2);
  assert.equal(update(full({ ...first, status: "failed" }), seeded).nodes.get("star").output_attempt_no, 2);
  assert.throws(() => assemble(at(12), [{ key: "state", state: { ...published.state, can_seed: true } }], published), error);
  for (const producer of [undefined, 0, 1.5, 3]) assert.throws(() => full({ ...seeded, output_attempt_no: producer }), error);
  assert.throws(() => full({ ...star, output_attempt_no: 2 }), error);
  assert.throws(() => full({ ...star, inputs: [input] }), error);
  assert.throws(() => full(star, planet), error);
  assert.throws(() => full(resumed, { ...planet, output_attempt_no: 1 }), error);
  const invalidated = { ...planet, status: "invalidated", valid: false };
  full(resumed, invalidated);
  for (const patch of [{ attempt_no: 1 }, { attempt_no: 3 }, { output_port: "other" },
    { type_id: "other" }, { modality: "image" }, { bytes: 6 }, { sha256: "b".repeat(64) }]) {
    const stale = { ...invalidated, inputs: [{ ...input, ...patch }] };
    assert.throws(() => full(resumed, stale), error);
    assert.throws(() => assemble(at(11), [{ key: "node/planet", node: stale }], full(resumed, planet)), error);
  }
  for (const replaced of [star, { ...resumed, output_attempt_no: 3 }, { ...resumed, outputs: [{ ...output, bytes: 6 }] }]) {
    assert.throws(() => update(published, replaced), error);
  }
});

test("graph assembly retains the last unseeded attempt across refreshes within one instance", async () => {
  const { WorkflowStream } = await source("workflow-stream");
  const port = { port_id: "seed", type_id: "doc", modality: "text" };
  const graph = { nodes: [{ node_id: "star", kind: "star", outputs: [port] }], edges: [], profiles: [] };
  const star = { node_id: "star", task_id: tree, run_id: ticket, admission_seq: "4", attempt_no: 2, status: "running", valid: true };
  const seeded = { ...star, run_id: other, admission_seq: "9", attempt_no: 3,
    outputs: [{ ...port, bytes: 5, sha256: "a".repeat(64) }], output_attempt_no: 2 };
  let node = star, cursor = 10, shown;
  mock(async (name, args, options) => {
    if (options?.headers?.["x-starscode-workflow-open"] === "prepare") return "page";
    if (name === "workflow_subscribe") return ticket;
    if (name === "unsubscribe") return;
    assert.equal(name, "workflow_view");
    const state = { total_attempts: node.attempt_no, run_id: node.status === "running" ? node.run_id : undefined };
    return { tree_id: tree, head_seq: String(cursor), state_seq: String(cursor++),
      items: [{ key: "graph", graph }, { key: "node/star", node }, { key: "state", state }] };
  });
  window.__TAURI_INTERNALS__.transformCallback = () => 1;
  const stream = new WorkflowStream(params.workspace, tree, (view, phase, error) => { shown = { view, phase, error }; });
  stream.connectionChanged({ status: "connected", negotiated: ack });
  await flush();
  const active = shown.view;
  assert.equal(active.nodes.get("star"), star);
  const refresh = async next => { node = next; stream.refresh(); await flush(); };
  await refresh({ ...seeded, output_attempt_no: 1 });
  assert.deepEqual(shown, { view: active, phase: "failed", error: { code: "protocol_error" } });
  await refresh({ ...star, status: "completed" });
  const settled = shown.view;
  assert.equal(settled.nodes.get("star").status, "completed");
  for (const stale of [{ ...star, attempt_no: 1 }, star, seeded]) {
    await refresh(stale);
    assert.deepEqual(shown, { view: settled, phase: "failed", error: { code: "protocol_error" } });
  }
  stream.connectionChanged({ status: "connected", negotiated: { ...ack, instance_id: other } });
  await flush();
  assert.equal(shown.view.nodes.get("star"), seeded);
  stream.close();
});

test("workflow progress separates finalization, accepted gaps, failures and completed reports", async () => {
  for (const lang of ["zh", "en"]) {
    starsDOM();
    globalThis.window = { __STARSCODE_SYSTEM_LANGUAGE__: lang };
    const { outcome, acceptanceSummary } = await source("workflow-progress", "export { outcome, acceptanceSummary };");
    assert.equal(outcome({ state: { can_seed: true } }), lang === "zh" ? "恒星可发布种子" : "The star can publish the seed");
    const acceptance = { verified: 1, unverified: 1, failed: 0, accepted_gaps: true };
    const state = { strict_acceptance: true, acceptance };
    assert.equal(outcome({ state: { ...state, complete_requested: true } }), lang === "zh" ? "正在汇总" : "Finalizing");
    state.completed = true;
    assert.equal(outcome({ state }), lang === "zh" ? "已完成 · 有待验证" : "Completed · Verification pending");
    assert.match(acceptanceSummary(state), lang === "zh" ? /已核实 1.*有待验证 1.*已接受缺口/ : /Verified 1.*Unverified 1.*Gaps accepted/);
    state.acceptance = { ...acceptance, failed: 1, accepted_gaps: false };
    assert.match(outcome({ state }), lang === "zh" ? /未通过/ : /failed/);
    state.acceptance = { verified: 2, unverified: 0, failed: 0 };
    assert.match(outcome({ state }), lang === "zh" ? /已核实/ : /Verified/);
    assert.doesNotMatch(outcome({ state: { completed: true } }), /已核实|Verified/);
  }
});

async function notebook() {
  const { get } = starsDOM();
  const panel = get("task-notebook"), trigger = get("workflow-supplement");
  document.body.append(get("notebook-trigger"), trigger, panel);
  const calls = [], controls = { prepare: () => ticket, submit: () => null, receipt: () => ({ state: "unknown" }) };
  mock(async (name, args) => {
    if (name === "get_command_receipt") {
      calls.push(args.params);
      return { command_receipt: controls.receipt() };
    }
    const payload = args.__TAURI_TO_IPC_KEY__();
    if (name === "read_task_notebook") {
      const q = JSON.parse(payload.params);
      return { ...q, version: q.head_seq, items: [] };
    }
    assert.equal(name, method);
    calls.push(payload);
    return payload.prepare ? controls.prepare() : controls.submit();
  });
  const session = {
    workspace: params.workspace, selectedTree: tree, generation: 0, workflowTree: true, caughtUp: true,
    root: { tree_id: tree, head_seq: seq }, connection: { status: "connected", negotiated: structuredClone(ack) },
    allows() { return this.connection.status === "connected"; },
    supports(group) { return this.connection.negotiated.capabilities.includes(group); },
    isRemoved: () => false, directoryKey: path => path,
    selectionGuard() { const gen = this.generation; return () => gen === this.generation; },
  };
  let release;
  const inspector = {
    available: () => true,
    show(view, origin, title, cleanup) { panel.hidden = false; release = cleanup; },
    hide() { release(); panel.hidden = true; },
  };
  const { createTaskNotebook } = await source("task-notebook");
  const update = createTaskNotebook(session, inspector);
  let refreshes = 0;
  function progress(state = { can_supplement: true }, patch = {}) {
    update.progress(state && { workspace: session.workspace, tree_id: session.selectedTree, instance_id: ack.instance_id,
      state_seq: seq, state, ...patch }, () => { ++refreshes; });
  }
  function change(id) {
    session.generation++;
    session.selectedTree = session.root.tree_id = id;
    update();
    progress();
  }
  function open() {
    trigger.click();
    const editor = get("notebook-supplement");
    const input = editor.querySelector("textarea");
    const [check, unlock, send, discard] = editor.querySelectorAll("button");
    return { input, send, check, unlock, discard, fill(value) { input.value = value; input.oninput(); } };
  }
  update();
  progress();
  return { open, panel, trigger, session, controls, calls, update, progress, change, close: inspector.hide, refreshes: () => refreshes };
}

test("Stars shortcut opens Requests, follows live permissions during approvals and never predicts pending counts", async () => {
  assert.ok(markup.get("workflow-supplement").index > markup.get("workflow-live").index);
  const env = await notebook();
  const { trigger, progress, calls, session, update, panel } = env;
  assert.equal(trigger.hidden, false);
  progress({ can_supplement: true, pending_requirements: 2, requirements_seq: "2", in_flight: "gate" });
  session.root.pending = [{ kind: "approval" }];
  assert.match(trigger.textContent, /Pending 2/);
  const { input, fill, send } = env.open();
  assert.equal(document.activeElement, input);
  assert.equal(panel.querySelector("#notebook-requirements").getAttribute("aria-selected"), "true");
  assert.equal(send.disabled, true);
  for (const bad of [" ", "\0text", "\udfff", "🚀".repeat(32769)]) {
    fill(bad);
    assert.equal(send.disabled, true);
  }
  fill(params.input);
  assert.equal(send.disabled, false);
  for (const state of [{}, { can_supplement: true, completed: true }, { terminated: true }, { complete_requested: true }, null]) {
    progress(state);
    assert.equal(send.disabled, true);
  }
  progress({ can_supplement: true }, { pending: { kind: "lost_run" } });
  assert.equal(send.disabled, true);
  progress({ can_supplement: true, in_flight: "planet", pending_requirements: 1, requirements_seq: "4" });
  assert.equal(send.disabled, false);
  assert.doesNotMatch(JSON.stringify(update.updateBlockers()), /private/);
  send.click();
  send.click();
  await flush();
  assert.deepEqual(calls, [{ prepare: ack.instance_id }, { ticket, params: JSON.stringify(params) }]);
  assert.match(trigger.textContent, /Pending 1/);
  assert.equal(input.value, "");
  assert.equal(env.refreshes(), 1);
  assert.deepEqual(update.updateBlockers(), []);
  session.workflowTree = false;
  update();
  assert.equal(trigger.hidden, true);
});

test("a stale reservation sends nothing and A to B to A keeps only the matching draft", async () => {
  const env = await notebook();
  const prepared = Promise.withResolvers();
  env.controls.prepare = () => prepared.promise;
  const a = env.open();
  a.fill(params.input);
  a.send.click();
  env.change(other);
  const b = env.open();
  assert.equal(b.input.value, "");
  b.fill("other draft");
  prepared.resolve(ticket);
  await flush();
  assert.deepEqual(env.calls, [{ prepare: ack.instance_id }]);
  assert.equal(b.input.value, "other draft");
  env.change(tree);
  const restored = env.open();
  assert.equal(restored.input.value, params.input);
  assert.equal(restored.send.disabled, false);
});

test("late success cannot release an unknown write after switching, disconnecting, closing or refreshing", async () => {
  const env = await notebook();
  const submitted = Promise.withResolvers();
  env.controls.submit = () => submitted.promise;
  const a = env.open();
  a.fill(params.input);
  a.send.click();
  await flush();
  env.close();
  env.change(other);
  const b = env.open();
  b.fill("other draft");
  submitted.resolve(null);
  await flush();
  assert.equal(b.input.value, "other draft");
  env.change(tree);
  env.session.connection.status = "disconnected";
  env.update();
  env.progress(null);
  env.session.connection.status = "connected";
  env.update();
  env.progress({ can_supplement: true, requirements_seq: "9007199254740994", pending_requirements: 2 }, { state_seq: "9007199254740994" });
  const restored = env.open();
  assert.equal(restored.input.value, params.input);
  assert.equal(restored.send.disabled, true);
  assert.match(env.panel.textContent, new RegExp(ticket));
  assert.equal(restored.unlock.hidden, true);
  restored.check.click();
  await flush();
  assert.deepEqual(env.calls[2], { origin_instance: ack.instance_id, method, request_id: ticket });
  assert.equal(restored.send.disabled, true);
  assert.equal(restored.unlock.hidden, false);
  restored.unlock.click();
  assert.equal(restored.send.disabled, false);
  assert.equal(env.calls.length, 3);
});

test("only the selected original receipt can resolve a lost submission", async () => {
  const env = await notebook();
  env.controls.submit = () => Promise.reject(new Error("private"));
  const a = env.open();
  a.fill(params.input);
  a.send.click();
  await flush();
  assert.equal(a.send.disabled, true);
  assert.doesNotMatch(env.panel.textContent, /private/);
  const done = request_id => ({ state: "done", reply: JSON.stringify({ kind: "result", request_id, value: {} }) });
  env.controls.receipt = () => done(other);
  a.check.click();
  await flush();
  assert.equal(a.send.disabled, true);
  env.controls.receipt = () => done(ticket);
  a.check.click();
  await flush();
  assert.equal(a.input.value, "");
  assert.equal(a.input.disabled, false);
  assert.equal(env.calls.filter(c => "ticket" in c).length, 1);
  assert.deepEqual(env.update.updateBlockers(), []);
});

test("refresh during submission and a terminal summary leave the original locked until verification", async () => {
  const env = await notebook();
  const submitted = Promise.withResolvers();
  env.controls.submit = () => submitted.promise;
  const a = env.open();
  a.fill(params.input);
  a.send.click();
  await flush();
  env.progress(null);
  env.progress({ can_supplement: true }, { state_seq: "9007199254740994" });
  submitted.resolve(null);
  await flush();
  assert.equal(a.check.hidden, false);
  assert.equal(a.input.value, params.input);
  assert.equal(a.discard.hidden, true);
  env.update.workflowFinished(tree);
  a.check.click();
  await flush();
  a.unlock.click();
  assert.equal(a.input.disabled, true);
  assert.equal(a.send.disabled, true);
  assert.equal(a.discard.hidden, false);
  assert.equal(env.update.updateBlockers().length, 1);
  a.discard.click();
  assert.equal(a.input.value, "");
  assert.equal(env.trigger.hidden, true);
  assert.deepEqual(env.update.updateBlockers(), []);
  assert.equal(env.calls.filter(c => "ticket" in c).length, 1);
});

test("a matching conflict refreshes the graph once without consuming or resubmitting the draft", async () => {
  const env = await notebook();
  env.controls.submit = () => Promise.reject({ code: "workflow_decision_conflict", request_id: ticket });
  const a = env.open();
  a.fill(params.input);
  a.send.click();
  await flush();
  assert.equal(env.refreshes(), 1);
  env.progress({ can_supplement: true }, { state_seq: "9007199254740994" });
  assert.equal(a.input.value, params.input);
  assert.equal(a.send.disabled, false);
  assert.equal(env.calls.length, 2);
});
