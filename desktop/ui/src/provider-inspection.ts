import { t, locale } from "./i18n";
import { provider_models_discover, provider_probe } from "./bridge";
import { createChoice, type ChoiceItem } from "./choice";
import { loadChoices, type SavedCatalog } from "./settings-choices";
import { localModels, presetFor, presets } from "./model-presets";
import { element } from "./turn";
import type {
  BridgeError, InspectionReason, Negotiated, PresetModelsDiscoverReport, ProviderModelsDiscoverReport, ProviderProbeReport,
  ProviderView,
} from "./types";
import "./provider-inspection.css";

export interface ProviderInspectionOptions {
  ack: Negotiated;
  provider_id: string;
  expected_revision?: string;
  provider?: ProviderView;
  discover?: boolean;
  current: () => boolean;
  catalog?: SavedCatalog;
  onSelect?: (model_key: string, saved_revision: string, discovered: readonly string[], configured?: boolean) => void;
}

const reasons: Record<InspectionReason, string> = {
  config_invalid: t("已保存的配置无效", "Invalid saved configuration"),
  credential_unavailable: t("无法读取所引用的凭据", "Can’t read the referenced credentials"),
  auth_required: t("服务要求有效凭据（401）", "The service requires valid credentials (401)"),
  unsupported: t("不支持模型列表接口", "Model list endpoint unsupported"),
  unsupported_profile: t("不支持此官方产品配置", "Unsupported official product configuration"),
  unsupported_driver: t("不支持此后端", "Unsupported backend"),
  executable_missing: t("未找到本机程序", "Local program not found"),
  executable_unsafe: t("程序位置未通过安全检查", "Program location failed a safety check"),
  executable_unknown: t("无法核实程序位置", "Can’t verify the program location"),
  forbidden: t("服务拒绝访问（403）", "Access denied (403)"),
  rate_limited: t("请求过于频繁（429）", "Too many requests (429)"),
  remote_unavailable: t("远端服务不可用", "Remote service unavailable"),
  redirect_blocked: t("已阻止重定向", "Redirect blocked"),
  response_invalid: t("模型列表响应无效", "Invalid model list response"),
  response_too_large: t("模型列表响应过大", "Model list response too large"),
  deadline_exceeded: t("检查超时", "Check timed out"),
};
const errors = new Map(Object.entries({
  ...reasons,
  inspection_busy: t("此实例正在检查，或同时检查的项目已达上限，请稍后再试",
    "A check is in progress or the concurrency limit has been reached. Try again later"),
  unknown_provider: t("未找到已保存的实例，请核对实例 ID", "Saved instance not found. Check the instance ID"),
  config_conflict: t("配置或凭据已变化，请刷新后重新选择实例",
    "Configuration or credentials changed. Refresh and select the instance again"),
  config_io_error: t("无法读取配置，请检查文件和访问权限",
    "Can’t read the configuration. Check the file and permissions"),
  config_unsafe: t("配置文件未通过安全检查", "Configuration file failed a safety check"),
  invalid_workspace: t("当前项目无效，请重新打开项目", "The current project is invalid. Reopen it"),
  invalid_argument: t("请核对实例 ID 和保存版本", "Check the instance ID and saved version"),
  unsupported_command: t("本次连接不支持这项检查", "This connection doesn’t support this check"),
  instance_changed: t("本机 Core 已更换，请重新选择实例",
    "The local Core changed. Select the instance again"),
  not_connected: t("本机 Core 未连接", "Not connected to the local Core"),
  closed: t("连接已关闭", "Connection closed"),
  transport_error: t("检查连接中断", "Check connection interrupted"),
  core_closing: t("本机 Core 正在关闭", "Local Core shutting down"),
  cancelled: t("已取消", "Canceled"),
  protocol_error: t("检查请求或回执未通过校验", "Check request or response failed validation"),
  invalid_result: t("检查回执无效", "Invalid check response"),
}));

