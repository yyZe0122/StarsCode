import { supportsMethod } from "./protocol-helpers";
import { catalogSnapshot, currentCatalog, onCatalogChange, readCatalog } from "./provider-catalog";
import { iconButton, iconReason } from "./star-icons";
import { bindContextMenu, controlItem, copyItem, copyModel } from "./context-menu";
import { t } from "./i18n";
import { appendInspectionFailure, failureCapsule, failureOf } from "./failure";
import { agentNames, driverAgent, markModel } from "./agent-mark";
import { config_get } from "./bridge";
import { cachedOfficial, canDiscover, displayReport, httpCredentialsReady, localProduct, observeInspections, permittedInspection, type DiscoveryState } from "./discovery-cache";
import { watchInspection } from "./foreground-inspections";
import { officialEffortDriver, offlineEffort } from "./effort";
import type { EffortSource } from "./official-effort";
import { validBaseURL } from "./first-setup";
import { httpProtocol, localModels, officialProducts, presetFor, presets, productFor } from "./model-presets";
import { officialSummary } from "./official-discovery";
import { officialRows } from "./official-list";
import { discoverySummary, inspectionProblem } from "./provider-inspection";
import { element } from "./turn";
import { choiceButton as button, modelActions, moveChoice } from "./choice";
import type { BridgeError, CatalogItem, CatalogPage, CatalogView, Negotiated, OfficialModel } from "./types";
import "./model-picker.css";
import "./model-actions.css";

export const sources = { saved: t("已保存", "Saved"), prospective: t("新会话预览", "New conversation preview"), running: t("新会话已加载", "Loaded for new conversations") };

export { catalog, readCatalog } from "./provider-catalog";

function identity(item: Pick<CatalogItem, "driver" | "model" | "provider_id">) {
  return JSON.stringify([item.driver, item.model ?? item.provider_id + "/"]);
}

export type ModelItem = CatalogItem & {
  model: string; configured?: boolean; requiresSave?: true; effortSource?: EffortSource; defaultEffort?: string;
};

export function resolveCatalogItem(page: CatalogPage, model: string): ModelItem | undefined {
  const slash = model.indexOf("/");
  if (slash <= 0 || slash === model.length - 1) return;
  const provider_id = model.slice(0, slash);
  const exact = page.items.find(row => row.model === model && row.provider_id === provider_id);
  if (exact) return exact.enabled === false ? undefined : { ...exact, model, configured: true };
  const instance = page.items.find(row => row.manual && row.provider_id === provider_id);
  if (instance && instance.enabled !== false) return { driver: instance.driver, provider_id, model, capabilities: instance.capabilities, manual: true, configured: false };
}

export async function catalogModel(view: CatalogView, current: () => boolean, ref?: string, restart = true, ack?: Negotiated): Promise<TurnModel | undefined> {
  const page = await readCatalog(view, current, undefined, restart, ack);
  if (!page) return;
  const item = resolveCatalogItem(page, ref ?? page.main);
  if (item) return { item, model: item.model, driver: item.driver, provider: item.provider_id, basis: page.basis,
    ...(item.efforts && { efforts: item.efforts }) };
}

export interface TurnModel {
  item?: ModelItem;
  efforts?: string[];
  model: string;
  driver: string;
  provider: string;
  basis: CatalogPage["basis"];
}

export function sameModel(a: Pick<TurnModel, "model" | "driver">, b: Pick<TurnModel, "model" | "driver">) {
  return a.model === b.model && a.driver === b.driver;
}

// Read only the evidence already available to the picker. A saved effort
// never grants a new level or starts discovery.
export function reportedLevels(ack: Negotiated, basis: CatalogPage["basis"] | undefined, report: ReturnType<typeof cachedOfficial>,
  revision = report?.expected_revision) {
  const reported = new Map(report?.models.map(model => [model.id, model]));
  function withLevels<T extends ModelItem>(item: T): T {
    if (!officialEffortDriver(item.driver)) return item;
    if (!report || !basis || report.provider_id !== item.provider_id || report.product !== item.driver) {
      return { ...item, efforts: item.efforts?.filter(level => offlineEffort(item.driver, level)) ?? [] };
    }
    const model = reported.get(item.model.slice(item.provider_id.length + 1));
    return { ...item, efforts: model?.efforts ?? [],
      ...(model?.default_effort && { defaultEffort: model.default_effort }),
      ...(model && revision && { effortSource: { ack, model: item.model, revision, installation: report.installation_id!, basis } }) };
  }
  return { reported, withLevels };
}

export type Candidate = ModelItem & { source: string; configured: boolean; agent?: string; protocol?: string; preference?: string };

