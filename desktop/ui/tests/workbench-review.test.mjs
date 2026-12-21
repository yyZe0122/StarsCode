import assert from "node:assert/strict";
import { test } from "node:test";
import { source, starsDOM, StarsElement } from "./test-bundle.mjs";

const tree = "1".repeat(32), run = "2".repeat(32), task = "3".repeat(32), stars = "4".repeat(32);
const start = "9007199254740993";
const workspace = "C:\\work";
const tick = () => new Promise(resolve => setImmediate(resolve));
const extra = [
  'export { createWorkspaceDiff, previewContent } from "./workspace-diff";',
  'export { createReviewQueue, loadedChats } from "./review-queue";',
  'export { rulePage } from "./turn-rule-wire";',
  'export { ThreadSession } from "./session";',
].join("\n");

async function setup(language = "en") {
  const { get } = starsDOM();
  const main = new StarsElement("main");
  main.dataset.panel = "agent";
  document.body.append(main);
  main.append(get("activity-panel"), get("output-scroll"));
  globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: language });
  const ui = await source("turn-review", extra);
  const session = new ui.ThreadSession(() => {}, () => {});
  session.connection = { status: "connected", negotiated: {
    major: 2, minor: 0, mode: "persistent", instance_id: "a".repeat(32), capabilities: ["core", "inspection", "workflows"],
  } };
  session.workspace = workspace;
  session.tree = tree;
  const calls = [];
  const responses = [];
  window.__TAURI_INTERNALS__ = { async invoke(method, args) {
    const { params, expected_instance } = args.__TAURI_TO_IPC_KEY__();
    calls.push({ method, params: JSON.parse(params), expected_instance });
    return responses.shift();
  } };
  return { ...ui, session, main, get, calls, responses };
}

function record(state = "applied", task_id = tree, start_seq = start) {
  return { state, task_id, start_seq, rules: {
    delivery: { method: "driver_input", state: state === "empty" ? "empty" : "prepared" },
    sources: [
      { level: "global", file: "AGENTS.md", merged_runes: 40000, kept_runes: 31998 },
      { level: "turn", file: "system_prompt", merged_runes: 2, kept_runes: 2 },
    ],
    overrides: [{ name: "review", from: "global", to: "turn", cleared: true }],
    truncated: true, bytes: 32170, sha256: "b".repeat(64),
  } };
}

