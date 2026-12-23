import { t } from "./i18n";
import { draftFields } from "./settings-draft";
import { invalid } from "./first-setup";
import { credentialRemovalHint, editorForm, input, label } from "./provider-editor";
import { httpProtocol, modelBindings, offer, type SavedCatalog } from "./settings-choices";
import type { ChoiceItem } from "./choice";
import { element } from "./turn";
import type { CatalogItem, ConfigOperation, ConfigSlot, ConfigView } from "./types";

const names = {
  main: t("默认主模型", "Default main model"), subagent: t("子任务", "Subtasks"),
  compact: t("上下文压缩", "Context compression"), web: t("网页任务", "Web tasks"), image: t("专用绘图模型", "Dedicated drawing model"),
} satisfies Record<ConfigSlot, string>;

const defaults = {
  main: t("主模型 · 必填", "Main · Required"), subagent: names.subagent, web: t("网页", "Web"),
  compact: t("压缩", "Compression"), image: t("绘图", "Drawing"),
} satisfies Record<ConfigSlot, string>;

export const drawingNotice = t("对话中按需绘图，优先用专用模型。留空时仅用支持绘图的当前模型。绘图模型会收到绘图指令和本轮选用的图片，可能另行计费。失败后不会自动换模型。",
  "Drawing is available on demand. A dedicated model takes priority. Leave blank to use only the current model, if it supports drawing. The drawing model receives the instructions and images selected for this turn. Extra charges may apply. Failures won’t switch models automatically.");

type Deletion = Extract<ConfigOperation, { op: "delete_provider" | "delete_model" }>;

type PendingModel = { id: string; ref: string; enabled?: boolean; draws(): boolean };

function permits(slot: ConfigSlot, driver: string) {
  if (slot === "main" || driver === "native") return true;
  return (slot === "subagent" || slot === "web") && (driver === "codex" || driver === "claude");
}

