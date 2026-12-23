import { validBusinessId } from "./business-id";
import { validThoughtLevel } from "./effort";
import { validRuleCursor as decimal } from "./turn-rule-wire";
import { counts, purposes, tokens, type TurnUsageParams, type TurnUsagePage, type TurnUsageRow,
  type TurnUsageSelection, type TurnUsageSummary } from "./types";
import { costKeys, validCosts } from "./usage-wire";
import { validWorkflowModel } from "./workflow-types";

const id = (value: string) => typeof value === "string" && /^[0-9a-f]{32}$/.test(value);
const utf8 = new TextEncoder();
// Match the public candidate fields accepted by Core, including references with nested model keys.
const sensitive = /\b(?:authorization|cookie|api-?key|x-auth|(?:x|auth|access|private|api)-token)["']?[ \t]*:[ \t]*["']?[^\s"']|-----BEGIN (?:[a-z0-9-]+ )*PRIVATE KEY(?: BLOCK)?-----|data:(?:image|audio|video)\/[^,\s]+,/i;
const positive = (value: string) => decimal(value) && value !== "0";
const fields = (value: unknown, allowed: readonly string[]) => !!value && typeof value === "object" && !Array.isArray(value)
  && Object.keys(value).every(key => allowed.includes(key));
const selectionKeys = ["driver", "provider_id", "model_ref", "role", "effort"] as const;
const summaryKeys = [...counts, ...costKeys, "unsplit_prompt_calls", ...tokens, ...tokens.map(k => `${k}_calls` as const)] as const;

export function validTurnUsageParams(p: TurnUsageParams) {
  return fields(p, ["workspace", "tree_id", "run_id", "head_seq", "offset"])
    && typeof p.workspace === "string" && !!p.workspace && !/[\0\p{Cs}]/u.test(p.workspace)
    && id(p.tree_id) && id(p.run_id) && positive(p.head_seq) && (!("offset" in p) || decimal(p.offset));
}

export function sessionModel(value: unknown): value is string {
  return validWorkflowModel(value) && !sensitive.test(value);
}

function identity({ provider_id, model_ref }: { provider_id: string; model_ref: string }) {
  return sessionModel(model_ref) && provider_id === model_ref.slice(0, model_ref.indexOf("/"));
}

function selection(s: TurnUsageSelection) {
  return fields(s, selectionKeys) && identity(s) && validBusinessId(s.role) && !sensitive.test(s.role)
    && ["native", "codex", "claude", "acp", "antigravity"].includes(s.driver)
    && (!("effort" in s) || (s.driver === "native" ? typeof s.effort === "string" && !!s.effort && s.effort.trim() === s.effort
      && !/[\p{Cc}\p{Cs}\\{}]|:\//u.test(s.effort) && !sensitive.test(s.effort)
      : s.driver !== "antigravity" && validThoughtLevel(s.effort)));
}

function summary(s: TurnUsageSummary) {
  if (!fields(s, summaryKeys) || !counts.every(key => decimal(s[key])) || !decimal(s.unsplit_prompt_calls)) return false;
  const reported = BigInt(s.usage_reported_calls);
  const samples = BigInt(s.cache_sample_calls);
  const read = BigInt(s.cache_sample_read_tokens);
  const denominator = BigInt(s.cache_sample_denominator_tokens);
  if (!validCosts(s, false)) return false;
  const estimated = BigInt(s.estimated_cost_calls ?? "0");
  return reported <= BigInt(s.calls) && tokens.every(key => {
    const count = s[`${key}_calls`];
    return decimal(count) && BigInt(count) <= reported && (count === "0" ? s[key] === null : decimal(s[key]!));
  }) && estimated <= BigInt(s.output_tokens_calls)
    && estimated <= BigInt(s.uncached_input_tokens_calls) + BigInt(s.unsplit_prompt_calls)
    && [s.uncached_input_tokens_calls, s.cache_read_tokens_calls].every(count =>
      samples <= BigInt(count) && BigInt(count) + BigInt(s.unsplit_prompt_calls) <= reported)
    && (samples === 0n) === (denominator === 0n) && samples <= denominator
    && read <= denominator && read <= BigInt(s.cache_read_tokens ?? "0");
}

