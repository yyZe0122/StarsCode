import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { source, starsDOM } from "./test-bundle.mjs";

const tick = () => new Promise(resolve => setImmediate(resolve));
const id = n => n.toString(16).padStart(32, "0");
const revision = n => id(n).repeat(2);
const profile = {
  schema_version: 1, profile_id: "review", display_name: "Reviewer", state: "active", kind: "planet",
  role: "general", initial_prompt: "Review", binding: { slot: "default" }, mode: "plan", permission_ceiling: [],
  worktree: "inherit", input_modalities: ["text"], output_modalities: ["text"],
};
const button = (host, label) => host.querySelectorAll("button").find(item => item.textContent === label);
let storage;
beforeEach(() => {
  starsDOM();
  globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: "en", setTimeout, clearTimeout });
  storage = new Map();
  globalThis.localStorage = {
    get length() { return storage.size; }, key: i => [...storage.keys()][i],
    getItem: key => storage.get(key) ?? null,
    setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key),
  };
});

async function roles(mode = "persistent") {
  const { openProfileManagement, checkpoint, editConnection } = await source("profile-management",
    'export {checkpoint, editConnection} from "./edit-queue";');
  editConnection(mode);
  const { allows, supports } = (await source("session")).ThreadSession.prototype;
  const ack = { major: 2, minor: 0, mode, capabilities: ["core", "profiles"], instance_id: id(4) };
  const session = { generation: 1, workspace: "D:/A", connection: { status: "connected", negotiated: ack }, allows, supports };
  const env = { ack, session, calls: [], writes: [], written: [], finished: [], checkpoint, file: { scope: "global", profile, revision: revision(1) } };
  window.__TAURI_INTERNALS__ = { async invoke(method, args) {
    const data = args.__TAURI_TO_IPC_KEY__?.() ?? args;
    const params = typeof data.params === "string" ? JSON.parse(data.params) : data.params;
    env.calls.push({ method, params });
    if (method === "get_command_receipt") return { command_receipt: env.receipt(params) };
    if (method === "profile_get") {
      if (params.scope === env.lower?.scope && env.lower) return env.lower;
      if (params.profile_id !== env.file.profile.profile_id) throw { code: "not_found" };
      return env.file;
    }
    if (method !== "profile_save") assert.fail(method);
    if (data.prepare) return id(2 + env.writes.length);
    env.writes.push(params);
    const { scope, profile_id, profile } = params;
    const next = revision(1 + env.writes.length);
    env.file = { scope, revision: next, profile };
    await env.sent?.(data.ticket);
    return { scope, profile_id, revision: next, state: profile.state };
  } };
  env.open = (draft = {}, action = "save") => {
    const workspace = session.workspace;
    const current = () => workspace === session.workspace;
    const { scope, revision, profile } = env.file;
    const item = action === "create" ? undefined : { profile, ref: { profile_id: profile.profile_id, scope, revision } };
    const ui = openProfileManagement({ panel: document.body, session, workspace, ack, action, item,
      draft: { kind: "planet", quick: true, ...draft }, scope, pending: () => false, current, sameDirectory: current,
      describe: item => Object.assign(document.createElement("p"), { textContent: item.profile.display_name }),
      finish: (...args) => env.finished.push(args), onWritten: value => env.written.push(value), problem: e => e.code });
    const dialog = document.body.querySelector(".profile-management");
    const fields = dialog.querySelector(".profile-editor");
    const [name, prompt] = fields.querySelectorAll("textarea");
    const key = fields.querySelectorAll("input").find(field => field.value === (item?.profile.profile_id ?? draft.copy?.profile_id + " copy"));
    const edit = (target, value, isComposing = false) => {
      target.value = value;
      target.oninput?.({ target });
      fields.oninput({ target, isComposing });
    };
    return { dialog, fields, ui, name, key, prompt, edit, blur: () => fields.dispatchEvent(new Event("focusout")),
      close: () => button(dialog, "Back to catalog").click() };
  };
  return env;
}

