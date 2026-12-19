import { agentMark, agentNames, driverAgent } from "./agent-mark";
import { config_get, official_quota_read } from "./bridge";
import { inspectionSlot, localProduct } from "./discovery-cache";
import { failureCapsule, failureOf } from "./failure";
import { locale, t } from "./i18n";
import { readCatalog } from "./model-candidates";
import { action } from "./panel-home";
import { inspectionProblem } from "./provider-inspection";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { BridgeError, CatalogItem, ProviderMetadata, QuotaBucket, QuotaReport } from "./types";

const permitted = (item: ProviderMetadata) => (item.enabled === undefined || item.enabled === true) && item.usage_access === true;
const quotaDriver = (driver: string) => driver === "codex" || driver === "antigravity";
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
  const label = name === bucket.label ? name : bucket.label + " · " + name;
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
    clock.textContent = compact && remaining > 0 ? t("重置于 ", "Resets ") + clock.title : countdown(remaining);
    if (remaining <= 0) {
      title.querySelector("strong")!.textContent = "—";
      track.replaceChildren();
      track.removeAttribute("aria-valuenow");
      track.classList.add("unknown");
      return;
    }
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

export type QuotaSnapshot = (provider?: string, report?: QuotaReport) => void;

function reportView(body: HTMLElement, report: QuotaReport, compact: boolean) {
  const updates: (() => void)[] = [];
  if (report.failure) body.append(failureCapsule(report.failure));
  if (report.state === "unsupported") {
    body.append(element("p", t("此实例未提供可读取的周期配额。", "No readable quota windows for this instance.")));
    return updates;
  }
  if (!report.groups.some(group => group.buckets.length)) {
    body.append(element("p", t("本次未返回配额窗口。", "No quota windows were returned.")));
    return updates;
  }
  for (const group of report.groups) {
    if (!group.buckets.length) continue;
    const grid = element("div", "", "quota-windows");
    body.append(element(compact ? "p" : "h3", group.group_name, "quota-group-label"));
    for (const b of group.buckets) {
      const { row, update } = bucketView(b, compact, Date.parse(report.checked_at));
      grid.append(row);
      if (Number.isFinite(resetAt(b))) updates.push(update);
    }
    body.append(grid);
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

// Read the saved permission at both entry points. A provider change while
// the official program is responding invalidates the whole result.
async function readQuota(session: ThreadSession, provider_id: string, driver: string, refresh: boolean, current: () => boolean,
  signal: AbortSignal, revision?: string, previous?: QuotaReport) {
  const { connection } = session;
  if (!current() || connection.status !== "connected" || !quotaDriver(driver)) return;
  const saved = await config_get({ params: { provider_id } });
  if (!current()) return;
  if (saved.state !== "editable" || saved.provider?.id !== provider_id || !permitted(saved.provider)) {
    throw { code: "forbidden" };
  }
  const expected_revision = saved.saved_revision;
  if (revision !== undefined && revision !== expected_revision) throw { code: "config_conflict" };
  if (localProduct(saved.provider.driver, saved.provider.auth_mode) !== driver) return;
  if (previous) {
    if (previous.provider_id !== provider_id || previous.saved_revision !== expected_revision || previous.product !== driver) {
      throw { code: "config_conflict" };
    }
    return previous;
  }
  const report = await inspectionSlot(provider_id, () => official_quota_read({ ack: connection.negotiated, current, signal,
    params: { provider_id, expected_revision, refresh } }));
  if (!current()) return;
  const latest = await config_get({ params: {} });
  if (!current()) return;
  if (latest.state !== "editable" || latest.saved_revision !== expected_revision || report.product !== driver) {
    throw { code: "config_conflict" };
  }
  return report;
}

export function createSessionQuota(session: ThreadSession, remaining: HTMLElement) {
  const host = document.getElementById("status-quota")!;
  const refresh = document.querySelector<HTMLButtonElement>("#quota-refresh")!;
  const settings = document.querySelector<HTMLDialogElement>("#settings-panel")!;
  const attempted = new Set<string>();
  let last: QuotaReport | undefined;
  let connection = session.connection;
  let provider = "";
  let driver = "";
  let reading: AbortController | undefined;
  let timer: number | undefined;
  const prompt = t("请刷新以核实当前实例配额。", "Refresh to check the current provider’s quota.");

  function clear(message: string) {
    reading?.abort();
    reading = undefined;
    window.clearInterval(timer);
    host.textContent = message;
    remaining.textContent = "";
    refresh.ariaDisabled = "false";
  }

  function currentSelection() {
    const { root } = session;
    return root && session.caughtUp && root.handoff_state !== "pending" && root.handoff_state !== "unconfirmed"
      ? root.selection : undefined;
  }

  // The usage center can publish a newer verified report to the overview.
  // Invalidating the display never resets this connection's automatic-read guard.
  const snapshot: QuotaSnapshot = (id, report) => {
    if (!id) {
      last = undefined;
      if (provider) clear(prompt);
      return;
    }
    const selection = currentSelection();
    if (id !== provider || provider !== selection?.provider || driver !== selection.driver || connection !== session.connection
      || settings.open || report && (report.provider_id !== id || report.product !== driver)) return;
    last = report;
    clear(report ? "" : prompt);
    if (!report) return;
    const checked = element("time", t("最近读取 ", "Checked ") + time(report.checked_at));
    checked.dateTime = report.checked_at;
    host.append(element("bdi", id), checked);
    const updates = reportView(host, report, true);
    // The narrow overview quotes the first known window in display order.
    const buckets = report.groups.flatMap(group => group.buckets);
    function tick() {
      for (const update of updates) update();
      const first = buckets.find(b => b.remaining_percent !== null && !(resetAt(b) <= Date.now()));
      remaining.textContent = first ? t("剩余 ", "Left ") + quotaPercent(first.remaining_percent!) : "";
    }
    tick();
    if (updates.length) timer = window.setInterval(tick, 60000);
  };

  async function query(force: boolean, previous?: QuotaReport) {
    const id = provider;
    const product = driver;
    const selected = () => {
      const selection = currentSelection();
      return id === selection?.provider && product === selection.driver;
    };
    if (!id || !quotaDriver(product) || settings.open || reading || refresh.disabled || !selected()) return;
    attempted.add(id);
    last = undefined;
    clear(t("正在读取配额…", "Reading quota…"));
    const ticket = new AbortController();
    reading = ticket;
    refresh.ariaDisabled = "true";
    const current = () => !ticket.signal.aborted && !settings.open && connection === session.connection && selected();
    try {
      const report = await readQuota(session, id, product, force, current, ticket.signal, previous?.saved_revision, previous);
      if (!current()) return;
      if (report) snapshot(id, report);
      else host.textContent = t("当前实例未使用受支持的本机登录。", "No supported local sign-in for this provider.");
    } catch (error) {
      if (!current()) return;
      if ((error as BridgeError)?.code === "forbidden") {
        host.textContent = t("请检查实例是否启用并允许用量访问。", "Check that the provider and usage access are enabled.");
      } else showError(host, error);
    } finally {
      if (reading === ticket) {
        reading = undefined;
        refresh.ariaDisabled = "false";
      }
    }
  }

  function update() {
    const selection = currentSelection();
    const product = selection?.driver ?? "";
    const id = selection && quotaDriver(product) ? selection.provider : "";
    if (connection === session.connection && provider === id && driver === product) return;
    // A tree switch temporarily removes the projection. Only restore the
    // same provider after rechecking saved access, never across connections.
    if (connection !== session.connection || selection && (id !== last?.provider_id || product !== last?.product)) last = undefined;
    if (connection !== session.connection) attempted.clear();
    connection = session.connection;
    provider = id;
    driver = product;
    const supported = session.allows("official_quota_read") && session.allows("config_get");
    refresh.disabled = !id || !supported;
    clear(!supported ? t("当前连接不支持官方配额查询。", "Official quotas are unavailable on this connection.")
      : selection && !id ? t("此实例不支持官方配额。", "Official quotas are unavailable for this provider.")
      : !id ? t("同步会话后显示当前实例配额。", "Sync a conversation to see its quota.") : prompt);
    if (id && (!attempted.has(id) || last)) void query(false, last);
  }
  refresh.onclick = () => void query(true);
  return { update, snapshot };
}

export function mountQuotas(session: ThreadSession, host: HTMLElement, owner: () => boolean,
  { refresh: forceRead = false }: { refresh?: boolean }, snapshot: QuotaSnapshot) {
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
    const manage = action("settings", t("前往提供方设置", "Open provider settings"), () => {
      document.getElementById("settings-manage")!.click();
    }, "primary");
    const card = element("section", "", "quota-card quota-guide");
    card.append(element("h3", t("尚未授权读取配额", "Quota access is off")),
      element("p", t("请为本机登录的 Codex 或 Antigravity 实例开启「用量访问」。首次同步会话时自动读取一次，之后可手动刷新。",
        "Enable Usage access for Codex or Antigravity with local sign-in. Quotas are checked once at first sync and can be refreshed manually.")), manage);
    host.append(card);
  }

  function instance(item: Pick<CatalogItem, "provider_id" | "display_name" | "driver">, expected_revision: string) {
    const { provider_id } = item;
    const agent = driverAgent(item.driver);
    const card = element("section", "", "quota-card");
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
    identity.append(element("p", agentNames[agent] + (item.display_name ? " · " + provider_id : "")));
    header.append(agentMark(agent), identity, checked, refresh);
    card.append(header, body);
    host.append(card);

    async function query(force: boolean) {
      if (!current() || connection.status !== "connected" || refresh.ariaDisabled === "true") return;
      refresh.disabled = false;
      refresh.ariaDisabled = "true";
      snapshot(provider_id);
      clocks.delete(card);
      checked.textContent = "";
      body.replaceChildren(element("p", t("正在读取配额…", "Reading quota…")));
      try {
        const report = await readQuota(session, provider_id, item.driver, force, current, signal, expected_revision);
        if (!current()) return;
        if (!report) {
          card.remove();
          if (!host.childElementCount) guide();
          return;
        }
        body.replaceChildren();
        snapshot(provider_id, report);
        const updates = reportView(body, report, false);
        if (updates.length) {
          clocks.set(card, updates);
          timer ??= window.setInterval(tick, 60000);
        }
        checked.dateTime = report.checked_at;
        checked.textContent = t("检查于 ", "Checked ") + time(report.checked_at);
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
    if (!(session.allows("official_quota_read") && session.allows("config_get"))) {
      host.textContent = t("当前连接不支持官方配额查询。", "Official quotas are unavailable on this connection.");
      return;
    }
    host.textContent = t("正在核对用量访问…", "Checking usage access…");
    try {
      const saved = await config_get({ params: {} });
      if (!current()) return;
      if (saved.state === "missing") return guide();
      if (saved.state !== "editable") throw { code: "config_invalid", failure: saved.failure };
      const catalog = await readCatalog("saved", current);
      if (!current() || !catalog) return;
      const items = new Map(catalog.items.filter(item => quotaDriver(item.driver) && permitted(item))
        .map(item => [item.provider_id, item]));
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
