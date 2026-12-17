import type { Failure, Sequence } from "./types";

export interface OfficialQuotaParams {
  provider_id: string;
  expected_revision: string;
  refresh: boolean;
  timeout_ms?: number;
}

export interface QuotaBucket {
  bucket_id: string;
  label: string;
  window: string;
  remaining_percent: number | null;
  window_duration_mins?: number;
  resets_at?: string;
  reset_time?: string;
}

export interface QuotaReport {
  provider_id: string;
  saved_revision: string;
  checked_at: string;
  product: string;
  state: "ok" | "unsupported";
  groups: { group_name: string; buckets: QuotaBucket[] }[];
  failure?: Failure;
}

const timestamp = (s: string) => typeof s === "string" && Number.isFinite(Date.parse(s));
const label = (s: string) => typeof s === "string" && /^[\p{L}\p{N}][\p{L}\p{N} ._()&+/-]{0,127}$/u.test(s);
const key = (s: string) => typeof s === "string" && /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/.test(s);

export function validQuota(report: QuotaReport, params: OfficialQuotaParams) {
  const { product, state, groups } = report;
  if (report.provider_id !== params.provider_id || report.saved_revision !== params.expected_revision ||
      !timestamp(report.checked_at) || !Array.isArray(groups) || groups.length > 256) return false;
  const codex = product === "codex";
  if (!codex && product !== "antigravity") {
    return ["claude", "acp", "kimi-code", "http"].includes(product) && state === "unsupported" && !groups.length;
  }
  const seen = new Set<string>();
  return state === "ok" && groups.every(g => label(g.group_name) && Array.isArray(g.buckets) && g.buckets.length <= 256 &&
    g.buckets.every(b => {
      const { remaining_percent: value, window_duration_mins: mins } = b;
      const reset = codex ? b.resets_at : b.reset_time;
      if (codex) {
        const id = b.bucket_id + "/" + b.window;
        if (seen.has(id) || !["primary", "secondary"].includes(b.window)) return false;
        seen.add(id);
      }
      return label(b.label) && key(b.bucket_id) && key(b.window)
        && (value === null || typeof value === "number" && value >= 0 && value <= 100)
        && (mins === undefined || Number.isInteger(mins) && mins > 0 && mins <= 2147483647)
        && (codex ? b.reset_time : b.resets_at) === undefined
        && (reset === undefined || timestamp(reset) && Date.parse(reset) > 0);
    }));
}

export const purposes = ["chat", "role", "subtask", "workflow", "compact", "handoff", "drawing", "routing"] as const;
export type UsagePurpose = typeof purposes[number];
export interface ModelUsageParams {
  date_from?: string;
  date_to?: string;
  workspace_id?: string;
  provider_id?: string;
  model_id?: string;
  purpose?: UsagePurpose;
  after_id?: string;
  limit?: number;
}

export const counts = ["calls", "usage_reported_calls", "cache_sample_calls", "cache_sample_read_tokens",
  "cache_sample_denominator_tokens"] as const;
export const tokens = ["uncached_input_tokens", "cache_read_tokens", "cache_write_tokens", "output_tokens",
  "reasoning_tokens", "total_tokens"] as const;
export interface UsageIdentity {
  provider_id: string;
  model_ref: string;
  model_id: string;
  purpose: UsagePurpose;
}

export type ModelUsage = UsageIdentity & Record<typeof counts[number], Sequence>
  & Record<typeof tokens[number], Sequence | null> & { costs_micros: Record<string, Sequence> };
export interface ModelUsagePage {
  model_usage: ModelUsage[];
  workspace_keys?: string[];
  partial: boolean;
  next_after_id?: string;
}

export function usageKey(r: UsageIdentity) {
  return JSON.stringify([r.provider_id, r.model_ref, r.model_id, r.purpose]);
}

const field = (s: string) => typeof s === "string" && !!s && s.length <= 4096 && s.trim() === s && !/\p{Cc}/u.test(s);
const cursor = (s: string) => typeof s === "string" && /^[rt][0-9a-f]{32}$/.test(s);
const decimal = (s: string) => typeof s === "string" && /^(0|[1-9]\d{0,18})$/.test(s)
  && (s.length < 19 || s <= "9223372036854775807");
const day = (s: string) => typeof s === "string" && /^\d{4}-\d{2}-\d{2}$/.test(s)
  && timestamp(s) && new Date(s).toISOString().slice(0, 10) === s;

