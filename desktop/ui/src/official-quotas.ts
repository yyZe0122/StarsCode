import { agentMark, agentNames, driverAgent } from "./agent-mark";
import { iconButton, iconReason } from "./star-icons";
import { config_get } from "./bridge";
import { clearInspections, permittedInspection, type InspectionState } from "./discovery-cache";
import { watchInspection } from "./foreground-inspections";
import { failureCapsule, failureOf } from "./failure";
import { locale, t } from "./i18n";
import { readCatalog } from "./model-candidates";
import { action } from "./panel-home";
import { inspectionProblem } from "./provider-inspection";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { BridgeError, CatalogItem, ProviderMetadata, QuotaBucket, QuotaReport } from "./types";
import { meter, usageToggle, visualHint } from "./usage-display";

const permitted = (item: ProviderMetadata) => item.enabled !== false && item.usage_access !== false;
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

export function quotaPercent(value: number) {
  return (value > 0 && value < 0.01 ? "<0.01" : value > 99.99 && value < 100 ? ">99.99"
    : value.toLocaleString(locale, { maximumFractionDigits: 2 })) + "%";
}

function bucketView(bucket: QuotaBucket, group: string, checkedAt: string) {
  const { remaining_percent: value, window_duration_mins: mins } = bucket;
  const name = windowName(bucket);
  const label = name === bucket.label || group === bucket.label ? name : bucket.label + " · " + name;
  const title = element("span", "", "quota-label");
  const left = t(" 剩余", " left");
  const amount = element("strong", value === null ? "—" : quotaPercent(value) + left);
  title.append(element("span", label), amount);
  const row = element("div", "", "quota-window");
  const detail = element("p", "", "usage-reading");
  const toggle = usageToggle(detail);
  toggle.setAttribute("aria-label", group + " · " + label);
  toggle.append(title);
  const track = value === null ? undefined : meter(label + left, value, value + "%" + left);
  if (track) toggle.append(track);
  row.append(toggle, detail);
  const reset = resetAt(bucket);
  const duration = (mins ?? 0) * 60000;
  const checked = Date.parse(checkedAt);
  const sampled = t("最近读取 ", "Checked ") + time(checkedAt);
  const resets = Number.isFinite(reset) ? t("重置于 ", "Resets ") + time(bucket.resets_at ?? bucket.reset_time!)
    : t("重置时间未知", "Reset time unknown");
  const tick = element("i");
  tick.setAttribute("aria-hidden", "true");
  function update() {
    const remaining = reset - Date.now();
    const expired = remaining <= 0;
    if (expired) {
      amount.textContent = "— · " + countdown(remaining);
      amount.classList.add("quota-expired");
      track?.remove();
    }
    const exact = expired ? amount.textContent : value === null ? t("剩余未知", "Remaining quota unknown") : value + "%" + left;
    const lines = [group + " · " + label + " · " + exact, sampled, resets];
    if (remaining > 0) lines.push(countdown(remaining));
    // The fill is remaining quota, so compare it to remaining time.
    if (track && duration > 0 && reset - duration <= checked && checked < reset &&
        remaining > 0 && remaining <= duration) {
      tick.style.left = remaining / duration * 100 + "%";
      if (!tick.parentElement) track.append(tick);
      lines.push(t("刻线表示周期剩余时间 ", "Marker · Time remaining in this window ") + quotaPercent(remaining / duration * 100));
    } else tick.remove();
    detail.textContent = lines.join("\n");
    visualHint(toggle, detail.textContent);
  }
  update();
  return { row, update };
}

export type QuotaSnapshot = () => void;

