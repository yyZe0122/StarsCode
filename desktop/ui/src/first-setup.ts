import { officialProducts, officialPrograms, presets } from "./model-presets";
import { canDiscover, discoveredEfforts, localProduct, officialDiscovery } from "./official-discovery";
import { officialSetup } from "./official-setup";
import { setupModels, validSecret } from "./setup-models";
import { element } from "./turn";
import type {
  ConfigApplyParams, ConfigInitParams, ConfigOperation, Negotiated, OfficialDriver,
  AuthMode, OfficialSetupProduct, OptionsFields, PresetId, ProviderFields, ProviderLocale, ProviderView,
} from "./types";

export const requestPaths: Record<string, string> = {
  "openai-chat": "/v1/chat/completions",
  "openai-responses": "/v1/responses",
  "anthropic-messages": "/v1/messages",
  "gemini-generate-content": "/v1beta/models/{model}:generateContent",
};

export function firstTurnHint(driver: OfficialDriver) {
  if (driver === "antigravity") return "仅安装桌面应用不够，还需 agy。请在 Antigravity CLI 1.5.30 的 /config 中选 Default。仅支持无额外系统规则的 agent 文本对话，需现场批准的操作默认拒绝。";
  return `首轮请核对主模型和对应后端（${driver}），使用 agent 模式。`;
}

export function officialModelError(driver: OfficialDriver, id: string) {
  if (!id || /^\p{White_Space}|\p{White_Space}$|[\p{Cc}\p{Cs}\\{}]|:\/|^\//u.test(id) || id.split("/").includes("..")) {
    return "请填写原始模型 ID，可含斜线，不含首尾空白、控制字符、路径或外部引用。";
  }
  if ((driver === "claude" || driver === "antigravity") && id.startsWith("-")) return "此程序的模型名不能以 - 开头。";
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
    return "请填写以 / 开头的路径，不含主机名、查询参数或片段。";
  }
  if (protocol === "gemini-generate-content" && (!path.includes("{model}") || !path.includes(":generateContent"))) {
    return "Gemini 请求路径须包含 {model} 和 :generateContent。";
  }
}

export function validOfficialId(name: string) {
  return /^[a-z][a-z0-9_-]{0,63}$/.test(name) && !/^(con|prn|aux|nul|com[1-9]|lpt[1-9])$/.test(name);
}

export function validProgram(driver: OfficialDriver, executable: string) {
  return (!!executable && executable === officialPrograms[driver])
    || (/^(?:[a-zA-Z]:[\\/]|[\\/]{2}[^\\/]+[\\/][^\\/]+)/.test(executable)
      && !executable.split(/[\\/]/).includes("..") && !executable.includes("{file:"));
}

