import { agentMark, agentNames, driverAgent } from "./agent-mark";
import { iconButton, iconReason } from "./star-icons";
import { config_get } from "./bridge";
import { clearInspections, inspectionExpiry, permittedInspection, retainQuotas, type InspectionState } from "./discovery-cache";
import { watchInspection } from "./foreground-inspections";
import { diagnosticBlock, failureCapsule, failureInfo, inspectionFailure, inspectionFields, receipt } from "./failure";
import { locale, t } from "./i18n";
import { readCatalog } from "./model-candidates";
import { action } from "./panel-home";
import { inspectionProblem } from "./provider-inspection";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { BridgeError, CatalogItem, Negotiated, ProviderMetadata, QuotaBucket, QuotaReport } from "./types";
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
  const failure = inspectionFailure(error);
  const code = (error as BridgeError)?.code;
  const specific = code === "auth_required" && failure?.category !== "authentication"
    ? [t("本机程序、登录状态或账号已变化，请核对后重新读取配额。",
      "The local program, sign-in or account changed. Verify it and refresh the quota."), failure && failureInfo(failure).summary].filter(Boolean).join(" · ")
    : failure && failure.code !== "command_failed" ? undefined
    : code === "response_invalid" || code === "response_too_large"
    ? t("官方配额响应无效或过大。", "Invalid or oversized quota response.")
    : code === "forbidden" ? t("请检查实例是否启用并允许用量访问。", "Check that the provider and usage access are enabled.")
    : undefined;
  const rows = inspectionFields(error);
  if (failure) rows.push(...receipt(failure));
  else rows.push([t("检查项", "Check"), t("官方配额", "Official quotas")]);
  const destination = failure ? failureInfo(failure).action : code === "forbidden" || code === "auth_required" ? "providers" : "diagnostics";
  host.replaceChildren(diagnosticBlock(inspectionProblem(error, specific), rows, destination));
}

function readings(host: HTMLElement, state: InspectionState<QuotaReport>, remaining?: HTMLElement) {
  const previous = state.status === "failed" && state.previousQuota;
  const report = state.status === "ready" ? state.report : previous;
  if (state.status === "failed") showError(host, state.error);
  if (!report) return;
  const buckets = report.groups.flatMap(group => group.buckets);
  const known = () => buckets.find(b => b.remaining_percent !== null && !(resetAt(b) <= Date.now()));
  if (previous) {
    if (!known()) return;
    const stale = element("time", t("上次读数已过期 · ", "Stale reading · ") + time(report.checked_at), "usage-warning");
    stale.dateTime = report.checked_at;
    host.append(stale);
  }
  if (remaining) host.append(element("bdi", report.provider_id));
  const updates = reportView(host, report, !!remaining);
  let timer: number | undefined;
  function tick() {
    for (const update of updates) update();
    if (remaining && !previous) {
      const first = known();
      remaining.textContent = first ? t("剩余 ", "Left ") + quotaPercent(first.remaining_percent!) : "";
    }
    const now = Date.now();
    const next = buckets.reduce((due, b) => resetAt(b) > now ? Math.min(due, resetAt(b)) : due, Infinity);
    if (Number.isFinite(next)) timer = window.setTimeout(tick, Math.min(60_000, next - now));
  }
  tick();
  return () => window.clearTimeout(timer);
}

function loading(button: HTMLButtonElement, busy: boolean, reason: string) {
  button.ariaDisabled = String(busy);
  button.setAttribute("aria-busy", String(busy));
  iconReason(button, busy ? reason : "");
}

type QuotaObserver = { current(): boolean; render(state: InspectionState<QuotaReport>): void; revision?: string };
type SharedQuota = {
  driver: string;
  watch: ReturnType<typeof watchInspection>;
  observers: Set<QuotaObserver>;
};
const watches = new WeakMap<Negotiated, Map<string, SharedQuota>>();

