import assert from "node:assert/strict";
import { test } from "node:test";
import { source, starsDOM } from "./test-bundle.mjs";

const { read_task_notebook } = await source("bridge");
const { protocolMajor: major, protocolMinor: minor } = await source("types");
const ack = { major, minor, mode: "ephemeral", instance_id: "1".repeat(32), capabilities: ["core"] };
const query = { workspace: "project", tree_id: "a".repeat(32), head_seq: "9007199254740993", section: "plan", offset: 0 };
const item = { author: "model", kind: "plan", seq: query.head_seq, text: "任务", version: "2" };
const page = { ...query, version: "2", items: [item], next_offset: 1 };

function bridge(mock) {
  globalThis.window = { setTimeout, clearTimeout, __STARSCODE_SYSTEM_LANGUAGE__: "en", __TAURI_INTERNALS__: {
    async invoke(method, args) {
      assert.equal(method, "read_task_notebook");
      const payload = args.__TAURI_TO_IPC_KEY__();
      assert.deepEqual(args.__TAURI_TO_IPC_KEY__(), {});
      assert.equal(payload.expected_instance, ack.instance_id);
      return mock(JSON.parse(payload.params));
    },
  } };
}

test("notebook bridge binds the query, exact sequences, author and cursor and strips private errors", async () => {
  let reply = page, calls = 0, live = true;
  bridge(params => { ++calls; assert.deepEqual(params, query); return reply; });
  const read = (params = query) => read_task_notebook({ params, ack, current: () => live });
  for (const patch of [{ recipient: "other" }, { section: "all" }, { offset: -1 }, { offset: 0.1 },
    { tree_id: "elsewhere" }, { head_seq: "01" }, { head_seq: 9 }, { workspace: " " }]) {
    await assert.rejects(read({ ...query, ...patch }), { code: "invalid_argument" });
  }
  assert.equal(calls, 0);
  assert.deepEqual(await read(), page);
  for (const patch of [{ workspace: "elsewhere" }, { tree_id: "b".repeat(32) }, { head_seq: "9007199254740992" },
    { section: "notes" }, { offset: 1 }, { next_offset: null }, { next_offset: 2 }, { next_offset: 0 }, { version: "0" },
    { version: 2 }, { path: "secret" }, { items: [] }, { items: [null] },
    ...[{ author: "core" }, { kind: "data" }, { seq: 7 }, { seq: "9007199254740994" }, { version: "02" },
      { text: "\ud800" }, { text: "文".repeat(3334) }, { private: true }].map(change => ({ items: [{ ...item, ...change }] }))]) {
    reply = { ...page, ...patch };
    await assert.rejects(read(), { code: "invalid_result" });
  }
  bridge(() => { throw { code: "head_conflict", detail: "private", failure: { message: "private" } }; });
  await assert.rejects(read(), err => { assert.deepEqual(err, { code: "head_conflict" }); return true; });
  bridge(() => { live = false; return page; });
  await assert.rejects(read(), { code: "instance_changed" });
});

test("workflow evidence requires workflows, the recorded author and a progress or overview page", async () => {
  for (const [kind, author] of [["acceptance", "core"], ["followup", "model"], ["decision_request", "model"]]) {
    for (const section of ["progress", "overview", "requirements"]) {
      const params = { ...query, section };
      const row = { ...item, kind, author };
      bridge(() => ({ ...params, version: query.head_seq, items: [row] }));
      const read = capabilities => read_task_notebook({ params, ack: { ...ack, capabilities }, current: () => true });
      await assert.rejects(read(["core"]), { code: "invalid_result" });
      if (section === "requirements") await assert.rejects(read(["core", "workflows"]), { code: "invalid_result" });
      else assert.equal((await read(["core", "workflows"])).items[0].kind, kind);
      row.author = author === "model" ? "core" : "model";
      await assert.rejects(read(["core", "workflows"]), { code: "invalid_result" });
    }
  }
});

async function reader() {
  const { get } = starsDOM();
  const trigger = get("notebook-trigger"), panel = get("task-notebook");
  document.body.append(trigger, panel);
  const pending = [];
  bridge(params => new Promise(resolve => pending.push({ params, resolve })));
  const session = {
    generation: 1, workspace: query.workspace, selectedTree: query.tree_id, caughtUp: true,
    root: { tree_id: query.tree_id, head_seq: query.head_seq }, connection: { status: "connected", negotiated: structuredClone(ack) },
    allows() { return this.connection.status === "connected"; },
    supports(group) { return this.connection.negotiated.capabilities.includes(group); },
    isRemoved() { return false; },
    selectionGuard() { const generation = this.generation; return () => this.generation === generation; },
  };
  let release;
  const inspector = {
    available: () => true,
    show(view, origin, name, cleanup) { assert.equal(view, panel); panel.hidden = false; release = cleanup; },
    hide() { release(); panel.hidden = true; },
  };
  const { createTaskNotebook } = await source("task-notebook");
  const update = createTaskNotebook(session, inspector);
  update();
  const respond = async ({ params, resolve }, items, extra = {}) => {
    resolve({ ...params, items, version: params.section === "plan" ? item.version : params.head_seq, ...extra });
    await new Promise(resolve => setImmediate(resolve));
  };
  return { session, trigger, panel, get, pending, respond, update };
}

