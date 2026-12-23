import assert from "node:assert/strict";
import { test } from "node:test";
import { source, starsDOM, StarsElement } from "./test-bundle.mjs";

const tick = () => new Promise(resolve => setImmediate(resolve));
const target = { persistent: true, workspace: "C:\\project", scope: "global", kind: "provider",
  id: "a", resource: "config", location: "project · provider · a" };
const receipt = { method: "config_apply", request_id: "a".repeat(32), origin_instance: "b".repeat(32) };
const extra = 'export { originalFields, draftFields, captureFields, suppliedField, hydrateFields } from "./settings-draft";'
  + 'export { safeFields } from "./stars-edits";';

async function setup() {
  const data = new Map(), timers = new Map();
  let sequence = 0;
  globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: "en", setTimeout(run, delay) {
    assert.equal(delay, 450);
    timers.set(++sequence, run);
    return sequence;
  }, clearTimeout(id) { timers.delete(id); } });
  globalThis.localStorage = {
    get length() { return data.size; }, key: i => [...data.keys()][i], getItem: key => data.get(key) ?? null,
    setItem: (key, value) => data.set(key, value), removeItem: key => data.delete(key),
  };
  async function start() {
    const ui = await source("edit-queue", extra);
    ui.editConnection("persistent");
    return ui;
  }
  return { data, timers, start, ...await start() };
}

test("coalesces only unsent generations and advances the same object's verified baseline", async () => {
  const ui = await setup();
  const edit = ui.openEdit(target, "r1");
  const first = Promise.withResolvers(), second = Promise.withResolvers();
  const calls = [];
  function change(value, pending) {
    const raw = { value };
    edit.change(raw, raw, { run: async ctx => {
      calls.push([value, ctx.base]);
      ctx.remember(receipt);
      assert.deepEqual(edit.read().receipt, receipt);
      ctx.applied(await pending.promise);
    } });
    raw.value = "mutated";
  }
  change("a", first);
  change("ab", first);
  assert.equal(ui.timers.size, 1);
  assert.equal(edit.read().raw.value, "ab");
  edit.flush();
  assert.equal(edit.discard(), false);
  change("abc", second);
  edit.flush();
  assert.deepEqual(calls, [["ab", "r1"]]);
  first.resolve("r2");
  await tick();
  assert.equal(edit.read().raw.value, "abc");
  assert.deepEqual(calls, [["ab", "r1"], ["abc", "r2"]]);
  second.resolve("r3");
  await tick();
  assert.equal(edit.read(), undefined);
  assert.equal(ui.data.size, 0);
});

test("unknown receipts lock the shared configuration across projects and survive restart without replay", async () => {
  const ui = await setup();
  const edit = ui.openEdit(target, "r1");
  let writes = 0;
  edit.change({ name: "typing", password: "private" }, { name: "typing" }, { immediate: true, missing: true,
    run: async ctx => { writes++; ctx.remember(receipt); ctx.unknown("check"); } });
  await tick();
  assert.doesNotMatch(JSON.stringify([...ui.data]), /private|password/);
  assert.equal(ui.retainedEdits()[0].discard(), false);
  const next = await ui.start();
  assert.equal(next.checkpoint().blockers.length, 1);
  const other = next.openEdit({ ...target, workspace: "D:\\other", kind: "mcp" }, "r1");
  other.change({ id: "new" }, { id: "new" }, { immediate: true, run: async () => { writes++; } });
  assert.equal(other.blocked(), true);
  assert.equal(writes, 1);
  assert.equal(next.openEdit({ ...target, workspace: "c:/PROJECT/" }, "r1").read(), undefined);
  const restored = next.openEdit({ ...target, workspace: "c:/project/" }, "r1");
  assert.equal(restored.read().missing, true);
  assert.deepEqual(restored.read().raw, { name: "typing" });
  assert.deepEqual(restored.read().receipt, receipt);
  restored.verify(async ctx => ctx.unknown("pending"));
  await tick();
  assert.equal(restored.discard(), false);
  assert.equal(restored.setResource("config"), true);
  assert.equal(restored.setResource("other"), false);
  restored.verify(async ctx => ctx.applied("r2"));
  await tick();
  assert.equal(other.blocked(), false);
  assert.equal(writes, 1);
  assert.equal(next.checkpoint().blockers.length, 1);
});

