import { t, locale } from "./i18n";
import { failureOf, failureSlot, programRepair } from "./failure";
import { official_models_discover } from "./bridge";
import { canDiscover, discoverSaved, localProduct, officialSlot } from "./discovery-cache";
import { officialPrograms } from "./model-presets";
import { checking, failed, offline, rejected, unsupported, verificationCause, verificationFailure, type ProviderConsole } from "./provider-console";
import { inspectionProblem } from "./provider-inspection";
import { element } from "./turn";
import type {
  Negotiated, OfficialModel, OfficialModelsDiscoverReport,
  OfficialModelsProduct, OfficialProgram, ProviderView,
} from "./types";

export { canDiscover, localProduct, officialSlot };

// A successful report replaces evidence only for the IDs being saved.
// On failure or offline edits Core keeps the surviving keys of the original.
export function discoveredEfforts(ack: Negotiated | undefined, report: OfficialModelsDiscoverReport | undefined,
  ids: string[], saved: Record<string, string[]> = {}) {
  if (!canDiscover(ack) || !ack?.capabilities.includes("core") || !report
      || report.product === "antigravity" || (report.state !== "ok" && report.state !== "empty")) return;
  const next = new Map<string, string[]>();
  for (const model of report.models) {
    if (ids.includes(model.id) && model.efforts?.length) next.set(model.id, model.efforts);
  }
  if (next.size === Object.keys(saved).length && Object.entries(saved).every(([id, levels]) => {
    const values = next.get(id);
    return values?.length === levels.length && levels.every((value, i) => value === values[i]);
  })) return;
  return Object.fromEntries(next);
}

function version(program: OfficialProgram) {
  const source = {
    path: "PATH", desktop: t("桌面版", "Desktop"), npm: "npm", standalone: t("独立安装", "Standalone"), configured: t("已保存路径", "Saved path"),
  }[program.source];
  const status = {
    verified: t("已校验", "Verified"), gui_only: t("仅图形界面", "GUI only"), unverified: t("未通过校验", "Unverified"), unsafe: t("位置不安全", "Unsafe location"),
  }[program.state];
  return [source, program.app_version, program.version && "CLI " + program.version, status].filter(Boolean).join(" · ");
}

export function officialSummary(report: OfficialModelsDiscoverReport, showVersion = true) {
  const program = report.programs.find(p => p.id === report.installation_id);
  const result = {
    ok: locale === "zh-CN"
      ? `程序返回 ${report.models.length.toLocaleString(locale)} 项，可能含缓存，不保证账号权限`
      : `Results returned · ${report.models.length.toLocaleString(locale)} (may include cached results, access not guaranteed)`,
    missing: t("未找到所选 CLI，请核对安装", "Selected CLI not found. Check the installation"),
    unverified: t("所选程序未通过校验，请核对版本",
      "The selected program failed verification. Check the version"),
    signed_out: t("请先在官方程序登录", "Sign in to the official program first"),
    blocked: t("程序或本机设置未通过检查", "The program or local settings failed validation"),
    empty: t("程序未返回模型", "The program returned no models"),
    failed: t("未能获取模型", "Couldn’t fetch models"),
  }[report.state];
  const login = report.login === "chatgpt" ? "ChatGPT" : report.login === "api_key" ? t("API 密钥", "API key") : "";
  return [showVersion && program && version(program), login, result].filter(Boolean).join(" · ");
}

interface Options {
  connection(): Negotiated | undefined;
  product(): OfficialModelsProduct | undefined;
  saved?: { provider: ProviderView; revision: string };
  program?: HTMLInputElement;
  ui?: ProviderConsole;
  models?(models: OfficialModel[], switched: boolean): void;
  check?: { stop(): void; update(selected?: boolean): Promise<void> };
}