test("progress shortcuts open only the requested notebook page and distinguish the source, version and evidence", async () => {
  const { panel, get, pending, respond, session, update } = await reader();
  const records = get("workflow-records"), request = get("workflow-request");
  session.workflowTree = true;
  session.connection.negotiated.capabilities.push("workflows");
  update();
  update.progress({ workspace: query.workspace, tree_id: query.tree_id, instance_id: ack.instance_id,
    state: {}, pending: { reason: "supervisor_request" } }, () => {});
  assert.equal(records.hidden, false);
  assert.equal(request.hidden, false);
  assert.equal(pending.length, 0);
  const [requirements, deliveries, acceptance] = records.querySelectorAll("button");
  requirements.click();
  assert.equal(pending[0].params.section, "requirements");
  await respond(pending[0], [{ ...item, kind: "input", author: "user", text: "Fix the export" }]);
  assert.match(panel.textContent, /Task requirements.*User.*Fix the export/);
  const rows = [
    { ...item, kind: "node", author: "core", text: "export #2" },
    { ...item, kind: "report", text: "ready" },
    { ...item, kind: "followup", text: "read-only evidence" },
    { ...item, kind: "acceptance", author: "core", text: "Requirement #1 · Failed (supervisor judgment) · missing comparison" },
    { ...item, kind: "decision_request", text: "Scope and fees" },
    { ...item, kind: "tool", author: "core", text: "status" },
  ];
  for (const [index, [button, title]] of [[deliveries, "Planet deliveries"], [acceptance, "Acceptance results"], [request, "Human decisions"]].entries()) {
    button.click();
    const read = pending[index + 1];
    assert.equal(read.params.section, "progress");
    await respond(read, rows, { next_offset: rows.length });
    const grouped = panel.querySelector(".notebook-groups");
    assert.equal(grouped.querySelector("summary").textContent, title);
    assert.deepEqual(grouped.querySelectorAll("details").map(d => d.open), [true, false, false, false]);
    assert.match(grouped.textContent, /Core · Acceptance record.*v2.*Requirement #1.*supervisor judgment.*missing comparison/);
    assert.match(grouped.textContent, /Model · Read-only follow-up.*read-only evidence/);
    assert.match(grouped.textContent, /Model · Decision requested by the star.*Scope and fees/);
  }
  panel.querySelector(".notebook-pager").children.at(-1).click();
  assert.equal(pending[4].params.offset, rows.length);
  session.connection.negotiated.capabilities.pop();
  update();
  assert.ok(records.hidden && request.hidden && panel.hidden);
  await respond(pending[4], rows);
  assert.equal(panel.textContent, "");
});

test("notebook reads on demand, joins fragments, renders inert steps, and pages under one version", async () => {
  const { trigger, panel, get, pending, respond } = await reader();
  assert.equal(pending.length, 0);
  trigger.click();
  get("notebook-plan").click();
  const [overview, first] = pending;
  assert.deepEqual(first.params, query);
  await respond(first, [{ ...item, text: "- [x" }, { ...item, text: "] <img>\n- [ ] 📎\n- [?] review\n- [~] live" }], { next_offset: 2 });
  await respond(overview, [{ ...item, text: "obsolete" }]);
  assert.doesNotMatch(panel.textContent, /obsolete/);
  assert.deepEqual(panel.querySelectorAll(".notebook-step").map(row => row.textContent),
    ["Done<img>", "To do📎", "To verifyreview", "In progresslive"]);
  assert.equal(panel.querySelectorAll("input, img").length, 0);
  const more = panel.querySelector(".notebook-pager").children.at(-1);
  more.focus();
  more.click();
  assert.equal(document.activeElement.id, "notebook-page");
  assert.equal(pending[2].params.offset, 2);
  await respond(pending[2], [{ ...item, text: "文".repeat(500) }]);
  assert.ok(panel.querySelector("details"));
  panel.querySelector(".notebook-pager").children[0].click();
  assert.equal(pending[3].params.offset, 0);
  await respond(pending[3], [{ ...item, version: "3", text: "other version" }], { version: "3" });
  assert.doesNotMatch(panel.textContent, /other version/);
  assert.match(panel.textContent, /Retry/);
});

test("notebook discards old heads and late pages across reopen, selection, removal and disconnect", async () => {
  const { session, trigger, panel, pending, respond, update } = await reader();
  trigger.click();
  await respond(pending[0], [{ ...item, text: "revoked" }]);
  assert.match(panel.textContent, /revoked/);
  session.root.head_seq = "9007199254740994";
  update();
  assert.doesNotMatch(panel.textContent, /revoked/);
  trigger.click();
  trigger.click();
  session.generation++;
  update();
  assert.equal(panel.hidden, true);
  trigger.click();
  await respond(pending[1], [{ ...item, text: "late" }]);
  assert.doesNotMatch(panel.textContent, /late/);
  await respond(pending[2], [{ ...item, text: "current" }]);
  assert.match(panel.textContent, /current/);
  session.deleteBlocked = true;
  update();
  assert.equal(panel.textContent, "");
  assert.equal(trigger.hidden, true);
  session.deleteBlocked = false;
  session.workflowTree = true;
  update();
  assert.equal(trigger.hidden, true);
  session.connection.negotiated.capabilities.push("workflows");
  update();
  assert.equal(trigger.hidden, false);
  trigger.click();
  assert.ok(panel.querySelector("#notebook-supplement"));
  session.connection.status = "disconnected";
  update();
  await respond(pending[3], [{ ...item, text: "disconnected" }]);
  assert.equal(panel.textContent, "");
  assert.equal(trigger.hidden, true);
});
