import { iconButton, iconReason, starIcon } from "./star-icons";
import { clearInspections, displayReport, permittedInspection, supportsInspection } from "./discovery-cache";
import { watchInspection } from "./foreground-inspections";
import { intervals, observeRefreshPreference, refreshMinutes, refreshProviders, setRefreshMinutes } from "./provider-refresh";
import { inspectionFailure, inspectionFields, inspectionIDs } from "./failure";
import { t } from "./i18n";
import { versionResult } from "./inspection-updates";
import { inspectionProblem } from "./provider-inspection";
import { checking, failed, rejected, unchecked, unsupported, verificationFailure, type ProviderConsole } from "./provider-console";
import { previewUpdates } from "./provider-updates";
import type { createSettingsDirectory } from "./settings-directory";
import { element } from "./turn";
import type { Negotiated, OfficialAccountReport, OfficialCLICheckReport, OfficialCLIUpdateReport, ProviderView } from "./types";

function problem(error: unknown, ids = inspectionIDs(error)) {
  return { cause: inspectionFailure(error) ?? inspectionProblem(error), ids };
}

type Snapshot = {
  checkingCLI?: boolean;
  checkingAccount?: boolean;
  cli?: OfficialCLICheckReport;
  account?: OfficialAccountReport;
  cliError?: ReturnType<typeof problem>;
  accountError?: ReturnType<typeof problem>;
};
type Directory = ReturnType<typeof createSettingsDirectory>;
type Selected = {
  provider: ProviderView;
  version?: (report?: OfficialCLICheckReport, account?: OfficialAccountReport) => void;
  remove: HTMLButtonElement;
  reset: HTMLButtonElement;
  ui: ProviderConsole;
};
const accountStates = {
  ok: t("已认证", "Authenticated"), unknown: t("身份未知", "Unknown identity"),
  unsupported: t("不支持账户查询", "Account unavailable"), signed_out: t("未登录", "Signed out"),
};
const version = (value?: string) => value ? "v" + value.replace(/^v/i, "") : "";
const supportsAccount = (provider: ProviderView) => supportsInspection(provider, "account");

export function actionIcon(icon: "refresh" | "trash" | "undo", title: string, danger = false) {
  const button = iconButton(element("button", "", (danger ? "danger-outline" : "quiet") + " mini-action"), icon, title);
  button.type = "button";
  return button;
}

function identity(account?: OfficialAccountReport, detailed = false) {
  if (!account) return "";
  return [accountStates[account.state], detailed && account.masked_email, account.plan !== "unknown" && account.plan]
    .filter(Boolean).join(" · ");
}