// Admission flags also describe runtime switches such as disabled web tasks.
// Bindings, including disabled slots, are checked against the model declaration.
export function bindingFields(root: HTMLElement, view: ConfigView, catalog?: SavedCatalog, pending?: PendingModel,
  removed?: (ref: string) => boolean, mainModel?: string) {
  const entries: { slot: ConfigSlot; field: HTMLInputElement }[] = [];
  const preserved = pending && modelBindings(view, pending.id);
  let rows: CatalogItem[] | undefined;
  let drawing: Set<string> | undefined;
  let mainChoice: ReturnType<typeof offer> | undefined;
  function newTarget(ref: string) {
    return pending && ref.startsWith(pending.id + "/") && (ref === pending.ref || pending.id + "/" + ref === pending.ref);
  }
  function eligible(slot: ConfigSlot, ref: string) {
    if (removed?.(ref)) return false;
    if (pending && ref === pending.ref) return pending.enabled !== false && (slot !== "image" || pending.draws());
    if (!rows || !catalog?.connection()) return true;
    const id = ref.slice(0, ref.indexOf("/"));
    const instance = rows.find(item => item.provider_id === id);
    if (!instance || instance.enabled === false || !permits(slot, instance.driver)) return false;
    if (pending && instance.manual && id === pending.id) {
      if (preserved?.has(ref.slice(id.length + 1))) return slot !== "image";
      return !!newTarget(ref) && (slot !== "image" || pending.draws());
    }
    if (slot === "image") return drawing?.has(ref) ?? true;
    if (instance.manual || newTarget(ref)) return true;
    return rows.some(row => row.model && !removed?.(row.model) && (row.model === ref || row.model === id + "/" + ref));
  }
  async function load(slot: ConfigSlot, live: () => boolean) {
    if (!catalog) return;
    const page = await catalog.read();
    if (!live()) return;
    rows = page.items;
    if (slot !== "image" || drawing) return;
    const verified = new Set<string>();
    const excluded = new Set<string>();
    for (const { provider_id, model, driver, manual } of rows) {
      if (!live()) return;
      if (!model || driver !== "native" || manual || removed?.(model) || excluded.has(provider_id)) continue;
      const exact = await catalog.get({ provider_id, model_key: model.slice(provider_id.length + 1) });
      if (!live()) return;
      if (!exact.provider || httpProtocol(exact.provider) !== "openai-responses") {
        excluded.add(provider_id);
        continue;
      }
      const selected = exact.model ?? (await catalog.get({ provider_id, model_key: model })).model;
      if (selected?.imageOutput) verified.add(model);
    }
    if (live()) drawing = verified;
  }
  function choices(slot: ConfigSlot) {
    const options: ChoiceItem[] = [];
    if (slot !== "main") options.push({ value: "", label: slot === "image"
      ? t("未指定 · 仅用当前模型", "Unspecified · Current model only")
      : slot === "compact" ? t("未指定 · 交接时本地精简", "Unspecified · Compact handoffs locally")
      : t("未指定 · 使用回退模型", "Unspecified · Use fallback") });
    if (pending && eligible(slot, pending.ref)) {
      options.push({ value: pending.ref, label: pending.ref, detail: t("本次新增", "Adding now") });
    }
    if (!catalog?.connection()) return options;
    for (const { model, driver, name, provider_id, manual, enabled } of rows ?? []) {
      if (enabled === false || !model || removed?.(model) || pending?.ref === model || !permits(slot, driver)) continue;
      if (manual && pending?.id === provider_id && !eligible(slot, model)) continue;
      if (slot === "image" && !drawing?.has(model)) continue;
      options.push({ value: model, label: model, group: provider_id, detail: [driver, name].filter(Boolean).join(" · ") });
    }
    return options;
  }
  // Keep the grouped reassignment controls for model creation and deletion.
  const optional = pending || removed ? element("details") : undefined;
  if (optional) {
    optional.open = !!removed || view.state === "invalid";
    optional.append(element("summary", t("高级用途绑定", "Advanced assignments")));
  }
  for (const slot of Object.keys(optional ? names : defaults) as ConfigSlot[]) {
    const ref = slot === "main" ? view.main : view.models?.[slot] ?? "";
    if (removed && !removed(ref)) continue;
    const field = input(ref, slot === "main" ? t("实例 ID/模型键", "Instance ID/model key")
      : slot === "compact" ? t("留空时交接资料在本地精简", "Leave blank to compact handoffs locally")
      : slot === "image" ? t("留空仅用当前模型", "Leave blank for current model only") : t("留空使用回退模型", "Leave blank for fallback"));
    draftFields({ ["binding." + slot]: field });
    field.required = slot === "main";
    if (field.required && mainModel) field.value = mainModel;
    const caption = optional ? names[slot] + (field.required ? t(" · 必填", " · Required") : "") : defaults[slot];
    const group = label(caption, field);
    if (removed) {
      const previous = element("span", t("原绑定 · ", "Previous binding · "), "setup-hint");
      previous.append(element("bdi", ref));
      group.append(previous);
    }
    const target = field.required || !optional ? root : optional;
    target.append(group);
    const picker = offer(field, names[slot], () => choices(slot), {
      load: live => load(slot, live), custom: slot !== "image" || !catalog,
      accepts: value => eligible(slot, value),
    });
    if (field.required) mainChoice = picker;
    if (slot === "compact" && (pending || removed)) {
      target.append(element("p", t("留空时，Native 日常摘要沿用本段对话的首轮模型，交接资料在本地精简。指定模型并启用自动压缩后，点击「继续切换并发送」会将选定资料交给它，可能另行计费。",
        "If blank, Native uses this session’s first model for routine summaries and compacts handoffs locally. With a model selected and automatic compaction enabled, clicking “Switch and send” sends the selected material to that model and may cost extra."), "setup-hint"));
    }
    if (slot === "image" && (pending || removed)) {
      target.append(element("p", t("专用模型须为已开启图片输出（imageOutput）的 Native Responses 模型。",
        "Use a Native Responses model with image output (imageOutput) enabled. ") + drawingNotice, "setup-hint"));
    }
    entries.push({ slot, field });
  }
  if (optional && entries.some(({ slot }) => slot !== "main")) root.append(optional);
  if (!entries.length) root.append(element("p", t("主模型和高级用途均未引用此项。",
    "No main model or advanced assignment refers to this item."), "setup-hint"));
  else if (pending || removed) root.append(element("p", t("压缩模型仅支持 HTTP，ACP 和 Antigravity 仅可作主模型。自定义透传请填完整引用，如 router/vendor/model。",
    "Only HTTP models can be assigned to compression. ACP and Antigravity can only be main models. For pass-through, enter a full reference such as router/vendor/model."), "setup-hint"));

  function read(): ConfigOperation[] | undefined {
    const ops: ConfigOperation[] = [];
    for (const { slot, field } of entries) {
      const ref = field.value;
      if (!ref && slot === "main") return invalid(field, t("请指定主模型。", "Choose a main model."));
      if (ref) {
        const slash = ref.indexOf("/");
        const id = ref.slice(0, slash);
        const key = ref.slice(slash + 1);
        if (slash < 1 || !key || id.trim() !== id || key.trim() !== key || /\p{Cc}/u.test(ref)) {
          return invalid(field, t("请按 实例 ID/模型键 填写，两段都不能有首尾空格。",
            "Use instance ID/model key with no leading or trailing spaces in either part."));
        }
        if (removed?.(ref)) return invalid(field, slot === "main" ? t("主模型必须改绑到其他模型。", "Choose another main model.")
          : t("请改绑到其他模型或清空此项。", "Assign another model or clear this field."));
        if (ref !== field.defaultValue && !eligible(slot, ref)) return invalid(field, t("此模型不符合用途、所属实例已停用或已不在目录中，请重新选择。",
          "This model doesn’t match the assignment, belongs to a disabled instance, or is missing from the catalog. Choose another one."));
      }
      if (ref !== field.defaultValue) ops.push({ op: "set_binding", slot, ref });
    }
    return ops;
  }
  return { read, mainChoice };
}

