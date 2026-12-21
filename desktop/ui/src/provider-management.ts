import { agentMark, driverAgent } from "./agent-mark";
import { iconButton, iconReason, starIcon } from "./star-icons";
import { clearInspections, permittedInspection, supportsInspection } from "./discovery-cache";
import { watchInspection } from "./foreground-inspections";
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
  at: number;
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
  checkAll.title = t("强制检查已启用官方程序、上游版本与脱敏账户", "Refresh enabled official programs, upstream versions and masked accounts");
  checkAll.prepend(starIcon("refresh"));
  updateAll.title = t("预览共享安装及目标版本", "Preview shared installations and target versions");
  const number = element("small");
  const refresh = actionIcon("refresh", t("重新检查版本和账户", "Refresh version and account"));
  const upgrade = element("button", t("预览更新", "Preview update"), "quiet provider-install");
  upgrade.type = "button";
  const account = element("small", "", "provider-identity");
  const versionDetails = element("details", "", "provider-version");
  const snapshots = new Map<string, Snapshot>();
  const watches = new Map<string, { cli: ReturnType<typeof watchInspection>; account?: ReturnType<typeof watchInspection> }>();
  let owner: Negotiated | undefined;
  let revision = "";
  let selected: Selected | undefined;
  let current: (() => boolean) | undefined;
  let stopPreview: (() => void) | undefined;
  let clock: number | undefined;
  let batch: { total: number; done: number } | undefined;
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

  function timestamp() {
    window.clearTimeout(clock);
    const ids = directory.official() ?? [];
    if (document.hidden) batch = undefined;
    if (selected) lockRefresh(selected.provider.id);
    const active = !!batch || ids.some(busy);
    const at = Math.max(0, ...ids.map(id => snapshots.get(id)?.at ?? 0));
    const minutes = Math.floor((Date.now() - at) / 60_000);
    checked.textContent = batch ? t(`检查中… ${batch.done}/${batch.total}`, `Checking… ${batch.done}/${batch.total}`)
      : active ? t("检查中…", "Checking…") : !at ? t("立即检查", "Check now")
      : minutes < 1 ? t("刚刚检查", "Checked just now") : t(`检查于 ${minutes} 分钟前`, `Checked ${minutes} min ago`);
    checkAll.setAttribute("aria-busy", String(active));
    checkAll.ariaDisabled = String(!!batch);
    checkAll.disabled = !ids.length || !current?.() || !has("inspection") && !accountAllowed();
    updateAll.hidden = !canPreview() || !ids.length;
    updateAll.disabled = !current?.();
    // Only repaint elapsed time. Expiry never starts a network request.
    if (at && current?.() && !document.hidden) clock = window.setTimeout(timestamp, 60_000);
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
      ui.status("program", text, tone, cli.checked_at);
      versionDetails.append(element("summary", t("版本与兼容性", "Version and compatibility")), versionResult(cli));
    } else if (item?.cliError) ui.status("program", failed, "error");
    else if (!has("inspection")) ui.status("program", unsupported);
    else ui.status("program", item?.checkingCLI ? checking : unchecked, item?.checkingCLI ? "running" : "muted");
    if (identityReport) {
      const state = identityReport.state;
      ui.status("account", state === "unsupported" ? unsupported : accountStates[state],
        state === "ok" ? "ok" : identityReport.failure ? "error" : state === "signed_out" ? "warn" : "muted", identityReport.checked_at);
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
    const automatic = selected?.provider.id === id;
    const target = { ack, id, revision, current: () => current === live && live() && owner === ack };
    const item: Snapshot = { at: 0 };
    snapshots.set(id, item);
    const show = (at?: number) => {
      if (at) item.at = at;
      render(id);
      timestamp();
    };
    const cli = watchInspection(target, "cli", state => {
      item.checkingCLI = state.status === "pending";
      delete item.cli;
      delete item.cliError;
      if (state.status === "ready") item.cli = state.report;
      if (state.status === "failed") item.cliError = problem(state.error, inspectionFields(state.error));
      show("at" in state ? state.at : undefined);
    }, automatic);
    // For an explicit batch the local declaration is checked separately
    // for each ID. Only supported local logins can get an account ticket.
    if (!accountAllowed() || automatic && !supportsAccount(selected!.provider)) return { cli };
    const account = watchInspection(target, "account", state => {
      item.checkingAccount = state.status === "pending";
      delete item.account;
      delete item.accountError;
      if (state.status === "ready") item.account = state.report;
      if (state.status === "failed") item.accountError = problem(state.error);
      show("at" in state ? state.at : undefined);
    }, automatic);
    return { cli, account };
  }

  function inspect(force = false, only?: string) {
    timestamp();
    if (!owner || !current?.() || force && (document.hidden || batch) || !permittedInspection(owner, "cli")) return;
    const provider = selected?.provider;
    const active = provider && supportsInspection(provider, "cli") ? [provider.id] : [];
    const ids = force && !only ? directory.official() ?? active : active;
    const group = force && !only && ids.length ? { total: ids.length, done: 0 } : undefined;
    if (group) {
      batch = group;
      timestamp();
    }
    for (const id of ids) {
      if (only && only !== id) continue;
      let watch = watches.get(id);
      if (!watch) {
        watch = observe(owner, id, current);
        watches.set(id, watch);
      } else if (!force) continue;
      const pending = busy(id) ? [watch.cli.pending, watch.account?.pending]
        : [watch.cli.refresh(force), watch.account?.refresh(force)];
      if (group) void Promise.all(pending).then(() => {
        if (batch !== group) return;
        if (++group.done === group.total) batch = undefined;
        timestamp();
      });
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
    window.clearTimeout(clock);
  }

  function dispose() {
    stop();
    stopPreview?.();
    stopPreview = undefined;
    current = undefined;
    selected = undefined;
    root.hidden = checkAll.disabled = updateAll.disabled = true;
    root.replaceChildren();
    versionDetails.remove();
  }

  function invalidate() {
    if (!current && !snapshots.size) return;
    stop();
    current = undefined;
    checkAll.disabled = updateAll.disabled = true;
    if (selected) render(selected.provider.id);
    checked.textContent = t("需检查", "Check required");
    checkAll.setAttribute("aria-busy", "false");
  }

  function clear() {
    dispose();
    owner = undefined;
    checked.textContent = t("立即检查", "Check now");
  }

  function preview(id?: string) {
    if (!current?.() || !owner || !canPreview()) return;
    const live = current;
    stopPreview = previewUpdates(owner, revision, id, live, (report: OfficialCLIUpdateReport, receipt: boolean) => {
      if (!receipt || !live()) return;
      for (const item of report.items) for (const key of item.provider_ids) {
        if (item.state === "skipped") continue;
        clearInspections(owner!, key, undefined, "changed");
      }
      timestamp();
    });
  }
  checkAll.onclick = event => { if (event.isTrusted && event.detail <= 1) inspect(true); };
  updateAll.onclick = event => { if (event.isTrusted && event.detail <= 1) preview(); };
  refresh.onclick = event => {
    if (event.isTrusted && event.detail <= 1 && selected && !busy(selected.provider.id)) inspect(true, selected.provider.id);
  };
  upgrade.onclick = event => { if (event.isTrusted && event.detail <= 1 && selected) preview(selected.provider.id); };

  function show(ack: Negotiated, expected_revision: string, live: () => boolean, target?: Selected) {
    if (current || owner !== ack || revision !== expected_revision) clear();
    owner = ack;
    revision = expected_revision;
    current = live;
    selected = target;
    root.hidden = !target;
    root.replaceChildren();
    versionDetails.remove();
    if (target) {
      const { provider, remove, reset, ui } = target;
      ui.saved();
      const header = element("div", "", "line provider-heading");
      const name = element("bdi", provider.display_name || provider.id);
      name.title = provider.id;
      const kind = provider.driver === "acp" ? "ACP" : provider.options ? "HTTP API" : "LOCAL CLI";
      const enabled = provider.enabled !== false;
      const badge = element("span", enabled ? t("已启用", "Enabled") : t("已停用", "Disabled"), "sc-badge sc-dot");
      badge.dataset.tone = enabled ? "ok" : "muted";
      const secondary = element("div", "", "line provider-secondary");
      secondary.setAttribute("role", "group");
      secondary.setAttribute("aria-label", t("实例操作", "Instance actions"));
      secondary.append(reset, remove);
      const endpoint = element("bdi", provider.options ? provider.options.baseURL || t("地址已脱敏", "Redacted URL")
        : provider.executable || t("默认路径", "Default path"), "sc-data provider-endpoint");
      endpoint.dir = "ltr";
      header.append(agentMark(driverAgent(provider.driver ?? "native", provider.acp_profile)), name,
        element("span", kind, "sc-badge sc-data"), badge, number, upgrade, ui.actions, refresh, secondary);
      const address = element("div", "", "line provider-address");
      address.append(endpoint, account);
      root.append(header, address);
      ui.advanced.append(versionDetails);
      render(provider.id);
    }
    inspect();
  }
  return { show, dispose, clear, preview, inspect, invalidate };
}
