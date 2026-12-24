import assert from "node:assert/strict";
import { test } from "node:test";
import { source } from "./test-bundle.mjs";

const wire = await source("shared-wire");
const bridge = await source("bridge");
const { language: prompt_language } = await source("i18n");
const { confirmation, nextPreparation, afterRefusal, confirmedFailure, matchesReceipt, observeReceipt } = await source("handoff-recovery");
const { importPreview, importStatus } = await source("handoff-import");
const { ThreadProjection } = await source("projection");
const { driverAgent } = await source("agent-mark");
const { maxHandoffBytes, maxInputBytes } = await source("types");

const tree_id = "1".repeat(32);
const run_id = "2".repeat(32);
const ack = { major: 2, minor: 0, mode: "persistent", instance_id: tree_id, capabilities: ["core"] };
const scope = { tree_id, workspace: "project" };
const query = { ...scope, head_seq: "9", target: { driver: "codex", model: "p/other", action: "resume", mode: "agent" } };
const selection = { driver: "native", model: "p/current", provider: "p", role: "general", requested_mode: "agent",
  effective_mode: "agent", permission_tier: "work", permission_rules: { sha256: "f".repeat(64), restricted: false },
  effective_permission: 15, backend_ref: "source" };
const target = { ...selection, driver: "codex", model: "p/other", backend_ref: "previous" };
const metadata = { source: { seq: "1", selection }, target, base_seq: "9", bytes: 4, sha256: "a".repeat(64), confirmation_sha256: "b".repeat(64) };
const root = { tree_id, run_id, start_seq: "10", head_seq: "12", selection, handoff_state: "unconfirmed", state: "failed" };
const receipt = { ...metadata, state: "unconfirmed", effective_binding: metadata.source, reason: "handoff_resume_unverified" };
const input = "new question";
const digest = await wire.questionDigest(input);
const prepare = { ...scope, driver: target.driver, model: target.model };
const context = { ...digest, include: ["2:2:1", "3:3:1"], exclude: ["4:5:1"] };
const plan = { action: "resume", sent: ["2:2:1"], skipped: ["4:5:1", "3:3:1"], omitted_count: 1 };
const record = { ...metadata, body: "edit", plan };
const prepared = { record, context };
const route = { mode: "model", model: "compact/vendor/name" };
const replacement = { ...record, target: { ...target }, plan: { ...plan, sent: [], action: "replace",
  reason: "resume_point_missing", import: { ...route, refs: plan.sent } } };
delete replacement.target.backend_ref;
const product = { mode: "model", attempted: true, bytes: 11, sha256: "c".repeat(64) };
const imported = { ...metadata, state: "applied", effective_binding: { seq: "12", selection: target },
  import: { ...route, result: product } };

test("handoff continuity is negotiated per connection and rejects missing, inconsistent or mixed capabilities", () => {
  const grant = { ...ack, handoff_continuity: true };
  const yes = { state: "allowed", reason: "supported" };
  const no = reason => ({ state: "blocked", reason });
  const condition = reason => ({ state: "conditional", reason, conditions: [reason] });
  const conditional = condition("acp_resume_required");
  const continuity = { resume: conditional, progress_proof: no("progress_proof_unsupported"),
    text_context: conditional, delivery_receipt: conditional, structured_history: no("structured_history_unsupported"),
    context_recall: condition("recall_registration_required") };
  const catalog = { root: yes, resume: conditional, handoff: conditional, continuity };
  const valid = (change, connection = grant) => wire.validCatalogContinuity({ ...catalog, ...change }, connection);
  assert.equal(valid({}), true);
  assert.equal(valid({}, ack), false);
  const old = { resume: { ...yes, conditions: ["other"] }, handoff: yes };
  assert.equal(wire.validCatalogContinuity(old, ack), true);
  assert.equal(wire.validCatalogContinuity(old, grant), false);
  for (const k of Object.keys(continuity)) {
    const partial = { ...continuity };
    delete partial[k];
    assert.equal(valid({ continuity: partial }), false, k);
  }
  for (const change of [{ extra: yes }, { structured_history: null }, { progress_proof: no("supported") },
    { delivery_receipt: { ...yes, reason: "delivery_receipt_unsupported" } }, { text_context: { ...conditional, conditions: [] } },
    { resume: { ...conditional, conditions: ["other"] } }, { context_recall: yes }]) {
    assert.equal(valid({ continuity: { ...continuity, ...change } }), false);
  }
  for (const change of [{ root: no("instance_disabled") }, { resume: yes }, { handoff: yes }]) assert.equal(valid(change), false);
  const blocked = no("instance_disabled");
  assert.equal(valid({ root: blocked, handoff: blocked, resume: blocked,
    continuity: Object.fromEntries(Object.keys(continuity).map(k => [k, blocked])) }), true);
  const restricted = { ...continuity, delivery_receipt: no("delivery_receipt_unsupported") };
  assert.equal(valid({ continuity: restricted }), false);
  assert.equal(valid({ continuity: restricted, handoff: no("handoff_unsupported") }), true);
  const actual = { ...continuity, text_context: yes, delivery_receipt: yes,
    resume: no("resume_unavailable"), context_recall: no("recall_registration_required") };
  const source = { ...selection, driver: "acp" };
  const same = { ...replacement, source: { seq: "1", selection: source }, target: { ...source }, continuity: actual,
    plan: { ...replacement.plan, reason: "resume_unavailable" } };
  delete same.target.backend_ref;
  const request = { ...prepare, driver: "acp", model: source.model, context: digest };
  assert.ok(wire.validPreview(same, request, grant));
  assert.equal(wire.validPreview(same, request, ack), false);
  for (const bad of [false, 0, null, ""]) {
    assert.equal(wire.validPreview({ ...record, continuity: bad }, { ...prepare, context: digest }, ack), false);
  }
  assert.equal(wire.validPreview(record, { ...prepare, context: digest }, grant), false);
  for (const change of [{ resume: yes }, { text_context: no("text_context_unsupported") }, { context_recall: continuity.context_recall }]) {
    assert.equal(wire.validPreview({ ...same, continuity: { ...actual, ...change } }, request, grant), false);
  }
  assert.equal(wire.validPreview({ ...same, plan: { ...same.plan, reason: "resume_unsupported" } }, request, grant), false);
  assert.equal(wire.validPreview({ ...same, plan: { ...same.plan, reason: "resume_unavailable" } },
    { ...request, context: { ...digest, fresh: true } }, grant), false);
  const open = { ...record, target: replacement.target, plan: { ...plan, action: "open" }, continuity: actual };
  assert.ok(wire.validPreview(open, { ...prepare, context: digest }, grant));
  assert.equal(wire.validPreview({ ...record, continuity: actual }, { ...prepare, context: digest }, grant), false);
  const verified = { ...actual, resume: yes, progress_proof: condition("progress_verification_required"), context_recall: yes };
  assert.ok(wire.validPreview({ ...record, continuity: verified }, { ...prepare, context: digest }, grant));
});

