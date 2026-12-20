import assert from "node:assert/strict";
import { test } from "node:test";
import { source } from "./test-bundle.mjs";

const tree_id = "1".repeat(32), run_id = "2".repeat(32), ticket = "3".repeat(32);
const ack = { major: 2, minor: 0, mode: "persistent", instance_id: "4".repeat(32), capabilities: ["core"] };
const target = { tree_id, task_id: tree_id };
const writes = [
  ["answer_question", { ...target, question_id: "5", answer: "single" }],
  ["answer_question", { ...target, question_id: "5", answers: [{ key: "5.1", answer: " a; " }, { key: "5.2", answer: "b,\n" }] }],
  ["answer_approval", { ...target, approval_id: "7", decision: "deny" }],
  ["cancel_run", { tree_id, run_id }],
];

test("confirmed writes reserve only an ID and keep it across WebView fallback, storage errors and invalid receipts", async ctx => {
  const calls = [];
  let outcome;
  globalThis.window = { __TAURI_INTERNALS__: { async invoke(method, args) {
    const data = args.__TAURI_TO_IPC_KEY__();
    calls.push({ method, data });
    if (data.prepare) return ticket;
    if (outcome === "fallback") {
      calls.push({ method, data: args.__TAURI_TO_IPC_KEY__() });
      throw { code: "invalid_argument" };
    }
    if (outcome instanceof Error) throw outcome;
    if (outcome?.code) throw outcome;
    return outcome;
  } } };
  ctx.after(() => { delete globalThis.window; });
  const bridge = await source("bridge");
  for (const [method, params] of writes) {
    const send = () => bridge[method]({ ack, current: () => true, params });
    for (outcome of [null, "fallback", new Error("private"), {}, { code: "storage_error", request_id: ticket },
      { code: "command_failed", request_id: run_id }, { code: "write_not_submitted" }]) {
      if (outcome === null) await send();
      else await assert.rejects(send(), outcome.code === "write_not_submitted" ? outcome : { code: "run_unresolved", request_id: ticket });
      assert.deepEqual(calls.shift(), { method, data: { prepare: ack.instance_id } });
      assert.deepEqual(calls.shift(), { method, data: { ticket, params: JSON.stringify(params) } });
      if (outcome === "fallback") assert.deepEqual(calls.shift(), { method, data: {} });
      assert.equal(calls.length, 0);
    }
    const input = structuredClone(params);
    const before = bridge[method]({ ack, current: () => true, params: input });
    input.tree_id = run_id;
    await assert.rejects(before, { code: "write_not_submitted" });
    assert.deepEqual(calls.splice(0), [{ method, data: { prepare: ack.instance_id } }]);
    let live = true;
    const lost = bridge[method]({ ack, current: () => live, params });
    live = false;
    await assert.rejects(lost, { code: "write_not_submitted" });
    assert.deepEqual(calls.splice(0), [{ method, data: { prepare: ack.instance_id } }]);
    await assert.rejects(bridge[method]({ ack: { ...ack, capabilities: [] }, current: () => true, params }),
      { code: "write_not_submitted" });
    assert.equal(calls.length, 0);
  }
});

test("read-only verification requires the original method, ID and an empty success or explicit refusal", async ctx => {
  let receipt;
  const calls = [];
  globalThis.window = { __TAURI_INTERNALS__: { async invoke(method, args) {
    calls.push({ method, args });
    if (!receipt) throw { code: "not_found" };
    return { command_receipt: receipt };
  } } };
  ctx.after(() => { delete globalThis.window; });
  const { checkRunReceipt } = await source("bridge");
  for (const [method] of writes) {
    const params = { method, origin_instance: ack.instance_id, request_id: ticket };
    const done = frame => ({ state: "done", reply: JSON.stringify({ request_id: ticket, ...frame }) });
    for (receipt of [undefined, { state: "unknown" }, { state: "pending" }, { state: "done", reply: "{}" },
      done({ kind: "result", value: [], request_id: ticket }), done({ kind: "result", value: { run_id } }),
      done({ kind: "result", value: {}, request_id: run_id }), done({ kind: "result", value: {}, detail: "private" }),
      done({ kind: "error", code: "storage_error" }), done({ kind: "error", code: "not_found" }),
      done({ kind: "error", code: "other" }), done({ kind: "error", code: "run_unresolved" })]) {
      assert.equal(await checkRunReceipt(params), undefined);
      assert.deepEqual(calls.shift(), { method: "get_command_receipt", args: { params } });
    }
    receipt = done({ kind: "result", value: {} });
    assert.equal(await checkRunReceipt(params), "accepted");
    const code = method === "cancel_run" ? "run_busy" : method === "answer_approval" ? "invalid_decision" : "invalid_answer";
    receipt = done({ kind: "error", code });
    assert.equal(await checkRunReceipt(params), code);
    assert.deepEqual(calls.splice(0), Array(2).fill({ method: "get_command_receipt", args: { params } }));
  }
});
