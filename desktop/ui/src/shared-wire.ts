import { supportsMethod, validPromptLanguage } from "./protocol-helpers";
import { validBusinessId } from "./business-id";
import { officialEffortDriver, validThoughtLevel } from "./effort";
import { maxContextRefs, maxHandoffBytes, maxInputBytes, permissionTiers } from "./types";
import type {
  CatalogCapabilities, CatalogCapability, HandoffContinuity,
  HandoffConfirmation, HandoffContext, HandoffImport, HandoffImportPlan, HandoffPlan, HandoffSelection, Negotiated,
  PermissionRuleSummary, PrepareHandoffParams, PreparedHandoff, ReadSharedContextParams, SharedContextPage,
  ReadTaskNotebookParams, StartTurnParams, TaskNotebookItem, TaskNotebookPage, TurnHandoff, UpdateSharedContextParams, WorkflowSupplementParams,
} from "./types";


export function supportsShared(ack: Negotiated) {
  return supportsMethod(ack, "read_shared_context");
}

export function supportsContinuity(ack?: Negotiated) {
  return ack?.handoff_continuity === true && supportsMethod(ack, "handoff_capabilities");
}

const encoder = new TextEncoder();
const maxSeq = 9223372036854775807n;
const actions = ["open", "resume", "replace"];
const replacements = ["handoff_resume_unverified", "handoff_history_unverified", "resume_point_missing", "resume_unsupported", "resume_unavailable", "context_withdrawn"];
const drivers = ["native", "codex", "claude", "acp", "antigravity"];

function fields(value: object, required: string[], optional: string[] = []) {
  return !!value && typeof value === "object" && !Array.isArray(value)
    && required.every(k => Object.hasOwn(value, k))
    && Object.entries(value).every(([k, v]) => (required.includes(k) || optional.includes(k)) && v != null);
}

const continuityFields = ["resume", "progress_proof", "structured_history", "text_context", "context_recall", "delivery_receipt"] as const;

function allowed(c: CatalogCapability) {
  return fields(c, ["state", "reason"]) && c.state === "allowed" && c.reason === "supported";
}

function blocked(c: CatalogCapability, reason: string) {
  return fields(c, ["state", "reason"]) && c.state === "blocked" && c.reason === reason;
}

function conditional(c: CatalogCapability, reason: string) {
  return fields(c, ["state", "reason", "conditions"]) && c.state === "conditional" && c.reason === reason
    && Array.isArray(c.conditions) && c.conditions.length === 1 && c.conditions[0] === reason;
}

function validContinuity(v: HandoffContinuity, preview: boolean) {
  if (!fields(v, [...continuityFields])) return false;
  const { progress_proof: proof, context_recall: recall } = v;
  const acp = (c: CatalogCapability, reason: string) => allowed(c) || blocked(c, reason) || conditional(c, "acp_resume_required");
  return acp(v.resume, "resume_unavailable") && acp(v.text_context, "text_context_unsupported")
    && acp(v.delivery_receipt, "delivery_receipt_unsupported")
    && (allowed(v.structured_history) || blocked(v.structured_history, "structured_history_unsupported"))
    && (allowed(proof) || blocked(proof, "progress_proof_unsupported") || preview &&
      (conditional(proof, "progress_verification_required")
        || ["resume_point_missing", "handoff_history_unverified", "handoff_resume_unverified", "context_withdrawn"].some(reason => blocked(proof, reason))))
    && (blocked(recall, "context_recall_unsupported") || (preview
      ? allowed(recall) || blocked(recall, "recall_registration_required") : conditional(recall, "recall_registration_required")));
}

export function validCatalogContinuity(caps: CatalogCapabilities, ack: Negotiated) {
  if (!supportsContinuity(ack)) return !caps || !("continuity" in caps);
  const v = caps?.continuity;
  if (!v || !fields(v, [...continuityFields])) return false;
  const { root, resume, handoff } = caps;
  if (root?.state === "blocked") {
    return typeof root.reason === "string" && /^[a-z][a-z0-9_.-]*$/.test(root.reason) && root.reason !== "supported"
      && [root, resume, handoff, ...continuityFields.map(k => v[k])].every(c => blocked(c, root.reason));
  }
  if (!allowed(root) || !validContinuity(v, false)) return false;
  const same = (c: CatalogCapability, expected: CatalogCapability) => expected.state === "allowed" ? allowed(c)
    : expected.state === "blocked" ? blocked(c, expected.reason) : conditional(c, expected.reason);
  return same(resume, v.resume) && (v.text_context.state === "blocked" || v.delivery_receipt.state === "blocked"
    ? blocked(handoff, "handoff_unsupported")
    : same(handoff, v.text_context.state === "conditional" ? v.text_context : v.delivery_receipt));
}

