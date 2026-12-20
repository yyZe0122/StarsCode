import { t } from "./i18n";
import { draftFields, draftSection } from "./settings-draft";
import {
  firstTurnHint, independentKey, invalid, officialConnection, nativeProgramHint, pathError, protocolOptions, requestPaths,
  validBaseURL, validOfficialId, validProgram,
} from "./first-setup";
import { commandFields } from "./acp-command";
import { providerMetadata } from "./provider-metadata";
import { canConfigureACP } from "./bridge";
import { acpProducts, officialProducts, officialPrograms } from "./model-presets";
import { localProduct, officialDiscovery } from "./official-discovery";
import type { ProviderConsole } from "./provider-console";
import { filePicker } from "./path-picker";
import { httpProtocol, offerOption, type SavedSource } from "./settings-choices";
import { element } from "./turn";
import type {
  ConfigOperation, CredentialRef, CredentialView, HttpProviderFields, Negotiated, OfficialDriver, OfficialModel, OfficialProviderFields,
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

export function credentialStatus(view: CredentialView) {
  if (view.source === "file") return t("文件引用", "File reference");
  if (view.process_override) return t("已配置（进程环境优先）", "Configured (process override)");
  return view.source === "literal" || view.local_set ? t("已配置", "Configured") : t("未配置", "Not configured");
}

export type Removal = { title: string; detail: string; cancel(): void };

const literalWarning = t("清除或替换会永久删除配置中的字面值，无法恢复。",
  "Clearing or replacing this credential permanently deletes the literal from the configuration. It cannot be recovered.");
const envHint = t("清除引用会保留本机 env 中的值和进程环境变量。要删除本地值，请先打开「管理本地凭据」。",
  "Clearing a reference keeps the local env value and any process override. To delete the local value, open Manage local credentials first.");
const fileHint = t("清除或替换会移除文件引用。原文件保留，无法在这里恢复原路径。",
  "Clearing or replacing the reference keeps the file. You can’t restore its original path here.");

export function credentialRemovalHint(options?: OptionsView) {
  if (!options) return "";
  const sources = [options.apiKey, ...Object.values(options.headers ?? {})].map(ref => ref.source);
  return (sources.includes("literal") ? t("配置中的凭据字面值将永久删除，无法恢复。", " Credential literals in the configuration will be permanently deleted.") : "")
    + (sources.includes("env") ? t("保留本地 env 密钥。", " Keys in the local env file are kept.") : "")
    + (sources.includes("file") ? t("保留凭据文件。", " Credential files are kept.") : "");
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
    let kind = view?.source ?? "none";
    // Masked values can only be kept by omission. A new header is absent
    // until the write succeeds, even after its name is fixed for submission.
    let current: CredentialRef | undefined = view?.source === "env" && view.key ? `{env:${view.key}}`
      : name === "" || name === undefined && kind === "none" ? "" : undefined;
    function showAction() {
      block.dataset.reference = name ? "header:" + name : "apiKey";
      title.textContent = name ? t("请求头 · ", "Request header · ") + name : t("API 密钥", "API key");
      block.replaceChildren(title, hint, row(label(t("操作", "Action"), action), env));
      env.hidden = action.value !== "bind";
    }
    action.oninput = () => { env.hidden = action.value !== "bind"; };
    if (name !== "") {
      hint.textContent = [view ? source(view) : t("未设置", "Not set"),
        kind === "literal" ? literalWarning : kind === "file" ? fileHint : kind === "env" ? envHint : ""].filter(Boolean).join(" · ");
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
      get name() { return name; }, action, key, header, title, refresh: choice.refresh,
      get current() { return current; },
      get kind() { return kind; },
      cancel() {
        action.value = "keep";
        env.hidden = true;
        key.hidden = true;
        key.value = current ? current.slice(5, -1) : "";
        choice.refresh();
      },
      stage() {
        name = header.value;
        showAction();
      },
      commit(value: CredentialRef) {
        current = value;
        kind = value ? "env" : "none";
        hint.textContent = value ? value + " · " + envHint : t("未设置", "Not set");
      },
    };
    return entry;
  }
  const api = provider && reference(undefined, saved?.apiKey);
  const entries = new Set(Object.entries(saved?.headers ?? {}).map(([name, view]) => reference(name, view)));
  const status = element("span");
  const edit = element("button", "", "quiet");
  const clear = element("button", t("清除", "Clear"), "danger-outline");
  let generated = "";
  if (api && saved) {
    const view = saved.apiKey;
    const summary = element("div", "", "line credential-summary");
    status.textContent = t("API 密钥 · ", "API key · ") + credentialStatus(view);
    if (view.key && Object.values(saved.headers ?? {}).some(ref => ref.key === view.key)) {
      status.append(t(" · 与请求头共用变量", " · Shared with a request header"));
    }
    edit.type = clear.type = "button";
    edit.textContent = view.process_override && !view.local_set ? t("添加本地值", "Add local value")
      : view.source === "none" || view.source === "env" && !view.local_set
      ? t("添加", "Add") : t("替换", "Replace");
    clear.hidden = view.source === "none" || view.source === "env" && !view.local_set && !view.process_override;
    if (view.source === "env") clear.textContent = t("清除引用", "Clear reference");
    clear.title = t("清除 API 密钥引用", "Clear API key reference");
    const showReference = () => {
      if (root instanceof HTMLDetailsElement) root.open = true;
      api.action.focus();
    };
    const change = (action: "bind" | "clear") => {
      if (api.action.value !== "keep") return showReference();
      if (action === "bind") {
        api.key.value = generated = independentKey("http");
        api.refresh();
      }
      api.action.value = action;
      api.action.dispatchEvent(new Event("input", { bubbles: true }));
    };
    edit.onclick = () => {
      if (view.source !== "env") return change("bind");
      // The settings owner verifies the target and serializes local writes.
      const manage = root.querySelector<HTMLButtonElement>(".settings-manage");
      if (view.key && manage) manage.click();
      else showReference();
    };
    clear.onclick = () => change("clear");
    summary.append(status, edit, clear);
    root.before(summary);
  }
  add.onclick = () => {
    const entry = reference("");
    entries.add(entry);
    if (provider) provider.changed();
    else area.dispatchEvent(new Event("input", { bubbles: true }));
    entry.header.closest("label")!.querySelector("button")!.focus();
  };

  draftSection(area, "references", () => {
    const changed = [...(api ? [api] : []), ...entries].filter(entry => entry.action.value !== "keep");
    return changed.length ? JSON.stringify(changed.map(entry => [entry.name, entry.action.value, entry.key.value, entry.header.value])) : "";
  }, data => {
    for (const [name, action, key, header] of JSON.parse(data)) {
      const entry = name === null ? api : name ? [...entries].find(row => row.name === name) : reference("");
      if (!entry) continue;
      if (name === "") entries.add(entry);
      entry.action.value = action;
      entry.key.value = key;
      entry.header.value = header;
      entry.action.oninput?.(new Event("input"));
      entry.refresh();
    }
  });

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
      const value: CredentialRef | undefined = action.value === "keep" ? entry.current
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
      if (entry.name && Object.hasOwn(headers, entry.name)) result.set(entry, headers[entry.name]);
    }
    return result;
  }
  return Object.assign(read, {
    removal(options: OptionsFields): Removal | undefined {
      const quickBind = !!generated && options.apiKey === `{env:${generated}}`;
      const affected = [...changes(options)];
      if (!affected.length) return;
      const targets = affected.map(([entry, ref]) => entry.title.textContent + " → " + (ref || t("清除引用", "Clear reference")));
      const kinds = new Set(affected.map(([entry]) => entry.kind));
      const warnings = [kinds.has("literal") && literalWarning, kinds.has("file") && fileHint, kinds.has("env") && envHint,
        quickBind && t("先绑定独立环境变量。引用保存后，点「添加」输入本地密钥。",
          "Bind a unique environment variable first. After saving the reference, choose Add to enter the local key.")];
      return {
        title: kinds.has("literal") ? t("确认永久删除原凭据", "Confirm permanent credential deletion")
          : quickBind ? t("绑定独立变量", "Bind unique variable") : t("确认更改凭据引用", "Confirm reference change"),
        detail: [...warnings.filter(Boolean), ...targets].join("\n"),
        cancel() { for (const [entry] of affected) entry.cancel(); },
      };
    },
    stage(options: OptionsFields) {
      // Fix the submitted names before the user can add another row. A
      // receipt must never update an unsubmitted row with the same input.
      const headers = options.headers;
      if (headers) for (const entry of entries) {
        if (entry.name === "" && Object.hasOwn(headers, entry.header.value)) entry.stage();
      }
    },
    commit(options: OptionsFields) {
      for (const [entry, value] of changes(options)) entry.commit(value);
      if (options.apiKey !== undefined) {
        status.textContent = t("API 密钥 · ", "API key · ") + (options.apiKey || t("未设置", "Not set"));
        edit.disabled = clear.disabled = true;
      }
    },
  });
}

