import { t, locale } from "./i18n";
import { draftFields, draftSection } from "./settings-draft";
import { markModel } from "./agent-mark";
import { starIcon } from "./star-icons";
import { commandFields, commandPresets } from "./acp-command";
import { canConfigureACP, type WriteGuard } from "./bridge";
import type { CredentialSaved } from "./credential-editor";
import { officialProducts, officialPrograms, presets } from "./model-presets";
import { canDiscover, discoveredEfforts, localProduct, officialDiscovery } from "./official-discovery";
import { officialSetup } from "./official-setup";
import { providerMetadata } from "./provider-metadata";
import { filePicker } from "./path-picker";
import { setupModels, validSecret } from "./setup-models";
import { instanceChoice, offerOption, type SavedSource } from "./settings-choices";
import { element } from "./turn";
import "./setup-directory.css";
import type {
  ConfigApplyParams, ConfigInitParams, ConfigOperation, ConfigWriteReceipt, Negotiated, OfficialDriver,
  AuthMode, OfficialSetupProduct, OptionsFields, PermissionMode, PresetId, ProviderFields, ProviderLocale, ProviderView,
} from "./types";

export const requestPaths: Record<string, string> = {
  "openai-chat": "/v1/chat/completions",
  "openai-responses": "/v1/responses",
  "anthropic-messages": "/v1/messages",
  "gemini-generate-content": "/v1beta/models/{model}:generateContent",
};

// Removed providers can leave local values behind. Never derive an entire
// key from a user-editable ID or reuse a key based on casing alone.
export function independentKey(product: string) {
  const suffix = Array.from(crypto.getRandomValues(new Uint32Array(2)), n => n.toString(16).padStart(8, "0")).join("");
  return "STARSCODE_" + product.replaceAll("-", "_").toUpperCase() + "_" + suffix + "_API_KEY";
}

export function firstTurnHint(driver: OfficialDriver) {
  if (driver === "antigravity") return t("需安装 Antigravity CLI（agy，最低 1.5.30）。Headless 支持文本对话并在首轮自动附带系统规则。发送图片请使用支持图片的 ACP 会话。",
    "Install Antigravity CLI (agy, minimum 1.5.30). Headless supports text turns and attaches system rules automatically on the first turn. Use an image-capable ACP session for images.");
  return (locale === "zh-CN"
    ? `首轮请核对主模型和对应后端（${driver}），使用 agent 模式。`
    : `For the first turn, verify the main model and backend (${driver}), then use agent mode.`);
}

export function officialModelError(driver: OfficialDriver, id: string) {
  if (!id || /^\p{White_Space}|\p{White_Space}$|[\p{Cc}\p{Cs}\\{}]|:\/|^\//u.test(id) || id.split("/").includes("..")) {
    return t("请填写原始模型 ID，可含斜线，不含首尾空白、控制字符、路径或外部引用。",
      "Enter the original model ID. Slashes are allowed. Remove surrounding whitespace, control characters, paths and external references.");
  }
  if ((driver === "claude" || driver === "antigravity") && id.startsWith("-")) return t("此程序的模型名不能以 - 开头。",
    "Model names for this program can’t start with a hyphen.");
}