test("quick close during a write preserves the newer draft and only delivers its verified revision without refocusing", async () => {
  const env = await roles();
  const { fields, name, edit, blur, close, dialog } = env.open();
  const one = Promise.withResolvers(), two = Promise.withResolvers();
  env.sent = () => env.writes.length === 1 ? one.promise : two.promise;
  assert.equal(button(dialog, "Save"), undefined);
  edit(name, "First");
  blur();
  await tick();
  assert.equal(env.writes.length, 1);
  assert.equal(fields.disabled, false);
  edit(name, "Second");
  close();
  const focus = document.createElement("button");
  document.body.append(focus);
  focus.focus();
  assert.equal(env.finished[0][2], undefined);
  one.resolve();
  await tick();
  assert.deepEqual(env.written, []);
  assert.deepEqual(env.writes.map(p => [p.expected_revision, p.profile.display_name]), [[revision(1), "First"], [revision(2), "Second"]]);
  assert.equal(env.checkpoint().blockers.length, 1);
  two.resolve();
  await tick();
  assert.equal(env.written[0].revision, revision(3));
  assert.equal(document.activeElement, focus);
  assert.equal(env.checkpoint().blockers.length, 0);
});

test("IME, restart, workspace and sensitive prompt recovery never apply until re-edited", async () => {
  const env = await roles();
  const draft = env.open();
  draft.fields.dispatchEvent(new Event("compositionstart"));
  draft.edit(draft.name, "修改中", true);
  draft.edit(draft.prompt, 'Authorization: Bearer secretVALUE', true);
  draft.close();
  await tick();
  assert.deepEqual(env.writes, []);
  assert.ok(!JSON.stringify([...storage]).includes("secretVALUE"));
  assert.equal(storage.size, 1);
  const restarted = await roles();
  restarted.session.workspace = "D:/B";
  const other = restarted.open();
  assert.equal(other.name.value, profile.display_name);
  other.close();
  restarted.session.workspace = "d:\\A\\";
  const recovered = restarted.open();
  assert.equal(recovered.name.value, "修改中");
  assert.equal(recovered.prompt.value, "");
  recovered.edit(recovered.name, "Edited");
  recovered.blur();
  await tick();
  assert.equal(restarted.writes.length, 0);
  assert.match(recovered.dialog.textContent, /Re-enter the omitted initial prompt/);
  recovered.edit(recovered.prompt, "Ready");
  recovered.blur();
  await tick();
  assert.equal(restarted.writes.length, 1);
  assert.deepEqual(restarted.writes[0].profile, { ...profile, initial_prompt: "Ready", display_name: "Edited" });
  assert.equal(storage.size, 0);
});

test("copy uses an independent node draft and the typed ID, waits for one creation and clears preset provenance", async () => {
  const env = await roles();
  const copy = { ...profile, workflow_preset: "quick" };
  const draft = env.open({ draftId: "chain:one", copy }, "create");
  draft.edit(draft.key, "other");
  draft.edit(draft.name, "Custom title");
  draft.close();
  const another = env.open({ draftId: "chain:two", copy }, "create");
  assert.equal(another.key.value, "review copy");
  another.close();
  const original = env.open({ draftId: "chain:one", copy }, "create");
  assert.equal(original.name.value, "Custom title");
  assert.equal(env.writes.length, 0);
  const create = button(original.dialog, "Create and enable");
  create.click();
  create.click();
  await tick();
  assert.equal(env.writes.length, 1);
  assert.equal(env.writes[0].expected_revision, "absent");
  assert.equal(env.writes[0].profile_id, "other");
  assert.equal(env.writes[0].profile.workflow_preset, undefined);
  const saved = env.open();
  env.sent = () => { env.file = { ...env.file, revision: revision(4) }; };
  saved.edit(saved.name, "My second edit");
  saved.blur();
  await tick();
  button(saved.dialog, "Reload original target").click();
  await tick();
  button(saved.dialog, "Keep draft and edit this version").click();
  const [[key, value]] = storage;
  assert.deepEqual(JSON.parse(key.slice("starscode.edit.v1.".length)), [true, "D:\\A", "global", "profile", "other", ""]);
  assert.equal(JSON.parse(value).base, revision(4));
  assert.equal(env.writes.length, 2);
  assert.equal(env.writes[1].expected_revision, revision(2));
});

