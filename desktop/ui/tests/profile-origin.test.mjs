import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { build } from "vite";

async function source(name, language) {
  globalThis.window = { __STARSCODE_SYSTEM_LANGUAGE__: language };
  const entry = fileURLToPath(new URL(`../src/${name}.ts`, import.meta.url));
  const bundle = await build({ configFile: false, publicDir: false, envDir: false, logLevel: "silent",
    build: { write: false, minify: false, lib: { entry, formats: ["es"] } } });
  const code = [bundle].flat()[0].output.find(item => item.isEntry).code;
  return import("data:text/javascript;base64," + Buffer.from(code).toString("base64") + "#" + language);
}

const { profileDirectoryPage, profileDescription } = await source("profiles", "en");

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

// Only the text fields and controls used by the description and automatic binding editor.
class Element extends EventTarget {
  children = [];
  options = [];
  add(option) { this.options.push(option); }
  append(...items) { this.children.push(...items); }
  replaceChildren(...items) { this.children = items; }
  setAttribute() {}
  get textContent() { return this.children.map(item => typeof item === "string" ? item : item.textContent).join(""); }
  set textContent(value) { this.replaceChildren(value); }
}
globalThis.document = { createElement: () => new Element() };
globalThis.Option = class { constructor(text, value) { Object.assign(this, { text, value }); } };
const role = {
  schema_version: 1, profile_id: "review", display_name: "Quick investigation", state: "active", kind: "planet",
  role: "general", initial_prompt: "Review", binding: { slot: "default" }, mode: "plan", permission_ceiling: [],
  worktree: "inherit", input_modalities: ["text"], output_modalities: ["text"],
};
const ref = { profile_id: role.profile_id, scope: "global", revision: "a".repeat(64) };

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
  const guard = { ack: { capabilities: [] }, current: () => true };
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
