import { t } from "./i18n";
import { firstTurnHint, invalid, officialConnection, pathError, requestPaths, validBaseURL, validOfficialId, validProgram } from "./first-setup";
import { commandFields } from "./acp-command";
import { canConfigureACP } from "./bridge";
import { acpProducts, officialProducts, officialPrograms } from "./model-presets";
import { discoveredEfforts, localProduct, officialDiscovery } from "./official-discovery";
import { officialRows } from "./official-list";
import { filePicker } from "./path-picker";
import { httpProtocol, offerOption, type SavedSource } from "./settings-choices";
import { element } from "./turn";
import type {
  ConfigOperation, CredentialRef, CredentialView, HttpProviderFields, Negotiated, OfficialDriver, OfficialProviderFields,
  OptionsFields, OptionsView, ProviderLocale, ProviderView,
} from "./types";

export function label(text: string, field: HTMLElement) {
  const node = element("label", text);
  node.append(field);
  return node;
}

export function row(...fields: HTMLElement[]) {
  const group = element("div", "", "setup-row");
  group.append(...fields);
  return group;
}

export function input(value = "", placeholder = "") {
  const node = element("input");
  node.autocomplete = "off";
  node.spellcheck = false;
  node.value = value;
  node.defaultValue = node.value;
  node.placeholder = placeholder;
  return node;
}

export function select(options: Record<string, string>) {
  const node = element("select");
  for (const [value, name] of Object.entries(options)) node.add(new Option(name, value));
  return node;
}

export function source(view: CredentialView) {
  if (!view.key) return {
    none: t("未设置", "Not set"), file: t("文件引用", "File reference"),
    literal: t("已有字面值", "Existing literal"), env: t("环境变量", "Environment variable"),
  }[view.source];
  return [`{env:${view.key}}`, view.local_set ? t("本地已设置", "Set locally") : t("本地未设置", "Not set locally"),
    view.process_override ? t("进程环境优先", "Process environment takes priority") : t("无进程覆盖", "No process override")].join(" · ");
}