function advancedSettings() {
  const details = element("details", "", "provider-advanced");
  details.append(element("summary", t("高级设置", "Advanced settings")));
  return details;
}

function httpFields(root: HTMLElement, provider: ProviderView, changed: () => void, sourceOf: SavedSource, ui?: ProviderConsole) {
  const saved = provider.options;
  const advanced = advancedSettings();
  const protocol = select({
    "openai-chat": "OpenAI Chat Completions", "openai-responses": "OpenAI Responses",
    "anthropic-messages": "Anthropic Messages", "gemini-generate-content": "Gemini Generate Content",
  });
  const effective = httpProtocol(provider);
  const conflict = provider.options && provider.type?.trim() && provider.protocol?.trim()
    && httpProtocol({ ...provider, protocol: "" }) !== effective;
  const original = conflict || !Object.hasOwn(requestPaths, effective) ? "invalid" : effective;
  let savedProtocol = provider.protocol ?? "";
  let savedType = provider.type ?? "";
  const parametersSaved = {
    protocol: original, responseFormat: saved?.responseFormat ?? "", anthropicVersion: saved?.anthropicVersion ?? "",
  };
  if (original === "invalid") protocol.add(new Option(conflict
    ? t("协议与 type 冲突，请重新选择", "Protocol conflicts with type. Choose a protocol.")
    : t("未知协议，请重新选择", "Unknown protocol. Choose a protocol."), original));
  protocol.add(new Option(t("清除协议设置，恢复默认 Chat", "Clear protocol settings and restore default Chat"), ""));
  protocol.value = original;
  root.append(label(t("HTTP 协议", "HTTP protocol"), protocol));
  if (provider.type) root.append(element("p", t("切换协议将移除原有 type。", "Changing the protocol removes the original type."), "setup-hint"));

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
      commit(value: string) {
        field.defaultValue = value;
        if (masked) toggle.defaultChecked = true;
      },
    };
  }
  if (masked) root.append(element("p", t("地址或路径已脱敏。仅勾选要替换的项，重填路径时留空可恢复默认。",
    "The URL or path is redacted. Select only the items you want to replace. Leave a replacement path blank to restore the default."), "setup-hint"));
  const url = address(t("API 基址", "API base URL"), "baseURL", saved?.baseURL);
  const path = address(t("请求路径", "Request path"), "completionPath", saved?.completionPath);
  url.field.placeholder = "https://…";
  const format = select({ "": t("默认", "Default"), auto: "auto", json_schema: "json_schema", json_object: "json_object" });
  if (saved?.responseFormat) {
    format.value = saved.responseFormat;
    if (format.selectedIndex === -1) format.add(new Option(saved.responseFormat, saved.responseFormat, true, true));
  }
  const version = input(saved?.anthropicVersion, t("默认 2023-06-01", "Default 2023-06-01"));
  draftFields({ protocol, format, version }, { url: url.field, path: path.field });
  url.group.classList.add("provider-url");
  url.field.className = path.field.className = version.className = "sc-data";
  root.append(url.group);
  (ui?.advanced ?? root).append(advanced);
  if (ui) {
    advanced.open = true;
    advanced.querySelector("summary")!.hidden = true;
  }
  advanced.append(path.group, label(t("响应格式", "Response format"), format), label(t("Anthropic 版本", "Anthropic version"), version));
  offerOption(version, "anthropicVersion", sourceOf);
  const parameters = protocolOptions(advanced, protocol, format, version, parametersSaved);
  function showProtocol() {
    path.field.placeholder = requestPaths[protocol.value || "openai-chat"] ?? t("默认路径", "Default path");
    parameters.update();
  }
  for (const field of [protocol, format, version]) field.addEventListener("input", showProtocol);
  showProtocol();
  const credentials = element("div", "", "provider-credentials");
  root.append(credentials);
  const readReferences = references(credentials, sourceOf, { saved, changed });

  function read(): HttpProviderFields | undefined {
    const fields: HttpProviderFields = {};
    const options: OptionsFields = {};
    if (protocol.value === "invalid") return invalid(protocol, t("请选择有效的 HTTP 协议。", "Select a valid HTTP protocol."));
    if (!parameters.valid()) return;
    // Use the effective name for display only. Returning to the original
    // selection restores the exact pair, including aliases and omitted keys.
    const desiredProtocol = protocol.value === original ? provider.protocol ?? "" : protocol.value;
    const desiredType = protocol.value === original ? provider.type ?? "" : "";
    if (desiredProtocol !== savedProtocol) fields.protocol = desiredProtocol;
    if (desiredType !== savedType) fields.type = desiredType;
    if (!saved || url.edited() || (!masked && !saved.baseURL)) {
      if (!validBaseURL(url.field.value)) return invalid(url.field, t("请输入有效的 HTTP(S) 基址，不含登录信息、查询参数或片段。",
        "Enter a valid HTTP(S) base URL without credentials, a query or a fragment."));
      options.baseURL = url.field.value;
    }
    if (path.edited() || !masked && (fields.protocol !== undefined || fields.type !== undefined)) {
      const custom = path.field.value;
      const error = custom && pathError(custom, protocol.value || "openai-chat");
      if (error) return invalid(path.field, error);
      if (path.edited()) options.completionPath = custom;
    }
    if (format.value !== parametersSaved.responseFormat) options.responseFormat = format.value;
    if (version.value !== parametersSaved.anthropicVersion) options.anthropicVersion = version.value;
    if (!readReferences(options)) return;
    if (Object.keys(options).length) fields.options = options;
    return fields;
  }
  return {
    read,
    removal: readReferences.removal,
    stage(fields: HttpProviderFields) {
      const options = fields.options;
      if (!options) return;
      if (options.baseURL !== undefined) url.stage();
      if (options.completionPath !== undefined) path.stage();
      readReferences.stage(options);
    },
    commit(fields: HttpProviderFields) {
      savedProtocol = fields.protocol ?? savedProtocol;
      savedType = fields.type ?? savedType;
      if (provider.options) parametersSaved.protocol = httpProtocol({ ...provider, protocol: savedProtocol, type: savedType });
      const options = fields.options;
      if (options) {
        if (options.baseURL !== undefined) {
          url.commit(options.baseURL);
          if (saved) saved.baseURL = options.baseURL;
        }
        if (options.completionPath !== undefined) path.commit(options.completionPath);
        if (options.anthropicVersion !== undefined) parametersSaved.anthropicVersion = version.defaultValue = options.anthropicVersion;
        if (options.responseFormat !== undefined) parametersSaved.responseFormat = options.responseFormat;
        readReferences.commit(options);
      }
      parameters.update();
    },
  };
}