test("only a negotiated, explicitly unsent generic ACP turn can prepare the same target", () => {
  const grant = { ...ack, handoff_continuity: true };
  const active = { ...root, selection: { ...selection, driver: "acp" } };
  const params = { session_id: tree_id, workspace: scope.workspace, input };
  const refusal = (p, a = grant, profile = "local-command", r = active, reason = "resume_unavailable") =>
    afterRefusal(reason, r, { ...params, ...p }, undefined, a, profile);
  assert.deepEqual(refusal({}), { input, expected: "resume_unavailable",
    prepare: { ...scope, driver: "acp", model: selection.model } });
  for (const change of [{ model: "p/new" }, { role: "other" }, { driver: "native" }, { permission_tier: "full" },
    { provider: "other" }, { attachments: [] }, { profile_ref: {} }, { handoff: {} }]) assert.equal(refusal(change), undefined);
  const cold = driverAgent("acp", new ThreadProjection(active).acpProfile);
  assert.equal(cold, "acp");
  assert.deepEqual(refusal({}, grant, cold), refusal({}));
  for (const profile of ["kimi-code", "unknown"]) assert.equal(refusal({}, grant, driverAgent("acp", profile)), undefined);
  for (const a of [ack, { ...grant, mode: "ephemeral" }, { ...grant, capabilities: [] }]) {
    assert.equal(refusal({}, a), undefined);
    assert.equal(refusal({}, a, cold), undefined);
  }
  assert.equal(refusal({}, grant, "local-command", { ...active, effort_locked: true }), undefined);
  for (const reason of ["resume_unsupported", "permission_unsupported", "handoff_delivery_unconfirmed", "run_unresolved"]) {
    assert.equal(refusal({}, grant, "local-command", active, reason), undefined);
  }
});

test("applied receipts must follow run.started even at the sequence limit", () => {
  const max = 9223372036854775807n;
  for (const [base, effective, valid] of [
    [9n, 10n, false], [9n, 11n, true], [max - 2n, max, true], [max - 1n, max, false], [max, max, false],
  ]) {
    const value = { ...metadata, state: "applied", base_seq: String(base), effective_binding: { seq: String(effective), selection: target } };
    assert.equal(wire.validReceipt(value, ack), valid);
  }
});

test("only a closed unresolved reply for the original handoff ticket can pin a run", async () => {
  const ticket = "3".repeat(32);
  const params = { workspace: scope.workspace, session_id: tree_id, input, driver: target.driver, model: target.model };
  const handoff = confirmation(prepared);
  const pinned = [];
  const guard = { ack, current: () => true, rememberHandoffRun: run => pinned.push(run) };
  let error;
  globalThis.window = { __TAURI_INTERNALS__: { invoke(method, args) {
    assert.equal(method, "start_turn");
    const call = args.__TAURI_TO_IPC_KEY__();
    if (call.prepare) return ticket;
    throw error;
  } } };
  try {
    const unresolved = { code: "run_unresolved", request_id: ticket };
    const valid = { ...unresolved, accepted_run_id: run_id };
    for (error of [{ ...valid, request_id: tree_id }, { ...valid, accepted_run_id: "invalid" },
      { ...valid, code: "head_conflict" }, { ...valid, failure: {} }]) {
      await assert.rejects(bridge.start_turn({ ...guard, params: { ...params, handoff } }), unresolved);
    }
    error = valid;
    await assert.rejects(bridge.start_turn({ ...guard, params }), unresolved);
    assert.deepEqual(pinned, []);
    await assert.rejects(bridge.start_turn({ ...guard, params: { ...params, handoff } }), unresolved);
    assert.deepEqual(pinned, [run_id]);
  } finally {
    delete globalThis.window;
  }
});

test("delivered Codex history failures keep the receipt and require an explicit new thread", async () => {
  const reason = "handoff_history_unverified";
  const applied = { ...metadata, state: "applied", effective_binding: imported.effective_binding, reason };
  const active = { ...root, selection: target, handoff_state: "applied" };
  assert.ok(wire.validReceipt(applied, ack));
  assert.ok(matchesReceipt(active, applied));
  assert.equal(confirmedFailure(active, applied), undefined);
  assert.equal(wire.validReceipt({ ...receipt, reason }, ack), false);
  assert.equal(wire.validReceipt({ ...imported, reason }, ack), false);
  const other = { ...target, driver: "native" };
  assert.equal(wire.validReceipt({ ...applied, target: other, effective_binding: { seq: "12", selection: other } }, ack), false);
  const params = { session_id: tree_id, workspace: scope.workspace, input };
  assert.deepEqual(afterRefusal(reason, active, params), { prepare, input, expected: reason });
  assert.equal(afterRefusal(reason, active, { ...params, handoff: confirmation(prepared, false) }), undefined);
  assert.equal(afterRefusal(reason, root, params), undefined);
  const renewed = { ...replacement, source: applied.effective_binding, base_seq: "12", plan: { ...replacement.plan, reason } };
  const probe = { ...prepare, context, body: renewed.body };
  assert.ok(wire.validPreview(renewed, probe));
  assert.equal(wire.validPreview(renewed, { ...probe, context: { ...context, fresh: true } }), false);
  assert.equal(wire.validPreview({ ...renewed, target }, probe), false);
  assert.throws(() => confirmation({ record: renewed, context }, false));
  assert.equal(confirmation({ record: renewed, context }, true).confirm_new, true);

  const { elements, node, session, draft } = handoffCard();
  session.root = active;
  try {
    const { createHandoff } = await source("handoff");
    const submissions = [];
    const ui = createHandoff(session, node("textarea"), params => submissions.push(params), () => undefined);
    ui.preview(afterRefusal(reason, active, params), draft, { record: renewed, context });
    assert.ok(elements.some(e => /已送达 Codex|Codex received the handoff/.test(e.textContent)));
    assert.equal(submissions.length, 0);
    elements.find(e => e.tag === "button" && e.className === "warning").onclick({ detail: 1 });
    assert.equal(submissions.length, 1);
    assert.equal(submissions[0].input, input);
    assert.equal(submissions[0].handoff.confirm_new, true);
  } finally {
    delete globalThis.document;
  }
});