// First setup already has its own optional API key field.
export function references(root: HTMLElement, sourceOf: SavedSource, provider?: { saved: OptionsView | undefined; changed: () => void }) {
  const saved = provider?.saved;
  const area = element("div", "", "provider-references");
  const add = element("button", t("添加请求头", "Add header"), "quiet");
  add.type = "button";
  if (provider) root.append(element("h3", t("凭据引用", "Credential references")),
    element("p", t("只填变量名，请勿填写密钥。绑定后可在第二步保存本地值。清除引用会保留本地密钥。",
      "Enter only the variable name. Save the local value in step two after binding. Clearing a reference keeps the local key."), "setup-hint"));
  root.append(area, add);

  function reference(name: string | undefined, view?: CredentialView) {
    const block = element("div", "", "provider-reference");
    const action = select({ keep: t("保留", "Keep"), bind: t("绑定环境变量", "Bind environment variable"), clear: t("清除引用", "Clear reference") });
    const key = input("", t("如 SERVICE_KEY", "e.g. SERVICE_KEY"));
    const env = label(t("环境变量名", "Environment variable name"), key);
    const header = input("", t("如 Authorization", "e.g. Authorization"));
    if (name !== "") {
      block.append(element("p", name ? t("请求头 · ", "Request header · ") + name : t("API 密钥", "API key")), element("p", view ? source(view) : t("未设置", "Not set"), "setup-hint"),
        row(label(t("操作", "Action"), action), env));
      action.onchange = () => { env.hidden = action.value !== "bind"; };
      env.hidden = true;
    } else {
      const cancel = element("button", t("撤销新增", "Undo addition"), "quiet");
      cancel.type = "button";
      cancel.onclick = () => {
        block.remove();
        entries.delete(entry);
        if (provider) provider.changed();
        else area.dispatchEvent(new Event("input", { bubbles: true }));
        add.focus();
      };
      action.value = "bind";
      block.append(row(label(t("请求头名称", "Header name"), header), env), cancel);
      offerOption(header, "header", sourceOf);
    }
    offerOption(key, "key", sourceOf, () => view?.key ? [view.key] : []);
    area.append(block);
    const entry = { name, action, key, header };
    return entry;
  }
  const api = provider && reference(undefined, saved?.apiKey);
  const entries = new Set(Object.entries(saved?.headers ?? {}).map(([name, view]) => reference(name, view)));
  add.onclick = () => {
    const entry = reference("");
    entries.add(entry);
    if (provider) provider.changed();
    else area.dispatchEvent(new Event("input", { bubbles: true }));
    entry.header.closest("label")!.querySelector("button")!.focus();
  };

  return (options: OptionsFields) => {
    const names = new Set<string>();
    const headers = new Map<string, CredentialRef>();
    for (const entry of api ? [api, ...entries] : entries) {
      const { name, header, action, key } = entry;
      const field = name || header.value;
      if (name === "" && (!/^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/.test(field) || Object.hasOwn(saved?.headers ?? {}, field))) {
        return invalid(header, t("请填写有效且未使用的请求头名称。已有请求头请在原行修改。",
          "Enter a valid, unused header name. Edit existing headers in their original rows."));
      }
      if (entry !== api && action.value !== "clear") {
        const lower = field.toLowerCase();
        if (names.has(lower)) return invalid(name ? action : header, t("请求头名称不区分大小写，请清除或修改重复项。",
          "Header names are case-insensitive. Remove or rename duplicates."));
        names.add(lower);
      }
      if (action.value === "keep") continue;
      if (action.value === "bind" && !/^[A-Za-z_][A-Za-z0-9_]*$/.test(key.value)) {
        return invalid(key, t("只填变量名，可用英文字母、数字和下划线，不能以数字开头。",
          "Use letters, digits and underscores for the variable name. Don’t start with a digit."));
      }
      const value: CredentialRef = action.value === "clear" ? "" : `{env:${key.value}}`;
      if (entry === api) options.apiKey = value;
      else headers.set(field, value);
    }
    if (headers.size) options.headers = Object.fromEntries(headers);
    return true;
  };
}

