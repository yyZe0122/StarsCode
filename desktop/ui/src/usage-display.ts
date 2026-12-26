import { locale, t } from "./i18n";
import { starIcon } from "./star-icons";
import { element } from "./turn";
import type { counts, TurnUsageSummary } from "./types";

export const purposeLabels = {
  chat: t("对话", "Chat"), role: t("角色", "Role"), subtask: t("子任务", "Subtask"), workflow: t("工作流", "Workflow"),
  compact: t("压缩", "Compaction"), handoff: t("交接", "Handoff"), drawing: t("绘图", "Drawing"), routing: t("自动选模", "Routing"),
};
export const tokenLabels = {
  uncached_input_tokens: t("非缓存输入", "Uncached input"), cache_read_tokens: t("缓存读", "Cache read"),
  cache_write_tokens: t("缓存写", "Cache write"), output_tokens: t("输出", "Output"),
  reasoning_tokens: t("推理", "Reasoning"), total_tokens: t("总 Token", "Total tokens"),
};

export type CostTotals = {
  calls: bigint;
  costs_micros: Record<string, bigint>;
  reported_cost_calls: bigint;
  estimated_cost_calls: bigint;
  estimated_usd_micros?: bigint;
};

function money(unit: string, micros: bigint) {
  const fraction = (micros % 1000000n).toString().padStart(6, "0").replace(/0+$/, "");
  return (unit === "USD" ? "$" : unit + " ") + (micros / 1000000n).toLocaleString(locale) + (fraction ? "." + fraction : "");
}

export function costLines(s: CostTotals | TurnUsageSummary) {
  const amounts = Object.entries<string | bigint>(s.costs_micros ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const reported = amounts.map(([unit, amount]) => money(unit, BigInt(amount)));
  const unknown = t("未知", "Unknown");
  const calls = BigInt(s.calls);
  const coverage = (n: bigint) => calls
    ? n.toLocaleString(locale) + " / " + calls.toLocaleString(locale) + t(" 次调用", " calls") : "";
  return [
    [t("服务商上报费用", "Provider-reported cost"), reported.join(" · ") || unknown,
      coverage(BigInt(s.reported_cost_calls ?? amounts.length))],
    [t("估算费用（USD）", "Estimated cost (USD)"),
      s.estimated_usd_micros === undefined ? unknown : money("USD", BigInt(s.estimated_usd_micros)),
      coverage(BigInt(s.estimated_cost_calls ?? "0"))],
  ] as const;
}

export function percent(n: bigint, d: bigint) {
  if (!d) return "—";
  const hundredths = (10000n * n + d / 2n) / d;
  if (n && !hundredths) return "<0.01%";
  if (n < d && hundredths === 10000n) return ">99.99%";
  return (Number(hundredths) / 100).toLocaleString(locale) + "%";
}

export function visualHint(target: HTMLElement, text: string) {
  target.dataset.visualHint = "";
  target.title = text;
  target.setAttribute("aria-description", text);
}

// One keyboard stop per group. The same control opens the exact values on touch.
export function usageToggle(detail: HTMLElement) {
  const toggle = element("button", "", "quiet usage-toggle");
  toggle.type = "button";
  toggle.dataset.readingToggle = "";
  detail.hidden = true;
  toggle.setAttribute("aria-expanded", "false");
  toggle.onclick = () => {
    detail.hidden = !detail.hidden;
    toggle.setAttribute("aria-expanded", String(!detail.hidden));
  };
  toggle.append(starIcon("chevron"));
  return toggle;
}

export function meter(name: string, value: number, exact: string) {
  const track = element("span", "", "usage-meter");
  track.setAttribute("role", "progressbar");
  track.setAttribute("aria-label", name);
  track.append(element("span"));
  updateMeter(track, value, exact);
  return track;
}

export function updateMeter(track: HTMLElement, value: number, exact: string) {
  track.setAttribute("aria-valuenow", String(value));
  track.setAttribute("aria-valuetext", exact);
  (track.firstElementChild as HTMLElement).style.width = value + "%";
}

export function usageRates(s: Record<typeof counts[number], bigint | string>, showFractions = false) {
  const calls = BigInt(s.calls);
  const bars = element("span", "", "usage-rates");
  const hint = [];
  for (const [name, n, d, unit] of [
    [t("用量上报覆盖率", "Usage coverage"), BigInt(s.usage_reported_calls), calls, t("次", "calls")],
    [t("缓存样本覆盖率", "Cache coverage"), BigInt(s.cache_sample_calls), calls, t("次", "calls")],
    [t("加权缓存命中率", "Weighted cache hit rate"), BigInt(s.cache_sample_read_tokens), BigInt(s.cache_sample_denominator_tokens), t("Token", "tokens")],
  ] as const) {
    const rate = d ? percent(n, d) : t("未知", "Unknown");
    const fraction = n.toLocaleString(locale) + " / " + d.toLocaleString(locale) + " " + unit;
    const text = d ? rate + " · " + fraction : rate;
    const row = element("span", "", "usage-rate");
    row.append(element("span", name), element("strong", rate));
    if (d) {
      row.append(meter(name, Number(n) / Number(d) * 100, text));
      if (showFractions) row.append(element("span", fraction, "usage-fraction"));
    }
    bars.append(row);
    hint.push(name + " " + text);
  }
  return { bars, text: hint.join("\n") };
}

export function usageChart(rates: ReturnType<typeof usageRates>, detail: HTMLElement) {
  const toggle = usageToggle(detail);
  toggle.classList.add("usage-chart");
  // WebView2 otherwise includes both the visible rate and the meter value in the button name.
  toggle.setAttribute("aria-label", t("用量与缓存明细", "Usage and cache details"));
  toggle.append(rates.bars, element("span", t("明细", "Details"), "usage-detail-label"));
  visualHint(toggle, rates.text);
  return toggle;
}
