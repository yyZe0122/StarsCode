import { config_get } from "./bridge";
import { createChoice, type ChoiceItem } from "./choice";
import { t } from "./i18n";
import { readCatalog } from "./model-candidates";
import { presets } from "./model-presets";
import { element } from "./turn";
import type { CatalogPage, ConfigGetParams, Negotiated, ProviderView } from "./types";

export type SavedCatalog = ReturnType<typeof savedCatalog>;
export type SavedSource = () => SavedCatalog | undefined;

// The catalog has opaque cursors but no revision. Only share a complete local
// read within this editor, after checking its saved revision.
export function savedCatalog(revision: string, connection: () => Negotiated | undefined) {
  let page: CatalogPage | undefined;
  async function get(params: ConfigGetParams) {
    const owner = connection();
    if (!owner) throw new Error();
    const result = await config_get({ params });
    if (owner !== connection() || result.state !== "editable" || result.saved_revision !== revision) throw new Error();
    return result;
  }
  async function read() {
    const owner = connection();
    if (!owner) throw new Error();
    if (!page) {
      const result = await readCatalog("saved", () => owner === connection());
      if (!result || owner !== connection()) throw new Error();
      await get({});
      page = result;
    }
    return page;
  }
  const saved = new Map<Option, string[]>();
  async function load(name: Option, live: () => boolean) {
    if (saved.has(name)) return;
    const locales = name === "LANG" || name === "LC_ALL";
    const names: Option[] = locales
      ? ["LANG", "LC_ALL"] : ["baseURL", "completionPath", "anthropicVersion", "key", "header"];
    const next = new Map(names.map(key => [key, [] as string[]]));
    for (const { value, detail } of instances(await read())) {
      if (!live()) return;
      if (locales ? detail === "native" : detail !== "native") continue;
      const { provider } = await get({ provider_id: value });
      if (provider) for (const [key, list] of next) list.push(...reusable(provider, key));
    }
    if (live()) for (const [key, list] of next) saved.set(key, list);
  }
  return { read, get, load, connection, options: (name: Option) => connection() ? saved.get(name) : undefined };
}

export function instances(page: CatalogPage) {
  const rows = new Map<string, ChoiceItem>();
  for (const { provider_id, driver } of page.items) {
    if (!rows.has(provider_id)) rows.set(provider_id, { value: provider_id, label: provider_id, detail: driver });
  }
  return [...rows.values()];
}

interface Panel { extra: HTMLElement; current(): boolean; refresh(): void }

export async function loadChoices(panel: Panel, load: () => Promise<void>) {
  const status = element("p", t("正在读取已保存的目录…", "Reading the saved catalog…"), "setup-hint");
  status.setAttribute("role", "status");
  panel.extra.append(status);
  try {
    await load();
    if (!panel.current()) return;
    status.remove();
    panel.refresh();
  } catch {
    if (panel.current()) status.textContent = t("无法核对完整目录，请刷新设置。", "Couldn’t verify the complete catalog. Refresh settings.");
  }
}

export function instanceChoice(label: string, current: () => boolean, read: (live: () => boolean) => Promise<CatalogPage | undefined>,
  onPick: (id: string) => void) {
  let rows: ChoiceItem[] = [];
  return createChoice({
    label, current, items: () => rows, value: () => "", onPick, modelMenu: true,
    onOpen: panel => void loadChoices(panel, async () => {
      rows = [];
      panel.refresh();
      const page = await read(panel.current);
      if (!page || !panel.current()) return;
      rows = instances(page);
      if (!rows.length) panel.extra.append(element("p", t("尚无已保存的连接。", "No saved connections yet.")));
    }),
  });
}