function httpFields(root: HTMLElement, provider: ProviderView, changed: () => void, sourceOf: SavedSource) {
  const saved = provider.options;
  const protocol = select({
    "openai-chat": "OpenAI Chat Completions", "openai-responses": "OpenAI Responses",
    "anthropic-messages": "Anthropic Messages", "gemini-generate-content": "Gemini Generate Content",
  });
  const current = [provider.protocol, provider.type && `type = ${provider.type}`].filter(Boolean).join(" · ");
  protocol.add(new Option(t("保留 · ", "Keep · ") + (current || t("默认 Chat", "Default Chat")), "keep"), 0);
  protocol.add(new Option(t("清除协议设置，恢复默认 Chat", "Clear protocol settings and restore default Chat"), ""));
  protocol.value = "keep";
  root.append(label(t("HTTP 协议", "HTTP protocol"), protocol));
  if (provider.type) root.append(element("p", t("重新选择协议将移除原有 type。", "Reselecting a protocol removes the original type."), "setup-hint"));

  // One flag covers both URL projections. A displayed origin is never an edit.
  const masked = saved?.url_redacted;
  function address(name: string, option: "baseURL" | "completionPath", value = "") {
    const field = input(masked ? "" : value);
    const group = element("div");
    const toggle = element("input");
    if (masked) {
      toggle.type = "checkbox";
      const replace = label(t("重填", "Replace ") + name, toggle);
      replace.className = "provider-replace";
      group.append(replace, element("p", t("显示值 · ", "Displayed value · ") + (value || t("无", "None")), "setup-hint"));
      field.disabled = true;
      toggle.onchange = () => { choice.trigger.disabled = field.disabled = !toggle.checked; };
    }
    group.append(label(name, field));
    const choice = offerOption(field, option, sourceOf, () => option === "completionPath" && field.placeholder.startsWith("/") ? [field.placeholder] : []);
    choice.trigger.disabled = field.disabled;
    return { group, field, edited: () => masked ? toggle.checked : field.value !== field.defaultValue };
  }
  if (masked) root.append(element("p", t("地址或路径已脱敏。仅勾选要替换的项，重填路径时留空可恢复默认。",
    "The URL or path is redacted. Select only the items you want to replace. Leave a replacement path blank to restore the default."), "setup-hint"));
  const url = address(t("API 基址", "API base URL"), "baseURL", saved?.baseURL);
  const path = address(t("请求路径", "Request path"), "completionPath", saved?.completionPath);
  url.field.placeholder = "https://…";
  function selectedProtocol() {
    const choice = protocol.value === "keep" ? httpProtocol(provider) : protocol.value;
    return choice || "openai-chat";
  }
  const updatePath = () => {
    const choice = selectedProtocol();
    path.field.placeholder = Object.hasOwn(requestPaths, choice) ? requestPaths[choice] : t("默认路径", "Default path");
  };
  protocol.onchange = updatePath;
  updatePath();
  const format = select({ "": t("默认", "Default"), auto: "auto", json_schema: "json_schema", json_object: "json_object" });
  if (saved?.responseFormat) {
    format.value = saved.responseFormat;
    if (format.selectedIndex === -1) format.add(new Option(t("保留 · ", "Keep · ") + saved.responseFormat, saved.responseFormat, true, true));
  }
  const version = input(saved?.anthropicVersion, t("默认 2023-06-01", "Default 2023-06-01"));
  root.append(row(url.group, path.group), row(label(t("响应格式（仅 Chat）", "Response format (Chat only)"), format), label(t("Anthropic 版本", "Anthropic version"), version)));
  offerOption(version, "anthropicVersion", sourceOf);
  const readReferences = references(root, sourceOf, { saved, changed });

  return (): HttpProviderFields | undefined => {
    const fields: HttpProviderFields = {};
    const options: OptionsFields = {};
    if (protocol.value !== "keep") {
      if (protocol.value !== provider.protocol) fields.protocol = protocol.value;
      if (provider.type) fields.type = "";
    }
    if (!saved || url.edited() || (!masked && !saved.baseURL)) {
      if (!validBaseURL(url.field.value)) return invalid(url.field, t("请输入有效的 HTTP(S) 基址，不含登录信息、查询参数或片段。",
        "Enter a valid HTTP(S) base URL without credentials, a query or a fragment."));
      options.baseURL = url.field.value;
    }
    if (path.edited()) {
      const custom = path.field.value;
      const error = custom && pathError(custom, selectedProtocol());
      if (error) return invalid(path.field, error);
      options.completionPath = custom;
    }
    if (format.value !== (saved?.responseFormat ?? "")) options.responseFormat = format.value;
    const selected = selectedProtocol();
    if (format.value && Object.hasOwn(requestPaths, selected) && selected !== "openai-chat") {
      return invalid(format, t("该协议不支持响应格式，请选择默认以清除。",
        "This protocol doesn’t support a response format. Select Default to clear it."));
    }
    if (version.value !== version.defaultValue) options.anthropicVersion = version.value;
    if (!readReferences(options)) return;
    if (Object.keys(options).length) fields.options = options;
    return fields;
  };
}