export function officialFields(root: HTMLElement, saved: ProviderView, connection: () => Negotiated | undefined,
  sourceOf: SavedSource, catalog?: { ui: ProviderConsole; revision: string; render(models: OfficialModel[]): void }) {
  const provider = structuredClone(saved);
  const driverField = select({ codex: "Codex", claude: "Claude Code", acp: "ACP", antigravity: officialProducts.antigravity });
  driverField.value = provider.driver!;
  const login = officialConnection(root, connection, provider);
  const program = input(provider.executable);
  program.className = "provider-executable sc-data";
  const picker = filePicker(program, connection, "official");
  const profile = select({ ...acpProducts, "": t("不指定（无法启动 ACP）", "Unspecified (ACP can’t start)") });
  if (provider.driver === "acp") profile.value = provider.acp_profile ?? "";
  const product = label(t("ACP 产品", "ACP product"), profile);
  const locales = { LANG: input(provider?.env?.LANG, t("如 zh_CN.UTF-8", "e.g. zh_CN.UTF-8")), LC_ALL: input(provider?.env?.LC_ALL, t("如 C", "e.g. C")) };
  draftFields({ driver: driverField, profile }, { program, ...locales });
  const hint = element("p", "", "setup-hint");
  const live = catalog ? officialDiscovery({
    connection, program, saved: { provider: saved, revision: catalog.revision }, ui: catalog.ui,
    product: () => localProduct(driverField.value, login.mode.value), models: catalog.render,
  }) : undefined;
  if (live) {
    for (const field of [driverField, login.mode, program]) {
      field.addEventListener("input", () => live.reset(field === login.mode));
      field.addEventListener("change", () => void live.update());
    }
  }
  const advanced = catalog?.ui.advanced ?? advancedSettings();
  root.append(label(t("本机可执行程序", "Local executable"), program), picker.button, picker.status);
  if (!catalog) root.append(advanced);
  advanced.append(label(t("后端", "Backend"), driverField), product, hint,
    row(label("LANG", locales.LANG), label("LC_ALL", locales.LC_ALL)),
    element("p", t("语言项只接受字面量或同名引用，如 {env:LANG}。清空原值会写入空字符串。",
      "Enter a literal language value or a same-name reference such as {env:LANG}. Clearing the original value writes an empty string."), "setup-hint"));
  offerOption(locales.LANG, "LANG", sourceOf);
  offerOption(locales.LC_ALL, "LC_ALL", sourceOf);

  function show() {
    const driver = driverField.value as OfficialDriver;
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

  driverField.onchange = show;
  show();
  function read(): OfficialProviderFields | undefined {
    const driver = driverField.value as OfficialDriver;
    if (!validOfficialId(provider.id)) {
      return invalid(driverField, t("请返回目录换用小写字母开头的 ID，限小写字母、数字、下划线和连字符，最多 64 位，避开系统保留名。",
        "Return to the list and enter an ID starting with a lowercase letter. Use up to 64 lowercase letters, digits, underscores or hyphens. Avoid reserved system names."));
    }
    const fields: OfficialProviderFields | undefined = login.read(driver);
    if (!fields) return;
    if (driver !== provider.driver) fields.driver = driver;
    if (program.value !== program.defaultValue || fields.driver) {
      if (!validProgram(driver, program.value)) return invalid(program, nativeProgramHint
        + t("也可使用该后端的默认程序名，路径不能包含 .. 段。", " You can also use the backend’s default name. Paths cannot contain .. segments."));
      if (program.value !== program.defaultValue) fields.executable = program.value;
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
  function stage(patch: OfficialProviderFields) {
    if (patch.driver) provider.driver = patch.driver;
    if (patch.auth_mode) provider.auth_mode = patch.auth_mode;
    if (patch.acp_profile) provider.acp_profile = patch.acp_profile;
    else if (patch.acp_profile === "") delete provider.acp_profile;
    if (patch.model_ids) provider.model_ids = patch.model_ids;
    login.stage();
  }
  return { show, read, live, stage, permissionBlocked: login.permissions.blocked };
}

export function editorForm(title: string, target?: string, commit?: (ops: ConfigOperation[]) => void) {
  const fields = element("fieldset", "", "provider-fields");
  const heading = element("legend", title);
  if (target) heading.append(" · ", element("bdi", target));
  heading.tabIndex = -1;
  fields.append(heading);
  const notice = element("p", "", "setup-hint");
  notice.setAttribute("role", "status");
  let dirty = false;
  let submitted = 0;
  let acknowledged = 0;
  // Stage synchronously with operations(). Only the owner of a successful
  // write can acknowledge its token. A receipt never resets current inputs.
  function staged() {
    dirty = false;
    notice.textContent = "";
    // Receipt-based editors rebuild the entire diff against confirmed inputs.
    if (!commit) fields.querySelectorAll<HTMLInputElement>("input:not([type=password])").forEach(field => {
      if (field.type === "checkbox") field.defaultChecked = field.checked;
      else field.defaultValue = field.value;
    });
    return ++submitted;
  }
  function hasDraft() {
    return dirty || submitted !== acknowledged;
  }
  function confirmed(snapshot: number, ops: ConfigOperation[]) {
    if (snapshot <= acknowledged || snapshot > submitted) return false;
    acknowledged = snapshot;
    commit?.(ops);
    return !hasDraft();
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
  return { fields, heading, dirty: () => dirty, changed, staged, confirmed, rebuildOnRetry: !!commit, hasDraft, inform };
}

export function createProviderEditor(id: string, provider: ProviderView, connection: () => Negotiated | undefined,
  ui?: ProviderConsole, sourceOf: SavedSource = () => undefined) {
  provider = structuredClone(provider);
  const command = provider.acp_profile === "local-command" ? commandFields(connection, provider) : undefined;
  const form = editorForm(provider.display_name || id, undefined, command ? commitCommand : provider.options ? commitHttp : undefined);
  const { fields } = form;
  const metadata = providerMetadata(provider);
  const basics = ui?.connection ?? fields;
  basics.append(metadata.root);
  if (!ui) fields.append(element("h3", t("运行环境与认证", "Runtime and authentication")));
  function commitCommand(ops: ConfigOperation[]) {
    const op = ops[0];
    if (op.op !== "put_provider" || op.provider_id !== id) return;
    metadata.stage(op.fields);
    command!.confirmed(op.fields);
    if (op.fields.acp_args) delete provider.model_efforts;
  }
  if (command) {
    fields.append(command.root, element("p", t("更换程序或参数会清除旧强度，保留模型和模式。请重新检查后开始新对话。切换到内置程序请另加连接。",
      "Changing the program or arguments clears effort settings and keeps models and mode. Recheck before starting a new chat. Add a separate connection for a built-in program."), "setup-hint"));
    function operations(): ConfigOperation[] | undefined {
      const patch = command!.read();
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
        cancel() { command!.reset(provider.acp_args ?? []); },
      };
    }
    return { ...form, operations, removal, authorizeCommand: command.authorized,
      syncConnection: command.sync, permissionBlocked: () => !canConfigureACP(connection()) };
  }
  const controls = element("fieldset");
  basics.append(controls);
  const httpEditor = provider.driver ? undefined : httpFields(controls, provider, form.changed, sourceOf, ui);
  const agent = provider.driver ? officialFields(controls, provider, connection, sourceOf) : undefined;
  function operations(): ConfigOperation[] | undefined {
    const patch = agent ? agent.read() : httpEditor!.read();
    if (!patch) return;
    Object.assign(patch, metadata.read());
    if (!Object.keys(patch).length) return form.inform();
    return [{ op: "put_provider", provider_id: id, fields: patch }];
  }
  function stage(ops: ConfigOperation[]) {
    for (const op of ops) {
      if (op.op !== "put_provider" || op.provider_id !== id) continue;
      if (httpEditor) return httpEditor.stage(op.fields as HttpProviderFields);
      metadata.stage(op.fields);
      agent?.stage(op.fields as OfficialProviderFields);
    }
  }
  function commitHttp(ops: ConfigOperation[]) {
    const op = ops[0];
    if (op.op !== "put_provider" || op.provider_id !== id) return;
    metadata.stage(op.fields);
    httpEditor!.commit(op.fields as HttpProviderFields);
  }
  function removal(ops: ConfigOperation[]) {
    const op = ops[0];
    if (op.op === "put_provider" && op.fields.options) return httpEditor!.removal(op.fields.options);
  }
  return { ...form, operations, stage, removal, ...(agent ? { syncConnection: agent.show, permissionBlocked: agent.permissionBlocked } : {}) };
}
