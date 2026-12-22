import assert from "node:assert/strict";
import { test } from "node:test";
import { source, starsDOM } from "./test-bundle.mjs";

const tree = "1".repeat(32), run = "2".repeat(32), child = "3".repeat(32);
const workspace = "C:\\work";
const head = "9007199254740993";
const params = { workspace, tree_id: tree, run_id: run, head_seq: head };
const tick = () => new Promise(resolve => setImmediate(resolve));
const selected = { driver: "native", provider_id: "test", model_ref: "test/vendor/main", role: "general" };
const call = { provider_id: "test", model_ref: "test/vendor/main", model_id: "wire-id", purpose: "chat" };
const missing = { calls: "1", usage_reported_calls: "0", cache_sample_calls: "0", cache_sample_read_tokens: "0",
  cache_sample_denominator_tokens: "0", unsplit_prompt_calls: "0", uncached_input_tokens: null, uncached_input_tokens_calls: "0",
  cache_read_tokens: null, cache_read_tokens_calls: "0", cache_write_tokens: null, cache_write_tokens_calls: "0",
  output_tokens: null, output_tokens_calls: "0", reasoning_tokens: null, reasoning_tokens_calls: "0",
  total_tokens: null, total_tokens_calls: "0" };
const reported = { ...missing, usage_reported_calls: "1", cache_sample_calls: "1", cache_sample_read_tokens: "8",
  cache_sample_denominator_tokens: "10", uncached_input_tokens: "2", uncached_input_tokens_calls: "1",
  cache_read_tokens: "8", cache_read_tokens_calls: "1", output_tokens: "1", output_tokens_calls: "1",
  total_tokens: "11", total_tokens_calls: "1" };
const root = { task_id: tree, admission_seq: "1", start_seq: "1", scope: "primary", selection: selected,
  call, first_call_seq: "4", summary: reported };
function page(changes = {}) {
  return structuredClone({ tree_id: tree, run_id: run, head_seq: head, start_seq: "1", state: "completed",
    selection: selected, summary: reported, rows: [root], offset: "0", ...changes });
}

async function setup(lang = "en") {
  starsDOM();
  globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: lang });
  const ui = await source("turn-usage", [
    'export { ThreadSession } from "./session";',
    'export { turn_usage, list_sessions, list_workflow_sessions } from "./bridge";',
    'export { workflowSessionPages } from "./workflow-summaries";',
  ].join("\n"));
  const session = new ui.ThreadSession(() => {}, () => {});
  const ack = { major: 2, minor: 0, mode: "ephemeral", instance_id: "a".repeat(32), capabilities: ["core", "profiles", "workflows"] };
  session.connection = { status: "connected", negotiated: ack };
  session.workspace = workspace;
  session.tree = tree;
  session.projection = { view: { tree_id: tree, run_id: run, head_seq: head, start_seq: "1", selection: { model: "new/live" } } };
  const calls = [], replies = [];
  window.__TAURI_INTERNALS__ = { async invoke(method, args) {
    const data = args.__TAURI_TO_IPC_KEY__?.() ?? args;
    calls.push({ method, params: typeof data.params === "string" ? JSON.parse(data.params) : data.params, owner: data.expected_instance });
    return replies.shift();
  } };
  function open(history, visible = () => true) {
    const host = ui.usageReader(session, run, "1", visible, history);
    document.body.append(host);
    const [read, more] = host.querySelectorAll("button");
    return { host, read, more };
  }
  return { ...ui, session, ack, calls, replies, open };
}