test("independent drafts retain their chosen resource and verification advances the live handle", async () => {
  const ui = await setup();
  const draft = { ...target, kind: "profile", draftId: "draft", resource: "temporary" };
  const handle = ui.openEdit(draft, "absent");
  handle.change({ id: "name" }, { id: "name" });
  assert.equal(handle.setResource("profile/name"), true);
  const next = await ui.start();
  const address = { workspace: target.workspace, scope: target.scope, id: target.id, draftId: "draft" };
  assert.deepEqual(next.retainedTargets("profile", true), [address]);
  assert.deepEqual(next.retainedTargets("profile", false), []);
  assert.deepEqual(next.retainedTargets("workflow-start", true), []);
  const current = next.openEdit(draft, "absent");
  const sibling = next.openEdit({ ...draft, draftId: "second", resource: "profile/name" }, "r1");
  current.change({ id: "name" }, { id: "name" }, { immediate: true, run: async ctx => {
    assert.equal(current.setResource("other"), false);
    ctx.remember({ ...receipt, method: "profile_save" });
    ctx.unknown("check");
  } });
  await tick();
  assert.equal(sibling.blocked(), true);
  assert.deepEqual(next.retainedTargets("profile", true), [address]);
  current.verify(async ctx => ctx.applied("r1"));
  await tick();
  assert.deepEqual(next.retainedTargets("profile", true), []);
  assert.equal(current.setResource("access_token=private"), true);
  current.change({ id: "name" }, { id: "name" });
  assert.equal(current.read().base, "r1");
  assert.doesNotMatch(JSON.stringify([...ui.data]), /access_token|private/);
});

test("cancelled fires once per rejected or retired job and never after dispatch", async () => {
  const ui = await setup();
  const a = ui.openEdit(target, "r1");
  const b = ui.openEdit({ ...target, id: "b" }, "r1");
  const cancelled = [];
  const submit = (edit, name, immediate = false) => edit.change({}, {}, {
    immediate, cancelled: () => cancelled.push(name), run: async () => assert.fail("cancelled job was run"),
  });
  assert.ok(ui.freeze(ui.checkpoint().generation));
  submit(a, "frozen");
  ui.resume();
  submit(a, "replaced");
  submit(a, "paused");
  a.pause("stop");
  a.pause("again");
  submit(ui.openEdit(target, "r2"), "conflict");
  submit(a, "disconnect");
  ui.editConnection();
  ui.editConnection("persistent");
  submit(a, "discard");
  a.discard();
  const first = Promise.withResolvers();
  a.change({}, {}, { immediate: true, cancelled: () => cancelled.push("started"),
    run: async ctx => { ctx.remember(receipt); await first.promise; ctx.unknown("lost"); } });
  submit(b, "locked at dispatch", true);
  first.resolve();
  await tick();
  submit(b, "locked on entry", true);
  const badKey = [...ui.data.keys()].find(key => key.includes('"b"'));
  ui.data.set(badKey, "damaged");
  const next = await ui.start();
  submit(next.openEdit({ ...target, id: "b" }, "r1"), "damaged");
  assert.deepEqual(cancelled, ["frozen", "replaced", "paused", "conflict", "disconnect", "discard",
    "locked at dispatch", "locked on entry", "damaged"]);
});

test("Settings rechecks the live editor lock and notifies only after external discard succeeds", async () => {
  const ui = await setup();
  const edit = ui.openEdit(target, "r1");
  let busy = false, removed = 0;
  edit.setDiscardHandler({ locked: () => busy, discarded: () => removed++ });
  edit.change({ title: "draft" }, { title: "draft" });
  const row = ui.retainedEdits()[0];
  busy = true;
  assert.equal(ui.retainedEdits()[0].locked, true);
  assert.equal(row.discard(), false);
  assert.equal(removed, 0);
  busy = false;
  assert.equal(row.discard(), true);
  assert.equal(row.discard(), false);
  assert.equal(removed, 1);
  edit.change({ title: "new" }, { title: "new" });
  assert.equal(edit.discard(), true);
  assert.equal(removed, 1);
});

test("checkpoint includes removed projects, stale discard handles, corruption, quota and same-generation freeze", async () => {
  const ui = await setup();
  const empty = ui.checkpoint();
  const edit = ui.openEdit(target, "r1");
  edit.change({ number: "1e-" }, { number: "1e-" });
  const obsolete = ui.retainedEdits()[0];
  edit.change({ number: "1e+" }, { number: "1e+" });
  assert.equal(obsolete.discard(), false);
  assert.equal(ui.freeze(empty.generation), false);
  const next = await ui.start();
  const [orphan] = next.retainedEdits();
  assert.match(orphan.location, /project.*provider.*a/);
  assert.equal(orphan.discard(), true);
  assert.equal(ui.data.size, 0);
  ui.data.set("starscode.edit.v1.bad", "{");
  assert.match(next.checkpoint().blockers[0].reason, /damaged/);
  assert.deepEqual(next.retainedTargets(target.kind, true), []);
  assert.equal(next.retainedEdits()[0].discard(), true);
  const item = next.openEdit(target, "r1");
  localStorage.setItem = () => { throw Error("quota"); };
  item.change({ number: "-" }, { number: "-" });
  assert.match(next.checkpoint().blockers[0].reason, /window/);
  assert.equal(item.read().raw.number, "-");
  assert.equal(item.discard(), true);
  const mark = next.checkpoint();
  assert.equal(next.freeze(mark.generation - 1), false);
  assert.equal(next.freeze(mark.generation), true);
  assert.equal(next.isFrozen(), true);
  item.change({ number: "2" }, {});
  next.resume();
  assert.equal(item.read(), undefined);
  assert.equal(next.checkpoint().blockers.length, 0);
});