export function officialLogin(root: HTMLElement, connection: () => Negotiated | undefined, saved?: ProviderView) {
  const label = element("label", "接入账号 · 登录范围");
  const mode = element("select");
  const local = new Option("本机官方登录", "local");
  const isolated = new Option("按实例隔离", "isolated");
  mode.append(local, isolated);
  const hint = element("p", "", "setup-hint");
  label.append(mode);
  root.prepend(label, hint);
  const implicit = (driver: OfficialDriver) => driver === "antigravity" ? "local" : "isolated";
  const original = saved?.auth_mode ?? (saved?.driver ? implicit(saved.driver) : "local");
  mode.value = original;
  let useImplicitIsolation = false;
  const available = () => connection()?.capabilities.includes("official_local_auth");

  function show(driver: OfficialDriver) {
    const onlyLocal = driver === "antigravity";
    local.disabled = !available();
    isolated.disabled = onlyLocal || local.disabled && !!saved && original === "local";
    mode.disabled = onlyLocal && !local.disabled && mode.value === "local";
    hint.textContent = local.disabled && onlyLocal ? "Antigravity CLI 需要 official_local_auth，请重新连接支持该能力的 Core。"
      : local.disabled && isolated.disabled ? "本次连接无法保存登录方式，请重新连接支持本机登录的 Core。"
      : local.disabled && mode.value === "local" ? "本次连接不支持本机登录。请重新连接，或明确选择按实例隔离。"
      : onlyLocal && mode.value !== "local" ? "Antigravity CLI 仅支持本机登录，请先确认更改登录方式。"
      : mode.value === "local" ? "请先在官方程序登录。同产品实例可能共用账号、设置和历史，无法确认登录者身份。"
        + (driver === "codex" ? "沿用本机服务商和模型设置。" : "")
      : local.disabled && !saved && !useImplicitIsolation ? "本次连接无法保存已选的登录方式，请重新连接。"
      : "使用此实例独立的登录目录，需单独登录。" + (driver === "codex" ? "隔离登录需 Codex CLI 0.171.0。" : "")
        + (local.disabled ? "本次连接只支持默认隔离，不写登录方式。" : "");
    mode.onchange = () => {
      useImplicitIsolation = !available() && mode.value === "isolated";
      show(driver);
    };
  }

  function read(driver: OfficialDriver): { auth_mode?: AuthMode } | undefined {
    const selected = mode.value as AuthMode;
    if (driver === "antigravity" && selected !== "local") return invalid(mode, "请明确选择本机官方登录。");
    // Only patch a changed scope. A driver switch can change the implicit
    // default, so compare against what Core would use after merging.
    const unchanged = saved && selected === original && selected === (saved.auth_mode ?? implicit(driver));
    if (!available()) {
      if (driver !== "antigravity" && selected === "isolated" && (saved ? unchanged : useImplicitIsolation)) return {};
      return invalid(mode, "本次连接缺少 official_local_auth，请重新连接后保存。");
    }
    return unchanged ? {} : { auth_mode: selected };
  }
  return {
    show, read, mode, implicitIsolation: () => useImplicitIsolation,
    reset() { mode.value = original; useImplicitIsolation = false; },
  };
}

export function invalid(input: HTMLInputElement | HTMLSelectElement, message: string) {
  for (let details = input.closest("details"); details; details = details.parentElement?.closest("details") ?? null) {
    details.open = true;
  }
  input.setCustomValidity(message);
  input.reportValidity();
  return undefined;
}

