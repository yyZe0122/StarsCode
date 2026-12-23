import { t } from "./i18n";
import { catalogSnapshot } from "./provider-catalog";
import { element } from "./turn";
import type { ModelSelection } from "./model-choice";
import type { Negotiated } from "./types";

export function promptDirectory(choose: (model: ModelSelection, revision?: string) => void) {
  const root = element("aside", "", "mp-directory");
  const search = element("input");
  search.type = "search";
  search.autocomplete = "off";
  search.placeholder = t("搜索连接或模型", "Find connection or model");
  search.setAttribute("aria-label", search.placeholder);
  const note = element("p", "", "setup-hint");
  note.setAttribute("role", "status");
  const list = element("div", "", "mp-list");
  root.append(search, note, list);
  const buttons = new Map<string, HTMLButtonElement>();
  let selected = "";
  let generation = 0;

  function select(ref: string) {
    buttons.get(selected)?.removeAttribute("aria-current");
    selected = ref;
    const button = buttons.get(ref);
    button?.setAttribute("aria-current", "true");
    if (button && !button.hidden) button.scrollIntoView({ block: "nearest" });
  }

  function filter() {
    const words = search.value.toLowerCase().trim().split(/\s+/);
    for (const button of buttons.values()) {
      button.hidden = !words.every(word => button.dataset.keywords!.includes(word));
    }
    list.querySelectorAll("section").forEach(group => { group.hidden = !group.querySelector("button:not([hidden])"); });
    if (buttons.size) note.textContent = !list.querySelector("section:not([hidden])") ? t("没有匹配项。", "No matches.")
      : list.querySelector("button:enabled") ? "" : t("连接均已停用。", "All connections are disabled.");
  }
  search.oninput = filter;
  root.onkeydown = event => {
    if (event.isComposing || event.keyCode === 229 || event.repeat) return;
    const visible = [...buttons.values()].filter(button => !button.hidden && !button.disabled);
    const index = visible.indexOf(event.target as HTMLButtonElement);
    const next = event.target === search ? event.key === "ArrowDown" || event.key === "Enter" ? 0 : -1
      : event.key === "ArrowDown" ? index + 1 : event.key === "ArrowUp" ? index - 1
      : event.key === "Home" ? 0 : event.key === "End" ? visible.length - 1 : -1;
    if (!visible[next]) return;
    event.preventDefault();
    visible[next].focus();
  };

  function clear() {
    generation++;
    buttons.clear();
    selected = search.value = note.textContent = "";
    list.replaceChildren();
  }

  async function load(ack: Negotiated, current: () => boolean) {
    const token = ++generation;
    const live = () => token === generation && current();
    note.textContent = t("正在读取模型目录…", "Loading models…");
    const saved = await catalogSnapshot("saved", live, undefined, true, ack).catch(() => undefined);
    if (!live()) return;
    buttons.clear();
    list.replaceChildren();
    if (!saved) {
      note.textContent = t("无法读取模型目录。可在“更多”中手填完整引用。", "Catalog unavailable. Enter a full reference under More.");
      return;
    }
    const groups = new Map<string, HTMLElement>();
    let first: ModelSelection | undefined;
    for (const item of saved.page.items) {
      const { provider_id: provider, model, driver, display_name: name } = item;
      if (!model || buttons.has(model)) continue;
      let group = groups.get(provider);
      if (!group) {
        group = element("section");
        const heading = element("h3", name && name !== provider ? name + " · " + provider : provider);
        heading.title = heading.textContent!;
        group.append(heading);
        groups.set(provider, group);
        list.append(group);
      }
      const selection = { model, driver, provider };
      const button = element("button", "", "quiet");
      button.append(element("bdi", model.slice(provider.length + 1)));
      button.title = model;
      button.dataset.keywords = [model, item.name, name, driver].join(" ").toLowerCase();
      button.disabled = item.enabled === false;
      if (button.disabled) button.append(element("small", t("连接已停用", "Connection disabled")));
      else if (model === saved.page.main) first = selection;
      else first ??= selection;
      if (item.name) button.append(element("small", item.name));
      button.onclick = () => { if (live() && button.isConnected) choose(selection, saved.revision); };
      buttons.set(model, button);
      group.append(button);
    }
    note.textContent = !buttons.size ? t("尚无已配置模型。请先在“模型与连接”中添加。",
      "No configured models. Add one under Models & connections.") : "";
    filter();
    select(selected);
    if (first) return { selection: first, revision: saved.revision };
  }
  return { root, load, clear, select };
}