test("a grant change or a stale draft invalidates the original start and guidance tickets", async () => {
  for (const change of ["rights", "instance"]) for (const method of ["start_turn", "steer_turn"]) {
    const grant = structuredClone(ack);
    const params = method === "start_turn" ? { workspace: scope.workspace, session_id: tree_id, input }
      : { ...scope, run_id, start_seq: "1", binding_seq: "1", input };
    let calls = 0;
    globalThis.window = { __TAURI_INTERNALS__: { invoke(command, args) {
      ++calls;
      assert.equal(command, method);
      assert.deepEqual(args.__TAURI_TO_IPC_KEY__(), { prepare: tree_id });
      assert.deepEqual(args.__TAURI_TO_IPC_KEY__(), {});
      if (change === "rights") grant.capabilities = [];
      else grant.instance_id = run_id;
      return run_id;
    } } };
    try {
      await assert.rejects(bridge[method]({ params, ack: grant, current: () => true }, () => assert.fail()), { code: "write_not_submitted" });
      await assert.rejects(bridge[method]({ params, ack: grant, current: () => false }, () => assert.fail()), { code: "write_not_submitted" });
      assert.equal(calls, 1);
    } finally {
      delete globalThis.window;
    }
  }
});

test("shared reads remain on the original instance and discard results after a head change", async () => {
  let live = true;
  let sent;
  globalThis.window = { __TAURI_INTERNALS__: { invoke(_command, args) {
    sent = args.__TAURI_TO_IPC_KEY__();
    live = false;
    return { head_seq: query.head_seq, items: [] };
  } } };
  try {
    await assert.rejects(bridge.read_shared_context({ params: query, ack: { ...ack, instance_id: tree_id }, current: () => live }),
      { code: "invalid_result" });
    assert.deepEqual(sent, { expected_instance: tree_id, params: JSON.stringify({ ...query, prompt_language }) });
  } finally {
    delete globalThis.window;
  }
});

test("core grant, persistent official authorization and target field limits", () => {
  assert.ok(wire.validRead(query, ack));
  for (const missing of ack.capabilities) {
    const partial = { ...ack, capabilities: ack.capabilities.filter(c => c !== missing) };
    assert.equal(wire.validRead(query, partial), false);
    assert.equal(wire.validPrepare({ ...prepare, context }, partial), false);
    assert.equal(wire.validReceipt(receipt, partial), false);
    assert.equal(wire.validConfirmation(confirmation(prepared), partial), false);
  }
  const official = { ...query, target: { ...query.target, driver: "antigravity", action: "replace" } };
  assert.equal(wire.validRead(official, { ...ack, mode: "ephemeral" }), false);
  assert.ok(wire.validRead(official, ack));
  const { mode, ...withoutMode } = query.target;
  assert.ok(wire.validRead({ ...scope, head_seq: "9" }, ack));
  assert.ok(wire.validRead({ ...query, target: { ...withoutMode, mode: "plan" } }, ack));
  for (const invalid of [false, null, withoutMode, ...["", "Agent", "auto", null, 1].map(mode => ({ ...withoutMode, mode })),
    { ...query.target, effective_mode: mode }, { ...query.target, effective_permission: 15 },
    { ...query.target, backend_ref: "old" }, { ...query.target, point: {} }]) {
    assert.equal(wire.validRead({ ...query, target: invalid }, ack), false);
  }
});

test("only resolved prompt languages are accepted on shared reads, preparation and starts", () => {
  const turn = { workspace: scope.workspace, session_id: tree_id, model: target.model, driver: target.driver,
    input, handoff: confirmation(prepared) };
  for (const value of ["zh", "en", "", null, "zh-CN", "system", true]) {
    const valid = value === "zh" || value === "en";
    assert.equal(wire.validRead({ ...query, prompt_language: value }, ack), valid);
    assert.equal(wire.validPrepare({ ...prepare, prompt_language: value }, ack), valid);
    assert.equal(wire.validHandoffStart({ ...turn, prompt_language: value }, ack), valid);
  }
});

test("excluded sources only have unfiltered restore markers at the requested head", () => {
  const item = { ref: "2:3:1", run_id, task_id: tree_id, admission_seq: "2", kind: "tool", state: "excluded", pinned: false, confirmed: false };
  const page = { head_seq: "9", items: [item], next_cursor: "next" };
  assert.ok(wire.validPage(page, query));
  for (const change of [{ path: "lib/f" }, { keyword: "needle" }, { head_seq: "8" }, { run_id: tree_id }, { cursor: "next" }]) {
    assert.equal(wire.validPage(page, { ...query, ...change }), false);
  }
  for (const change of [{ path: "lib/f" }, { excerpt: "sensitive" }, { confirmed: true }, { pinned: true }, { ref: "2:10:1" },
    { ref: "02:3:1" }, { ref: "2:3:0" }, { ref: "2:3" }, { admission_seq: 2 }, { backend_ref: "private" }]) {
    assert.equal(wire.validPage({ ...page, items: [{ ...item, ...change }] }, query), false);
  }
  const known = { ...page, items: [{ ...item, state: "known" }] };
  assert.ok(wire.validPage(known, query));
  assert.equal(wire.validPage(known, { ...scope, head_seq: "9" }), false);
  const change = { ...scope, base_head_seq: "9", ref: item.ref };
  for (const op of ["pin", "unpin", "withdraw", "restore", "confirm", "exclude"]) {
    assert.ok(wire.validUpdate({ ...change, op }));
    assert.equal(wire.validUpdate({ ...change, op, text: "wrong" }), false);
  }
  assert.ok(wire.validUpdate({ ...change, op: "correct", text: "x".repeat(4096) }));
  assert.equal(wire.validUpdate({ ...change, op: "correct", text: "中".repeat(1366) }), false);
});