test("on-demand rule lookup preserves decimal starts, separate invocations and top-level receipt states", async () => {
  const { session, ruleReader, calls, responses } = await setup();
  const host = ruleReader(session, run, start, () => true);
  document.body.append(host);
  const [next, refresh] = host.querySelectorAll("button");
  const seq = n => String(BigInt(start) + BigInt(n));
  const empty = record("empty", task, seq(2));
  Object.assign(empty.rules, { sources: [], overrides: [], bytes: 0, truncated: false,
    sha256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" });
  responses.push([record()], [record("prepared", task, seq(1))], [empty],
    [{ task_id: task, start_seq: seq(3), state: "unrecorded" }], []);
  assert.equal(calls.length, 0);
  for (const after_seq of ["0", start, seq(1), seq(2), seq(3)]) {
    next.click();
    next.click();
    await tick();
    assert.deepEqual(calls.at(-1), { method: "turn_rules", params: { tree_id: tree, run_id: run, after_seq },
      expected_instance: session.connection.negotiated.instance_id });
  }
  assert.equal(calls.length, 5);
  assert.equal(host.querySelectorAll("article").length, 4);
  const headings = host.querySelectorAll("article").map(row => row.querySelector("strong").textContent);
  assert.equal(headings[0], "Main task · Turn start #" + start + " · Applied");
  assert.equal(headings[1], "Subtask 33333333… · Attempt start #" + seq(1) + " · Prepared");
  assert.doesNotMatch(headings.join(" "), /Execution #|Subtask #/);
  assert.match(host.textContent, /Applied.*Turn prompt.*system_prompt.*Merged 2 characters · Kept 2.*Cleared.*Prepared.*Empty rules.*Not recorded/);
  assert.ok(next.hidden);
  responses.push([]);
  refresh.click();
  await tick();
  assert.equal(calls.at(-1).params.after_seq, "0");
  assert.match(host.textContent, /No starts recorded/);
  assert.doesNotMatch(host.textContent, /Empty rules/);
});

test("rule responses reject excess rows, private fields, wrong roots, malformed and non-increasing cursors", async () => {
  const { rulePage } = await setup();
  const params = { tree_id: tree, run_id: run, after_seq: "0" };
  for (const page of [{}, [record(), record()], [record("applied", task)], [record("unrecorded")],
    ...[0, "0", "01", "9223372036854775808"].map(seq => [record("applied", tree, seq)])]) {
    assert.throws(() => rulePage(page, params), { code: "invalid_result" });
  }
  for (const pick of [r => r, r => r.rules, r => r.rules.sources[0], r => r.rules.delivery, r => r.rules.overrides[0]]) {
    const item = record();
    pick(item).private = "secret";
    assert.throws(() => rulePage([item], params), { code: "invalid_result" });
  }
  for (const wrap of [r => r.rules.sha256 = [r.rules.sha256], r => r.rules.sources[0].level = ["global"],
    r => r.rules.overrides[0].name = ["review"]]) {
    const item = record();
    wrap(item);
    assert.throws(() => rulePage([item], params), { code: "invalid_result" });
  }
  assert.throws(() => rulePage([record()], { ...params, after_seq: start }), { code: "invalid_result" });
});

test("rule lookup discards late results, keeps retry local, and never displays a peer error", async () => {
  const { session, ruleReader, responses, calls } = await setup("zh");
  const open = () => {
    const reader = ruleReader(session, run, start, () => session.tree === tree);
    document.body.append(reader);
    return reader;
  };
  const view = open();
  const button = view.querySelector("button");
  session.connection.negotiated.capabilities = [];
  button.click();
  await tick();
  assert.equal(calls.length, 0);
  assert.match(view.textContent, /无法读取/);
  session.connection.negotiated.capabilities.push("core");
  responses.push([record("prepared", tree, "7")]);
  button.click();
  await tick();
  assert.match(view.textContent, /读取失败/);
  const failure = Promise.withResolvers();
  responses.push(failure.promise);
  button.click();
  failure.reject({ code: "unknown", detail: "secret" });
  await tick();
  assert.doesNotMatch(view.textContent, /secret|空规则/);
  for (const change of [
    box => box.remove(), () => { session.workspace += "2"; }, () => { session.generation++; },
    () => { session.connection = { ...session.connection }; }, () => { session.tree = task; },
  ]) {
    const box = open();
    const request = Promise.withResolvers();
    responses.push(request.promise);
    box.querySelector("button").click();
    change(box);
    request.resolve([record()]);
    await tick();
    assert.equal(box.querySelectorAll("article").length, 0);
  }
});

test("binding details distinguish source and target, match context by run and binding, and keep history independent", async () => {
  const { session, liveFacts, pastFacts } = await setup();
  const usage = { run_id: run, binding_seq: "8", used_tokens: "100", window_tokens: "400" };
  const root = { tree_id: tree, run_id: run, start_seq: "5", head_seq: "9", handoff_state: "pending",
    selection: { driver: "native", role: "reviewer", model: "local/current" }, effort: "high",
    snapshots: new Map([[tree, { context_usage: usage }]]) };
  session.projection = { view: root, bindingSeq: "8" };
  session.following = true;
  session.stream = { snapshot: false, wire: { boundary: { head_seq: "9" } } };
  assert.match(liveFacts(session).textContent, /Handoff pending · Source binding.*reviewer.*high.*Unknown/);
  root.handoff_state = "unconfirmed";
  assert.match(liveFacts(session).textContent, /Handoff unconfirmed · Source binding.*Unknown/);
  root.handoff_state = "applied";
  assert.match(liveFacts(session).textContent, /Handoff applied · Target binding.*100 \/ 400 tokens/);
  usage.binding_seq = "7";
  assert.doesNotMatch(liveFacts(session).textContent, /100 \/ 400/);
  usage.binding_seq = "8";
  usage.run_id = task;
  assert.doesNotMatch(liveFacts(session).textContent, /100 \/ 400/);
  const history = new StarsElement("dl");
  pastFacts(history, [{ seq: "2", candidate: { steps: [{ reason: "selected", model: "old/model", driver: "native", effort: "low" }] } }]);
  assert.match(history.textContent, /old\/model.*low.*RoleUnknown/);
  assert.doesNotMatch(history.textContent, /current|reviewer|high/);
});

test("quote buttons follow visible hunk ranges and invalidate on group, repo, draft and request changes", async ctx => {
  const { createWorkspaceDiff, previewContent, session, get, calls, responses } = await setup();
  const list = get("diff-list"), view = get("diff-view");
  document.body.append(view);
  view.append(new StarsElement("p"), list, get("diff-refresh"), get("diff-status"), get("chat-diff-selection"));
  document.createDocumentFragment = () => new StarsElement("fragment");
  const matches = StarsElement.prototype.matches;
  ctx.mock.method(StarsElement.prototype, "matches", function(key) {
    return key === "button[data-entry]" ? this.tag === "button" && !!this.dataset.entry : matches.call(this, key);
  });
  document.createElement = tag => {
    const node = new StarsElement(tag);
    node.style.setProperty = () => {};
    return node;
  };
  const staged = "a".repeat(64), unstaged = "b".repeat(64), path = "src/test.ts";
  const text = "@@ -3,2 +4,2 @@\n same\n-old\n+new\n\\ No newline at end of file\n@@ -23 +28 @@\n-old2\n+new2\u202e\n";
  const page = id => ({ staged: [{ entry_id: staged, path, status: "M" }], unstaged: [{ entry_id: unstaged, path, status: "M" }],
    untracked: [], preview: id && { entry_id: id, kind: "text", text } });
  const quotes = [];
  let problem = "Draft is full";
  const diff = createWorkspaceDiff(session, quote => {
    if (!problem) quotes.push(quote);
    return problem;
  });
  for (const kind of ["binary", "too_large", "metadata"]) {
    const item = previewContent({ kind }, new StarsElement("div"), path, () => true, () => assert.fail());
    assert.equal(item.querySelectorAll("button").length, 0);
  }
  const buttons = () => view.querySelector("pre").querySelectorAll("button");
  responses.push(page(), page(staged), page(unstaged));
  diff.open(workspace);
  await tick();
  list.querySelectorAll("button")[0].click();
  await tick();
  const [same, old, added, old2, added2] = buttons();
  assert.equal(buttons().length, 5);
  same.onkeydown({ key: "ArrowDown", preventDefault() {} });
  assert.equal(document.activeElement, old);
  old.click();
  assert.equal(view.querySelector(".diff-quote-feedback").textContent, problem);
  problem = "";
  for (const button of [same, old, added, old2, added2]) button.click();
  assert.match(view.querySelector(".diff-quote-feedback").textContent, /Quoted in message draft/);
  assert.match(quotes[0], /Repository \. · Staged · src\/test.ts · Old 3 · New 4\n>  same/);
  assert.match(quotes[1], /Old 4\n> -old$/);
  assert.match(quotes[2], /New 5\n> \+new$/);
  assert.match(quotes[3], /Old 23\n> -old2$/);
  assert.match(quotes[4], /New 28\n> \+new2\\u\{202E\}/);
  assert.equal(calls.length, 2);
  list.querySelectorAll("button")[1].click();
  await tick();
  same.click();
  const stale = buttons()[0];
  stale.click();
  assert.match(quotes[5], /Repository \. · Unstaged/);
  const repo = workspace + "\\child";
  responses.push(page(), page(unstaged));
  diff.clear();
  diff.open(repo);
  await tick();
  list.querySelectorAll("button")[1].click();
  await tick();
  stale.click();
  const current = buttons()[0];
  current.click();
  assert.match(quotes[6], /Repository child · Unstaged/);
  session.tree = task;
  current.click();
  session.tree = tree;
  responses.push(page(), page(unstaged));
  get("diff-refresh").click();
  current.click();
  await tick();
  assert.equal(quotes.length, 7);
  assert.ok(calls.every(item => item.method === "workspace_diff"));
});

function directory(session, path, ...rows) {
  const list = { truncated: true, items: new Map(rows.map(row => [row.tree_id,
    { workspace: path, agent: "native", title: "Same title", ...row }])) };
  session.directories.set(session.directoryKey(path), list);
  for (const row of rows) session.rememberHead(row);
  return list;
}

function sync(session, id, state, pending = []) {
  session.tree = id;
  session.following = true;
  session.stream = { snapshot: false, wire: { boundary: { head_seq: start } } };
  const view = { tree_id: id, run_id: run, state, head_seq: start, selection: { driver: "native" },
    tree_state: [{ task_id: id, state }], pending };
  session.projection = { view, bindingSeq: "1" };
  return view;
}

function queue(env, rows = []) {
  const { session, createReviewQueue } = env;
  const visits = [];
  const desk = {
    show() {},
    summary: id => rows.find(row => row.tree_id === id),
    conversations: () => rows.map(row => ({ row, statusHead: row.statusHead ?? row.head_seq, current: () => rows.includes(row) })),
  };
  const go = {
    openTree(id, { workspace: path }) {
      session.generation++;
      session.workspace = path;
      session.tree = id;
      session.opening = true;
      session.following = false;
      session.projection = null;
      visits.push([id, path]);
    },
    progress: { reveal: () => visits.push("progress") },
    pendingTarget: () => ({ key: "card", wrap: false, open: () => visits.push("card") }),
    focusLost: () => visits.push("lost"),
    failed: () => visits.push("tasks"),
    turn: () => visits.push("turn"),
  };
  const review = createReviewQueue(session, desk, go, () => true);
  const list = document.body.querySelector(".review-queue");
  document.body.querySelector(".review-open").click();
  return { go, review, visits, list };
}

test("the review queue uses only loaded projects, deduplicates by tree and checks the destination again after navigation", async () => {
  const env = await setup();
  const { session, calls } = env;
  const other = "C:\\other";
  const root = sync(session, tree, "running", [{ kind: "question", id: "1" }, { kind: "approval", id: "2" }]);
  root.tree_state.push({ task_id: task, parent_task_id: tree, state: "failed" });
  directory(session, other, { tree_id: task, state: "failed", head_seq: start },
    { tree_id: stars, state: "failed", head_seq: start, tree_kind: "workflow" });
  directory(session, workspace, { tree_id: tree, state: "completed", head_seq: "3" },
    { tree_id: task, state: "waiting", head_seq: "4" });
  session.markWorkflowTree(stars);
  const row = { tree_id: stars, workspace: other, workspace_key: session.directoryKey(other),
    head_seq: start, title: "Flow", status: "needs_decision" };
  const { visits, review, list } = queue(env, [row]);
  assert.match(list.textContent, /Loaded projects and chats only/);
  assert.equal(list.querySelectorAll("section").length, 2);
  assert.equal(list.querySelectorAll(".review-item").length, 3);
  assert.match(list.textContent, /Pending approval 1 · Pending answer 1/);
  assert.match(list.textContent, /1 failed subtask/);
  assert.match(list.textContent, /Decision needed/);
  assert.equal(calls.length, 0);
  const turn = list.querySelectorAll("button").find(button => button.textContent.includes("Turn failed"));
  turn.click();
  assert.deepEqual(visits, [[task, other]]);
  sync(session, task, "completed").head_seq = "9007199254740994";
  session.opening = false;
  review.update();
  assert.deepEqual(visits, [[task, other]], "a completed turn cannot inherit the failure focus");
  assert.equal(calls.length, 0);
});

test("removed, archived, retired, superseded or inaccessible results cannot move the user", async () => {
  const env = await setup();
  const { session } = env;
  const path = "C:\\other";
  const rows = directory(session, path, { tree_id: task, state: "failed", head_seq: "4" });
  const { visits, review, list } = queue(env);
  const failure = () => list.querySelector(".status-failed");
  const old = failure();
  rows.items.get(task).state = "completed";
  old.click();
  assert.equal(failure(), undefined);
  rows.items.get(task).state = "failed";
  review.update();
  session.rememberHead({ tree_id: task, head_seq: "5" });
  failure().click();
  assert.equal(failure(), undefined);
  rows.items.get(task).head_seq = "5";
  for (const set of [session.removed, session.deleting]) {
    review.update();
    set.add(task);
    failure().click();
    assert.equal(failure(), undefined);
    set.delete(task);
  }
  review.update();
  rows.stale = true;
  failure().click();
  assert.equal(failure(), undefined);
  rows.stale = false;
  review.update();
  session.connection.negotiated.capabilities = [];
  failure().click();
  assert.equal(failure(), undefined);
  session.connection.negotiated.capabilities = ["core"];
  review.update();
  session.rememberHead({ tree_id: task, head_seq: "6", archived_at: "2026-01-01T00:00:00Z" });
  failure().click();
  assert.equal(failure(), undefined);
  assert.deepEqual(visits, []);
});

test("Stars only counts explicit failed nodes and unknown routes to verification, with no writes", async () => {
  const env = await setup("zh");
  const { session, main, calls } = env;
  session.markWorkflowTree(stars);
  main.dataset.panel = "workflow";
  sync(session, stars, "failed");
  const row = { tree_id: stars, workspace, workspace_key: session.directoryKey(workspace),
    head_seq: start, title: "星链", status: "terminated" };
  const { visits, review, list, go } = queue(env, [row]);
  for (const state of ["terminated", "completed", "between_turns", "running"]) {
    row.status = state;
    review.update();
    assert.equal(list.querySelectorAll(".review-item").length, 0);
  }
  row.status = "unknown";
  review.update();
  assert.match(list.textContent, /待核实/);
  list.querySelector(".status-pending").click();
  assert.deepEqual(visits, ["progress"]);
  go.progress.current = { tree_id: stars, head_seq: start, state: { terminated: true },
    nodes: new Map([["a", { status: "failed" }], ["b", { status: "cancelled" }]]) };
  review.open();
  assert.match(list.textContent, /失败节点 1/);
  row.status = "completed";
  row.statusHead = "9007199254740994";
  review.update();
  assert.equal(list.querySelectorAll(".review-item").length, 0, "a later observed graph retires the older node failure");
  row.statusHead = start;
  review.update();
  session.rememberHead({ tree_id: stars, head_seq: "9007199254740994" });
  list.querySelector(".status-failed").click();
  assert.equal(list.querySelectorAll(".review-item").length, 0);
  assert.deepEqual(visits, ["progress"]);
  assert.equal(calls.length, 0);
});
