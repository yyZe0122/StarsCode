import { supportsMethod } from "./protocol-helpers";
import { commandPresets } from "./acp-command";
import { bindContextMenu, controlItem, copyItem, copyModel } from "./context-menu";
import { t } from "./i18n";
import { driverAgent, markModel, type Agent } from "./agent-mark";
import { officialProducts, presetFor, presets } from "./model-presets";
import { readCatalog } from "./model-candidates";
import { invalid, productGroups } from "./first-setup";
import { element } from "./turn";
import { modelBindings, slotNames, type SavedCatalog } from "./settings-choices";
import type { CatalogItem, CatalogPage, ConfigGetParams, ConfigView, PresetId, ProviderView } from "./types";

// Product grouping is presentational only. Always open the exact instance ID.
// Generic ACP declarations have no preset field. Require both program and
// arguments to match a known preset, otherwise keep the custom connection.
export function productKey(provider: ProviderView): string {
  if (!provider.driver) return presetFor(provider) ?? "custom";
  if (provider.driver !== "acp") return provider.driver;
  if (provider.acp_profile === "kimi-code") return "kimi-code";
  const name = provider.executable.split(/[\\/]/).pop()!.toLowerCase().replace(/\.exe$/, "");
  const product = name === "copilot" ? "github-copilot" : name === "gemini" ? "gemini-cli" : name;
  const match = Object.entries(commandPresets).find(([id, preset]) => id === product
    && JSON.stringify(provider.acp_args) === JSON.stringify(preset.args));
  return match?.[0] ?? "local-command";
}

type Entry = { agent: Agent; product: string; items: CatalogItem[] };
export interface VersionBadge { version: string; upgrade: string; account: string; busy: boolean }

