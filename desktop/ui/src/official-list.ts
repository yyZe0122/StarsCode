import { t } from "./i18n";
import { draftSection } from "./settings-draft";
import { editorFocus } from "./settings-focus";
import { effortLabel } from "./effort";
import { bindContextMenu, controlItem, copyModel } from "./context-menu";
import { element } from "./turn";
import type { Removal } from "./provider-editor";
import type { ConfigOperation, OfficialModel, ProviderView } from "./types";
import "./official-list.css";

// Both catalogs replace entire lists/maps. Compare against the last queued
// replacement, never a paged catalog or a mutable discovery result.
export function modelCatalog(provider: ProviderView, custom: HTMLInputElement, render: () => void) {
  const saved = [...(provider.model_ids ?? [])];
  const checked = new Set(saved);
  const original = new Map(Object.entries(provider.model_efforts ?? {}));
  const efforts = new Map(original);
  const supported = new Map(Object.entries(provider.supported_efforts ?? {}));
  draftSection(custom, "catalog", () => JSON.stringify([[...checked], [...efforts], custom.value]), value => {
    const [ids, levels, manual] = JSON.parse(value);
    checked.clear();
    efforts.clear();
    for (const id of ids) checked.add(id);
    for (const [id, level] of levels) efforts.set(id, level);
    custom.value = manual;
    render();
  }, false);

  function removal(ops: ConfigOperation[]): Removal | undefined {
    const op = ops[0];
    if (op.op !== "put_provider") return;
    const { model_ids, model_efforts } = op.fields;
    const removed = model_ids ? saved.filter(id => !model_ids.includes(id)) : [];
    const cleared = model_efforts ? [...original.keys()].filter(id => !Object.hasOwn(model_efforts, id)) : [];
    if (!removed.length && !cleared.length) return;
    const restoreFocus = editorFocus(document.activeElement);
    const detail = (title: string, ids: string[]) => ids.length ? [title, ...ids.map(id => provider.id + "/" + id)] : [];
    return {
      title: removed.length ? t("确认从目录移除模型", "Confirm model removal") : t("确认清除自定义推理强度", "Confirm clearing custom reasoning effort"),
      detail: [...detail(t("移出目录，保留用途绑定", "Remove from catalog and keep assignments"), removed),
        ...detail(t("清除自定义推理强度", "Clear custom reasoning effort"), cleared)].join("\n"),
      cancel() {
        for (const id of removed) checked.add(id);
        for (const id of cleared) if (!efforts.has(id)) efforts.set(id, original.get(id)!);
        render();
        restoreFocus?.();
      },
    };
  }

  function stage(ops: ConfigOperation[]) {
    const op = ops[0];
    if (op.op !== "put_provider") return;
    const { model_ids, model_efforts, supported_efforts } = op.fields;
    let refresh = false;
    if (model_ids) {
      saved.splice(0, saved.length, ...model_ids);
      for (const id of supported.keys()) if (!saved.includes(id)) supported.delete(id);
      for (const id of efforts.keys()) if (!saved.includes(id)) {
        efforts.delete(id);
        refresh = true;
      }
    }
    if (model_efforts) {
      original.clear();
      for (const [id, level] of Object.entries(model_efforts)) original.set(id, level);
    }
    if (supported_efforts) {
      supported.clear();
      for (const [id, levels] of Object.entries(supported_efforts)) supported.set(id, levels);
    }
    if (custom.value && saved.includes(custom.value)) {
      checked.add(custom.value);
      custom.defaultValue = custom.value = "";
      refresh = true;
    }
    if (refresh) render();
  }
  return { saved, checked, original, efforts, supported, removal, stage };
}

export function tableHead(effort = true) {
  const head = element("div", "", "sc-table-row sc-table-head");
  head.setAttribute("aria-hidden", "true");
  head.append(element("span", t("模型 ID", "Model ID")), element("span", t("来源", "Source")));
  if (effort) head.append(element("span", t("强度", "Effort")));
  head.append(element("span", t("操作", "Actions")));
  return head;
}

