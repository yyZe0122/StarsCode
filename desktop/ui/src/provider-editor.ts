import { firstTurnHint, invalid, officialLogin, pathError, requestPaths, validBaseURL, validOfficialId, validProgram } from "./first-setup";
import { acpProducts, officialProducts, officialPrograms } from "./model-presets";
import { discoveredEfforts, localProduct, officialDiscovery } from "./official-discovery";
import { officialRows } from "./official-list";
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
  if (!view.key) return { none: "未设置", file: "文件引用", literal: "已有字面值", env: "环境变量" }[view.source];
  return [`{env:${view.key}}`, view.local_set ? "本地已设置" : "本地未设置",
    view.process_override ? "进程环境优先" : "无进程覆盖"].join(" · ");
}

// First setup already has its own optional API key field.
export function references(root: HTMLElement, provider?: { saved: OptionsView | undefined; changed: () => void }) {
  const saved = provider?.saved;
  const area = element("div", "", "provider-references");
  const add = element("button", "添加请求头", "quiet");
  add.type = "button";
  if (provider) root.append(element("h3", "凭据引用"),
    element("p", "只填变量名，请勿填写密钥。绑定后可在第二步保存本地值。清除引用会保留本地密钥。", "setup-hint"));
  root.append(area, add);

  function reference(name: string | undefined, view?: CredentialView) {
    const block = element("div", "", "provider-reference");
    const action = select({ keep: "保留", bind: "绑定环境变量", clear: "清除引用" });
    const key = input("", "如 SERVICE_KEY");
    const env = label("环境变量名", key);
    const header = input("", "如 Authorization");
    if (name !== "") {
      block.append(element("p", name ? "请求头 · " + name : "API 密钥"), element("p", view ? source(view) : "未设置", "setup-hint"),
        row(label("操作", action), env));
      action.onchange = () => { env.hidden = action.value !== "bind"; };
      env.hidden = true;
    } else {
      const cancel = element("button", "撤销新增", "quiet");
      cancel.type = "button";
      cancel.onclick = () => {
        block.remove();
        entries.delete(entry);
        if (provider) provider.changed();
        else area.dispatchEvent(new Event("input", { bubbles: true }));
        add.focus();
      };
      action.value = "bind";
      block.append(row(label("请求头名称", header), env), cancel);
    }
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
    entry.header.focus();
  };

  return (options: OptionsFields) => {
    const names = new Set<string>();
    const headers = new Map<string, CredentialRef>();
    for (const entry of api ? [api, ...entries] : entries) {
      const { name, header, action, key } = entry;
      const field = name || header.value;
      if (name === "" && (!/^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/.test(field) || Object.hasOwn(saved?.headers ?? {}, field))) {
        return invalid(header, "请填写有效且未使用的请求头名称。已有请求头请在原行修改。");
      }
      if (entry !== api && action.value !== "clear") {
        const lower = field.toLowerCase();
        if (names.has(lower)) return invalid(name ? action : header, "请求头名称不区分大小写，请清除或修改重复项。");
        names.add(lower);
      }
      if (action.value === "keep") continue;
      if (action.value === "bind" && !/^[A-Za-z_][A-Za-z0-9_]*$/.test(key.value)) {
        return invalid(key, "只填变量名，可用英文字母、数字和下划线，不能以数字开头。");
      }
      const value: CredentialRef = action.value === "clear" ? "" : `{env:${key.value}}`;
      if (entry === api) options.apiKey = value;
      else headers.set(field, value);
    }
    if (headers.size) options.headers = Object.fromEntries(headers);
    return true;
  };
}

function httpFields(root: HTMLElement, provider: ProviderView, changed: () => void) {
  const saved = provider.options;
  const protocol = select({
    "openai-chat": "OpenAI Chat Completions", "openai-responses": "OpenAI Responses",
    "anthropic-messages": "Anthropic Messages", "gemini-generate-content": "Gemini Generate Content",
  });
  const current = [provider.protocol, provider.type && `type = ${provider.type}`].filter(Boolean).join(" · ");
  protocol.add(new Option("保留 · " + (current || "默认 Chat"), "keep"), 0);
  protocol.add(new Option("清除协议设置，恢复默认 Chat", ""));
  protocol.value = "keep";
  root.append(label("HTTP 协议", protocol));
  if (provider.type) root.append(element("p", "重新选择协议将移除原有 type。", "setup-hint"));

  // One flag covers both URL projections. A displayed origin is never an edit.
  const masked = saved?.url_redacted;
  function address(name: string, value = "") {
    const field = input(masked ? "" : value);
    const group = element("div");
    const toggle = element("input");
    if (masked) {
      toggle.type = "checkbox";
      const replace = label("重填" + name, toggle);
      replace.className = "provider-replace";
      group.append(replace, element("p", "显示值 · " + (value || "无"), "setup-hint"));
      field.disabled = true;
      toggle.onchange = () => { field.disabled = !toggle.checked; };
    }
    group.append(label(name, field));
    return { group, field, edited: () => masked ? toggle.checked : field.value !== field.defaultValue };
  }
  if (masked) root.append(element("p", "地址或路径已脱敏。仅勾选要替换的项，重填路径时留空可恢复默认。", "setup-hint"));
  const url = address("API 基址", saved?.baseURL);
  const path = address("请求路径", saved?.completionPath);
  url.field.placeholder = "https://…";
  function selectedProtocol() {
    const choice = protocol.value === "keep" ? provider.protocol ?? provider.type : protocol.value;
    return choice || "openai-chat";
  }
  const updatePath = () => {
    const choice = selectedProtocol();
    path.field.placeholder = Object.hasOwn(requestPaths, choice) ? requestPaths[choice] : "默认路径";
  };
  protocol.onchange = updatePath;
  updatePath();
  const format = select({ "": "默认", auto: "auto", json_schema: "json_schema", json_object: "json_object" });
  if (saved?.responseFormat) {
    format.value = saved.responseFormat;
    if (format.selectedIndex === -1) format.add(new Option("保留 · " + saved.responseFormat, saved.responseFormat, true, true));
  }
  const version = input(saved?.anthropicVersion, "默认 2023-06-01");
  root.append(row(url.group, path.group), row(label("响应格式（仅 Chat）", format), label("Anthropic 版本", version)));
  const readReferences = references(root, { saved, changed });

  return (): HttpProviderFields | undefined => {
    const fields: HttpProviderFields = {};
    const options: OptionsFields = {};
    if (protocol.value !== "keep") {
      if (protocol.value !== provider.protocol) fields.protocol = protocol.value;
      if (provider.type) fields.type = "";
    }
    if (!saved || url.edited() || (!masked && !saved.baseURL)) {
      if (!validBaseURL(url.field.value)) return invalid(url.field, "请输入有效的 HTTP(S) 基址，不含登录信息、查询参数或片段。");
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
      return invalid(format, "该协议不支持响应格式，请选择默认以清除。");
    }
    if (version.value !== version.defaultValue) options.anthropicVersion = version.value;
    if (!readReferences(options)) return;
    if (Object.keys(options).length) fields.options = options;
    return fields;
  };
}

