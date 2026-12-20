import { list_workspaces, model_usage } from "./bridge";
import { iconButton } from "./star-icons";
import { locale, t } from "./i18n";
import { available, metric } from "./panel-home";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { BridgeError, ModelUsage, ModelUsageParams, UsageIdentity, UsagePurpose } from "./types";
import { counts, purposes, tokens, usageKey } from "./usage-wire";

const purposeLabels = {
  chat: t("对话", "Chat"), role: t("角色", "Role"), subtask: t("子任务", "Subtask"), workflow: t("工作流", "Workflow"),
  compact: t("压缩", "Compaction"), handoff: t("交接", "Handoff"), drawing: t("绘图", "Drawing"), routing: t("自动选模", "Routing"),
};
const tokenLabels = {
  uncached_input_tokens: t("非缓存输入", "Uncached input"), cache_read_tokens: t("缓存读", "Cache read"),
  cache_write_tokens: t("缓存写", "Cache write"), output_tokens: t("输出", "Output"),
  reasoning_tokens: t("推理（含在输出中）", "Reasoning (within output)"), total_tokens: t("总 Token", "Total tokens"),
};

type Totals = Record<typeof counts[number], bigint> & Partial<Record<typeof tokens[number], bigint>>
  & { costs: Map<string, bigint> };

function zero(): Totals {
  return { calls: 0n, usage_reported_calls: 0n, cache_sample_calls: 0n, cache_sample_read_tokens: 0n,
    cache_sample_denominator_tokens: 0n, costs: new Map() };
}

function add(target: Totals, row: ModelUsage) {
  for (const k of counts) target[k] += BigInt(row[k]);
  for (const k of tokens) {
    if (row[k] !== null) target[k] = (target[k] ?? 0n) + BigInt(row[k]);
  }
  for (const [unit, value] of Object.entries(row.costs_micros)) {
    target.costs.set(unit, (target.costs.get(unit) ?? 0n) + BigInt(value));
  }
}

function percent(n: bigint, d: bigint) {
  if (!d) return "—";
  const hundredths = (10000n * n + d / 2n) / d;
  if (n && !hundredths) return "<0.01%";
  if (n < d && hundredths === 10000n) return ">99.99%";
  return (Number(hundredths) / 100).toLocaleString(locale) + "%";
}

function money(unit: string, micros: bigint) {
  const fraction = (micros % 1000000n).toString().padStart(6, "0").replace(/0+$/, "");
  return (unit === "USD" ? "$" : unit + " ") + (micros / 1000000n).toLocaleString(locale) + (fraction ? "." + fraction : "");
}

function metrics(total: Totals) {
  const stats = element("dl", "", "model-metrics");
  const coverage = (name: string, n: bigint, d: bigint) =>
    metric(name, percent(n, d), n.toLocaleString(locale) + " / " + d.toLocaleString(locale));
  stats.append(metric(t("总调用", "Calls"), total.calls.toLocaleString(locale)),
    metric(tokenLabels.total_tokens, total.total_tokens?.toLocaleString(locale) ?? "—"),
    coverage(t("加权缓存命中率", "Weighted cache hit rate"), total.cache_sample_read_tokens, total.cache_sample_denominator_tokens),
    coverage(t("用量上报覆盖率", "Usage coverage"), total.usage_reported_calls, total.calls),
    coverage(t("缓存样本覆盖率", "Cache coverage"), total.cache_sample_calls, total.calls));
  for (const k of tokens) if (k !== "total_tokens") stats.append(metric(tokenLabels[k], total[k]?.toLocaleString(locale) ?? "—"));
  const costs = [...total.costs].sort(([a], [b]) => a.localeCompare(b)).map(([unit, amount]) => money(unit, amount));
  stats.append(metric(t("费用", "Costs"), costs.join(" · ") || "—"));
  return stats;
}

function field(title: string, control: HTMLInputElement | HTMLSelectElement) {
  const label = element("label", title);
  label.append(control);
  return label;
}

function suggestions(id: string, host: HTMLElement) {
  const input = element("input");
  input.placeholder = t("全部", "All");
  input.autocomplete = "off";
  const list = element("datalist");
  list.id = id;
  input.setAttribute("list", id);
  host.append(list);
  return { input, fill(values: Iterable<string>) {
    list.replaceChildren(...Array.from(new Set(values), value => new Option(value, value)));
  } };
}