export function catalogTools(http: boolean, state = { query: "", filter: "all" }) {
  const tools = element("div", "", "line catalog-tools");
  const search = element("input");
  search.type = "search";
  search.placeholder = http ? t("搜索或手填模型 ID", "Search or enter a model ID") : t("搜索模型 ID 或名称", "Search by model ID or name");
  search.setAttribute("aria-label", search.placeholder);
  search.autocomplete = "off";
  search.spellcheck = false;
  const filter = element("select");
  filter.setAttribute("aria-label", t("筛选模型", "Filter models"));
  filter.add(new Option(t("全部模型", "All models"), "all"));
  filter.add(new Option(t("已添加", "Added"), "added"));
  filter.add(new Option(t("已绑定", "Assigned"), "bound"));
  filter.add(http ? new Option(t("账号发现", "Account models"), "remote") : new Option(t("程序发现", "Reported"), "reported"));
  filter.add(new Option(t("离线建议", "Offline"), "offline"));
  search.value = state.query;
  filter.value = state.filter;
  tools.append(search, filter);
  for (const type of ["compositionstart", "compositionend", "change"]) tools.addEventListener(type, event => event.stopPropagation());
  tools.addEventListener("input", event => {
    event.stopPropagation();
    state.query = search.value;
    state.filter = filter.value;
  });
  return { tools, search, filter };
}

const catalogHint = t("可多选。选中模型可加入目录，取消选择可移出目录。",
  "Select one or more models to add to the catalog. Deselect to remove them.");

export function catalogTable(state?: { query: string; filter: string }) {
  const root = element("div", "", "sc-table official-table");
  const list = element("div");
  const { tools, search, filter } = catalogTools(false, state);
  tools.append(element("small", catalogHint));
  const empty = element("p", t("没有匹配的模型。", "No matching models."), "setup-hint");
  root.append(tools, tableHead(), list, empty);
  function apply() {
    const query = search.value.trim().toLowerCase();
    const focused = document.activeElement;
    let count = 0;
    list.querySelectorAll<HTMLElement>(".sc-table-row").forEach(row => {
      const match = filter.value === "all" || (filter.value === "added" ? row.querySelector("input")!.checked
        : filter.value === "bound" ? row.dataset.bound === "true" : row.dataset.source === filter.value);
      row.hidden = !match || !row.querySelector("bdi")!.textContent!.toLowerCase().includes(query);
      if (!row.hidden) count++;
      else if (row.contains(focused)) filter.focus();
    });
    list.querySelectorAll("details").forEach(group => {
      group.hidden = !group.querySelector(".sc-table-row:not([hidden])");
      if (!group.hidden && (query || filter.value !== "all")) group.open = true;
    });
    empty.hidden = count > 0;
  }
  tools.oninput = apply;
  return { root, apply, replace(rows: HTMLElement[]) { list.replaceChildren(...rows); apply(); },
    reset() { search.value = ""; filter.value = "all"; apply(); } };
}

export function catalogRole(row: HTMLElement, role: string) {
  row.dataset.bound = String(!!role);
  const name = row.querySelector("bdi")!;
  name.querySelector(".assignment")?.remove();
  if (role) name.append(element("small", role, "assignment"));
}

export function catalogRow(model: OfficialModel, toggle: HTMLInputElement, source: string, role: string,
  kind: "saved" | "reported" | "offline" | "draft", ref: string | (() => string), makeMain?: () => void,
  action = t("设为主模型", "Set as main")) {
  const row = element("div", "", "sc-table-row");
  row.dataset.source = kind;
  const name = element("bdi", model.id);
  if (model.name && model.name !== model.id) name.append(element("small", model.name));
  const badge = element("span", source, "sc-badge");
  if (kind === "reported") badge.dataset.tone = "running";
  if (kind === "saved") badge.dataset.tone = "ok";
  const actions = element("div", "", "catalog-actions");
  const label = element("label", "", "official-choice");
  toggle.classList.add("catalog-toggle");
  toggle.title = catalogHint;
  toggle.setAttribute("aria-label", t("加入模型目录 · ", "Include in catalog · ") + model.id);
  toggle.onclick = event => { if (event.detail > 1) event.preventDefault(); };
  label.append(toggle);
  if (makeMain) {
    const main = element("button", action, "quiet");
    main.setAttribute("aria-label", main.textContent + " · " + model.id);
    main.type = "button";
    main.onclick = event => { if (event.detail <= 1 && main.isConnected) makeMain(); };
    actions.append(main);
  }
  actions.append(label);
  row.append(name, badge, element("span", "—", "catalog-effort"), actions);
  catalogRole(row, role);
  bindContextMenu(row, () => {
    const items = [copyModel(typeof ref === "function" ? ref() : ref)];
    const main = actions.querySelector("button");
    const effort = row.querySelector("select");
    if (main && !main.hidden) items.push(controlItem(main));
    if (effort && !effort.matches(":disabled")) items.push({
      label: t("选择推理强度", "Choose reasoning effort"),
      run(event) {
        if (effort.matches(":disabled")) return;
        effort.focus();
        if (event.isTrusted) effort.showPicker?.();
      },
    });
    return { items, current: () => row.querySelector("select") === effort };
  });
  return row;
}