export function inspectionProblem(error: unknown) {
  const failure = error as BridgeError | null;
  const message = errors.get(failure?.code ?? "") ?? t("未能取得检查结果", "Couldn’t get the check results");
  const id = failure?.request_id;
  return message + (id && /^[A-Za-z0-9_.:-]{1,64}$/.test(id) ? t("\n请求 ID  ", "\nRequest ID  ") + id : "");
}

function localTime(at: string) {
  return new Date(at).toLocaleString(locale, { hour12: false });
}

function observations(report: ProviderProbeReport) {
  const list = element("dl");
  const states = { ok: t("通过", "Passed"), failed: t("失败", "Failed"), unknown: t("未知", "Unknown"), unsupported: t("不支持", "Unsupported") };
  for (const [label, item] of [
    [t("配置", "Configuration"), report.config], [t("程序位置", "Program location"), report.executable],
    [t("网络", "Network"), report.network], [t("认证", "Authentication"), report.auth],
  ] as const) {
    const row = element("dd");
    row.append(element("strong", states[item.state], item.state));
    if (item.reason) row.append(element("span", reasons[item.reason]));
    row.append(item.checked_at === null ? element("span", t("未执行", "Not run")) : element("time", localTime(item.checked_at)));
    list.append(element("dt", label), row);
  }
  return list;
}

export function discoverySummary({ state, ids, reason }: ProviderModelsDiscoverReport | PresetModelsDiscoverReport) {
  const count = ids.length.toLocaleString(locale);
  const summary = state === "unsupported" ? t("此实例不支持模型发现", "This instance doesn’t support model discovery")
    : state === "truncated" ? (locale === "zh-CN"
      ? `列表已截断，本次返回 ${count} 个候选`
      : `List truncated · ${count} returned`)
    : ids.length ? (locale === "zh-CN" ? `列表完整，共 ${count} 个候选` : `Complete list · ${count} returned`)
    : t("列表完整，没有候选模型", "Complete list · No candidates");
  return reason ? summary + " · " + reasons[reason] : summary;
}

const labels = { local: t("本机检查", "Check locally"), remote: t("联网检查（列表首页）", "Check online (first page)"), discover: t("联网发现模型", "Discover models online") };