function officialFields(root: HTMLElement, provider: ProviderView, connection: () => Negotiated | undefined,
  driverField: HTMLSelectElement, revision?: string) {
  const login = officialLogin(root, connection, provider);
  const program = input(provider.executable);
  const profile = select({ ...acpProducts, "": "不指定（无法启动 ACP）" });
  if (provider.driver === "acp") profile.value = provider.acp_profile ?? "";
  const product = label("ACP 产品", profile);
  const locales = { LANG: input(provider?.env?.LANG, "如 zh_CN.UTF-8"), LC_ALL: input(provider?.env?.LC_ALL, "如 C") };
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
      preview.replaceChildren(element("summary", "查看此版本的模型和强度"), items);
    },
  }) : undefined;
  if (live) {
    root.append(live.root, preview);
    for (const field of [driverField, login.mode, program]) {
      field.addEventListener("input", () => live.reset(field === login.mode));
      field.addEventListener("change", event => { if (event.isTrusted) void live.update(true); });
    }
  }
  root.append(label("本机可执行程序", program), hint, product, row(label("LANG", locales.LANG), label("LC_ALL", locales.LC_ALL)),
    element("p", "语言项只接受字面量或同名引用，如 {env:LANG}。清空原值会写入空字符串。", "setup-hint"));

  function show(driver: OfficialDriver) {
    login.show(driver);
    product.hidden = driver !== "acp";
    program.placeholder = driver === "acp" ? "本机原生程序的绝对路径" : officialPrograms[driver] + " 或本机原生程序的绝对路径";
    hint.textContent = (provider.acp_profile && driver !== "acp" ? "更换后端将清除 ACP 产品设置。" : "")
      + (driver === "antigravity" ? "请用 agy 或可信原生程序的绝对路径。" + firstTurnHint(driver) : "");
    hint.hidden = !hint.textContent;
  }

  function read(driver: OfficialDriver): OfficialProviderFields | undefined {
    const fields: OfficialProviderFields | undefined = login.read(driver);
    if (!fields) return;
    if (driver !== provider.driver) fields.driver = driver;
    if (program.value !== program.defaultValue || fields.driver) {
      if (!validProgram(driver, program.value)) return invalid(program, "请按当前后端填写程序名或绝对路径，不能包含 .. 路径段。");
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
        return invalid(field, "仅支持语言值或同名环境变量引用。");
      }
      env[key] = field.value;
    }
    if (Object.keys(env).length) fields.env = env;
    return fields;
  }
  return { show, read, live };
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
  function inform(text = "没有要保存的更改。") {
    fields.append(notice);
    notice.textContent = text;
    notice.scrollIntoView({ block: "nearest" });
    return undefined;
  }
  return { fields, heading, dirty: () => dirty, changed, inform };
}

export function createProviderEditor(id: string, provider: ProviderView, connection: () => Negotiated | undefined,
  revision?: string) {
  const form = editorForm("编辑实例", id);
  const { fields } = form;
  const driver = select({ native: "HTTP 直连", codex: "Codex", claude: "Claude Code", acp: "ACP", antigravity: officialProducts.antigravity });
  if (provider.driver) {
    driver.remove(0);
    driver.value = provider.driver;
    fields.append(label("后端", driver));
  }
  const http = element("fieldset");
  const official = element("fieldset");
  const readHttp = provider.driver ? undefined : httpFields(http, provider, form.changed);
  const agent = provider.options ? undefined : officialFields(official, provider, connection, driver, revision);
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
      return invalid(driver, "请返回目录换用小写字母开头的 ID，限小写字母、数字、下划线和连字符，最多 64 位，避开系统保留名。");
    }
    const patch = driver.value === "native" ? readHttp!() : agent!.read(driver.value as OfficialDriver);
    if (!patch) return;
    if (!Object.keys(patch).length) return form.inform();
    return [{ op: "put_provider", provider_id: id, fields: patch }];
  }
  return { ...form, operations, ...(agent ? { syncLogin: switchDriver } : {}), ...(agent?.live ? { live: agent.live } : {}) };
}
