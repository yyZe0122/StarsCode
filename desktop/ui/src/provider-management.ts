import { agentMark, driverAgent } from "./agent-mark";
import { config_get, official_account_read, official_cli_check } from "./bridge";
import { inspectionLifetime, inspectionSlot, localProduct } from "./discovery-cache";
import { failureOf } from "./failure";
import { t } from "./i18n";
import { versionResult } from "./inspection-updates";
import { inspectionProblem } from "./provider-inspection";
import { checking, failed, rejected, unchecked, unsupported, verificationFailure, type ProviderConsole } from "./provider-console";
import { previewUpdates } from "./provider-updates";
import type { createSettingsDirectory } from "./settings-directory";
import { element } from "./turn";
import type { Failure, Negotiated, OfficialAccountReport, OfficialCLICheckReport, OfficialCLIUpdateReport, ProviderView } from "./types";

type Snapshot = {
  at: number;
  cli?: OfficialCLICheckReport;
  account?: OfficialAccountReport;
  cliError?: string | Failure;
  accountError?: string | Failure;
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
const accountProduct = (product?: string) => product === "codex" || product === "claude";
const supportsAccount = (provider: ProviderView) => provider.enabled !== false
  && accountProduct(localProduct(provider.driver, provider.auth_mode));

export function actionIcon(icon: string, title: string, danger = false) {
  const button = element("button", icon, (danger ? "danger-outline" : "quiet") + " mini-action");
  button.title = title;
  button.type = "button";
  button.setAttribute("aria-label", title);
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
  const updateAll = document.getElementById("provider-update-all") as HTMLButtonElement;
  checkAll.title = t("强制检查已启用官方程序、上游版本与脱敏账户", "Refresh enabled official programs, upstream versions and masked accounts");
  updateAll.title = t("预览共享安装及目标版本", "Preview shared installations and target versions");
  const number = element("small");
  const refresh = actionIcon("↻", t("重新检查版本和账户", "Refresh version and account"));
  const upgrade = element("button", t("预览更新", "Preview update"), "quiet provider-install");
  upgrade.type = "button";
  const account = element("small", "", "provider-identity");
  const versionDetails = element("details", "", "provider-version");
  const snapshots = new Map<string, Snapshot>();
  const queue = new Set<string>();
  let owner: Negotiated | undefined;
  let revision = "";
  let selected: Selected | undefined;
  let current: (() => boolean) | undefined;
  let pending: { id: string; controller: AbortController } | undefined;
  let stopPreview: (() => void) | undefined;
  let clock: number | undefined;
  const has = (key: Negotiated["capabilities"][number]) => !!owner?.capabilities.includes(key);
  const accountAllowed = () => has("profiles") && has("inspection");
  const canPreview = () => has("profiles") && has("inspection");
  const busy = (id: string) => pending?.id === id && !pending.controller.signal.aborted || queue.has(id);
  const official = (provider: ProviderView) => !!provider.driver && (provider.driver !== "acp" || provider.acp_profile === "kimi-code");
  const targetVersion = (item?: Snapshot) => canPreview() && item?.cli?.update_available ? version(item.cli.upstream.version) : "";

  function timestamp() {
    window.clearTimeout(clock);
    const ids = directory.official() ?? [];
    const active = ids.some(busy);
    const at = Math.max(0, ...ids.map(id => snapshots.get(id)?.at ?? 0));
    const minutes = Math.floor((Date.now() - at) / 60_000);
    checked.textContent = active ? t("检查中…", "Checking…") : !at ? t("立即检查", "Check now")
      : minutes < 1 ? t("刚刚检查", "Checked just now") : t(`检查于 ${minutes} 分钟前`, `Checked ${minutes} min ago`);
    checkAll.setAttribute("aria-busy", String(active));
    checkAll.disabled = !ids.length || !current?.() || !has("inspection") && !accountAllowed();
    updateAll.hidden = !canPreview() || !ids.length;
    updateAll.disabled = !current?.();
    // Only repaint elapsed time. Expiry never starts a network request.
    if (at && current?.()) clock = window.setTimeout(timestamp, 60_000);
  }

  function render(id: string) {
    const item = snapshots.get(id);
    const cli = item?.cli;
    const next = targetVersion(item);
    const local = version(cli?.local.version);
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
    refresh.disabled = !current?.() || busy(id);
    refresh.setAttribute("aria-busy", String(busy(id)));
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
        : state === "unsafe" ? t("位置不安全", "Unsafe") : t("未知", "Unknown");
      const tone = blocked ? "warn" : state === "missing" || state === "unsafe" ? "error"
        : cli.compatibility === "verified" ? "ok" : "muted";
      ui.status("program", text, tone, cli.checked_at);
      versionDetails.append(element("summary", t("版本与兼容性", "Version and compatibility")), versionResult(cli));
    } else if (item?.cliError) ui.status("program", failed, "error");
    else if (!has("inspection")) ui.status("program", unsupported);
    else ui.status("program", busy(id) ? checking : unchecked, busy(id) ? "running" : "muted");
    if (identityReport) {
      const state = identityReport.state;
      ui.status("account", state === "unsupported" ? unsupported : accountStates[state],
        state === "ok" ? "ok" : identityReport.failure ? "error" : state === "signed_out" ? "warn" : "muted", identityReport.checked_at);
    } else if (item?.accountError) ui.status("account", failed, "error");
    else if (!withAccount) ui.status("account", unsupported);
    else ui.status("account", busy(id) ? checking : unchecked, busy(id) ? "running" : "muted");
    const cliFailure = cli?.failure ?? item?.cliError;
    const accountFailure = identityReport?.failure ?? item?.accountError;
    ui.issue("cli", cliFailure, blocked || typeof cliFailure === "object" && verificationFailure(cliFailure),
      cli?.local.sha256 === "mismatch" ? "unverified" : "incompatible");
    ui.issue("account", accountFailure, typeof accountFailure === "object" && verificationFailure(accountFailure));
  }

  // One ticket at a time, including cancellation settlement. This leaves
  // three Core inspection slots for user-triggered discovery and diagnostics.
  async function drain() {
    if (pending) return;
    while (owner && current?.() && queue.size) {
      const id = queue.values().next().value!;
      queue.delete(id);
      const controller = new AbortController();
      pending = { id, controller };
      const ack = owner;
      const params = { provider_id: id, expected_revision: revision };
      const live = () => !controller.signal.aborted && !!current?.() && owner === ack && revision === params.expected_revision;
      const call = { ack, signal: controller.signal, current: live };
      const item: Snapshot = { at: 0 };
      try {
        if (has("inspection")) {
          try { item.cli = await inspectionSlot(id, () => official_cli_check({ ...call, params: { ...params, check_upstream: true } })); }
          catch (error) { item.cliError = failureOf(error) ?? inspectionProblem(error); }
          if (live()) { snapshots.set(id, item); render(id); }
        }
        if (live() && accountAllowed() && (!item.cli || accountProduct(item.cli.product))) {
          try {
            // Directory badges only carry IDs. Check the saved login scope
            // before requesting an account for an unselected instance.
            let provider = selected?.provider.id === id ? selected.provider : undefined;
            if (!provider) {
              const saved = await config_get({ params: { provider_id: id } });
              if (saved.state !== "editable" || saved.saved_revision !== params.expected_revision || saved.provider?.id !== id) {
                throw { code: "config_conflict" };
              }
              provider = saved.provider;
            }
            if (live() && supportsAccount(provider)) {
              item.account = await inspectionSlot(id, () => official_account_read({ ...call, params }));
            }
          } catch (error) { item.accountError = failureOf(error) ?? inspectionProblem(error); }
        }
      } finally {
        pending = undefined;
        if (live()) {
          item.at = Date.now();
          snapshots.set(id, item);
          render(id);
          timestamp();
        }
      }
    }
  }

  function inspect(force = false, only?: string) {
    if (!current?.()) return;
    const available = directory.official();
    const ids = available ?? (selected && official(selected.provider)
      && selected.provider.enabled !== false ? [selected.provider.id] : []);
    for (const id of ids) {
      if (only && only !== id) continue;
      const snapshot = snapshots.get(id);
      if (!has("inspection") && !accountAllowed()) break;
      const failure = snapshot && (snapshot.cliError || snapshot.accountError || snapshot.cli?.failure || snapshot.account?.failure
        || snapshot.cli?.local.state === "unknown" || snapshot.cli?.upstream.state === "unknown" || snapshot.account?.state === "unknown");
      if (busy(id) || !force && snapshot && Date.now() - snapshot.at < inspectionLifetime(!!failure)) {
        render(id);
        continue;
      }
      snapshots.delete(id);
      queue.add(id);
      render(id);
    }
    timestamp();
    void drain();
  }

  function dispose() {
    window.clearTimeout(clock);
    stopPreview?.();
    stopPreview = undefined;
    current = undefined;
    selected = undefined;
    pending?.controller.abort();
    queue.clear();
    root.hidden = checkAll.disabled = updateAll.disabled = true;
    root.replaceChildren();
    versionDetails.remove();
  }

  function invalidate() {
    if (!current && !snapshots.size) return;
    queue.clear();
    pending?.controller.abort();
    window.clearTimeout(clock);
    snapshots.clear();
    directory.clearVersions();
    current = undefined;
    checkAll.disabled = updateAll.disabled = true;
    if (selected) render(selected.provider.id);
    checked.textContent = t("需检查", "Check required");
    checkAll.setAttribute("aria-busy", "false");
  }

  function clear() {
    dispose();
    owner = undefined;
    snapshots.clear();
    directory.clearVersions();
    checked.textContent = t("立即检查", "Check now");
  }

  function preview(id?: string) {
    if (!current?.() || !owner || !canPreview()) return;
    const live = current;
    stopPreview = previewUpdates(owner, revision, id, live, (report: OfficialCLIUpdateReport, receipt: boolean) => {
      if (!receipt || !live()) return;
      for (const item of report.items) for (const key of item.provider_ids) {
        if (item.state === "skipped") continue;
        if (pending?.id === key) pending.controller.abort();
        queue.delete(key);
        snapshots.delete(key);
        render(key);
      }
      timestamp();
    });
  }
  checkAll.onclick = event => { if (event.isTrusted && event.detail <= 1) inspect(true); };
  updateAll.onclick = event => { if (event.isTrusted && event.detail <= 1) preview(); };
  refresh.onclick = event => { if (event.isTrusted && event.detail <= 1 && selected) inspect(true, selected.provider.id); };
  upgrade.onclick = event => { if (event.isTrusted && event.detail <= 1 && selected) preview(selected.provider.id); };

  function show(ack: Negotiated, expected_revision: string, live: () => boolean, target?: Selected) {
    if (owner !== ack || revision !== expected_revision) clear();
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