export function createModelUsage(session: ThreadSession, panel: HTMLElement) {
  const form = element("form", "", "model-filters");
  const from = element("input");
  const to = element("input");
  from.type = to.type = "date";
  const presets = element("div", "", "usage-presets");
  for (const [days, label] of [[1, t("今日", "Today")], [7, t("7 天", "7 days")], [30, t("30 天", "30 days")], [90, t("90 天", "90 days")], [0, t("全部日期", "All dates")]] as const) {
    const button = element("button", label, "quiet");
    button.type = "button";
    button.onclick = () => {
      const now = Date.now();
      to.value = days ? new Date(now).toISOString().slice(0, 10) : "";
      from.value = days ? new Date(now - (days - 1) * 86400000).toISOString().slice(0, 10) : "";
      changed();
    };
    presets.append(button);
  }
  const project = element("select");
  project.append(new Option(t("全部项目", "All projects"), ""));
  const provider = suggestions("provider-options", form);
  const model = suggestions("actual-model-options", form);
  const purpose = element("select");
  purpose.append(new Option(t("全部用途", "All purposes"), ""), ...purposes.map(p => new Option(purposeLabels[p], p)));
  const apply = iconButton(element("button", "", "primary"), "refresh", t("刷新模型用量", "Refresh model usage"));
  apply.type = "submit";
  const cancel = element("button", t("停止", "Stop"), "quiet");
  cancel.type = "button";
  const controls = element("div", "", "usage-presets");
  controls.append(apply, cancel);
  form.append(field(t("起始日期 · UTC", "From · UTC"), from), field(t("结束日期 · UTC", "To · UTC"), to), presets,
    field(t("项目", "Project"), project), field(t("提供方实例 ID", "Provider ID"), provider.input),
    field(t("实际模型 ID", "Actual model ID"), model.input), field(t("用途", "Purpose"), purpose), controls);
  const note = element("p", "", "usage-note");
  note.setAttribute("role", "status");
  const projectNote = element("p", "", "usage-note");
  projectNote.hidden = true;
  const body = element("div", "", "usage-results");
  panel.append(form, projectNote, note, body);
  let active: (() => boolean) | undefined;
  let generation = 0;
  let initialized = false;
  let debounce = 0;
  let knownPaths = new Map<string, string>();
  let observedKeys = new Set<string>();

  function renderProjects() {
    const previous = project.value;
    const all = new Map<string, string>(knownPaths);
    for (const key of observedKeys) {
      if (!all.has(key)) all.set(key, t("未建会话项目 · ", "Routing-only project · ") + key.slice(0, 12));
    }
    if (previous && !all.has(previous)) all.set(previous, t("项目键 · ", "Project key · ") + previous.slice(0, 12));
    project.replaceChildren(new Option(t("全部项目", "All projects"), ""),
      ...Array.from(all, ([id, label]) => new Option(label, id)));
    project.value = previous;
  }

  async function loadProjects(current: () => boolean) {
    knownPaths = new Map();
    projectNote.hidden = true;
    projectNote.textContent = "";
    if (!session.hasIndex) {
      renderProjects();
      return;
    }
    let after_key = "";
    let incomplete = false;
    try {
      for (;;) {
        const page = await list_workspaces({ params: after_key ? { after_key } : {} });
        if (!current()) return;
        for (const item of page.workspaces) knownPaths.set(item.workspace_key, item.workspace);
        incomplete ||= !!page.partial;
        if (!page.truncated) break;
        if (page.next_after_key <= after_key) throw new Error();
        after_key = page.next_after_key;
      }
    } catch {
      if (!current()) return;
      projectNote.textContent = t("项目目录读取失败，仅显示已识别项目键。", "Could not load project paths. Showing observed project keys only.");
      projectNote.classList.add("usage-warning");
      projectNote.hidden = false;
      renderProjects();
      return;
    }
    if (incomplete) {
      projectNote.textContent = t("项目目录不完整，部分项目可能仅以项目键显示。", "Project directory is incomplete. Some projects may appear by key only.");
      projectNote.classList.add("usage-warning");
      projectNote.hidden = false;
    }
    renderProjects();
  }

  function stop(message = "") {
    generation++;
    window.clearTimeout(debounce);
    debounce = 0;
    cancel.hidden = true;
    note.textContent = message;
    note.hidden = !message;
  }

  function filters() {
    const params: ModelUsageParams = {};
    if (from.value) params.date_from = from.value;
    if (to.value) params.date_to = to.value;
    if (project.value) params.workspace_id = project.value;
    if (provider.input.value.trim()) params.provider_id = provider.input.value.trim();
    if (model.input.value.trim()) params.model_id = model.input.value.trim();
    if (purpose.value) params.purpose = purpose.value as UsagePurpose;
    return params;
  }
  function changed(delay = false) {
    // Invalidate the old query on the keystroke, before the debounce expires.
    stop(delay ? t("等待输入完成…", "Waiting for input…") : "");
    body.replaceChildren();
    initialized = false;
    if (!active?.()) return;
    if (delay) debounce = window.setTimeout(() => void read(), 300);
    else void read();
  }
  from.onchange = to.onchange = project.onchange = purpose.onchange = () => changed();
  provider.input.oninput = model.input.oninput = () => changed(true);
  form.onsubmit = event => { event.preventDefault(); void read(); };
  const stopped = t("查询已停止。", "Query stopped.");
  cancel.onclick = () => { stop(stopped); apply.focus(); };

  async function read() {
    stop();
    const { connection } = session;
    const owner = active;
    const epoch = generation;
    const current = () => generation === epoch && owner === active && !!owner?.() && session.connection === connection;
    if (!current()) return;
    initialized = true;
    note.hidden = false;
    if (connection.status !== "connected" || !available(session, "profiles")) {
      note.textContent = t("当前连接无法读取模型用量。", "Model usage is unavailable on this connection.");
      return;
    }
    const params = filters();
    const groups = new Map<string, UsageIdentity & Totals>();
    const total = zero();
    const pageKeys = new Set<string>();
    let partial = false;
    cancel.hidden = false;
    note.textContent = t("正在汇总本机记录…", "Reading local records…");
    try {
      for (;;) {
        const page = await model_usage({ ack: connection.negotiated, current, params });
        if (!current()) return;
        partial ||= page.partial;
        for (const key of page.workspace_keys ?? []) pageKeys.add(key);
        for (const row of page.model_usage) {
          const id = usageKey(row);
          const { provider_id, model_ref, model_id, purpose } = row;
          const group = groups.get(id) ?? { provider_id, model_ref, model_id, purpose, ...zero() };
          add(group, row);
          add(total, row);
          groups.set(id, group);
        }
        if (!page.next_after_id) break;
        params.after_id = page.next_after_id;
      }
      const rows = [...groups.values()].sort((a, b) => a.calls === b.calls ? 0 : a.calls > b.calls ? -1 : 1);
      if (!params.provider_id && !params.model_id && !params.workspace_id && !params.purpose && !params.date_from && !params.date_to) {
        provider.fill(rows.map(r => r.provider_id));
        model.fill(rows.map(r => r.model_id));
        observedKeys = pageKeys;
        renderProjects();
      }
      const result = document.createDocumentFragment();
      const coverage = element("p", "", "usage-note");
      coverage.classList.toggle("usage-warning", partial);
      coverage.textContent = partial ? t("统计不完整，部分记录无法读取。以下汇总仅包含可读记录。",
        "Partial results. Totals include only the records that could be read.") :
        t("仅累加已上报字段。— 表示未知或没有有效样本。", "Only reported values are summed. — means unknown or no valid sample.");
      result.append(coverage, metrics(total));
      if (!rows.length) result.append(element("p", t("没有匹配的调用。", "No matching calls.")));
      for (const row of rows) {
        const details = element("details", "", "model-detail");
        const summary = element("summary");
        const hit = percent(row.cache_sample_read_tokens, row.cache_sample_denominator_tokens);
        summary.append(element("strong", row.model_id), element("span", " · " + purposeLabels[row.purpose] + " · " +
          row.calls.toLocaleString(locale) + t(" 次调用", " calls") + " · " + (row.total_tokens?.toLocaleString(locale) ?? "—") +
          t(" Token · 缓存命中率 ", " tokens · Cache hit rate ") + hit), element("code", row.model_ref));
        details.append(summary, metrics(row));
        result.append(details);
      }
      body.replaceChildren(result);
      note.textContent = t("查询完成。", "Query complete.");
    } catch (error) {
      if (!current()) return;
      note.textContent = (error as BridgeError)?.code === "invalid_argument"
        ? t("请检查日期范围和筛选条件。", "Check the date range and filters.")
        : t("读取模型用量失败，请重新查询。", "Could not read model usage. Try again.");
    } finally {
      if (current()) {
        if (document.activeElement === cancel) apply.focus({ preventScroll: true });
        cancel.hidden = true;
      }
    }
  }

  function open(current: () => boolean) {
    active = current;
    void loadProjects(current);
    if (initialized) return;
    void read();
  }

  function hide() {
    active = undefined;
    if (!cancel.hidden || debounce) stop(stopped);
  }
  function reset() {
    active = undefined;
    stop();
    initialized = false;
    body.replaceChildren();
    projectNote.textContent = "";
    projectNote.hidden = true;
    knownPaths = new Map();
    observedKeys = new Set();
    provider.fill([]);
    model.fill([]);
    project.replaceChildren(new Option(t("全部项目", "All projects"), ""));
    provider.input.value = model.input.value = from.value = to.value = purpose.value = "";
  }
  return { open, hide, reset };
}