test("turn_usage binds the owner and both grants, rejects malformed records and checks all echoed keys", async () => {
  const { turn_usage, ack, calls, replies } = await setup();
  const read = (p = params, owner = ack) => turn_usage({ ack: owner, current: () => true, params: p });
  for (const grant of ["core", "profiles"]) {
    await assert.rejects(read(params, { ...ack, capabilities: [grant] }), { code: "unsupported_command" });
  }
  for (const patch of [{ head_seq: 1 }, { workspace: "" }, { offset: "01" }, { offset: "9223372036854775808" },
    { run_id: "" }, { tree_id: run + "0" }, { text: "private" }]) {
    await assert.rejects(read({ ...params, ...patch }), { code: "invalid_argument" });
  }
  assert.deepEqual(calls, []);
  replies.push(page());
  assert.deepEqual(await read(), page());
  assert.deepEqual(calls, [{ method: "turn_usage", params, owner: ack.instance_id }]);
  for (const part of [{ head_seq: "9007199254740992" }, { tree_id: run }, { run_id: tree }, { offset: "1" },
    { next_offset: "2" }, { rows: [] }, { rows: [root, root] }, { rows: Array(65).fill(root) }, { backend_ref: "private" },
    { handoff_state: "pending" }, { summary: { ...reported, total_tokens: null } },
    { summary: { ...missing, total_tokens: "0" } }, { summary: { ...reported, unsplit_prompt_calls: "1" } },
    { selection: { ...selected, provider_id: "other" } }, { rows: [{ ...root, scope: "official" }] },
    { rows: [{ ...root, call: { ...call, purpose: "routing" } }] }, { rows: [{ ...root, first_call_seq: "1" }] },
    { rows: [{ ...root, call: { ...call, model_id: "大".repeat(1366) } }] },
    { selection: { ...selected, role: "Cookie: private" } }]) {
    replies.push(page(part));
    await assert.rejects(read(), { code: "invalid_result" });
  }
});

test("both session lists reject unrequested or malformed model names and respect the workflow grants", async () => {
  const { session, ack, calls, replies, list_sessions, list_workflow_sessions, workflowSessionPages } = await setup();
  for (const [load, key, params] of [[list_sessions, "sessions", { workspace }],
    [list_workflow_sessions, "workflow_sessions", { view: "active" }]]) {
    replies.push({ [key]: [{ model_ref: "a/name" }] });
    await assert.rejects(load({ params }), { code: "invalid_result" });
    for (const model_ref of ["model", "team/../model", "", null]) {
      replies.push({ [key]: [{ model_ref }] });
      await assert.rejects(load({ params: { ...params, include_model: true } }), { code: "invalid_result" });
    }
    replies.push({ [key]: [{}] });
    assert.deepEqual((await load({ params: { ...params, include_model: true } }))[key], [{}]);
  }
  const before = calls.length;
  session.showSessionModels = true;
  for (const grant of ["core", "workflows"]) {
    ack.capabilities = [grant];
    assert.ok((await workflowSessionPages(session, "active", () => true).next()).done);
  }
  assert.equal(calls.length, before);
});

