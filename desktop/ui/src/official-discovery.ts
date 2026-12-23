import { t, locale } from "./i18n";
import { inspectionFailure, inspectionFields, failureSlot, programRepair } from "./failure";
import { official_models_discover } from "./bridge";
import { reselectProgram } from "./cli-verification";
import { canDiscover, displayReport, discoveryState, localProduct, officialSlot } from "./discovery-cache";
import { watchInspection } from "./foreground-inspections";
import { officialProducts, officialPrograms } from "./model-presets";
import { checking, failed, offline, rejected, unchecked, unsupported, verificationCause, verificationFailure, type ProviderConsole } from "./provider-console";
import { suppliesField } from "./settings-draft";
import { inspectionProblem, inspectionSummary } from "./provider-inspection";
import { element } from "./turn";
import type {
  Negotiated, OfficialModel, OfficialModelsDiscoverReport,
  OfficialModelsProduct, OfficialProgram, ProviderView,
} from "./types";

export { canDiscover, localProduct, officialSlot };

// A successful report replaces evidence only for the IDs being saved.
// On failure or offline edits Core keeps the surviving keys of the original.
export function discoveredEfforts(ack: Negotiated | undefined, report: OfficialModelsDiscoverReport | undefined,
  ids: string[], saved: Record<string, string[]> = {}, edited = ids) {
  if (!canDiscover(ack) || !ack?.capabilities.includes("core") || !report
      || report.product === "antigravity" || report.state !== "ok" || !edited.length) return;
  const next = new Map(Object.entries(saved).filter(([id]) => ids.includes(id)));
  for (const model of report.models) {
    if (!edited.includes(model.id) || !ids.includes(model.id)) continue;
    if (model.efforts?.length) next.set(model.id, model.efforts);
    else next.delete(model.id);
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
    verified: t("已校验", "Verified"), gui_only: t("仅图形界面", "GUI only"), unverified: t("未通过校验", "Unverified"), unsafe: t("文件或路径被拒绝", "File or path rejected"),
  }[program.state];
  return [source, program.app_version && t("应用 ", "App ") + program.app_version, program.version && "CLI " + program.version, status].filter(Boolean).join(" · ");
}

