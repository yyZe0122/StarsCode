import { supportsMethod } from "./protocol-helpers";
import { iconButton } from "./star-icons";
import { bindContextMenu, controlItem, copyItem, copyModel } from "./context-menu";
import { t } from "./i18n";
import { agentNames, driverAgent, markModel, type Agent } from "./agent-mark";
import { readCatalog } from "./model-candidates";
import { invalid } from "./first-setup";
import { element } from "./turn";
import { modelBindings, slotNames, type SavedCatalog } from "./settings-choices";
import type { CatalogItem, CatalogPage, ConfigGetParams, ConfigView } from "./types";

const groups = [t("官方 Agent", "Official agents"), t("直连 API", "Direct API"), t("其他 ACP", "Other ACP")];

type Entry = { agent: Agent; items: CatalogItem[] };
export interface VersionBadge { version: string; upgrade: string; account: string; busy: boolean }

export function createSettingsDirectory(root: HTMLFieldSetElement, open: (params: ConfigGetParams, create: boolean) => void,
  setMain: (model: string) => void, toggle: (id: string, value: boolean) => boolean,
  update: (id: string) => void, ready: (first?: string) => void) {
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
  let showModels = false;
  const entries = new Map<string, Entry>();
  const versions = new Map<string, VersionBadge>();
  const buttons = new Map<string, HTMLButtonElement>();
  const pending = new Map<string, boolean>();
  const editable = () => current && current !== "readonly" && current.state === "editable";
  list.onkeydown = event => {
    if (!(event.target instanceof HTMLButtonElement) || event.isComposing) return;
    const controls = Array.from(rows.querySelectorAll<HTMLButtonElement>(".provider-row:enabled"));
    const index = controls.indexOf(event.target);
    if (index < 0) return;
    const next = event.key === "ArrowDown" ? index + 1 : event.key === "ArrowUp" ? index - 1
      : event.key === "Home" ? 0 : event.key === "End" ? controls.length - 1 : -1;
    if (!controls[next]) return;
    event.preventDefault();
    controls[next].focus();
  };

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

  function updateRow(provider: string) {
    const button = buttons.get(provider);
    if (!button) return;
    const badge = versions.get(provider);
    const { agent, items: [item] } = entries.get(provider)!;
    const enabled = pending.get(provider) ?? item.enabled !== false;
    const title = item.display_name?.trim() || provider;
    const source = agent === "native" ? "API" : agentNames[agent];
    const state = !enabled ? t("已停用", "Disabled") : badge?.account || (badge?.busy ? t("检查中…", "Checking…") : "");
    const copy = element("span", "", "provider-copy");
    const name = element("span", "", "provider-name");
    name.append(element("bdi", title));
    if (enabled && badge?.version) name.append(element("small", badge.version));
    copy.append(name);
    if (state) copy.append(element("small", state));
    button.setAttribute("aria-pressed", String(provider === selected));
    button.title = Array.from(new Set([title, provider, source, enabled && badge?.version, state].filter(Boolean))).join(" · ");
    button.replaceChildren(copy);
    markModel(button, agent);
    const row = button.parentElement!;
    const box = row.querySelector("input")!;
    box.checked = enabled;
    box.setAttribute("aria-label", t("启用 ", "Enable ") + title);
    const upgrade = row.querySelector<HTMLButtonElement>(".provider-upgrade")!;
    upgrade.hidden = !enabled || !badge?.upgrade;
    upgrade.title = t("预览更新 · ", "Preview update · ") + (badge?.upgrade ?? "");
    upgrade.setAttribute("aria-label", title + " · " + upgrade.title);
  }

  function filter() {
    const query = search.value.trim().toLowerCase();
    const matches = (value: string | undefined) => value?.toLowerCase().includes(query);
    buttons.clear();
    rows.replaceChildren();
    for (const [index, group] of groups.entries()) {
      const section = element("section");
      for (const [provider_id, { agent, items }] of entries) {
        const kind = agent === "native" ? 1 : agent === "local-command" || agent === "acp" ? 2 : 0;
        if (index !== kind) continue;
        if (![group, agentNames[agent], provider_id, items[0].display_name, items[0].driver].some(matches)
          && !items.some(item => matches(item.model) || matches(item.name))) continue;
        const button = element("button", "", "quiet provider-row");
        button.disabled = current === "readonly";
        button.onclick = () => open({ provider_id }, false);
        const row = element("div", "", "provider-entry");
        const upgrade = iconButton(element("button", "", "quiet provider-upgrade"), "up", t("预览更新", "Preview update"));
        upgrade.onclick = event => { if (event.isTrusted && event.detail <= 1) update(provider_id); };
        const box = element("input");
        box.type = "checkbox";
        box.setAttribute("role", "switch");
        box.disabled = !editable() || !page;
        box.oninput = () => {
          const enabled = box.checked;
          if (toggle(provider_id, enabled)) pending.set(provider_id, enabled);
          updateRow(provider_id);
        };
        row.append(button, upgrade, box);
        const catalog = page;
        bindContextMenu(row, () => ({
          current: () => !!catalog && catalog === page && buttons.get(provider_id) === button,
          items: [controlItem(button, t("查看实例详情", "View instance details")),
            copyItem(t("复制实例 ID", "Copy instance ID"), provider_id)],
        }));
        section.append(row);
        if (current === "readonly") for (const item of items) {
          if (!item.model) continue;
          const ref = item.model;
          const model = element("bdi", ref, "readonly-model");
          model.tabIndex = 0;
          bindContextMenu(model, () => ({ current: () => catalog === page, items: [copyModel(ref)] }));
          section.append(model);
        }
        buttons.set(provider_id, button);
        updateRow(provider_id);
      }
      if (!section.childElementCount) continue;
      section.prepend(element("h3", group));
      rows.append(section);
    }
    if (!rows.childElementCount && page) rows.append(element("p", t("没有匹配项。", "No matches."), "setup-hint"));
  }
  search.oninput = () => { filter(); list.scrollTop = 0; };

  function select(provider: string, detail: boolean) {
    const previous = selected;
    selected = provider;
    showModels = detail;
    updateRow(previous);
    updateRow(provider);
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
          // The catalog carries the driver but not the ACP profile. Only a
          // revision-checked local declaration can identify the Kimi adapter.
          const profile = item.driver === "acp" && catalog && supportsMethod(catalog.connection(), "config_get")
            ? (await catalog.get({ provider_id: key })).provider?.acp_profile : undefined;
          if (!live()) return;
          groups.set(key, { agent: driverAgent(item.driver, profile), items: [] });
        }
        groups.get(key)!.items.push(item);
      }
      page = result;
      entries.clear();
      for (const [key, entry] of groups) entries.set(key, entry);
      status.textContent = entries.size ? "" : t("尚无已保存的提供方。", "No saved providers yet.");
      const focus = document.activeElement;
      const focused = [...buttons].find(([, button]) => button.parentElement?.contains(focus));
      filter();
      if (focused) {
        const row = buttons.get(focused[0]);
        const target = focus instanceof HTMLInputElement ? row?.parentElement?.querySelector("input") : row;
        target?.focus({ preventScroll: true });
      }
      select(selected, showModels);
      if (catalog) ready(entries.keys().next().value);
    } catch {
      if (!live()) return;
      manual.open = !manual.hidden;
      status.textContent = t("目录读取失败，请刷新或按 ID 打开。", "Catalog unavailable. Refresh or open by ID.");
    }
  }

  function show(view: ConfigView | "readonly" | undefined, catalog?: SavedCatalog) {
    root.hidden = !view;
    if (current === view || page && current && current !== "readonly" && view && view !== "readonly"
      && current.saved_revision === view.saved_revision && current.state === view.state) return;
    generation++;
    const preserve = !!current && current !== "readonly" && view && view !== "readonly" && view.state === "editable";
    current = view;
    if (preserve && catalog) {
      pending.clear();
      versions.clear();
      page = undefined;
      // The old rows stay visible until the new catalog arrives. Never write
      // an old provider ID against a newer revision in the meantime.
      rows.querySelectorAll("input").forEach(box => { box.disabled = true; });
      void load(catalog);
      return;
    }
    pending.clear();
    entries.clear();
    versions.clear();
    page = undefined;
    selected = "";
    showModels = false;
    models.hidden = true;
    search.value = id.value = "";
    id.setCustomValidity("");
    filter();
    if (!view) return;
    manual.hidden = view === "readonly";
    manual.open = view !== "readonly" && view.state === "invalid";
    go.textContent = editable() ? t("打开或新建", "Open or create") : t("打开", "Open");
    if (view === "readonly") void load();
    else if (catalog && editable()) void load(catalog);
    else status.textContent = t("请按 ID 或完整模型引用打开。", "Open by ID or full model reference.");
  }
  return { show, select, search,
    settle(id: string, enabled: boolean) {
      for (const item of entries.get(id)?.items ?? []) item.enabled = enabled;
      if (pending.get(id) === enabled) pending.delete(id);
      updateRow(id);
    },
    reset() {
      pending.clear();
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
      updateRow(id);
    },
    official() {
      if (!page) return;
      return [...entries].filter(([, { agent, items }]) => items[0].enabled !== false
        && ["codex", "claude", "antigravity", "kimi-code"].includes(agent)).map(([id]) => id);
    },
  };
}
