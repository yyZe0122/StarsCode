import assert from "node:assert/strict";
import { test } from "node:test";
import { source as load, starsDOM, menuItems } from "./test-bundle.mjs";

function source(name, language) {
  globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: language });
  return load(name);
}

// Only the text fields and controls used by the description and automatic binding editor.
class Element extends EventTarget {
  children = [];
  options = [];
  add(option) { this.options.push(option); }
  append(...items) { this.children.push(...items); }
  replaceChildren(...items) { this.children = items; }
  matches() { return false; }
  setAttribute() {}
  get textContent() { return this.children.map(item => typeof item === "string" ? item : item.textContent).join(""); }
  set textContent(value) { this.replaceChildren(value); }
}
globalThis.document = { createElement: () => new Element(), createElementNS: () => new Element() };
const { profileDirectoryPage, profileDescription } = await source("profiles", "en");
globalThis.Option = class { constructor(text, value) { Object.assign(this, { text, value }); } };

test("preset filtering spans short pages, respects the cursor and never infers a role's origin", async () => {
  const rows = Array.from({ length: 107 }, (_, i) => ({
    profile_id: String(i).padStart(3, "0"), display_name: "Quick investigation",
    ...(i % 2 && { workflow_preset: "quick" }),
  }));
  const list = async after => {
    const start = after ? Number(after) + 1 : 0;
    const profiles = rows.slice(start, start + 7);
    return start + 7 < rows.length ? { profiles, truncated: true, next_after_id: profiles.at(-1).profile_id }
      : { profiles, truncated: false };
  };
  assert.deepEqual(await profileDirectoryPage(list, ""), await list());
  for (const key of ["quick", "unmarked"]) {
    const first = await profileDirectoryPage(list, key);
    assert.equal(first.profiles.length, 50);
    assert.equal(first.next_after_id, first.profiles.at(-1).profile_id);
    const next = await profileDirectoryPage(list, key, first.next_after_id);
    assert.equal(next.truncated, false);
    assert.deepEqual([...first.profiles, ...next.profiles], rows.filter(r => (r.workflow_preset ?? "unmarked") === key));
  }
  assert.deepEqual(await profileDirectoryPage(list, "review"), { profiles: [], truncated: false });
  await assert.rejects(profileDirectoryPage(after => after ? Promise.reject(new Error("offline")) : list(), "quick"), /offline/);
});

const role = {
  schema_version: 1, profile_id: "review", display_name: "Quick investigation", state: "active", kind: "planet",
  role: "general", initial_prompt: "Review", binding: { slot: "default" }, mode: "plan", permission_ceiling: [],
  worktree: "inherit", input_modalities: ["text"], output_modalities: ["text"],
};
const ref = { profile_id: role.profile_id, scope: "global", revision: "a".repeat(64) };

test("blank roles start enabled and permission shortcuts apply immediately without editing a saved explorer", async () => {
  const { createProfileEditor } = await source("profile-editor", "en");
  const guard = { ack: { major: 2, minor: 0, mode: "persistent", capabilities: ["core"] }, current: () => true };
  const children = node => [node, ...(node.children ?? []).flatMap(children)];
  for (const kind of ["star", "planet"]) {
    const editor = createProfileEditor("global", undefined, { kind }, false, guard);
    const fields = children(editor.fields);
    const input = fields.find(n => n.children?.[0] === "Name").children[1];
    input.value = "Example";
    input.oninput();
    const expected = ["file_write", "shell", ...(kind === "star" ? ["task"] : [])];
    assert.equal(editor.read().state, "active");
    assert.equal(editor.read().mode, "agent");
    assert.deepEqual(editor.read().permission_ceiling, expected);
    const plan = fields.find(n => n.options?.some(o => o.value === "official"));
    plan.value = "official";
    plan.onchange();
    assert.deepEqual(editor.read().permission_ceiling, [...expected, "mcp"].sort());
    assert.match(editor.fields.textContent, /strict read-only sandbox/);
  }
  const explorer = { ...role, role: "explore" };
  const editor = createProfileEditor("global", explorer, { kind: "planet" }, false, guard);
  const plan = children(editor.fields).find(n => n.options?.some(o => o.value === "official"));
  plan.value = "official";
  plan.onchange();
  assert.equal(editor.read().role, "general");
  assert.equal(editor.read().mode, "agent");
  assert.deepEqual(explorer.permission_ceiling, []);
  plan.value = "defaults";
  plan.onchange();
  assert.deepEqual(editor.read(), explorer);
});