export function createProviderManagement(directory: Directory) {
  const root = document.getElementById("provider-management")!;
  const checked = document.getElementById("provider-checked")!;
  const checkAll = document.getElementById("provider-check-all") as HTMLButtonElement;
  checked.setAttribute("role", "status");
  const updateAll = document.getElementById("provider-update-all") as HTMLButtonElement;
  checkAll.title = t("刷新本机目录及获准的模型、官方版本、脱敏账户和配额。自定义连接须先逐个开启。",
    "Refresh local catalogs, models, official versions, masked accounts and quotas. Enable custom connections individually first.");
  checkAll.prepend(starIcon("refresh"));
  const interval = element("label", t("定时刷新", "Refresh interval"), "provider-refresh-interval");
  const frequency = element("select");
  for (const value of intervals) frequency.add(new Option(value ? t(`${value} 分钟`, `${value} min`) : t("关闭", "Off"), String(value)));
  interval.append(frequency);
  interval.title = t("启动时仍会刷新获准的连接。关闭定时刷新不会影响发送前的强度核实。",
    "Approved connections still refresh on startup. Turning the timer off keeps pre-send effort checks enabled.");
  const note = element("small", "", "provider-refresh-note");
  note.setAttribute("role", "status");
  checkAll.before(interval);
  checkAll.after(note);
  const unsaved = t("刷新间隔仅在本窗口生效，未能保存本机偏好。", "Refresh interval changed for this window only. Couldn’t save the local preference.");
  // The toolbar is created once for the window and shared by all panels.
  observeRefreshPreference(() => {
    const minutes = refreshMinutes();
    frequency.disabled = minutes === undefined;
    frequency.value = String(minutes ?? 0);
    if (note.textContent === unsaved) note.textContent = "";
  });
  frequency.onchange = () => {
    note.textContent = setRefreshMinutes(Number(frequency.value)) ? "" : unsaved;
  };
  updateAll.title = t("预览共享安装及目标版本", "Preview shared installations and target versions");
  const number = element("small");
  const refresh = actionIcon("refresh", t("重新检查版本和账户", "Refresh version and account"));
  const upgrade = element("button", t("预览更新", "Preview update"), "quiet provider-install");
  upgrade.type = "button";
  const account = element("small", "", "provider-identity");
  const versionDetails = element("details", "", "provider-version");
  const secondary = element("div", "", "line provider-secondary");
  secondary.setAttribute("role", "group");
  secondary.setAttribute("aria-label", t("实例操作", "Instance actions"));
  const snapshots = new Map<string, Snapshot>();
  const watches = new Map<string, { cli: ReturnType<typeof watchInspection>; account?: ReturnType<typeof watchInspection> }>();
  let owner: Negotiated | undefined;
  let revision = "";
  let selected: Selected | undefined;
  let current: (() => boolean) | undefined;
  let stopPreview: (() => void) | undefined;
  let batch: Promise<unknown> | undefined;
  const has = (key: Negotiated["capabilities"][number]) => !!owner?.capabilities.includes(key);
  const accountAllowed = () => has("profiles") && has("inspection");
  const canPreview = () => has("profiles") && has("inspection");
  const busy = (id: string) => !!(snapshots.get(id)?.checkingCLI || snapshots.get(id)?.checkingAccount);
  const official = (provider: ProviderView) => !!provider.driver && (provider.driver !== "acp" || provider.acp_profile === "kimi-code");
  const targetVersion = (item?: Snapshot) => canPreview() && item?.cli?.update_available ? version(item.cli.upstream.version) : "";

  function lockRefresh(id: string) {
    const pending = busy(id);
    refresh.disabled = !current?.();
    refresh.ariaDisabled = String(pending || !!batch);
    refresh.setAttribute("aria-busy", String(pending));
    iconReason(refresh, pending || batch ? t("正在检查", "Checking") : refresh.disabled ? t("请先核实配置", "Verify settings first") : "");
  }

  function updateActions() {
    const ids = directory.official() ?? [];
    if (selected) lockRefresh(selected.provider.id);
    checked.textContent = batch ? t("正在刷新…", "Refreshing…") : t("刷新全部", "Refresh all");
    checkAll.setAttribute("aria-busy", String(!!batch));
    checkAll.ariaDisabled = String(!!batch);
    checkAll.disabled = !current?.() || !has("profiles");
    updateAll.hidden = !canPreview() || !ids.length;
    updateAll.disabled = !current?.();
  }

  function render(id: string) {
    const item = snapshots.get(id);
    const cli = item?.cli;
    const next = targetVersion(item);
    const local = cli?.local.sha256 === "match" ? version(cli.local.version) : "";
    directory.version(id, { version: local, upgrade: next, account: identity(item?.account), busy: busy(id) });
    if (!selected || id !== selected.provider.id) return;
    const { provider } = selected;
    const enabled = provider.enabled !== false;
    const supported = official(provider) && enabled;
    selected.version?.(supported ? cli : undefined, supported ? item?.account : undefined);
    number.textContent = supported ? local : "";
    upgrade.hidden = !supported || !next;
    upgrade.title = t("预览更新至 ", "Preview update to ") + next;
    const withAccount = accountAllowed() && supportsAccount(provider);
    refresh.hidden = !supported || !has("inspection") && !withAccount;
    refresh.title = withAccount ? t("重新检查版本和账户", "Refresh version and account") : t("重新检查版本", "Refresh version");
    refresh.setAttribute("aria-label", refresh.title);
    lockRefresh(id);
    const { ui } = selected;
    ui.actions.hidden = !current?.() || !enabled;
    const identityReport = item?.account;
    account.textContent = enabled && identityReport ? [identityReport.masked_email,
      identityReport.plan !== "unknown" && identityReport.plan].filter(Boolean).join(" · ") : "";
    versionDetails.hidden = !supported || !cli;
    versionDetails.replaceChildren();
    if (!current?.()) return;
    if (!enabled || !official(provider)) {
      if (!enabled) ui.status("program", t("已停用", "Disabled"));
      return;
    }
    const blocked = cli?.compatibility === "unverified" || cli?.local.sha256 === "mismatch"
      || verificationFailure(cli?.failure);
    if (cli) {
      const names = { verified: t("已校验", "Verified"), unverified: rejected, unknown: t("未知", "Unknown") };
      const state = cli.local.state;
      const text = blocked ? rejected : state === "detected" ? names[cli.compatibility]
        : state === "unsupported" ? unsupported : state === "missing" ? t("未找到", "Missing")
        : state === "unsafe" ? t("文件或路径被拒绝", "File or path rejected") : t("未知", "Unknown");
      const tone = blocked ? "warn" : state === "missing" || state === "unsafe" ? "error"
        : cli.compatibility === "verified" ? "ok" : "muted";
      ui.status("program", item?.cliError ? text + t(" · 刷新失败", " · Refresh failed") : text,
        item?.cliError ? "warn" : tone, cli.checked_at);
      versionDetails.append(element("summary", t("版本与兼容性", "Version and compatibility")), versionResult(cli));
    } else if (item?.cliError) ui.status("program", failed, "error");
    else if (!has("inspection")) ui.status("program", unsupported);
    else ui.status("program", item?.checkingCLI ? checking : unchecked, item?.checkingCLI ? "running" : "muted");
    if (identityReport) {
      const state = identityReport.state;
      ui.status("account", item?.accountError ? t("上次账户 · 刷新失败", "Previous account · Refresh failed")
        : state === "unsupported" ? unsupported : accountStates[state],
        item?.accountError ? "warn" : state === "ok" ? "ok" : identityReport.failure ? "error" : state === "signed_out" ? "warn" : "muted", identityReport.checked_at);
    } else if (item?.accountError) ui.status("account", failed, "error");
    else if (!withAccount) ui.status("account", unsupported);
    else ui.status("account", item?.checkingAccount ? checking : unchecked, item?.checkingAccount ? "running" : "muted");
    const cliFailure = inspectionFailure(cli) ?? item?.cliError?.cause;
    const accountFailure = inspectionFailure(identityReport) ?? item?.accountError?.cause;
    const packageOnly = cli?.local.state === "detected" && cli.local.sha256 === "not_applicable";
    ui.issue("cli", cliFailure, blocked || typeof cliFailure === "object" && verificationFailure(cliFailure),
      cli?.local.sha256 === "mismatch" ? "unverified" : packageOnly ? "package" : "incompatible", item?.cliError?.ids);
    ui.issue("account", accountFailure, typeof accountFailure === "object" && verificationFailure(accountFailure), undefined, item?.accountError?.ids);
  }

  function observe(ack: Negotiated, id: string, live: () => boolean) {
    const target = { ack, id, revision, current: () => current === live && live() && owner === ack };
    const item: Snapshot = {};
    snapshots.set(id, item);
    const cli = watchInspection(target, "cli", state => {
      item.checkingCLI = state.status === "pending";
      delete item.cli;
      delete item.cliError;
      const displayed = displayReport(state);
      if (displayed) item.cli = displayed;
      if (state.status === "failed") item.cliError = problem(state.error, inspectionFields(state.error));
      render(id);
    });
    if (!accountAllowed() || selected?.provider.id === id && !supportsAccount(selected.provider)) return { cli };
    const account = watchInspection(target, "account", state => {
      item.checkingAccount = state.status === "pending";
      delete item.account;
      delete item.accountError;
      const displayed = displayReport(state);
      if (displayed) item.account = displayed;
      if (state.status === "failed") item.accountError = problem(state.error);
      render(id);
    });
    return { cli, account };
  }

  function inspect() {
    updateActions();
    if (!owner || !current?.() || !permittedInspection(owner, "cli")) return;
    const ids = new Set(directory.official());
    if (selected && supportsInspection(selected.provider, "cli")) ids.add(selected.provider.id);
    for (const id of ids) {
      if (watches.has(id)) continue;
      const watch = observe(owner, id, current);
      watches.set(id, watch);
      void watch.cli.refresh();
      void watch.account?.refresh();
    }
  }

  async function refreshAll() {
    if (!owner || !current?.() || batch) return;
    const work = refreshProviders(owner, true);
    batch = work;
    updateActions();
    note.textContent = "";
    try {
      const { checked, failed } = await work;
      if (batch === work) note.textContent = failed
        ? t(`有 ${failed} 项刷新失败，请在对应连接中核对。`, `${failed} checks failed. Review the affected connections.`)
        : t(`目录已刷新，完成 ${checked} 项检查。`, `Catalog refreshed. ${checked} checks completed.`);
    } catch (error) {
      if (batch === work) note.textContent = inspectionProblem(error);
    } finally {
      if (batch === work) {
        batch = undefined;
        updateActions();
      }
    }
  }

  function stop() {
    batch = undefined;
    for (const { cli, account } of watches.values()) {
      cli.dispose();
      account?.dispose();
    }
    watches.clear();
    snapshots.clear();
    directory.clearVersions();
    note.textContent = "";
  }

  function dispose() {
    stop();
    stopPreview?.();
    stopPreview = undefined;
    current = undefined;
    selected = undefined;
    updateActions();
    root.hidden = checkAll.disabled = updateAll.disabled = true;
    root.replaceChildren();
    versionDetails.remove();
    secondary.remove();
    refresh.remove();
  }

  function invalidate() {
    if (!current && !snapshots.size) return;
    stop();
    current = undefined;
    checkAll.disabled = updateAll.disabled = true;
    if (selected) render(selected.provider.id);
    checked.textContent = t("刷新全部", "Refresh all");
    checkAll.setAttribute("aria-busy", "false");
  }

  function clear() {
    dispose();
    owner = undefined;
    checked.textContent = t("刷新全部", "Refresh all");
  }

  function preview(id?: string) {
    if (!current?.() || !owner || !canPreview()) return;
    const live = current;
    stopPreview = previewUpdates(owner, revision, id, live, (report: OfficialCLIUpdateReport, receipt: boolean) => {
      if (!receipt || !live()) return;
      for (const item of report.items) for (const key of item.provider_ids) {
        if (item.state === "skipped") continue;
        clearInspections(owner!, key);
      }
      updateActions();
    });
  }
  checkAll.onclick = event => { if (event.isTrusted && event.detail <= 1) void refreshAll(); };
  updateAll.onclick = event => { if (event.isTrusted && event.detail <= 1) preview(); };
  refresh.onclick = event => {
    if (!event.isTrusted || event.detail > 1 || !selected || batch || busy(selected.provider.id)) return;
    const watch = watches.get(selected.provider.id);
    void watch?.cli.refresh(true);
    void watch?.account?.refresh(true);
  };
  upgrade.onclick = event => { if (event.isTrusted && event.detail <= 1 && selected) preview(selected.provider.id); };

  function show(ack: Negotiated, expected_revision: string, live: () => boolean, target?: Selected) {
    if (current || owner !== ack || revision !== expected_revision) clear();
    owner = ack;
    revision = expected_revision;
    current = live;
    selected = target;
    root.hidden = true;
    root.replaceChildren();
    versionDetails.remove();
    if (target) {
      const { provider, remove, reset, ui } = target;
      ui.saved();
      const endpoint = element("bdi", provider.options ? provider.options.baseURL || t("地址已脱敏", "Redacted URL")
        : provider.executable || t("默认路径", "Default path"), "sc-data provider-endpoint");
      endpoint.dir = "ltr";
      ui.heading.append(ui.actions, refresh);
      secondary.replaceChildren(endpoint, account, number, upgrade, reset, remove);
      ui.advanced.append(secondary, versionDetails);
      render(provider.id);
    }
    inspect();
  }
  return { show, dispose, clear, preview, inspect, invalidate };
}