export function validBaseURL(value: string) {
  if (!/^https?:\/\/[^/\\@\s?#]+(?:\/[^\\\s?#]*)?$/i.test(value) || value.includes("{file:")) return false;
  try {
    return !!new URL(value).hostname;
  } catch {
    return false;
  }
}

export function pathError(path: string, protocol: string) {
  if (!/^\/(?!\/)[^\\\s?#]*$/.test(path) || path.includes("{file:")) {
    return t("请填写以 / 开头的路径，不含主机名、查询参数或片段。",
      "Enter a path starting with /, without a host, query or fragment.");
  }
  if (protocol === "gemini-generate-content" && (!path.includes("{model}") || !path.includes(":generateContent"))) {
    return t("Gemini 请求路径须包含 {model} 和 :generateContent。",
      "The Gemini request path must contain {model} and :generateContent.");
  }
}

export function validOfficialId(name: string) {
  return /^[a-z][a-z0-9_-]{0,63}$/.test(name) && !/^(con|prn|aux|nul|com[1-9]|lpt[1-9])$/.test(name);
}

export const nativeProgramHint = t("Windows 需要原生 .exe 的绝对路径。请勿选择 .cmd、.bat 或 .ps1 启动脚本。",
  "On Windows, enter the absolute path to the native .exe. Do not use a .cmd, .bat or .ps1 launcher.");

// The desktop path grammar is Windows-only. Bare names are resolved by Core.
export function validProgram(driver: OfficialDriver, executable: string) {
  return (!!executable && executable === officialPrograms[driver])
    || (/^(?:[a-zA-Z]:[\\/]|[\\/]{2}[^\\/]+[\\/][^\\/]+)/.test(executable)
      && /\.exe$/i.test(executable) && !executable.split(/[\\/]/).includes("..") && !executable.includes("{file:"));
}

export const permissionNames: Record<PermissionMode, string> = {
  full: t("完全授权（默认）", "Full access (default)"),
  approval: t("按需审批", "Ask for approval"),
};

export function officialPermissions(connection: () => Negotiated | undefined, saved?: ProviderView) {
  const label = element("label", t("连接权限", "Connection permissions"));
  const mode = element("select", "", "provider-permission");
  draftFields({ permission: mode });
  const help = element("span", "?", "setting-help");
  if (saved) {
    const title = element("span", label.textContent!);
    help.tabIndex = 0;
    title.append(help);
    label.replaceChildren(title);
  }
  mode.append(new Option(permissionNames.full, "full"), new Option(permissionNames.approval, "approval"));
  let original = saved?.permission_mode ?? "full";
  mode.value = original;
  label.append(mode);
  const hint = element("p", "", "setup-hint permission-hint");
  const available = () => (connection()?.mode === "persistent");
  const blocked = () => mode.value !== original && !available();

  function show(driver: OfficialDriver) {
    mode.disabled = !available();
    const full = mode.value === "full";
    const policy = full ? t("请求官方程序以当前系统账号的权限运行，可能在工作区外写文件、执行命令。官方策略仍可限制或拒绝操作。",
      "Requests full access as your current OS user. The program may write outside the workspace and run commands. Official policies can still restrict or deny actions.")
      : driver === "antigravity" ? t("请在 agy 的 /config 中选择 Default。Antigravity CLI 无现场审批通道，需要你确认的操作会被拒绝。",
        "Select Default in agy’s /config. Antigravity CLI has no live approval channel here and denies actions that need your confirmation.")
      : driver === "codex" ? t("请求 Codex 使用工作区写入沙箱，对不受信任的命令请求审批。",
        "Requests the Codex workspace-write sandbox and approval for untrusted commands.")
      : t("由官方程序决定哪些操作需要你审批。", "The official program decides which actions require your approval.");
    const scope = t("仅此连接，保存后下轮生效。不会改写官方配置。", " Applies to this connection from the next turn after saving. Official settings stay unchanged.");
    const locked = blocked() ? t("权限已变为只读。已保留草稿，请重新连接支持配置修改的持久 Core 后保存。",
      " Permissions are now read-only. Your draft is retained. Reconnect to a Core with configuration access in persistent mode to save.")
      : t("权限只读。请重新连接支持配置修改的持久 Core 后再修改。",
        " Permissions are read-only. Reconnect to a Core with configuration access in persistent mode to change them.");
    const text = policy + scope + (mode.disabled ? locked : "");
    hint.classList.toggle("warning", full || blocked());
    hint.textContent = text;
    mode.setAttribute("aria-description", text);
    help.title = mode.title = text;
    help.setAttribute("aria-label", text);
    hint.hidden = !!saved && !mode.disabled;
    mode.onchange = () => show(driver);
  }

  function read(): { permission_mode?: PermissionMode } | undefined {
    const selected = mode.value;
    if (selected !== "full" && selected !== "approval") return invalid(mode, t("请选择连接权限。", "Select connection permissions."));
    if (saved && selected === original) return {};
    if (!available()) {
      // An isolated first setup can use the implicit default. Never drop a drafted change.
      if (!saved && selected === "full") return {};
      return invalid(mode, t("本次连接无法保存所选权限，请重新连接。", "Reconnect to save the selected permissions."));
    }
    return { permission_mode: selected };
  }
  return { label, mode, hint, read, show, blocked, stage() { original = mode.value as PermissionMode; }, reset() { mode.value = original; } };
}

export function officialConnection(root: HTMLElement, connection: () => Negotiated | undefined, saved?: ProviderView) {
  const label = element("label", t("接入账号 · 登录范围", "Account · Sign-in scope"));
  const mode = element("select", "", "provider-login");
  draftFields({ auth: mode });
  const local = new Option(t("本机官方登录", "Local official sign-in"), "local");
  const isolated = new Option(t("按实例隔离", "Isolate by instance"), "isolated");
  mode.append(local, isolated);
  const hint = element("p", "", "setup-hint");
  label.append(mode);
  const permissions = officialPermissions(connection, saved);
  root.prepend(label, hint, permissions.label, permissions.hint);
  const implicit = (driver: OfficialDriver) => driver === "antigravity" ? "local" : "isolated";
  let original = saved?.auth_mode ?? (saved?.driver ? implicit(saved.driver) : "local");
  mode.value = original;
  let useImplicitIsolation = false;
  const available = () => (connection()?.mode === "persistent");

  function show(driver: OfficialDriver) {
    permissions.show(driver);
    const onlyLocal = driver === "antigravity";
    local.disabled = !available();
    isolated.disabled = onlyLocal || local.disabled && !!saved && original === "local";
    mode.disabled = onlyLocal && !local.disabled && mode.value === "local";
    hint.textContent = local.disabled && onlyLocal ? t("Antigravity CLI 需要持久模式下的配置权限，请重新连接支持该能力的 Core。",
      "Antigravity CLI requires configuration access in persistent mode. Reconnect to a Core that supports it.")
      : local.disabled && isolated.disabled ? t("本次连接无法保存登录方式，请重新连接支持本机登录的 Core。",
        "This connection can’t save the sign-in method. Reconnect to a Core that supports local sign-in.")
      : local.disabled && mode.value === "local" ? t("本次连接不支持本机登录。请重新连接，或明确选择按实例隔离。",
        "Local sign-in is unavailable on this connection. Reconnect or explicitly choose Isolate by instance.")
      : onlyLocal && mode.value !== "local" ? t("Antigravity CLI 仅支持本机登录，请先确认更改登录方式。",
        "Antigravity CLI supports only local sign-in. Confirm the change of sign-in method first.")
      : mode.value === "local" ? t("请先在官方程序登录。同产品实例可能共用账号、设置和历史，无法确认登录者身份。",
        "Sign in to the official program first. Instances of the same product may share an account, settings and history. The signed-in identity can’t be verified.")
        + (driver === "codex" ? t("沿用本机服务商和模型设置。", " Uses local provider and model settings.") : "")
      : local.disabled && !saved && !useImplicitIsolation ? t("本次连接无法保存已选的登录方式，请重新连接。",
        "This connection can’t save the selected sign-in method. Reconnect to continue.")
      : t("使用此实例独立的登录目录，需单独登录。",
        "This instance uses its own sign-in directory. Sign in separately.") + (driver === "codex" ? t("隔离登录基线为 Codex CLI 0.171.0（Windows 已签名新版支持 >= 0.171.0）。",
        " Isolated sign-in baseline is Codex CLI 0.171.0 (signed Windows releases >= 0.171.0 are supported).") : "")
        + (local.disabled ? t("本次连接只支持默认隔离，不写登录方式。",
          " Only default isolation is available. No sign-in method will be written.") : "");
    mode.title = hint.textContent;
    hint.hidden = !!saved && !local.disabled && (!onlyLocal || mode.value === "local");
    mode.onchange = () => {
      useImplicitIsolation = !available() && mode.value === "isolated";
      show(driver);
    };
  }

  function read(driver: OfficialDriver): { auth_mode?: AuthMode; permission_mode?: PermissionMode } | undefined {
    const access = permissions.read();
    if (!access) return;
    const selected = mode.value as AuthMode;
    if (driver === "antigravity" && selected !== "local") return invalid(mode, t("请明确选择本机官方登录。", "Explicitly choose Local official sign-in."));
    // Only patch a changed scope. A driver switch can change the implicit
    // default, so compare against what Core would use after merging.
    const unchanged = saved && selected === original && selected === (saved.auth_mode ?? implicit(driver));
    if (!available()) {
      if (driver !== "antigravity" && selected === "isolated" && (saved ? unchanged : useImplicitIsolation)) return access;
      return invalid(mode, t("本次连接缺少持久模式下的配置权限，请重新连接后保存。",
        "This connection lacks configuration access in persistent mode. Reconnect before saving."));
    }
    return unchanged ? access : { auth_mode: selected, ...access };
  }
  return {
    show, read, mode, permissions,
    stage() { original = mode.value as AuthMode; permissions.stage(); },
    implicitIsolation: () => useImplicitIsolation,
    reset() { mode.value = original; useImplicitIsolation = false; permissions.reset(); },
  };
}

export function invalid(input: HTMLInputElement | HTMLSelectElement, message: string) {
  const panel = input.closest<HTMLElement>(".provider-panel[hidden]");
  if (panel) document.getElementById(panel.getAttribute("aria-labelledby")!)!.click();
  input.hidden = false;
  for (let details = input.closest("details"); details; details = details.parentElement?.closest("details") ?? null) {
    details.open = true;
  }
  input.setCustomValidity(message);
  if (input.closest("#settings-editor")) {
    const hint = element("small", message, "field-error");
    hint.setAttribute("role", "alert");
    input.after(hint);
    input.setAttribute("aria-invalid", "true");
  } else input.reportValidity();
  return undefined;
}

// Changing protocol never clears a declaration. Keep incompatible values
// until the user switches back or explicitly clears the named field.
export function protocolOptions(advanced: HTMLDetailsElement, protocol: HTMLSelectElement,
  format: HTMLSelectElement, version: HTMLInputElement,
  saved?: { protocol: string; responseFormat: string; anthropicVersion: string }) {
  const conflicts = element("div", "", "protocol-conflicts");
  conflicts.setAttribute("role", "alert");
  advanced.querySelector("summary")!.after(conflicts);
  const options = [
    { field: format, key: "responseFormat", protocol: "openai-chat", name: t("响应格式", "Response format"), product: "OpenAI Chat" },
    { field: version, key: "anthropicVersion", protocol: "anthropic-messages", name: t("Anthropic 版本", "Anthropic version"), product: "Anthropic" },
  ] as const;
  function incompatible({ field, key, protocol: supported }: typeof options[number]) {
    const selected = protocol.value || "openai-chat";
    return selected !== supported && !!field.value && (selected !== saved?.protocol || field.value !== saved[key]);
  }
  function update() {
    const selected = protocol.value || "openai-chat";
    conflicts.replaceChildren();
    for (const option of options) {
      const { field, name, product } = option;
      field.disabled = field.closest("label")!.hidden = selected !== option.protocol;
      if (!incompatible(option)) continue;
      const warning = element("div", "", "line warning");
      const clear = element("button", t("清除", "Clear ") + name, "danger-outline");
      clear.type = "button";
      clear.onclick = () => {
        field.value = "";
        field.dispatchEvent(new Event("input", { bubbles: true }));
        protocol.focus();
      };
      warning.append(element("span", locale === "zh-CN"
        ? `${name}仅适用于 ${product}。请切回该协议或清除这项设置。`
        : `${name} applies only to ${product}. Switch back or clear this setting.`), clear);
      conflicts.append(warning);
    }
    if (conflicts.childElementCount) advanced.open = true;
  }
  function valid() {
    const affected = options.filter(incompatible).map(({ name }) => name);
    if (!affected.length) return true;
    advanced.open = true;
    return invalid(protocol, t("请在高级设置中处理协议冲突 · ", "Resolve incompatible settings under Advanced · ")
      + affected.join(t("、", ", ")));
  }
  return { update, valid };
}

export function createFirstSetup(form: HTMLFormElement, connection: () => Negotiated | undefined,
  buildHeaders: (root: HTMLElement, sourceOf: SavedSource) => (options: OptionsFields) => boolean | undefined,
  sourceOf: SavedSource, reuse: (id: string) => void, selecting: () => boolean, protect: (next: () => void) => boolean,
  onCredentialSaved?: CredentialSaved) {
  const get = <T extends HTMLElement = HTMLElement>(name: string) => form.querySelector<T>("#setup-" + name)!;
  const input = (name: string) => get<HTMLInputElement>(name);
  const sources = get("sources");
  const change = get<HTMLButtonElement>("change");
  let provider = "";
  let sourceButton: HTMLButtonElement;
  const id = input("id");
  const main = input("main");
  const http = get<HTMLFieldSetElement>("http");
  const protocol = get<HTMLSelectElement>("protocol");
  const url = input("url");
  const key = input("key");
  const path = input("path");
  const version = input("version");
  const format = get<HTMLSelectElement>("format");
  const official = get<HTMLFieldSetElement>("official");
  const login = officialConnection(official, connection);
  const command = commandFields(connection);
  official.after(command.root);
  let adapter = false;
  const segmentValue = () => adapter ? "@default" : models.model();
  const program = input("executable");
  const picker = filePicker(program, connection, "official");
  program.closest("label")!.after(picker.button, picker.status);
  const location = get<HTMLDetailsElement>("program");
  const selection = get<HTMLFieldSetElement>("selection");
  let metadata = providerMetadata();
  selection.prepend(metadata.root);
  const options = get<HTMLFieldSetElement>("options");
  const locales = get<HTMLFieldSetElement>("locales");
  const advanced = get<HTMLDetailsElement>("advanced");
  const protocolFields = protocolOptions(advanced, protocol, format, version);
  const headers = get("headers");
  const save = document.getElementById("settings-save") as HTMLButtonElement;
  const models = setupModels(form, connection, update, sourceOf);
  draftFields({ id, main, protocol, format, version },
    { url, key, path, program, lang: input("lang"), lc: input("lc"), password: models.password });
  draftSection(get("model-fields"), "model", () => JSON.stringify([models.modelInput().value, models.effort()]), data => {
    const [value, effort] = JSON.parse(data);
    models.restore(value, effort);
  }, false);
  let readHeaders: ReturnType<typeof buildHeaders>;
  let driver: OfficialDriver | "native" = "native";
  let preset: PresetId | undefined;
  let initial = true;
  let dirty = false;
  let requested = "";
  let generatedKey = "";
  const reusePicker = instanceChoice(t("复用已有连接", "Reuse a saved connection"),
    () => !!connection() && !provider && !dirty, async () => sourceOf()?.read(), reuse);
  sources.before(reusePicker.root);
  const keyChoice = offerOption(key, "key", sourceOf, () => [generatedKey]);
  const advancedChoices = [keyChoice, offerOption(url, "baseURL", sourceOf),
    offerOption(path, "completionPath", sourceOf, () => [requestPaths[protocol.value]]),
    offerOption(version, "anthropicVersion", sourceOf),
    offerOption(input("lang"), "LANG", sourceOf), offerOption(input("lc"), "LC_ALL", sourceOf)];
  const check = officialSetup(get("check"), connection, (): OfficialSetupProduct | undefined =>
    (driver === "codex" || driver === "antigravity") && login.mode.value === "local" && !official.hidden
      && live.isDefault() ? driver : undefined, program);
  const live = officialDiscovery({
    connection, program, check, models: models.official, product: () => localProduct(driver, login.mode.value),
  });
  location.before(live.root);

  const search = element("input");
  search.type = "search";
  search.placeholder = t("搜索全部接入方式，如 Codex、Gemini 或 URL", "Search all connections, e.g. Codex, Gemini or URL");
  search.setAttribute("aria-label", search.placeholder);
  const categories = element("div", "", "source-list setup-categories");
  const back = element("button", t("返回接入方式", "Back to connection methods"), "quiet");
  back.type = "button";
  const empty = element("p", t("没有匹配项，请换个关键词。", "No matches. Try another keyword."), "setup-hint");
  empty.setAttribute("role", "status");
  sources.append(search, back, categories, empty);
  const groups = new Map<HTMLButtonElement, HTMLElement>();
  let category: HTMLButtonElement | undefined;

  function browse(selected?: HTMLButtonElement) {
    category = selected;
    const query = search.value.toLowerCase().trim().split(/\s+/);
    const searching = !!query[0];
    categories.hidden = searching || !!category;
    back.hidden = !categories.hidden;
    let matches = 0;
    for (const [button, section] of groups) {
      section.hidden = !searching && category !== button;
      if (section.hidden) continue;
      let found = false;
      for (const item of Array.from(section.querySelectorAll("button"))) {
        item.hidden = !query.every(word => item.dataset.keywords!.includes(word));
        if (item.hidden) continue;
        matches++;
        found = true;
      }
      section.hidden = !found;
    }
    empty.hidden = !searching || matches > 0;
  }
  function backToMethods() {
    const focus = category ?? search;
    search.value = "";
    browse();
    focus.focus();
  }
  back.onclick = backToMethods;
  search.oninput = event => {
    // Filtering is local to the directory, never a settings edit.
    event.stopPropagation();
    browse();
  };
  search.onkeydown = event => {
    if (event.isComposing || event.keyCode === 229 || event.repeat) return;
    if (event.key === "Enter" || event.key === "ArrowDown") {
      event.preventDefault();
      sources.querySelector<HTMLButtonElement>(".setup-categories:not([hidden]) button, section:not([hidden]) button:not([hidden])")?.focus();
    }
  };
  function sourceGroup(icon: "terminal" | "key" | "tune", title: string, description: string, hint: string, items: Record<string, string>) {
    const method = element("button");
    method.type = "button";
    const text = element("span", title);
    text.append(element("small", description));
    method.append(starIcon(icon), text);
    categories.append(method);
    const section = element("section");
    const buttons = element("div", "", "source-list");
    groups.set(method, section);
    method.onclick = () => {
      browse(method);
      buttons.querySelector("button")!.focus();
    };
    for (const [value, name] of Object.entries(items)) {
      const button = element("button", name);
      markModel(button, Object.hasOwn(officialProducts, value) ? value as keyof typeof officialProducts
        : Object.hasOwn(commandPresets, value) ? "local-command" : "native");
      button.type = "button";
      button.dataset.keywords = [value, name, title, Object.hasOwn(commandPresets, value) ? "ACP" : "",
        value === "local-command" ? commandPresets["local-command"].name : "",
        Object.hasOwn(presets, value) ? "API" : "", value === "antigravity" ? "agy" : ""].join(" ").toLowerCase();
      button.onclick = event => {
        if (!event.isTrusted || event.detail > 1 || !connection() || provider || section.hidden || button.hidden) return;
        provider = value;
        sourceButton = button;
        get("provider-name").textContent = title + " · " + name;
        chooseProvider();
        sources.dispatchEvent(new Event("input", { bubbles: true }));
        (adapter ? command.program : preset ? models.password : provider === "custom" ? protocol : login.mode.disabled ? login.permissions.mode : login.mode).focus();
      };
      buttons.append(button);
    }
    section.append(element("h3", title), element("p", hint, "setup-hint"), buttons);
    sources.append(section);
  }
  const { "local-command": other, ...builtins } = officialProducts;
  sourceGroup("terminal", t("已安装的助手", "Installed assistants"), t("使用本机的 Codex、Claude Code 等程序", "Use a local program such as Codex or Claude Code"),
    t("这里列出支持的助手，尚未检查安装。ACP 仅预填参数，需核对并信任程序。", "Installation has not been checked. ACP only prefills arguments. Review and trust the program before use."),
    { ...builtins, ...Object.fromEntries(Object.entries(commandPresets).filter(([id]) => id !== "local-command")
      .map(([id, preset]) => [id, preset.name + " (ACP)"])) });
  sourceGroup("key", t("API 直连", "Direct API"), t("使用 OpenAI、Anthropic 等服务的密钥", "Use an API key from OpenAI, Anthropic or another service"),
    t("核对服务地址后，可用密钥查询账号模型或手填模型名。", "Check the service URL, then fetch account models with your key or enter a model name."),
    Object.fromEntries(Object.entries(presets).map(([id, preset]) => [id, preset.name])));
  sourceGroup("tune", t("自定义", "Custom"), t("指定服务地址或 ACP 程序", "Specify a service URL or ACP program"),
    t("保存后可在「提供方」手动检查连接。", "Check the connection manually under Providers after saving."),
    { custom: t("自定义 URL", "Custom URL"), "local-command": other });
  change.textContent = t("返回选择", "Back to choices");
  selection.prepend(element("legend", t("3 · 选择模型", "3 · Choose a model")));
  change.onclick = event => {
    if (event.detail > 1 || !connection() || !provider) return;
    const reset = () => {
      if (!connection()) return;
      provider = "";
      chooseProvider();
      sources.dispatchEvent(new Event("input", { bubbles: true }));
      sourceButton.focus();
    };
    if (!protect(reset)) reset();
  };

  function automatic() {
    return preset && url.value === presets[preset].baseURL && protocol.value === presets[preset].protocol
      && !path.value && !version.value && !format.value && !headers.querySelector(".provider-reference") ? preset : undefined;
  }
  function update() {
    const ack = connection();
    const local = (ack?.mode === "persistent");
    if (adapter && ack) command.sync();
    if (!adapter && driver !== "native" && ack) {
      login.show(driver);
      picker.sync();
      get("program-hint").textContent = driver === "acp" ? t("请选择官方 .exe 或填写绝对路径。",
        "Choose the official .exe or enter its absolute path.")
        : locale === "zh-CN"
          ? `可选择可信的 .exe，也可填写 ${officialPrograms[driver]} 或绝对路径。`
          : `Choose a trusted .exe or enter ${officialPrograms[driver]} or an absolute path.`;
    }
    if (document.hidden || document.activeElement !== program) {
      void live.update();
      void check.update();
    }
    const secret = !http.hidden && !!models.password.value;
    const bind = initial || main.checked;
    const segment = segmentValue();
    const ref = id.value.trim() + "/" + segment;
    const noList = !adapter && driver !== "native" && !!segment && local === false;
    const mainOnly = noList && initial && login.implicitIsolation();
    if (!form.hidden) {
      save.hidden = !provider;
      save.className = adapter || !official.hidden && login.permissions.mode.value === "full" || !initial && bind
        ? "warning" : "primary";
      if (ack) save.disabled = adapter ? !canConfigureACP(ack) : !official.hidden && login.permissions.blocked();
    }
    save.textContent = selecting() ? t("创建并选用", "Create and use")
      : !bind && !segment ? t("仅添加连接", "Add connection only")
      : mainOnly ? t("仅设为主模型", "Set as main model only")
      : bind ? t("添加并设为主模型", "Add and set as main model") : t("添加模型", "Add model");
    get("model-title").textContent = initial ? t("选择默认主模型", "Choose default main model") : t("选择模型", "Choose model");
    get("reference").classList.toggle("warning", noList);
    get("reference").textContent = mainOnly ? (locale === "zh-CN"
      ? `本次连接只能将 ${ref} 设为主模型，无法保存官方模型目录。`
      : `This connection can only set ${ref} as the main model. It can’t save the official model catalog.`)
      : noList ? t("本次连接不支持保存官方模型目录，请重新连接支持配置修改的持久 Core。",
        "Can’t save the official model catalog. Reconnect to a Core that allows configuration changes in persistent mode.")
      : bind ? segment ? (locale === "zh-CN" ? `将 ${ref} 设为主模型。` : `Set ${ref} as the main model.`) : t("请选择主模型或手填模型名。", "Choose a main model or enter a model name.")
      : segment && driver !== "native" ? (locale === "zh-CN"
        ? `将添加 ${ref}，原主模型不变。仍可手填其他模型名。`
        : `Add ${ref} and keep the current main model. You can still enter other model names.`)
      : segment ? (locale === "zh-CN"
        ? `将添加 ${ref}，原主模型不变。此连接仅接受已添加的模型。`
        : `Add ${ref} and keep the current main model. This connection accepts only saved models.`)
      : selecting() ? t("请选择要创建并选用的模型。", "Choose a model to create and use.")
      : t("不选模型时只添加连接，保留模型名透传。原主模型不变。",
        "Leave the model blank to add just the connection. Model names will pass through and the main model will stay the same.");
    const fetch = automatic() ? t("输入密钥后，点「获取账号模型」向上方地址查询。",
      "After entering your key, click Fetch account models to query the URL above.") : t("自定义配置生效后可按需联网发现。",
      "Once the custom configuration is active, you can request model discovery.");
    get("key-hint").textContent = fetch + (secret
      ? t("确认添加后再保存本地密钥，不覆盖已有值。",
        " The local key will be saved after you confirm the addition. Existing values won’t be overwritten.")
      : t("密钥可稍后补充。", " You can add a key later."));
  }

  function newKey() {
    generatedKey = independentKey(provider);
    key.value = preset ? generatedKey : "";
    keyChoice.refresh();
    key.placeholder = t("输入密钥时自动使用独立变量名",
      "A unique variable name is generated when you enter a key");
  }
  function showProtocol() {
    path.placeholder = requestPaths[protocol.value];
    protocolFields.update();
    for (const choice of advancedChoices) choice.refresh();
  }
  function chooseProvider() {
    live.reset();
    const value = provider;
    sources.hidden = !!value;
    reusePicker.root.hidden = !!value || initial || !!requested || selecting() || !sourceOf();
    get("chosen").hidden = !value;
    get("title").textContent = value ? t("2 · 配置连接", "2 · Configure connection") : t("1 · 选择接入方式", "1 · Choose a connection method");
    const product = Object.hasOwn(officialProducts, value) ? value as keyof typeof officialProducts : undefined;
    preset = Object.hasOwn(presets, value) ? value as PresetId : undefined;
    adapter = Object.hasOwn(commandPresets, value);
    command.root.hidden = command.root.disabled = !adapter;
    command.reset(adapter ? commandPresets[value as keyof typeof commandPresets].args : []);
    get("model-fields").hidden = adapter;
    driver = adapter || product === "kimi-code" || product === "local-command" ? "acp" : product ?? "native";
    const fresh = providerMetadata(driver === "native" ? {} : { driver });
    metadata.root.replaceWith(fresh.root);
    metadata = fresh;
    selection.hidden = selection.disabled = !value;
    http.disabled = http.hidden = options.disabled = options.hidden = !value || driver !== "native";
    official.disabled = official.hidden = locales.disabled = locales.hidden = !product || adapter;
    const base = value === "custom" ? "http" : value;
    // A saved catalog can be unavailable or paged. Give each new connection
    // its own default ID. The save path still checks that the ID is unused.
    id.value = requested || (initial || !base ? base : base + "-" + crypto.getRandomValues(new Uint32Array(1))[0].toString(36));
    get("reuse").hidden = initial || !!value || selecting() || !reusePicker.root.hidden;
    main.checked = false;
    get("main-label").hidden = initial;
    advanced.open = false;
    get("custom").hidden = !!preset;
    url.value = preset ? presets[preset].baseURL : "";
    url.defaultValue = url.value;
    protocol.value = preset ? presets[preset].protocol : "openai-chat";
    path.value = format.value = version.value = input("lang").value = input("lc").value = "";
    headers.replaceChildren();
    readHeaders = buildHeaders(headers, sourceOf);
    for (const field of [key, url, path, version, input("lang"), input("lc")]) field.hidden = true;
    newKey();
    key.defaultValue = key.value;
    showProtocol();
    login.reset();
    picker.status.textContent = "";
    program.value = driver === "native" ? "" : officialPrograms[driver];
    location.open = false;
    program.placeholder = t("本机 .exe 的绝对路径", "Absolute path to a local .exe");
    if (driver !== "native") {
      get("first-turn").hidden = !initial && driver !== "antigravity";
      get("first-turn").textContent = firstTurnHint(driver);
    }
    get("endpoint").textContent = adapter ? t("先用程序默认模型（@default）。添加连接并检查后，可选择程序提供的模型、模式和推理强度。",
      "Start with the program default (@default). Add and check the connection to see available models, modes and reasoning levels.") : preset ? presets[preset].baseURL : "";
    models.reset(product ?? preset, automatic());
  }

  form.onsubmit = event => event.preventDefault();
  program.onblur = update;
  form.addEventListener("change", event => {
    if (event.target !== login.mode && event.target !== program) return;
    update();
  });
  form.oninput = event => {
    const field = event.target;
    dirty = field !== sources && !!provider;
    form.querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>("input:invalid, select:invalid, textarea:invalid")
      .forEach(node => node.setCustomValidity(""));
    if (field === login.mode) live.reset(true);
    if (field === program) live.reset();
    if (field === protocol || field === version || field === format) showProtocol();
    if (field === id && key.value === generatedKey) newKey();
    if (driver === "native" && (field === id || field === protocol || field === url || field instanceof Element && options.contains(field))) {
      models.retarget(automatic());
    }
    update();
  };

  function httpFields(): ProviderFields | undefined {
    if (!protocolFields.valid()) return;
    const baseURL = url.value.trim();
    if (!validBaseURL(baseURL)) return invalid(url, t("请输入 HTTP(S) 基址，不含登录信息、查询参数或片段。",
      "Enter an HTTP(S) base URL without credentials, a query or a fragment."));
    const fields: OptionsFields = { baseURL };
    const password = models.password;
    if (password.value && !validSecret(password.value)) {
      return invalid(password, t("请填写单行密钥，不含首尾空白、控制字符或引用。",
        "Enter a single-line key without surrounding whitespace, control characters or references."));
    }
    const name = key.value || (password.value && generatedKey);
    if (name) {
      if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name)) return invalid(key, t("只填变量名，使用字母、数字或下划线，首字符不能是数字。",
        "Enter only the variable name. Use letters, digits and underscores. Don’t start with a digit."));
      fields.apiKey = `{env:${name}}`;
    }
    if (!readHeaders(fields)) return;
    const custom = path.value.trim();
    if (custom) {
      const error = pathError(custom, protocol.value);
      if (error) return invalid(path, error);
      fields.completionPath = custom;
    }
    if (format.value) fields.responseFormat = format.value;
    if (version.value) fields.anthropicVersion = version.value;
    return { protocol: protocol.value, options: fields };
  }

  function officialFields(driver: OfficialDriver, name: string, segment: string): ProviderFields | undefined {
    const auth = login.read(driver);
    if (!auth) return;
    const list = (connection()?.mode === "persistent");
    if (segment) {
      const error = officialModelError(driver, segment);
      if (error) return invalid(models.modelInput(), error);
      if (!list && !(initial && login.implicitIsolation())) {
        return invalid(models.modelInput(), t("本次连接无法保存官方模型目录，请重新连接支持配置修改的持久 Core。",
          "This connection can’t save the official model catalog. Reconnect to a Core that allows configuration changes in persistent mode."));
      }
    }
    if (!validOfficialId(name)) {
      return invalid(id, t("以小写字母开头，限小写字母、数字、下划线和连字符，最多 64 位，避开系统保留名。",
        "Start with a lowercase letter. Use up to 64 lowercase letters, digits, underscores or hyphens. Avoid reserved system names."));
    }
    const executable = program.value.trim();
    if (!validProgram(driver, executable)) return invalid(program, nativeProgramHint
      + t("也可使用该后端的默认程序名，路径不能包含 .. 段。", " You can also use the backend’s default name. Paths cannot contain .. segments."));
    const effort = models.effort();
    if (effort && !canDiscover(connection())) return invalid(models.modelInput(), t("本次连接无法保存推理强度，请重新连接或清除偏好。",
      "Can’t save reasoning effort on this connection. Reconnect or clear the preference."));
    const current = live.result();
    const supported = segment && list && discoveredEfforts(connection(), current, [segment]);
    if (effort && (current?.state !== "ok" || !current.models.some(m => m.id === segment && m.efforts?.includes(effort)))) {
      return invalid(models.modelInput(), t("当前程序未列出这个档位，请重新选择推理强度或沿用官方设置。",
        "This program didn’t list that level. Choose another reasoning level or use the program default."));
    }
    const env: ProviderLocale = {};
    for (const [locale, node] of [["LANG", input("lang")], ["LC_ALL", input("lc")]] as const) {
      if (!node.value) continue;
      if (node.value !== `{env:${locale}}` && /\0|\{(?:env|file):/.test(node.value)) {
        return invalid(node, t("仅支持语言值或同名环境变量引用。",
          "Use a literal language value or a reference to an environment variable of the same name."));
      }
      env[locale] = node.value;
    }
    return { driver, executable, ...auth, ...(driver === "acp" ? { acp_profile: "kimi-code" as const } : {}),
      ...(segment && list ? { model_ids: [segment] } : {}),
      ...(supported ? { supported_efforts: supported } : {}),
      ...(effort ? { model_efforts: { [segment]: effort } } : {}),
      ...(Object.keys(env).length ? { env } : {}) };
  }

  function read(expected_revision: string): ConfigInitParams | ConfigApplyParams | undefined {
    if (!provider) return;
    const name = id.value.trim();
    const bind = initial || main.checked;
    const segment = segmentValue();
    if (!name || /[\/\p{Cc}]/u.test(name)) return invalid(id, t("请填写实例 ID，不能包含 / 或控制字符。",
      "Enter an instance ID without slashes or control characters."));
    if (((bind || selecting()) && !segment) || /\p{Cc}/u.test(segment)) return invalid(models.modelInput(), t("请选用或输入有效模型名。", "Select or enter a valid model name."));
    if (adapter && !validOfficialId(name)) return invalid(id, t("请使用小写字母开头的有效实例 ID，最多 64 位。",
      "Use a valid instance ID starting with a lowercase letter, up to 64 characters."));
    const fields = adapter ? command.read() : driver === "native" ? httpFields() : officialFields(driver, name, segment);
    if (adapter && fields?.driver === "acp") fields.model_ids = ["@default"];
    if (!fields) return;
    Object.assign(fields, metadata.read());
    const ref = name + "/" + segment;
    if (initial) return { expected_revision, provider: { id: name, fields }, main: ref };
    const ops: ConfigOperation[] = [{ op: "put_provider", provider_id: name, fields }];
    if (bind) ops.push({ op: "set_binding", slot: "main", ref });
    else if (driver === "native" && segment) ops.push({ op: "put_model", provider_id: name, model_key: segment, fields: {} });
    return { expected_revision, ops };
  }

  return {
    read, focus: () => (provider ? change : search).focus(),
    back() {
      if (!connection() || provider || back.hidden) return false;
      backToMethods();
      return true;
    },
    dirty: () => dirty || !http.hidden && !!models.password.value, update,
    source: () => provider, authorizeCommand: command.authorized,
    generatedKey: () => generatedKey,
    restored(original?: string) {
      dirty = true;
      if (adapter) command.revoke();
      if (original) generatedKey = original;
      models.restorePreset(automatic());
      showProtocol();
      update();
    },
    restoreSecret(value: string, original: string) {
      if (key.value === generatedKey) key.value = original;
      generatedKey = original;
      models.password.value = value;
      update();
    },
    detachSecret() {
      models.password.value = "";
      update();
    },
    secret: () => models.password.value,
    clear() { live.stop(); models.clear(); },
    stop() { live.stop(); models.stop(); },
    hasSecret: () => !http.hidden && !!models.password.value,
    // The setting owner calls this only with the second (credential_set)
    // receipt, before it closes the setup form or changes the active view.
    credentialSaved(guard: WriteGuard, receipt: ConfigWriteReceipt) {
      if (!guard.current() || http.hidden) return;
      const saved = { provider_id: id.value.trim(), saved_revision: receipt.saved_revision };
      onCredentialSaved?.(saved);
      return saved;
    },
    begin(first: boolean, requestedId = "") {
      initial = first;
      requested = requestedId;
      dirty = false;
      provider = "";
      search.value = "";
      browse();
      chooseProvider();
    },
    duplicate() {
      advanced.open = true;
      id.focus();
      invalid(id, t("此 ID 已被占用。可在「提供方」中复用连接，或改用其他 ID。",
        "That ID is taken. Reuse a connection in Providers or choose a different ID."));
    },
  };
}
