import assert from "node:assert/strict";
import { test } from "node:test";
import { source, starsDOM, menuItems, enterKey } from "./test-bundle.mjs";

globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: "zh", setTimeout, clearTimeout });
starsDOM();
const { workflow_preflight, workflow_start } = await source("bridge");
const { workflowReport } = await source("workflow-diagnostics");
const { connectTaskSummary } = await source("workflow-summary");
const { allows, supports } = (await source("session")).ThreadSession.prototype;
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

const button = (root, text) => root.querySelectorAll("button").find(node => node.textContent.includes(text));

test("preflight budgets require opt-in, preserve decimal strings and merge repeated fallback limits", async () => {
  const { fallbackSummary } = await source("model-budget");
  const budget = { context_window: "18014398509481985", max_tokens: "8192", context_source: "explicit", output_source: "fallback", catalog_matched: false };
  const answer = report(narrowed.map(node => ({ ...node, budget: { ...budget } })));
  window.__TAURI_INTERNALS__ = { invoke: async () => answer };
  const run = include_budget => workflow_preflight({ ack, params: { workspace, workflow_ref: ref, include_budget }, expected_node_ids: [star, planet] });
  await assert.rejects(run(false), { code: "protocol_error" });
  const result = await run(true);
  assert.match(workflowReport(result, graph()).textContent, /18,014,398,509,481,985/);
  assert.equal(fallbackSummary(result).split("8,192").length, 2);
  for (const extra of [{ max_tokens: 8192 }, { max_tokens: "08192" }, { clipped_by: "invalid" }, { secret: "extra" }]) {
    answer.nodes[0].budget = { ...budget, ...extra };
    await assert.rejects(run(true), { code: "protocol_error" });
  }
});

test("permission preflight requires the exact ordered grants, requested model, effects, recipients and gate exclusions", async () => {
  const gate = "approve";
  const ids = [star, planet, gate];
  const selected = ids.slice(0, 2).map(node_id => ({ node_id, intent: "prefer_read_only" }));
  const params = { workspace, workflow_ref: ref, main_model: "cli/a", permission_intents: selected, share_task_reports: true };
  const permission_plan = { digest: revision, share_scope: "d".repeat(64), share_task_reports: true, requires_confirmation: true,
    nodes: selected.map((choice, i) => ({ ...choice, driver: "codex", model: "cli/a", mode: "agent", read_only: "instruction",
      permissions: ["file_write", "mcp", "shell", ...(i ? [] : ["task"])], added_permissions: ["file_write", "mcp", "shell"] })) };
  const good = { ...report([{ ...narrowed[1], driver: "codex" }, { ...narrowed[0], driver: "codex" },
    { node_id: gate, state: "conditional", reason: "human_approval_required" }]), permission_plan };
  let reply = good;
  let calls = 0;
  window.__TAURI_INTERNALS__ = { async invoke(method, request) {
    calls++;
    assert.equal(method, "workflow_preflight");
    assert.ok(!JSON.parse(request.params).accepted_permission_digest);
    return reply;
  } };
  const check = (value = params) => workflow_preflight({ ack, params: value, expected_node_ids: ids });
  assert.deepEqual(await check(), good);
  for (const edit of [
    r => delete r.permission_plan, r => r.permission_plan = null,
    r => r.permission_plan.digest = "F".repeat(64), r => r.permission_plan.share_task_reports = false,
    r => delete r.permission_plan.share_scope, r => r.permission_plan.share_scope = "A".repeat(64),
    r => r.permission_plan.requires_confirmation = false, r => r.permission_plan.unknown = true,
    r => r.permission_plan.nodes.reverse(), r => r.permission_plan.nodes.pop(),
    r => r.permission_plan.nodes.push({ ...permission_plan.nodes[1], node_id: gate }),
    r => r.nodes[1] = { ...blocked[0], driver: "codex" },
    ...[{ model: "cli/b" }, { model: "" }, { driver: "native" }, { intent: "execute" }, { read_only: "enforced" },
      { mode: "plan" }, { extra: 1 }, { added_permissions: ["task"] }, { added_permissions: ["shell", "mcp"] },
      { permissions: ["task"] }, { permissions: ["file_write", "file_write", "mcp", "shell", "task"] },
      { added_permissions: null }].map(extra => r => Object.assign(r.permission_plan.nodes[0], extra)),
  ]) {
    reply = structuredClone(good);
    edit(reply);
    await assert.rejects(check, { code: "protocol_error" });
  }
  reply = good;
  await assert.rejects(() => check({ workspace, workflow_ref: ref }), { code: "protocol_error" });
  await assert.rejects(() => check({ ...params, permission_intents: [...selected, { node_id: gate, intent: "execute" }] }), { code: "protocol_error" });
  const before = calls;
  const start = values => workflow_start({ ack, current: () => true, requiresImageOutput: false, params: { input: "Go", ...values } });
  await assert.rejects(() => check({ ...params, strict_acceptance: true }), { code: "invalid_argument" });
  for (const strict_acceptance of [null, "true", 0]) {
    await assert.rejects(() => start({ workspace, workflow_ref: ref, strict_acceptance }), { code: "write_not_submitted" });
  }
  for (const invalid of [
    { share_task_reports: 1 }, { share_task_reports: null }, { review_sharing: null }, { review_sharing: "true" },
    { permission_intents: null }, { permission_intents: [null] },
    { permission_intents: [selected[0], selected[0]] }, { permission_intents: [{ ...selected[0], intent: "other" }] },
    { permission_intents: [{ ...selected[0], extra: true }] }, { accepted_permission_digest: "forged" },
  ]) {
    await assert.rejects(() => check({ ...params, ...invalid }), { code: "invalid_argument" });
    await assert.rejects(() => start({ ...params, ...invalid }), { code: "write_not_submitted" });
  }
  await assert.rejects(() => check({ ...params, permission_intents: [{ node_id: "unknown", intent: "execute" }] }), { code: "invalid_argument" });
  await assert.rejects(() => check({ ...params, accepted_permission_digest: revision }), { code: "invalid_argument" });
  await assert.rejects(() => start(params), { code: "write_not_submitted" });
  await assert.rejects(() => start({ workspace, workflow_ref: ref, permission_intents: selected }), { code: "write_not_submitted" });
  await assert.rejects(() => start({ workspace, workflow_ref: ref, review_sharing: true }), { code: "write_not_submitted" });
  await assert.rejects(() => start({ workspace, workflow_ref: ref, accepted_permission_digest: revision }), { code: "write_not_submitted" });
  assert.equal(calls, before);
});

