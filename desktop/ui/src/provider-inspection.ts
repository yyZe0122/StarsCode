import { supportsMethod } from "./protocol-helpers";
import { iconButton, iconReason } from "./star-icons";
import { bindContextMenu, controlItem, copyModel } from "./context-menu";
import { t, locale } from "./i18n";
import { appendInspectionFailure, credentialFailure, failureCapsule, failureInfo, inspectionFailure, inspectionIDs } from "./failure";
import { config_get, provider_models_discover, provider_probe } from "./bridge";
import { choiceButton, createChoice, type ChoiceItem } from "./choice";
import { effortChoices } from "./model-editor";
import { createBindingEditor } from "./binding-editor";
import { displayReport, httpCredentialsReady, inspectionSlot, type DiscoveryState } from "./discovery-cache";
import { automaticPreference, customConnection, observeRefreshPreference, setAutoEnabled } from "./provider-refresh";
import { currentCatalog } from "./provider-catalog";
import { watchInspection } from "./foreground-inspections";
import { catalogTools, tableHead } from "./official-list";
import { checking, failed, unchecked, unsupported, type ProviderConsole } from "./provider-console";
import { invalid, validBaseURL } from "./first-setup";
import { addModels, firstModelNotice, httpModelTable, loadChoices, slotNames, type SavedCatalog } from "./settings-choices";
import { httpProtocol, localModels, presetFor, presets } from "./model-presets";
import { element } from "./turn";
import type {
  BridgeError, ConfigApplyParams, ConfigOperation, ConfigSlot, ConfigView, InspectionReason, Negotiated,
  PresetModelsDiscoverReport, ProviderModelsDiscoverReport, ProviderProbeReport, ProviderView,
} from "./types";
import "./provider-inspection.css";

export interface HttpModelChange extends ConfigApplyParams {
  provider_id: string;
  // Only for an add-and-use request from a model picker. Always a full reference.
  selectModel?: string;
}

