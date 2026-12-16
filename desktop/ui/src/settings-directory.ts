import { t } from "./i18n";
import { agentNames, driverAgent, markModel } from "./agent-mark";
import { readCatalog } from "./model-candidates";
import { invalid } from "./first-setup";
import { element } from "./turn";
import type { CatalogItem, ConfigGetParams, ConfigView } from "./types";

export function createSettingsDirectory(root: HTMLFieldSetElement, open: (params: ConfigGetParams, create: boolean) => void,
  addModel: () => void, setMain: (model: string) => void) {
  const lookup = element("div", "", "line");
  const search = element("input");
  search.type = "search";
  search.autocomplete = "off";
  search.placeholder = t("搜索全部连接、后端或模型", "Search all connections, drivers or models");
  search.setAttribute("aria-label", search.placeholder);
  const manual = element("details");
  const controls = element("div", "", "line");
  const id = element("input");
  id.autocomplete = "off";
  id.spellcheck = false;
  id.setAttribute("aria-label", t("实例 ID 或完整模型引用", "Instance ID or full model reference"));
  const go = element("button");
  const add = element("button", t("添加模型", "Add model"), "primary");
  add.onclick = event => {
    if (event.detail <= 1 && !root.disabled && current !== "readonly" && current?.state === "editable") addModel();
  };
  id.placeholder = t("实例 ID 或 ID/模型键", "Instance ID or ID/model key");
  controls.append(id, go);
  manual.append(element("summary", t("高级 · 按 ID 或引用打开", "Advanced · Open by ID or reference")), controls);
  lookup.append(search, add);
  const status = element("p", "", "setup-hint");
  status.setAttribute("role", "status");
  const list = element("ul");
  root.append(element("legend", t("已添加的连接与模型", "Saved connections and models")), lookup, status, list, manual);

  let current: ConfigView | "readonly" | undefined;
  let generation = 0;
  let items: CatalogItem[] = [];
  let main = "";
  let bindings = new Set<string>();

  function lookupId() {
    if (!current || root.disabled || current === "readonly") return;
    const slash = id.value.indexOf("/");
    const provider_id = slash < 0 ? id.value : id.value.slice(0, slash);
    if (!provider_id || provider_id.trim() !== provider_id || /\p{Cc}/u.test(id.value)) {
      return invalid(id, t("请填写实例 ID 或完整模型引用，不含控制字符或首尾空格。",
        "Enter an instance ID or full model reference without control characters or surrounding spaces."));
    }
    const model_key = id.value.slice(slash + 1);
    if (slash >= 0 && (!model_key || model_key.trim() !== model_key)) {
      return invalid(id, t("请在 / 后填写模型键，可含斜线，如 router/vendor/model。",
        "Add a model key after /. It may include slashes, e.g. router/vendor/model."));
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
    const query = search.value.toLowerCase();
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
        const agent = driverAgent(driver);
        markModel(button, agent);
        const source = driver === "native" ? t("API 直连", "Direct API")
          : driver === "acp" ? "ACP" : agent === "unknown" ? driver : agentNames[agent];
        const action = readOnly ? "" : driver === "native" ? t(" · 复用连接", " · Reuse connection")
          : t(" · 复用连接与查看能力", " · Reuse and view capabilities");
        button.append(element("bdi", provider_id), element("span", source + action));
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
      const label = model === main ? t("默认主模型", "Default main model") : bindings.has(model) ? t("已绑定", "Assigned")
        : driver === "native" && item.manual ? t("透传", "Pass-through") : t("已添加", "Saved");
      edit.disabled = readOnly;
      edit.append(element("bdi", model), element("span", [name, label].filter(Boolean).join(" · ")));
      edit.onclick = () => driver !== "native" ? open({ provider_id }, false) : open({ provider_id, model_key }, item.manual);
      line.append(edit);
      if (model !== main && !readOnly) {
        const choose = element("button", t("设为默认", "Set as default"), "quiet default-model");
        choose.setAttribute("aria-label", t("设为默认主模型 · ", "Set as default main model · ") + model);
        choose.onclick = event => {
          if (event.detail <= 1 && list.contains(choose) && !root.disabled) setMain(model);
        };
        line.append(choose);
      }
      row.append(line);
    }
    list.replaceChildren(...rows.values());
    list.scrollTop = 0;
    status.textContent = !items.length ? t("尚无已保存的连接。", "No saved connections yet.")
      : !rows.size ? t("没有匹配项。", "No matches.")
      : readOnly ? t("当前仅可查看。", "View only.") : t("选择连接，再选择或新增模型。", "Choose a connection, then select or add a model.");
  }
  id.oninput = () => id.setCustomValidity("");
  search.oninput = () => { if (items.length) filter(); };

  async function load() {
    if (!current) return;
    const token = ++generation;
    status.textContent = t("正在读取已保存的目录…", "Loading saved catalog…");
    try {
      const result = await readCatalog("saved", () => token === generation, pages => {
        status.textContent = t(`已读 ${pages} 页，正在继续…`, `Read ${pages} pages, still loading…`);
      });
      if (!result || token !== generation) return;
      main = result.main;
      bindings = new Set(Object.values(result.models ?? {}));
      items = result.items;
      filter();
    } catch {
      if (token !== generation) return;
      manual.open = !manual.hidden;
      status.textContent = current === "readonly" ? t("目录读取失败，请重新打开。", "Couldn’t load the catalog. Reopen it.")
        : t("目录读取失败，请刷新或手填实例 ID 或完整模型引用。",
          "Couldn’t load the catalog. Refresh or enter an instance ID or full model reference.");
    }
  }

  return (view: ConfigView | "readonly" | undefined, catalog: boolean, suspend = false) => {
    // Retain the filtered list and its exact focus target while editing the
    // same revision. A new connection explicitly clears the directory.
    if (suspend) {
      root.hidden = true;
      return;
    }
    if (root.hidden && current && current !== "readonly" && view && view !== "readonly"
      && current.saved_revision === view.saved_revision && current.state === view.state) {
      root.hidden = false;
      current = view;
      return;
    }
    if (current === view) return;
    generation++;
    current = view;
    root.hidden = !view;
    items = [];
    list.replaceChildren();
    if (!view) return;
    search.value = id.value = "";
    manual.hidden = view === "readonly";
    manual.open = search.hidden = !catalog || view !== "readonly" && view.state !== "editable";
    if (view === "readonly") {
      add.hidden = true;
      void load();
      return;
    }
    const editable = view.state === "editable";
    add.hidden = !editable;
    go.textContent = editable ? t("打开或新建", "Open or create") : t("打开", "Open");
    if (editable && catalog) void load();
    else status.textContent = editable ? t("本次连接没有目录权限，可手填实例 ID 或完整引用，如 router/vendor/model。",
      "No catalog access on this connection. Enter an instance ID or full reference, e.g. router/vendor/model.") : t("仅能修复可定位的已存实例和模型。",
      "Only saved instances and models that can be located can be repaired.");
  };
}