test("creation checks a lower-scope role again before applying an override", async () => {
  const env = await roles();
  env.lower = env.file;
  env.file = { ...env.file, scope: "workspace" };
  const { dialog, name, edit } = env.open({}, "create");
  edit(name, "review");
  button(dialog, "Create and enable").click();
  await tick();
  assert.deepEqual(env.writes, []);
  assert.match(dialog.textContent, /may override a lower-scope role/);
  env.lower.revision = revision(9);
  button(dialog, "Confirm changes").click();
  await tick();
  assert.deepEqual(env.writes, []);
  assert.match(dialog.textContent, /Lower-scope revisions changed/);
  button(dialog, "Confirm changes").click();
  await tick();
  assert.equal(env.writes.length, 1);
  assert.equal(env.writes[0].scope, "workspace");
  assert.equal(env.writes[0].expected_revision, "absent");
});

test("automatic edits retain archive state and a permission increase requires a fresh confirmation", async () => {
  const env = await roles();
  env.file.profile = { ...profile, state: "archived" };
  const { dialog, fields, name, edit, blur } = env.open();
  edit(name, "Still archived");
  blur();
  await tick();
  assert.equal(env.writes[0].profile.state, "archived");
  const permission = fields.querySelectorAll("select").find(s => s.options.some(o => o.value === "official"));
  permission.value = "native";
  permission.onchange();
  await tick();
  const old = button(dialog, "Confirm changes");
  assert.ok(old);
  edit(name, "New title");
  old.click();
  blur();
  await tick();
  assert.equal(env.writes.length, 1);
  button(dialog, "Confirm changes").click();
  await tick();
  assert.equal(env.writes.length, 2);
  assert.equal(env.writes[1].profile.display_name, "New title");
  assert.equal(env.writes[1].profile.state, "archived");
});

test("an unknown role save locks the same global role across projects and verifies only the original ticket", async () => {
  const env = await roles();
  env.sent = () => { throw Error("lost"); };
  const a = env.open();
  a.edit(a.name, "Written");
  a.blur();
  await tick();
  a.close();
  env.session.workspace = "D:/B";
  const b = env.open();
  b.edit(b.name, "Keep B");
  b.blur();
  await tick();
  b.close();
  assert.equal(env.writes.length, 1);
  env.session.workspace = "D:/A";
  const original = env.open();
  env.receipt = () => ({ state: "unknown" });
  const before = env.calls.length;
  button(original.dialog, "Check original receipt").click();
  await tick();
  assert.deepEqual(env.calls.slice(before), [{ method: "get_command_receipt", params: {
    origin_instance: id(4), request_id: id(2), method: "profile_save",
  } }]);
  env.receipt = ({ request_id }) => ({ state: "done", reply: JSON.stringify({ kind: "result", request_id, value: {
    profile_write: { scope: "global", profile_id: "review", revision: revision(2), state: "active" },
  } }) });
  button(original.dialog, "Check original receipt").click();
  await tick();
  assert.equal(env.writes.length, 1);
  assert.equal(env.written[0].revision, revision(2));
  assert.equal(env.checkpoint().blockers.length, 1);
  original.close();
  env.session.workspace = "D:/B";
  assert.equal(env.open().name.value, "Keep B");
});

test("temporary mode cannot save roles and keeps launch input only in the original window", async () => {
  const env = await roles("ephemeral");
  assert.equal(env.open({}, "create").fields.disabled, true);
  const { createWorkflowStart } = await source("workflow-start");
  const start = createWorkflowStart(env.session, assert.fail);
  const ref = { scope: "global", workflow_id: "sample", revision: revision(1) };
  const draft = start.direct.draftFor(env.session.workspace, ref);
  draft.input = "Temporary";
  start.direct.changed(draft);
  assert.equal(start.direct.draftFor(env.session.workspace, ref).input, "Temporary");
  const restarted = (await source("workflow-start")).createWorkflowStart(env.session, assert.fail);
  assert.equal(restarted.direct.draftFor(env.session.workspace, ref).input, "");
  assert.equal(env.calls.length, 0);
  assert.equal(storage.size, 0);
});

