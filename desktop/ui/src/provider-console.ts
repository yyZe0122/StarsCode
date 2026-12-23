import { credentialFailure, diagnosticBlock, executableFailure, failureCapsule, focusRepairField, inspectionFailure, inspectionFields, type Repair } from "./failure";
import { locale, t } from "./i18n";
import { agentMark, driverAgent } from "./agent-mark";
import { iconButton } from "./star-icons";
import { element } from "./turn";
import type { Failure, ProviderView, ProbeObservation } from "./types";

export type ProviderConsole = ReturnType<typeof createProviderConsole>;
type Section = "catalog" | "connection" | "advanced";
type Metric = "config" | "program" | "account" | "models";
type Tone = "ok" | "warn" | "error" | "running" | "muted";
export const unchecked = t("未核实", "Unverified");
export const rejected = t("未通过校验", "Verification failed");
export const unsupported = t("不支持", "Unsupported");
export const checking = t("检查中…", "Checking…");
export const failed = t("检查失败", "Check failed");
export const offline = t("离线目录", "Offline catalog");
export const verificationFailed = t("本地程序未通过校验，本次未启动 CLI 会话。请重选已校验的原生 CLI，或离线编辑模型目录。",
  "Program verification failed. No CLI session was started. Choose a verified native CLI or edit the catalog offline.");
export const incompatibleVersion = t("本地程序版本不符合兼容要求，请重选已校验的原生 CLI。仍可离线编辑模型目录。",
  "The local version failed the compatibility check. Choose a verified native CLI or edit the catalog offline.");

export function prelaunchVerificationFailure(f?: Failure) {
  return f?.code === "digest_mismatch" || f?.code === "installation_changed";
}

export function verificationFailure(f?: Failure) {
  return prelaunchVerificationFailure(f) || f?.code === "version_mismatch";
}

export function verificationCause(f?: Failure, state?: string) {
  if (f?.code === "installation_changed") return t("所选安装已变化。本地程序未通过校验，本次未启动 CLI 会话。请重新查询并选择已校验的 CLI。",
    "The selected installation changed. No CLI session was started. Check again and choose a verified CLI.");
  if (f?.code === "digest_mismatch") return t("未能核实程序来源或 CLI 身份。", "Couldn’t verify the program’s origin or CLI identity. ") + verificationFailed;
  if (state === "package") return t("安装包声明的版本与基准不同，尚未核实程序。请重选已校验的原生 CLI。",
    "The package version differs from the baseline. The executable is unverified. Choose a verified native CLI.");
  if (f?.code === "version_mismatch") return f.source === "agentenv" ? incompatibleVersion : undefined;
  if (!f && state === "unverified") return verificationFailed;
  return undefined;
}