export function createFirstSetup(form: HTMLFormElement, connection: () => Negotiated | undefined,
  buildHeaders: (root: HTMLElement) => (options: OptionsFields) => boolean | undefined) {
  const get = <T extends HTMLElement = HTMLElement>(name: string) => form.querySelector<T>("#setup-" + name)!;
  const input = (name: string) => get<HTMLInputElement>(name);
  const sources = get("sources");
  const change = get<HTMLButtonElement>("change");
  let provider = "";
  let changing = false;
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
  const login = officialLogin(official, connection);
  const program = input("executable");
  const location = get<HTMLDetailsElement>("program");
  const selection = get<HTMLFieldSetElement>("selection");
  const options = get<HTMLFieldSetElement>("options");
  const locales = get<HTMLFieldSetElement>("locales");
  const advanced = get<HTMLDetailsElement>("advanced");
  const headers = get("headers");
  const save = document.getElementById("settings-save") as HTMLButtonElement;
  const models = setupModels(form, connection, update);
  let readHeaders: ReturnType<typeof buildHeaders>;
  let driver: OfficialDriver | "native" = "native";
  let preset: PresetId | undefined;
  let initial = true;
  let dirty = false;
  let requested = "";
  let generatedKey = "";
  const check = officialSetup(get("check"), connection, (): OfficialSetupProduct | undefined =>
    (driver === "codex" || driver === "antigravity") && login.mode.value === "local" && !official.hidden
      && live.isDefault() ? driver : undefined);
  const live = officialDiscovery({
    connection, program, check, models: models.official, product: () => localProduct(driver, login.mode.value),
  });
  location.before(live.root);

  function sourceGroup(title: string, hint: string, items: Record<string, string>) {
    const section = element("section");
    const buttons = element("div", "", "source-list");
    for (const [value, name] of Object.entries(items)) {
      const button = element("button", name);
      button.type = "button";
      button.onclick = event => {
        if (!event.isTrusted || event.detail > 1 || !connection() || provider) return;
        provider = value;
        get("provider-name").textContent = title + " · " + name;
        chooseProvider();
        sources.dispatchEvent(new Event("input", { bubbles: true }));
        (preset ? models.password : provider === "custom" ? protocol : login.mode.disabled ? change : login.mode).focus();
        void live.update(true);
      };
      buttons.append(button);
    }
    section.append(element("h3", title), element("p", hint, "setup-hint"), buttons);
    sources.append(section);
  }
  sourceGroup("本机官方程序", "先在官方程序登录。选择支持查询的程序后，会获取该程序的版本和模型，可能联网。", officialProducts);
  sourceGroup("API 直连", "使用账号密钥接入服务，也可填写自定义地址。", {
    ...Object.fromEntries(Object.entries(presets).map(([id, preset]) => [id, preset.name])),
    custom: "自定义 URL",
  });
  function resetChange() {
    changing = false;
    change.textContent = "更换来源";
  }
  change.onclick = event => {
    if (event.detail > 1 || !connection()) return;
    if (!changing) {
      changing = true;
      change.textContent = "清空当前填写并更换";
      return;
    }
    provider = "";
    chooseProvider();
    sources.dispatchEvent(new Event("input", { bubbles: true }));
    sources.querySelector("button")!.focus();
  };

  function automatic() {
    return preset && url.value === presets[preset].baseURL && protocol.value === presets[preset].protocol
      && !path.value && !version.value && !format.value && !headers.querySelector(".provider-reference") ? preset : undefined;
  }
  function update() {
    const ack = connection();
    const local = ack?.capabilities.includes("official_local_auth");
    if (driver !== "native" && ack) {
      login.show(driver);
      get("program-hint").textContent = driver === "acp" ? "请指定官方原生程序的绝对路径。"
        : "可填写 " + officialPrograms[driver] + " 或可信原生程序的绝对路径。手填路径请保存后再查询。";
    }
    // A path edit commits on change. Don't offer a retry under the pointer
    // while blur is about to turn that same button into Cancel.
    if (document.hidden || document.activeElement !== program) {
      void live.update();
      void check.update();
    }
    const secret = !http.hidden && !!models.password.value;
    const bind = initial || main.checked;
    const segment = models.model();
    const ref = id.value.trim() + "/" + segment;
    const noList = driver !== "native" && !!segment && local === false;
    const mainOnly = noList && initial && login.implicitIsolation();
    if (!form.hidden) save.hidden = !provider;
    save.textContent = !bind && !segment ? "仅添加连接" : mainOnly ? "仅设为主模型" : bind ? "添加并设为主模型" : "添加模型";
    get("model-title").textContent = initial ? "选择默认主模型" : "选择模型";
    get("reference").classList.toggle("warning", noList);
    get("reference").textContent = mainOnly ? `本次连接只能将 ${ref} 设为主模型，无法保存官方模型目录。`
      : noList ? "本次连接不支持保存官方模型目录，请重新连接支持 official_local_auth 的 Core。"
      : bind ? segment ? `将 ${ref} 设为主模型。` : "请选择主模型或手填模型名。"
      : segment && driver !== "native" ? `将添加 ${ref}，原主模型不变。仍可手填其他模型名。`
      : segment ? `将添加 ${ref}，原主模型不变。此连接仅接受已添加的模型。`
      : "不选模型时只添加连接，保留模型名透传。原主模型不变。";
    const fetch = automatic() ? "输入密钥后按回车或移到模型框，将向上方地址查询一次账号模型。" : "自定义配置请保存后按需联网发现。";
    get("key-hint").textContent = fetch + (secret
      ? "确认添加后再保存本地密钥，不覆盖已有值。"
      : "密钥可稍后补充。");
  }

  function newKey() {
    // Never derive the whole key from a user-editable ID. Removed instances
    // can leave local values behind and Windows folds the case of env names.
    const suffix = Array.from(crypto.getRandomValues(new Uint32Array(2)), n => n.toString(16).padStart(8, "0")).join("");
    generatedKey = "STARSCODE_" + provider.replaceAll("-", "_").toUpperCase() + "_" + suffix + "_API_KEY";
    key.value = preset ? generatedKey : "";
    key.placeholder = "输入密钥时自动使用独立变量名";
  }
  function showProtocol() {
    path.placeholder = requestPaths[protocol.value];
    format.disabled = format.closest("label")!.hidden = protocol.value !== "openai-chat";
    version.disabled = version.closest("label")!.hidden = protocol.value !== "anthropic-messages";
    if (format.disabled) format.value = "";
    if (version.disabled) version.value = "";
  }
  function chooseProvider() {
    live.reset();
    const value = provider;
    resetChange();
    sources.hidden = !!value;
    get("chosen").hidden = !value;
    get("title").textContent = value ? "模型来源" : "选择接入方式";
    const product = Object.hasOwn(officialProducts, value) ? value as keyof typeof officialProducts : undefined;
    preset = Object.hasOwn(presets, value) ? value as PresetId : undefined;
    driver = !product ? "native" : product === "kimi-code" ? "acp" : product;
    selection.hidden = selection.disabled = !value;
    http.disabled = http.hidden = options.disabled = options.hidden = !value || driver !== "native";
    official.disabled = official.hidden = locales.disabled = locales.hidden = !product;
    const base = value === "custom" ? "http" : value;
    // A saved catalog can be unavailable or paged. Give each new connection
    // its own default ID. The save path still checks that the ID is unused.
    id.value = requested || (initial || !base ? base : base + "-" + crypto.getRandomValues(new Uint32Array(1))[0].toString(36));
    get("reuse").hidden = initial || !!value;
    main.checked = false;
    get("main-label").hidden = initial;
    advanced.open = false;
    get("custom").hidden = !!preset;
    url.value = preset ? presets[preset].baseURL : "";
    protocol.value = preset ? presets[preset].protocol : "openai-chat";
    path.value = format.value = version.value = input("lang").value = input("lc").value = "";
    headers.replaceChildren();
    readHeaders = buildHeaders(headers);
    newKey();
    showProtocol();
    login.reset();
    program.value = driver === "native" ? "" : officialPrograms[driver];
    location.open = driver === "acp";
    program.placeholder = "本机 .exe 的绝对路径";
    if (driver !== "native") {
      get("first-turn").hidden = !initial && driver !== "antigravity";
      get("first-turn").textContent = firstTurnHint(driver);
    }
    get("endpoint").textContent = preset ? presets[preset].baseURL : "";
    models.reset(product ?? preset, automatic());
  }

  form.onsubmit = event => event.preventDefault();
  program.onblur = update;
  form.addEventListener("change", event => {
    if (event.target !== login.mode && event.target !== program) return;
    update();
    if (event.isTrusted) void live.update(true);
  });
  form.oninput = event => {
    dirty = !!provider || !!requested;
    const field = event.target;
    form.querySelectorAll<HTMLInputElement | HTMLSelectElement>("input:invalid, select:invalid")
      .forEach(node => node.setCustomValidity(""));
    if (field === login.mode) live.reset(true);
    if (field === program) live.reset();
    resetChange();
    if (field === protocol) showProtocol();
    if (field === id && key.value === generatedKey) newKey();
    if (driver === "native" && (field === id || field === protocol || field === url || field instanceof Element && options.contains(field))) {
      models.retarget(automatic());
    }
    update();
  };

  function httpFields(): ProviderFields | undefined {
    const baseURL = url.value.trim();
    if (!validBaseURL(baseURL)) return invalid(url, "请输入 HTTP(S) 基址，不含登录信息、查询参数或片段。");
    const fields: OptionsFields = { baseURL };
    const password = models.password;
    if (password.value && !validSecret(password.value)) {
      return invalid(password, "请填写单行密钥，不含首尾空白、控制字符或引用。");
    }
    const name = key.value || (password.value && generatedKey);
    if (name) {
      if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name)) return invalid(key, "只填变量名，使用字母、数字或下划线，首字符不能是数字。");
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
    const list = connection()?.capabilities.includes("official_local_auth");
    if (segment) {
      const error = officialModelError(driver, segment);
      if (error) return invalid(models.modelInput(), error);
      if (!list && !(initial && login.implicitIsolation())) {
        return invalid(models.modelInput(), "本次连接无法保存官方模型目录，请重新连接支持 official_local_auth 的 Core。");
      }
    }
    if (!validOfficialId(name)) {
      return invalid(id, "以小写字母开头，限小写字母、数字、下划线和连字符，最多 64 位，避开系统保留名。");
    }
    const executable = program.value.trim();
    if (!validProgram(driver, executable)) return invalid(program, "请输入程序名或本机程序的绝对路径，不能包含 .. 路径段。");
    const effort = models.effort();
    if (effort && !canDiscover(connection())) return invalid(models.modelInput(), "本次连接无法保存推理强度，请重新连接或清除偏好。");
    const current = live.result();
    const supported = segment && list && discoveredEfforts(connection(), current, [segment]);
    if (effort && current?.state === "ok" && !current.models.some(m => m.id === segment && m.efforts?.includes(effort))) {
      return invalid(models.modelInput(), "当前程序未列出这个档位，请重新选择推理强度或沿用官方设置。");
    }
    const env: ProviderLocale = {};
    for (const [locale, node] of [["LANG", input("lang")], ["LC_ALL", input("lc")]] as const) {
      if (!node.value) continue;
      if (node.value !== `{env:${locale}}` && /\0|\{(?:env|file):/.test(node.value)) {
        return invalid(node, "仅支持语言值或同名环境变量引用。");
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
    const segment = models.model();
    if (!name || /[\/\p{Cc}]/u.test(name)) return invalid(id, "请填写实例 ID，不能包含 / 或控制字符。");
    if ((bind && !segment) || /\p{Cc}/u.test(segment)) return invalid(models.modelInput(), "请选用或输入有效模型名。");
    const fields = driver === "native" ? httpFields() : officialFields(driver, name, segment);
    if (!fields) return;
    const ref = name + "/" + segment;
    if (initial) return { expected_revision, provider: { id: name, fields }, main: ref };
    const ops: ConfigOperation[] = [{ op: "put_provider", provider_id: name, fields }];
    if (bind) ops.push({ op: "set_binding", slot: "main", ref });
    else if (driver === "native" && segment) ops.push({ op: "put_model", provider_id: name, model_key: segment, fields: {} });
    return { expected_revision, ops };
  }

  return {
    read, focus: () => (provider ? change : sources.querySelector("button")!).focus(), dirty: () => dirty, update,
    clear() { resetChange(); live.stop(); models.clear(); },
    stop() { live.stop(); models.stop(); },
    hasSecret: () => !http.hidden && !!models.password.value,
    takeSecret() {
      const value = models.password.value;
      models.clear();
      return value;
    },
    begin(first: boolean, requestedId = "") {
      initial = first;
      requested = requestedId;
      dirty = !!requestedId;
      provider = "";
      chooseProvider();
    },
    duplicate() {
      advanced.open = true;
      id.focus();
      invalid(id, "此 ID 已被占用。可在「已添加」中复用连接，或改用其他 ID。");
    },
  };
}
