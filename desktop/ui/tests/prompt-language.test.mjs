import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { build } from "vite";

const entry = fileURLToPath(new URL("../src/bridge.ts", import.meta.url));
const bundle = await build({ configFile: false, publicDir: false, envDir: false, logLevel: "silent",
  build: { write: false, minify: false, lib: { entry, formats: ["es"] } } });
const code = [bundle].flat()[0].output.find(item => item.isEntry).code;
const url = "data:text/javascript;base64," + Buffer.from(code).toString("base64");
const tree_id = "1".repeat(32), run_id = "2".repeat(32), revision = "3".repeat(64);
const workspace = "work", input = "原文 / original";
const ref = { scope: "global", profile_id: "star", revision };
const workflow_ref = { scope: "global", workflow_id: "demo", revision };
const draft = { target: { scope: "global", model: "p/chat" }, expected_revision: revision, text: input };
const guard = { current: () => true, ack: { major: 2, minor: 0, mode: "persistent", instance_id: tree_id,
  capabilities: ["core", "profiles", "workflows", "media"] } };

test("two windows keep their resolved languages through reads, ticketed turns and other writes", async t => {
  let preference = "system";
  Object.defineProperty(globalThis, "localStorage", { configurable: true, value: { getItem: () => preference } });
  globalThis.window = { __STARSCODE_SYSTEM_LANGUAGE__: "zh" };
  t.after(() => { delete globalThis.localStorage; delete globalThis.window; });
  const zh = await import(url + "#zh");
  preference = "en";
  const en = await import(url + "#en");
  const calls = [];
  window.__TAURI_INTERNALS__ = { async invoke(method, args) {
    const request = args.__TAURI_TO_IPC_KEY__?.() ?? args;
    if (request.prepare) {
      assert.deepEqual(request, { prepare: tree_id });
      preference = preference === "zh" ? "en" : "zh";
      return run_id;
    }
    const params = JSON.parse(request.params);
    calls.push({ method, params, ticket: request.ticket });
    switch (method) {
      case "model_rule_get": return draft.target;
      case "model_rule_preview": return { expected_revision: revision };
      case "model_rule_save": return { preview_revision: revision, revision };
      case "workflow_preflight": return { workflow_ref, basis: "running",
        nodes: [{ node_id: "star", state: "allowed", reason: "supported", driver: "native" }] };
      case "workflow_start":
      case "start_turn": return { tree_id, run_id };
      case "profile_preflight": return {};
      case "workflow_decide":
      case "get_turn_handoff": return null;
      default: assert.fail(method);
    }
  } };
  for (const [bridge, prompt_language] of [[zh, "zh"], [en, "en"]]) {
    const send = async (method, params, expected, ticket, more) => {
      const before = structuredClone(params);
      await bridge[method]({ ...guard, params, ...more });
      assert.deepEqual(calls.shift(), { method, params: expected, ticket });
      assert.deepEqual(params, before);
    };
    await send("model_rule_get", draft.target, draft.target);
    await send("model_rule_preview", draft, { ...draft, prompt_language });
    await send("model_rule_save", { draft, preview_revision: revision },
      { draft: { ...draft, prompt_language }, preview_revision: revision }, run_id);
    await send("profile_preflight", { workspace, ref }, { workspace, ref, prompt_language });
    await send("workflow_preflight", { workspace, workflow_ref }, { workspace, workflow_ref, prompt_language },
      undefined, { expected_node_ids: ["star"] });
    const launch = { workspace, workflow_ref, input };
    await send("workflow_start", launch, { params: { ...launch, prompt_language }, requires_image_output: false },
      run_id, { requiresImageOutput: false });
    const decision = { workspace, tree_id, pending_id: run_id, expected_state_seq: "7", action: "continue", args: {} };
    await send("workflow_decide", decision, { ...decision, prompt_language }, run_id);
    const turn = { workspace, input };
    await send("start_turn", turn, { ...turn, prompt_language }, run_id);
    await send("start_turn", { ...turn, prompt_language: prompt_language === "zh" ? "en" : "zh" }, { ...turn, prompt_language }, run_id);
    const transfer = { ...turn, session_id: tree_id, driver: "codex", model: "p/chat",
      handoff: { confirmed: true, base_seq: "9", body: input, confirmation_sha256: revision } };
    await send("start_turn", transfer, { ...transfer, prompt_language }, run_id);
    for (const extra of [{ profile_ref: ref }, { attachments: [{ media_id: tree_id }] }]) {
      await send("start_turn", { ...turn, ...extra }, { ...turn, ...extra, prompt_language }, run_id);
    }
    await send("get_turn_handoff", { tree_id, run_id }, { tree_id, run_id });
  }
  assert.deepEqual(calls, []);
});

test("invalid language is rejected before dispatch and ticket waits still detect edits", async t => {
  let calls = 0;
  const save = { draft: structuredClone(draft), preview_revision: revision };
  globalThis.window = { __TAURI_INTERNALS__: { async invoke(method, args) {
    calls++;
    assert.equal(method, "model_rule_save");
    assert.deepEqual(args.__TAURI_TO_IPC_KEY__(), { prepare: tree_id });
    save.draft.text = "changed";
    return run_id;
  } } };
  t.after(() => { delete globalThis.window; });
  const bridge = await import(url + "#guard");
  for (const prompt_language of [null, undefined, "", "system", "zh-CN", "EN", false, { zh: null }]) {
    await assert.rejects(bridge.start_turn({ ...guard, params: { workspace, input, prompt_language } }), { code: "write_not_submitted" });
    await assert.rejects(bridge.profile_preflight({ params: { workspace, ref, prompt_language } }), { code: "invalid_argument" });
    await assert.rejects(bridge.model_rule_save({ ...guard, params: { ...save, draft: { ...draft, prompt_language } } }),
      { code: "write_not_submitted" });
  }
  await assert.rejects(bridge.model_rule_save({ ...guard, params: { ...save, prompt_language: "zh" } }), { code: "write_not_submitted" });
  assert.equal(calls, 0);
  await assert.rejects(bridge.model_rule_save({ ...guard, params: save }), { code: "write_not_submitted" });
  assert.equal(calls, 1);
});

test("get_command_receipt only reads the original ticket for pending, done and unknown outcomes", async ctx => {
  const calls = [];
  const result = { kind: "result", request_id: run_id, value: { tree_id, run_id } };
  const error = { kind: "error", request_id: "3".repeat(32), code: "storage_error" };
  const outcomes = [
    [run_id, { state: "pending" }],
    [run_id, { state: "done", reply: JSON.stringify(result) }],
    [error.request_id, { state: "done", reply: JSON.stringify(error) }],
    ["4".repeat(32), { state: "unknown" }],
  ];
  globalThis.window = { __TAURI_INTERNALS__: { async invoke(method, args) {
    calls.push({ method, args });
    return { command_receipt: outcomes[calls.length - 1][1] };
  } } };
  ctx.after(() => { delete globalThis.window; });
  const bridge = await import(url + "#receipts");
  for (const [request_id, command_receipt] of outcomes) {
    const params = { origin_instance: tree_id, request_id, method: "start_turn" };
    assert.deepEqual(await bridge.get_command_receipt({ params: { ...params } }), { command_receipt });
    assert.deepEqual(calls.at(-1), { method: "get_command_receipt", args: { params } });
  }
  assert.equal(calls.length, outcomes.length);
});
