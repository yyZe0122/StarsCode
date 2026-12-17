import { agentMark, agentNames, driverAgent } from "./agent-mark";
import { config_get, official_quota_read } from "./bridge";
import { failureCapsule, failureOf } from "./failure";
import { locale, t } from "./i18n";
import { readCatalog } from "./model-candidates";
import { action, available } from "./panel-home";
import { inspectionProblem } from "./provider-inspection";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { BridgeError, CatalogItem, ProviderMetadata, QuotaBucket, QuotaReport } from "./types";

const permitted = (item: ProviderMetadata) => (item.enabled === undefined || item.enabled === true) && item.usage_access === true;
const resetAt = (b: QuotaBucket) => Date.parse(b.resets_at ?? b.reset_time ?? "");
const time = (at: string) => new Date(at).toLocaleString(locale);

function windowName(b: QuotaBucket) {
  const mins = b.window_duration_mins;
  if (mins === 10080 || !mins && /^week(ly)?$/i.test(b.window)) return t("每周", "Weekly");
  if (mins === 1440) return t("每日", "Daily");
  if (mins) return mins % 60 ? mins + t(" 分钟", " min") : mins / 60 + t(" 小时", "-hour");
  if (b.window === "primary") return t("主窗口", "Primary");
  if (b.window === "secondary") return t("次窗口", "Secondary");
  return b.window;
}

function countdown(ms: number) {
  if (ms <= 0) return t("已到重置时间，请刷新", "Reset due · Refresh");
  const minutes = Math.ceil(ms / 60000);
  const days = Math.floor(minutes / 1440);
  const hours = Math.floor(minutes % 1440 / 60);
  const parts = [days && days + t("天", "d"), hours && hours + t("小时", "h"),
    minutes % 60 && minutes % 60 + t("分钟", "m")].filter(Boolean);
  return t("", "Resets in ") + parts.join(" ") + t("后重置", "");
}

export function meter(name: string, percent: number | null, context = false) {
  const track = element("div", "", context ? "usage-meter context-meter" : "usage-meter");
  if (percent === null) {
    track.classList.add("unknown");
    return track;
  }
  track.setAttribute("role", "progressbar");
  track.setAttribute("aria-label", name);
  track.setAttribute("aria-valuenow", String(percent));
  const fill = element("span");
  fill.style.width = percent + "%";
  track.append(fill);
  return track;
}

export function quotaPercent(value: number) {
  return (value > 0 && value < 0.01 ? "<0.01" : value > 99.99 && value < 100 ? ">99.99"
    : value.toLocaleString(locale, { maximumFractionDigits: 2 })) + "%";
}

function bucketView(bucket: QuotaBucket, compact: boolean, checked: number) {
  const { remaining_percent: value, window_duration_mins: mins } = bucket;
  const name = windowName(bucket);
  const label = compact || name === bucket.label ? name : bucket.label + " · " + name;
  const title = element("div", "", "quota-label");
  const amount = value === null ? "—" : quotaPercent(value) + t(" 剩余", " left");
  title.append(element("span", label), element("strong", amount));
  const row = element("div", "", "quota-window");
  const track = meter(label, value);
  row.append(title, track);
  const reset = resetAt(bucket);
  const clock = element("span", "", "quota-countdown");
  if (Number.isFinite(reset)) {
    clock.title = time(bucket.resets_at ?? bucket.reset_time!);
    row.append(clock);
  }
  const tick = element("i");
  function update() {
    if (!Number.isFinite(reset)) return;
    const remaining = reset - Date.now();
    clock.textContent = countdown(remaining);
    // The fill is remaining quota, so compare it to remaining time.
    const duration = (mins ?? 0) * 60000;
    if (compact && value !== null && duration > 0 && reset - duration <= checked && checked < reset &&
        remaining > 0 && remaining <= duration) {
      tick.style.left = remaining / duration * 100 + "%";
      tick.title = t("周期剩余时间", "Time remaining in this window");
      track.append(tick);
    } else tick.remove();
  }
  update();
  return { row, update };
}

function mainWindow(buckets: QuotaBucket[]) {
  return buckets.find(b => b.window_duration_mins === 10080 || /^week(ly)?$/i.test(b.window))
    ?? buckets.find(b => b.window === "primary") ?? buckets[0];
}

