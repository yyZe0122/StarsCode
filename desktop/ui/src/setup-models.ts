import { supportsMethod } from "./protocol-helpers";
import { t, locale } from "./i18n";
import { iconButton } from "./star-icons";
import { credentialFailure, inspectionFailure, failureSlot, focusRepairField } from "./failure";
import { inspectionSlot } from "./discovery-cache";
import { createChoice, type ChoiceItem } from "./choice";
import { loadChoices, type SavedSource } from "./settings-choices";
import { preset_models_discover } from "./bridge";
import { invalid, officialModelError } from "./first-setup";
import { localModels, officialProducts, presets, type OfficialProduct } from "./model-presets";
import { catalogRole, catalogRow, catalogTable, officialRows } from "./official-list";
import { checking, failed, offline, type ProviderConsole } from "./provider-console";
import { discoverySummary, inspectionProblem } from "./provider-inspection";
import { draftSection } from "./settings-draft";
import { element } from "./turn";
import type { Negotiated, OfficialDriver, OfficialModel, PresetId } from "./types";

export function validSecret(value: string) {
  return value !== "" && value.trim() === value && !/[\p{Cc}\u2028\u2029]/u.test(value)
    && !/^\{(?:file|env):.*\}$/.test(value);
}

export function setupModels(
  form: HTMLFormElement, connection: () => Negotiated | undefined, changed: () => void, sourceOf: SavedSource,
  selecting: () => boolean, statusCell: ProviderConsole["status"],
) {
  const password = form.querySelector<HTMLInputElement>("#setup-password")!;
  const choices = form.querySelector<HTMLSelectElement>("#setup-models")!;
  const manual = new Option(t("手动输入…", "Enter manually…"), "");
  const field = form.querySelector<HTMLInputElement>("#setup-model")!;
  const list = form.querySelector<HTMLElement>("#setup-live-models")!;
  const provider = form.querySelector<HTMLInputElement>("#setup-id")!;
  const main = form.querySelector<HTMLInputElement>("#setup-main")!;
  const mainLabel = main.closest("label")!;
  const fields = form.querySelector<HTMLElement>("#setup-model-fields")!;
  const table = catalogTable();
  list.append(table.root);
  const add = element("button", t("加入目录", "Include model"), "quiet");
  add.type = "button";
  const manualRow = element("div", "", "line setup-manual-row");
  field.closest("label")!.before(manualRow);
  manualRow.append(field.closest("label")!, add);
  const title = form.querySelector<HTMLElement>("#setup-manual-title")!;
  const help = element("span", "?", "setting-help");
  help.tabIndex = 0;
  help.title = t("可多选，最多 128 项。手填时每次一个 ID。离线建议不代表账号权限。",
    "Select up to 128 models or enter IDs one at a time. Offline suggestions don’t guarantee access.");
  help.setAttribute("aria-label", help.title);
  const hint = form.querySelector<HTMLElement>("#setup-source")!;
  const status = form.querySelector<HTMLElement>("#setup-discovery")!;
  const problem = failureSlot(f => credentialFailure(f)
    ? { label: t("定位凭据", "Locate credentials"), run: () => focusRepairField(password) } : "diagnostics");
  status.after(problem.host);
  const retry = form.querySelector<HTMLButtonElement>("#setup-retry")!;
  const cancel = form.querySelector<HTMLButtonElement>("#setup-cancel")!;
  let product: PresetId | OfficialProduct | undefined;
  let driver: OfficialDriver | undefined;
  let preset: PresetId | undefined;
  let pending: AbortController | undefined;
  let attempted = false;

  const checked = new Set<string>();
  const efforts = new Map<string, string>();
  const entries = new Map<string, HTMLInputElement>();
  let reported: OfficialModel[] = [];
  let target = "";
  const ids = () => field.value ? [...checked, field.value] : [...checked];
  const bound = () => mainLabel.hidden || main.checked;
  const manualEntry = () => !list.hidden || choices.selectedOptions[0] === manual;
  let saved: ChoiceItem[] = [];
  const reuse = createChoice({
    label: t("复用已有模型名", "Reuse a saved model name"),
    value: () => "", items: () => saved, modelMenu: true,
    current: () => !!connection() && !!sourceOf(),
    onOpen(panel) {
      const source = sourceOf();
      if (!source) return;
      void loadChoices(panel, async () => {
        const page = await source.read();
        if (!panel.current()) return;
        const driver = product === "kimi-code" ? "acp" : product && Object.hasOwn(officialProducts, product) ? product : "native";
        saved = page.items.flatMap(item => {
          if (item.driver !== driver || !item.model) return [];
          const value = item.model.slice(item.provider_id.length + 1);
          return [{ value, label: value, detail: item.provider_id }];
        });
      });
    },
    onPick(value) {
      if (list.hidden) manual.selected = true;
      field.value = value;
      sync();
      field.dispatchEvent(new Event("input", { bubbles: true }));
    },
  });
  manualRow.append(reuse.root);
  function sync() {
    field.closest("label")!.hidden = !manualEntry();
    manualRow.hidden = !manualEntry() && reuse.root.hidden;
    if (!list.hidden) updateSelection();
    choices.setCustomValidity("");
    changed();
  }
  choices.onchange = () => {
    sync();
    if (manualEntry()) field.focus();
  };
  field.oninput = () => { if (!list.hidden) updateSelection(); };
  main.oninput = () => { if (!list.hidden) updateSelection(); };

  // The report owns available options only. Selection order and the explicit
  // target belong to the draft, even when a filter or a refresh hides a row.
  function updateSelection() {
    if (!checked.has(target)) target = checked.values().next().value ?? field.value;
    const role = [bound() && t("主模型", "Main model"), selecting() && t("创建后选用", "Use after creation")].filter(Boolean).join(" · ");
    add.disabled = !field.value;
    for (const [id, box] of entries) {
      const row = box.closest<HTMLElement>(".sc-table-row")!;
      const active = id === target && box.checked && !!role;
      const action = row.querySelector("button")!;
      action.hidden = !box.checked;
      action.disabled = active;
      action.setAttribute("aria-pressed", String(active));
      if (row.dataset.bound !== String(active) || active) catalogRole(row, active ? role : "");
    }
    table.apply();
  }

  function check(id: string) {
    checked.add(id);
    if (id === field.value) field.value = "";
    entries.get(id)!.checked = true;
    updateSelection();
  }

  function official(models: OfficialModel[]) {
    if (list.hidden || !product) return;
    reported = models;
    const found = new Map(models.map(model => [model.id, model]));
    const local = localModels(product);
    const keys = new Set([...found.keys(), ...checked, ...local]);
    const focused = document.activeElement;
    const previous = [...entries].find(([, box]) => box.closest(".sc-table-row")!.contains(focused))?.[0];
    entries.clear();
    table.replace(officialRows({
      driver: product, models: Array.from(keys, id => found.get(id) ?? { id }), efforts,
      row(model) {
        const { id } = model;
        const box = element("input");
        box.type = "checkbox";
        box.value = id;
        box.checked = checked.has(id);
        entries.set(id, box);
        box.oninput = () => {
          if (box.checked) return check(id);
          checked.delete(id);
          if (efforts.delete(id)) {
            const effort = box.closest(".sc-table-row")!.querySelector("select")!;
            effort.value = "";
            effort.title = t("沿用官方设置", "Use program default");
          }
          updateSelection();
        };
        const kind = found.has(id) ? "reported" : local.includes(id) ? "offline" : "draft";
        const source = kind === "reported" ? t("官方发现", "Reported") : kind === "offline" ? t("离线建议", "Offline") : t("草稿", "Draft");
        const use = selecting();
        const action = iconButton(element("button", "", use ? "quiet" : "quiet default-model"), use ? "check" : "star",
          (use ? t("创建后选用 · ", "Use after creation · ") : t("设为默认主模型 · ", "Set as default main model · ")) + id);
        action.type = "button";
        action.onclick = event => {
          if (event.detail > 1 || !action.isConnected || !checked.has(id)) return;
          if (!use && !bound()) main.checked = true;
          target = id;
          updateSelection();
          fields.dispatchEvent(new Event("input", { bubbles: true }));
          box.focus({ preventScroll: true });
        };
        return catalogRow(model, box, source, "", kind, () => provider.value.trim() + "/" + id, [action]);
      },
      change(id, effort) {
        if (effort) efforts.set(id, effort);
        else efforts.delete(id);
        check(id);
      },
    }));
    updateSelection();
    list.querySelectorAll("details").forEach(fold => { if (fold.querySelector("input:checked")) fold.open = true; });
    if (previous) {
      const box = entries.get(previous);
      const row = box?.closest(".sc-table-row");
      const control = focused instanceof HTMLSelectElement ? row?.querySelector("select") : box;
      if (control && !control.closest("[hidden]")) control.focus({ preventScroll: true });
      else if (!list.closest("[hidden]")) field.focus({ preventScroll: true });
    }
  }

  function include() {
    if (!driver || list.hidden) return;
    const error = officialModelError(driver, field.value);
    if (error) return invalid(field, error);
    if (checked.has(field.value)) return invalid(field, duplicate);
    if (checked.size >= 128) return invalid(field, limit);
    checked.add(field.value);
    field.value = "";
    official(reported);
    field.dispatchEvent(new Event("input", { bubbles: true }));
    field.focus();
  }
  const duplicate = t("此模型已选中，无需重复添加。", "This model is already selected.");
  const limit = t("每个官方实例最多可添加 128 项，请先移出部分模型。", "Each official instance can have up to 128 models. Remove some first.");
  add.onclick = event => { if (event.detail <= 1) include(); };
  field.onkeydown = event => {
    if (list.hidden || event.key !== "Enter" || event.isComposing || event.keyCode === 229 || event.repeat) return;
    event.preventDefault();
    include();
  };

  function rowInput(id: string) {
    const box = entries.get(id);
    if (!box || !box.checked) return field;
    if (box.closest("[hidden]")) table.reset();
    return box.closest(".sc-table-row")!.querySelector("select") ?? box;
  }

  function validCatalog() {
    if (!driver) return false;
    const selected = ids();
    if (checked.has(field.value)) return invalid(field, duplicate);
    if (selected.length > 128) return invalid(rowInput(selected[128]), limit);
    for (const id of selected) {
      const error = officialModelError(driver, id);
      if (error) return invalid(rowInput(id), error);
    }
    return true;
  }

  draftSection(fields, "model", () => JSON.stringify([manualEntry() ? field.value : choices.value,
    efforts.get(field.value), [...checked], target, [...efforts].filter(([id]) => checked.has(id))]), data => {
    const [value, preference, selected = [], use = "", levels = []] = JSON.parse(data);
    if (list.hidden) manual.selected = true;
    field.value = value;
    target = use;
    checked.clear();
    efforts.clear();
    for (const id of selected) checked.add(id);
    for (const [id, effort] of levels) efforts.set(id, effort);
    if (preference && !checked.has(value)) {
      checked.add(value);
      efforts.set(value, preference);
      field.value = "";
    }
    official([]);
    sync();
  }, false);

  function populate(ids: readonly string[], reset = false) {
    if (!list.hidden) return;
    const previous = reset ? "" : choices.value;
    const handwritten = !reset && manualEntry();
    const local = product ? localModels(product) : [];
    choices.replaceChildren(new Option(t("请选择模型", "Select a model"), ""));
    function group(title: string, values: readonly string[]) {
      if (!values.length) return;
      const node = element("optgroup");
      node.label = title;
      for (const id of values) node.append(new Option(id, id));
      choices.append(node);
    }
    group(t("账号发现", "Found for account"), ids);
    group(t("离线建议 · 内置目录", "Offline suggestions · Built-in catalog"), local.filter(id => !ids.includes(id)));
    choices.add(manual);
    choices.value = previous;
    if (handwritten || choices.selectedIndex < 0 || choices.length === 2) {
      if (previous) field.value = previous;
      manual.selected = true;
    }
    hint.textContent = local.length ? t("列表不保证账号权限、模型能力或限额。",
      "The list doesn’t guarantee account access, model capabilities or limits.") : "";
    sync();
  }

  function invalidate() {
    pending?.abort();
    pending = undefined;
    attempted = false;
    retry.hidden = cancel.hidden = true;
    status.textContent = "";
    problem.show();
    status.classList.remove("warning");
    password.setCustomValidity("");
    if (list.hidden) statusCell("models", offline);
  }

  function reset(next: PresetId | OfficialProduct | undefined, automatic: PresetId | undefined, officialDriver?: OfficialDriver) {
    invalidate();
    password.value = field.value = target = "";
    product = next;
    preset = automatic;
    driver = officialDriver;
    checked.clear();
    efforts.clear();
    entries.clear();
    reported = [];
    saved = [];
    reuse.root.hidden = !sourceOf();
    table.reset();
    list.hidden = add.hidden = !driver;
    statusCell("models", offline);
    choices.closest("label")!.hidden = !list.hidden;
    title.textContent = list.hidden ? t("模型名", "Model name") : t("手填模型 ID", "Custom model ID");
    if (!list.hidden) {
      title.append(help);
      choices.replaceChildren();
      hint.textContent = "";
      official([]);
      sync();
      return;
    }
    populate([], true);
  }
  function clear() {
    invalidate();
    password.value = "";
    populate([]);
  }

  async function discover() {
    const ack = connection();
    if (!ack || !preset || pending || attempted || !password.value || !form.isConnected || form.hidden || document.hidden) return;
    if (!validSecret(password.value)) {
      password.setCustomValidity(t("请输入单行密钥，不含首尾空白、控制字符或引用。",
        "Enter a single-line key without surrounding whitespace, control characters or references."));
      password.reportValidity();
      return;
    }
    attempted = true;
    problem.show();
    if (!supportsMethod(ack, "preset_models_discover")) {
      status.textContent = t("本次连接不支持保存前查询，可选离线建议。",
        "This connection can’t query before saving. Choose an offline suggestion.");
      return;
    }
    const controller = new AbortController();
    pending = controller;
    statusCell("models", checking, "running");
    const current = () => pending === controller && connection() === ack && !document.hidden && !form.hidden && form.isConnected;
    retry.hidden = true;
    retry.textContent = t("重新获取模型", "Fetch models again");
    cancel.hidden = false;
    status.classList.remove("warning");
    const url = presets[preset].baseURL;
    status.textContent = locale === "zh-CN" ? `正在从 ${url} 获取账号模型…` : `Fetching account models from ${url}…`;
    try {
      const preset_id = preset;
      const report = await inspectionSlot("preset/" + preset_id, () => preset_models_discover({ ack, current, signal: controller.signal,
        params: { preset_id, api_key: password.value, timeout_ms: 10000 } }));
      if (!current()) return;
      status.textContent = t("远端账号 · ", "Remote account · ") + discoverySummary(report);
      statusCell("models", discoverySummary(report), report.state === "complete" && !report.failure ? "ok" : "warn");
      problem.show(inspectionFailure(report));
      populate(report.ids);
    } catch (error) {
      if (!current()) return;
      statusCell("models", failed, "error");
      status.classList.add("warning");
      status.textContent = inspectionProblem(error) + t("。可选离线建议。", ". You can choose an offline suggestion.");
      problem.inspect(error);
    } finally {
      if (current()) {
        pending = undefined;
        retry.hidden = false;
        cancel.hidden = true;
      }
    }
  }
  function syncPreset() {
    if (attempted) return;
    retry.hidden = !preset || !password.value || !supportsMethod(connection(), "preset_models_discover");
    retry.textContent = t("获取账号模型", "Fetch account models");
  }
  password.oninput = () => {
    if (attempted) {
      invalidate();
      populate([]);
    }
    password.setCustomValidity("");
    changed();
  };
  password.onpaste = password.ondrop = (event: ClipboardEvent | DragEvent) => {
    const data = "clipboardData" in event ? event.clipboardData : event.dataTransfer;
    const text = data?.getData("text/plain");
    if (text && !/[\r\n\0]/.test(text)) return;
    event.preventDefault();
    clear();
    password.setCustomValidity(t("请重新输入单行密钥。", "Reenter the key on a single line."));
    password.reportValidity();
  };
  retry.onclick = event => {
    if (!event.isTrusted || event.detail > 1 || pending) return;
    attempted = false;
    void discover();
  };
  function cancelDiscovery() {
    invalidate();
    attempted = true;
    status.textContent = t("已取消，可选离线建议。", "Canceled. You can choose an offline suggestion.");
    retry.hidden = false;
    if (!document.hidden) retry.focus();
  }
  cancel.onclick = cancelDiscovery;
  document.addEventListener("visibilitychange", () => {
    if (document.hidden && pending) cancelDiscovery();
  });
  return {
    password, reset, clear, official, efforts, ids, rowInput, validCatalog, syncPreset,
    retarget(next?: PresetId) {
      preset = next;
      clear();
    },
    restorePreset(next?: PresetId) {
      invalidate();
      preset = next;
    },
    model() {
      if (!list.hidden) return target;
      return manualEntry() ? field.value.trim() : choices.value;
    },
    modelInput: () => manualEntry() ? field : choices,
    stop: invalidate,
  };
}
