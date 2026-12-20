import type { ProfileRef, RuleLevel, TurnRuleRecord, TurnRulesParams, TurnRulesResult } from "./types";

type Level = RuleLevel | "turn";
interface Summary {
  sources: { level: Level; file: string; merged_runes: number; kept_runes: number; profile_ref?: ProfileRef }[];
  overrides: { name: string; from: Level; to: Level; cleared: boolean }[];
  truncated: boolean;
  bytes: number;
  sha256: string;
  delivery: { method: "driver_input" | "native_system_prompt"; state: "prepared" | "empty" };
}
export type RuleRecord = Pick<TurnRuleRecord, "start_seq" | "task_id"> & (
  | { state: "unrecorded"; rules?: never }
  | { state: "empty" | "prepared" | "applied"; rules: Summary }
);

export function validRuleCursor(seq: string) {
  return typeof seq === "string" && /^(0|[1-9]\d{0,18})$/.test(seq) && BigInt(seq) <= 9223372036854775807n;
}

function fields(value: unknown, keys: string[]) {
  return !!value && typeof value === "object" && !Array.isArray(value)
    && Object.keys(value).every(key => keys.includes(key));
}

// Rust checks source paths, profile identities, precedence and budgets. Keep
// the generated opaque summary out of the renderer until its shape is known.
function recorded(record: TurnRuleRecord): record is RuleRecord {
  if (record.state === "unrecorded") return !("rules" in record);
  const r = record.rules as Summary;
  const level = (value: Level) => typeof value === "string" && /^(global|project)(\/(model|provider|role))?$|^(turn|profile)$/.test(value);
  const revision = (value: string) => typeof value === "string" && /^[a-f0-9]{64}$/.test(value);
  return ["empty", "prepared", "applied"].includes(record.state)
    && fields(r, ["sources", "overrides", "truncated", "bytes", "sha256", "delivery"])
    && fields(r.delivery, ["state", "method"]) && ["driver_input", "native_system_prompt"].includes(r.delivery.method)
    && r.delivery.state === (record.state === "empty" ? "empty" : "prepared")
    && typeof r.truncated === "boolean" && Number.isSafeInteger(r.bytes) && r.bytes >= 0
    && (record.state === "empty") === (r.bytes === 0) && revision(r.sha256)
    && Array.isArray(r.sources) && r.sources.every(s =>
      fields(s, ["level", "file", "merged_runes", "kept_runes", "profile_ref"]) && level(s.level)
      && typeof s.file === "string" && (s.level !== "turn" || s.file === "system_prompt")
      && Number.isSafeInteger(s.merged_runes) && Number.isSafeInteger(s.kept_runes)
      && s.kept_runes >= 0 && s.merged_runes >= s.kept_runes
      && (s.level === "profile" ? fields(s.profile_ref, ["scope", "profile_id", "revision"])
        && typeof s.profile_ref?.profile_id === "string" && ["global", "workspace", "project"].includes(s.profile_ref.scope)
        && revision(s.profile_ref.revision) : !("profile_ref" in s)))
    && Array.isArray(r.overrides) && r.overrides.every(o => fields(o, ["name", "from", "to", "cleared"])
      && typeof o.name === "string" && /^[a-z][a-z0-9_-]{0,63}$/.test(o.name)
      && level(o.from) && level(o.to) && typeof o.cleared === "boolean");
}

export function rulePage(page: TurnRulesResult, params: TurnRulesParams): RuleRecord | undefined {
  if (Array.isArray(page) && page.length === 0) return;
  if (Array.isArray(page) && page.length === 1) {
    const row = page[0];
    if (fields(row, ["task_id", "start_seq", "state", "rules"]) && typeof row.task_id === "string" && /^[0-9a-f]{32}$/.test(row.task_id)
      && (params.after_seq !== "0" || row.task_id === params.tree_id)
      && validRuleCursor(row.start_seq) && BigInt(row.start_seq) > BigInt(params.after_seq)
      && recorded(row)) return row;
  }
  throw { code: "invalid_result" };
}