export function createProviderInspection({
  ack, provider_id, expected_revision, current, onSelect, provider, catalog, discover: entered,
}: ProviderInspectionOptions): { element: HTMLElement; dispose(): void } {
  const root = element("section", "", "provider-inspection");
  const heading = element("h3", t("检查已保存的实例 · ", "Check saved instance · "));
  heading.append(element("bdi", provider_id));
  const actions = element("div", "", "line");
  actions.setAttribute("role", "group");
  actions.setAttribute("aria-label", t("已保存的实例 ", "Saved instance ") + provider_id);
  const status = element("p", "", "setup-hint");
  status.setAttribute("role", "status");
  const result = element("div");
  const manage = ack.capabilities.includes("config_manage");
  const probe = ack.capabilities.includes("provider_probe");
  const discover = !provider?.driver && ack.capabilities.includes("provider_models_discover");
  const preset = provider && presetFor(provider);
  const suggestions = preset ? localModels(preset) : [];
  const key = provider?.options?.apiKey;
  const hasCredential = key && (key.source === "literal" || key.source === "file" ||
    key.source === "env" && !!key.key && (key.local_set || key.process_override));
  const params = expected_revision === undefined ? { provider_id } : { provider_id, expected_revision };
  let pending: AbortController | undefined;
  let disposed = false;
  const live = () => !disposed && root.isConnected && current();
  let discovered: readonly string[] = [];
  let refreshChoices: (() => void) | undefined;

  function button(label: string, click: (node: HTMLButtonElement) => void) {
    const node = element("button", label);
    node.type = "button";
    node.onclick = (event) => {
      if (event.isTrusted && event.detail <= 1 && live()) click(node);
    };
    return node;
  }
  root.onkeydown = (event) => {
    if ((event.repeat || event.isComposing) && (event.key === "Enter" || event.key === " ")) event.preventDefault();
  };

  function candidates(container: HTMLElement, ids: readonly string[], revision: string, title: string) {
    const select = manage ? onSelect : undefined;
    const hint = select ? t("选择后可核对设置，确认保存才会写入。",
      "Review the settings after selecting a model. Only saving writes changes.") : t("本次仅供查看。", "View only.");
    const list = element("ul");
    list.setAttribute("aria-label", title);
    if (!select) list.tabIndex = 0;
    else list.onkeydown = (event) => {
      if (event.key !== "Home" && event.key !== "End") return;
      event.preventDefault();
      const row = event.key === "Home" ? list.firstElementChild : list.lastElementChild;
      row!.querySelector("button")!.focus();
    };
    for (const id of ids) {
      const row = element("li");
      const key = element("bdi", id);
      if (select) {
        const edit = button("", () => {
          if (!root.contains(list)) return;
          select(id, revision, discovered);
        });
        edit.className = "quiet";
        edit.append(key, element("span", t("选择", "Select")));
        row.append(edit);
      } else row.append(key);
      list.append(row);
    }
    container.append(element("h3", title), element("p", hint, "setup-hint"), list);
  }

  const cancel = button(t("取消本次检查", "Cancel this check"), () => {
    if (!pending || pending.signal.aborted) return;
    status.textContent = t("正在取消本次检查…", "Canceling this check…");
    cancel.setAttribute("aria-disabled", "true");
    pending.abort();
  });
  cancel.hidden = true;
  const controls: HTMLButtonElement[] = [];

  function chooseModel(select: NonNullable<typeof onSelect>, revision: string) {
    let saved: ChoiceItem[] = [];
    const manual = element("div", "", "line");
    const key = element("input");
    key.autocomplete = "off";
    key.spellcheck = false;
    key.placeholder = t("自定义模型键，如 vendor/model", "Custom model key, e.g. vendor/model");
    key.setAttribute("aria-label", key.placeholder);
    const submit = () => {
      if (!live()) return;
      if (!key.value || key.value !== key.value.trim() || /\p{Cc}/u.test(key.value)) {
        key.setCustomValidity(t("请填写有效的模型键。", "Enter a valid model key."));
        key.reportValidity();
        return;
      }
      select(key.value, revision, discovered);
    };
    const open = button(t("打开或新增", "Open or add"), submit);
    key.oninput = () => key.setCustomValidity("");
    key.onkeydown = event => {
      if (event.key === "Enter" && !event.repeat && !event.isComposing) submit();
    };
    manual.hidden = true;
    manual.append(key, open);
    const picker = createChoice({
      label: t("选择或新增模型", "Choose or add a model"), value: "", current: live, modelMenu: true,
      items() {
        const rows = new Map(saved.map(row => [row.value, row]));
        for (const [ids, group] of [[discovered, t("账号发现", "Account models")],
          [suggestions, t("离线建议", "Offline suggestions")]] as const) {
          for (const value of ids) if (!rows.has(value)) rows.set(value, { value, label: value, group });
        }
        return [...rows.values()];
      },
      onPick: value => select(value, revision, discovered, saved.some(item => item.value === value)),
      createLabel: t("自定义模型键…", "Custom model key…"),
      onCreate(query) {
        manual.hidden = false;
        if (query) key.value = query;
        key.focus();
      },
      onOpen(panel) {
        refreshChoices = () => { if (panel.current()) panel.refresh(); };
        if (!catalog) return;
        void loadChoices(panel, async () => {
          const page = await catalog.read();
          if (!panel.current()) return;
          saved = page.items.flatMap(item => {
            if (item.provider_id !== provider_id || !item.model) return [];
            const value = item.model.slice(provider_id.length + 1);
            const group = item.manual ? t("透传绑定", "Pass-through bindings") : t("已配置", "Configured");
            return [{ value, label: value, group, detail: item.name ?? "" }];
          });
        });
      },
    });
    root.append(picker.root, manual);
  }

  async function run(action: keyof typeof labels, trigger: HTMLButtonElement, automatic = false) {
    if (pending || automatic && document.hidden) return;
    const controller = new AbortController();
    pending = controller;
    const onHide = () => { if (document.hidden) controller.abort(); };
    if (automatic) document.addEventListener("visibilitychange", onHide);
    const call = { ack, current: () => pending === controller && live() && (!automatic || !document.hidden), signal: controller.signal };
    const name = labels[action];
    if (action === "discover") {
      discovered = [];
      refreshChoices?.();
    }
    result.replaceChildren();
    status.classList.remove("warning");
    status.textContent = (locale === "zh-CN" ? `正在${name}…` : `${name}…`);
    cancel.hidden = false;
    if (document.activeElement === trigger) cancel.focus();
    for (const control of controls) control.disabled = true;
    try {
      const report = action === "discover"
        ? await provider_models_discover({ ...call, params })
        : await provider_probe({ ...call, params: { ...params, scope: action } });
      if (!call.current() || controller.signal.aborted) return;
      status.textContent = `${name} · ${localTime(report.checked_at)}`;
      if ("ids" in report) {
        if (expected_revision && report.saved_revision !== expected_revision) throw { code: "config_conflict" };
        discovered = report.ids;
        refreshChoices?.();
        status.textContent += " · " + discoverySummary(report);
        if (report.ids.length) candidates(result, report.ids, report.saved_revision, t("远端账号列表", "Remote account models"));
      } else {
        result.append(observations(report));
        if (action === "remote") result.append(element("p", t("网络可达不代表认证通过。", "Network access doesn’t confirm authentication."), "setup-hint"));
      }
    } catch (error) {
      if (!call.current() || controller.signal.aborted) return;
      status.classList.add("warning");
      status.textContent = name + " · " + inspectionProblem(error);
    } finally {
      if (automatic) document.removeEventListener("visibilitychange", onHide);
      pending = undefined;
      if (controller.signal.aborted) status.textContent = t("已取消本次检查。", "Check canceled.");
      for (const control of controls) control.disabled = false;
      if (live() && document.activeElement === cancel) trigger.focus();
      cancel.hidden = true;
      cancel.removeAttribute("aria-disabled");
    }
  }

  const edit = manage && provider?.options && onSelect;
  root.hidden = (!probe && !discover && !suggestions.length && !edit) || ack.major !== 1 || ack.minor !== 7;
  root.append(heading);
  if (manage && !expected_revision?.trim()) {
    root.append(element("p", t("请刷新设置并重新选择已保存的实例。",
      "Refresh settings and select a saved instance again."), "setup-hint"));
  } else {
    if (edit && expected_revision) chooseModel(edit, expected_revision);
    if (probe) {
      controls.push(button(labels.local, node => void run("local", node)));
      if (!provider?.driver) controls.push(button(labels.remote, node => void run("remote", node)));
    }
    const fetchModels = button(labels.discover, node => void run("discover", node));
    if (discover) controls.push(fetchModels);
    actions.append(...controls, cancel);
    const hint = provider?.driver ? t("官方程序只检查本机声明和程序位置，不查询登录账号。",
      "Official program checks inspect only the local declaration and program location. They don’t query the signed-in account.")
      : t("联网时仅使用已保存的 HTTP 配置和凭据读取列表，不发起推理请求。",
        "Online checks only use saved HTTP settings and credentials to read the list. No inference request is sent.");
    if (preset) root.append(element("p", presets[preset].name + " · " + presets[preset].baseURL, "setup-hint"));
    root.append(element("p", hint + t("候选不代表账号权限、模型能力或限额。",
      " Candidates don’t guarantee account access, capabilities or limits."), "setup-hint"), actions, status, result);
    if (suggestions.length && expected_revision) {
      const local = element("div");
      candidates(local, suggestions, expected_revision, t("离线建议 · 内置目录", "Offline suggestions · Built-in catalog"));
      root.append(local);
    }
    if (entered && manage && discover && expected_revision && preset && hasCredential) {
      // Only an explicit directory selection can set entered. A refresh,
      // reconnect or reopened drawer may rebuild the panel but cannot dial.
      queueMicrotask(() => {
        if (live() && !root.hidden) void run("discover", fetchModels, true);
      });
    }
  }
  return {
    element: root,
    dispose() {
      disposed = true;
      pending?.abort();
      root.remove();
    },
  };
}