// Share the whole operation, including the wait for a slot and config_get.
// On a view change the incoming subscriber takes over before the old one leaves.
function subscribe(ack: Negotiated, id: string, driver: string, observer: QuotaObserver) {
  let pool = watches.get(ack);
  if (!pool) watches.set(ack, pool = new Map());
  let entry = pool.get(id);
  if (!entry || entry.driver !== driver || observer.revision && entry.watch.revision && entry.watch.revision !== observer.revision) {
    const observers = new Set<QuotaObserver>();
    const watch = watchInspection({ ack, id, driver,
      get revision() { return [...observers].find(item => item.revision)?.revision; },
      current: () => [...observers].some(item => item.current()),
    }, "quota", state => {
      for (const item of observers) if (item.current()) item.render(state);
    });
    pool.set(id, entry = { driver, watch, observers });
  }
  const { watch, observers } = entry;
  observers.add(observer);
  if (watch.pending) observer.render({ status: "pending" });
  return {
    get pending() { return watch.pending; },
    get revision() { return watch.revision; },
    refresh: watch.refresh,
    dispose() {
      observers.delete(observer);
      if (observers.size) return;
      watch.dispose();
      if (pool.get(id) === entry) pool.delete(id);
    },
  };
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
  host.setAttribute("role", "status");
  let watcher: ReturnType<typeof subscribe> | undefined;
  let owner: ThreadSession["connection"] | undefined;
  let target = "";
  let stopClock: (() => void) | undefined;

  function clear(message: string) {
    stopClock?.();
    stopClock = undefined;
    if (host.contains(document.activeElement)) (refresh.disabled ? all : refresh).focus({ preventScroll: true });
    host.replaceChildren();
    note.textContent = message;
    remaining.textContent = "";
    loading(refresh, false, "");
    iconReason(refresh, refresh.disabled ? message : "");
  }

  function render(state: InspectionState<QuotaReport>) {
    clear("");
    if (state.status === "pending") {
      host.textContent = reading;
      loading(refresh, true, reading);
      return;
    }
    if (state.status === "failed") {
      stopClock = readings(host, state, remaining);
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
    stopClock = readings(host, state, remaining);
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
    owner = connection;
    target = key;
    if (!active && document.activeElement === refresh) all.focus({ preventScroll: true });
    refresh.disabled = !active;
    refresh.hidden = !active;
    clear(!supported ? unavailable : selection && !id ? t("此实例不支持官方配额。", "Official quotas are unavailable for this provider.")
      : !id && !handoff ? t("同步会话后显示当前实例配额。", "Sync a conversation to see its quota.") : "");
    if (handoff) host.append(element("p", t("交接投递未确认，暂不显示配额。", "Handoff unconfirmed. Quota is hidden until verified."), "usage-warning"));
    if (connection.status !== "connected") return;
    const ack = connection.negotiated;
    if (!active) return;
    const current = () => owner === connection && connection === session.connection && target === key && visible()
      && syncedSelection(session)?.provider === id && syncedSelection(session)?.driver === driver;
    watcher = subscribe(ack, id, driver, { current, render });
    void watcher.refresh();
  }
  const observer = new MutationObserver(update);
  observer.observe(settings, { attributeFilter: ["open"] });
  observer.observe(main, { attributeFilter: ["data-panel"] });
  observer.observe(overview, { attributeFilter: ["hidden"] });
  refresh.onclick = event => {
    if (event.detail <= 1 && refresh.ariaDisabled !== "true") void watcher?.refresh(true);
  };
  return { update, snapshot: update };
}

export function mountQuotas(session: ThreadSession, host: HTMLElement, owner: () => boolean,
  { refresh: forceRead = false, progress }: { refresh?: boolean; progress?: (message: string, busy: boolean) => void },
  snapshot: QuotaSnapshot) {
  const { connection } = session;
  const ack = connection.status === "connected" ? connection.negotiated : undefined;
  const settings = document.querySelector<HTMLDialogElement>("#settings-panel")!;
  const cards = new Map<string, ReturnType<typeof instance>>();
  const problem = element("div", "", "quota-content");
  let disposed = false;
  let batch: Map<string, Promise<void>> | undefined;
  let retry: number | undefined;
  let recheck = false;
  let handoff: ReturnType<typeof subscribe> | undefined;
  const current = () => !disposed && owner() && !settings.open && connection === session.connection;
  const focusTab = () => document.getElementById("quota-tab")!.focus({ preventScroll: true });

  function remove(id: string) {
    const card = cards.get(id)!;
    if (card.node.contains(document.activeElement)) focusTab();
    cards.delete(id);
    card.dispose();
  }

  function finish() {
    batch = undefined;
    for (const card of cards.values()) card.lock();
    progress?.("", false);
  }

  function releaseHandoff() {
    handoff?.dispose();
    handoff = undefined;
  }

  function pause() {
    window.clearTimeout(retry);
    retry = undefined;
    recheck = false;
    finish();
    releaseHandoff();
  }

  function dispose() {
    disposed = true;
    pause();
    document.removeEventListener("visibilitychange", visibility);
    window.removeEventListener("pagehide", pause);
    window.removeEventListener("pageshow", visibility);
    for (const id of cards.keys()) remove(id);
    if (host.contains(document.activeElement)) focusTab();
    host.replaceChildren();
  }

  function guide() {
    const manage = action("settings", t("前往提供方设置", "Open provider settings"), () => {
      document.getElementById("settings-manage")!.click();
    }, "primary");
    const card = element("section", "", "quota-card quota-guide");
    card.append(element("h3", t("尚未授权读取配额", "Quota access is off")),
      element("p", t("请为本机登录的 Codex 或 Antigravity 实例开启「用量访问」。本页可见时每 5 分钟自动检查一次。",
        "Enable Usage access for Codex or Antigravity with local sign-in. This page checks quotas every 5 minutes while visible.")), manage);
    host.replaceChildren(card);
  }

  function instance(ack: Negotiated, item: CatalogItem, revision: string) {
    const { provider_id: id, driver } = item;
    const agent = driverAgent(driver);
    const node = element("section", "", "quota-card");
    const header = element("div", "", "quota-heading");
    const identity = element("div");
    const body = element("div", "", "quota-content");
    body.setAttribute("role", "status");
    const label = item.display_name || id;
    const refresh = action("refresh", t("刷新配额 · ", "Refresh quota · ") + label, () => {
      if (!batch && refresh.ariaDisabled !== "true") void watch.refresh(true);
    }, "quiet");
    identity.append(element("strong", label), element("p", agentNames[agent] + (item.display_name ? " · " + id : "")));
    header.append(agentMark(agent), identity, refresh);
    node.append(header, body);
    host.append(node);
    let stopClock: (() => void) | undefined;
    function lock() {
      const busy = refresh.getAttribute("aria-busy") === "true";
      refresh.ariaDisabled = String(busy || !!batch);
      if (!busy) iconReason(refresh, batch ? t("正在刷新全部配额", "Refreshing all quotas") : "");
    }
    const watch = subscribe(ack, id, driver, { revision, current, render });
    function clear(message: string) {
      stopClock?.();
      if (body.contains(document.activeElement)) refresh.focus({ preventScroll: true });
      body.textContent = message;
    }
    function render(state: InspectionState<QuotaReport>) {
      if (state.status === "failed" && watch.revision && watch.revision !== revision) {
        // All cards belong to one saved revision. Withdraw it immediately,
        // even if an older batch is still waiting for another ticket.
        pause();
        for (const key of cards.keys()) remove(key);
        retainQuotas(ack, watch.revision);
        void open(false, true, revision);
        return;
      }
      const busy = state.status === "pending";
      const pending = cards.get(id)?.watch.pending;
      if (busy && pending) batch?.set(id, pending);
      loading(refresh, busy, reading);
      lock();
      clear(busy ? reading : state.status === "idle" && !document.hidden ? unsupported : "");
      if (state.status === "ready" || state.status === "failed") stopClock = readings(body, state);
      if (state.status === "failed" && retry === undefined) {
        const code = (state.error as BridgeError)?.code;
        if (code === "config_conflict" || code === "forbidden" || code === "unknown_provider") {
          // Coalesce changes discovered by several cards into one catalog read.
          if (batch) recheck = true;
          else void open(false, true);
        }
      }
    }
    return { node, watch, revision, driver, lock, clear, dispose() { stopClock?.(); watch.dispose(); node.remove(); } };
  }

  async function open(force = false, reconcile = false, retired?: string) {
    if (batch || !current() || document.hidden) return;
    window.clearTimeout(retry);
    retry = undefined;
    if (problem.contains(document.activeElement) || !cards.size && host.contains(document.activeElement)) focusTab();
    problem.remove();
    if (!ack || !permittedInspection(ack, "quota")) {
      if (ack) clearInspections(ack, undefined, "quota");
      for (const id of cards.keys()) remove(id);
      host.textContent = unavailable;
      return;
    }
    // Account for reads already underway even if they finish before the
    // catalog arrives. The batch must not submit those cards a second time.
    const reads = new Map<string, Promise<void>>();
    batch = reads;
    for (const [id, { watch, lock }] of cards) {
      lock();
      if (watch.pending) reads.set(id, watch.pending);
    }
    const live = () => current() && !document.hidden && batch === reads;
    const checking = t("正在核对用量访问…", "Checking usage access…");
    progress?.(checking, true);
    if (!cards.size) host.textContent = checking;
    try {
      const saved = await config_get({ params: {} });
      if (!live()) return;
      if (saved.state === "missing") {
        clearInspections(ack, undefined, "quota");
        for (const id of cards.keys()) remove(id);
        return guide();
      }
      if (saved.state !== "editable" || !saved.saved_revision) throw { code: "config_invalid", failure: saved.failure };
      if (saved.saved_revision === retired) throw { code: "config_conflict" };
      retainQuotas(ack, saved.saved_revision);
      for (const [id, card] of cards) {
        if (card.revision === saved.saved_revision) continue;
        remove(id);
        reads.delete(id);
      }
      const catalog = await readCatalog("saved", live);
      if (!live() || !catalog) return;
      if (saved.main !== undefined && saved.main !== catalog.main) throw { code: "config_conflict" };
      const items = new Map(catalog.items.filter(item => quotaDriver(item.driver) && permitted(item))
        .map(item => [item.provider_id, item]));
      retainQuotas(ack, saved.saved_revision, items);
      for (const [id, card] of cards) {
        if (items.get(id)?.driver !== card.driver) {
          remove(id);
          reads.delete(id);
        }
      }
      if (!items.size) return guide();
      if (!cards.size) host.replaceChildren();
      for (const [id, item] of items) {
        // A directory reconciliation only starts new or replaced watches.
        // Unchanged cards keep their own deadlines, including a terminal denial.
        if (reconcile && cards.has(id)) continue;
        if (!cards.has(id)) cards.set(id, instance(ack, item, saved.saved_revision));
        if (!reads.has(id)) reads.set(id, cards.get(id)!.watch.refresh(force));
      }
      releaseHandoff();
      if (!reads.size) return;
      let done = 0;
      const count = () => progress?.(t(`正在读取配额… ${done}/${reads.size}`, `Reading quotas… ${done}/${reads.size}`), true);
      count();
      await Promise.all([...reads.values()].map(async read => {
        await read;
        if (live()) { done++; count(); }
      }));
    } catch (error) {
      if (!live()) return;
      recheck = false;
      const due = inspectionExpiry({ status: "failed", at: Date.now(), error });
      if (!Number.isFinite(due)) {
        clearInspections(ack, undefined, "quota");
        for (const id of cards.keys()) remove(id);
      } else {
        // Hide unverified samples. Each in-flight read still verifies its own
        // saved declaration and access before it can publish a result.
        for (const card of cards.values()) if (!card.watch.pending) {
          card.clear(t("尚未核实用量访问。", "Usage access has not been verified."));
        }
        retry = window.setTimeout(() => void open(), Math.max(0, due - Date.now()));
      }
      if (!cards.size) host.replaceChildren();
      showError(problem, error);
      host.prepend(problem);
    } finally {
      if (batch === reads) {
        finish();
        if (retry === undefined) releaseHandoff();
        if (recheck) {
          recheck = false;
          if (!reconcile) void open(false, true);
        }
      }
    }
  }

  function visibility() {
    if (document.hidden) pause();
    else void open();
  }

  // Retain just the existing request while the directory is being checked.
  // No session or selected provider is needed to open or refresh this page.
  const selection = syncedSelection(session);
  if (ack && selection && current() && !document.hidden && watches.get(ack)?.get(selection.provider)?.watch.pending) {
    handoff = subscribe(ack, selection.provider, selection.driver, { current,
      render(state) { if (state.status !== "pending") releaseHandoff(); },
    });
  }
  snapshot();
  document.addEventListener("visibilitychange", visibility);
  window.addEventListener("pagehide", pause);
  window.addEventListener("pageshow", visibility);
  void open(forceRead);
  return Object.assign(dispose, { refresh: () => open(true) });
}