function candidates(page: CatalogPage, instance: CatalogItem | undefined, local: readonly string[], remote: string[],
  official: ReadonlyMap<string, OfficialModel>) {
  const rows = new Map<string, Candidate>();
  for (const item of page.items) {
    if (!item.model || instance && (item.provider_id !== instance.provider_id || item.driver !== instance.driver)) continue;
    rows.set(identity(item), { ...item, model: item.model, configured: true, source: t("已配置", "Configured") });
  }
  // Keep configured keys (including aliases) intact. An API ID is never a
  // substitute for a missing key in a non-empty table.
  if (instance) {
    const { provider_id, driver, capabilities } = instance;
    for (const id of remote) {
      const model = provider_id + "/" + id;
      const key = identity({ driver, model, provider_id });
      const saved = rows.get(key);
      if (saved) saved.source = t("已配置 · 账号发现", "Configured · Account models");
      else rows.set(key, { model, provider_id, driver, capabilities, manual: instance.manual, configured: false,
        ...(!instance.manual && { requiresSave: true }),
        source: instance.manual ? t("账号发现 · 透传", "Account model · Pass-through")
          : t("账号发现 · 需添加后选用", "Account model · Add before use") });
    }
    if (!instance.manual) return rows;
    for (const { id, name } of official.values()) {
      const model = provider_id + "/" + id;
      const key = identity({ driver, model, provider_id });
      const saved = rows.get(key);
      const source = saved ? t("已配置 · 程序返回", "Configured · Reported by program") : t("程序返回", "Reported by program");
      rows.set(key, { ...(saved ?? { model, provider_id, driver, capabilities, manual: true, configured: false }),
        name: name ?? saved?.name ?? "", source });
    }
    const source = driver === "acp" && local.includes("@default") ? t("程序默认", "Program default") : t("离线建议", "Offline suggestions");
    for (const id of local) {
      const model = provider_id + "/" + id;
      const key = identity({ driver, model, provider_id });
      if (!rows.has(key)) rows.set(key, { model, provider_id, driver, capabilities, source, manual: true, configured: false });
    }
  }
  return rows;
}

const memory = new Map<string, string[]>();
const failedPreferences = new Set<string>();

function preference(key: "favorites" | "recent") {
  const storage = "starscode.models." + key;
  if (!memory.has(storage)) {
    try {
      const saved: unknown = JSON.parse(localStorage.getItem(storage) ?? "[]");
      if (Array.isArray(saved)) memory.set(storage, saved.filter(value => typeof value === "string"));
    } catch { /* Storage can be unavailable in the WebView. */ }
  }
  const keys = memory.get(storage) ?? [];
  function record(item: Candidate, remove = false) {
    if (!item.configured) return;
    const id = identity(item);
    const next = (memory.get(storage) ?? []).filter(value => value !== id);
    if (!remove) next.unshift(id);
    if (key === "recent") next.length = Math.min(32, next.length);
    memory.set(storage, next);
    try {
      const data = JSON.stringify(next);
      localStorage.setItem(storage, data);
      if (localStorage.getItem(storage) !== data) throw new Error();
      failedPreferences.delete(storage);
    } catch { failedPreferences.add(storage); }
  }
  return { keys, record };
}

export function rememberModel(item: Candidate) {
  preference("recent").record(item);
}

interface Directory {
  ack: Negotiated;
  view: CatalogView;
  close(): void;
  current(): boolean;
  row(item: Candidate, main: string): HTMLButtonElement;
  onHighlight?(button: HTMLButtonElement): void;
  allowDriver?(driver: string): boolean;
  include?(item: CatalogItem): boolean;
  readOnly?: boolean;
  continuation?: boolean;
  manual?: { valid(model: string): boolean; select(model: string, item?: ModelItem): void };
  discover?: boolean;
  selectedModel?: string;
  selected?(item: ModelItem): boolean;
  inspect?: boolean;
  details?(item: Candidate): ((custom: (action?: HTMLButtonElement) => void) => HTMLElement) | undefined;
  allowManual?(item: ModelItem): boolean;
  create?(provider?: string): void;
  editPrompt?(item: Candidate, revision: string): void;
}