function rowValid(r: TurnUsageRow, p: TurnUsagePage) {
  if (!fields(r, ["task_id", "parent_task_id", "parent_admission_seq", "admission_seq", "start_seq",
    "scope", "selection", "call", "first_call_seq", "summary"])
    || !id(r.task_id) || !positive(r.admission_seq) || !summary(r.summary)
    || BigInt(r.summary.calls) > BigInt(p.summary.calls)) return false;
  const root = r.task_id === p.tree_id;
  const admitted = BigInt(r.admission_seq);
  const head = BigInt(p.head_seq);
  if (root) {
    if (r.admission_seq !== p.start_seq || "parent_task_id" in r || "parent_admission_seq" in r || !r.start_seq) return false;
  } else if (!id(r.parent_task_id!) || r.parent_task_id === r.task_id || !positive(r.parent_admission_seq!)
    || (r.parent_task_id === p.tree_id) !== (r.parent_admission_seq === p.start_seq)
    || BigInt(r.parent_admission_seq!) < BigInt(p.start_seq) || BigInt(r.parent_admission_seq!) >= admitted) return false;
  if (admitted > head || "start_seq" in r && (!positive(r.start_seq) || BigInt(r.start_seq) > head
    || BigInt(r.start_seq) < admitted || !root && r.start_seq === r.admission_seq)) return false;
  const aux = r.scope === "auxiliary";
  if (aux ? "selection" in r || !r.call
    : !["primary", "official"].includes(r.scope) || !r.selection || !selection(r.selection)
      || (r.scope === "primary") !== (r.selection.driver === "native")) return false;
  if (!("call" in r)) return !("first_call_seq" in r) && r.summary.calls === "0";
  const c = r.call;
  if (!r.start_seq || !positive(r.first_call_seq!) || BigInt(r.first_call_seq!) > head || r.summary.calls === "0"
    || !fields(c, ["provider_id", "model_ref", "model_id", "purpose"]) || !identity(c)
    || r.summary.estimated_cost_calls && (r.scope === "official" || c.purpose === "drawing")
    || typeof c.model_id !== "string" || !sessionModel(c.provider_id + "/" + c.model_id) || !purposes.includes(c.purpose)
    || utf8.encode(c.model_ref).length > 4096 || utf8.encode(c.model_id).length > 4096) return false;
  if (c.purpose === "routing") return root && aux && r.start_seq === p.start_seq && r.first_call_seq === p.start_seq && r.summary.calls === "1";
  if (BigInt(r.first_call_seq!) <= BigInt(r.start_seq)) return false;
  return aux ? c.purpose === "compact" || root && (c.purpose === "drawing" || c.purpose === "handoff" || c.purpose === "workflow")
    : c.model_ref === r.selection!.model_ref && c.purpose !== "handoff" && c.purpose !== "compact";
}

function advances(a: TurnUsageRow, b: TurnUsageRow) {
  if (a.admission_seq !== b.admission_seq) return BigInt(a.admission_seq) < BigInt(b.admission_seq);
  return a.task_id === b.task_id && (a.start_seq !== b.start_seq
    ? BigInt(a.start_seq ?? "0") < BigInt(b.start_seq ?? "0")
    : BigInt(a.first_call_seq ?? "0") < BigInt(b.first_call_seq ?? "0"));
}

export function validTurnUsage(page: TurnUsagePage, p: TurnUsageParams) {
  if (!fields(page, ["tree_id", "run_id", "head_seq", "start_seq", "state", "selection", "handoff_state",
    "summary", "rows", "offset", "next_offset"]) || page.tree_id !== p.tree_id || page.run_id !== p.run_id
    || page.head_seq !== p.head_seq || page.offset !== (p.offset ?? "0")
    || !positive(page.start_seq) || BigInt(page.start_seq) > BigInt(page.head_seq)
    || !["running", "completed", "failed", "cancelled"].includes(page.state)
    || "handoff_state" in page && !(page.handoff_state === "applied"
      || page.handoff_state === "pending" && page.state === "running"
      || page.handoff_state === "unconfirmed" && ["failed", "cancelled"].includes(page.state))
    || !selection(page.selection) || !summary(page.summary)
    || !Array.isArray(page.rows) || !page.rows.length || page.rows.length > 64) return false;
  const after = String(BigInt(page.offset) + BigInt(page.rows.length));
  return decimal(after) && (!("next_offset" in page) || page.next_offset === after)
    && page.rows.every((row, index) => rowValid(row, page) && (!index || advances(page.rows[index - 1], row)))
    && (page.offset !== "0" || page.rows[0].task_id === page.tree_id && page.rows[0].start_seq === page.start_seq);
}

// The cursor, totals and effective binding belong to the same immutable head.
export function continuesUsage(previous: TurnUsagePage, page: TurnUsagePage) {
  const before = previous.summary.costs_micros ?? {};
  const after: Record<string, string> = page.summary.costs_micros ?? {};
  return previous.next_offset === page.offset && previous.head_seq === page.head_seq
    && previous.start_seq === page.start_seq && previous.state === page.state && previous.handoff_state === page.handoff_state
    && selectionKeys.every(key => previous.selection[key] === page.selection[key])
    && summaryKeys.every(key => key === "costs_micros" || previous.summary[key] === page.summary[key])
    && Object.keys(before).length === Object.keys(after).length
    && Object.entries(before).every(([unit, amount]) => after[unit] === amount)
    && advances(previous.rows.at(-1)!, page.rows[0]);
}
