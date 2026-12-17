import { t } from "./i18n";
import { firstTurnHint, invalid, officialConnection, pathError, requestPaths, validBaseURL, validOfficialId, validProgram } from "./first-setup";
import { commandFields } from "./acp-command";
import { providerMetadata } from "./provider-metadata";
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

export type Removal = { title: string; detail: string; cancel(): void };

const literalWarning = t("清除或替换会永久删除配置中的字面值，无法恢复。",
  "Clearing or replacing this credential permanently deletes the literal from the configuration. It cannot be recovered.");
const envHint = t("清除引用会保留本地 env 密钥。", "Clearing the reference keeps the key in the local env file.");

export function credentialRemovalHint(options?: OptionsView) {
  if (!options) return "";
  const sources = [options.apiKey, ...Object.values(options.headers ?? {})].map(ref => ref.source);
  return (sources.includes("literal") ? t("配置中的凭据字面值将永久删除，无法恢复。", " Credential literals in the configuration will be permanently deleted.") : "")
    + (sources.includes("env") ? t("保留本地 env 密钥。", " Keys in the local env file are kept.") : "");
}

// First setup already has its own optional API key field.
export function references(root: HTMLElement, sourceOf: SavedSource, provider?: { saved: OptionsView | undefined; changed: () => void }) {
  const saved = provider?.saved;
  const area = element("div", "", "provider-references");
  const add = element("button", t("添加请求头", "Add header"), "quiet");
  add.type = "button";
  if (provider) root.append(element("h3", t("凭据引用", "Credential references")),
    element("p", t("只填变量名，请勿填写密钥。绑定后可管理本地凭据。",
      "Enter only the variable name. Manage local credentials after binding."), "setup-hint"));
  root.append(area, add);

  function reference(name: string | undefined, view?: CredentialView) {
    const block = element("div", "", "provider-reference");
    const action = select({ keep: t("保留", "Keep"), bind: t("绑定环境变量", "Bind environment variable"), clear: t("清除引用", "Clear reference") });
    const key = input("", t("如 SERVICE_KEY", "e.g. SERVICE_KEY"));
    const env = label(t("环境变量名", "Environment variable name"), key);
    const header = input("", t("如 Authorization", "e.g. Authorization"));
    const title = element("p");
    const hint = element("p", "", "setup-hint");
    let literal = view?.source === "literal";
    // Only a known env reference or an absent API key can be restored after
    // staging. Omit a masked value instead of trying to reconstruct it.
    const initial: CredentialRef | undefined = view?.source === "env" && view.key ? `{env:${view.key}}`
      : name === undefined && view?.source === "none" ? "" : undefined;
    let current = initial;
    function showAction() {
      block.dataset.reference = name ? "header:" + name : "apiKey";
      title.textContent = name ? t("请求头 · ", "Request header · ") + name : t("API 密钥", "API key");
      block.replaceChildren(title, hint, row(label(t("操作", "Action"), action), env));
      env.hidden = action.value !== "bind";
    }
    action.oninput = () => { env.hidden = action.value !== "bind"; };
    if (name !== "") {
      hint.textContent = [view ? source(view) : t("未设置", "Not set"), literal ? literalWarning : view?.source === "env" ? envHint : ""].filter(Boolean).join(" · ");
      showAction();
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
      header.oninput = () => { block.dataset.reference = "header:" + header.value; };
      block.append(row(label(t("请求头名称", "Header name"), header), env), cancel);
      offerOption(header, "header", sourceOf);
    }
    const choice = offerOption(key, "key", sourceOf, () => view?.key ? [view.key] : []);
    area.append(block);
    const entry = {
      get name() { return name; }, action, key, header, title,
      get current() { return current; }, initial,
      get literal() { return literal; },
      cancel() {
        action.value = "keep";
        env.hidden = key.hidden = true;
        key.value = key.defaultValue;
        choice.refresh();
      },
      stage(value: CredentialRef) {
        current = value;
        literal = false;
        if (initial !== undefined) action.options[0].text = t("保留原值 · ", "Keep original · ") + (initial || t("未设置", "Not set"));
        if (name === "") {
          name = header.value;
          showAction();
        }
        hint.textContent = value ? value + " · " + envHint : t("未设置", "Not set");
      },
    };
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

  function read(options: OptionsFields) {
    const names = new Set<string>();
    const headers = new Map<string, CredentialRef>();
    for (const entry of api ? [api, ...entries] : entries) {
      const { name, header, action, key } = entry;
      const field = name || header.value;
      if (name === "" && (!/^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/.test(field) || [...entries].some(other => other.name === field))) {
        return invalid(header, t("请填写有效且未使用的请求头名称。已有请求头请在原行修改。",
          "Enter a valid, unused header name. Edit existing headers in their original rows."));
      }
      if (action.value === "bind" && !/^[A-Za-z_][A-Za-z0-9_]*$/.test(key.value)) {
        return invalid(key, t("只填变量名，可用英文字母、数字和下划线，不能以数字开头。",
          "Use letters, digits and underscores for the variable name. Don’t start with a digit."));
      }
      const value: CredentialRef | undefined = action.value === "keep" ? entry.initial ?? entry.current
        : action.value === "clear" ? "" : `{env:${key.value}}`;
      if (entry !== api && value !== "") {
        const lower = field.toLowerCase();
        if (names.has(lower)) return invalid(name ? action : header, t("请求头名称不区分大小写，请清除或修改重复项。",
          "Header names are case-insensitive. Remove or rename duplicates."));
        names.add(lower);
      }
      if (value === undefined || value === entry.current) continue;
      if (entry === api) options.apiKey = value;
      else headers.set(field, value);
    }
    if (headers.size) options.headers = Object.fromEntries(headers);
    return true;
  }
  // Read the actual patch, including empty strings. A masked literal has no
  // recoverable value, so cancellation restores omission, never a fake value.
  function changes(options: OptionsFields) {
    const result = new Map<ReturnType<typeof reference>, CredentialRef>();
    if (api && options.apiKey !== undefined) result.set(api, options.apiKey);
    const headers = options.headers;
    if (headers) for (const entry of entries) {
      const name = entry.name || entry.header.value;
      if (Object.hasOwn(headers, name)) result.set(entry, headers[name]);
    }
    return result;
  }
  return Object.assign(read, {
    removal(options: OptionsFields): Removal | undefined {
      const affected = [...changes(options)].filter(([entry]) => entry.literal);
      if (!affected.length) return;
      const targets = affected.map(([entry, ref]) => entry.title.textContent + " → " + (ref || t("清除引用", "Clear reference")));
      return {
        title: t("确认永久删除原凭据", "Confirm permanent credential deletion"),
        detail: [literalWarning, ...targets].join("\n"),
        cancel() { for (const [entry] of affected) entry.cancel(); },
      };
    },
    stage(options: OptionsFields) {
      for (const [entry, value] of changes(options)) entry.stage(value);
    },
  });
}

function httpFields(root: HTMLElement, provider: ProviderView, changed: () => void, sourceOf: SavedSource) {
  const saved = provider.options;
  const protocol = select({
    "openai-chat": "OpenAI Chat Completions", "openai-responses": "OpenAI Responses",
    "anthropic-messages": "Anthropic Messages", "gemini-generate-content": "Gemini Generate Content",
  });
  const current = [provider.protocol, provider.type && `type = ${provider.type}`].filter(Boolean).join(" · ");
  let queuedProtocol = provider.protocol ?? "";
  let queuedType = provider.type ?? "";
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
    return { group, field,
      edited: () => masked ? toggle.checked && (!toggle.defaultChecked || field.value !== field.defaultValue) : field.value !== field.defaultValue,
      stage() { if (masked) toggle.disabled = true; },
    };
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

  function read(): HttpProviderFields | undefined {
    const fields: HttpProviderFields = {};
    const options: OptionsFields = {};
    // “Keep” names the original pair, including aliases stored in type.
    const desiredProtocol = protocol.value === "keep" ? provider.protocol ?? "" : protocol.value;
    const desiredType = protocol.value === "keep" ? provider.type ?? "" : "";
    if (desiredProtocol !== queuedProtocol) fields.protocol = desiredProtocol;
    if (desiredType !== queuedType) fields.type = desiredType;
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
  }
  return {
    read,
    removal: readReferences.removal,
    stage(fields: HttpProviderFields) {
      queuedProtocol = fields.protocol ?? queuedProtocol;
      queuedType = fields.type ?? queuedType;
      const options = fields.options;
      if (!options) return;
      if (options.baseURL !== undefined) url.stage();
      if (options.completionPath !== undefined) path.stage();
      if (saved) {
        if (options.baseURL !== undefined) saved.baseURL = options.baseURL;
        if (options.responseFormat !== undefined) saved.responseFormat = options.responseFormat;
      }
      readReferences.stage(options);
    },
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
      field.addEventListener("change", () => void live.update());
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
  return { show, read, live, stage: login.stage, permissionBlocked: login.permissions.blocked };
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
  function staged() {
    dirty = false;
    notice.textContent = "";
    fields.querySelectorAll<HTMLInputElement>("input").forEach(field => {
      if (field.type === "checkbox") field.defaultChecked = field.checked;
      else field.defaultValue = field.value;
    });
  }
  function changed() {
    dirty = true;
    notice.textContent = "";
  }
  fields.oninput = (event) => {
    (event.target as HTMLInputElement).setCustomValidity("");
    fields.querySelectorAll<HTMLInputElement>('[aria-invalid="true"]').forEach(field => {
      field.removeAttribute("aria-invalid");
      field.setCustomValidity("");
    });
    fields.querySelectorAll(".field-error").forEach(node => node.remove());
    changed();
  };
  function inform(text?: string) {
    if (!text) {
      dirty = false;
      return undefined;
    }
    fields.append(notice);
    notice.textContent = text;
    notice.scrollIntoView({ block: "nearest" });
    return undefined;
  }
  return { fields, heading, dirty: () => dirty, changed, staged, inform };
}

export function createProviderEditor(id: string, provider: ProviderView, connection: () => Negotiated | undefined,
  revision?: string, sourceOf: SavedSource = () => undefined) {
  provider = structuredClone(provider);
  const form = editorForm(provider.display_name || id);
  const { fields } = form;
  const metadata = providerMetadata(provider);
  fields.append(metadata.root, element("h3", t("运行环境与认证", "Runtime and authentication")));
  if (provider.acp_profile === "local-command") {
    const command = commandFields(connection, provider);
    fields.append(command.root, element("p", t("更换程序或参数会清除旧强度，保留模型和模式。请重新检查后开始新对话。切换到内置程序请另加连接。",
      "Changing the program or arguments clears effort settings and keeps models and mode. Recheck before starting a new chat. Add a separate connection for a built-in program."), "setup-hint"));
    function operations(): ConfigOperation[] | undefined {
      const patch = command.read();
      if (!patch) return;
      Object.assign(patch, metadata.read());
      if (!Object.keys(patch).length) return form.inform();
      return [{ op: "put_provider", provider_id: id, fields: patch }];
    }
    function removal(ops: ConfigOperation[]): Removal | undefined {
      const op = ops[0];
      const affected = Object.keys(provider.model_efforts ?? {});
      if (op.op !== "put_provider" || !op.fields.acp_args || !affected.length) return;
      return {
        title: t("确认清除自定义推理强度", "Confirm clearing custom reasoning effort"),
        detail: [t("更换程序或参数会清除以下模型的推理强度。", "Changing the program or arguments clears effort for these models."), ...affected].join("\n"),
        cancel() { command.reset(provider.acp_args ?? []); },
      };
    }
    return { ...form, operations, removal, stage(ops: ConfigOperation[]) {
      metadata.stage();
      command.stage();
      const op = ops[0];
      if (op.op === "put_provider" && op.fields.acp_args) delete provider.model_efforts;
    }, syncConnection: command.sync, permissionBlocked: () => !canConfigureACP(connection()) };
  }
  const driver = select({ native: t("HTTP 直连", "Direct HTTP"), codex: "Codex", claude: "Claude Code", acp: "ACP", antigravity: officialProducts.antigravity });
  if (provider.driver) {
    driver.remove(0);
    driver.value = provider.driver;
    fields.append(label(t("后端", "Backend"), driver));
  }
  const http = element("fieldset");
  const official = element("fieldset");
  const httpEditor = provider.driver ? undefined : httpFields(http, provider, form.changed, sourceOf);
  const agent = provider.options ? undefined : officialFields(official, provider, connection, driver, sourceOf, revision);
  if (httpEditor) fields.append(http);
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
    const patch = driver.value === "native" ? httpEditor!.read() : agent!.read(driver.value as OfficialDriver);
    if (!patch) return;
    Object.assign(patch, metadata.read());
    if (!Object.keys(patch).length) return form.inform();
    return [{ op: "put_provider", provider_id: id, fields: patch }];
  }
  function stage(ops: ConfigOperation[]) {
    metadata.stage();
    for (const op of ops) {
      if (op.op !== "put_provider") continue;
      if (httpEditor) httpEditor.stage(op.fields as HttpProviderFields);
      if (op.fields.driver) driver.value = provider.driver = op.fields.driver;
      if (op.fields.auth_mode) provider.auth_mode = op.fields.auth_mode;
      if (op.fields.acp_profile) provider.acp_profile = op.fields.acp_profile;
      else if (op.fields.acp_profile === "") delete provider.acp_profile;
    }
    agent?.stage();
  }
  function removal(ops: ConfigOperation[]) {
    const op = ops[0];
    if (op.op === "put_provider" && op.fields.options) return httpEditor!.removal(op.fields.options);
  }
  return { ...form, operations, stage, removal, ...(agent ? { syncConnection: switchDriver, permissionBlocked: agent.permissionBlocked } : {}),
    ...(agent?.live ? { live: agent.live } : {}) };
}