// Group only variants identified by both the CLI label and the raw slug.
// The entries inside the fold always retain their exact, selectable IDs.
function variant(model: OfficialModel) {
  const match = /^(.+) \((none|minimal|low|medium|high|xhigh|max|ultra|persistent)\)$/i.exec(model.name ?? "");
  if (!match || /orchestrator/i.test(match[1]) || !model.id.endsWith("-" + match[2].toLowerCase())) return;
  const base = model.id.slice(0, -match[2].length - 1);
  if (base && !/orchestrator/i.test(base)) return { key: base + "\n" + match[1], title: match[1] };
}

function fold(title: string) {
  const group = element("details", "", "official-fold");
  group.append(element("summary", title));
  return group;
}

interface OfficialList {
  driver: string;
  models: Iterable<OfficialModel>;
  row(model: OfficialModel): HTMLElement | undefined;
  efforts: ReadonlyMap<string, string>;
  change?(id: string, effort: string): void;
}

export function officialRows({ driver, models, row, efforts, change }: OfficialList) {
  const visible: HTMLElement[] = [];
  const hidden: HTMLElement[] = [];
  const groups = new Map<string, HTMLDetailsElement>();
  let hiddenCount = 0;
  for (const model of models) {
    const item = row(model);
    if (!item) continue;
    const rows = model.hidden ? hidden : visible;
    if (model.hidden) hiddenCount++;
    const group = driver === "antigravity" && variant(model);
    if (group) {
      const key = Number(!!model.hidden) + group.key;
      let details = groups.get(key);
      if (!details) {
        details = fold(group.title + t(" · 推理强度", " · Reasoning effort"));
        groups.set(key, details);
        rows.push(details);
      }
      if (item.classList.contains("sc-table-row")) item.children[2].textContent = model.id.slice(model.id.lastIndexOf("-") + 1);
      details.append(item);
      continue;
    }
    const selected = efforts.get(model.id);
    if ((driver !== "codex" && driver !== "claude" && driver !== "acp") || (!model.efforts?.length && !selected)) {
      rows.push(item);
      continue;
    }
    const card = element("div", "", "official-card");
    const details = fold("");
    const title = details.querySelector("summary")!;
    const options = model.efforts ?? [];
    const label = (value: string) => options.includes(value) ? effortLabel(driver, value, model.default_effort)
      : value + t(" · 未核实", " · Unverified");
    const caption = (value: string) => {
      title.textContent = t("推理强度 · ", "Reasoning effort · ") + (value ? label(value) : t("沿用官方设置", "Use program default"));
    };
    caption(selected ?? "");
    if (change) {
      const control = element("select");
      control.setAttribute("aria-label", model.id + t(" 推理强度", " reasoning effort"));
      const table = item.classList.contains("sc-table-row");
      control.add(new Option(table ? t("默认", "Default") : t("沿用官方设置", "Use program default"), ""));
      for (const value of options) {
        control.add(new Option(label(value), value));
      }
      if (selected && !options.includes(selected)) {
        const saved = new Option(label(selected), selected);
        saved.disabled = true;
        control.add(saved);
      }
      control.value = selected ?? "";
      control.oninput = () => {
        caption(control.value);
        change(model.id, control.value);
      };
      if (table) {
        control.className = "catalog-effort sc-data";
        control.title = title.textContent!;
        control.addEventListener("change", () => { control.title = title.textContent!; });
        item.children[2].replaceWith(control);
        rows.push(item);
        continue;
      }
      details.append(control);
    } else {
      const values = options.map(label);
      details.append(element("p", [...values, t("在设置中复用连接可调整", "Adjust by reusing the connection in settings")].join(" · ")));
    }
    card.append(item, details);
    rows.push(card);
  }
  if (hidden.length) {
    const details = fold(t("隐藏模型 · ", "Hidden models · ") + hiddenCount);
    details.append(...hidden);
    visible.push(details);
  }
  return visible;
}

export function modelLabel(model: OfficialModel, toggle: HTMLInputElement, source: string) {
  const label = element("label", "", "official-choice");
  const name = element("bdi", model.id);
  if (model.name && model.name !== model.id) name.append(element("small", model.name));
  label.append(toggle, name, element("span", source));
  return label;
}