test("private events advance only the cursor, including after a terminal turn", () => {
  const projection = new ThreadProjection({ ...root });
  let i = 12;
  for (const type of ["context.changed", "context.recall", "context.received", "backend.progress", "handoff.compacted"]) {
    const seq = String(++i);
    for (const payload of [null, [], { ref: "2:3:1" }, { point: "private" }]) {
      assert.throws(() => projection.apply({ seq, type, payload }));
    }
    assert.throws(() => projection.apply({ seq, type, payload: {}, candidate: {} }));
    assert.equal(projection.view.head_seq, String(i - 1));
    projection.apply({ seq, type, payload: {} });
    assert.deepEqual(projection.view, { ...root, head_seq: seq });
  }
});

test("both full byte budgets and the no-plan frozen template probe", async () => {
  assert.equal(maxInputBytes, 1 << 20);
  assert.equal(maxHandoffBytes, 5 << 20);
  const full = await wire.questionDigest("\u0001".repeat(maxInputBytes));
  assert.equal(full.input_bytes, maxInputBytes);
  await assert.rejects(wire.questionDigest("x".repeat(maxInputBytes + 1)));
  assert.ok(wire.validPrepare({ ...prepare, context: full, body: "\u0002".repeat(maxHandoffBytes) }, ack));
  assert.equal(wire.validPrepare({ ...prepare, context: full, body: "x".repeat(maxHandoffBytes + 1) }, ack), false);
  const body = "x".repeat(maxHandoffBytes - 3) + "中";
  const direct = { ...prepare, session_id: tree_id, input: "\u0001".repeat(maxInputBytes),
    handoff: confirmation({ record: { ...replacement, body }, context: full }, true) };
  delete direct.tree_id;
  assert.ok(wire.validHandoffStart(direct, ack));
  assert.equal(wire.validHandoffStart({ ...direct, input: direct.input + "x" }, ack), false);
  for (const bad of [body + "x", " ", "\ud800"]) {
    assert.equal(wire.validConfirmation({ ...direct.handoff, body: bad }, ack), false);
    assert.equal(wire.validPrepare({ ...prepare, body: bad }, ack), false);
  }
  const frozen = { ...metadata, target: { ...target }, body: "edit" };
  delete frozen.target.backend_ref;
  assert.ok(wire.validPreview(frozen, { ...prepare, context: digest }));
  assert.equal(wire.validPreview(frozen, { ...prepare, context }), false);
  assert.ok(wire.validConfirmation(confirmation({ record: frozen }), ack));
  assert.deepEqual(Object.keys(confirmation({ record: frozen })).sort(), ["base_seq", "body", "confirmation_sha256", "confirmed"]);
});

test("a notebook deny rule is valid in a handoff and keeps the canonical tool order", () => {
  const request = { ...prepare, context, body: "edit" };
  const preview = structuredClone(record);
  const rules = { ...selection.permission_rules, restricted: true, denied_tools: "recall_context,task_notebook" };
  preview.source.selection.permission_rules = rules;
  assert.equal(wire.validPreview(preview, request), false);
  preview.target.permission_rules = rules;
  assert.ok(wire.validPreview(preview, request));
  rules.denied_tools = "task_notebook,recall_context";
  assert.equal(wire.validPreview(preview, request), false);
});

test("edited deletions survive refusal without altering the confirmed request", () => {
  assert.ok(wire.validPreview(record, { ...prepare, context, body: "edit" }));
  assert.equal(wire.validPreview(record, { ...prepare, context }), false);
  const handoff = confirmation(prepared);
  const next = nextPreparation({ input, prepare }, prepared);
  assert.deepEqual(handoff.context, context);
  assert.deepEqual(next.context, { ...digest, include: ["2:2:1"], exclude: ["4:5:1", "3:3:1"] });
  assert.ok(wire.validConfirmation(handoff, ack));
  assert.equal(wire.validConfirmation({ ...handoff, confirm_new: true }, ack), false);
  const params = { workspace: scope.workspace, session_id: tree_id, model: target.model, driver: target.driver, input, handoff };
  assert.ok(wire.validHandoffStart(params, ack));
  for (const change of [{ backend_ref: "old" }, { point: {} }, { attachments: [] }, { role: "other" }, { action: "open" }]) {
    assert.equal(wire.validHandoffStart({ ...params, ...change }, ack), false);
  }
  const fresh = afterRefusal(receipt.reason, root, params, next);
  assert.deepEqual(fresh, { ...next, context: { ...next.context, fresh: true }, expected: receipt.reason });
  assert.equal(afterRefusal("handoff_context_overflow", root, params, next), next);
  assert.equal(afterRefusal("handoff_context_overflow", { ...root, effort_locked: true }, params, next), undefined);
  for (const code of ["run_unresolved", "handoff_delivery_unconfirmed", "head_conflict", "permission_denied"]) {
    assert.equal(afterRefusal(code, root, params, next), undefined);
  }
  const old = afterRefusal("context_withdrawn", root, { workspace: scope.workspace, session_id: tree_id, input });
  assert.deepEqual(old.prepare, { ...scope, driver: selection.driver, model: selection.model });
  assert.equal(old.context, undefined);
  for (const change of [{ provider: "other" }, { driver: target.driver }, { model: target.model }, { session_id: run_id }]) {
    assert.equal(afterRefusal("context_withdrawn", root, { workspace: scope.workspace, session_id: tree_id, input, ...change }), undefined);
  }
  const replace = { record: { ...replacement, plan: { ...replacement.plan, reason: receipt.reason } }, context: fresh.context };
  assert.ok(wire.validPreview(replace.record, { ...prepare, context: fresh.context }));
  assert.throws(() => confirmation(replace));
  assert.throws(() => confirmation(prepared, true));
  const approved = confirmation(replace, true);
  assert.ok(wire.validConfirmation(approved, ack));
  assert.equal(approved.body, replace.record.body);
  assert.equal("import" in approved, false);
  assert.equal(wire.validConfirmation({ ...approved, import: route }, ack), false);
  assert.equal(wire.validConfirmation({ ...approved, confirm_new: false }, ack), false);
  assert.equal(wire.validConfirmation({ ...approved, action: "open" }, ack), false);
});