test("one snapshot spans pages, rejects changed totals and preserves the cursor as events arrive", async () => {
  const { session, open, replies, calls } = await setup();
  const { host, read, more } = open();
  assert.equal(calls.length, 0);
  const second = { ...root, start_seq: "7", first_call_seq: "8", summary: { ...reported, cache_sample_read_tokens: "0",
    cache_sample_denominator_tokens: "90", cache_read_tokens: "0", uncached_input_tokens: "90", total_tokens: "91" } };
  const third = { ...root, task_id: child, admission_seq: "13", parent_task_id: tree, parent_admission_seq: "1", start_seq: "14",
    first_call_seq: "15", call: { ...call, purpose: "subtask" }, summary: { ...missing, usage_reported_calls: "1" } };
  const summary = { ...reported, calls: "3", usage_reported_calls: "3", cache_sample_calls: "2",
    cache_sample_denominator_tokens: "100", uncached_input_tokens: "92", uncached_input_tokens_calls: "2",
    cache_read_tokens_calls: "2", output_tokens: "2", output_tokens_calls: "2", total_tokens: "102", total_tokens_calls: "2" };
  const tail = { summary, rows: [second, third], offset: "1" };
  replies.push(page({ summary, next_offset: "1" }), page({ ...tail, summary: { ...summary, calls: "4" } }), page(tail));
  read.click();
  read.click();
  await tick();
  assert.equal(calls.length, 1);
  assert.match(host.textContent, /Weighted cache hit rate 8% · 8 \/ 100/);
  assert.match(host.textContent, /Total tokens1022 \/ 3/);
  const overview = host.querySelector(".turn-usage-summary");
  const chart = overview.querySelector(".usage-chart"), detail = overview.querySelector(".turn-metrics");
  assert.match(overview.querySelector(".turn-usage-totals").textContent, /Calls 3.*102 \(partial\)/);
  assert.equal(chart.getAttribute("aria-label"), "Usage and cache details");
  assert.equal(chart.getAttribute("aria-expanded"), "false");
  assert.equal(chart.dataset.visualHint, "");
  assert.equal(chart.title, chart.getAttribute("aria-description"));
  assert.match(chart.title, /Cache coverage 66\.67% · 2 \/ 3 calls\nWeighted cache hit rate 8% · 8 \/ 100 tokens/);
  assert.equal(chart.querySelectorAll(".usage-meter")[2].getAttribute("aria-valuenow"), "8");
  assert.ok(detail.hidden);
  chart.focus();
  chart.click();
  assert.equal(document.activeElement, chart);
  assert.equal(chart.getAttribute("aria-expanded"), "true");
  assert.equal(detail.hidden, false);
  assert.equal(detail.querySelectorAll("tr").length, 7);
  assert.match(detail.textContent, /Subtotals include only reported values/);
  assert.equal(calls.length, 1);
  session.root.head_seq = "9007199254740999";
  more.click();
  await tick();
  assert.match(host.textContent, /last verified snapshot/);
  assert.equal(host.querySelectorAll("details").length, 1);
  more.focus();
  more.click();
  await tick();
  assert.equal(host.querySelectorAll(".turn-usage-summary").length, 1);
  assert.equal(detail.hidden, false);
  chart.click();
  assert.ok(detail.hidden);
  const titles = host.querySelectorAll("summary");
  assert.equal(document.activeElement, titles[1]);
  assert.match(titles[1].textContent, /Main task · Turn start #1 · Role candidate switch/);
  assert.match(titles[1].parentElement.textContent, /Attempt start#7/);
  assert.match(titles[2].textContent, /Subtask 33333333… · Execution #13/);
  assert.doesNotMatch(titles[2].textContent, /#14|#15|Subtask #/);
  assert.match(titles[2].parentElement.textContent, /Parent taskMain task · Turn start #1.*Attempt start#14.*First model call#15/);
  assert.ok(more.hidden);
  assert.deepEqual(calls.map(c => c.params), ["0", "1", "1"].map(offset => ({ ...params, offset })));
  replies.push(page({ head_seq: session.root.head_seq }));
  read.click();
  await tick();
  assert.equal(calls.at(-1).params.head_seq, session.root.head_seq);
  assert.equal(host.querySelectorAll("details").length, 1);
});

test("historical selection, official increments, explicit zero and unreported ACP and Antigravity values remain distinct", async () => {
  const { session, open, replies, calls } = await setup("zh");
  session.root.run_id = child;
  let loaded = 0;
  const { host, read } = open({ head: "22", loaded: () => loaded++ });
  const codex = { ...reported, cache_sample_read_tokens: "0", cache_sample_denominator_tokens: "14230",
    uncached_input_tokens: "14230", output_tokens: "28", reasoning_tokens: "17", reasoning_tokens_calls: "1",
    total_tokens: "14258", cache_read_tokens: "0", cache_write_tokens: "0", cache_write_tokens_calls: "1" };
  for (const driver of ["codex", "acp", "antigravity"]) {
    const selection = { ...selected, driver, model_ref: "test/@default" };
    const callInfo = { ...call, model_ref: selection.model_ref, model_id: driver === "acp" ? "opencode/big-pickle" : "recorded" };
    const summary = driver === "codex" ? codex : missing;
    replies.push(page({ head_seq: loaded ? head : "22", selection, summary,
      rows: [{ ...root, scope: "official", selection, call: callInfo, summary }] }));
    read.click();
    await tick();
    assert.match(host.textContent, /官方 Agent · 内部调用不可拆分/);
    assert.doesNotMatch(host.textContent, /new\/live/);
    if (driver === "codex") {
      assert.equal(host.querySelector(".usage-chart").querySelectorAll(".usage-meter")[2].getAttribute("aria-valuenow"), "0");
      assert.match(host.textContent, /总 Token14,2581 \/ 1/);
      assert.match(host.textContent, /缓存读01 \/ 1缓存写01 \/ 1/);
      assert.match(host.textContent, /命中率 0% · 0 \/ 14,230/);
    } else {
      assert.equal(host.querySelector(".usage-chart").querySelectorAll(".usage-meter").length, 2);
      assert.match(host.querySelector(".usage-chart").title, /加权缓存命中率 未知/);
      assert.match(host.textContent, /总 Token未知0 \/ 1/);
      assert.match(host.textContent, /命中率 未知/);
      if (driver === "acp") assert.match(host.textContent, /选择引用test\/@default.*记录的模型 IDopencode\/big-pickle/);
    }
  }
  assert.equal(loaded, 3);
  assert.equal(calls[0].params.head_seq, "22");
  assert.deepEqual(calls.map(c => c.method), Array(3).fill("turn_usage"));
});

test("no recorded calls leaves the turn table available without drawing percentages", async () => {
  const { open, replies, calls } = await setup();
  const { host, read } = open();
  const summary = { ...missing, calls: "0" };
  const { call, first_call_seq, ...attempt } = root;
  replies.push(page({ summary, rows: [{ ...attempt, summary }] }));
  read.click();
  await tick();
  const chart = host.querySelector(".usage-chart");
  assert.equal(chart.querySelectorAll(".usage-meter").length, 0);
  assert.doesNotMatch(chart.title, /%/);
  chart.click();
  assert.match(host.querySelector("table").textContent, /Total tokensUnknown0 \/ 0/);
  assert.equal(host.querySelectorAll("summary").length, 1);
  assert.equal(calls.length, 1);
});

test("unacknowledged source, target, auxiliary recipients, unstarted and resumed children have separate evidence", async () => {
  const { open, replies } = await setup();
  const { host, read } = open();
  const source = { ...selected, provider_id: "old", model_ref: "old/vendor/main" };
  const auxiliary = (purpose, first_call_seq) => ({ task_id: tree, admission_seq: "1", start_seq: "1", first_call_seq,
    scope: "auxiliary", call: { ...call, purpose, provider_id: "other", model_ref: "other/image" }, summary: missing });
  const empty = { task_id: child, admission_seq: "9", parent_task_id: tree, parent_admission_seq: "1", scope: "primary",
    selection: selected, summary: { ...missing, calls: "0" } };
  const unsplit = { ...missing, usage_reported_calls: "1", unsplit_prompt_calls: "1", cache_write_tokens: "6",
    cache_write_tokens_calls: "1" };
  const rows = [auxiliary("routing", "1"), { ...root, summary: unsplit }, auxiliary("drawing", "5"),
    auxiliary("handoff", "6"), auxiliary("compact", "7"), empty, { ...empty, admission_seq: "18", start_seq: "19" },
    { ...empty, admission_seq: "18", start_seq: "23" }, { ...empty, admission_seq: head }];
  replies.push(page({ rows, state: "failed", handoff_state: "unconfirmed", selection: source, summary: { ...unsplit, calls: "5" } }));
  read.click();
  await tick();
  assert.match(host.textContent, /Handoff unconfirmed · Source binding.*old\/vendor\/main/);
  const attempts = host.querySelectorAll("details");
  assert.match(attempts[1].textContent, /Handoff targetHandoff unconfirmed.*test\/vendor\/main/);
  assert.match(attempts[1].textContent, /Cache write61 \/ 1.*without a breakdown/);
  for (const i of [0, 2, 3, 4]) {
    assert.match(attempts[i].textContent, /Auxiliary.*Call instanceother/);
    assert.doesNotMatch(attempts[i].textContent, /general|Effort/);
  }
  assert.match(attempts[5].textContent, /Subtask 33333333… · Execution #9.*Admitted, no start/);
  assert.doesNotMatch(attempts[5].textContent, /Attempt start/);
  assert.match(attempts[6].textContent, /Subtask 33333333… · Execution #18.*Started, no recorded calls.*Attempt start#19/);
  assert.doesNotMatch(attempts[6].textContent, /Role candidate switch/);
  assert.match(attempts[7].textContent, /Subtask 33333333… · Execution #18 · Role candidate switch.*Attempt start#23/);
  assert.match(attempts[8].textContent, /Subtask 33333333… · Execution #9007199254740993.*Admitted, no start/);
  assert.doesNotMatch(attempts[8].textContent, /Attempt start|Role candidate switch/);
  replies.push(page({ handoff_state: "applied" }));
  read.click();
  await tick();
  assert.match(host.textContent, /Handoff applied/);
  assert.doesNotMatch(host.textContent, /old\/vendor|Handoff unconfirmed/);
  replies.push(page({ rows: [auxiliary("workflow", "8")], summary: missing }));
  read.click();
  await tick();
  assert.match(host.textContent, /Auxiliary call · Read-only follow-up.*Call instanceother/);
});

test("interrupted official reports stay grouped and drawing stays separate even after a retry", async () => {
  const { open, replies, calls } = await setup();
  const { host, read } = open({ head: "10", loaded() {} });
  const selection = { ...selected, driver: "claude", effort: "high" };
  const partial = { ...reported, calls: "2", usage_reported_calls: "2" };
  const rows = [{ ...root, selection, scope: "official", summary: partial },
    { task_id: tree, admission_seq: "1", start_seq: "1", first_call_seq: "6", scope: "auxiliary",
      call: { ...call, purpose: "drawing", provider_id: "image", model_ref: "image/vendor/main" }, summary: missing }];
  const response = page({ rows, selection, state: "cancelled", summary: { ...partial, calls: "3" } });
  const failed = Promise.withResolvers();
  replies.push(failed.promise, response, response);
  read.click();
  failed.reject({ code: "invalid_cursor", detail: "private" });
  await tick();
  assert.match(host.textContent, /page expired/);
  assert.doesNotMatch(host.textContent, /private/);
  for (let i = 0; i < 2; i++) {
    read.click();
    await tick();
    const groups = host.querySelectorAll("details");
    assert.equal(groups.length, 2);
    assert.match(groups[0].textContent, /Calls 2 · Total tokens 11 \(partial\).*Official agent.*Efforthigh/);
    assert.match(groups[1].textContent, /Auxiliary call · Drawing.*image\/vendor\/main/);
    assert.doesNotMatch(groups[1].textContent, /Effort|general/);
    assert.match(host.querySelector(".turn-usage-summary").textContent, /Total tokens111 \/ 3/);
  }
  assert.deepEqual(calls.map(c => c.params.head_seq), ["10", head, head]);
});

test("replaced views, capabilities, connections, run and tree generations retire delayed reads", async () => {
  const { session, open, replies, calls } = await setup();
  for (const retire of [host => host.remove(), () => session.generation++, () => session.connection = { ...session.connection },
    () => session.root.run_id = child, () => session.removed.add(tree), () => session.connection.negotiated.capabilities.pop()]) {
    session.root.run_id = run;
    session.removed.clear();
    session.connection.negotiated.capabilities = ["core", "profiles"];
    const { host, read } = open();
    const wait = Promise.withResolvers();
    replies.push(wait.promise);
    read.click();
    retire(host);
    wait.resolve(page());
    await tick();
    assert.equal(host.querySelectorAll("details").length, 0);
  }
  const { read } = open();
  read.click();
  await tick();
  assert.equal(calls.length, 6);
});