test("prompt preview and save use the original model, project and profile, and clear only on confirmation", async () => {
  const ui = await setup();
  starsDOM();
  const project = "C:\\project";
  const negotiated = { major: 2, minor: 0, mode: "persistent", instance_id: receipt.origin_instance,
    capabilities: ["core", "profiles"] };
  const model = "p/vendor/chat";
  const profile = { profile_id: "role", scope: "project", revision: "d".repeat(64) };
  let saved = { text: "original", revision: "a".repeat(64), driver: "native", scope: "global", model, mapped: true };
  const calls = [], preview_revision = "c".repeat(64);
  window.__TAURI_INTERNALS__ = { async invoke(method, args) {
    const data = args.__TAURI_TO_IPC_KEY__?.() ?? args;
    if (data.prepare) return receipt.request_id;
    const params = typeof data.params === "string" ? JSON.parse(data.params) : data.params;
    if (method === "config_get") return { state: "editable", saved_revision: "r1", runtime_revision: "r1", main: "" };
    if (method === "config_catalog") return { items: [], main: "", basis: "saved", view: "saved" };
    if (method === "profiles_list") return { profiles: [{ ...profile, display_name: "Role", state: "active" }] };
    calls.push({ method, params });
    if (method === "model_rule_get") return structuredClone(saved);
    if (method === "model_rule_preview") return { expected_revision: params.expected_revision, role: "general", bytes: 12,
      sources: [], overrides: [], preview_revision };
    if (method === "model_rule_save") {
      saved = { ...saved, text: params.draft.text, revision: "b".repeat(64) };
      return { preview_revision, revision: saved.revision };
    }
    throw Error(method);
  } };
  const module = await source("model-prompts", 'export { createSettingsSaves } from "./settings-autosave";'
    + 'export { connectCatalog } from "./provider-catalog";');
  module.connectCatalog(negotiated, () => {});
  const prompt = module.createModelPrompts(module.createSettingsSaves(() => prompt.badge()));
  const root = prompt.element;
  document.body.append(root);
  const badge = document.getElementById("settings-save-status");
  const body = root.querySelector(".mp-edit").querySelector("textarea");
  async function load() {
    prompt.open({ status: "connected", negotiated }, project);
    await tick();
    const more = root.querySelector(".mp-more");
    more.open = true;
    const input = more.querySelector(".mp-model").querySelector("input");
    input.value = model;
    input.oninput();
    input.onkeydown({ key: "Enter", preventDefault() {} });
    await tick();
  }
  await load();
  assert.equal(body.value, saved.text);
  assert.equal(badge.textContent, "Saved");
  const roles = root.querySelector(".mp-more").querySelector("select");
  roles.selectedIndex = 1;
  body.value = "part";
  body.oninput({ isComposing: true });
  prompt.close();
  await load();
  assert.equal(body.value, "part");
  assert.equal(badge.textContent, "Draft");
  assert.deepEqual(calls.map(call => call.method), ["model_rule_get", "model_rule_get"]);
  assert.equal(ui.timers.size, 0);
  body.value = "new text";
  body.oninput({});
  body.onblur({});
  await tick();
  assert.deepEqual(calls.map(call => call.method), ["model_rule_get", "model_rule_get", "model_rule_preview", "model_rule_save", "model_rule_get"]);
  assert.deepEqual(calls[2].params.target, { model, scope: "global", workspace: project });
  assert.deepEqual(calls[2].params.profile_ref, profile);
  assert.equal(calls[2].params.expected_revision, "a".repeat(64));
  assert.deepEqual(calls[3].params, { draft: calls[2].params, preview_revision });
  assert.equal(badge.textContent, "Saved");
  body.value = "";
  body.oninput({});
  body.onblur({});
  await tick();
  assert.equal(calls.length, 5);
  assert.equal(badge.dataset.state, "draft");
  const confirm = root.querySelectorAll("button").find(node => node.textContent === "Confirm clear prompt");
  assert.ok(!confirm.hidden && !confirm.disabled);
  confirm.onclick({ isTrusted: true, detail: 1 });
  await tick();
  assert.equal(calls[6].params.draft.text, "");
  assert.equal(calls[6].params.draft.expected_revision, "b".repeat(64));
  assert.equal(badge.textContent, "Saved");
  assert.equal(ui.data.size, 0);
});

