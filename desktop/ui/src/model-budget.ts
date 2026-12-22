import { locale, t } from "./i18n";
import { validRuleCursor as decimal } from "./turn-rule-wire";
import type { BudgetSource, ConfigView, ModelBudget, ModelLimitCandidate, WorkflowPreflightResult } from "./types";

export function validModelBudget(b: ModelBudget) {
  if (!b || typeof b !== "object" || Array.isArray(b)
      || Object.keys(b).some(k => !["context_window", "max_tokens", "context_source", "output_source", "catalog_matched", "clipped_by"].includes(k))
      || typeof b.catalog_matched !== "boolean" || !decimal(b.context_window) || !decimal(b.max_tokens)
      || b.max_tokens === "0" || BigInt(b.max_tokens) >= BigInt(b.context_window)) return false;
  if (b.context_source !== "explicit" && b.context_source !== "limit"
      && b.context_source !== (b.catalog_matched ? "catalog" : "fallback")) return false;
  if (b.output_source === "explicit" || b.output_source === "limit") return !("clipped_by" in b);
  return (b.output_source === "fallback" || b.output_source === "catalog" && b.catalog_matched)
    && (!("clipped_by" in b) || b.clipped_by === "window");
}

const privateID = /\b(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-|[sr]k_live_|authorization:|cookie:|api[-_]?key:|access[-_]?token:|bearer:)/i;

function publicID(id: string, provider = false) {
  return typeof id === "string" && !privateID.test(id) && !id.includes("//")
    && (provider ? /^[a-z0-9][a-z0-9._-]{0,63}$/.test(id) : id.length <= 128 && /^[@~]?[A-Za-z0-9][A-Za-z0-9._~:@/-]*$/.test(id));
}

export function validLimitCandidates(view: ConfigView, key: string) {
  const { model, budget: b, candidates } = view;
  if (!model || typeof model !== "object" || Array.isArray(model) || "id" in model && typeof model.id !== "string"
      || !b || !Array.isArray(candidates) || !candidates.length || candidates.length > 8 || b.catalog_matched && candidates.length !== 1) return false;
  const seen = new Set<string>();
  for (const c of candidates) {
    if (!c || typeof c !== "object" || Array.isArray(c)
        || Object.keys(c).some(k => !["basis", "provider_id", "model_id", "canonical_id", "context_window", "max_tokens"].includes(k))
        || !publicID(c.model_id) || !decimal(c.context_window) || !decimal(c.max_tokens)
        || c.max_tokens === "0" || BigInt(c.max_tokens) >= BigInt(c.context_window)
        || (b.catalog_matched || b.context_source !== "fallback") && c.context_window !== b.context_window
        || (b.catalog_matched || b.output_source !== "fallback") && c.max_tokens !== b.max_tokens
        || (b.output_source === "fallback" || b.output_source === "catalog") && BigInt(c.max_tokens) > 1n
          && BigInt(c.max_tokens) > BigInt(c.context_window) / 4n) return false;
    if (c.basis === "endpoint" || c.basis === "alias") {
      if (!c.provider_id || !publicID(c.provider_id, true) || c.model_id !== (model.id?.trim() || key)
          || (c.basis === "alias" || "canonical_id" in c) && (!c.canonical_id || !publicID(c.canonical_id))) return false;
    } else if ("provider_id" in c || "canonical_id" in c || !["exact", "segment", "date", "folded", "substring", "keyword"].includes(c.basis)
        || c.basis === "keyword" && b.catalog_matched) return false;
    const id = (c.provider_id ?? "") + "\0" + c.model_id;
    if (seen.has(id)) return false;
    seen.add(id);
  }
  return true;
}

const basis: Record<ModelLimitCandidate["basis"], string> = {
  endpoint: t("服务端点和完整 ID", "Endpoint and full ID"), exact: t("完整 ID", "Full ID"),
  segment: t("模型 ID 段", "Model ID segment"), alias: t("服务别名", "Service alias"),
  date: t("日期版本", "Dated version"), folded: t("忽略分隔符", "Normalized ID"),
  substring: t("部分 ID", "Partial ID"), keyword: t("关键词", "Keyword"),
};

export function candidateText(c: ModelLimitCandidate) {
  const id = [c.provider_id, c.model_id].filter(Boolean).join(" / ");
  return [basis[c.basis], c.canonical_id ? id + " → " + c.canonical_id : id,
    t("窗口 ", "Window ") + count(c.context_window), t("单次输出 ", "Output ") + count(c.max_tokens)].join(" · ");
}

const source: Record<BudgetSource, string> = {
  explicit: t("手动设置", "Explicit"), limit: t("限额别名", "Limit alias"),
  catalog: t("模型目录", "Catalog"), fallback: t("回退", "Fallback"),
};

function count(value: string) {
  return BigInt(value).toLocaleString(locale);
}

export function budgetText(b: ModelBudget) {
  const clip = b.clipped_by === "window" ? t("按窗口裁剪", "Window cap") : "";
  const fallback = b.context_source === "fallback" || b.output_source === "fallback";
  const lookup = !fallback ? "" : b.catalog_matched ? t("目录缺少输出限额", "No catalog output limit")
    : t("未匹配模型目录", "No catalog match");
  return [
    t("窗口 ", "Window ") + count(b.context_window) + " (" + source[b.context_source] + ")",
    t("单次输出 ", "Output per request ") + count(b.max_tokens) + " (" + source[b.output_source] + ")",
    clip, lookup,
  ].filter(Boolean).join(" · ");
}

export function fallbackSummary(report: WorkflowPreflightResult) {
  const limits = new Set<string>();
  for (const { budget } of report.nodes) {
    if (budget?.context_source === "fallback") limits.add(t("窗口 ", "window ") + count(budget.context_window));
    if (budget?.output_source === "fallback") limits.add(t("单次输出 ", "output per request ") + count(budget.max_tokens));
  }
  if (!limits.size) return "";
  const heading = report.permission_plan ? t("方案中的模型使用回退限额", "Selected models use fallback limits")
    : t("预选模型使用回退限额", "Preselected models use fallback limits");
  return heading + " · " + [...limits].slice(0, 3).join(t("、", ", ")) + (limits.size > 3 ? "…" : "");
}