export type QuotaSnapshot = (provider?: string, bucket?: QuotaBucket) => void;

function reportView(body: HTMLElement, report: QuotaReport, compact: boolean) {
  const updates: (() => void)[] = [];
  if (report.failure) body.append(failureCapsule(report.failure));
  if (report.state === "unsupported") {
    if (!compact) body.append(element("p", t("此实例未提供可读取的周期配额。", "No readable quota windows for this instance.")));
    return updates;
  }
  if (!report.groups.some(group => group.buckets.length)) {
    if (!compact) body.append(element("p", t("本次未返回配额窗口。", "No quota windows were returned.")));
    return updates;
  }
  for (const group of report.groups) {
    if (!group.buckets.length) continue;
    const grid = element("div", "", "quota-windows");
    if (!compact) body.append(element("h3", group.group_name));
    else if (report.groups.length > 1) body.append(element("p", group.group_name, "quota-group-label"));
    // Core orders the default group first. Prefer its weekly window when known.
    const buckets = compact ? [mainWindow(group.buckets)] : group.buckets;
    for (const b of buckets) {
      const { row, update } = bucketView(b, compact, Date.parse(report.checked_at));
      grid.append(row);
      if (Number.isFinite(resetAt(b))) updates.push(update);
    }
    body.append(grid);
    if (compact) break;
  }
  return updates;
}

function showError(host: HTMLElement, error: unknown) {
  const failure = failureOf(error);
  const code = (error as BridgeError)?.code;
  const message = code === "response_invalid" || code === "response_too_large"
    ? t("官方配额响应无效或过大。", "Invalid or oversized quota response.")
    : code === "forbidden" ? t("无法读取配额，请核实用量访问与账号权限。", "Check usage access and account permissions.")
    : inspectionProblem(error);
  host.replaceChildren(element("p", message, "usage-warning"));
  if (failure) host.append(failureCapsule(failure));
}