function validPreviewContinuity({ continuity: v, plan }: PreparedHandoff, ack?: Negotiated) {
  if (!supportsContinuity(ack)) return v === undefined && plan?.reason !== "resume_unavailable";
  return !!v && validContinuity(v, true) && v.text_context.state !== "blocked" && v.delivery_receipt.state !== "blocked"
    && (plan?.action !== "resume" || v.resume.state !== "blocked" && v.progress_proof.state !== "blocked")
    && (plan?.reason !== "resume_unavailable" || v.resume.state === "blocked")
    && (plan?.reason !== "resume_unsupported" || v.resume.state !== "blocked" && v.progress_proof.state === "blocked");
}

function id(s: string) {
  return typeof s === "string" && /^[0-9a-f]{32}$/.test(s);
}

function hash(s: string) {
  return typeof s === "string" && /^[0-9a-f]{64}$/.test(s);
}

function text(s: string) {
  return typeof s === "string" && !/[\uD800-\uDFFF]/u.test(s) && /\P{White_Space}/u.test(s);
}

function seq(s: string) {
  return typeof s === "string" && /^[1-9]\d{0,18}$/.test(s) && BigInt(s) <= maxSeq;
}

export const notebookSections = ["overview", "requirements", "progress", "plan", "notes", "data"] as const;
const notebookFields = ["workspace", "tree_id", "head_seq", "section", "offset"];

export function validNotebookQuery(q: ReadTaskNotebookParams) {
  return fields(q, notebookFields) && text(q.workspace) && id(q.tree_id) && seq(q.head_seq)
    && notebookSections.includes(q.section) && Number.isSafeInteger(q.offset) && q.offset >= 0;
}

export function validSupplementInput(input: string) {
  return text(input) && !input.includes("\0") && encoder.encode(input).length <= 128 * 1024;
}

export function validWorkflowSupplement(p: WorkflowSupplementParams) {
  return fields(p, ["workspace", "tree_id", "expected_state_seq", "input"]) && text(p.workspace)
    && !p.workspace.includes("\0") && id(p.tree_id) && seq(p.expected_state_seq) && validSupplementInput(p.input);
}

function notebookSource({ kind, author }: TaskNotebookItem, section: TaskNotebookPage["section"], workflows: boolean) {
  if (!workflows && ["supplement", "node", "report", "acceptance", "followup", "decision_request"].includes(kind)) return false;
  switch (kind) {
    case "input": case "steer": case "supplement":
      return author === "user" && (section === "overview" || section === "requirements");
    case "decision":
      return author === "user" && ["overview", "progress", "requirements"].includes(section);
    case "run": case "tool": case "child": case "node": case "acceptance":
      return author === "core" && (section === "overview" || section === "progress");
    case "report": case "followup": case "decision_request":
      return author === "model" && (section === "overview" || section === "progress");
    case "notes": case "plan": case "data":
      return author === "model" && (section === "overview" || section === kind);
    default: return false;
  }
}

export function validNotebookPage(p: TaskNotebookPage, q: ReadTaskNotebookParams, ack: Negotiated) {
  if (!fields(p, [...notebookFields, "version", "items"], ["next_offset"]) || p.workspace !== q.workspace
    || p.tree_id !== q.tree_id || p.head_seq !== q.head_seq || p.section !== q.section || p.offset !== q.offset
    || !Array.isArray(p.items)) return false;
  const head = BigInt(q.head_seq);
  const writable = ["notes", "plan", "data"].includes(q.section);
  if (writable ? p.version !== "0" && (!seq(p.version) || BigInt(p.version) > head) : p.version !== q.head_seq) return false;
  if ("next_offset" in p && (!Number.isSafeInteger(p.next_offset) || !p.items.length || p.next_offset !== p.offset + p.items.length)) return false;
  let bytes = 0;
  for (const item of p.items) {
    if (!fields(item, ["seq", "kind", "author", "text", "version"]) || !seq(item.seq) || BigInt(item.seq) > head
      || !seq(item.version) || BigInt(item.version) > head || writable && item.version !== p.version
      || !notebookSource(item, q.section, ack.capabilities.includes("workflows"))
      || typeof item.text !== "string" || !item.text || /[\uD800-\uDFFF]/u.test(item.text)) return false;
    bytes += encoder.encode(item.text).length;
    if (bytes > 10_000) return false;
  }
  return true;
}

