import { supportsMethod } from "./protocol-helpers";
import { t, locale } from "./i18n";
import { credentialFailure, inspectionFailure, failureSlot, focusRepairField } from "./failure";
import { inspectionSlot } from "./discovery-cache";
import { createChoice, type ChoiceItem } from "./choice";
import { loadChoices, type SavedSource } from "./settings-choices";
import { preset_models_discover } from "./bridge";
import { localModels, officialProducts, presets, type OfficialProduct } from "./model-presets";
import { modelLabel, officialRows } from "./official-list";
import { discoverySummary, inspectionProblem } from "./provider-inspection";
import { element } from "./turn";
import type { Negotiated, OfficialModel, PresetId } from "./types";

export function validSecret(value: string) {
  return value !== "" && value.trim() === value && !/[\p{Cc}\u2028\u2029]/u.test(value)
    && !/^\{(?:file|env):.*\}$/.test(value);
}

export function setupModels(
  form: HTMLFormElement, connection: () => Negotiated | undefined, changed: () => void, sourceOf: SavedSource,
) {
  const password = form.querySelector<HTMLInputElement>("#setup-password")!;
  const choices = form.querySelector<HTMLSelectElement>("#setup-models")!;
  const manual = new Option(t("手填模型名…", "Enter a model name…"), "");
  const field = form.querySelector<HTMLInputElement>("#setup-model")!;
  const list = form.querySelector<HTMLElement>("#setup-live-models")!;
  const title = form.querySelector<HTMLElement>("#setup-manual-title")!;
  const hint = form.querySelector<HTMLElement>("#setup-source")!;
  const status = form.querySelector<HTMLElement>("#setup-discovery")!;
  const problem = failureSlot(f => credentialFailure(f)
    ? { label: t("定位凭据", "Locate credentials"), run: () => focusRepairField(password) } : "diagnostics");
  status.after(problem.host);
  const retry = form.querySelector<HTMLButtonElement>("#setup-retry")!;
  const cancel = form.querySelector<HTMLButtonElement>("#setup-cancel")!;
  let product: PresetId | OfficialProduct | undefined;
  let preset: PresetId | undefined;
  let pending: AbortController | undefined;
  let attempted = false;

  const efforts = new Map<string, string>();
  const radios = new Map<string, HTMLInputElement>();
  const manualEntry = () => !list.hidden || choices.selectedOptions[0] === manual;
  let saved: ChoiceItem[] = [];
  const reuse = createChoice({
    label: t("从已保存的连接选模型名", "Reuse a model name from saved connections"),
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
  list.before(reuse.root);
  function sync() {
    field.closest("label")!.hidden = !manualEntry();
    choices.setCustomValidity("");
    changed();
  }
  choices.onchange = () => {
    sync();
    if (manualEntry()) field.focus();
  };
  field.oninput = () => {
    if (!list.hidden) {
      for (const [id, radio] of radios) radio.checked = id === field.value;
    }
    changed();
  };

  function official(models: OfficialModel[]) {
    // Keep the draft when this program is rechecked or its login changes.
    // first-setup verifies the selected level against the new result.
    if (list.hidden || !product) return;
    const items = new Map(models.map(model => [model.id, model]));
    const entries = new Map(items);
    for (const id of [...efforts.keys(), ...localModels(product)]) {
      if (!entries.has(id)) entries.set(id, { id });
    }
    radios.clear();
    const select = (id: string) => {
      radios.get(id)!.checked = true;
      field.value = id;
      field.setCustomValidity("");
      changed();
    };
    list.replaceChildren(...officialRows({
      driver: product, models: entries.values(), efforts,
      row(model) {
        const radio = element("input");
        radio.type = "radio";
        radio.name = "setup-choice";
        radio.checked = field.value === model.id;
        radio.oninput = () => select(model.id);
        radios.set(model.id, radio);
        return modelLabel(model, radio, items.has(model.id) ? t("官方发现", "Discovered by program") : efforts.has(model.id) ? t("草稿", "Draft") : t("离线建议", "Offline suggestion"));
      },
      change(id, effort) {
        if (effort) efforts.set(id, effort);
        else efforts.delete(id);
        select(id);
      },
    }));
  }

  function populate(ids: readonly string[], reset = false) {
    if (!list.hidden) return;
    const previous = reset ? "" : choices.value;
    const handwritten = !reset && manualEntry();
    const local = product ? localModels(product) : [];
    const official = product && Object.hasOwn(officialProducts, product);
    const source = official ? t("官方 CLI 文档示例", "Official CLI documentation examples") : t("内置目录", "Built-in catalog");
    choices.replaceChildren(new Option(t("请选择模型", "Select a model"), ""));
    function group(title: string, values: readonly string[]) {
      if (!values.length) return;
      const node = element("optgroup");
      node.label = title;
      for (const id of values) node.append(new Option(id, id));
      choices.append(node);
    }
    group(t("账号发现", "Found for account"), ids);
    group(t("离线建议 · ", "Offline suggestions · ") + source, local.filter(id => !ids.includes(id)));
    choices.add(manual);
    choices.value = previous;
    if (handwritten || choices.selectedIndex < 0 || choices.length === 2) {
      if (previous) field.value = previous;
      manual.selected = true;
    }
    hint.textContent = official ? t("离线建议来自官方文档，不代表账号权限。",
      "Suggestions come from official documentation and don’t guarantee account access.")
      : local.length ? t("离线建议来自内置目录。列表不代表账号权限、模型能力或限额。",
        "Offline suggestions come from the built-in catalog. The list doesn’t guarantee account access, model capabilities or limits.") : "";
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
  }

  function reset(next?: PresetId | OfficialProduct, automatic?: PresetId) {
    invalidate();
    password.value = field.value = "";
    product = next;
    preset = automatic;
    efforts.clear();
    saved = [];
    reuse.root.hidden = !sourceOf();
    radios.clear();
    list.replaceChildren();
    list.hidden = next !== "codex" && next !== "claude" && next !== "antigravity";
    choices.closest("label")!.hidden = !list.hidden;
    title.textContent = list.hidden ? t("手填模型名", "Enter model name") : t("模型 ID · 可手填", "Model ID · Manual entry allowed");
    if (!list.hidden) {
      choices.replaceChildren();
      hint.textContent = t("选择一项或手填。离线建议来自官方文档，实际权限以运行时为准。",
        "Select a model or enter one. Offline suggestions come from official documentation. Actual access is determined at runtime.");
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
      problem.show(inspectionFailure(report));
      populate(report.ids);
    } catch (error) {
      if (!current()) return;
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
  password.oninput = () => {
    if (attempted) {
      invalidate();
      populate([]);
    }
    password.setCustomValidity("");
    retry.hidden = !preset || !password.value || !supportsMethod(connection(), "preset_models_discover");
    retry.textContent = t("获取账号模型", "Fetch account models");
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
    password, reset, clear, official, effort: () => efforts.get(field.value),
    restore(value: string, effort?: string) {
      if (list.hidden) manual.selected = true;
      field.value = value;
      if (effort) efforts.set(value, effort);
      if (!list.hidden) official([]);
      sync();
    },
    retarget(next?: PresetId) {
      preset = next;
      clear();
    },
    restorePreset(next?: PresetId) {
      invalidate();
      preset = next;
    },
    model() {
      if (!manualEntry()) return choices.value;
      return product && Object.hasOwn(officialProducts, product) ? field.value : field.value.trim();
    },
    modelInput: () => manualEntry() ? field : choices,
    stop: invalidate,
  };
}