test("a completed role receipt for a changed file releases only the ticket and leaves comparison to the user", async () => {
  const env = await roles();
  env.sent = () => { throw Error("lost"); };
  const a = env.open();
  a.edit(a.name, "My role");
  a.blur();
  await tick();
  const result = { scope: "global", profile_id: "review", revision: revision(2), state: "active" };
  env.receipt = ({ request_id }) => ({ state: "done", reply: JSON.stringify({ kind: "result", request_id,
    value: { profile_write: result } }) });
  env.file = { scope: "workspace", revision: revision(3), profile: { ...profile, display_name: "External" } };
  button(a.dialog, "Check original receipt").click();
  await tick();
  assert.ok(button(a.dialog, "Check original receipt"));
  env.file.scope = "global";
  button(a.dialog, "Check original receipt").click();
  await tick();
  assert.equal(button(a.dialog, "Check original receipt"), undefined);
  assert.match(a.dialog.textContent, /original request completed/i);
  const retained = JSON.parse([...storage.values()][0]);
  assert.equal(retained.base, revision(1));
  assert.equal(retained.safe.profile.display_name, "My role");
  assert.equal(retained.receipt, undefined);
  assert.deepEqual(env.written, []);
  button(a.dialog, "Reload original target").click();
  await tick();
  assert.match(a.dialog.textContent, /External/);
  button(a.dialog, "Keep draft and edit this version").click();
  a.blur();
  await tick();
  assert.equal(a.name.value, "My role");
  assert.equal(env.writes.length, 1);
  delete env.sent;
  a.edit(a.name, "Confirmed edit");
  a.blur();
  await tick();
  assert.deepEqual(env.writes.map(write => write.expected_revision), [revision(1), revision(3)]);
});

test("a changed role readback pauses the newer queued generation and does not bind either version", async () => {
  const env = await roles();
  const wait = Promise.withResolvers();
  env.sent = () => wait.promise;
  const a = env.open();
  a.edit(a.name, "Dispatched");
  a.blur();
  await tick();
  a.edit(a.name, "Newer draft");
  a.blur();
  env.file = { ...env.file, revision: revision(8) };
  wait.resolve();
  await tick();
  assert.equal(env.writes.length, 1);
  assert.deepEqual(env.written, []);
  assert.equal(JSON.parse([...storage.values()][0]).safe.profile.display_name, "Newer draft");
  assert.ok(button(a.dialog, "Reload original target"));
  assert.equal(button(a.dialog, "Check original receipt"), undefined);
});

test("a role created then removed before readback retains its input without retrying creation", async () => {
  const env = await roles();
  const a = env.open({}, "create");
  a.edit(a.name, "New role");
  env.sent = () => { env.file = { ...env.file, profile }; };
  button(a.dialog, "Create and enable").click();
  await tick();
  assert.equal(button(a.dialog, "Check original receipt"), undefined);
  assert.ok(button(a.dialog, "Discard draft"));
  assert.equal(a.name.value, "New role");
  assert.equal(env.writes.length, 1);
  assert.deepEqual(env.written, []);
});

test("Chinese search in the role menu does not resume a restored valid edit", async () => {
  const first = await roles();
  const draft = first.open();
  draft.fields.dispatchEvent(new Event("compositionstart"));
  draft.edit(draft.name, "保留的输入", true);
  draft.close();
  const env = await roles();
  const a = env.open();
  const previous = [...storage];
  const menu = a.fields.querySelector(".profile-role").querySelector(".choice-menu");
  menu.showPopover();
  const search = menu.querySelector("input");
  search.value = "职责";
  search.oninput();
  a.fields.dispatchEvent(new Event("compositionstart"));
  a.fields.oninput({ target: search, isComposing: true });
  a.fields.dispatchEvent(new Event("compositionend"));
  menu.hidePopover();
  a.blur();
  await tick();
  assert.deepEqual(env.writes, []);
  assert.deepEqual([...storage], previous);
  assert.equal(a.name.value, "保留的输入");
});