function officialFields(root: HTMLElement, provider: ProviderView, connection: () => Negotiated | undefined,
  driverField: HTMLSelectElement, sourceOf: SavedSource, revision?: string) {
  const login = officialConnection(root, connection, provider);
  const program = input(provider.executable);
  const picker = filePicker(program, connection, "official");
  const profile = select({ ...acpProducts, "": t("不指定（无法启动 ACP）", "Unspecified (ACP can’t start)") });
  if (provider.driver === "acp") profile.value = provider.acp_profile ?? "";
  const product = label(t("ACP 产品", "ACP product"), profile);
  const locales = { LANG: input(provider?.env?.LANG, t("如 zh_CN.UTF-8", "e.g. zh_CN.UTF-8")), LC_ALL: input(provider?.env?.LC_ALL, t("如 C", "e.g. C")) };
  const hint = element("p", "", "setup-hint");
  // Comparison and repair views don't own an active discovery target.
  const preview = element("details");
  preview.hidden = true;
  const live = revision ? officialDiscovery({
    connection, program, saved: { provider, revision },
    product: () => localProduct(driverField.value, login.mode.value),
    models(models) {
      preview.hidden = !models.length;
      const items = element("div", "", "official-models");
      items.append(...officialRows({
        driver: driverField.value, models, efforts: new Map(Object.entries(provider.model_efforts ?? {})),
        row(model) {
          const name = element("bdi", model.id);
          if (model.name && model.name !== model.id) name.append(" · ", model.name);
          return name;
        },
      }));
      preview.replaceChildren(element("summary", t("查看此版本的模型和强度", "View models and effort for this version")), items);
    },
  }) : undefined;
  if (live) {
    root.append(live.root, preview);
    for (const field of [driverField, login.mode, program]) {
      field.addEventListener("input", () => live.reset(field === login.mode));
      field.addEventListener("change", event => { if (event.isTrusted) void live.update(true); });
    }
  }
  root.append(label(t("本机可执行程序", "Local executable"), program), picker.button, picker.status, hint, product,
    row(label("LANG", locales.LANG), label("LC_ALL", locales.LC_ALL)),
    element("p", t("语言项只接受字面量或同名引用，如 {env:LANG}。清空原值会写入空字符串。",
      "Enter a literal language value or a same-name reference such as {env:LANG}. Clearing the original value writes an empty string."), "setup-hint"));
  offerOption(locales.LANG, "LANG", sourceOf);
  offerOption(locales.LC_ALL, "LC_ALL", sourceOf);

  function show(driver: OfficialDriver) {
    login.show(driver);
    picker.sync();
    product.hidden = driver !== "acp";
    program.placeholder = driver === "acp" ? t("本机原生程序的绝对路径", "Absolute path to a local native executable")
      : officialPrograms[driver] + t(" 或本机原生程序的绝对路径", " or an absolute local executable path");
    hint.textContent = (provider.acp_profile && driver !== "acp" ? t("更换后端将清除 ACP 产品设置。",
      "Changing backends will clear the ACP product settings. ") : "")
      + (driver === "antigravity" ? t("请用 agy 或可信原生程序的绝对路径。",
        "Use agy or the absolute path to a trusted native executable. ") + firstTurnHint(driver) : "");
    hint.hidden = !hint.textContent;
  }

  function read(driver: OfficialDriver): OfficialProviderFields | undefined {
    const fields: OfficialProviderFields | undefined = login.read(driver);
    if (!fields) return;
    if (driver !== provider.driver) fields.driver = driver;
    if (program.value !== program.defaultValue || fields.driver) {
      if (!validProgram(driver, program.value)) return invalid(program, t("请按当前后端填写程序名或绝对路径，不能包含 .. 路径段。",
        "Enter the program name for this backend or an absolute path without .. segments."));
      if (program.value !== program.defaultValue) fields.executable = program.value;
    }
    if ((fields.driver || fields.executable || fields.auth_mode) && provider.model_ids?.length) {
      const supported = discoveredEfforts(connection(), live?.result(), provider.model_ids);
      if (supported) fields.supported_efforts = supported;
    }
    const selected = driver === "acp" ? profile.value as keyof typeof acpProducts | "" : "";
    if (selected !== (provider?.acp_profile ?? "")) fields.acp_profile = selected;
    const env: ProviderLocale = {};
    for (const key of ["LANG", "LC_ALL"] as const) {
      const field = locales[key];
      if (field.value === field.defaultValue) continue;
      if (field.value !== `{env:${key}}` && /\0|\{(?:env|file):/.test(field.value)) {
        return invalid(field, t("仅支持语言值或同名环境变量引用。",
          "Use a literal language value or a reference to an environment variable of the same name."));
      }
      env[key] = field.value;
    }
    if (Object.keys(env).length) fields.env = env;
    return fields;
  }
  return { show, read, live, permissionBlocked: login.permissions.blocked };
}

export function editorForm(title: string, target?: string) {
  const fields = element("fieldset", "", "provider-fields");
  const heading = element("legend", title);
  if (target) heading.append(" · ", element("bdi", target));
  heading.tabIndex = -1;
  fields.append(heading);
  const notice = element("p", "", "setup-hint");
  notice.setAttribute("role", "status");
  let dirty = false;
  function changed() {
    dirty = true;
    notice.textContent = "";
  }
  fields.oninput = (event) => {
    (event.target as HTMLInputElement).setCustomValidity("");
    changed();
  };
  function inform(text = t("没有要保存的更改。", "No changes to save.")) {
    fields.append(notice);
    notice.textContent = text;
    notice.scrollIntoView({ block: "nearest" });
    return undefined;
  }
  return { fields, heading, dirty: () => dirty, changed, inform };
}

export function createProviderEditor(id: string, provider: ProviderView, connection: () => Negotiated | undefined,
  revision?: string, sourceOf: SavedSource = () => undefined) {
  const form = editorForm(t("编辑实例", "Edit instance"), id);
  const { fields } = form;
  if (provider.acp_profile === "local-command") {
    const command = commandFields(connection, provider);
    fields.append(command.root, element("p", t("更换程序或参数会清除旧强度，保留模型和模式。请重新检查后开始新对话。切换到内置程序请另加连接。",
      "Changing the program or arguments clears effort settings and keeps models and mode. Recheck before starting a new chat. Add a separate connection for a built-in program."), "setup-hint"));
    function operations(): ConfigOperation[] | undefined {
      const patch = command.read();
      if (!patch) return;
      if (!patch.executable) return form.inform();
      return [{ op: "put_provider", provider_id: id, fields: patch }];
    }
    return { ...form, operations, syncConnection: command.sync, permissionBlocked: () => !canConfigureACP(connection()) };
  }
  const driver = select({ native: t("HTTP 直连", "Direct HTTP"), codex: "Codex", claude: "Claude Code", acp: "ACP", antigravity: officialProducts.antigravity });
  if (provider.driver) {
    driver.remove(0);
    driver.value = provider.driver;
    fields.append(label(t("后端", "Backend"), driver));
  }
  const http = element("fieldset");
  const official = element("fieldset");
  const readHttp = provider.driver ? undefined : httpFields(http, provider, form.changed, sourceOf);
  const agent = provider.options ? undefined : officialFields(official, provider, connection, driver, sourceOf, revision);
  if (readHttp) fields.append(http);
  if (agent) fields.append(official);
  function switchDriver() {
    http.hidden = http.disabled = driver.value !== "native";
    official.hidden = official.disabled = driver.value === "native";
    if (!official.hidden) agent!.show(driver.value as OfficialDriver);
  }
  driver.onchange = switchDriver;
  switchDriver();

  function operations(): ConfigOperation[] | undefined {
    if (driver.value !== "native" && !validOfficialId(id)) {
      return invalid(driver, t("请返回目录换用小写字母开头的 ID，限小写字母、数字、下划线和连字符，最多 64 位，避开系统保留名。",
        "Return to the list and enter an ID starting with a lowercase letter. Use up to 64 lowercase letters, digits, underscores or hyphens. Avoid reserved system names."));
    }
    const patch = driver.value === "native" ? readHttp!() : agent!.read(driver.value as OfficialDriver);
    if (!patch) return;
    if (!Object.keys(patch).length) return form.inform();
    return [{ op: "put_provider", provider_id: id, fields: patch }];
  }
  return { ...form, operations, ...(agent ? { syncConnection: switchDriver, permissionBlocked: agent.permissionBlocked } : {}),
    ...(agent?.live ? { live: agent.live } : {}) };
}