test("a native parent may cover a chosen official child only within an explicit, complete permission plan", async () => {
  const params = { workspace, workflow_ref: ref, permission_intents: [star, planet].map(node_id => ({ node_id, intent: "execute" })) };
  const parent = { node_id: star, intent: "execute", driver: "native", model: "a/parent", mode: "agent", read_only: "none",
    permissions: ["file_write", "mcp", "shell", "task"], added_permissions: ["mcp"] };
  const child = { ...parent, node_id: planet, driver: "claude", model: "cli/child", permissions: parent.permissions.slice(0, -1) };
  const answer = { ...report([{ ...narrowed[0], driver: "claude" }, narrowed[1]]),
    permission_plan: { digest: revision, share_scope: "d".repeat(64), share_task_reports: false, requires_confirmation: true, nodes: [child, parent] } };
  window.__TAURI_INTERNALS__ = { async invoke() { return answer; } };
  const check = () => workflow_preflight({ ack, params, expected_node_ids: [star, planet] });
  assert.deepEqual(await check(), answer);
  child.driver = answer.nodes[0].driver = "native";
  child.added_permissions = [];
  await assert.rejects(check, { code: "protocol_error" });
  parent.added_permissions = [];
  answer.permission_plan.requires_confirmation = false;
  child.driver = answer.nodes[0].driver = "acp";
  await assert.rejects(check, { code: "protocol_error" });
  child.driver = answer.nodes[0].driver = "native";
  parent.permissions = ["task"];
  await assert.rejects(check, { code: "protocol_error" });
});