export function officialSummary(report: OfficialModelsDiscoverReport, showVersion = true) {
  const program = report.programs.find(p => p.id === report.installation_id);
  const result = {
    ok: locale === "zh-CN"
      ? `程序返回 ${report.models.length.toLocaleString(locale)} 项，可能含缓存，不保证账号权限`
      : `Results returned · ${report.models.length.toLocaleString(locale)} (may include cached results, access not guaranteed)`,
    missing: t("未找到所选 CLI，请检查安装并重选已校验的原生 CLI", "Selected CLI not found. Check the installation and choose a verified native CLI"),
    unverified: t("所选程序未通过校验，请重选已校验的原生 CLI",
      "The selected program failed verification. Choose a verified native CLI"),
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
  setup?: { versions: HTMLElement; status: ProviderConsole["status"] };
  models?(models: OfficialModel[], switched: boolean): void;
  check?: { stop(): void; update(): Promise<void> };
}

export function officialDiscovery({ connection, product, saved, program, models, check, ui, setup }: Options) {
  const root = element("div", "", "official-discovery");
  const label = element("label", t("安装版本", "Installed version"));
  const choices = element("select");
  if (program) suppliesField(choices, program);
  label.append(choices);
  const line = element("div", "", "line");
  const status = element("p", "", "setup-hint");
  status.setAttribute("role", "status");
  const retry = element("button", t("获取模型", "Fetch models"), "quiet");
  const browseLabel = t("查询默认程序及其他版本", "Check default and other versions");
  const browse = element("button", browseLabel, "quiet");
  browse.title = t("列出本机安装并通过默认程序查询模型，可能联网。选择版本后才会改变草稿中的路径。",
    "Lists local installations and queries models through the default program. This may use the network. The draft path changes only after you select a version.");
  retry.type = browse.type = "button";
  line.append(status, retry, browse);
  const problem = failureSlot(program && !ui ? programRepair(program) : "diagnostics");
  root.append(label, line, problem.host);
  const automatic = element("p", "", "sc-data");
  if (setup) setup.versions.append(automatic, label, browse);
  root.hidden = label.hidden = browse.hidden = true;
  let pending: AbortController | undefined;
  let inspection: ReturnType<typeof watchInspection> | undefined;
  let report: OfficialModelsDiscoverReport | undefined;
  let preview: OfficialModelsDiscoverReport | undefined;
  let selected: string | undefined;
  let programs: OfficialProgram[] = [];
  let attempted: Negotiated | undefined;
  const isDefault = () => {
    const driver = product();
    return !pending && !!driver && program?.value === officialPrograms[driver];
  };
  let paused = false;
  function pause() {
    paused = true;
    if (inspection?.pending) {
      retry.textContent = t("获取模型", "Fetch models");
      browse.disabled = false;
      ui?.status("models", offline);
      status.textContent = "";
    }
    inspection?.dispose();
    inspection = undefined;
    retry.ariaDisabled = "false";
  }
  function clear(switched = false) {
    pause();
    paused = false;
    pending?.abort();
    pending = undefined;
    const hadReport = !!report;
    report = preview = undefined;
    automatic.textContent = "";
    browse.textContent = browseLabel;
    if (hadReport || switched) models?.([], switched);
    ui?.issue("discovery");
    ui?.status("models", offline);
    status.classList.remove("warning");
    status.textContent = "";
    problem.show();
    retry.textContent = t("获取模型", "Fetch models");
    browse.disabled = false;
    setup?.status("program", unchecked);
    setup?.status("models", offline);
    check?.stop();
  }
  function stop(switched = false) {
    clear(switched);
    attempted = undefined;
    root.hidden = label.hidden = browse.hidden = true;
    programs = [];
    choices.replaceChildren();
  }
  function reset(keepExplicit = false) {
    stop(true);
    if (!keepExplicit) selected = undefined;
  }

  // A default install is resolved only while this report is current. The
  // editable path remains the default and never enters a private draft.
  function automaticProgram() {
    if (!setup || selected || !isDefault()) return;
    const current = result();
    if (!current || current.state === "missing" || current.state === "unverified" || verificationFailure(current.failure)
      || current.failure?.code === "executable_unsafe" || current.failure?.code === "verification_unknown") return;
    const verified = current.programs.filter(p => p.state === "verified");
    if (verified.length === 1 && verified[0].id === current.installation_id) return verified[0];
  }

  function showPrograms() {
    const resolved = automaticProgram();
    automatic.textContent = resolved ? t("已自动选用 · ", "Automatically selected · ") + version(resolved) : "";
    label.hidden = !!resolved || !program || !programs.length || programs.length === 1 && programs[0].source === "configured";
    if (label.hidden) return;
    const placeholder = new Option(saved && program?.value === saved.provider.executable
      ? t("沿用已保存的程序", "Keep saved program") : setup && isDefault() && report?.state === "ok"
        ? t("默认程序", "Default program") : t("请选择已校验的 CLI", "Choose a verified CLI"), "");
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
    if (!browsing) report = result;
    else if (setup) {
      preview = result;
      setup.status("program", unchecked);
    }
    programs = result.programs;
    showPrograms();
    if (!browsing && result.state === "signed_out") retry.textContent = t("已完成登录，获取模型", "Signed in, fetch models");
    const blocked = result.state === "unverified" || verificationFailure(result.failure);
    if ((ui || setup) && !browsing) {
      const returned = result.state === "ok" || result.state === "empty";
      const count = result.models.length.toLocaleString(locale);
      const title = returned ? t(`返回 ${count} 项`, `${count} returned`) : blocked ? rejected
        : result.state === "signed_out" ? t("未登录", "Signed out") : failed;
      (ui ?? setup)!.status("models", title, returned ? "ok" : blocked ? "warn" : "error", result.checked_at);
      const install = programs.find(p => p.id === result.installation_id);
      if (install?.state === "verified" && !blocked && result.state !== "missing") {
        setup?.status("program", "CLI " + install.version + t(" · 已校验", " · Verified"), "ok");
      } else setup?.status("program", blocked ? rejected : unchecked, "warn");
    }
    if (ui && !browsing) ui.issue("discovery", inspectionFailure(result), blocked, result.state, inspectionFields(result));
    else problem.inspect(result);
    status.classList.toggle("warning", !browsing && result.state !== "ok");
    status.textContent = browsing ? programs.some(item => item.state === "verified")
      ? t("请在「安装版本」中选择已校验的 CLI，原路径尚未更改。",
        "Choose a verified CLI under Installed version. The original path hasn’t changed.") : t("未找到已校验的 CLI，原路径尚未更改。",
        "No verified CLI found. The original path hasn’t changed.")
      : blocked ? ui ? "" : (verificationCause(result.failure, result.state)
        ?? officialSummary(result, !selected) + t("。可离线填写。", ". You can enter a model offline."))
      : officialSummary(result, !selected && !setup) + (result.state === "ok" ? t("。", ".") : t("。可离线填写。", ". You can enter a model offline."));
    if (!browsing && (blocked || result.state === "missing" || result.failure?.code === "executable_unsafe")) {
      if (!label.hidden && programs.some(item => item.state === "verified")) {
        status.textContent += t(" 可在「安装版本」中重选已校验的 CLI，程序不会自动切换。",
          " Choose a verified CLI under Installed version. The program won’t switch automatically.");
      } else if (result.failure?.code === "executable_unsafe" || ui && result.failure?.code === "verification_unknown") {
        status.textContent += " " + reselectProgram;
      }
    }
    if (!browsing) models?.(result.models, false);
  }

  function showError(error: unknown, browsing: boolean) {
    setup?.status("program", unchecked);
    setup?.status("models", failed, "error");
    status.classList.add("warning");
    status.textContent = inspectionProblem(error) + t("。可离线填写。", ". You can enter a model offline.");
    const failure = inspectionFailure(error);
    if (ui && !browsing) {
      const blocked = verificationFailure(failure);
      ui.status("models", blocked ? rejected : failed, blocked ? "warn" : "error");
      ui.inspection("discovery", error, inspectionSummary(error), blocked);
    } else problem.inspect(error);
  }

  async function fetchModels(force = false, browsing = false) {
    const ack = connection();
    const driver = product();
    if (!ack || !driver || !root.isConnected || document.hidden || saved?.provider.enabled === false) return stop();
    if (attempted && attempted !== ack) stop();
    root.hidden = false;
    const available = canDiscover(ack);
    if ((pending || inspection?.pending) && available) return;
    const original = saved && saved.provider.driver === driver && localProduct(driver, saved.provider.auth_mode)
      && (!program || program.value === saved.provider.executable);
    const manual = !selected && !original && program && program.value !== officialPrograms[driver];
    retry.hidden = !available || !!manual;
    browse.hidden = !available || !program || !manual && (!original || program.value === officialPrograms[driver]);
    if (!available) {
      if (pending || inspection || report || programs.length) stop();
      root.hidden = false;
      ui?.status("models", unsupported);
      setup?.status("models", unsupported);
      status.textContent = t("本次连接不支持查询官方模型或保存强度，可离线填写模型名。",
        "This connection can’t query official models or save reasoning effort. You can enter a model name offline.");
      return;
    }
    if (manual && !browsing) {
      if (label.hidden) status.textContent = !program.value && setup
        ? t("请在「连接与权限」中指定程序或选择「使用默认程序」。", "Specify a program or choose Use default program under Connection & permissions.")
        : t("自定义路径生效后可查询模型。", "Models can be queried once the custom path takes effect.");
      return;
    }
    if (!force && attempted === ack && !paused) return;
    if (setup && !force) {
      const name = officialProducts[driver];
      status.textContent = t(`获取本机 ${name} 模型（可能联网，不发送对话）`, `Fetch models from local ${name} (may use the network, no chat messages sent)`);
    }
    // Drafts and installation previews require an explicit request.
    if (!force && (!original || selected)) return;
    attempted = ack;
    clear();
    const path = program?.value;
    const sameTarget = () => connection() === ack && canDiscover(ack) && product() === driver
      && program?.value === path && root.isConnected && !root.hidden;
    if (original && saved && !browsing && !selected) {
      inspection = watchInspection({ ack, driver, id: saved.provider.id, revision: saved.revision, current: sameTarget }, "models", state => {
        const checkingSaved = state.status === "pending";
        browse.disabled = checkingSaved;
        retry.textContent = checkingSaved ? t("正在获取…", "Fetching…") : t("重新获取", "Fetch again");
        retry.ariaDisabled = String(checkingSaved);
        ui?.issue("discovery");
        status.classList.remove("warning");
        status.textContent = "";
        problem.show();
        const displayed = displayReport(state);
        if (displayed && "models" in displayed) {
          show(displayed, false);
          if (state.status === "ready") return;
        } else {
          if (report) {
            report = undefined;
            models?.([], false);
          }
          programs = [];
          choices.replaceChildren();
          label.hidden = true;
        }
        if (state.status === "failed") {
          showError(state.error, false);
          if (displayed) status.textContent += t(" 显示上次结果。", " Showing previous results.");
          return;
        }
        ui?.status("models", checkingSaved ? checking : offline, checkingSaved ? "running" : "muted");
        if (checkingSaved) status.textContent = t("正在获取模型…", "Fetching models…");
      });
      return inspection.refresh(force);
    }
    const controller = new AbortController();
    pending = controller;
    // A dirty editor deliberately skips updates on visibility changes.
    // The manual preview still owns its ticket until it settles or is hidden.
    const hide = () => {
      if (!document.hidden || pending !== controller) return;
      clear();
      retry.hidden = !!manual;
    };
    document.addEventListener("visibilitychange", hide, { signal: controller.signal });
    if (!browsing) ui?.status("models", checking, "running");
    setup?.status("program", checking, "running");
    if (!browsing) setup?.status("models", checking, "running");
    const current = () => pending === controller && !controller.signal.aborted && sameTarget() && !document.hidden;
    const installation_id = browsing ? undefined : selected;
    retry.hidden = false;
    retry.textContent = t("取消查询", "Cancel query");
    browse.disabled = !setup || !browsing;
    if (setup && browsing) browse.textContent = retry.textContent;
    problem.show();
    status.textContent = browsing ? t("正在查找版本并查询默认程序…", "Finding versions and querying the default program…") : t("正在查询本机程序，可能联网，不发送对话…",
      "Querying the local program. This may use the network. No chat messages will be sent…");
    let result: OfficialModelsDiscoverReport | undefined;
    try {
      result = await officialSlot(driver, () => official_models_discover({ ack, current, signal: controller.signal,
        params: { product: driver, timeout_ms: 10000, ...(installation_id && { installation_id }) } }), saved?.provider.id);
    } catch (error) {
      if (!current()) return;
      showError(error, browsing);
    } finally {
      document.removeEventListener("visibilitychange", hide);
    }
    if (!current()) return;
    pending = undefined;
    browse.disabled = false;
    browse.textContent = browseLabel;
    retry.hidden = !!manual;
    retry.textContent = t("重新获取", "Fetch again");
    if (result) show(result, browsing);
    if (isDefault()) void check?.update();
  }

  choices.oninput = event => {
    if (!event.isTrusted || !program || !canDiscover(connection())) return event.stopPropagation();
    const item = programs.find(p => p.id === choices.value);
    if (item?.state !== "verified") return event.stopPropagation();
    const current = setup && attempted === connection() && (result() ?? preview);
    const same = current && current.installation_id === item.id;
    if (!same) clear(true);
    selected = item.id;
    program.value = item.executable;
    program.setCustomValidity("");
    if (same && preview) {
      retry.hidden = false;
      browse.hidden = true;
      show(preview, false);
      preview = undefined;
    } else if (!same) {
      retry.hidden = false;
      status.textContent = t("已选择安装版本。点击「获取模型」查询此版本。", "Installation selected. Click Fetch models to query this version.");
    }
  };
  browse.onclick = event => {
    if (!event.isTrusted || event.detail > 1 || inspection?.pending) return;
    if (setup && pending) cancel();
    else if (!pending) void fetchModels(true, true);
  };
  line.onkeydown = event => {
    if ((event.repeat || event.isComposing) && (event.key === "Enter" || event.key === " ")) event.preventDefault();
  };
  retry.onclick = event => {
    if (!event.isTrusted || event.detail > 1 || inspection?.pending) return;
    if (!pending) return void fetchModels(true);
    cancel();
  };
  function cancel() {
    clear();
    if (setup && !browse.hidden) retry.hidden = true;
    status.textContent = t("已取消，仍可离线填写。", "Canceled. You can still enter a model offline.");
  }
  function result() {
    if (!report || !attempted || attempted !== connection() || report.product !== product() || !canDiscover(attempted)) return;
    if (saved && report.provider_id) {
      const cached = discoveryState({ ack: attempted, provider: saved.provider, saved_revision: saved.revision });
      if (cached.status !== "ready" || cached.displayOnly || cached.report !== report || report.expected_revision !== saved.revision) return;
    }
    return report;
  }
  return { root, update: () => fetchModels(), stop, pause, reset, isDefault, result, automaticProgram };
}