test("only a matching, explicitly undelivered attempt permits recovery", () => {
  const attempt = { run: run_id, hash: metadata.confirmation_sha256, action: plan.action, request: nextPreparation({ input, prepare }, prepared) };
  assert.ok(wire.validReceipt(receipt, ack));
  assert.equal(confirmedFailure(root, receipt, attempt), receipt.reason);
  for (const v of [null, { ...receipt, reason: undefined }, { ...receipt, reason: "handoff_delivery_unconfirmed" },
    { ...receipt, state: "pending" }, { ...receipt, base_seq: "8" }, { ...receipt, confirmation_sha256: "c".repeat(64) },
    { ...receipt, target: { ...target, model: "other" } }]) assert.equal(confirmedFailure(root, v, attempt), undefined);
  assert.equal(confirmedFailure({ ...root, handoff_state: "applied" }, receipt, attempt), undefined);
  assert.equal(wire.validReceipt({ ...receipt, reason: "untrusted" }, ack), false);
  assert.equal(wire.validReceipt({ ...receipt, state: "applied" }, ack), false);
  assert.equal(wire.validReceipt({ ...receipt, effective_binding: { seq: "1", selection: target } }, ack), false);
});

test("a pre-dispatch failure must match a failed open or resume, never an import or a conflicting receipt", () => {
  const attempt = { run: run_id, hash: metadata.confirmation_sha256, action: "resume", request: nextPreparation({ input, prepare }, prepared) };
  const unsent = { ...receipt, reason: "handoff_not_sent" };
  assert.ok(wire.validReceipt(unsent, ack));
  assert.equal(confirmedFailure(root, unsent, attempt), unsent.reason);
  for (const change of [{ state: "pending" }, { state: "applied", effective_binding: imported.effective_binding },
    { effective_binding: { ...metadata.source, seq: "2" } }, { target: selection }, { target: replacement.target },
    { import: route }, { import: imported.import }]) {
    assert.equal(wire.validReceipt({ ...unsent, ...change }, ack), false);
  }
  assert.equal(confirmedFailure(root, unsent), undefined);
  for (const change of [{ state: "cancelled" }, { state: "running" }, { state: "completed" }, { run_id: tree_id },
    { start_seq: "11" }, { handoffConfirmation: metadata.sha256 }, { handoffTarget: { ...target, backend_ref: "other" } }]) {
    assert.equal(confirmedFailure({ ...root, ...change }, unsent, attempt), undefined);
  }
  const locked = { ...root };
  assert.ok(observeReceipt(locked, { ...receipt, reason: "handoff_delivery_unconfirmed" }, attempt.hash, attempt));
  assert.equal(observeReceipt(locked, unsent, attempt.hash, attempt), false);
  assert.equal(confirmedFailure(locked, unsent, attempt), undefined);
});

test("a failure after delivery keeps the target binding", () => {
  const projection = new ThreadProjection({ ...root, state: "completed" });
  const payload = { run_id: "3".repeat(32), task_id: tree_id };
  const { target: selected, ...handoff } = metadata;
  for (const invalid of [{ import: route }, { handoff: { ...handoff, import: route } }, { handoff: { ...handoff, confirmation_sha256: "" } }]) {
    const thread = new ThreadProjection({ ...root, state: "completed" });
    assert.throws(() => thread.apply({ seq: "13", type: "run.started", payload: { ...payload, selection: selected, ...invalid } }));
  }
  projection.apply({ seq: "13", type: "run.started", payload: { ...payload, selection: selected, handoff } });
  assert.equal(projection.view.handoffConfirmation, metadata.confirmation_sha256);
  assert.deepEqual(projection.view.selection, selection);
  projection.apply({ seq: "14", type: "handoff.applied", payload });
  projection.apply({ seq: "15", type: "run.finished", payload: { ...payload, state: "failed" } });
  assert.equal(projection.view.handoff_state, "applied");
  assert.deepEqual(projection.view.selection, target);
});

test("Native model changes keep direct turns separate from confirmed replacement previews", async () => {
  const { nextTurn } = await source("turn");
  const session = { root, selectedTree: tree_id, workspace: scope.workspace, caughtUp: true,
    connection: { status: "connected", negotiated: ack } };
  const draft = { edits: { input: { value: input }, model: { value: target.model } } };
  assert.deepEqual(nextTurn(session, draft, false), { workspace: scope.workspace, session_id: tree_id, input, model: target.model });
  const request = nextTurn(session, { ...draft, takeover: true }, false);
  const probe = { ...request.prepare, context, body: replacement.body };
  const v = { ...replacement, target: { ...replacement.target, driver: "native" } };
  assert.ok(wire.validPreview(v, probe));
  const reason = code => ({ ...v, plan: { ...v.plan, reason: code } });
  assert.ok(wire.validPreview(reason("context_withdrawn"), probe));
  const fresh = { ...probe, context: { ...context, fresh: true } };
  assert.ok(wire.validPreview(reason("handoff_resume_unverified"), fresh));
  assert.equal(wire.validPreview(reason("handoff_resume_unverified"), probe), false);
  for (const code of ["resume_unsupported", "handoff_history_unverified"]) assert.equal(wire.validPreview(reason(code), probe), false);
  assert.equal(wire.validPreview(v, { ...probe, model: "p/stale" }), false);
  assert.equal(wire.validPreview({ ...v, source: { ...v.source, selection: v.target } }, probe), false);
  for (const change of [{ role: "review" }, { backend_ref: "old" }]) {
    assert.equal(wire.validPreview({ ...v, target: { ...v.target, ...change } }, probe), false);
  }
  assert.equal(wire.validPreview({ ...v, plan: { ...v.plan, import: { ...route, refs: plan.skipped } } }, probe), false);
  assert.throws(() => confirmation({ record: v, context }, false));
  assert.ok(wire.validConfirmation(confirmation({ record: v, context }, true), ack));
});