// A mounted view owns only its display and outstanding tickets. Core alone
// can verify installation/account identity and reuse a quota across opens.
export function mountQuotas(session: ThreadSession, host: HTMLElement, owner: () => boolean,
  { provider, refresh: forceRead = false }: { provider?: string; refresh?: boolean }, snapshot: QuotaSnapshot) {
  const compact = provider !== undefined;
  const { connection } = session;
  const controller = new AbortController();
  const { signal } = controller;
  const current = () => !signal.aborted && owner() && connection === session.connection;
  const clocks = new Map<HTMLElement, (() => void)[]>();
  let timer: number | undefined;
  function tick() {
    // Only mounted labels and pace marks change. Never schedule a query.
    if (current()) for (const updates of clocks.values()) for (const update of updates) update();
  }

  function dispose() {
    controller.abort();
    window.clearInterval(timer);
    clocks.clear();
    host.replaceChildren();
  }

  function guide() {
    host.replaceChildren();
    if (compact) return;
    const manage = action("settings", t("前往提供方设置", "Open provider settings"), () => {
      document.getElementById("settings-manage")!.click();
    }, "primary");
    const card = element("section", "", "quota-card quota-guide");
    card.append(element("h3", t("尚未授权读取配额", "Quota access is off")),
      element("p", t("在提供方设置中编辑一个已启用的实例，开启「用量访问」。打开此页或会话状态卡时才会查询。",
        "Edit an enabled provider, turn on Usage access. Checks run when you open this page or the session status card.")), manage);
    host.append(card);
  }

  function instance(item: Pick<CatalogItem, "provider_id" | "display_name" | "driver">, expected_revision: string) {
    const { provider_id } = item;
    const agent = driverAgent(item.driver);
    const card = element("section", "", compact ? "compact-quota" : "quota-card");
    const header = element("div", "", "quota-heading");
    const identity = element("div");
    const checked = element("time");
    const body = element("div", "", "quota-content");
    body.setAttribute("role", "status");
    const label = item.display_name || provider_id;
    const refresh = action("refresh", t("刷新", "Refresh"), () => { void query(true); }, "quiet");
    refresh.disabled = true;
    body.textContent = t("等待查询…", "Waiting to check…");
    refresh.setAttribute("aria-label", t("刷新配额 · ", "Refresh quota · ") + label);
    identity.append(element("strong", label));
    if (!compact) identity.append(element("p", agentNames[agent] + (item.display_name ? " · " + provider_id : "")));
    header.append(agentMark(agent), identity, checked, refresh);
    card.append(header, body);
    host.append(card);

    async function query(force: boolean) {
      if (!current() || connection.status !== "connected" || refresh.ariaDisabled === "true") return;
      refresh.disabled = false;
      refresh.ariaDisabled = "true";
      snapshot(provider_id);
      clocks.delete(card);
      header.title = "";
      checked.textContent = "";
      body.replaceChildren(element("p", t("正在读取配额…", "Reading quota…")));
      try {
        // Re-read the saved instance even on a manual refresh. Never use a
        // draft, a running catalog entry or another provider's permission.
        if (!compact || force) {
          const saved = await config_get({ params: { provider_id } });
          if (!current()) return;
          if (saved.state !== "editable" || saved.saved_revision !== expected_revision ||
              saved.provider?.id !== provider_id || !permitted(saved.provider)) throw { code: "config_conflict" };
        }
        const report = await official_quota_read({ ack: connection.negotiated, current, signal,
          params: { provider_id, expected_revision, refresh: force } });
        if (!current()) return;
        const latest = await config_get({ params: {} });
        if (!current()) return;
        if (latest.state !== "editable" || latest.saved_revision !== expected_revision) throw { code: "config_conflict" };
        body.replaceChildren();
        const group = report.state === "ok" && report.groups.find(g => g.buckets.length);
        if (group) snapshot(provider_id, group.buckets.find(b => b.window === "primary") ?? mainWindow(group.buckets));
        const updates = reportView(body, report, compact);
        if (compact && !body.childElementCount) return card.remove();
        if (updates.length) {
          clocks.set(card, updates);
          timer ??= window.setInterval(tick, 60000);
        }
        checked.dateTime = report.checked_at;
        checked.textContent = t("检查于 ", "Checked ") + time(report.checked_at);
        if (compact) header.title = checked.textContent;
      } catch (error) {
        if (!current()) return;
        const code = (error as BridgeError)?.code;
        if (code === "config_conflict" || code === "unknown_provider" || code === "config_invalid" || code === "forbidden") {
          snapshot();
          dispose();
          showError(host, error);
        } else showError(body, error);
      } finally {
        if (current()) refresh.ariaDisabled = "false";
      }
    }
    return query;
  }

  async function open() {
    if (!available(session, "official_quota_read", "official_local_auth", "config_manage") || !compact && !available(session, "config_catalog")) {
      if (!compact) host.textContent = t("当前连接不支持官方配额查询。", "Official quotas are unavailable on this connection.");
      return;
    }
    if (!compact) host.textContent = t("正在核对用量访问…", "Checking usage access…");
    try {
      const saved = await config_get({ params: provider === undefined ? {} : { provider_id: provider } });
      if (!current()) return;
      if (saved.state === "missing") return guide();
      if (saved.state !== "editable") throw { code: "config_invalid", failure: saved.failure };
      if (provider !== undefined) {
        const item = saved.provider;
        if (!item || item.id !== provider || !permitted(item)) return;
        return instance({ provider_id: provider, driver: item.driver ?? "native", ...(item.display_name && { display_name: item.display_name }) },
          saved.saved_revision)(false);
      }
      const catalog = await readCatalog("saved", current);
      if (!current() || !catalog) return;
      const items = new Map(catalog.items.filter(permitted).map(item => [item.provider_id, item]));
      if (!items.size) return guide();
      host.replaceChildren();
      // Bound concurrency so a long provider list cannot exhaust Core's slots.
      const pending = Array.from(items.values(), item => instance(item, saved.saved_revision));
      async function load() {
        while (current() && pending.length) await pending.shift()!(forceRead);
      }
      await Promise.all([load(), load()]);
    } catch (error) {
      if (current()) showError(host, error);
    }
  }

  snapshot();
  void open();
  return dispose;
}