function ref(s: string, head: bigint) {
  if (typeof s !== "string") return false;
  const parts = s.split(":");
  return parts.length === 3 && parts.every(seq) && BigInt(parts[0]) <= BigInt(parts[1]) && BigInt(parts[1]) <= head;
}

function refs(a: string[], b: string[], head: bigint) {
  if (!Array.isArray(a) || !Array.isArray(b) || a.length + b.length > maxContextRefs) return false;
  const both = [...a, ...b];
  return new Set(both).size === both.length && both.every(s => ref(s, head));
}

function path(s: string) {
  return text(s) && encoder.encode(s).length <= 1024 && !/[\p{Cc}\\:]/u.test(s)
    && s.split("/").every(p => !!p && !/[. ]$/.test(p) && !/^(\.git|git~1)$/i.test(p));
}

function validModel(driver: string, model: string) {
  if (!drivers.includes(driver) || !text(model)) return false;
  const slash = model.indexOf("/");
  const key = model.slice(slash + 1);
  return slash > 0 && model.slice(0, slash).trim() === model.slice(0, slash) && !!key && key.trim() === key;
}

function target(driver: string, model: string, ack: Negotiated) {
  return validModel(driver, model) && (driver !== "antigravity" || (ack?.mode === "persistent"));
}

export function validRead(q: ReadSharedContextParams, ack: Negotiated) {
  return supportsShared(ack) && fields(q, ["workspace", "tree_id", "head_seq"], ["target", "run_id", "path", "keyword", "cursor", "prompt_language"])
    && validPromptLanguage(q)
    && text(q.workspace) && id(q.tree_id) && seq(q.head_seq)
    && (!("target" in q) || fields(q.target, ["driver", "model", "action", "mode"]) && actions.includes(q.target.action)
      && ["plan", "agent"].includes(q.target.mode) && target(q.target.driver, q.target.model, ack))
    && (!("run_id" in q) || id(q.run_id)) && (!("path" in q) || path(q.path))
    && (!("keyword" in q) || text(q.keyword)) && (!("cursor" in q) || text(q.cursor));
}

export function validUpdate(q: UpdateSharedContextParams) {
  return fields(q, ["workspace", "tree_id", "base_head_seq", "ref", "op"], ["text"]) && text(q.workspace)
    && id(q.tree_id) && seq(q.base_head_seq) && ref(q.ref, BigInt(q.base_head_seq))
    && (q.op === "correct" ? "text" in q && text(q.text) && encoder.encode(q.text).length <= 4096
      : !("text" in q) && ["pin", "unpin", "confirm", "withdraw", "exclude", "restore"].includes(q.op));
}

export function validPage(page: SharedContextPage, q: ReadSharedContextParams) {
  const seen = new Set<string>();
  return fields(page, ["head_seq", "items"], ["next_cursor"]) && page.head_seq === q.head_seq && seq(page.head_seq)
    && Array.isArray(page.items) && (!("next_cursor" in page) || page.items.length > 0 && text(page.next_cursor) && page.next_cursor !== q.cursor)
    && page.items.every(i => {
      if (!fields(i, ["ref", "run_id", "task_id", "admission_seq", "kind", "state", "pinned", "confirmed"], ["path", "excerpt"])
        || !ref(i.ref, BigInt(q.head_seq)) || seen.has(i.ref) || !id(i.run_id) || !id(i.task_id)
        || q.run_id && q.run_id !== i.run_id || (i.kind === "child") === (i.task_id === q.tree_id)
        || !seq(i.admission_seq) || BigInt(i.admission_seq) > BigInt(i.ref.split(":")[0])
        || !["input", "steer", "reply", "tool", "child"].includes(i.kind)
        || typeof i.pinned !== "boolean" || typeof i.confirmed !== "boolean") return false;
      seen.add(i.ref);
      if (i.state === "excluded") return !q.keyword && !q.path && !i.pinned && !i.confirmed && !("path" in i) && !("excerpt" in i);
      return (i.state === "eligible" || i.state === "known" && q.target?.action === "resume")
        && (!q.path || q.path === i.path) && (!("path" in i) || i.kind === "tool" && path(i.path))
        && (!("excerpt" in i) || typeof i.excerpt === "string" && i.excerpt.length > 0
          && !/[\uD800-\uDFFF]/u.test(i.excerpt) && encoder.encode(i.excerpt).length <= 4096);
    });
}