export function createModelDirectory({ ack, view, close: dismiss, current, row, onHighlight, allowDriver, include, readOnly, continuation, manual,
  discover = true, selectedModel, selected: matchesSelection, inspect, details, create, allowManual, editPrompt }: Directory) {
  const root = element("section", "", "model-directory");
  const body = element("div", "", "model-browser");
  const sidebar = element("nav", "", "model-sidebar");
  sidebar.setAttribute("aria-label", t("筛选模型", "Filter models"));
  const center = element("div", "", "model-center");
  const side = element("section", "", "model-efforts");
  const search = element("input");
  search.type = "search";
  search.autocomplete = "off";
  search.spellcheck = false;
  search.placeholder = manual ? t("搜索或输入自定义 provider/model", "Search or enter a custom provider/model") : t("搜索实例、模型或后端", "Search instances, models or drivers");
  search.setAttribute("aria-label", search.placeholder);
  search.autofocus = true;
  const apply = button(t("使用手填", "Use manual entry"), "primary");
  apply.hidden = !manual;
  const actions = modelActions(backOrClose, apply);
  const entry = element("div", "", "line");
  entry.append(search);
  const status = element("div", "", "catalog-status");
  status.setAttribute("role", "status");
  const context = element("div", "", "model-context");
  const back = button(t("全部实例", "All instances"));
  const target = element("bdi");
  const cancel = button(t("隐藏查询结果", "Hide results"));
  const retry = button(t("重新获取", "Fetch again"));
  context.append(back, target, cancel, retry);
  const list = element("ul", "", "model-list");
  const nav = element("div", "", "model-navigation");
  const count = element("span");
  const refresh = iconButton(button(""), "refresh", t("刷新模型目录", "Refresh model catalog"));
  const existing = button(t("添加到已有实例", "Add to instance"));
  const fresh = button(t("新建连接", "New connection"));
  nav.append(count, refresh);
  if (create) nav.append(existing, fresh);
  center.append(entry, context, list);
  body.append(sidebar, center, side);
  const preferenceWarning = element("small", t("收藏或最近选用仅在本窗保留，无法写入本机偏好。",
    "Favorites or recent choices are kept in this window only. Local storage failed."));
  preferenceWarning.setAttribute("role", "status");
  preferenceWarning.hidden = !failedPreferences.size;
  root.append(body, status, nav, preferenceWarning);

  let page: CatalogPage | undefined;
  let revision: string | undefined;
  let instance: CatalogItem | undefined;
  let agent: string | undefined;
  let protocol: string | undefined;
  let local: readonly string[] = [];
  let remote: string[] = [];
  let official = new Map<string, OfficialModel>();
  let efforts = new Map<string, string>();
  let request = 0;
  let promptRequest = 0;
  let pending: AbortController | undefined;
  let inspection: ReturnType<typeof watchInspection> | undefined;
  let hideResults = false;
  let catalogOnly = false;
  let loading = false;
  let section: "all" | "favorites" | "recent" = "all";
  let highlighted: HTMLButtonElement | undefined;
  let manualItem: ModelItem | undefined;
  const live = () => root.isConnected && current();
  const canRead = () => ack.capabilities.includes("profiles");
  const manage = () => (discover || inspect) && !readOnly
    && canRead() && supportsMethod(ack, "config_apply");
  const canEditPrompt = () => !!editPrompt && !readOnly && supportsMethod(ack, "model_rule_save");

  function reset() {
    request++;
    if (loading) {
      clearRows();
      setLoading(false);
      status.textContent = "";
    }
    hideResults = false;
    inspection?.dispose();
    inspection = undefined;
    pending?.abort();
    pending = undefined;
    instance = undefined;
    agent = protocol = undefined;
    local = [];
    remote = [];
    official.clear();
    efforts.clear();
    context.hidden = cancel.hidden = retry.hidden = true;
    section = "all";
    existing.disabled = true;
    existing.title = t("请先选择实例", "Select an instance first");
    clearDetails();
  }

  function observe(item: CatalogItem, render: (state: DiscoveryState) => void) {
    inspection?.dispose();
    inspection = watchInspection({ ack, id: item.provider_id, driver: item.driver, revision, basis: page!.basis, main: page!.main,
      current: () => live() && !!manage() }, "models", render);
    return inspection;
  }

  function clearDetails() {
    highlighted?.removeAttribute("data-highlight");
    highlighted = undefined;
    side.hidden = true;
    side.replaceChildren();
    delete body.dataset.detail;
    setCustomAction();
  }

  function setCustomAction(action?: HTMLButtonElement) {
    apply.nextElementSibling?.remove();
    apply.hidden = !manual || !!action || !!body.dataset.detail;
    if (action) actions.append(action);
  }

  side.addEventListener("focusin", () => {
    body.dataset.detail = "true";
    apply.hidden = true;
  });

  function openDetails() {
    if (side.hidden) return;
    body.dataset.detail = "true";
    side.querySelector<HTMLElement>("button:enabled")?.focus();
  }

  function returnToList() {
    const target = highlighted ?? search;
    clearDetails();
    target.focus();
  }

  function backOrClose() {
    if (body.dataset.detail) returnToList();
    else dismiss();
  }

  function selection() {
    if (!page || !selectedModel) return;
    const item = resolveCatalogItem(page, selectedModel);
    if (item && (!matchesSelection || matchesSelection(item)) && (!allowDriver || allowDriver(item.driver))) return item;
  }

  let displayed: ReturnType<typeof cachedOfficial>;
  function currentReport() {
    if (hideResults || !discover || !manage() || !page || !revision) return;
    const target = instance ?? selection();
    if (target && officialEffortDriver(target.driver)) return cachedOfficial(ack, target.provider_id, target.driver, revision, page.basis, true);
  }

  // A completed application refresh can update the open menu without a
  // catalog reload, a new inspection, or invalidating a draft confirmation.
  function refreshOptions() {
    if (loading) {
      if (!live() || !canRead() || ack.mode === "persistent" && !currentCatalog(ack)) reset();
      return;
    }
    if (!live() || pending) return;
    const latest = currentReport();
    if (latest === displayed) return;
    if (instance) status.textContent = latest ? officialSummary(latest)
      : t("程序选项待核实，保留本地候选。", "Program options unverified. Local candidates retained.");
    filter();
  }

  function filter() {
    const text = search.value;
    const needle = text.trim().toLowerCase();
    const report = currentReport();
    displayed = report;
    const selected = reportedLevels(ack, page?.basis, report, revision);
    if (instance?.manual && officialEffortDriver(instance.driver)) official = selected.reported;
    // Even the all-instances list can include effort data from a program.
    catalogOnly = !hideResults && !report && !official.size && !remote.length;
    const levels = new Map<string, typeof selected>();
    function withLevels<T extends ModelItem>(item: T): T {
      if (instance || !discover || !manage() || !page || !revision || !officialEffortDriver(item.driver)
        || report?.provider_id === item.provider_id) return selected.withLevels(item);
      let source = levels.get(item.provider_id);
      if (!source) {
        const cached = cachedOfficial(ack, item.provider_id, item.driver, revision, page.basis, true);
        if (cached) catalogOnly = false;
        source = reportedLevels(ack, page.basis, cached, revision);
        levels.set(item.provider_id, source);
      }
      return source.withLevels(item);
    }
    const manualRow = page && manual?.valid(text) ? resolveCatalogItem(page, text) : undefined;
    manualItem = manualRow && withLevels(manualRow);
    apply.disabled = loading || !manual?.valid(text) || canRead() && !manualItem
      || !!manualItem && (!!allowDriver && !allowDriver(manualItem.driver) || !!allowManual && !allowManual(manualItem))
      || !!instance && !text.startsWith(instance.provider_id + "/");
    apply.title = manual?.valid(text) && !manualItem && page
      ? t("此实例未启用或不接受自定义键。请核对实例或添加模型。", "Instance unavailable or custom keys unsupported. Check the instance or add this model.") : "";
    if (!page || loading) return;
    const focus = list.contains(document.activeElement) ? (document.activeElement as HTMLElement).dataset.model : undefined;
    const prior = highlighted?.dataset.model;
    clearDetails();
    const items: HTMLElement[] = [];
    const highlights = new Map<HTMLButtonElement, () => void>();
    const add = (choice: HTMLElement) => {
      const li = element("li");
      li.append(choice);
      items.push(li);
    };
    const favorites = preference("favorites");
    const rows = candidates(page, instance, local, remote, official);
    if (manualItem && !apply.disabled && section === "all" && !rows.has(identity(manualItem))) {
      rows.set(identity(manualItem), { ...manualItem, configured: false, source: t("手填 · 透传", "Manual · Pass-through") });
    }
    const main = page.main;
    const choice = (entry: Candidate) => {
      // Resolve saved keys before filtering. An offline suggestion must not
      // reintroduce a blocked key with the instance's more permissive metadata.
      if (include && !include(entry)) return;
      const item = withLevels(entry);
      if (![item.provider_id, item.display_name, item.model, item.name, item.driver, item.source, item.efforts?.join(" ")]
        .join(" ").toLowerCase().includes(needle)) return;
      if (agent) item.agent = agent;
      if (protocol) item.protocol = protocol;
      const pref = efforts.get(item.model.slice(item.provider_id.length + 1));
      if (pref) item.preference = pref;
      const pick = row(item, main);
      pick.type = "button";
      pick.classList.add("choice-model");
      pick.dataset.model = item.model;
      markModel(pick, driverAgent(item.driver, item.agent));
      pick.disabled ||= !!item.requiresSave || !!readOnly || !!allowDriver && !allowDriver(item.driver);
      if (section !== "all" && pick.disabled) return;
      if (!item.configured) catalogOnly = false;
      const pair = element("div", "", "model-row");
      pair.append(pick);
      if (pick.disabled) pair.tabIndex = 0;
      const catalog = page, version = request, savedRevision = revision;
      const currentRow = () => live() && !loading && page === catalog && request === version && list.contains(pick);
      const prompt = item.configured && !pick.disabled && savedRevision && canEditPrompt()
        ? button(t("编辑提示词", "Edit prompt"), "quiet model-edit-prompt") : undefined;
      if (prompt && savedRevision) {
        prompt.setAttribute("aria-label", prompt.textContent + " · " + item.model);
        prompt.onclick = async event => {
          if (event.detail > 1 || !currentRow() || !canEditPrompt()) return;
          const id = ++promptRequest;
          const valid = () => id === promptRequest && currentRow() && !pick.disabled && canEditPrompt();
          // Running and saved catalogs may differ. Require the original revision
          // and the complete saved identity before opening either entry point.
          const saved = await readCatalog("saved", valid, undefined, false, ack).catch(() => undefined);
          if (!valid()) return;
          const exact = saved && resolveCatalogItem(saved, item.model);
          const config = await config_get({ params: {} }).catch(() => undefined);
          if (!valid()) return;
          if (!exact?.configured || exact.provider_id !== item.provider_id || exact.driver !== item.driver
            || config?.state !== "editable" || config.saved_revision !== savedRevision) {
            status.textContent = t("无法核实已保存的模型，请刷新目录后重选。", "Could not verify the saved model. Refresh the catalog and choose again.");
            return;
          }
          editPrompt!(item, savedRevision);
        };
        pair.append(prompt);
      }
      bindContextMenu(pair, () => {
        const items = [controlItem(pick, t("选用模型", "Select model"))];
        const more = pair.querySelector<HTMLButtonElement>(".model-more");
        const star = pair.querySelector<HTMLButtonElement>(".model-favorite");
        if (more) items.push(controlItem(more, t("选择推理强度", "Choose reasoning effort")));
        if (prompt && canEditPrompt()) items.push(controlItem(prompt));
        if (star) items.push(controlItem(star, star.getAttribute("aria-pressed") === "true"
          ? t("取消收藏", "Remove favorite") : t("收藏", "Favorite")));
        items.push(copyModel(item.model));
        return { items, current: currentRow };
      });
      const detail = !pick.disabled && details?.(item);
      const highlight = () => {
        if (highlighted === pick || !currentRow()) return;
        clearDetails();
        highlighted = pick;
        pick.dataset.highlight = "true";
        onHighlight?.(pick);
        if (!detail) return;
        side.append(detail(setCustomAction));
        side.hidden = false;
      };
      pick.onfocus = () => highlight();
      pair.onpointerenter = event => { if (event.pointerType === "mouse" && !side.contains(document.activeElement)) highlight(); };
      if (!pick.disabled && item.configured) {
        const favorite = favorites.keys.includes(identity(item));
        const star = iconButton(button("", "quiet model-favorite"), "star",
          (favorite ? t("取消收藏", "Remove favorite") : t("收藏", "Favorite")) + " · " + item.model);
        star.setAttribute("aria-pressed", String(favorite));
        star.onclick = () => {
          if (!currentRow()) return;
          favorites.record(item, favorite);
          preferenceWarning.hidden = !failedPreferences.size;
          filter();
          search.focus();
        };
        pair.append(star);
      }
      if (detail) {
        const more = iconButton(button("", "quiet model-more"), "next", t("选择推理强度", "Choose reasoning effort") + " · " + item.model);
        more.onclick = () => { highlight(); openDetails(); };
        pair.append(more);
      }
      // The active row can be restored without stealing keyboard focus.
      highlights.set(pick, highlight);
      return pair;
    };
    if (instance && official.size) {
      const selected = instance;
      const byId = new Map(Array.from(rows.values(), item => [item.model.slice(selected.provider_id.length + 1), item] as const));
      const models = Array.from(new Set([...official.keys(), ...byId.keys()]), id => {
        const report = official.get(id);
        return { id, ...(report?.name && { name: report.name }), ...(report?.hidden && { hidden: true }) };
      });
      officialRows({ driver: instance.driver, models, efforts: new Map(), row: model => choice(byId.get(model.id)!) }).forEach(add);
    } else {
      const visible = section === "all" ? rows.values() : preference(section).keys.map(key => rows.get(key));
      let group = "";
      for (const item of visible) {
        if (!item) continue;
        const pair = choice(item);
        if (!pair) continue;
        if (!instance && section === "all" && group !== item.provider_id) {
          group = item.provider_id;
          add(element("h3", item.driver + " · " + group, "model-group"));
        }
        add(pair);
      }
    }
    if (!items.length) items.push(element("li", needle ? t("没有匹配项。", "No matches.")
      : section !== "all" ? t("当前目录暂无可用记录。", "No available entries in this catalog.")
      : t("尚无模型，选择实例查看候选。", "No models yet. Select an instance for suggestions.")));
    list.replaceChildren(...items);
    const buttons = Array.from(list.querySelectorAll<HTMLButtonElement>(".choice-model:enabled"));
    const restore = focus && buttons.find(button => button.dataset.model === focus);
    if (restore) {
      for (let group = restore.closest("details"); group; group = group.parentElement?.closest("details") ?? null) group.open = true;
      restore.focus();
    } else {
      const available = buttons.filter(button => !button.closest("details:not([open])"));
      const selected = needle ? available[0] : available.find(button => button.dataset.model === prior)
        ?? available.find(button => button.hasAttribute("aria-current")) ?? available[0];
      if (selected) highlights.get(selected)?.();
      list.scrollTop = 0;
      if (selected && !needle) selected.scrollIntoView({ block: "nearest" });
    }
  }

  function categories() {
    if (!page) return;
    sidebar.replaceChildren();
    function tab(text: string, active: boolean, select: () => void) {
      const control = button(text);
      if (active) control.setAttribute("aria-current", "true");
      const use = (event: MouseEvent | KeyboardEvent) => {
        if (!event.isTrusted || event.detail > 1 || loading || !live() || !sidebar.contains(control)) return;
        select();
      };
      control.onclick = use;
      sidebar.append(control);
      return { control, use };
    }
    for (const [key, name] of [["all", t("全部", "All")], ["favorites", t("★ 收藏", "★ Favorites")],
      ["recent", t("最近选用", "Recent")]] as const) {
      tab(name, !instance && section === key, () => {
        reset();
        section = key;
        search.value = "";
        showPage();
        search.focus();
      });
    }
    const groups = new Map<string, Map<string, CatalogItem>>();
    for (const item of page.items) {
      if (include && !include(item)) continue;
      const group = groups.get(item.driver) ?? new Map<string, CatalogItem>();
      if (!group.has(item.provider_id)) group.set(item.provider_id, item);
      groups.set(item.driver, group);
    }
    for (const [driver, group] of groups) {
      const identity = driverAgent(driver);
      sidebar.append(element("h3", agentNames[identity]));
      for (const item of group.values()) {
        const label = item.display_name && item.display_name !== item.provider_id
          ? item.display_name + " · " + item.provider_id : item.provider_id;
        const { control, use } = tab(label, instance === item, () => { if (instance !== item) void enter(item); });
        bindContextMenu(control, () => {
          const items = [copyItem(t("复制实例 ID", "Copy instance ID"), item.provider_id)];
          if (instance !== item) items.unshift(controlItem(control, t("查看实例候选", "View instance candidates"), use));
          return { current: () => !loading && live(), items };
        });
        markModel(control, identity);
        control.title = agentNames[identity] + " · " + label;
        control.setAttribute("aria-label", control.title);
      }
    }
  }

  function showPage() {
    if (!page) return;
    const hint = readOnly ? t("当前目录只读", "Read-only catalog")
      : continuation && !discover ? t("续聊仅显示本地候选，Core 核对原绑定", "Local suggestions only. Core verifies the original binding")
      : discover && manage() && (canDiscover(ack) || supportsMethod(ack, "provider_models_discover"))
        ? t("点实例查看候选，可手动刷新", "Select an instance to view candidates or refresh them") : t("点实例查看本地候选", "Select an instance for local suggestions");
    const summary = hint + (page.basis === "prospective" && !continuation ? t("。启动时会重新核对", ". Checked again at launch") : "");
    status.textContent = summary;
    count.textContent = sources[page.basis];
    categories();
    filter();
    const item = selection();
    if (!item || !discover || !manage() || !revision || !permittedInspection(ack, "models", item.driver)) return;
    void observe(item, state => {
      const message = state.status === "pending" ? t("正在获取模型…", "Fetching models…")
        : state.status === "failed" ? inspectionProblem(state.error)
        : state.status === "ready" ? "ids" in state.report ? discoverySummary(state.report) : officialSummary(state.report) : "";
      status.textContent = message ? item.provider_id + " · " + message + " · " + summary : summary;
      if (state.status === "failed" || state.status === "ready") {
        appendInspectionFailure(status, state.status === "failed" ? state.error : state.report);
      }
      refreshOptions();
    }).refresh();
  }

  async function enter(item: CatalogItem, force = false) {
    if (!page || !live() || document.hidden) return;
    const again = instance === item;
    if (again && (pending || inspection?.pending)) return;
    reset();
    const { provider_id, driver } = item;
    const id = request;
    const valid = () => request === id && live() && !context.hidden && !!manage();
    instance = item;
    retry.textContent = t("重新获取", "Fetch again");
    context.hidden = false;
    categories();
    existing.disabled = !!allowDriver && !allowDriver(driver);
    existing.title = provider_id;
    target.textContent = provider_id + " · " + driver;
    if (!again) search.value = "";
    search.focus();
    const note = item.manual ? t("支持透传", "Pass-through supported") : t("只可选已配置的键，新增请到设置创建", "Only configured keys can be selected. Create new ones in Settings");
    const tell = (message: string, source?: unknown) => {
      status.textContent = note + " · " + message;
      appendInspectionFailure(status, source);
    };
    // Catalog entries carry a driver but no login mode. Only seed the
    // offline list here. Inspect the saved declaration before discovery.
    if (driver === "codex" || driver === "claude" || driver === "antigravity") {
      target.textContent = provider_id + " · " + officialProducts[driver];
      local = localModels(driver);
    }
    filter();
    if (!manage() || !revision || allowDriver && !allowDriver(driver)) {
      tell(t("仅显示本地候选，不查询账号", "Local candidates only. No account lookup"));
      return;
    }
    const expected_revision = revision;
    const controller = new AbortController();
    pending = controller;
    cancel.hidden = false;
    let canRetry = discover && permittedInspection(ack, "models", driver);
    tell(t("正在核对本机配置…", "Checking local settings…"));
    try {
      const config = await config_get({ params: { provider_id } });
      if (!valid()) return;
      canRetry = false;
      const provider = config.provider;
      if (config.state !== "editable" || config.saved_revision !== expected_revision || config.main !== page.main
        || !provider || provider.enabled === false || provider.id !== provider_id || (provider.driver ?? "native") !== driver
        || page.view === "running" && (page.basis === "running" ? config.runtime_revision !== expected_revision
          : config.runtime_revision !== null)) {
        return void load(0, true);
      }
      agent = provider.acp_profile;
      const product = productFor(provider);
      if (product) {
        target.textContent = provider_id + " · " + officialProducts[product];
        local = localModels(product);
        efforts = new Map(Object.entries(provider.model_efforts ?? {}));
        filter();
        if (product === "local-command") {
          tell(t("仅显示本机目录。@default 使用程序默认模型，检查程序请前往提供方。",
            "Local catalog only. @default uses the program default. Check the program under Providers."));
          return;
        }
        const selected = localProduct(provider.driver, provider.auth_mode);
        if (!discover || !selected || !canDiscover(ack) || allowDriver && !allowDriver(driver)) {
          tell(t("仅显示本地候选，不保证账号权限", "Local candidates only. Account access is unverified"));
          return;
        }
      } else if (driver === "native" && provider.options) {
        const preset = presetFor(provider);
        protocol = httpProtocol(provider);
        const name = preset ? presets[preset].name : protocol;
        target.textContent = provider_id + " · " + name + " · " + provider.options.baseURL;
        if (preset) local = localModels(preset);
        filter();
        if (!discover) {
          tell(t("仅显示本地候选，不查询账号", "Local candidates only. No account lookup"));
          return;
        }
        if (config.failure || !httpCredentialsReady(provider)) {
          tell(t("未配置可用凭据", "No usable credentials configured"), config);
          return;
        }
        if (provider.options.url_redacted || !validBaseURL(provider.options.baseURL)) {
          tell(t("请先核对实例地址", "Check the instance URL first"));
          return;
        }
        if (!supportsMethod(ack, "provider_models_discover")) {
          tell(t("本次连接没有发现权限", "This connection has no discovery permission"));
          return;
        }
      } else {
        tell(t("仅显示本地候选，不查询账号", "Local candidates only. No account lookup"));
        return;
      }
      canRetry = true;
      pending = undefined;
      await observe(item, state => {
        const querying = state.status === "pending";
        cancel.hidden = !querying;
        retry.hidden = querying;
        if (!querying && document.activeElement === cancel) search.focus();
        official.clear();
        remote = [];
        const report = displayReport(state);
        if (report) {
          if ("ids" in report) {
            remote = report.ids;
            tell(discoverySummary(report), report);
          } else {
            official = new Map(report.models.map(model => [model.id, model]));
            tell(officialSummary(report), report);
          }
        }
        if (state.status === "failed") {
          tell(inspectionProblem(state.error) + (report ? t(" · 显示上次结果", " · Showing previous results") : ""), state.error);
        } else if (!report || querying) tell(querying ? t("正在获取模型…", "Fetching models…")
          : t("仅显示本地候选", "Local candidates only"));
        filter();
      }).refresh(force);
    } catch (error) {
      if (valid() && (error as BridgeError)?.code === "config_conflict") return void load(0, true);
      if (valid()) {
        filter();
        tell(inspectionProblem(error), error);
      }
    } finally {
      if (valid() && pending === controller) {
        inspection?.dispose();
        inspection = undefined;
        pending = undefined;
        if (document.activeElement === cancel) search.focus();
        cancel.hidden = true;
        retry.hidden = !canRetry;
      }
    }
  }

  function stop() {
    if (!pending && !inspection) return;
    request++;
    hideResults = true;
    inspection?.dispose();
    inspection = undefined;
    pending?.abort();
    pending = undefined;
    official.clear();
    remote = [];
    filter();
    if (!document.hidden) search.focus();
    cancel.hidden = true;
    retry.hidden = false;
    status.textContent = t("已隐藏查询结果，保留本地候选。", "Results hidden. Local candidates retained.");
  }
  cancel.onclick = stop;
  retry.onclick = event => {
    if (event.isTrusted && event.detail <= 1 && instance && !retry.hidden) void enter(instance, true);
  };
  back.onclick = () => { reset(); search.value = ""; showPage(); search.focus(); };
  search.oninput = event => { event.stopPropagation(); filter(); };
  apply.onclick = () => {
    if (!live() || apply.disabled || !manual?.valid(search.value)) return;
    const item = manualItem?.model === search.value ? manualItem : undefined;
    if (!canRead() || item && (!allowManual || allowManual(item))) manual.select(search.value, item);
  };
  fresh.onclick = event => { if (event.isTrusted && event.detail <= 1 && live()) create?.(); };
  existing.onclick = event => {
    if (event.isTrusted && event.detail <= 1 && instance && live() && !existing.disabled) create?.(instance.provider_id);
  };
  root.onkeydown = event => {
    if (event.isComposing || event.keyCode === 229) return;
    if (event.repeat && (event.key === "Enter" || event.key === " " && event.target !== search)) {
      event.preventDefault();
      return;
    }
    if (loading) {
      if (event.key === "Enter" && event.target === search) event.preventDefault();
      return;
    }
    const target = event.target as HTMLElement;
    // Keep caret navigation intact when the user has typed a search.
    if (event.key === "ArrowLeft" && (list.contains(target) || target === search && !search.value)) {
      event.preventDefault();
      sidebar.querySelector<HTMLButtonElement>("button[aria-current]")?.focus();
      return;
    }
    if (event.key === "ArrowRight" && (sidebar.contains(target) || target === search && !search.value)) {
      event.preventDefault();
      (highlighted && !highlighted.disabled ? highlighted : search).focus();
      return;
    }
    if (side.contains(target) && event.key === "ArrowLeft" && !(event.target instanceof HTMLInputElement)) {
      event.preventDefault();
      returnToList();
      return;
    }
    if (event.key === "ArrowRight" && list.contains(target) && !side.hidden) {
      event.preventDefault();
      openDetails();
      return;
    }
    if (target instanceof HTMLButtonElement && (sidebar.contains(target) || side.contains(target))
        && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
      event.preventDefault();
      const group = sidebar.contains(target) ? sidebar : side;
      const buttons = Array.from(group.querySelectorAll<HTMLButtonElement>("button:enabled")).filter(control => control.getClientRects().length);
      buttons[buttons.indexOf(target) + (event.key === "ArrowDown" ? 1 : -1)]?.focus();
      return;
    }
    if (event.target === search && event.key === "Enter" && !apply.disabled) {
      event.preventDefault();
      apply.click();
      return;
    }
    if (event.target === search && event.key === "Enter" && highlighted && !highlighted.disabled) {
      event.preventDefault();
      highlighted.click();
      return;
    }
    moveChoice(event, search, list, ".choice-model:enabled, summary");
  };

  function sameCatalog(previous: { page: CatalogPage; revision: string; generation: number }) {
    const owner = currentCatalog(ack);
    return owner?.generation === previous.generation && owner.revision === previous.revision && (view === "saved"
      || owner.runtime === (previous.page.basis === "running" ? previous.revision : null));
  }

  function clearRows() {
    sidebar.replaceChildren();
    list.replaceChildren();
    count.textContent = "";
  }

  function setLoading(active: boolean) {
    loading = sidebar.inert = list.inert = active;
    nav.hidden = !canRead();
    refresh.disabled = active || nav.hidden;
    refresh.setAttribute("aria-busy", String(active));
    refresh.classList.toggle("sc-busy", active);
    iconReason(refresh, active ? t("正在读取模型目录…", "Loading model catalog…") : "");
  }

  async function load(_to = 0, restarted = false, force = false): Promise<void> {
    const owner = force && currentCatalog(ack);
    const previous = owner && page && revision ? { page, revision, generation: owner.generation } : undefined;
    reset();
    const id = request;
    const valid = () => id === request && live() && canRead();
    page = undefined;
    revision = undefined;
    setLoading(canRead());
    if (previous && catalogOnly && live() && sameCatalog(previous)) {
      // Inert blocks direct input. Disable the old buttons until replaced so
      // a programmatic click cannot commit a choice either.
      for (const region of [sidebar, list]) region.querySelectorAll("button").forEach(button => { button.disabled = true; });
      count.textContent = sources[previous.page.basis] + t(" · 刷新中，显示上次读取的目录（只读）", " · Refreshing. Previous catalog is read-only.");
    } else clearRows();
    filter();
    status.textContent = loading ? t("正在读取本机模型目录…", "Reading the local model catalog…") : manual
      ? t("无目录权限，可手填完整引用，由 Core 核对。", "No catalog access. Enter a full reference for Core to verify.")
      : t("本次连接没有目录权限。", "This connection cannot read the model catalog.");
    if (!loading) return;
    try {
      const snapshot = await catalogSnapshot(view, valid, n => {
        status.textContent = t(`已读取 ${n} 页，目录仍在加载…`, `Read ${n} pages. Still loading the catalog…`);
      }, false, ack, force);
      if (!valid() || !snapshot) return;
      const { page: result } = snapshot;
      revision = snapshot.revision;
      // Disabled instances remain editable in Providers but are never candidates.
      page = { ...result, items: result.items.filter(item => item.enabled !== false) };
      setLoading(false);
      showPage();
      if (restarted) status.textContent = t("目录已变化，已重新加载。 ", "Catalog changed and reloaded. ") + status.textContent;
    } catch (error) {
      if (!valid()) return;
      if (!restarted && (error as BridgeError)?.code === "config_conflict") return load(0, true);
      setLoading(false);
      if (previous && sameCatalog(previous)) {
        page = previous.page;
        revision = previous.revision;
        showPage();
        status.textContent = t("目录刷新失败，显示上次的完整目录。", "Refresh failed. Showing the last complete catalog.");
      } else {
        clearRows();
        filter();
        status.textContent = t("未能完整读取目录，请刷新。", "Could not load the complete catalog. Refresh to retry.");
      }
      const failure = failureOf(error);
      if (failure) status.append(failureCapsule(failure));
    } finally {
      if (id === request && loading) reset();
    }
  }
  refresh.onclick = () => { search.focus(); void load(0, false, true); };
  const forgetCatalog = onCatalogChange(ack, () => {
    if (loading) clearRows();
    else if (live()) void load();
  });
  const forgetModels = observeInspections(ack, (id, operation) => {
    if (operation === "models" && !instance && !loading && live() && discover && manage()
      && id !== selection()?.provider_id && page?.items.some(item => item.provider_id === id && officialEffortDriver(item.driver))) filter();
  });
  function close() {
    forgetCatalog();
    forgetModels();
    reset();
    root.remove();
  }
  return { root, search, actions, backOrClose, load, refreshOptions, close };
}