export interface ProviderInspectionOptions {
  ack: Negotiated;
  provider_id: string;
  expected_revision?: string;
  provider?: ProviderView;
  current: () => boolean;
  catalog?: SavedCatalog;
  ui?: ProviderConsole;
  view?: ConfigView;
  selecting?: boolean;
  onApply?: (change: HttpModelChange) => void;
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
  auth_required: t("请核对登录状态和当前账号", "Check the current account and sign-in status"),
  forbidden: t("无权执行这项检查，请核对实例和访问权限", "Check the provider and access permissions"),
  version_mismatch: t("本机程序版本不兼容", "Incompatible local program version"),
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

export function inspectionSummary(error: unknown, specific?: string) {
  const failure = inspectionFailure(error);
  const code = (error as BridgeError | null)?.code;
  return specific ?? (failure && failure.code !== "command_failed" ? failureInfo(failure).summary : errors.get(code ?? ""))
    ?? t("未能取得检查结果", "Couldn’t get the check results");
}

export function inspectionProblem(error: unknown, specific?: string) {
  return [inspectionSummary(error, specific), ...inspectionIDs(error).map(([name, id]) => name + "  " + id)].join("\n");
}

function localTime(at: string) {
  return new Date(at).toLocaleString(locale, { hour12: false });
}

function observations(report: ProviderProbeReport, ui?: ProviderConsole) {
  const list = element("dl");
  const states = { ok: t("通过", "Passed"), failed: t("失败", "Failed"), unknown: t("未知", "Unknown"), unsupported: t("不支持", "Unsupported") };
  for (const [label, item] of [
    [t("配置", "Configuration"), report.config], [t("程序位置", "Program location"), report.executable],
    [t("网络", "Network"), report.network], [t("认证", "Authentication"), report.auth],
  ] as const) {
    const row = element("dd");
    row.append(element("strong", states[item.state], item.state));
    const failure = inspectionFailure(item);
    if (failure && !ui) row.append(failureCapsule(failure, "diagnostics"));
    else if (!failure && item.reason) row.append(element("span", reasons[item.reason]));
    row.append(item.checked_at === null ? element("span", t("未执行", "Not run")) : element("time", localTime(item.checked_at)));
    list.append(element("dt", label), row);
  }
  return list;
}

export function discoverySummary(report: ProviderModelsDiscoverReport | PresetModelsDiscoverReport) {
  const { state, ids, reason } = report;
  if (report.failure && state !== "unsupported" && !ids.length) {
    return reason && !inspectionFailure(report) ? reasons[reason] : t("未能获取模型列表", "Couldn’t fetch the model list");
  }
  const count = ids.length.toLocaleString(locale);
  const summary = state === "unsupported" ? t("此实例不支持模型发现", "This instance doesn’t support model discovery")
    : state === "truncated" ? (locale === "zh-CN"
      ? `列表已截断，本次返回 ${count} 个候选`
      : `List truncated · ${count} returned`)
    : ids.length ? (locale === "zh-CN" ? `列表完整，共 ${count} 个候选` : `Complete list · ${count} returned`)
    : t("列表完整，没有候选模型", "Complete list · No candidates");
  return reason && !inspectionFailure(report) ? summary + " · " + reasons[reason] : summary;
}

type ModelTable = Awaited<ReturnType<typeof httpModelTable>>;
type ModelRow = { key: string; name: string; source: string; slots: ConfigSlot[]; via?: string };

export function createHttpModels({
  ack, provider_id, provider, expected_revision, current, catalog, view, ui, onApply, onSelect, selecting = false,
}: ProviderInspectionOptions & { provider: ProviderView; expected_revision: string }) {
  const root = element("section", "", "http-models");
  const header = element("div", "", "line");
  const heading = element("h3", t("模型", "Models"));
  const add = choiceButton(selecting ? t("＋ 添加并选用", "＋ Add and use") : t("＋ 添加模型", "＋ Add model"));
  const refresh = iconButton(choiceButton(""), "refresh", t("刷新账号模型", "Refresh account models"));
  refresh.disabled = add.disabled = true;
  header.append(heading, add);
  if (ui) refresh.classList.add("mini-action");
  (ui?.actions ?? header).append(refresh);
  const { tools, search, filter } = catalogTools(true, ui?.filters);
  const status = element("div", "", "setup-hint");
  status.setAttribute("role", "status");
  const note = element("p", t("正在核对已保存的模型…", "Checking saved models…"), "setup-hint");
  iconReason(refresh, note.textContent!);
  const list = element("ul", "", "sc-table http-table");
  list.setAttribute("aria-label", t("实例模型", "Instance models"));
  const dialog = element("dialog", "", "provider-dialog http-model-confirm");
  dialog.onclose = () => { if (!dialog.open) dialog.replaceChildren(); };
  const effortColumn = !!ui && !selecting && !!onApply && !!catalog && ["openai-chat", "openai-responses"].includes(httpProtocol(provider));
  root.classList.toggle("with-effort", effortColumn);
  const columns = tableHead(effortColumn);
  columns.hidden = true;
  const empty = element("p", t("没有匹配的模型。", "No matching models."), "setup-hint");
  empty.hidden = true;
  root.append(header, tools, status, note, columns, list, empty, dialog);
  root.oninput = event => event.stopPropagation();
  const prefix = provider_id + "/";
  const preset = presetFor(provider);
  const suggestions = preset ? localModels(preset) : [];
  let table: ModelTable | undefined;
  let discovered: readonly string[] = [];
  let inspection: ReturnType<typeof watchInspection> | undefined;
  let stopAutoRefresh: (() => void) | undefined;
  let disposed = false;
  const live = () => !disposed && root.isConnected && current();
  const validKey = (key: string) => !!key && key === key.trim() && !/\p{Cc}/u.test(key);
  const realKey = (key: string) => table?.aliases.get(key) ?? key;

  function apply(ops: ConfigOperation[], key?: string) {
    if (!live() || !table || !onApply) return;
    onApply({ provider_id, expected_revision, ops, ...(selecting && key && { selectModel: prefix + key }) });
  }

  function confirm(title: string, content: HTMLElement, action: string, accept: () => ConfigOperation[] | undefined, key?: string) {
    const cancel = choiceButton(t("取消", "Cancel"), "model-back");
    const save = choiceButton(action, key ? "primary" : "danger");
    const actions = element("div", "", "model-actions");
    cancel.autofocus = true;
    cancel.onclick = () => dialog.close();
    save.onclick = event => {
      if (!event.isTrusted || event.detail > 1 || !dialog.open || !live()) return;
      const ops = accept();
      if (!ops) return;
      dialog.close();
      apply(ops, key);
    };
    actions.append(cancel, save);
    dialog.setAttribute("aria-label", title);
    dialog.replaceChildren(element("h2", title), content, actions);
    dialog.showModal();
  }

  function remove(key: string) {
    if (!view || !table || !table.keys.has(key) || selecting) return;
    // The shorter reference selects the prefixed key only when the exact key is absent.
    const alias = key.startsWith(prefix) && !table.keys.has(key.slice(prefix.length)) ? key : undefined;
    const editor = createBindingEditor(view, catalog, {
      deletion: { op: "delete_model", provider_id, model_key: key }, alias, lastModel: table.keys.size === 1,
    });
    confirm(t("确认删除模型", "Confirm model deletion"), editor.fields, t("确认删除", "Confirm deletion"), editor.operations);
  }

  function addModel(key: string) {
    if (!live() || add.disabled) return;
    if (!validKey(key)) return invalid(search, t("请输入模型 ID，不能包含控制字符或首尾空格。",
      "Enter a model ID without control characters or surrounding spaces."));
    const saved = table?.keys.has(realKey(key)) ?? false;
    if (saved || !onApply || !table) return onSelect?.(key, expected_revision, discovered, saved);
    const ops = addModels(provider_id, key, {}, table.manual ? table.bindings : undefined);
    if (!table.manual) return confirm(t("创建模型", "Create model"), element("bdi", prefix + key),
      selecting ? t("创建并选用", "Create and use") : t("创建模型", "Create model"), () => ops, key);
    const notice = firstModelNotice(table.bindings);
    const target = element("p", t("添加模型 · ", "Add model · "));
    target.append(element("bdi", prefix + key));
    notice.prepend(target);
    confirm(t("建立模型目录", "Create model catalog"), notice,
      selecting ? t("添加并选用", "Add and use") : t("确认添加", "Confirm addition"), () => ops, key);
  }

  // Preferences live in individual declarations. Read the selected row at
  // the catalog revision instead of probing every model while browsing.
  const effortLevels = new Map(Object.entries(provider.supported_efforts ?? {}));
  function effortControl(key: string) {
    const supported = effortLevels.get(key) ?? [];
    let items: ChoiceItem[] = [];
    let value = "";
    const label = t("强度", "Effort");
    const choice = createChoice({
      label, value: () => value, items: () => items, current: live,
      onOpen(panel) {
        items = [];
        panel.refresh();
        void loadChoices(panel, async () => {
          const saved = await catalog!.get({ provider_id, model_key: key });
          if (!panel.current()) return;
          if (!saved.model || saved.provider?.id !== provider_id || saved.saved_revision !== expected_revision) throw new Error();
          value = saved.model.reasoningEffort ?? "";
          const levels = effortChoices(supported, value);
          function options() {
            const text = panel.search.value;
            const custom = !supported.length && validKey(text) && !text.includes("{file:") && text !== value;
            items = custom ? [{ value: text, label: t("使用自定义强度 · ", "Use custom effort · ") + text }, ...levels] : levels;
            panel.refresh();
          }
          if (!supported.length) {
            panel.search.placeholder = t("输入自定义强度", "Enter a custom effort");
            panel.search.addEventListener("input", options);
          }
          options();
          choice.refresh();
        });
      },
      onPick(reasoningEffort) {
        if (value !== reasoningEffort) apply([{ op: "put_model", provider_id, model_key: key, fields: { reasoningEffort } }]);
      },
    });
    choice.trigger.setAttribute("aria-label", label + " · " + prefix + key);
    choice.root.classList.add("catalog-effort");
    return choice.root;
  }

  function render() {
    if (!table && add.disabled) return;
    const rows = new Map<string, ModelRow>();
    function row(key: string, source = "") {
      const actual = realKey(key);
      if (!rows.has(actual)) rows.set(actual, { key: actual, name: table?.keys.get(actual) ?? "", source, slots: [] });
      return rows.get(actual)!;
    }
    if (table) {
      for (const key of table.keys.keys()) row(key);
      for (const [key, slots] of table.bindings) {
        const item = row(key, t("透传绑定", "Pass-through assignment"));
        item.slots.push(...slots);
        if (item.key !== key) item.via = key;
      }
    }
    for (const key of discovered) row(key, t("账号发现", "Account model"));
    for (const key of suggestions) row(key, t("离线建议", "Offline suggestion"));
    const query = search.value.toLowerCase();
    if (validKey(search.value)) row(search.value, t("手填", "Entered manually"));
    list.replaceChildren();
    for (const { key, name, source, slots, via } of rows.values()) {
      if (query && ![key, name, via].some(text => text?.toLowerCase().includes(query))) continue;
      const saved = table?.keys.has(key) ?? false;
      if (filter.value === "added" && !saved || filter.value === "bound" && !slots.length
        || filter.value === "remote" && !discovered.includes(key) || filter.value === "offline" && !suggestions.includes(key)) continue;
      const entry = element("li", "", "sc-table-row");
      const label = element("label", "", "official-choice");
      const box = element("input");
      box.type = "checkbox";
      box.setAttribute("role", "switch");
      box.className = "catalog-toggle";
      box.checked = saved;
      box.disabled = !table || !onApply || saved && selecting;
      box.setAttribute("aria-label", (saved ? t("移除模型 · ", "Remove model · ") : t("添加模型 · ", "Add model · ")) + key);
      box.onclick = event => {
        // A checkbox reflects the last confirmed revision until the owner reloads it.
        event.preventDefault();
        if (!event.isTrusted || event.detail > 1 || !live() || !entry.isConnected) return;
        if (saved) remove(key);
        else addModel(key);
      };
      const copy = element("span");
      copy.append(element("bdi", key));
      const detail = [name, via && t("引用 · ", "Reference · ") + prefix + via, ...slots.map(slot => slotNames[slot])]
        .filter(Boolean).join(" · ");
      if (detail) copy.append(element("small", detail));
      label.append(box);
      const actions = element("div", "", "catalog-actions");
      const badge = element("span", source || t("已保存", "Saved"), "sc-badge");
      if (saved) badge.dataset.tone = "ok";
      else if (discovered.includes(key)) badge.dataset.tone = "running";
      entry.append(copy, badge);
      if (effortColumn) entry.append(saved ? effortControl(key) : element("span", "—", "catalog-effort"));
      entry.append(actions);
      const menu = [copyModel(prefix + (via ?? key))];
      if (ui && !selecting && onApply && (saved || table?.manual && slots.length)) {
        for (const button of ui.modelActions(via ?? key, slots.includes("main"))) {
          actions.append(button);
          menu.push(controlItem(button));
        }
      }
      if (onSelect) {
        const edit = iconButton(choiceButton(""), "tune", t("高级编辑 · ", "Advanced · ") + key);
        const inspect = (event: MouseEvent | KeyboardEvent) => {
          if (event.isTrusted && event.detail <= 1 && live() && entry.isConnected) onSelect(via ?? key, expected_revision, discovered, saved);
        };
        edit.onclick = inspect;
        menu.push(controlItem(edit, edit.title, inspect));
        actions.append(edit);
      }
      actions.append(label);
      bindContextMenu(entry, () => ({ current: live, items: menu }));
      list.append(entry);
    }
    columns.hidden = list.hidden = !list.childElementCount;
    empty.hidden = !list.hidden;
  }

  search.oninput = () => { search.setCustomValidity(""); render(); };
  filter.oninput = render;
  search.onkeydown = event => {
    if (event.key !== "Enter" || event.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    if (!event.repeat) addModel(search.value);
  };
  add.onclick = event => {
    if (!event.isTrusted || event.detail > 1 || !live()) return;
    if (search.value) addModel(search.value);
    else search.focus();
  };

  function unavailable(reason: string, error?: unknown) {
    if (refresh.disabled) iconReason(refresh, reason);
    status.textContent = inspectionProblem(error, reason) + t("。仍可手填模型 ID。", ". You can still enter a model ID.");
    const failure = inspectionFailure(error);
    if (ui) {
      if (failure && credentialFailure(failure)) ui.status("account", t("凭据不可用", "Credentials unavailable"), "error");
      else if (failure?.category === "network" || failure?.category === "proxy") ui.status("program", failed, "error");
      if (error && error !== view) ui.inspection("discovery", error, reason);
    } else appendInspectionFailure(status, error);
  }

  function showDiscovery(state: DiscoveryState) {
    const busy = state.status === "pending";
    refresh.disabled = false;
    refresh.ariaDisabled = String(busy);
    refresh.setAttribute("aria-busy", String(busy));
    iconReason(refresh, busy ? checking : "");
    ui?.issue("discovery");
    const displayed = displayReport(state);
    discovered = displayed && "ids" in displayed ? displayed.ids : [];
    if (state.status === "ready" && "ids" in state.report) {
      const { report } = state;
      const summary = discoverySummary(report);
      const count = report.ids.length.toLocaleString(locale);
      if (report.state === "unsupported") ui?.status("models", unsupported, "muted", report.checked_at);
      else if (report.failure) ui?.status("models", failed, "error", report.checked_at);
      else {
        ui?.status("models", report.state === "truncated" ? t(`部分 · ${count}`, `Partial · ${count}`)
          : t(`返回 ${count} 项`, `${count} returned`), report.state === "truncated" ? "warn" : "ok", report.checked_at);
        ui?.status("program", t("列表可达", "List reachable"), "ok", report.checked_at);
      }
      if (report.state !== "complete" || !report.ids.length || report.failure) unavailable(summary, report.failure ? report : undefined);
      else status.textContent = summary;
    } else if (state.status === "failed") {
      ui?.status("models", failed, "error");
      unavailable(inspectionSummary(state.error), state.error);
      if (displayed) status.append(t(" 显示上次结果。", " Showing previous results."));
    } else {
      if (!busy) {
        ui?.status("program", unchecked);
        ui?.status("account", unchecked);
      }
      ui?.status("models", busy ? checking : t("未查询", "Not checked"), busy ? "running" : "muted");
      status.textContent = busy ? t("正在获取账号模型…", "Fetching account models…")
        : t("尚未获取账号模型，可手动刷新。", "No account models fetched yet. Refresh to check now.");
    }
    render();
  }
  refresh.onclick = event => {
    if (event.isTrusted && event.detail <= 1 && !refresh.disabled && refresh.ariaDisabled !== "true") void inspection?.refresh(true);
  };

  async function autoRefresh() {
    const id = await customConnection(provider).catch(() => undefined);
    if (!live()) return;
    const row = element("div", "", "provider-auto-refresh");
    const label = element("label", "", "provider-toggle");
    const toggle = element("input");
    toggle.type = "checkbox";
    const available = !view?.failure && httpCredentialsReady(provider) && supportsMethod(ack, "provider_models_discover");
    toggle.disabled = true;
    label.append(toggle, t("允许自动获取此连接的模型", "Automatically fetch models for this connection"));
    const hint = element("small", t("无法核实完整地址或凭据引用，不能开启自动获取。",
      "Automatic discovery requires a verifiable address and credential reference."));
    hint.setAttribute("role", "status");
    row.append(label, hint);
    header.after(row);
    if (!id) return;
    const sync = () => {
      const preference = automaticPreference(id);
      toggle.checked = preference === "on";
      toggle.indeterminate = preference === "unavailable";
      toggle.disabled = !toggle.checked && !available;
      hint.textContent = preference === "unsaved"
        ? t("偏好未能保存。此窗口已关闭自动获取，其他窗口或重启后仍可能自动获取。请检查本机存储。",
          "Preference not saved. Automatic discovery is off in this window, but may still run in other windows or after restart. Check local storage.")
        : preference === "unavailable"
          ? t("无法读取本机偏好，核实授权前不会自动获取。", "Can’t read local preferences. Automatic discovery requires a verified opt-in.")
          : t("启动、定时和刷新全部时，将使用已保存的凭据访问此地址。", "Use saved credentials at this address on startup, scheduled checks and Refresh all.");
    };
    stopAutoRefresh = observeRefreshPreference(sync, id);
    toggle.onchange = event => {
      event.stopPropagation();
      if (!event.isTrusted || !live() || currentCatalog(ack)?.revision !== expected_revision) return sync();
      setAutoEnabled(ack, id, toggle.checked);
    };
  }

  async function start() {
    if (!live()) return;
    try {
      view ??= await config_get({ params: { provider_id } });
      if (!live()) return;
      if (view.state !== "editable" || view.saved_revision !== expected_revision || view.provider?.id !== provider_id
        || provider.id !== provider_id || !view.provider.options || !expected_revision || !supportsMethod(ack, "config_apply")) {
        note.textContent = t("实例配置无效或已变化，请刷新后再管理模型。", "Invalid or changed settings. Refresh to manage models.");
        iconReason(refresh, note.textContent);
        search.disabled = true;
        return;
      }
      provider = view.provider;
      if (!preset && !selecting) void autoRefresh();
      if (selecting && document.activeElement?.id === "settings-title") search.focus({ preventScroll: true });
      if (provider.enabled === false) unavailable(t("实例已停用，无法发现模型", "Instance disabled. Discovery is unavailable"));
      else if (view.failure || !httpCredentialsReady(provider)) unavailable(t("凭据未就绪，无法发现模型", "Credentials unavailable"), view);
      else if (provider.options.url_redacted || !validBaseURL(provider.options.baseURL)) unavailable(t("请先核对实例地址", "Check the instance URL first"));
      else if (!supportsMethod(ack, "provider_models_discover")) {
        ui?.status("models", unsupported);
        unavailable(t("本次连接不支持模型发现", "Discovery is unavailable on this connection"));
      } else {
        inspection = watchInspection({ ack, id: provider_id, driver: "native", revision: expected_revision, current: live },
          "models", showDiscovery);
        void inspection.refresh();
      }
      if (catalog) {
        table = await httpModelTable(catalog, provider_id, live);
        if (!live()) return;
        const n = table.keys.size.toLocaleString(locale);
        heading.textContent = locale === "zh-CN" ? `模型（${n}）` : `Models (${n})`;
        note.hidden = true;
      } else note.textContent = t("本次连接无法列出已保存的模型，请通过高级编辑添加。", "Saved models unavailable. Use advanced editing to add a model.");
      add.disabled = !onSelect && !(table && onApply);
      render();
    } catch {
      if (live()) {
        note.textContent = t("无法核对已保存的目录，请刷新设置。", "Couldn’t verify the saved catalog. Refresh settings.");
        if (refresh.disabled && !inspection) iconReason(refresh, note.textContent);
      }
    }
  }
  queueMicrotask(() => void start());
  return {
    element: root,
    dispose() {
      disposed = true;
      stopAutoRefresh?.();
      inspection?.dispose();
      if (dialog.open) dialog.close();
      refresh.remove();
      root.remove();
    },
  };
}

const labels = { local: t("本机检查", "Check locally"), remote: t("联网检查（列表首页）", "Check online (first page)"), discover: t("联网发现模型", "Discover models online") };

export function createProviderInspection({
  ack, provider_id, expected_revision, current, provider, view, ui,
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
  const manage = supportsMethod(ack, "config_apply");
  const probe = supportsMethod(ack, "provider_probe");
  // Only the read-only ID lookup lacks a saved declaration and revision.
  const discover = !manage && !provider && supportsMethod(ack, "provider_models_discover");
  const preset = provider && presetFor(provider);
  const params = expected_revision === undefined ? { provider_id } : { provider_id, expected_revision };
  let pending: AbortController | undefined;
  let disposed = false;
  const live = () => !disposed && root.isConnected && current();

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

  const cancel = button(t("取消本次检查", "Cancel this check"), () => {
    if (!pending || pending.signal.aborted) return;
    status.textContent = t("正在取消本次检查…", "Canceling this check…");
    cancel.setAttribute("aria-disabled", "true");
    pending.abort();
  });
  cancel.hidden = true;
  const controls: HTMLButtonElement[] = [];

  async function run(action: keyof typeof labels, trigger: HTMLButtonElement) {
    if (pending || document.hidden) return;
    const controller = new AbortController();
    pending = controller;
    const call = { ack, current: () => pending === controller && live(), signal: controller.signal };
    const name = labels[action];
    result.replaceChildren();
    status.classList.remove("warning");
    status.textContent = (locale === "zh-CN" ? `正在${name}…` : `${name}…`);
    cancel.hidden = false;
    if (document.activeElement === trigger) cancel.focus();
    for (const control of controls) control.disabled = true;
    try {
      const report = await inspectionSlot(provider_id, async () => {
        if (!call.current() || controller.signal.aborted) throw { code: "cancelled" };
        return action === "discover" ? provider_models_discover({ ...call, params })
          : provider_probe({ ...call, params: { ...params, scope: action } });
      });
      if (!call.current() || controller.signal.aborted) return;
      status.textContent = `${name} · ${localTime(report.checked_at)}`;
      if ("ids" in report) {
        if (expected_revision && report.saved_revision !== expected_revision) throw { code: "config_conflict" };
        status.textContent += " · " + discoverySummary(report);
        const failure = inspectionFailure(report);
        if (failure) result.append(failureCapsule(failure, "diagnostics"));
        if (report.ids.length) {
          const list = element("ul");
          list.tabIndex = 0;
          list.setAttribute("aria-label", t("远端账号列表", "Remote account models"));
          for (const id of report.ids) {
            const item = element("li");
            item.append(element("bdi", id));
            list.append(item);
          }
          result.append(list);
        }
      } else {
        if (expected_revision && (report.provider_id !== provider_id || report.saved_revision !== expected_revision)) {
          throw { code: "config_conflict" };
        }
        ui?.observe("config", report.config);
        if (!provider?.driver && action === "remote") {
          ui?.observe("program", report.network);
          ui?.observe("account", report.auth);
        } else if (provider?.driver) {
          // A path probe cannot establish CLI version compatibility.
          ui?.issue("path", inspectionFailure(report.executable));
        } else ui?.issue("credential", inspectionFailure(report.auth));
        ui?.issue("probe");
        result.append(observations(report, ui));
        if (action === "remote") result.append(element("p", t("网络可达不代表认证通过。", "Network access doesn’t confirm authentication."), "setup-hint"));
      }
    } catch (error) {
      if (!call.current() || controller.signal.aborted) return;
      status.classList.add("warning");
      status.textContent = name + " · " + inspectionProblem(error);
      if (ui) ui.inspection("probe", error, inspectionSummary(error));
      else appendInspectionFailure(result, error);
    } finally {
      pending = undefined;
      if (controller.signal.aborted) status.textContent = t("已取消本次检查。", "Check canceled.");
      for (const control of controls) control.disabled = false;
      if (live() && document.activeElement === cancel) trigger.focus();
      cancel.hidden = true;
      cancel.removeAttribute("aria-disabled");
    }
  }

  root.hidden = !probe && !discover;
  root.append(heading);
  if (manage && !expected_revision?.trim()) {
    root.append(element("p", t("请刷新设置并重新选择已保存的实例。",
      "Refresh settings and select a saved instance again."), "setup-hint"));
  } else {
    if (probe) {
      controls.push(button(labels.local, node => void run("local", node)));
      if (!provider || provider.options && provider.enabled !== false && !view?.failure && httpCredentialsReady(provider)) {
        controls.push(button(labels.remote, node => void run("remote", node)));
      }
    }
    if (discover) controls.push(button(labels.discover, node => void run("discover", node)));
    actions.append(...controls, cancel);
    const hint = provider?.driver ? t("官方程序只检查本机声明和程序位置，不查询登录账号。",
      "Official program checks inspect only the local declaration and program location. They don’t query the signed-in account.")
      : t("联网时仅使用已保存的 HTTP 配置和凭据读取列表，不发起推理请求。",
        "Online checks only use saved HTTP settings and credentials to read the list. No inference request is sent.");
    if (preset) root.append(element("p", presets[preset].name + " · " + presets[preset].baseURL, "setup-hint"));
    root.append(element("p", hint + t("候选不代表账号权限、模型能力或限额。",
      " Candidates don’t guarantee account access, capabilities or limits."), "setup-hint"), actions, status, result);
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