export async function questionDigest(input: string, limit = maxInputBytes) {
  const bytes = encoder.encode(input);
  if (!text(input) || bytes.length > limit) throw { code: "invalid_input" };
  const sha = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
  return { input_bytes: bytes.length, input_sha256: Array.from(sha, b => b.toString(16).padStart(2, "0")).join("") };
}

function validContext(c: HandoffContext, head = maxSeq) {
  return fields(c, ["input_bytes", "input_sha256"], ["include", "exclude", "fresh"])
    && Number.isInteger(c.input_bytes) && c.input_bytes >= 1 && c.input_bytes <= maxInputBytes && hash(c.input_sha256)
    && (!("fresh" in c) || typeof c.fresh === "boolean") && refs(c.include ?? [], c.exclude ?? [], head);
}

export function validPermissionTier(p: StartTurnParams | PrepareHandoffParams) {
  return !("permission_rules" in p) && (!("permission_tier" in p) || permissionTiers.includes(p.permission_tier)
    && (!("mode" in p) || p.mode === (p.permission_tier === "plan" ? "plan" : "agent")));
}

export function validPrepare(p: PrepareHandoffParams, ack: Negotiated) {
  return fields(p, ["workspace", "tree_id", "driver", "model"], ["provider", "mode", "permission_tier", "effort", "body", "context", "prompt_language"])
    && validPromptLanguage(p) && validPermissionTier(p)
    && ack.capabilities.includes("core")
    && text(p.workspace) && id(p.tree_id) && target(p.driver, p.model, ack)
    && (!("provider" in p) || p.provider === p.model.split("/", 1)[0]) && (!("mode" in p) || ["plan", "agent"].includes(p.mode))
    && (!("effort" in p) || (officialEffortDriver(p.driver) ? validThoughtLevel(p.effort) : text(p.effort)))
    && (!("body" in p) || text(p.body) && encoder.encode(p.body).length <= maxHandoffBytes)
    && (!("context" in p) || supportsShared(ack) && validContext(p.context));
}

const builtins = new Set(["read", "write", "edit", "glob", "grep", "shell", "mcp", "task", "list_models", "ask_user",
  "skills_list", "skill_view", "web_search", "web_extract", "generate_image", "recall_context", "task_notebook"]);

function validRules(r: PermissionRuleSummary) {
  return fields(r, ["sha256", "restricted"], ["denied_tools"]) && hash(r.sha256) && typeof r.restricted === "boolean"
    && (!("denied_tools" in r) || r.restricted && typeof r.denied_tools === "string"
      && r.denied_tools.split(",").every((tool, i, all) => builtins.has(tool) && (!i || all[i - 1] < tool)));
}

function sameRules(a: PermissionRuleSummary, b: PermissionRuleSummary) {
  return a.sha256 === b.sha256 && a.restricted === b.restricted && a.denied_tools === b.denied_tools;
}

export function sameSelection(a: HandoffSelection, b: HandoffSelection) {
  return a.driver === b.driver && a.provider === b.provider && a.model === b.model && a.role === b.role
    && a.requested_mode === b.requested_mode && a.effective_mode === b.effective_mode
    && a.permission_tier === b.permission_tier && sameRules(a.permission_rules, b.permission_rules)
    && a.effective_permission === b.effective_permission && a.backend_ref === b.backend_ref;
}

