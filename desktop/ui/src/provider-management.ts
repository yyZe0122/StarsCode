import { agentMark, driverAgent } from "./agent-mark";
import { official_account_read, official_cli_check } from "./bridge";
import { failureCapsule, failureOf } from "./failure";
import { t } from "./i18n";
import { versionResult } from "./inspection-updates";
import { inspectionProblem } from "./provider-inspection";
import { previewUpdates } from "./provider-updates";
import type { createSettingsDirectory } from "./settings-directory";
import { element } from "./turn";
import type { Failure, Negotiated, OfficialAccountReport, OfficialCLICheckReport, OfficialCLIUpdateReport, ProviderView } from "./types";

const lifetime = 5 * 60_000;
type Snapshot = {
  at: number;
  cli?: OfficialCLICheckReport;
  account?: OfficialAccountReport;
  errors: (string | Failure)[];
};
type Directory = ReturnType<typeof createSettingsDirectory>;
type Selected = {
  provider: ProviderView;
  version?: (report?: OfficialCLICheckReport) => void;
  remove: HTMLButtonElement;
  reset: HTMLButtonElement;
  edit?: HTMLButtonElement;
};
const accountStates = {
  ok: t("已认证", "Authenticated"), unknown: t("身份未知", "Unknown identity"),
  unsupported: t("不支持账户查询", "Account unavailable"), signed_out: t("未登录", "Signed out"),
};
const version = (value?: string) => value ? "v" + value.replace(/^v/i, "") : "";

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
  const upgrade = actionIcon("↑", t("预览更新", "Preview update"));
  const install = element("button", t("↓ 立即更新", "↓ Update now"), "quiet provider-install");
  const account = element("div", "", "line provider-identity");
  const runtime = element("div", "", "provider-runtime");
  const program = element("div", "", "provider-runtime");
  const errors = element("div", "", "provider-errors");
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
  const accountAllowed = () => has("official_local_auth") && has("official_account_read");
  const canPreview = () => has("official_local_auth") && has("official_cli_update_preview");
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
    checkAll.disabled = !ids.length || !current?.() || !has("official_cli_check") && !accountAllowed();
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
    selected.version?.(supported ? cli : undefined);
    number.textContent = supported ? local : "";
    upgrade.hidden = !supported || !next;
    upgrade.title = t("预览更新至 ", "Preview update to ") + next;
    refresh.hidden = !supported || !has("official_cli_check") && !accountAllowed();
    refresh.disabled = !current?.();
    refresh.setAttribute("aria-busy", String(busy(id)));
    const state = !enabled ? t("已停用", "Disabled") : identity(item?.account, true)
      || (busy(id) ? t("检查中…", "Checking…") : provider.options ? provider.protocol || "HTTP"
        : provider.acp_profile === "local-command" ? t("由程序管理登录", "Program-managed sign-in") : t("未核实身份", "Identity unverified"));
    account.replaceChildren(element("span", state));
    if (next && supported) account.append(install);
    runtime.hidden = !supported;
    runtime.replaceChildren(element("span", t("运行环境", "Runtime")),
      element("span", local ? t("已安装 · ", "Installed · ") + local : busy(id) ? t("检查中…", "Checking…") : t("需检查", "Check required")));
    errors.replaceChildren();
    if (!supported || !item) return;
    if (cli && (cli.compatibility !== "verified" || cli.upstream.state === "unknown")) {
      const details = element("details");
      details.append(element("summary", t("版本与兼容性诊断", "Version and compatibility details")), versionResult(cli));
      errors.append(details);
    }
    for (const issue of [cli?.failure, item.account?.failure, ...item.errors]) {
      if (issue) errors.append(typeof issue === "string" ? element("p", issue, "warning") : failureCapsule(issue, "diagnostics"));
    }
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
      const item: Snapshot = { at: 0, errors: [] };
      const record = (error: unknown) => item.errors.push(failureOf(error) ?? inspectionProblem(error));
      try {
        if (has("official_cli_check")) {
          try { item.cli = await official_cli_check({ ...call, params: { ...params, check_upstream: true } }); }
          catch (error) { record(error); }
          if (live()) { snapshots.set(id, item); render(id); }
        }
        if (live() && accountAllowed()) {
          try { item.account = await official_account_read({ ...call, params }); }
          catch (error) { record(error); }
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
    const ids = only ? [only] : available ?? (selected && official(selected.provider)
      && selected.provider.enabled !== false ? [selected.provider.id] : []);
    for (const id of ids) {
      const snapshot = snapshots.get(id);
      if (!has("official_cli_check") && !accountAllowed()) break;
      if (!force && (busy(id) || snapshot && Date.now() - snapshot.at < lifetime)) {
        render(id);
        continue;
      }
      if (force && pending?.id === id) pending.controller.abort();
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
    runtime.remove();
    program.remove();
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
  refresh.onclick = event => { if (event.isTrusted && selected) inspect(true, selected.provider.id); };
  install.onclick = upgrade.onclick = event => { if (event.isTrusted && selected) preview(selected.provider.id); };

  function show(ack: Negotiated, expected_revision: string, live: () => boolean, target?: Selected) {
    if (owner !== ack || revision !== expected_revision) clear();
    owner = ack;
    revision = expected_revision;
    current = live;
    selected = target;
    root.hidden = !target;
    root.replaceChildren();
    runtime.remove();
    if (target) {
      const { provider, remove, reset, edit } = target;
      const header = element("div", "", "line provider-heading");
      const name = element("bdi", provider.display_name || provider.id);
      name.title = provider.id;
      header.append(agentMark(driverAgent(provider.driver ?? "native", provider.acp_profile)), name, number, upgrade, refresh, reset, remove);
      root.append(header, account, errors);
      const basics = document.querySelector("#settings-editor .provider-basics")!;
      basics.after(runtime);
      if (edit) {
        program.replaceChildren(element("span", t("可执行文件路径", "Executable path")), edit);
        runtime.after(program);
      }
      render(provider.id);
    }
    inspect();
  }
  return { show, dispose, clear, preview, inspect, invalidate };
}
