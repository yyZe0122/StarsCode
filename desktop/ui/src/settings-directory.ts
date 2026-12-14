import { config_catalog } from "./bridge";
import { invalid } from "./first-setup";
import { element } from "./turn";
import type { BridgeError, CatalogItem, ConfigGetParams, ConfigView } from "./types";

export function createSettingsDirectory(root: HTMLFieldSetElement, open: (params: ConfigGetParams, create: boolean) => void,
  addModel: () => void, setMain: (model: string) => void) {
  const lookup = element("div", "", "line");
  const id = element("input");
  id.autocomplete = "off";
  id.spellcheck = false;
  id.setAttribute("aria-label", "实例 ID 或完整模型引用");
  const go = element("button");
  const add = element("button", "添加模型", "primary");
  add.onclick = event => {
    if (event.detail <= 1 && !root.disabled && current !== "readonly" && current?.state === "editable") addModel();
  };
  lookup.append(id, go, add);
  const status = element("p", "", "setup-hint");
  status.setAttribute("role", "status");
  const list = element("ul");
  const nav = element("div", "", "line");
  const previous = element("button", "上一页", "quiet");
  const next = element("button", "下一页", "quiet");
  nav.append(previous, next);
  root.append(element("legend", "已添加的连接与模型"), lookup, status, list, nav);

  let current: ConfigView | "readonly" | undefined;
  let generation = 0;
  let items: CatalogItem[] = [];
  let main = "";
  let bindings = new Set<string>();
  let page = 0;
  const cursors: (string | undefined)[] = [undefined];

  function lookupId() {
    if (!current || root.disabled || current === "readonly") return;
    const slash = id.value.indexOf("/");
    const provider_id = slash < 0 ? id.value : id.value.slice(0, slash);
    if (!provider_id || provider_id.trim() !== provider_id || /\p{Cc}/u.test(id.value)) {
      return invalid(id, "请填写实例 ID 或完整模型引用，不含控制字符或首尾空格。");
    }
    const model_key = id.value.slice(slash + 1);
    if (slash >= 0 && (!model_key || model_key.trim() !== model_key)) {
      return invalid(id, "请在 / 后填写模型键，可含斜线，如 router/vendor/model。");
    }
    open(slash < 0 ? { provider_id } : { provider_id, model_key }, current.state === "editable");
  }
  go.onclick = lookupId;
  id.onkeydown = (event) => {
    if (event.key === "Enter" && !event.isComposing && !event.repeat) lookupId();
  };

  // A provider may span pages. The catalog also includes bound references
  // without a model entry. Only config_get identifies an existing model.
  function filter() {
    const query = id.value.toLowerCase();
    const readOnly = current === "readonly";
    const rows = new Map<string, HTMLLIElement>();
    for (const item of items) {
      const { provider_id, driver, model, name } = item;
      if (![provider_id, driver, model, name]
        .some((text) => text?.toLowerCase().includes(query))) continue;
      let row = rows.get(provider_id);
      if (!row) {
        row = element("li");
        const button = element("button", "", "quiet");
        const source = driver === "native" ? "API 直连" : "官方程序 · " + driver;
        button.append(element("bdi", provider_id), element("span", source + (readOnly ? "" : " · 复用连接")));
        button.disabled = readOnly;
        button.onclick = () => open({ provider_id }, false);
        row.append(button);
        rows.set(provider_id, row);
      }
      if (!model?.startsWith(provider_id + "/")) continue;
      const model_key = model.slice(provider_id.length + 1);
      if (!model_key) continue;
      const line = element("div", "", "directory-entry");
      const edit = element("button", "", "quiet directory-model");
      const label = model === main ? "默认主模型" : bindings.has(model) ? "已绑定"
        : driver === "native" && item.manual ? "透传" : "已添加";
      edit.disabled = readOnly;
      edit.append(element("bdi", model), element("span", [name, label].filter(Boolean).join(" · ")));
      edit.onclick = () => driver !== "native" ? open({ provider_id }, false) : open({ provider_id, model_key }, item.manual);
      line.append(edit);
      if (model !== main && !readOnly) {
        const choose = element("button", "设为默认", "quiet default-model");
        choose.setAttribute("aria-label", "设为默认主模型 · " + model);
        choose.onclick = event => {
          if (event.detail <= 1 && list.contains(choose) && !root.disabled) setMain(model);
        };
        line.append(choose);
      }
      row.append(line);
    }
    list.replaceChildren(...rows.values());
    list.scrollTop = 0;
    status.textContent = `第 ${page + 1} 页 · ${rows.size ? rows.size + " 个连接" : "本页无匹配项"}。`
      + (readOnly ? "当前仅可查看。" : "选择连接可管理账号和模型。临时选用请回到对话。");
  }
  id.oninput = () => {
    id.setCustomValidity("");
    if (items.length) filter();
  };

  async function load(index: number, restarted = false): Promise<void> {
    if (!current) return;
    const token = ++generation;
    if (nav.contains(document.activeElement)) id.focus();
    const cursor = cursors[index];
    items = [];
    list.replaceChildren();
    nav.hidden = true;
    status.textContent = restarted ? "目录已变化，正在重读首页…" : "正在读取已保存的目录…";
    try {
      const result = await config_catalog({ params: cursor === undefined ? { view: "saved" } : { view: "saved", cursor } });
      if (token !== generation) return;
      if (result.view !== "saved" || result.basis !== "saved") throw new Error();
      page = index;
      cursors.length = page + 1;
      if (result.next_cursor) cursors.push(result.next_cursor);
      main = result.main;
      bindings = new Set(Object.values(result.models ?? {}));
      items = result.items;
      filter();
      previous.disabled = !page;
      next.disabled = !result.next_cursor;
      nav.hidden = !page && !result.next_cursor;
    } catch (error) {
      if (token !== generation) return;
      if (!restarted && (error as BridgeError)?.code === "config_conflict") return load(0, true);
      status.textContent = current === "readonly" ? "目录读取失败，请重新打开。"
        : "目录读取失败，请刷新或手填实例 ID 或完整模型引用。";
    }
  }
  previous.onclick = () => void load(page - 1);
  next.onclick = () => void load(page + 1);

  return (view: ConfigView | "readonly" | undefined, catalog: boolean) => {
    if (current === view) return;
    generation++;
    current = view;
    root.hidden = !view;
    items = [];
    list.replaceChildren();
    nav.hidden = true;
    cursors.length = 1;
    if (!view) return;
    go.hidden = false;
    if (view === "readonly") {
      go.hidden = add.hidden = true;
      id.placeholder = "搜索本页连接或模型";
      void load(0);
      return;
    }
    const editable = view.state === "editable";
    add.hidden = !editable;
    go.textContent = editable ? "打开或新建" : "打开";
    id.placeholder = (catalog && editable ? "搜索本页，或填" : "输入") + "实例 ID 或 ID/模型键";
    if (editable && catalog) void load(0);
    else status.textContent = editable ? "本次连接没有目录权限，可手填实例 ID 或完整引用，如 router/vendor/model。" : "仅能修复可定位的已存实例和模型。";
  };
}