// The tabs only change visibility. All inputs keep the same fieldset, staged
// defaults and save owner, including while a write is in flight.
export function providerPanels(prefix: "setup" | "provider", http = false) {
  const root = element("div", "", "provider-console");
  const actions = element("div", "", "line provider-check-actions");
  const telemetry = element("dl", "", "sc-telemetry");
  telemetry.setAttribute("aria-label", t("实例检查状态", "Instance check status"));
  const issues = element("div", "", "provider-errors");
  const notice = element("div", "", "provider-check-notice");
  const tabs = element("div", "", "sc-tabs");
  tabs.setAttribute("role", "tablist");
  tabs.setAttribute("aria-label", t("提供方详情", "Provider details"));
  const panes = {
    catalog: element("div", "", "provider-panel provider-catalog"),
    connection: element("div", "", "provider-panel provider-connection"),
    advanced: element("div", "", "provider-panel provider-advanced-panel"),
  };
  const sections: Section[] = ["catalog", "connection", "advanced"];
  const titles = [t("模型目录", "Model catalog"), t("连接与权限", "Connection & permissions"), t("高级设置", "Advanced")];
  const buttons = sections.map((section, i) => {
    const button = element("button", titles[i], "quiet");
    button.id = prefix + "-tab-" + section;
    button.type = "button";
    button.setAttribute("role", "tab");
    const pane = panes[section];
    pane.id = prefix + "-panel-" + section;
    pane.setAttribute("role", "tabpanel");
    pane.setAttribute("aria-labelledby", button.id);
    button.setAttribute("aria-controls", pane.id);
    button.onclick = event => { if (event.detail <= 1) select(section); };
    button.onkeydown = event => {
      if (event.isComposing || event.keyCode === 229) return;
      const index = event.key === "ArrowLeft" ? (i + sections.length - 1) % sections.length
        : event.key === "ArrowRight" ? (i + 1) % sections.length
        : event.key === "Home" ? 0 : event.key === "End" ? sections.length - 1 : -1;
      if (index < 0) return;
      event.preventDefault();
      select(sections[index]);
      buttons[index].focus();
    };
    tabs.append(button);
    return button;
  });
  let active: Section;
  function select(section: Section) {
    active = section;
    root.dataset.section = section;
    sections.forEach((name, i) => {
      const current = name === section;
      buttons[i].setAttribute("aria-selected", String(current));
      buttons[i].tabIndex = current ? 0 : -1;
      panes[name].hidden = !current;
    });
  }
  select("catalog");
  const details = element("details", "", "provider-readings");
  details.append(element("summary", t("检查详情", "Check details")), telemetry);
  panes.advanced.append(details);
  root.append(issues, notice, tabs);

  const labels = {
    config: t("配置", "Config"), program: http ? t("连接", "Connection") : t("程序", "Program"),
    account: t("账号", "Account"), models: t("模型目录", "Catalog"),
  };
  const cells = new Map<Metric, HTMLElement>();
  for (const key of Object.keys(labels) as Metric[]) {
    const cell = element("div");
    cell.append(element("dt", labels[key]));
    cells.set(key, cell);
    telemetry.append(cell);
  }
  function status(key: Metric, text: string, tone: Tone = "muted", at?: string | null) {
    const cell = cells.get(key)!;
    const value = element("dd", text, "sc-dot");
    value.dataset.tone = tone;
    cell.replaceChildren(cell.firstChild!, value);
    if (at) {
      const date = new Date(at);
      const time = element("time", date.toLocaleTimeString(locale, { hour12: false }));
      time.dateTime = at;
      time.title = date.toLocaleString(locale, { hour12: false });
      const stamp = element("dd");
      stamp.append(time);
      cell.append(stamp);
    }
  }

  function connectionLabel(http: boolean) {
    cells.get("program")!.firstChild!.textContent = http ? t("连接", "Connection") : t("程序", "Program");
  }
  return { root, actions, notice, issues, labels, ...panes, select, active: () => active,
    focus: () => buttons[sections.indexOf(active)].focus({ preventScroll: true }), status, connectionLabel };
}