export function validFilters(p: ModelUsageParams) {
  return Object.keys(p).every(k => ["provider_id", "model_id", "workspace_id", "purpose", "date_from", "date_to", "after_id", "limit"].includes(k))
    && (p.provider_id === undefined || field(p.provider_id) && !p.provider_id.includes("/"))
    && (p.model_id === undefined || field(p.model_id))
    && (p.workspace_id === undefined || typeof p.workspace_id === "string" && /^[a-f0-9]{64}$/.test(p.workspace_id))
    && (p.purpose === undefined || purposes.includes(p.purpose))
    && (p.date_from === undefined || day(p.date_from)) && (p.date_to === undefined || day(p.date_to))
    && (!p.date_from || !p.date_to || p.date_from <= p.date_to)
    && (p.after_id === undefined || cursor(p.after_id))
    && (p.limit === undefined || Number.isInteger(p.limit) && p.limit >= 1 && p.limit <= 50);
}

export function validUsage(page: ModelUsagePage, p: ModelUsageParams) {
  const seen = new Set<string>();
  const next = page.next_after_id;
  const keys = page.workspace_keys;
  if (keys !== undefined && (!Array.isArray(keys) || !keys.length
      || !keys.every((k, i) => typeof k === "string" && /^[a-f0-9]{64}$/.test(k)
        && (!i || k > keys[i - 1]) && (!p.workspace_id || k === p.workspace_id)))) return false;
  return typeof page.partial === "boolean" && (next === undefined || cursor(next) && next > (p.after_id ?? ""))
    && Array.isArray(page.model_usage) && page.model_usage.every(r => {
      const id = usageKey(r);
      if (seen.has(id) || !field(r.provider_id) || r.provider_id.includes("/") || !field(r.model_id)
        || !field(r.model_ref) || !r.model_ref.startsWith(r.provider_id + "/") || !field(r.model_ref.slice(r.provider_id.length + 1))
        || !purposes.includes(r.purpose) || p.provider_id && p.provider_id !== r.provider_id
        || p.model_id && p.model_id !== r.model_id || p.purpose && p.purpose !== r.purpose
        || !counts.every(k => decimal(r[k]))
        || !tokens.every(k => Object.prototype.hasOwnProperty.call(r, k) && (r[k] === null || decimal(r[k])))
        || !r.costs_micros || typeof r.costs_micros !== "object" || Array.isArray(r.costs_micros)
        || !Object.entries(r.costs_micros).every(([unit, amount]) => /^[A-Z]{3}$/.test(unit) && decimal(amount))) return false;
      seen.add(id);
      const reported = BigInt(r.usage_reported_calls);
      const samples = BigInt(r.cache_sample_calls);
      const denominator = BigInt(r.cache_sample_denominator_tokens);
      const read = BigInt(r.cache_sample_read_tokens);
      return r.calls !== "0" && reported <= BigInt(r.calls) && samples <= reported && read <= denominator
        && (reported > 0n || !Object.keys(r.costs_micros).length && tokens.every(k => r[k] === null))
        && (samples === 0n ? denominator === 0n : samples <= denominator && r.uncached_input_tokens !== null
          && r.cache_read_tokens !== null && read <= BigInt(r.cache_read_tokens));
    });
}

const reasons = ["conflicts", "binary", "truncated", "unreadable", "subrepo_limit"] as const;
export interface GitStats {
  head_state: "branch" | "detached" | "unborn";
  branch?: string;
  short_sha?: string;
  additions: number;
  deletions: number;
  untracked_count: number;
  incomplete: boolean;
  incomplete_reasons: (typeof reasons[number])[];
}
export interface GitSummary extends GitStats {
  subrepos: (GitStats & { path: string })[];
}

function validStats(s: GitStats) {
  const hasSha = typeof s.short_sha === "string" && /^[0-9a-f]{7,12}$/.test(s.short_sha);
  return (s.head_state === "branch" ? hasSha && !!s.branch && field(s.branch)
    : s.branch === undefined && (s.head_state === "unborn" ? s.short_sha === undefined : s.head_state === "detached" && hasSha))
    && [s.additions, s.deletions, s.untracked_count].every(n => Number.isSafeInteger(n) && n >= 0) && s.untracked_count <= 10000
    && Array.isArray(s.incomplete_reasons) && s.incomplete === !!s.incomplete_reasons.length
    && s.incomplete_reasons.every(r => reasons.includes(r));
}

export function validSummary(s: GitSummary) {
  return validStats(s) && Array.isArray(s.subrepos) && s.subrepos.length <= 32
    && s.subrepos.every(sub => validStats(sub) && typeof sub.path === "string" && !!sub.path && !/[\\/\p{Cc}]/u.test(sub.path)
      && sub.path !== "." && sub.path !== ".." && !sub.incomplete_reasons.includes("subrepo_limit"));
}

export interface ExternalEditor { id: string; label: string }
export const editorIds = ["vscode", "vscode_insiders", "cursor", "windsurf", "zed"];