test("temporary inputs never access draft storage and reconnect cancels a delayed job", async () => {
  const ui = await setup();
  ui.editConnection("ephemeral");
  let io = 0, writes = 0;
  globalThis.localStorage = new Proxy({}, { get() { io++; throw Error(); } });
  const item = ui.openEdit({ ...target, persistent: false }, "r1");
  item.change({ text: "one" }, { text: "one" }, { run: async () => { writes++; } });
  assert.deepEqual(ui.retainedTargets(target.kind, false),
    [{ workspace: target.workspace, scope: target.scope, id: target.id, draftId: "" }]);
  assert.deepEqual(ui.retainedTargets(target.kind, true), []);
  assert.equal(ui.timers.size, 1);
  ui.editConnection();
  ui.editConnection("ephemeral");
  item.flush();
  assert.equal(ui.timers.size, 0);
  assert.equal(writes, 0);
  assert.equal(ui.checkpoint().blockers.length, 1);
  assert.equal(io, 0);
});

test("only registered non-private fields survive restart, missing secrets require their own input", async () => {
  const ui = await setup();
  globalThis.HTMLElement = StarsElement;
  for (const text of ['{"password": "示例"}', '{"api_key": "示例"}', "access_token=示例", "'refresh_token': 'value'",
    JSON.stringify(["model", '{"client_secret":"value"}'])]) assert.equal(ui.sensitiveText(text), true, text);
  assert.equal(ui.sensitiveText("Describe password validation"), false);
  ui.openEdit({ ...target, id: "model?access_token=private" }, "r1").change({ name: "ok" }, { name: "ok" });
  assert.equal(ui.data.size, 0);
  const root = new StarsElement("section");
  const [name, password, endpoint, other, embedded] = Array.from({ length: 5 }, () => new StarsElement("input"));
  root.append(name, password, endpoint, other, embedded);
  password.type = "password";
  endpoint.value = "https://default.invalid";
  ui.draftFields({ name, password, embedded }, { endpoint });
  ui.originalFields(root);
  name.value = "safe";
  password.value = "password-secret";
  endpoint.value = "https://private.invalid";
  embedded.value = "Authorization: Bearer private";
  other.value = "unregistered";
  const { raw, safe, missing } = ui.captureFields(root);
  assert.equal(missing, true);
  assert.equal(raw.password, password.value);
  assert.deepEqual(Object.keys(safe).sort(), ["name", "omitted"]);
  const edit = ui.openEdit(target, "r1");
  edit.change(raw, safe, { missing });
  assert.doesNotMatch(JSON.stringify([...ui.data]), /password-secret|private|unregistered/);
  const stored = (await ui.start()).openEdit(target, "r1").read();
  const omitted = new Set(JSON.parse(stored.raw.omitted));
  ui.suppliedField(name, omitted);
  assert.deepEqual([...omitted].sort(), ["embedded", "endpoint", "password"]);
  ui.suppliedField(password, omitted);
  assert.equal(omitted.has("password"), false);
});

test("prefixed env and JSON credentials stay out of draft addresses, values and nested free text", async () => {
  const ui = await setup();
  const pasted = ["DB_PASSWORD=example-value", '{"GITLAB_TOKEN":"example-value"}',
    '{"ci_build_api_key": "example-value"}', "APP_CLIENT_SECRET = example-value"];
  for (const text of pasted) {
    assert.equal(ui.sensitiveText(text), true);
    assert.equal(ui.sensitiveText(JSON.stringify(["field", text])), true);
    for (const part of ["workspace", "scope", "kind", "id", "draftId", "resource"]) {
      ui.openEdit({ ...target, [part]: text }, "r1").change({ text }, { text: "safe" });
    }
  }
  assert.equal(ui.data.size, 0);
  const title = "Describe how DB_PASSWORD and GITLAB_TOKEN are provided";
  const raw = { title, profile: { initial_prompt: pasted[0] }, input: pasted[1] };
  const { safe, missing } = ui.safeFields(raw);
  const edit = ui.openEdit(target, "r1");
  edit.change(raw, safe, { missing });
  assert.deepEqual(edit.read().raw, raw);
  assert.doesNotMatch(JSON.stringify([...ui.data]), /example-value/);
  const reloaded = await ui.start();
  const saved = reloaded.openEdit(target, "r1").read();
  assert.deepEqual(saved.raw, { title, profile: { initial_prompt: "" }, input: "" });
  assert.equal(saved.missing, true);
  assert.equal(reloaded.checkpoint().blockers.length, 1);
  assert.equal(ui.timers.size, 0);
});