function selection(s: HandoffSelection) {
  return fields(s, ["driver", "provider", "model", "role", "requested_mode", "effective_mode", "effective_permission",
    "permission_tier", "permission_rules"], ["backend_ref"])
    && permissionTiers.includes(s.permission_tier) && s.effective_mode === (s.permission_tier === "plan" ? "plan" : "agent")
    && validRules(s.permission_rules)
    && validModel(s.driver, s.model) && s.provider === s.model.split("/", 1)[0] && validBusinessId(s.role) && s.role !== "web"
    && ["plan", "agent"].includes(s.requested_mode) && ["plan", "agent"].includes(s.effective_mode)
    && (s.requested_mode !== "plan" && s.role !== "explore" || s.effective_mode === "plan")
    && Number.isInteger(s.effective_permission) && s.effective_permission >= 0 && s.effective_permission <= 15
    && (s.effective_mode !== "plan" || !(s.effective_permission & 7))
    && (!("backend_ref" in s) || text(s.backend_ref));
}

const metadata = ["source", "target", "base_seq", "bytes", "sha256", "confirmation_sha256"];
function validMetadata(v: PreparedHandoff | TurnHandoff) {
  return fields(v.source, ["seq", "selection"]) && selection(v.source.selection) && !!v.source.selection.backend_ref
    && selection(v.target) && v.source.selection.role === v.target.role && sameRules(v.source.selection.permission_rules, v.target.permission_rules)
    && seq(v.base_seq) && seq(v.source.seq) && BigInt(v.source.seq) <= BigInt(v.base_seq)
    && Number.isInteger(v.bytes) && v.bytes > 0 && v.bytes <= maxHandoffBytes && hash(v.sha256) && hash(v.confirmation_sha256);
}

function importRoute(route: HandoffImport | HandoffImportPlan) {
  return route.mode === "model" ? !!route.model && validModel("native", route.model)
    : route.mode === "local" && !("model" in route);
}

function validImportPlan(plan: HandoffImportPlan) {
  return fields(plan, ["refs", "mode"], ["model", "reason"]) && importRoute(plan) && Array.isArray(plan.refs)
    && (plan.mode === "model" ? plan.refs.length > 0 && !("reason" in plan)
      : !("reason" in plan) || plan.reason === "unavailable" || plan.reason === "empty" && !plan.refs.length);
}

function validImport(route: HandoffImport, applied: boolean) {
  if (!fields(route, ["mode"], ["model", "result"]) || !importRoute(route)) return false;
  const r = route.result;
  if (!r) return !applied;
  if (!fields(r, ["mode", "attempted", "bytes", "sha256"], ["reason"])
    || !Number.isInteger(r.bytes) || r.bytes < 1 || r.bytes > maxHandoffBytes || !hash(r.sha256)
    || typeof r.attempted !== "boolean") return false;
  if (r.mode === "model") return route.mode === "model" && r.attempted && !("reason" in r);
  if (r.mode !== "local") return false;
  if (route.mode === "local") return !r.attempted && (!("reason" in r) || r.reason === "empty" || r.reason === "unavailable");
  return r.reason === "overflow" || (r.attempted ? r.reason === "failed" || r.reason === "invalid" : r.reason === "unavailable");
}

export function validPreview(v: PreparedHandoff, p: PrepareHandoffParams, ack?: Negotiated) {
  if (!fields(v, [...metadata, "body"], ["plan", "continuity"]) || !validPreviewContinuity(v, ack)
    || !validMetadata(v) || !text(v.body) || encoder.encode(v.body).length !== v.bytes
    || v.target.driver !== p.driver || v.target.model !== p.model || p.mode && v.target.requested_mode !== p.mode
    || permissionTiers.indexOf(v.target.permission_tier) > permissionTiers.indexOf(p.permission_tier ?? (p.mode === "plan" ? "plan" : "full"))
    || !!v.target.backend_ref !== (v.plan?.action === "resume")) return false;
  const c = p.context;
  const plan = v.plan;
  if (!("plan" in v)) return !c?.fresh && !c?.include?.length && !c?.exclude?.length;
  if (!c || !validContext(c, BigInt(v.base_seq)) || !plan
    || !fields(plan, ["action", "sent", "skipped", "omitted_count"], ["reason", "import"])
    || !actions.includes(plan.action) || !Number.isSafeInteger(plan.omitted_count) || plan.omitted_count < 0) return false;
  if (plan.action === "replace") {
    const source = v.source.selection;
    const unverified = plan.reason === "handoff_history_unverified";
    if (!plan.reason || !replacements.includes(plan.reason) || !plan.import || !validImportPlan(plan.import)
      || !Array.isArray(plan.sent) || plan.sent.length || !!c.fresh !== (plan.reason === "handoff_resume_unverified")
      || unverified && v.target.driver !== "codex"
      || source.driver === v.target.driver && source.model === v.target.model && plan.reason !== "context_withdrawn"
        && plan.reason !== "resume_unavailable" && !unverified
      || source.driver === "native" && v.target.driver === "native" && plan.reason === "resume_unsupported") return false;
  } else if ("reason" in plan || "import" in plan || c.fresh) return false;
  const selected = plan.import?.refs ?? plan.sent;
  return refs(selected, plan.skipped, BigInt(v.base_seq))
    && (c.exclude ?? []).every(r => plan.skipped.includes(r))
    && (c.include ?? []).every(r => selected.includes(r) || !!p.body && plan.skipped.includes(r));
}