test("replace alone has an import manifest, with disjoint selections and at most 2048 references", () => {
  const probe = { ...prepare, context, body: replacement.body };
  const valid = changes => wire.validPreview({ ...replacement, plan: { ...replacement.plan, ...changes } }, probe);
  assert.ok(valid({}));
  for (const change of [{ sent: plan.sent }, { sent: null }, { action: "open" }, { action: "resume" }, { import: null },
    { import: undefined }, { reason: "handoff_resume_unverified" }, { import: { ...route, refs: ["4:5:1"] } },
    { import: { ...route, refs: ["2:2:1", "2:2:1"] } }, { import: { ...route, refs: ["2:10:1"] } },
    { import: { ...route, refs: plan.sent, reason: "empty" } }, { import: { mode: "model", refs: plan.sent } },
    { import: { ...route, model: "bare", refs: plan.sent } }, { import: { mode: "local", refs: plan.sent, reason: "failed" } },
    { import: { ...route, refs: plan.sent, result: product } }]) assert.equal(valid(change), false);
  const list = Array.from({ length: 2046 }, (_, i) => `2:2:${i+1}`);
  assert.ok(valid({ import: { mode: "local", refs: list } }));
  assert.equal(valid({ import: { mode: "local", refs: [...list, "2:2:2047"] } }), false);
  const selected = { ...digest, include: list, exclude: plan.skipped };
  assert.ok(wire.validPrepare({ ...prepare, context: selected }, ack));
  assert.equal(wire.validPrepare({ ...prepare, context: { ...selected, exclude: [...plan.skipped, "5:5:1"] } }, ack), false);
  const same = { ...replacement, target: { ...selection } };
  delete same.target.backend_ref;
  const q = { ...probe, driver: selection.driver, model: selection.model };
  assert.equal(wire.validPreview(same, q), false);
  same.plan = { ...same.plan, reason: "context_withdrawn", import: { mode: "local", refs: [], reason: "empty" }, skipped: [...plan.skipped, ...plan.sent] };
  assert.ok(wire.validPreview(same, q));
  assert.equal(wire.validPreview(same, { ...q, context: { ...context, fresh: true } }), false);
});

test("receipt reports the actual result and fallback without implying delivery", () => {
  const valid = value => wire.validReceipt({ ...imported, import: value }, ack);
  assert.ok(valid(imported.import));
  assert.equal(valid(route), false);
  assert.equal(valid({ mode: "local", result: product }), false);
  assert.ok(valid({ mode: "local", result: { ...product, mode: "local", attempted: false, reason: "empty" } }));
  assert.equal(wire.validReceipt(imported, { ...ack, capabilities: [] }), false);
  for (const change of [{ bytes: 0 }, { bytes: maxHandoffBytes + 1 }, { sha256: "wrong" }, { attempted: false },
    { attempted: "true" }, { reason: "failed" }, { body: "private" }, { mode: "local" }, { mode: "other" }]) {
    assert.equal(valid({ ...route, result: { ...product, ...change } }), false);
  }
  assert.match(importPreview(replacement.plan.import), /compact\/vendor\/name/);
  assert.match(importPreview(replacement.plan.import), /cost extra|另行计费/);
  for (const [reason, attempted] of [["invalid", true], ["failed", true], ["overflow", true], ["overflow", false], ["unavailable", false]]) {
    const value = { ...route, result: { ...product, mode: "local", reason, attempted } };
    assert.ok(valid(value));
    const status = importStatus({ ...imported, import: value });
    assert.match(status, /Switched to local|改用本地/);
    assert.match(status, attempted ? /may have incurred charges|可能产生费用/ : /was not called|未调用压缩模型/);
    assert.match(status, /11/);
    assert.match(status, /received|已签收/);
    const pending = { ...imported, import: value, state: "pending", effective_binding: metadata.source };
    assert.ok(wire.validReceipt(pending, ack));
    assert.match(importStatus(pending), /Handoff pending|等待交接回执/);
    assert.doesNotMatch(importStatus(pending), /received|已签收/);
    const unconfirmed = importStatus({ ...pending, state: "unconfirmed" });
    assert.match(unconfirmed, /Handoff unconfirmed|交接投递未确认/);
    assert.doesNotMatch(unconfirmed, /received|已签收/);
  }
});

test("only a matching pre-product failure restores a new preview, retaining fresh and reviewed deletions", () => {
  const approval = { record: { ...replacement, plan: { ...replacement.plan, reason: receipt.reason } }, context: { ...context, fresh: true } };
  const request = nextPreparation({ input, prepare, expected: receipt.reason }, approval, true);
  assert.deepEqual(request.context, { ...digest, include: plan.sent, exclude: plan.skipped, fresh: true });
  assert.equal(request.editedBody, replacement.body);
  const attempt = { run: run_id, hash: metadata.confirmation_sha256, action: "replace", request };
  const unsent = { ...metadata, state: "unconfirmed", effective_binding: metadata.source, import: route };
  assert.ok(wire.validReceipt(unsent, ack));
  assert.match(importStatus(unsent), /charges|计费/);
  assert.equal(confirmedFailure(root, unsent, attempt), "import_incomplete");
  assert.equal(confirmedFailure(root, unsent), undefined);
  assert.equal(confirmedFailure(root, { ...unsent, reason: "handoff_context_overflow" }, attempt), "handoff_context_overflow");
  for (const bad of [null, { ...unsent, reason: "handoff_delivery_unconfirmed" }, { ...unsent, import: imported.import },
    { ...unsent, import: { ...route, model: "p/other" } }, { ...unsent, confirmation_sha256: product.sha256 },
    { ...unsent, import: undefined }, { ...unsent, state: "pending" }, { ...unsent, base_seq: "8" },
    { ...unsent, sha256: product.sha256 }, { ...unsent, bytes: product.bytes },
    { ...unsent, target: { ...target, effective_permission: 0 } },
    { ...unsent, source: { seq: "4", selection }, effective_binding: { seq: "4", selection } }]) {
    assert.equal(confirmedFailure(root, bad, attempt), undefined);
  }
  for (const change of [{ run_id: tree_id }, { tree_id: run_id }, { handoffConfirmation: product.sha256 },
    { start_seq: "11" }, { selection: target }, { state: "running" }]) {
    assert.equal(confirmedFailure({ ...root, ...change }, unsent, attempt), undefined);
  }
  const live = { ...root, selection: target, handoff_state: "applied", handoffConfirmation: metadata.confirmation_sha256 };
  assert.ok(matchesReceipt(live, imported, attempt));
  assert.equal(matchesReceipt(live, { ...imported, confirmation_sha256: product.sha256 }, attempt), false);
  assert.equal(matchesReceipt({ ...live, head_seq: "11" }, imported, attempt), false);
});