function reportView(body: HTMLElement, report: QuotaReport, compact: boolean) {
  const updates: (() => void)[] = [];
  if (report.failure) body.append(failureCapsule(report.failure));
  if (!report.groups.some(group => group.buckets.length)) {
    const checked = element("time", t("最近读取 ", "Checked ") + time(report.checked_at));
    checked.dateTime = report.checked_at;
    body.append(checked, element("p", report.state === "unsupported"
      ? t("此实例未提供可读取的周期配额。", "No readable quota windows for this instance.")
      : t("本次未返回配额窗口。", "No quota windows were returned.")));
    return updates;
  }
  for (const group of report.groups) {
    if (!group.buckets.length) continue;
    const grid = element("div", "", "quota-windows");
    body.append(element(compact ? "p" : "h3", group.group_name, "quota-group-label"));
    for (const b of group.buckets) {
      const { row, update } = bucketView(b, group.group_name, report.checked_at);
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

function syncedSelection(session: ThreadSession) {
  const { root } = session;
  return root && session.caughtUp && root.handoff_state !== "pending" && root.handoff_state !== "unconfirmed"
    ? root.selection : undefined;
}

const reading = t("正在读取配额…", "Reading quota…");
const unsupported = t("当前实例未使用受支持的本机登录。", "No supported local sign-in for this provider.");
const unavailable = t("当前连接不支持官方配额查询。", "Official quotas are unavailable on this connection.");

export function createSessionQuota(session: ThreadSession, remaining: HTMLElement, note = element("p")) {
  const host = document.getElementById("status-quota")!;
  const refresh = iconButton(document.querySelector("#quota-refresh")!, "refresh", t("刷新当前配额", "Refresh current quota"));
  const all = document.getElementById("all-quotas")!;
  const settings = document.querySelector<HTMLDialogElement>("#settings-panel")!;
  const main = document.querySelector("main")!;
  const overview = document.getElementById("status-card")!;
  const visible = () => !settings.open && (main.dataset.panel === "agent" || main.dataset.panel === "workflow" && !overview.hidden);
  let watcher: ReturnType<typeof watchInspection> | undefined;
  let owner: ThreadSession["connection"] | undefined;
  let target = "";
  let lastProvider = "";
  let timer: number | undefined;

  function clear(message: string) {
    window.clearInterval(timer);
    if (host.contains(document.activeElement)) (refresh.disabled ? all : refresh).focus({ preventScroll: true });
    host.replaceChildren();
    note.textContent = message;
    remaining.textContent = "";
    refresh.ariaDisabled = "false";
    iconReason(refresh, refresh.disabled ? message : "");
  }

  function render(state: InspectionState<QuotaReport>) {
    clear("");
    if (state.status === "pending") {
      host.textContent = reading;
      refresh.ariaDisabled = "true";
      iconReason(refresh, reading);
      return;
    }
    if (state.status === "failed") {
      if ((state.error as BridgeError)?.code === "forbidden") {
        host.append(element("p", t("请检查实例是否启用并允许用量访问。", "Check that the provider and usage access are enabled."), "usage-warning"));
      } else showError(host, state.error);
      return;
    }
    if (state.status !== "ready") {
      if (!document.hidden) note.textContent = unsupported;
      return;
    }
    const { report } = state;
    if (report.state === "unsupported" && !report.failure) {
      note.textContent = t("此实例未提供可读取的周期配额。", "No readable quota windows for this instance.");
      return;
    }
    host.append(element("bdi", report.provider_id));
    const updates = reportView(host, report, true);
    const buckets = report.groups.flatMap(group => group.buckets);
    function tick() {
      for (const update of updates) update();
      const first = buckets.find(b => b.remaining_percent !== null && !(resetAt(b) <= Date.now()));
      remaining.textContent = first ? t("剩余 ", "Left ") + quotaPercent(first.remaining_percent!) : "";
    }
    tick();
    if (updates.length) timer = window.setInterval(tick, 60000);
  }

  function update() {
    const { connection } = session;
    const selection = syncedSelection(session);
    const driver = selection?.driver ?? "";
    const id = selection && quotaDriver(driver) ? selection.provider : "";
    const supported = connection.status === "connected" && permittedInspection(connection.negotiated, "quota");
    const active = !!id && supported && visible();
    const handoff = session.caughtUp && session.root?.handoff_state === "unconfirmed";
    const key = JSON.stringify([connection.status === "connected" && connection.negotiated.instance_id, id, driver, supported, active, handoff]);
    if (connection === owner && target === key) return;
    watcher?.dispose();
    watcher = undefined;
    if (connection !== owner) lastProvider = "";
    owner = connection;
    target = key;
    if (!active && document.activeElement === refresh) all.focus({ preventScroll: true });
    refresh.disabled = !active;
    refresh.hidden = !active;
    clear(!supported ? unavailable : selection && !id ? t("此实例不支持官方配额。", "Official quotas are unavailable for this provider.")
      : !id && !handoff ? t("同步会话后显示当前实例配额。", "Sync a conversation to see its quota.") : "");
    if (handoff) host.append(element("p", t("交接结果待核实，暂不显示配额。", "Handoff unconfirmed. Quota is hidden until verified."), "usage-warning"));
    if (connection.status !== "connected") return;
    const ack = connection.negotiated;
    // A temporary projection gap is common during resync. A confirmed
    // switch, however, must not restore an account from the former target.
    if (selection) {
      if (lastProvider && lastProvider !== id) clearInspections(ack, lastProvider, "quota");
      lastProvider = id;
    }
    if (!active) return;
    const current = () => owner === connection && connection === session.connection && target === key && visible()
      && syncedSelection(session)?.provider === id && syncedSelection(session)?.driver === driver;
    watcher = watchInspection({ ack, id, driver, current }, "quota", render);
    void watcher.refresh();
  }
  const observer = new MutationObserver(update);
  observer.observe(settings, { attributeFilter: ["open"] });
  observer.observe(main, { attributeFilter: ["data-panel"] });
  observer.observe(overview, { attributeFilter: ["hidden"] });
  refresh.onclick = () => void watcher?.refresh(true);
  return { update, snapshot: update };
}

export function mountQuotas(session: ThreadSession, host: HTMLElement, owner: () => boolean,
  { refresh: forceRead = false }: { refresh?: boolean }, snapshot: QuotaSnapshot) {
  const { connection } = session;
  const settings = document.querySelector<HTMLDialogElement>("#settings-panel")!;
  let disposed = false;
  const current = () => !disposed && owner() && !settings.open && connection === session.connection;
  const watches: ReturnType<typeof watchInspection>[] = [];
  const pending: (() => Promise<void>)[] = [];
  const clocks = new Map<HTMLElement, (() => void)[]>();
  let timer: number | undefined;
  function tick() {
    if (current()) for (const updates of clocks.values()) for (const update of updates) update();
  }

  function dispose() {
    disposed = true;
    for (const watch of watches) watch.dispose();
    window.clearInterval(timer);
    clocks.clear();
    if (host.contains(document.activeElement)) document.getElementById("quota-tab")!.focus({ preventScroll: true });
    host.replaceChildren();
  }

  function guide() {
    host.replaceChildren();
    const manage = action("settings", t("前往提供方设置", "Open provider settings"), () => {
      document.getElementById("settings-manage")!.click();
    }, "primary");
    const card = element("section", "", "quota-card quota-guide");
    card.append(element("h3", t("尚未授权读取配额", "Quota access is off")),
      element("p", t("请为本机登录的 Codex 或 Antigravity 实例开启「用量访问」。当前会话同步后，前台每 5 分钟检查一次。",
        "Enable Usage access for Codex or Antigravity with local sign-in. The synced conversation is checked every 5 minutes while visible.")), manage);
    host.append(card);
  }

  function instance(item: CatalogItem, revision: string) {
    if (connection.status !== "connected") return;
    const { provider_id: id, driver } = item;
    const selection = syncedSelection(session);
    const automatic = selection?.provider === id && selection.driver === driver;
    const agent = driverAgent(driver);
    const card = element("section", "", "quota-card");
    const header = element("div", "", "quota-heading");
    const identity = element("div");
    const body = element("div", "", "quota-content");
    body.setAttribute("role", "status");
    const label = item.display_name || id;
    const refresh = action("refresh", t("刷新配额 · ", "Refresh quota · ") + label, () => void read(true), "quiet");
    const manual = t("按需刷新此实例的配额。", "Refresh to check this provider’s quota.");
    body.textContent = manual;
    identity.append(element("strong", label));
    identity.append(element("p", agentNames[agent] + (item.display_name ? " · " + id : "")));
    header.append(agentMark(agent), identity, refresh);
    card.append(header, body);
    host.append(card);
    const live = () => current() && (!automatic || syncedSelection(session)?.provider === id && syncedSelection(session)?.driver === driver);
    const ack = connection.negotiated;
    let watch: ReturnType<typeof watchInspection> | undefined;
    function read(force: boolean) {
      if (!watch) {
        watch = watchInspection({ ack, id, driver, revision, current: live }, "quota", render, automatic);
        watches.push(watch);
      }
      return watch.refresh(force);
    }
    if (automatic || forceRead) pending.push(() => read(forceRead));

    function render(state: InspectionState<QuotaReport>) {
      clocks.delete(card);
      if (!clocks.size) {
        window.clearInterval(timer);
        timer = undefined;
      }
      const busy = state.status === "pending";
      refresh.ariaDisabled = String(busy);
      iconReason(refresh, busy ? reading : "");
      if (body.contains(document.activeElement)) refresh.focus({ preventScroll: true });
      body.textContent = busy ? reading : manual;
      if (state.status === "failed") showError(body, state.error);
      else if (state.status === "ready") {
        body.replaceChildren();
        const updates = reportView(body, state.report, false);
        if (updates.length) {
          clocks.set(card, updates);
          timer ??= window.setInterval(tick, 60000);
        }
      } else if (!busy && !document.hidden) body.textContent = unsupported;
    }
  }

  async function open() {
    if (connection.status !== "connected" || !permittedInspection(connection.negotiated, "quota")) {
      host.textContent = unavailable;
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
      for (const item of items.values()) instance(item, saved.saved_revision);
      // Manual batches are bounded. Non-current cards never own an automatic timer.
      async function load() {
        while (current() && pending.length) await pending.shift()!();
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