export function officialDiscovery({ connection, product, saved, program, models, check, ui }: Options) {
  const root = element("div", "", "official-discovery");
  const label = element("label", t("安装版本", "Installed version"));
  const choices = element("select");
  label.append(choices);
  const line = element("div", "", "line");
  const status = element("p", "", "setup-hint");
  status.setAttribute("role", "status");
  const retry = element("button", t("获取模型", "Fetch models"), "quiet");
  const browse = element("button", t("查询默认程序及其他版本", "Check default and other versions"), "quiet");
  browse.title = t("列出本机安装并通过默认程序查询模型，可能联网。选择版本后才会改变草稿中的路径。",
    "Lists local installations and queries models through the default program. This may use the network. The draft path changes only after you select a version.");
  retry.type = browse.type = "button";
  line.append(status, retry, browse);
  const problem = failureSlot(program && !ui ? programRepair(program) : "diagnostics");
  root.append(label, line, problem.host);
  root.hidden = label.hidden = browse.hidden = true;
  let pending: AbortController | undefined;
  let report: OfficialModelsDiscoverReport | undefined;
  let selected: string | undefined;
  let programs: OfficialProgram[] = [];
  let attempted: Negotiated | undefined;
  const isDefault = () => {
    const driver = product();
    return !pending && !!driver && program?.value === officialPrograms[driver];
  };
  function clear(switched = false) {
    pending?.abort();
    pending = undefined;
    const hadReport = !!report;
    report = undefined;
    if (hadReport || switched) models?.([], switched);
    ui?.issue("discovery");
    ui?.status("models", offline);
    status.classList.remove("warning");
    status.textContent = "";
    problem.show();
    retry.textContent = t("获取模型", "Fetch models");
    browse.disabled = false;
    check?.stop();
  }
  function stop(switched = false) {
    clear(switched);
    attempted = undefined;
    root.hidden = label.hidden = true;
    programs = [];
    choices.replaceChildren();
  }
  function reset(keepExplicit = false) {
    stop(true);
    if (!keepExplicit) selected = undefined;
  }

  function showPrograms() {
    label.hidden = !program || !programs.length || programs.length === 1 && programs[0].source === "configured";
    if (label.hidden) return;
    const placeholder = new Option(saved && program?.value === saved.provider.executable
      ? t("沿用已保存的程序", "Keep saved program") : t("请选择已校验的 CLI", "Choose a verified CLI"), "");
    placeholder.disabled = true;
    choices.replaceChildren(placeholder);
    for (const item of programs) {
      const option = new Option(version(item), item.id);
      option.disabled = item.state !== "verified";
      if (item.executable) option.title = item.executable;
      choices.add(option);
    }
    choices.value = selected ?? "";
    if (choices.selectedIndex < 0) choices.selectedIndex = 0;
  }

  function show(result: OfficialModelsDiscoverReport, browsing: boolean) {
    // A verified installation is evidence, not a choice. Only a trusted
    // selection below may change the executable in the draft.
    if (!browsing) report = result;
    programs = result.programs;
    showPrograms();
    if (!browsing && result.state === "signed_out") retry.textContent = t("已完成登录，获取模型", "Signed in, fetch models");
    const blocked = result.state === "unverified" || verificationFailure(result.failure);
    if (ui && !browsing) {
      ui.issue("discovery", result.failure, blocked, result.state);
      const returned = result.state === "ok" || result.state === "empty";
      const count = result.models.length.toLocaleString(locale);
      const title = returned ? t(`返回 ${count} 项`, `${count} returned`) : blocked ? rejected
        : result.state === "signed_out" ? t("未登录", "Signed out") : failed;
      ui.status("models", title, returned ? "ok" : blocked ? "warn" : "error", result.checked_at);
    } else problem.show(result.failure);
    status.classList.toggle("warning", !browsing && result.state !== "ok");
    status.textContent = browsing ? programs.some(item => item.state === "verified")
      ? t("请选择要保存的版本，原路径尚未更改。",
        "Select a version to save. The original path hasn’t changed.") : t("未找到已校验的 CLI，原路径尚未更改。",
        "No verified CLI found. The original path hasn’t changed.")
      : blocked ? ui ? "" : (verificationCause(result.failure, result.state)
        ?? officialSummary(result, !selected) + t("。可离线填写。", ". You can enter a model offline."))
      : officialSummary(result, !selected) + (result.state === "ok" ? t("。", ".") : t("。可离线填写。", ". You can enter a model offline."));
    if (!browsing) models?.(result.models, false);
  }

  async function fetchModels(force = false, browsing = false) {
    const ack = connection();
    const driver = product();
    if (!ack || !driver || !root.isConnected || document.hidden || saved?.provider.enabled === false) return stop();
    if (attempted && attempted !== ack) stop();
    root.hidden = false;
    const available = canDiscover(ack);
    if (pending && available) return;
    const original = saved && saved.provider.driver === driver && localProduct(driver, saved.provider.auth_mode)
      && (!program || program.value === saved.provider.executable);
    const manual = !selected && !original && program && program.value !== officialPrograms[driver];
    retry.hidden = !available || !!manual;
    browse.hidden = !available || !program || !saved || !manual && (!original || program.value === officialPrograms[driver]);
    if (!available) {
      if (pending || report || programs.length) stop();
      root.hidden = false;
      ui?.status("models", unsupported);
      status.textContent = t("本次连接不支持查询官方模型或保存强度，可离线填写模型名。",
        "This connection can’t query official models or save reasoning effort. You can enter a model name offline.");
      return;
    }
    if (manual && !browsing) {
      if (label.hidden) status.textContent = t("手填路径请保存后查询。", "Save the custom path before querying.");
      return;
    }
    if (!force && attempted === ack) return;
    // A changed saved declaration must be confirmed before a new lookup.
    if (!force && saved && !original && !selected) return;
    attempted = ack;
    clear();
    const path = program?.value;
    const controller = new AbortController();
    pending = controller;
    if (!browsing) ui?.status("models", checking, "running");
    const current = () => pending === controller && !controller.signal.aborted && connection() === ack && canDiscover(ack)
      && product() === driver && program?.value === path && root.isConnected && !root.hidden && !document.hidden;
    const installation_id = browsing ? undefined : selected;
    retry.hidden = false;
    retry.textContent = t("取消查询", "Cancel query");
    browse.disabled = true;
    problem.show();
    status.textContent = browsing ? t("正在查找版本并查询默认程序…", "Finding versions and querying the default program…") : t("正在查询本机程序，可能联网，不发送对话…",
      "Querying the local program. This may use the network. No chat messages will be sent…");
    let result: OfficialModelsDiscoverReport | undefined;
    try {
      if (original && saved && !browsing && !installation_id) {
        const target = { ack, provider: saved.provider, saved_revision: saved.revision, signal: controller.signal, current };
        const found = await discoverSaved(target, force);
        if (!("models" in found) || found.product !== driver) throw { code: "protocol_error" };
        result = found;
      } else {
        result = await officialSlot(driver, () => official_models_discover({ ack, current, signal: controller.signal,
          params: { product: driver, timeout_ms: 10000, ...(installation_id && { installation_id }) } }), saved?.provider.id);
      }
    } catch (error) {
      if (!current()) return;
      status.classList.add("warning");
      status.textContent = inspectionProblem(error) + t("。可离线填写。", ". You can enter a model offline.");
      const failure = failureOf(error);
      if (ui && !browsing) {
        const blocked = verificationFailure(failure);
        ui.status("models", blocked ? rejected : failed, blocked ? "warn" : "error");
        ui.issue("discovery", failure ?? inspectionProblem(error), blocked);
      } else problem.show(failure);
    }
    if (!current()) return;
    pending = undefined;
    browse.disabled = false;
    retry.hidden = !!manual;
    retry.textContent = t("重新获取", "Fetch again");
    if (result) show(result, browsing);
    if (isDefault()) void check?.update();
  }

  choices.oninput = event => {
    if (!event.isTrusted || !program || !canDiscover(connection())) return;
    const item = programs.find(p => p.id === choices.value);
    if (item?.state !== "verified") return;
    clear(true);
    selected = item.id;
    program.value = item.executable;
    program.setCustomValidity("");
    void fetchModels(true);
  };
  browse.onclick = event => {
    if (event.isTrusted && event.detail <= 1 && !pending) void fetchModels(true, true);
  };
  retry.onclick = event => {
    if (!event.isTrusted || event.detail > 1) return;
    if (!pending) return void fetchModels(true);
    clear();
    status.textContent = t("已取消，仍可离线填写。", "Canceled. You can still enter a model offline.");
  };
  return { root, update: (force = false) => fetchModels(force), stop, reset, isDefault, result: () => report };
}