export function createProviderConsole(provider: ProviderView, controls: {
  title: string;
  toggle(enabled: boolean): boolean;
  setMain(ref: string): void;
  prompt?: (ref: string) => void;
}, problem?: Failure,
  filters = { query: "", filter: "all" }) {
  const panes = providerPanels("provider", !!provider.options);
  const { root, issues, labels, select, status } = panes;
  const heading = element("div", "", "line provider-heading");
  const name = element("bdi", controls.title);
  name.title = provider.id;
  const enabled = provider.enabled !== false;
  const toggle = element("button", enabled ? t("已启用", "Enabled") : t("已停用", "Disabled"), "quiet sc-dot connection-enabled");
  toggle.type = "button";
  toggle.setAttribute("role", "switch");
  toggle.setAttribute("aria-checked", String(enabled));
  toggle.setAttribute("aria-label", t("启用连接 · ", "Enable connection · ") + provider.id);
  toggle.dataset.tone = enabled ? "ok" : "muted";
  toggle.title = enabled ? t("停用此连接会阻止新任务和续接", "Disable this connection to block new tasks and resumption")
    : t("启用此连接", "Enable this connection");
  toggle.onclick = event => {
    if (event.isTrusted && event.detail <= 1 && toggle.isConnected && controls.toggle(!enabled)) toggle.disabled = true;
  };
  heading.append(agentMark(driverAgent(provider.driver ?? "native", provider.acp_profile)), name, toggle);
  root.prepend(heading);
  if (provider.driver && provider.acp_profile !== "local-command") {
    const full = provider.permission_mode !== "approval";
    const access = element("span", full
      ? t("完全授权 · 可在工作区外写文件、运行命令", "Full access · May write files outside the workspace and run commands")
      : t("按需审批", "Ask for approval"), "connection-access");
    access.classList.toggle("warning", full);
    heading.after(access);
  }
  if (provider.options) {
    panes.catalog.append(element("p", t("连接更改生效后即可管理模型目录。请检查未完成的字段。",
      "Review incomplete fields. The catalog will be available once connection changes take effect."), "setup-hint catalog-pending"));
  }
  function repair(f?: Failure, verification = false): Repair | "diagnostics" {
    const path = !provider.options && (verification || f && executableFailure(f));
    const credential = provider.options && f && credentialFailure(f);
    const address = provider.options && f?.category === "network" && ["dns", "connection_refused", "tls"].includes(f.code);
    const access = f?.category === "permission" || f && credentialFailure(f);
    if (!path && !credential && !address && !access) return "diagnostics";
    const label = path ? t("定位程序路径", "Locate executable") : credential ? t("定位凭据", "Locate credentials")
      : address ? t("定位地址", "Locate URL") : t("连接与权限", "Connection & permissions");
    return { label, run() {
      if (!root.isConnected || root.closest("[inert]")) return;
      select("connection");
      const selector = path ? ".provider-executable, .acp-command input"
        : address ? ".provider-url .choice-trigger:enabled, .provider-url input:enabled"
        : provider.options ? '[data-reference="apiKey"] select'
        : f?.category === "permission" ? ".provider-permission" : ".provider-login";
      const field = panes.connection.querySelector<HTMLElement>(selector);
      if (!field || field.matches(":disabled")) return panes.focus();
      focusRepairField(field);
    } };
  }

  // Separate owners can complete in either order. Collapse duplicate receipts
  // without replacing another check's expanded block or its keyboard focus.
  const checks: Record<string, string> = {
    cli: labels.program, account: labels.account, discovery: labels.models,
    acp: t("ACP 程序", "ACP program"), probe: t("实例检查", "Instance check"),
  };
  const problems = new Map<string, { key: string; node: HTMLElement }>();
  function issue(source: string, error?: Failure | string, verification = false, state = "unverified", fields: ReturnType<typeof inspectionFields> = []) {
    const prior = problems.get(source);
    const f = typeof error === "string" ? undefined : error;
    const cause = verification ? verificationCause(f, state) : undefined;
    const node = f ? failureCapsule(f, repair(f, verification), cause, fields)
      : verification ? diagnosticBlock(cause ?? incompatibleVersion, [[t("状态", "State"), state], ...fields], repair(undefined, true), true)
      : typeof error === "string" ? diagnosticBlock(error, [
        [t("检查项", "Check"), checks[source]], [t("状态", "State"), failed], ...fields,
      ], "diagnostics") : undefined;
    const key = node?.textContent ?? "";
    if (prior && prior.key === key) return;
    prior?.node.remove();
    problems.delete(source);
    if (node) {
      problems.set(source, { key, node });
      issues.append(node);
    }
    const seen = new Set<string>();
    for (const item of problems.values()) {
      item.node.hidden = seen.has(item.key);
      seen.add(item.key);
    }
  }
  function inspection(source: string, error: unknown, summary: string, verification = false) {
    issue(source, inspectionFailure(error) ?? summary, verification, undefined, inspectionFields(error));
  }
  function observe(key: Metric, observation: ProbeObservation) {
    const { state, checked_at } = observation;
    const names = { ok: t("通过", "Passed"), failed, unknown: t("未知", "Unknown"), unsupported };
    status(key, names[state], state === "ok" ? "ok" : state === "failed" ? "error" : "muted", checked_at);
    issue("probe-" + key, inspectionFailure(observation));
  }
  function saved() {
    status("config", problem ? failed : t("已读取", "Loaded"), problem ? "error" : "ok");
    issue("config", problem);
  }
  function draft() {
    // Official discovery owns its report until the path or login changes.
    // A catalog edit alone does not invalidate that evidence.
    for (const source of problems.keys()) {
      if (provider.driver && (source === "discovery" || source === "acp")) continue;
      issue(source);
    }
    status("config", t("草稿", "Draft"), "warn");
    if (provider.acp_profile !== "local-command") {
      status("program", unchecked);
      status("account", unchecked);
    }
    if (provider.options) status("models", offline);
  }
  saved();
  status("program", unchecked);
  status("account", unchecked);
  status("models", offline);
  function modelActions(id: string, main: boolean) {
    const ref = provider.id + "/" + id;
    const actions: HTMLButtonElement[] = [];
    const prompt = controls.prompt;
    if (prompt) {
      const edit = iconButton(element("button", "", "quiet"), "draft", t("编辑提示词 · ", "Edit prompt · ") + ref);
      edit.type = "button";
      edit.onclick = event => { if (event.detail <= 1 && edit.isConnected) prompt(ref); };
      actions.push(edit);
    }
    const star = iconButton(element("button", "", "quiet default-model"), "star",
      (main ? t("默认主模型 · ", "Default main model · ") : t("设为默认主模型 · ", "Set as default main model · ")) + ref);
    star.type = "button";
    star.setAttribute("aria-pressed", String(main));
    star.disabled = main || !enabled;
    star.onclick = event => { if (event.detail <= 1 && star.isConnected) controls.setMain(ref); };
    actions.push(star);
    return actions;
  }
  return { ...panes, heading, name, toggle, filters, modelActions, issue, inspection, observe, repair, saved, draft };
}