test("diagnostics use the original nodes and offer targeted repairs without changing the graph", () => {
  const g = graph();
  const original = structuredClone(g);
  const locations = [];
  const render = nodes => workflowReport(report(nodes), g, where => locations.push(where));
  const view = render(blocked);
  assert.match(view.textContent, /工作区.*角色版本.*生效.*重新预检/);
  assert.match(view.textContent, /只补 Task.*general \+ agent.*Shell/);
  assert.match(view.textContent, /测试验证.*parent_delegation_blocked/);
  button(view, "star_task_missing").onclick();
  button(view, "task_summary").click();
  assert.equal(button(view, "star_task_missing").dataset.state, "blocked");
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
  const { panel, get, directory } = starsDOM();
  const { createWorkflows, createWorkflowStart } = await source("workflows", 'export { createWorkflowStart } from "./workflow-start";');
  const negotiated = structuredClone(ack);
  const session = { allows, supports, projectFor() {}, workspace, generation: 1, connection: { status: "connected", negotiated } };
  const calls = [];
  let answer = report();
  window.__TAURI_INTERNALS__ = { async invoke(method, data) {
    calls.push(method);
    const params = typeof data.params === "string" ? JSON.parse(data.params) : data.params;
    if (method === "workflow_global_workspace") return folder;
    if (method === "workflows_list") return { workflows: params.scope === ref.scope
      ? [{ ...ref, display_name: "检查", state: "active" }] : [], truncated: false };
    if (method === "workflow_get") return { scope: ref.scope, revision, workflow: graph() };
    if (method === "workflow_preflight") {
      if (!params.review_sharing || answer.nodes === blocked) return answer;
      return { ...answer, permission_plan: { digest: revision, share_scope: "d".repeat(64), share_task_reports: false, requires_confirmation: false,
        nodes: answer.nodes.map(({ node_id }) => ({ node_id, driver: "native", model: "a/default", mode: "agent", read_only: "none",
          permissions: node_id === star ? ["task"] : [], added_permissions: [] })) } };
    }
    assert.fail(method);
  } };
  const starts = createWorkflowStart(session, assert.fail);
  const form = get("workflow-launch");
  let consoleSelected = false;
  starts.onUse((selected, folder) => {
    assert.equal(consoleSelected, true);
    assert.deepEqual(selected, ref);
    assert.equal(folder, workspace);
    starts.inline(selected, form, folder);
  });
  const ui = createWorkflows(session, starts, () => { consoleSelected = true; }, { unfinished: () => [] }, assert.fail);
  ui.update();
  ui.open();
  await tick();
  menuItems(directory.querySelector(".stars-row").parentElement.querySelector(".context-trigger"))[4].click();
  await tick();
  assert.ok(panel.querySelector(".workflow-report"));
  const actions = panel.querySelector(".workflow-heading");
  await actions.querySelector(".quiet").onclick();
  button(panel, "star_task_missing").click();
  assert.match(document.activeElement.textContent, /全局.*规划/);
  actions.querySelector(".primary").click();
  await tick();
  assert.equal(panel.querySelector("dialog"), undefined);
  const input = form.querySelector("textarea");
  input.value = "检查";
  input.oninput();
  assert.match(form.textContent, /star_task_missing/);
  assert.equal(form.querySelector("details").open, false);
  const blocker = form.querySelector(".workflow-start-blocker");
  assert.equal(blocker.hidden, false);
  button(blocker, "查看详情").click();
  assert.ok(form.querySelector("details").open);
  const footer = form.querySelector("footer");
  const send = footer.querySelector(".primary");
  assert.ok(send.disabled);
  assert.equal(enterKey(input), true);
  assert.ok(!calls.includes("workflow_start"));
  answer = report(narrowed);
  button(form, "star_task_missing").click();
  assert.match(document.activeElement.textContent, /全局.*规划/);
  footer.querySelectorAll("button").find(item => item.title === "重新预检").click();
  await tick();
  assert.match(form.textContent, /parent_permission_narrowed.*task_summary/);
  assert.equal(input.value, "检查");
  assert.equal(send.disabled, true);
  const off = form.querySelector(".workflow-share").querySelectorAll("input")[1];
  off.checked = true;
  off.onchange();
  await tick();
  assert.equal(send.disabled, false);
  starts.reset();
  assert.equal(starts.direct.draftFor(workspace, ref).input, "检查");
  menuItems(directory.querySelector(".context-trigger")).find(entry => entry.textContent === "编辑").click();
  await tick();
  const editor = panel.querySelector(".workflow-management");
  const inspector = editor.querySelector(".workflow-inspector");
  assert.equal(inspector.hidden, true);
  editor.querySelector(".workflow-graph-problem").click();
  assert.equal(inspector.hidden, false);
  assert.equal(document.activeElement, inspector.querySelector(".workflow-role-line").querySelector("button"));
  const menu = editor.querySelector(".workflow-graph-toolbar").querySelectorAll(".context-trigger").at(-1);
  menuItems(menu)[2].click();
  await tick();
  const output = editor.querySelector(".workflow-sheet").querySelector(".workflow-report");
  assert.equal(button(output, "parent_permission_narrowed").dataset.state, "conditional");
  button(output, "task_summary").click();
  assert.equal(editor.querySelector(".workflow-sheet"), undefined);
  assert.match(editor.querySelector(".workflow-summary-repair").textContent, /#2/);
  assert.deepEqual(calls.filter(name => !["workflows_list", "workflow_get"].includes(name)),
    Array(7).fill("workflow_preflight"));
});

test("without the workflow group the saved graph cannot open a launch or request preflight", async () => {
  const negotiated = { ...ack, capabilities: ["core"] };
  const session = { allows, supports, projectFor() {}, workspace, generation: 1, connection: { status: "connected", negotiated } };
  const saved = { scope: ref.scope, revision, workflow: graph() };
  const { panel } = starsDOM();
  const { createWorkflowStart } = await source("workflow-start");
  const ui = createWorkflowStart(session, assert.fail);
  const calls = [];
  window.__TAURI_INTERNALS__ = { async invoke(method) { calls.push(method); return folder; } };
  ui.mount({ workspace, ref, saved, current: () => true, effective: async () => saved }, panel, () => 0, assert.fail);
  const run = panel.querySelector(".primary");
  assert.ok(run.disabled);
  assert.equal(run.onclick, undefined);
  assert.equal(panel.querySelector("dialog"), undefined);
  assert.deepEqual(calls, []);
});