test("an observed compaction cannot disappear or change when the turn ends", () => {
  const projection = new ThreadProjection({ ...root, state: "running", handoff_state: "pending", tree_state: [] });
  const request = nextPreparation({ input, prepare }, { record: replacement, context });
  const attempt = { run: run_id, hash: metadata.confirmation_sha256, action: "replace", request };
  const pending = { ...metadata, import: imported.import, state: "pending", effective_binding: metadata.source };
  const missing = { ...pending, state: "unconfirmed", import: route };
  projection.apply({ type: "handoff.compacted", seq: "13", payload: {} });
  assert.equal(confirmedFailure({ ...root, handoffProduct: projection.view.handoffProduct }, missing, attempt), undefined);
  assert.equal(observeReceipt(projection.view, pending, product.sha256, attempt), false);
  assert.equal(projection.view.handoffProduct, true);
  assert.ok(observeReceipt(projection.view, pending, attempt.hash, attempt));
  projection.apply({ type: "run.finished", seq: "14", payload: { run_id, state: "failed" } });
  assert.equal(confirmedFailure(projection.view, missing, attempt), undefined);
  for (const change of [{ sha256: metadata.sha256 }, { bytes: 12 }, { mode: "local", reason: "failed" }]) {
    const changed = { ...missing, import: { ...route, result: { ...product, ...change } } };
    assert.equal(observeReceipt(projection.view, changed, attempt.hash), false);
  }
  assert.ok(observeReceipt(projection.view, { ...missing, import: imported.import }, attempt.hash));
  assert.ok(matchesReceipt(projection.view, { ...missing, import: undefined }, undefined, false));
  projection.apply({ type: "run.started", seq: "15", payload: { run_id: "3".repeat(32), selection } });
  assert.equal(projection.view.handoffProduct, undefined);
});

test("previews and stale receipts cannot submit a replacement or change its receiver", async () => {
  const grant = { ...ack, instance_id: tree_id };
  const preview = { ...replacement, sha256: (await wire.questionDigest(replacement.body)).input_sha256 };
  const probe = { ...prepare, context, body: preview.body };
  const commands = [];
  let live = true;
  let change = () => {};
  globalThis.window = { __TAURI_INTERNALS__: { invoke(method, args) {
    const call = args.__TAURI_TO_IPC_KEY__();
    commands.push({ method, call });
    if (method !== "start_turn") assert.deepEqual(args.__TAURI_TO_IPC_KEY__(), {});
    if (method === "prepare_handoff") return preview;
    if (method === "get_turn_handoff") {
      change();
      return imported;
    }
    assert.equal(method, "start_turn");
    if (call.prepare) {
      change();
      return run_id;
    }
    return { tree_id, run_id };
  } } };
  const guard = { ack: grant, current: () => live };
  try {
    const record = await bridge.prepare_handoff({ ...guard, params: probe });
    assert.deepEqual(commands, [{ method: "prepare_handoff", call: { expected_instance: tree_id, params: JSON.stringify({ ...probe, prompt_language }) } }]);
    const handoff = confirmation({ record, context }, true);
    const params = { workspace: scope.workspace, session_id: tree_id, model: target.model, driver: target.driver, input, handoff };
    for (const change of [{ confirm_new: false }, { result: product }, { model: route.model }, { import: route }, { action: "open" }]) {
      await assert.rejects(bridge.start_turn({ ...guard, params: { ...params, handoff: { ...handoff, ...change } } }), { code: "write_not_submitted" });
    }
    assert.equal(commands.length, 1);
    change = () => { live = false; };
    await assert.rejects(bridge.start_turn({ ...guard, params }), { code: "write_not_submitted" });
    assert.deepEqual(commands.at(-1).call, { prepare: tree_id });
    live = true;
    change = () => {};
    await bridge.start_turn({ ...guard, params });
    assert.deepEqual(commands.at(-1).call, { ticket: run_id, params: JSON.stringify({ ...params, prompt_language }) });
    assert.equal(commands.filter(c => c.call.ticket).length, 1);
    const lookup = { tree_id, run_id };
    for (change of [() => { live = false; }, () => { grant.instance_id = run_id; },
      () => { lookup.tree_id = run_id; }, () => { lookup.run_id = tree_id; }]) {
      live = true;
      grant.instance_id = tree_id;
      Object.assign(lookup, { tree_id, run_id });
      await assert.rejects(bridge.get_turn_handoff({ ...guard, params: lookup }), { code: "invalid_result" });
    }
  } finally {
    delete globalThis.window;
  }
});