test("both languages show the declared preset and identify unmarked roles", async () => {
  const zh = await source("profiles", "zh");
  for (const [describe, missing, marked] of [
    [profileDescription, "Unmarked", "Research and documentation"], [zh.profileDescription, "未标注", "调研与文档"],
  ]) {
    assert.ok(describe({ ref, profile: role }).textContent.includes(missing));
    assert.ok(describe({ ref, profile: { ...role, workflow_preset: "docs" } }).textContent.includes(marked));
  }
});

test("edits and restores keep the reviewed version's origin, including omission", async () => {
  const { createProfileEditor } = await source("profile-editor", "en");
  const guard = { ack: { major: 2, minor: 0, mode: "persistent", instance_id: "a".repeat(32), capabilities: ["core"] }, current: () => true };
  const marked = { ...role, workflow_preset: "review" };
  for (const profile of [role, marked]) {
    for (const restoring of [false, true]) {
      const saved = restoring ? { ...profile, state: "archived" } : profile;
      const editor = createProfileEditor("global", saved, { kind: "planet" }, restoring, guard);
      assert.deepEqual(editor.read(), profile);
      assert.deepEqual(editor.read(role), role);
      assert.deepEqual(editor.read(marked), marked);
    }
  }
});

test("the role menu opens the declared source and revision without a project or a write", async () => {
  const { get } = starsDOM();
  const panel = get("profiles-panel"), directory = get("profiles-directory"), detail = get("profile-detail");
  panel.hidden = true;
  panel.append(get("profile-library"), detail);
  document.body.append(directory, panel);
  const calls = [];
  const profile = { ...role, workflow_preset: "docs" };
  globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: "en",
    __TAURI_INTERNALS__: { async invoke(method, args) {
      const data = args.__TAURI_TO_IPC_KEY__?.() ?? args;
      calls.push([method, typeof data.params === "string" ? JSON.parse(data.params) : data.params]);
      if (method === "profiles_list") return { profiles: [{ ...ref, kind: profile.kind, display_name: profile.display_name,
        state: profile.state, workflow_preset: profile.workflow_preset }], truncated: false };
      if (method === "profile_get") return { ...ref, profile };
      assert.fail(method);
    } },
  });
  const { allows, supports } = (await load("session")).ThreadSession.prototype;
  const { createProfiles } = await load("profiles");
  const negotiated = { major: 2, minor: 0, mode: "persistent", instance_id: "a".repeat(32), capabilities: ["core", "profiles"] };
  const session = { allows, supports, workspace: "", generation: 1, connection: { status: "connected", negotiated } };
  const ui = createProfiles(session, () => undefined, { locks: new Map() }, assert.fail);
  ui.update();
  ui.open();
  await new Promise(resolve => setImmediate(resolve));
  menuItems(directory.querySelector(".context-trigger"))[2].click();
  await new Promise(resolve => setImmediate(resolve));
  const details = detail.querySelector("details");
  assert.ok(details.open);
  assert.equal(document.activeElement, details.querySelector("summary"));
  assert.ok(detail.textContent.includes(ref.revision));
  assert.deepEqual(calls, [["profiles_list", { scope: "global" }], ["profile_get", { scope: "global", profile_id: ref.profile_id }]]);
});
