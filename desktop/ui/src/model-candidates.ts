import { t } from "./i18n";
import { config_catalog, config_get, provider_models_discover } from "./bridge";
import { localModels, officialProducts, presetFor, presets, productFor } from "./model-presets";
import { canDiscover, discoverOfficial, localProduct, officialSummary } from "./official-discovery";
import { officialRows } from "./official-list";
import { discoverySummary, inspectionProblem } from "./provider-inspection";
import { element } from "./turn";
import type { BridgeError, CatalogItem, CatalogPage, CatalogView, Negotiated, OfficialModel } from "./types";
import "./model-picker.css";

export const sources = { saved: t("已保存", "Saved"), prospective: t("新会话预览", "New conversation preview"), running: t("新会话已加载", "Loaded for new conversations") };

export async function catalog(view: CatalogView, cursor?: string) {
  const page = await config_catalog({ params: cursor ? { view, cursor } : { view } });
  if (page.view !== view || (view === "saved" ? page.basis !== "saved"
    : page.basis !== "running" && page.basis !== "prospective")) throw { code: "protocol_error" };
  return page;
}

// The first page names the default but its driver can be on a later page.
// Cursors are bound to the basis and revision, including local credentials.
export async function catalogModel(view: CatalogView, current: () => boolean, ref?: string, restart = true): Promise<TurnModel | undefined> {
  let cursor: string | undefined;
  let first: CatalogPage["basis"] | undefined;
  let manual: TurnModel | undefined;
  try {
    do {
      const page = await catalog(view, cursor);
      if (!current()) return;
      if (first && first !== page.basis) throw { code: "config_conflict" };
      first = page.basis;
      const model = ref ?? page.main;
      if (!model) return;
      const provider = model.split("/", 1)[0];
      const item = page.items.find(row => row.model === model);
      if (item) return { model, driver: item.driver, provider: item.provider_id, basis: page.basis,
        ...(item.efforts && { efforts: item.efforts }) };
      // A manual instance may also list explicit models on a later page.
      const fallback = page.items.find(row => row.manual && row.provider_id === provider);
      if (fallback) manual = { model, driver: fallback.driver, provider, basis: page.basis };
      cursor = page.next_cursor;
    } while (cursor);
    return manual;
  } catch (error) {
    if (restart && current() && (error as BridgeError)?.code === "config_conflict") return catalogModel(view, current, ref, false);
    throw error;
  }
}

export interface TurnModel {
  efforts?: string[];
  model: string;
  driver: string;
  provider: string;
  basis: CatalogPage["basis"];
}

export function sameModel(a: Pick<TurnModel, "model" | "driver">, b: Pick<TurnModel, "model" | "driver">) {
  return a.model === b.model && a.driver === b.driver;
}

type Candidate = CatalogItem & { model: string; source: string };

function allowedModels(page: CatalogPage, allowDriver?: (driver: string) => boolean) {
  const rows = allowDriver ? page.items.filter(item => allowDriver(item.driver)) : page.items;
  const manual = new Set(rows.filter(item => item.manual).map(item => item.provider_id));
  const keys = new Set(rows.map(item => item.model));
  return (model: string) => keys.has(model) || manual.has(model.split("/", 1)[0]);
}

function candidates(page: CatalogPage, instance: CatalogItem | undefined, local: readonly string[], remote: string[],
  official: ReadonlyMap<string, OfficialModel>) {
  const rows = new Map<string, Candidate>();
  for (const item of page.items) {
    if (!item.model || instance && item.provider_id !== instance.provider_id) continue;
    rows.set(item.model, { ...item, model: item.model, source: t("已配置", "Configured") });
  }
  // Keep configured keys (including aliases) intact. An API ID is never a
  // substitute for a missing key in a non-empty table.
  if (instance?.manual) {
    const { provider_id, driver, capabilities } = instance;
    function add(ids: readonly string[], source: string) {
      for (const id of ids) {
        const model = provider_id + "/" + id;
        if (!rows.has(model)) rows.set(model, { model, provider_id, driver, capabilities, source, manual: true });
      }
    }
    for (const { id, name } of official.values()) {
      const model = provider_id + "/" + id;
      const saved = rows.get(model);
      const source = saved ? t("已配置 · 程序返回", "Configured · Reported by program") : t("程序返回", "Reported by program");
      rows.set(model, { ...(saved ?? { model, provider_id, driver, capabilities, manual: true }), name: name ?? "", source });
    }
    add(remote, t("远端账号列表", "Remote account list"));
    add(local, t("离线建议", "Offline suggestions"));
  }
  return rows;
}

