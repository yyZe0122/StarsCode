import assert from "node:assert/strict";
import { test } from "node:test";
import { SERIALIZE_TO_IPC_FN } from "@tauri-apps/api/core";
import { source, starsDOM, StarsElement } from "./test-bundle.mjs";

const old = { seq: "1", at: "2026-01-02T03:04:05Z", level: "info",
  component: "inspection", operation: "provider_probe", result: "ok" };
const busy = { ...old, seq: "2", level: "warn", operation: "official_quota_read",
  result: "inspection_busy", correlation_id: "a".repeat(32), duration_ms: 0 };
const failed = { ...busy, seq: "3", result: "failed", correlation_id: "b".repeat(32),
  failure: { category: "driver", code: "process_exit", stage: "process", source: "codex", exit_code: 17, retryable: false } };
const protocol = { category: "driver", code: "protocol_invalid", stage: "protocol", source: "codex", retryable: false };

for (const [language, label] of [["zh", "诊断关联号"], ["en", "Diagnostic ID"]]) {
  test("agent diagnostics keep the specific reason in both languages · " + language, async () => {
    starsDOM();
    globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: language });
    const { failureInfo, receipt } = await source("failure");
    for (const [component, category, code, stage, zh, en] of [
      ["codex", "config", "config_fallback", "initialize", "默认设置", "fallback to defaults"],
      ["codex", "config", "config_policy_conflict", "initialize", "连接要求", "conflicts with this connection"],
      ["codex", "config", "config_unverified", "initialize", "无法核实", "could not verify"],
      ["claude", "driver", "session_reset", "protocol", "重置会话", "reset the session"],
      ["claude", "driver", "tool_deferred", "turn", "推迟工具调用", "deferred a tool call"],
    ]) {
      const failure = { source: component, category, code, stage, retryable: false, detail: "PRIVATE" };
      assert.ok(failureInfo(failure).summary.includes(language === "zh" ? zh : en), code);
      const fields = receipt(failure).map(([, value]) => value);
      for (const value of [component, code, stage]) assert.ok(fields.includes(value));
      assert.ok(!fields.includes("PRIVATE"));
    }
  });

  test("runtime diagnostics and workflow guidance require evidence · " + language, async () => {
    starsDOM();
    globalThis.window = Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: language });
    const { failureInfo, receipt } = await source("failure");
    const unknown = { category: "unclassified", stage: "turn", code: "driver_unknown", source: "codex", retryable: false };
    for (const [base, runtime_reason, zh, en] of [
      [protocol, "tool_interface", "请求格式", "dynamic tool request"],
      [protocol, "tool_identity", "当前轮次", "this turn"],
      [protocol, "tool_permission", "未授权", "not authorized"],
      [protocol, "tool_input", "声明的输入", "announced input"],
      [protocol, "tool_completion", "完成回显", "tool completion"],
      [protocol, "request_duplicate", "重复", "duplicate"],
      [{ ...unknown, source: "acp" }, "approval", "审批", "approval"],
      [{ ...unknown, source: "claude" }, "request_withdrawn", "撤回", "withdrew"],
      [unknown, "receipt", "回执", "receipt"],
      [{ ...unknown, code: "turn_unknown", source: "core" }, "workflow_supervision", "恒星监督", "workflow state"],
    ]) {
      const f = { ...base, runtime_reason, detail: "PRIVATE" };
      const info = failureInfo(f);
      assert.ok(info.summary.includes(language === "zh" ? zh : en), runtime_reason);
      assert.equal(info.action, "diagnostics");
      assert.ok(receipt(f).some(([, value]) => value === runtime_reason));
      assert.doesNotMatch(JSON.stringify([info, receipt(f)]), /PRIVATE/);
    }
    for (const invalid of [{ source: "claude" }, { stage: "rpc" }, { check: "model_list" }, { runtime_reason: "PRIVATE" }]) {
      const f = { ...protocol, runtime_reason: "tool_input", ...invalid };
      assert.equal(failureInfo(f).summary, failureInfo(protocol).summary);
      assert.doesNotMatch(JSON.stringify(receipt(f)), /tool_input|PRIVATE|model_list/);
    }
    const { pendingSummary } = await source("workflow-progress-rows");
    const pending = { kind: "needs_decision", node_id: "doc", attempt_no: 2, run_id: "run", pending_id: "pending",
      actions: ["continue", "terminate"], reason: "write_unconfirmed" };
    const summary = pendingSummary(pending, new StarsElement("div"));
    const visible = summary.children.filter(child => child !== summary.querySelector("details")).map(n => n.textContent).join(" ");
    for (const text of language === "zh" ? ["节点 doc", "尝试 #2", "不要重复提交", "继续、终止实例"]
      : ["Node doc", "attempt #2", "Do not resubmit", "Continue, Terminate instance"]) assert.ok(visible.includes(text), text);
    const stalled = pendingSummary({ ...pending, reason: "no_progress" }, new StarsElement("div"));
    assert.ok(stalled.textContent.includes(language === "zh" ? "剩余次数" : "remaining attempts"));
    assert.doesNotMatch(stalled.textContent, /Codex|tool_input|protocol_invalid/);
  });

  test("diagnostic IDs in history, live details and copied receipts · " + language, async ctx => {
    starsDOM();
    const history = new StarsElement("div"), tail = new StarsElement("div");
    for (const list of [history, tail]) list.insertBefore = (node, next) => next ? next.before(node) : list.append(node);
    document.body.append(history, tail);
    const writes = [], applied = [];
    const clipboard = Object.getOwnPropertyDescriptor(navigator, "clipboard");
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { async writeText(text) { writes.push(text); } } });
    ctx.after(() => {
      if (clipboard) Object.defineProperty(navigator, "clipboard", clipboard);
      else delete navigator.clipboard;
    });
    globalThis.Node = StarsElement;
    globalThis.MouseEvent = class extends Event {
      constructor() { super("contextmenu", { cancelable: true }); this.button = 2; }
    };
    let frames;
    globalThis.window = Object.assign(new EventTarget(), {
      __STARSCODE_SYSTEM_LANGUAGE__: language, getSelection() {}, setTimeout() {},
      __TAURI_INTERNALS__: { transformCallback: () => 1, async invoke(method, args, options) {
        if (options?.headers?.["x-starscode-logs-open"] === "prepare") return "page";
        const input = args[SERIALIZE_TO_IPC_FN]?.() ?? args;
        switch (method) {
          case "logs_subscribe":
            frames = input.frames;
            return { subscription_id: "logs", head_seq: "2" };
          case "logs_query": return { head_seq: "2", floor_seq: "0", has_more: false, entries: [old, busy], ingress_dropped: 0 };
          case "logs_applied": return applied.push(input.seq);
          case "logs_unsubscribe": return;
          default: assert.fail(method);
        }
      } },
    });
    const { DiagnosticsStream, updateRows } = await source("diagnostics", "export { DiagnosticsStream, updateRows };");
    const stream = new DiagnosticsStream((view, change) => {
      if (change === "latest") updateRows(history, view.history);
      if (change === "tail") updateRows(tail, view.tail);
    });
    ctx.after(() => stream.close());
    stream.connectionChanged({ status: "connected", negotiated: { instance_id: "c".repeat(32) } });
    stream.open();
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(history.children.length, 2);
    assert.ok(!history.children[0].textContent.includes(label));
    frames.onmessage({ kind: "log_entry", subscription_id: "logs", entry: failed });
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(applied, ["3"]);
    for (const [node, row] of [[history.children[1], busy], [tail.children[0], failed]]) {
      node.open = true;
      assert.ok(node.querySelector("summary").textContent.includes(row.result));
      assert.ok(node.querySelector("dl").textContent.includes(label + row.correlation_id));
      node.dispatchEvent(new MouseEvent());
      const copy = document.body.querySelector(".context-menu").querySelectorAll("button")[1];
      copy.click();
      assert.ok(writes.at(-1).includes(label + " = " + row.correlation_id));
      assert.ok(writes.at(-1).includes(row.result));
    }
    assert.match(writes.at(-1), /process_exit/);
    assert.match(writes.at(-1), / = 17/);
    frames.onmessage({ kind: "log_entry", subscription_id: "logs", entry: {
      ...old, seq: "4", component: "core", operation: "turn_finish", result: "failed",
      failure: { ...protocol, runtime_reason: "tool_input", detail: "PRIVATE" },
    } });
    await new Promise(resolve => setImmediate(resolve));
    const runtime = tail.children.find(n => n.textContent.includes("tool_input"));
    assert.ok(runtime.querySelector("summary").textContent.includes(language === "zh" ? "声明的输入" : "announced input"));
    runtime.dispatchEvent(new MouseEvent());
    document.body.querySelector(".context-menu").querySelectorAll("button")[1].click();
    assert.ok(writes.at(-1).includes((language === "zh" ? "运行原因" : "Runtime reason") + " = tool_input"));
    assert.match(writes.at(-1), /protocol_invalid/);
    assert.doesNotMatch(writes.at(-1), /PRIVATE/);
  });
}