export function validReceipt(v: TurnHandoff, ack: Negotiated) {
  return fields(v, [...metadata, "state", "effective_binding"], ["reason", "import"]) && validMetadata(v)
    && (!("import" in v) || supportsShared(ack) && v.reason !== "handoff_resume_unverified"
      && validImport(v.import, v.state === "applied"))
    && fields(v.effective_binding, ["seq", "selection"]) && seq(v.effective_binding.seq) && selection(v.effective_binding.selection)
    && (!("reason" in v) || supportsShared(ack) && (v.reason === "handoff_history_unverified"
      ? v.state === "applied" && v.target.driver === "codex" && !("import" in v)
        && (v.source.selection.driver !== v.target.driver || v.source.selection.model !== v.target.model)
      : v.reason === "handoff_not_sent" ? v.state === "unconfirmed" && !("import" in v) && !!v.target.backend_ref
        && (v.source.selection.driver !== v.target.driver || v.source.selection.model !== v.target.model)
      : v.state === "unconfirmed" && ["handoff_resume_unverified", "handoff_context_overflow", "handoff_delivery_unconfirmed"].includes(v.reason)))
    && (v.state === "applied" ? !!v.target.backend_ref && BigInt(v.effective_binding.seq) > BigInt(v.base_seq) + 1n
      && sameSelection(v.target, v.effective_binding.selection) : ["pending", "unconfirmed"].includes(v.state)
      && v.effective_binding.seq === v.source.seq && sameSelection(v.source.selection, v.effective_binding.selection));
}

export function validConfirmation(h: HandoffConfirmation, ack: Negotiated) {
  if (!fields(h, ["confirmed", "base_seq", "body", "confirmation_sha256"], ["context", "action", "confirm_new"])
    || h.confirmed !== true || !seq(h.base_seq) || !text(h.body) || encoder.encode(h.body).length > maxHandoffBytes || !hash(h.confirmation_sha256)) return false;
  if (!("context" in h)) return !("action" in h) && !("confirm_new" in h);
  return supportsShared(ack) && validContext(h.context, BigInt(h.base_seq)) && !!h.action && actions.includes(h.action)
    && (h.action === "replace" ? h.confirm_new === true : !("confirm_new" in h) && !h.context.fresh);
}

export function validHandoffStart(p: StartTurnParams, ack: Negotiated) {
  if (!fields(p, ["workspace", "session_id", "driver", "model", "input", "handoff"], ["provider", "mode", "permission_tier", "effort", "prompt_language"])
    || !p.handoff || !p.driver || !p.model || !p.session_id || !text(p.input) || encoder.encode(p.input).length > maxInputBytes
    || !validConfirmation(p.handoff, ack)) return false;
  const { session_id, input, handoff, ...binding } = p;
  return validPrepare({ ...binding, tree_id: session_id, driver: p.driver, model: p.model }, ack);
}

// A subsequent automatic draft must keep deletions made in the editor, even
// when an explicitly included block was deleted before the last preparation.
export function withSkips(context: HandoffContext, plan: HandoffPlan): HandoffContext {
  const exclude = new Set([...(context.exclude ?? []), ...plan.skipped]);
  const include = context.include?.filter(r => !exclude.has(r)) ?? [];
  return { input_bytes: context.input_bytes, input_sha256: context.input_sha256,
    ...(context.fresh && { fresh: true }), ...(include.length && { include }), ...(exclude.size && { exclude: [...exclude] }) };
}