export function createBindingEditor(view: ConfigView, catalog?: SavedCatalog, { deletion, alias, mainModel, lastModel }: {
  deletion?: Deletion; alias?: string | undefined; mainModel?: string | undefined; lastModel?: boolean;
} = {}) {
  const model = deletion?.op === "delete_model";
  const target = model ? deletion.provider_id + "/" + deletion.model_key : deletion?.provider_id;
  const form = editorForm(!deletion ? t("已有会话保留原绑定，本轮手选优先。", "Existing bindings stay in place. Turn choices take priority.")
    : model ? t("删除模型", "Delete model") : t("删除实例", "Delete instance"), target);
  const { fields } = form;
  if (deletion) {
    const scope = model ? lastModel ? t("这是最后一个模型。删除后此实例将恢复透传，仍须处理下方绑定。",
      "This is the last model. Deleting it restores pass-through. Review the assignments below.")
      : t("仅移除此模型条目，保留实例。", "Remove this model entry only and keep the instance.")
        + (lastModel === undefined ? t("删除最后一项将恢复透传。", " Deleting the last entry restores pass-through.") : "")
      : view.provider?.driver ? t("仅移除此官方实例声明，保留登录资料。",
        "Remove only the declaration for this official instance. Sign-in data is kept.") : t("移除此实例及其全部模型和凭据引用。",
        "Remove the instance, all its models and credential references.")
          + credentialRemovalHint(view.provider?.options);
    fields.append(element("p", `${view.active_file} · ${scope}`, "warning"),
      element("h3", t("受影响的绑定（含未启用的用途）", "Affected bindings (including disabled assignments)")),
      element("p", t("请逐项改绑，主模型以外也可清空。所有修改与删除将一起保存。",
        "Reassign each binding or clear optional ones. Changes and deletions are saved together."), "setup-hint"));
  }
  const { read } = bindingFields(fields, view, catalog, undefined, deletion
    ? (ref) => model ? ref === target || ref === alias : ref.startsWith(deletion.provider_id + "/")
    : undefined, mainModel);
  if (!deletion) {
    const help = element("details");
    help.append(element("summary", t("模型限制与用量", "Model limits and usage")),
      element("p", t("压缩仅支持 HTTP。ACP 与 Antigravity 仅可作主模型。子任务留空时沿用当前模型，网页任务优先沿用子任务模型。",
        "Compression requires HTTP. ACP and Antigravity are main models only. Subtasks default to the current model and web tasks prefer the subtask model.")),
      element("p", t("压缩留空时交接资料在本地精简。指定模型且开启自动压缩时，新线程交接可能向它发送选定资料并另行计费。专用绘图模型须启用 Responses 图片输出。",
        "Leave compression blank to compact handoffs locally. With automatic compression enabled, new threads may send selected material to the assigned model at extra cost. Drawing requires Responses with image output. ") + drawingNotice));
    fields.append(help);
  }
  if (mainModel) form.changed();
  const confirm = element("input");
  if (deletion) {
    confirm.type = "checkbox";
    const check = label(t("我已核对删除目标和绑定变更",
      "I’ve reviewed what will be deleted and the binding changes"), confirm);
    check.className = "provider-replace delete-check";
    fields.append(check);
    fields.addEventListener("input", (event) => {
      if (event.target !== confirm) confirm.checked = false;
    });
  }

  function operations() {
    const ops = read();
    if (!ops) return;
    if (deletion) {
      if (!confirm.checked) return invalid(confirm, t("请先核对并确认删除。", "Review and confirm the deletion first."));
      confirm.checked = false;
      ops.push(deletion);
    }
    return ops.length ? ops : form.inform();
  }
  return { ...form, operations };
}