function handoffCard() {
  // A handoff is a modal. Its open state and connection both gate submission.
  const elements = [];
  function node(tag) {
    const el = { tag, isConnected: true, value: "", attrs: {}, children: [],
      append(...items) { this.children.push(...items); }, prepend(...items) { this.children.unshift(...items); },
      replaceChildren(...items) { this.children = items; }, setAttribute(name, value) { this.attrs[name] = value; },
      addEventListener() {}, querySelector() {},
      querySelectorAll() { return []; },
      classList: {
        add(name) { el.className += " " + name; },
        remove(name) { el.className = el.className.split(" ").filter(value => value !== name).join(" "); },
      },
      showModal() { this.open = true; }, close() { this.open = false; },
      focus() {}, contains() { return false; }, scrollIntoView() {}, remove() { this.isConnected = false; } };
    elements.push(el);
    return el;
  }
  const grant = { ...ack, instance_id: tree_id };
  const session = { root: { ...root, head_seq: "9", effort_locked: false }, generation: 1, selectedTree: tree_id,
    workspace: scope.workspace, caughtUp: true, connection: { status: "connected", negotiated: grant } };
  const draft = { edits: { input: { value: input } }, revision: 1 };
  globalThis.document = { body: node("body"), createElement: node, createElementNS: (_, tag) => node(tag), getElementById: node, querySelector: node };
  return { elements, node, grant, session, draft };
}

test("the context browser pages with the preview's requested mode and omits the target outside previews", async () => {
  const { elements, node, session, draft } = handoffCard();
  const reads = [];
  try {
    const { createHandoff } = await source("handoff");
    const ui = createHandoff(session, node("textarea"), () => assert.fail(), () => undefined);
    globalThis.window = { __TAURI_INTERNALS__: { invoke(method, args) {
      const params = JSON.parse(args.__TAURI_TO_IPC_KEY__().params);
      reads.push({ method, params });
      return params.cursor ? { head_seq: "9", items: [] } : { head_seq: "9", items: [
        { ref: "2:2:1", run_id, task_id: tree_id, admission_seq: "2", kind: "input", state: "eligible", pinned: false, confirmed: false },
      ], next_cursor: "next" };
    } } };
    session.root.selection = target;
    for (const mode of ["plan", "agent"]) {
      elements.length = 0;
      const destination = { ...selection, requested_mode: mode, effective_mode: "plan", effective_permission: 0 };
      const preview = { ...record, source: { ...metadata.source, selection: target }, target: destination };
      const binding = { driver: selection.driver, model: selection.model };
      // Inherit the previous Native request on resume, even if its effective mode is narrower.
      ui.preview({ input, prepare: { ...scope, ...binding } }, draft, { record: preview, context });
      const details = elements.find(e => e.ontoggle);
      details.open = true;
      details.ontoggle();
      await new Promise(setImmediate);
      const params = { ...scope, head_seq: "9", target: { ...binding, action: "resume", mode }, prompt_language };
      assert.deepEqual(reads.shift(), { method: "read_shared_context", params });
      const browser = elements.find(e => e.className === "shared-browser");
      const more = browser.children.find(child => child.tag === "button" && !child.hidden);
      more.onclick();
      await new Promise(setImmediate);
      assert.deepEqual(reads.shift(), { method: "read_shared_context", params: { ...params, cursor: "next" } });
      ui.invalidate();
    }
    assert.equal(ui.materials.attrs["aria-haspopup"], "dialog");
    ui.update(false, false);
    assert.ok(!ui.materials.hidden && !ui.materials.disabled);
    ui.materials.onclick();
    await new Promise(setImmediate);
    assert.deepEqual(reads, [{ method: "read_shared_context", params: { ...scope, head_seq: "9" } }]);
  } finally {
    delete globalThis.window;
    delete globalThis.document;
  }
});

test("only one explicit click on a live, unedited replacement preview can submit its original material", async () => {
  const { elements, node, grant, session, draft } = handoffCard();
  const submissions = [];
  try {
    const { createHandoff } = await source("handoff");
    const ui = createHandoff(session, node("textarea"), params => submissions.push(params), () => undefined);
    for (const change of [{ tree_id: run_id }, { workspace: "other" }, { model: "p/wrong" }]) {
      ui.preview({ input, prepare: { ...prepare, ...change } }, draft, { record: replacement, context });
      assert.equal(ui.reviewing, false);
    }
    session.root.effort_locked = true;
    ui.preview({ input, prepare }, draft, { record: replacement, context });
    assert.equal(ui.reviewing, false);
    session.root.effort_locked = false;
    const open = () => {
      elements.length = 0;
      ui.preview({ input, prepare }, draft, { record: replacement, context });
      const card = elements.find(e => e.tag === "dialog" && e.className === "handoff");
      assert.ok(card.open);
      const button = elements.find(e => e.tag === "button" && e.className === "warning");
      assert.match(button.textContent, /^(Switch and send|继续切换并发送)$/);
      assert.ok(elements.some(e => e.textContent?.includes(route.model)));
      assert.ok(elements.some(e => e.tag === "code" && e.textContent.includes(plan.sent[0])));
      return { card, button, editor: elements.find(e => e.tag === "textarea") };
    };
    const cancelled = open();
    cancelled.card.oncancel({ preventDefault() {} });
    assert.ok(!cancelled.card.open && !cancelled.card.isConnected);
    cancelled.button.onclick({ detail: 0 });
    const edited = open();
    edited.editor.oninput();
    assert.equal(edited.button.disabled, true);
    edited.button.onclick({ detail: 0 });
    ui.invalidate();
    for (const expire of [() => { session.generation++; }, () => { session.root = { ...session.root }; },
      () => { draft.revision++; }, () => { draft.edits.model = { value: target.model }; }, () => { grant.instance_id = run_id; },
      () => { session.selectedTree = run_id; }, card => card.close(), card => card.remove()]) {
      const { button, card } = open();
      expire(card);
      button.onclick({ detail: 1 });
      ui.update();
      assert.equal(ui.reviewing, false);
      session.selectedTree = tree_id;
    }
    const { button } = open();
    button.onclick({ detail: 2 });
    assert.equal(submissions.length, 0);
    button.onclick({ detail: 0 });
    button.onclick({ detail: 0 });
    assert.equal(submissions.length, 1);
    assert.deepEqual(submissions[0].handoff, confirmation({ record: replacement, context }, true));
  } finally {
    delete globalThis.document;
  }
});