// Custom values live only in the original input. Picking a value follows
// the same input path as typing, including dirty flags and write guards.
export function offer(field: HTMLInputElement, label: string, items: () => ChoiceItem[],
  options: { load?: (live: () => boolean) => Promise<void>; custom?: boolean; accepts?: (value: string) => boolean } = {}) {
  const choice = createChoice({
    label, value: () => field.value, modelMenu: true,
    items() {
      const rows = items();
      const value = field.value;
      // The current edit belongs to this field. Do not collect input history.
      if (!value || value === field.defaultValue || options.custom === false || !field.validity.valid
        || options.accepts?.(value) === false || rows.some(row => row.value === value)) return rows;
      return [{ value, label: value, detail: t("当前草稿", "Current draft") }, ...rows];
    },
    current: () => !field.matches(":disabled") && !field.parentElement?.closest("[hidden]"),
    onPick(value) {
      field.value = value;
      field.hidden = true;
      field.dispatchEvent(new Event("input", { bubbles: true }));
    },
    ...(options.custom !== false && {
      createLabel: t("自定义…", "Custom…"),
      onCreate(query: string) {
        field.hidden = false;
        if (query && (field.type !== "number" || /^\d+(?:\.\d+)?$/.test(query))) {
          field.value = query;
          field.dispatchEvent(new Event("input", { bubbles: true }));
        }
        field.focus();
        if (!query && field.type !== "number") field.select();
      },
    }),
    onOpen(panel) {
      const load = options.load;
      if (load) void loadChoices(panel, () => load(panel.current));
    },
  });
  field.before(choice.root);
  field.hidden = true;
  field.addEventListener("input", choice.refresh);
  return choice;
}

export function values(list: readonly string[], empty = t("默认", "Default")): ChoiceItem[] {
  return [{ value: "", label: empty }, ...Array.from(new Set(list.filter(Boolean)), value => ({ value, label: value }))];
}

// Project each allowed field on demand. No URL from a masked projection,
// credential value, local file path or arbitrary environment entry is reused.
type Option = "baseURL" | "completionPath" | "anthropicVersion" | "LANG" | "LC_ALL" | "header" | "key";
function reusable(provider: ProviderView, name: Option): string[] {
  if (name === "LANG" || name === "LC_ALL") return [provider.env?.[name] ?? ""];
  const options = provider.options;
  if (!options) return [];
  if (name === "header") return Object.keys(options.headers ?? {});
  if (name === "key") return [options.apiKey, ...Object.values(options.headers ?? {})]
    .flatMap(ref => ref.source === "env" && ref.key ? [ref.key] : []);
  return name !== "anthropicVersion" && options.url_redacted ? [] : [options[name] ?? ""];
}

export function offerOption(field: HTMLInputElement, name: Option, source: SavedSource, defaults?: () => string[]) {
  const labels = {
    baseURL: t("API 基址", "API base URL"), completionPath: t("请求路径", "Request path"),
    anthropicVersion: t("Anthropic 版本", "Anthropic version"), LANG: "LANG", LC_ALL: "LC_ALL",
    header: t("请求头名称", "Header name"), key: t("环境变量名", "Environment variable name"),
  };
  const common = name === "baseURL" ? Object.values(presets).map(item => item.baseURL)
    : name === "LANG" || name === "LC_ALL" ? ["{env:" + name + "}", "C", "C.UTF-8", "zh_CN.UTF-8", "en_US.UTF-8", "ja_JP.UTF-8"]
    : name === "header" ? ["Authorization", "X-API-Key", "X-Goog-Api-Key", "OpenAI-Organization", "OpenAI-Project"]
    : name === "anthropicVersion" ? ["2023-06-01"] : [];
  const items = () => {
    return values([...(defaults?.() ?? []), ...common, ...(source()?.options(name) ?? []), field.defaultValue],
      name === "header" || name === "baseURL" || name === "key" ? t("未指定", "Unspecified") : t("默认", "Default"));
  };
  return offer(field, labels[name], items, {
    async load(live) { await source()?.load(name, live); },
  });
}

export { httpProtocol } from "./model-presets";