function button(text: string) {
  const control = element("button", text, "quiet");
  control.type = "button";
  return control;
}

interface Directory {
  ack: Negotiated;
  view: CatalogView;
  current(): boolean;
  row(item: Candidate, main: string): HTMLButtonElement;
  allowDriver?(driver: string): boolean;
  readOnly?: boolean;
  continuation?: boolean;
  manual?: { valid(model: string): boolean; select(model: string): void };
}

export function createModelDirectory({ ack, view, current, row, allowDriver, readOnly, continuation, manual }: Directory) {
  const root = element("section", "", "model-directory");
  const search = element("input");
  search.type = "search";
  search.autocomplete = "off";
  search.spellcheck = false;
  search.placeholder = manual ? t("搜索本页，或手填 实例/模型", "Search page or enter instance/model") : t("搜索本页的实例、模型或后端", "Search this page by instance, model or driver");
  search.setAttribute("aria-label", search.placeholder);
  search.autofocus = true;
  const apply = button(t("使用手填", "Use manual entry"));
  apply.hidden = !manual;
  const entry = element("div", "", "line");
  entry.append(search, apply);
  const status = element("div", "", "catalog-status");
  status.setAttribute("role", "status");
  const context = element("div", "", "model-context");
  const back = button(t("全部实例", "All instances"));
  const target = element("bdi");
  const cancel = button(t("取消查询", "Cancel lookup"));
  const retry = button(t("重新获取", "Fetch again"));
  context.append(back, target, cancel, retry);
  const list = element("ul", "", "model-list");
  list.tabIndex = 0;
  const nav = element("div", "", "model-navigation");
  const count = element("span");
  const previous = button(t("上一页", "Previous"));
  const next = button(t("下一页", "Next"));
  const refresh = button(t("刷新", "Refresh"));
  nav.append(count, previous, next, refresh);
  root.append(entry, context, status, list, nav);

  const cursors: (string | undefined)[] = [undefined];
  let index = 0;
  let page: CatalogPage | undefined;
  let accepts: (model: string) => boolean;
  let revision: string | undefined;
  let instance: CatalogItem | undefined;
  let local: readonly string[] = [];
  let remote: string[] = [];
  let official = new Map<string, OfficialModel>();
  let efforts = new Map<string, string>();
  let request = 0;
  let pending: AbortController | undefined;
  let loading = false;
  const live = () => root.isConnected && current();
  const canRead = ack.capabilities.includes("config_catalog");
  const manage = !continuation && !readOnly && ack.major === 1 && ack.minor === 7 && ack.capabilities.includes("config_manage");

  function reset() {
    request++;
    pending?.abort();
    pending = undefined;
    instance = undefined;
    local = [];
    remote = [];
    official.clear();
    efforts.clear();
    context.hidden = cancel.hidden = retry.hidden = true;
  }

  function filter() {
    const text = search.value;
    const needle = text.trim().toLowerCase();
    apply.disabled = loading || !manual?.valid(text) || !!page && !accepts(text)
      || !!instance && !text.startsWith(instance.provider_id + "/");
    if (!page || loading) return;
    const items: HTMLLIElement[] = [];
    const focus = list.contains(document.activeElement) ? document.activeElement?.getAttribute("data-model") : null;
    const add = (choice: HTMLElement) => {
      const li = element("li");
      li.append(choice);
      items.push(li);
    };
    const groups = new Set<string>();
    const group = (item: CatalogItem) => {
      const { provider_id, driver } = item;
      if (instance || groups.has(provider_id)) return;
      groups.add(provider_id);
      const pick = button("");
      pick.className = "quiet model-instance";
      const label = driver === "native" ? t("HTTP 直连", "Direct HTTP") : t("官方 Agent", "Official agent");
      pick.append(element("bdi", provider_id), element("small", label + " · " + driver + "  ›"));
      pick.onclick = event => {
        if (event.isTrusted && event.detail <= 1 && live() && list.contains(pick)) void enter(item);
      };
      add(pick);
    };
    const rows = candidates(page, instance, local, remote, official);
    const main = page.main;
    const choice = (item: Candidate, model?: OfficialModel) => {
      if (![item.provider_id, item.model, item.name, item.driver, item.source, model?.efforts?.join(" ")]
        .join(" ").toLowerCase().includes(needle)) return;
      group(item);
      const pick = row(item, main);
      pick.type = "button";
      pick.dataset.model = item.model;
      pick.disabled ||= !accepts(item.model);
      return pick;
    };
    if (instance && (official.size || efforts.size)) {
      const prefix = instance.provider_id + "/";
      const models = Array.from(rows.keys(), ref => {
        const id = ref.slice(prefix.length);
        return official.get(id) ?? { id };
      });
      officialRows({ driver: instance.driver, models, efforts, row: model => choice(rows.get(prefix + model.id)!, model) }).forEach(add);
    } else {
      for (const item of rows.values()) {
        const pick = choice(item);
        if (pick) add(pick);
      }
    }
    for (const item of page.items) {
      if (!item.model && [item.provider_id, item.driver].join(" ").toLowerCase().includes(needle)) group(item);
    }
    if (!items.length) items.push(element("li", needle ? t("本页没有匹配项。", "No matches on this page.") : t("暂无候选，可手填完整模型引用。", "No candidates. Enter a full model reference.")));
    list.replaceChildren(...items);
    const restoreFocus = focus && Array.from(list.querySelectorAll<HTMLButtonElement>("button[data-model]"))
      .find(button => button.dataset.model === focus);
    if (restoreFocus) {
      for (let group = restoreFocus.closest("details"); group; group = group.parentElement?.closest("details") ?? null) group.open = true;
      restoreFocus.focus();
    } else list.scrollTop = 0;
  }

  function showPage() {
    if (!page) return;
    const hint = readOnly ? t("本次连接不支持轮次选择", "This connection cannot change turn settings")
      : continuation ? t("目录仅供换模参考，不查询账号。续聊由 Core 核对原绑定",
        "The catalog is for model selection only. No account lookup. Core verifies the original binding on resume")
      : manage && (canDiscover(ack) || ack.capabilities.includes("provider_models_discover"))
        ? t("点实例查看候选，支持查询的来源可能联网", "Choose an instance to see candidates. Supported sources may go online") : t("点实例查看本地候选", "Choose an instance to see local candidates");
    status.textContent = hint + (page.basis === "prospective" && !continuation ? t("。启动时会重新核对", ". Checked again at launch") : "");
    count.textContent = sources[page.basis] + t(` · 第 ${index + 1} 页`, ` · Page ${index + 1}`);
    count.title = page.view === "saved" ? t("编辑使用已保存的目录", "Editing uses the saved catalog") : t("新会话使用保存的配置，已有会话保留原绑定",
      "New conversations use saved settings. Existing conversations keep their bindings");
    filter();
  }

  async function enter(item: CatalogItem) {
    if (!page || !live() || document.hidden) return;
    const again = instance === item;
    reset();
    const { provider_id, driver } = item;
    const id = request;
    const valid = () => request === id && live() && !document.hidden && !context.hidden;
    instance = item;
    context.hidden = false;
    target.textContent = provider_id + " · " + driver;
    if (!again) search.value = "";
    search.focus();
    const note = item.manual ? t("支持透传", "Pass-through supported") : t("只可选已配置的键，新增请到设置保存", "Only configured keys can be selected. Save new ones in Settings");
    const tell = (message: string) => { status.textContent = note + " · " + message; };
    // Catalog entries carry a driver but no login mode. Only seed the
    // offline list here. Inspect the saved declaration before discovery.
    if (driver === "codex" || driver === "claude" || driver === "antigravity") {
      target.textContent = provider_id + " · " + officialProducts[driver];
      local = localModels(driver);
    }
    filter();
    if (!manage || !revision) {
      tell(continuation ? t("续聊只显示本地候选，不查询账号", "Resume shows local candidates only. No account lookup") : t("无法核对实例配置，仅显示本地候选，不保证账号权限",
        "Could not verify instance settings. Showing local candidates only. Account access is unverified"));
      return;
    }
    const expected_revision = revision;
    const controller = new AbortController();
    pending = controller;
    cancel.hidden = false;
    let canRetry = driver === "native" ? ack.capabilities.includes("provider_models_discover") : canDiscover(ack);
    tell(t("正在核对本机配置…", "Checking local settings…"));
    try {
      const config = await config_get({ params: { provider_id } });
      if (!valid()) return;
      canRetry = false;
      const provider = config.provider;
      if (config.state !== "editable" || config.saved_revision !== expected_revision || config.main !== page.main
        || !provider || provider.id !== provider_id || (provider.driver ?? "native") !== driver
        || page.view === "running" && (page.basis === "running" ? config.runtime_revision !== expected_revision
          : config.runtime_revision !== null)) {
        tell(t("配置或加载状态已变化，请刷新目录", "Settings or loading status changed. Refresh the catalog"));
        return;
      }
      const product = productFor(provider);
      if (product) {
        target.textContent = provider_id + " · " + officialProducts[product];
        local = localModels(product);
        efforts = new Map(Object.entries(provider.model_efforts ?? {}));
        filter();
        const selected = localProduct(provider.driver, provider.auth_mode);
        if (!selected || !canDiscover(ack) || !item.manual || allowDriver && !allowDriver(driver)) {
          tell(t("仅显示本地候选，不保证账号权限", "Local candidates only. Account access is unverified"));
          return;
        }
        canRetry = true;
        tell(t("正在通过已保存的本机程序查询模型，可能联网…", "Looking up models with the saved local program. It may go online…"));
        const report = await discoverOfficial(ack, { product: selected, provider_id, expected_revision },
          controller.signal, valid, view === "running" ? config.runtime_revision : undefined);
        if (!valid() || !canDiscover(ack)) return;
        official = new Map(report.models.map(model => [model.id, model]));
        tell(officialSummary(report));
        filter();
        return;
      }
      const preset = presetFor(provider);
      if (!preset || driver !== "native" || !provider.options) {
        tell(t("仅显示目录项，自定义直连可在设置中手动发现", "Catalog entries only. Use Settings to discover custom direct connections manually"));
        return;
      }
      const { name, baseURL } = presets[preset];
      target.textContent = provider_id + " · " + name + " · " + baseURL;
      local = localModels(preset);
      filter();
      const key = provider.options.apiKey;
      const ready = key.source === "literal" || key.source === "file"
        || key.source === "env" && key.key && (key.local_set || key.process_override);
      if (!ready || !ack.capabilities.includes("provider_models_discover")) {
        tell(ready ? t("本次连接没有发现权限", "This connection has no discovery permission") : t("未配置可用凭据", "No usable credentials configured"));
        return;
      }
      canRetry = true;
      tell(t("正在获取账号列表…", "Fetching the account list…"));
      const report = await provider_models_discover({ ack, current: valid, signal: controller.signal,
        params: { provider_id, expected_revision } });
      if (!valid()) return;
      const latest = await config_get({ params: { provider_id } });
      if (!valid()) return;
      if (latest.saved_revision !== expected_revision || view === "running" && latest.runtime_revision !== config.runtime_revision) {
        tell(t("配置或凭据已变化，请刷新目录", "Settings or credentials changed. Refresh the catalog"));
        return;
      }
      remote = report.ids;
      tell(discoverySummary(report));
      filter();
    } catch (error) {
      if (valid()) tell(inspectionProblem(error));
    } finally {
      if (valid()) {
        pending = undefined;
        if (document.activeElement === cancel) search.focus();
        cancel.hidden = true;
        retry.hidden = !canRetry;
      }
    }
  }

  function stop() {
    if (!pending && !official.size) return;
    request++;
    pending?.abort();
    pending = undefined;
    official.clear();
    filter();
    if (!document.hidden) search.focus();
    cancel.hidden = true;
    retry.hidden = false;
    status.textContent = t("已取消查询，保留本地候选。", "Lookup cancelled. Local candidates retained.");
  }
  cancel.onclick = stop;
  retry.onclick = event => {
    if (event.isTrusted && event.detail <= 1 && instance && !retry.hidden) void enter(instance);
  };
  back.onclick = () => { reset(); search.value = ""; showPage(); search.focus(); };
  search.oninput = event => { event.stopPropagation(); filter(); };
  apply.onclick = () => { if (live() && !apply.disabled) manual?.select(search.value); };
  root.onkeydown = event => {
    if (event.isComposing) return;
    if (event.repeat && (event.key === "Enter" || event.key === " " && event.target !== search)) {
      event.preventDefault();
      return;
    }
    if (event.target === search && event.key === "Enter" && !apply.disabled) apply.click();
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
    if (event.target !== search && !list.contains(event.target as Node)) return;
    event.preventDefault();
    const buttons = Array.from(list.querySelectorAll<HTMLElement>("button:enabled, summary"))
      .filter(control => control.getClientRects().length > 0);
    const pos = buttons.indexOf(event.target as HTMLElement);
    if (event.key === "ArrowUp") (buttons[pos - 1] ?? search).focus();
    else buttons[pos + 1]?.focus();
  };

  async function load(to = 0, restarted = false): Promise<void> {
    reset();
    const id = request;
    const valid = () => id === request && live();
    const cursor = cursors[to];
    loading = canRead;
    previous.disabled = next.disabled = refresh.disabled = true;
    nav.hidden = !canRead;
    list.replaceChildren();
    count.textContent = "";
    filter();
    status.textContent = canRead ? t("正在读取本机模型目录…", "Reading the local model catalog…") : t("无目录权限，可手填完整引用，由 Core 核对。",
      "No catalog access. Enter a full reference for Core to verify.");
    if (!canRead) return;
    try {
      // The catalog carries an opaque cursor but no revision. Pin the saved
      // revision before reading page one, without looking up any account.
      if (!cursor && manage) {
        const saved = await config_get({ params: {} }).then(config => config.saved_revision, () => undefined);
        if (!valid()) return;
        revision = saved;
      }
      const result = await catalog(view, cursor);
      if (!valid()) return;
      if (cursor && result.basis !== page?.basis) return load(0, true);
      page = result;
      index = to;
      accepts = allowedModels(page, allowDriver);
      cursors.length = index + 1;
      if (page.next_cursor) cursors.push(page.next_cursor);
      previous.disabled = !index;
      next.disabled = !page.next_cursor;
      loading = false;
      showPage();
      if (restarted) status.textContent = t("目录已变化，已返回首页。 ", "Catalog changed. Returned to the first page. ") + status.textContent;
    } catch (error) {
      if (!valid()) return;
      if (!restarted && (error as BridgeError)?.code === "config_conflict") return load(0, true);
      page = undefined;
      loading = false;
      filter();
      status.textContent = t("目录读取失败，请刷新或手填完整引用。", "Could not read the catalog. Refresh or enter a full reference.");
    }
    refresh.disabled = false;
  }
  previous.onclick = () => { search.focus(); void load(index - 1); };
  next.onclick = () => { search.focus(); void load(index + 1); };
  refresh.onclick = () => { search.focus(); void load(); };
  document.addEventListener("visibilitychange", stop);
  window.addEventListener("pagehide", stop);
  function close() {
    reset();
    document.removeEventListener("visibilitychange", stop);
    window.removeEventListener("pagehide", stop);
    root.remove();
  }
  return { root, search, load, close };
}