export function createSettingsDirectory(root: HTMLFieldSetElement, open: (params: ConfigGetParams, create: boolean) => void,
  setMain: (model: string) => void, add: (product: string) => void, ready: (first?: string) => void) {
  const groups = productGroups();
  const captions = new Map(groups.flatMap(group => Object.entries(group.products)));
  const network = document.getElementById("setup-network")!;
  const localChecks = new Set(["codex", "claude", "antigravity"]);
  const instances = element("select", "", "connection-instances");
  instances.setAttribute("aria-label", t("切换或新建连接", "Switch or add a connection"));
  instances.oninput = event => event.stopPropagation();
  instances.onchange = event => {
    event.stopPropagation();
    const next = instances.value;
    instances.value = selected;
    if (!event.isTrusted || root.disabled || !product || next === selected) return;
    if (next) open({ provider_id: next }, false);
    else add(product);
  };
  const search = document.getElementById("provider-search") as HTMLInputElement;
  const list = document.getElementById("provider-list")!;
  const models = document.getElementById("provider-models")!;
  const status = element("p", "", "setup-hint");
  status.setAttribute("role", "status");
  const rows = element("div");
  const manual = element("details");
  const controls = element("div", "", "line");
  const id = element("input");
  id.autocomplete = "off";
  id.spellcheck = false;
  id.placeholder = t("实例 ID 或 ID/模型键", "Instance ID or ID/model key");
  id.setAttribute("aria-label", id.placeholder);
  const go = element("button");
  go.type = "button";
  id.oninvalid = () => { manual.open = true; };
  controls.append(id, go);
  manual.append(element("summary", t("按 ID 或引用打开", "Open by ID or reference")), controls);
  list.append(status, rows, manual);

  let current: ConfigView | "readonly" | undefined;
  let generation = 0;
  let page: CatalogPage | undefined;
  let selected = "";
  let product = "";
  let createOnly = false;
  let loading = false;
  let showModels = false;
  const entries = new Map<string, Entry>();
  const versions = new Map<string, VersionBadge>();
  const buttons = new Map<string, HTMLButtonElement>();
  const editable = () => current && current !== "readonly" && current.state === "editable";
  function move(event: KeyboardEvent) {
    if (event.isComposing || event.keyCode === 229 || event.repeat) return;
    const controls = Array.from(rows.querySelectorAll<HTMLButtonElement>(".provider-row:enabled"));
    if (event.target === search && (event.key === "Enter" || event.key === "ArrowDown")) {
      event.preventDefault();
      return controls[0]?.focus();
    }
    if (!(event.target instanceof HTMLButtonElement)) return;
    const index = controls.indexOf(event.target);
    if (index < 0) return;
    const next = event.key === "ArrowDown" ? index + 1 : event.key === "ArrowUp" ? index - 1
      : event.key === "Home" ? 0 : event.key === "End" ? controls.length - 1 : -1;
    if (!controls[next]) return;
    event.preventDefault();
    controls[next].focus();
  }
  list.onkeydown = search.onkeydown = move;

  function lookupId() {
    if (!current || root.disabled || current === "readonly") return;
    const slash = id.value.indexOf("/");
    const provider_id = slash < 0 ? id.value : id.value.slice(0, slash);
    if (!provider_id || provider_id.trim() !== provider_id || /\p{Cc}/u.test(id.value)) {
      return invalid(id, t("请填写有效实例 ID 或完整引用。", "Enter a valid instance ID or full reference."));
    }
    const model_key = id.value.slice(slash + 1);
    if (slash >= 0 && (!model_key || model_key.trim() !== model_key)) {
      return invalid(id, t("请在 / 后填写模型键，如 router/vendor/model。", "Add a model key after /, e.g. router/vendor/model."));
    }
    // An existing binding in a closed table may resolve to a prefixed key.
    // Open it through the exact-first lookup instead of creating a shadow.
    const existing = slash >= 0 && page?.items.some(item => item.driver === "native" && !item.manual && item.model === id.value);
    open(slash < 0 ? { provider_id } : { provider_id, model_key }, current.state === "editable" && !existing);
  }
  go.onclick = lookupId;
  id.oninput = () => id.setCustomValidity("");
  id.onkeydown = event => {
    if (event.key === "Enter" && !event.isComposing && !event.repeat) lookupId();
  };

  function connections(key: string) {
    return [...entries].filter(([, entry]) => entry.product === key);
  }

  function preferred() {
    const main = page?.main?.split("/", 1)[0];
    return main && entries.has(main) ? main : entries.keys().next().value;
  }

  function updateRow(key: string) {
    const button = buttons.get(key);
    if (!button) return;
    const saved = connections(key);
    const state = button.querySelector("small")!;
    const enabled = saved.some(([, entry]) => entry.items[0].enabled !== false);
    const label = enabled ? t("已配置", "Configured") : t("已停用", "Disabled");
    state.hidden = !saved.length;
    state.textContent = !saved.length ? "" : saved.length > 1 ? String(saved.length) : label;
    state.dataset.tone = enabled ? "ok" : "muted";
    if (saved.length) state.setAttribute("aria-label", label + " · " + saved.length);
    else state.removeAttribute("aria-label");
    button.setAttribute("aria-pressed", String(product === key));
    button.title = [captions.get(key), ...saved.map(([id, { items }]) => {
      const version = versions.get(id);
      return [items[0].display_name, id, version?.version, version?.account].filter(Boolean).join(" · ");
    })].join("\n");
  }

  function renderInstances() {
    const options = connections(product).map(([id, { items }]) => {
      const name = items[0].display_name;
      const label = name && name !== id ? name + " · " + id : id;
      return new Option(label + (items[0].enabled === false ? t("（已停用）", " (disabled)") : ""), id);
    });
    if (selected && !entries.has(selected)) options.unshift(new Option(selected, selected));
    options.push(new Option(t("＋ 新建连接", "＋ New connection"), ""));
    instances.replaceChildren(...options);
    instances.value = selected;
    instances.title = instances.selectedOptions[0]?.text ?? "";
    instances.hidden = createOnly || !selected && options.length === 1;
    instances.disabled = loading || root.disabled || !editable();
  }

  function filter() {
    const words = search.value.trim().toLowerCase().split(/\s+/);
    buttons.clear();
    rows.replaceChildren();
    for (const [index, group] of groups.entries()) {
      const section = element("section");
      for (const [key, caption] of Object.entries(group.products)) {
        const saved = connections(key);
        const common = [group.name, key, caption, key === "antigravity" ? "agy" : "",
          key === "local-command" ? commandPresets[key].name : "",
          Object.hasOwn(presets, key) ? presets[key as PresetId].protocol : ""].join(" ").toLowerCase();
        const matches = saved.filter(([id, entry]) => {
          const values = [common, id, entry.items[0].display_name, entry.items[0].driver,
            ...entry.items.flatMap(item => [item.model, item.name])].join(" ").toLowerCase();
          return words.every(word => values.includes(word));
        });
        if (!matches.length && !words.every(word => common.includes(word))) continue;
        if (current === "readonly" && !matches.length) continue;
        const row = element("div", "", "provider-entry");
        const button = element("button", "", "quiet provider-row");
        button.type = "button";
        const label = current === "readonly" && index !== 0 ? group.name : caption;
        const matched = words.some(word => word && label.toLowerCase().includes(word));
        button.append(element("bdi", label, matched ? "sc-match" : ""), element("small", "", "sc-dot"));
        markModel(button, index === 0 ? key as keyof typeof officialProducts : index === 1 ? "native" : "local-command");
        if (localChecks.has(key) && (!saved.length || createOnly)) {
          button.setAttribute("aria-describedby", "setup-network");
        }
        button.disabled = loading || !current || current === "readonly" || current.state === "invalid";
        const owner = page;
        const destination = () => matches.find(([id]) => id === selected)?.[0] ?? matches[0]?.[0];
        button.onclick = event => {
          if (!event.isTrusted || event.detail > 1 || root.disabled || !button.isConnected || owner !== page) return;
          const provider_id = destination();
          if (provider_id && !createOnly) open({ provider_id }, false);
          else add(key);
        };
        row.append(button);
        section.append(row);
        if (current === "readonly") for (const [id, { items }] of matches) {
          for (const item of items) {
            const ref = item.model ?? id;
            const model = element("bdi", ref, "readonly-model");
            model.tabIndex = 0;
            bindContextMenu(model, () => ({ current: () => owner === page,
              items: [item.model ? copyModel(ref) : copyItem(t("复制实例 ID", "Copy instance ID"), id)] }));
            section.append(model);
          }
        } else if (matches.length && !createOnly) {
          bindContextMenu(row, () => ({
            current: () => owner === page && buttons.get(key) === button,
            items: [controlItem(button, t("查看连接", "View connection"), () => open({ provider_id: destination()! }, false)),
              copyItem(t("复制实例 ID", "Copy instance ID"), destination()!)],
          }));
        }
        buttons.set(key, button);
        updateRow(key);
      }
      if (!section.childElementCount) continue;
      section.prepend(element("h3", group.name));
      rows.append(section);
    }
    if (!rows.childElementCount) rows.append(element("p", t("没有匹配项。", "No matches."), "setup-hint"));
  }
  search.oninput = () => { filter(); list.scrollTop = 0; };

  function select(provider: string, detail: boolean, key = entries.get(provider)?.product ?? "", after?: HTMLElement) {
    const last = product;
    const changed = selected !== provider || last !== key;
    selected = provider;
    product = key;
    network.hidden = !!provider || !localChecks.has(key);
    showModels = detail;
    if (changed) {
      updateRow(last);
      updateRow(key);
    }
    if (after && after.nextElementSibling !== instances) after.after(instances);
    if (changed || !instances.options.length) renderInstances();
    instances.disabled = loading || root.disabled || !editable();
    models.replaceChildren();
    models.hidden = true;
    const entry = entries.get(provider);
    // HTTP instances own one list, including pass-through and discovered models.
    if (!detail || !entry || !page || entry.agent === "native") return;
    const bindings = modelBindings(page, provider);
    for (const item of entry.items) {
      const ref = item.model;
      if (!ref?.startsWith(provider + "/")) continue;
      const line = element("div", "", "directory-entry");
      const purposes = bindings.get(ref.slice(provider.length + 1)) ?? [];
      const label = element("div", "", "directory-model");
      label.append(element("bdi", ref));
      const info = [item.name, ...purposes.map(slot => slotNames[slot])].filter(Boolean).join(" · ");
      if (info) label.append(element("small", info));
      line.append(label);
      const catalog = page;
      bindContextMenu(line, () => {
        const choose = line.querySelector<HTMLButtonElement>(".default-model");
        const items = [copyModel(ref)];
        if (choose) items.push(controlItem(choose));
        return { current: () => catalog === page && provider === selected, items };
      });
      if (ref !== page.main && item.enabled !== false) {
        const choose = element("button", t("设为主模型", "Set as main"), "quiet default-model");
        choose.setAttribute("aria-label", t("设为默认主模型 · ", "Set as default main model · ") + ref);
        choose.onclick = event => {
          if (event.detail > 1 || root.disabled || !choose.isConnected || !page || page.main === ref) return;
          setMain(ref);
        };
        line.append(choose);
      } else line.tabIndex = 0;
      models.append(line);
    }
    if (!models.childElementCount) return;
    models.prepend(element("h3", t("已保存模型与用途", "Saved models and assignments")));
    models.hidden = false;
  }

  async function load(catalog?: SavedCatalog) {
    const token = ++generation;
    const live = () => token === generation;
    status.textContent = t("正在读取已保存的目录…", "Loading saved catalog…");
    try {
      const result = await (catalog ? catalog.read() : readCatalog("saved", live));
      if (!result || !live()) return;
      const groups = new Map<string, Entry>();
      for (const item of result.items) {
        const key = item.provider_id;
        if (!groups.has(key)) {
          // Only local declarations from this revision identify an HTTP
          // preset or an ACP profile. Never infer either from the account.
          const provider = (item.driver === "native" || item.driver === "acp") && catalog && supportsMethod(catalog.connection(), "config_get")
            ? (await catalog.get({ provider_id: key })).provider : undefined;
          if (!live()) return;
          const agent = driverAgent(item.driver, provider?.acp_profile);
          const product = provider ? productKey(provider) : agent === "native" ? "custom" : agent === "acp" ? "local-command" : agent;
          groups.set(key, { agent, product, items: [] });
        }
        // Optimistic display changes belong to this directory only.
        groups.get(key)!.items.push({ ...item });
      }
      page = result;
      loading = false;
      entries.clear();
      for (const [key, entry] of groups) entries.set(key, entry);
      status.textContent = entries.size ? "" : t("尚无已保存的连接。", "No saved connections yet.");
      const focus = document.activeElement;
      const focused = [...buttons].find(([, button]) => button.parentElement?.contains(focus));
      filter();
      if (focused) buttons.get(focused[0])?.focus({ preventScroll: true });
      select(selected, showModels, entries.get(selected)?.product ?? product);
      renderInstances();
      if (catalog) ready(preferred());
    } catch {
      if (!live()) return;
      loading = false;
      filter();
      renderInstances();
      manual.open = !manual.hidden;
      status.textContent = t("目录读取失败，请刷新或按 ID 打开。", "Catalog unavailable. Refresh or open by ID.");
    } finally {
      if (live()) status.classList.remove("sc-busy");
    }
  }

  function show(view: ConfigView | "readonly" | undefined, catalog?: SavedCatalog, addingOnly = false) {
    root.hidden = !view;
    if (createOnly === addingOnly && (current === view || (page || loading) && current && current !== "readonly"
      && view && view !== "readonly" && current.saved_revision === view.saved_revision && current.state === view.state)) return;
    generation++;
    const preserve = !!current && current !== "readonly" && view && view !== "readonly" && view.state === "editable";
    current = view;
    createOnly = addingOnly;
    loading = view === "readonly" || !!catalog && !!editable();
    status.classList.toggle("sc-busy", loading);
    entries.clear();
    versions.clear();
    page = undefined;
    selected = product = "";
    showModels = false;
    models.hidden = true;
    if (!preserve) search.value = id.value = "";
    id.setCustomValidity("");
    if (!view) return;
    manual.hidden = view === "readonly" || view.state === "missing" || addingOnly;
    manual.open = view !== "readonly" && view.state === "invalid";
    go.textContent = editable() ? t("打开或新建", "Open or create") : t("打开", "Open");
    filter();
    if (view === "readonly") void load();
    else if (catalog && editable()) void load(catalog);
    else status.textContent = manual.hidden ? "" : t("请按 ID 或完整模型引用打开。", "Open by ID or full model reference.");
  }
  return { show, select, search, preferred, name: (key: string) => captions.get(key)!,
    settle(id: string, enabled: boolean) {
      for (const item of entries.get(id)?.items ?? []) item.enabled = enabled;
      const entry = entries.get(id);
      if (entry) updateRow(entry.product);
    },
    reset() {
      versions.clear();
      for (const id of buttons.keys()) updateRow(id);
    },
    clearVersions() {
      versions.clear();
      for (const id of buttons.keys()) updateRow(id);
    },
    version(id: string, badge?: VersionBadge) {
      if (badge) versions.set(id, badge);
      else versions.delete(id);
      const entry = entries.get(id);
      if (entry) updateRow(entry.product);
    },
    official() {
      if (!page) return;
      return [...entries].filter(([, { agent, items }]) => items[0].enabled !== false
        && ["codex", "claude", "antigravity", "kimi-code"].includes(agent)).map(([id]) => id);
    },
  };
}
