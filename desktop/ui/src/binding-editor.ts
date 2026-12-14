import { t } from "./i18n";
import { invalid } from "./first-setup";
import { editorForm, input, label } from "./provider-editor";
import { element } from "./turn";
import type { ConfigOperation, ConfigSlot, ConfigView } from "./types";

const names = {
  main: t("默认主模型", "Default main model"), subagent: t("子任务", "Subtasks"),
  compact: t("上下文压缩", "Context compression"), web: t("网页任务", "Web tasks"), image: t("专用绘图模型", "Dedicated drawing model"),
} satisfies Record<ConfigSlot, string>;

export const drawingNotice = t("对话中按需绘图，优先用专用模型。留空时仅用支持绘图的当前模型。绘图模型会收到绘图指令和本轮选用的图片，可能另行计费。失败后不会自动换模型。",
  "Drawing is available on demand. A dedicated model takes priority. Leave blank to use only the current model, if it supports drawing. The drawing model receives the instructions and images selected for this turn. Extra charges may apply. Failures won’t switch models automatically.");

type Deletion = Extract<ConfigOperation, { op: "delete_provider" | "delete_model" }>;

export function bindingFields(root: HTMLElement, view: ConfigView, removed?: (ref: string) => boolean, mainModel?: string) {
  const entries: { slot: ConfigSlot; field: HTMLInputElement }[] = [];
  const optional = element("details");
  optional.append(element("summary", t("高级用途绑定", "Advanced assignments")));
  for (const slot of Object.keys(names) as ConfigSlot[]) {
    const ref = slot === "main" ? view.main : view.models?.[slot] ?? "";
    if (removed && !removed(ref)) continue;
    const field = input(ref, slot === "main" ? t("实例 ID/模型键", "Instance ID/model key")
      : slot === "image" ? t("留空仅用当前模型", "Leave blank for current model only") : t("留空使用回退模型", "Leave blank for fallback"));
    field.required = slot === "main";
    if (field.required && mainModel) field.value = mainModel;
    const group = label(names[slot] + (field.required ? t(" · 必填", " · Required") : ""), field);
    if (removed) {
      const previous = element("span", t("原绑定 · ", "Previous binding · "), "setup-hint");
      previous.append(element("bdi", ref));
      group.append(previous);
    }
    const target = removed || field.required ? root : optional;
    target.append(group);
    if (slot === "image") {
      target.append(element("p", t("专用模型须为已开启图片输出（imageOutput）的 Native Responses 模型。",
        "Use a Native Responses model with image output (imageOutput) enabled. ") + drawingNotice, "setup-hint"));
    }
    entries.push({ slot, field });
  }
  if (!removed) root.append(optional);
  if (!entries.length) root.append(element("p", t("主模型和高级用途均未引用此项。",
    "No main model or advanced assignment refers to this item."), "setup-hint"));
  else root.append(element("p", t("填完整引用，如 router/vendor/model。上下文压缩仅支持 HTTP，ACP 和 Antigravity 仅可作主模型。",
    "Enter a full reference such as router/vendor/model. Context compression requires HTTP. ACP and Antigravity can only be main models."), "setup-hint"));

  return (): ConfigOperation[] | undefined => {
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
      }
      if (ref !== field.defaultValue) ops.push({ op: "set_binding", slot, ref });
    }
    return ops;
  };
}

export function createBindingEditor(view: ConfigView, { deletion, alias, mainModel }: {
  deletion?: Deletion; alias?: string | undefined; mainModel?: string | undefined;
} = {}) {
  const model = deletion?.op === "delete_model";
  const target = model ? deletion.provider_id + "/" + deletion.model_key : deletion?.provider_id;
  const form = editorForm(!deletion ? t("编辑用途绑定", "Edit model assignments") : model ? t("删除模型", "Delete model") : t("删除实例", "Delete instance"), target);
  const { fields } = form;
  if (deletion) {
    const scope = model ? t("仅移除此模型条目，保留实例。删除最后一项后，该实例将透传模型名。",
      "Remove this model entry only and keep the instance. Removing its last model allows model names to pass through.")
      : view.provider?.driver ? t("仅移除此官方实例声明，保留登录资料。",
        "Remove only the declaration for this official instance. Sign-in data is kept.") : t("移除此实例及其全部模型和凭据引用，保留本地密钥。",
        "Remove the instance, all its models and credential references. Local keys are kept.");
    fields.append(element("p", `${view.active_file} · ${scope}`, "warning"),
      element("h3", t("受影响的绑定（含未启用的用途）", "Affected bindings (including disabled assignments)")),
      element("p", t("请逐项改绑，主模型以外也可清空。所有修改与删除将一起保存。",
        "Reassign each binding or clear optional ones. Changes and deletions are saved together."), "setup-hint"));
  } else {
    fields.append(element("p", t("保存后仅影响新对话，已有会话保留原绑定。也可在「已添加」中点模型旁的「设为默认」。",
      "Changes apply only to new conversations. Existing ones keep their bindings. You can also choose Set as default beside a model in Saved connections."), "setup-hint"),
      element("p", t("未启用的用途也会校验。清空可选项后，子任务和压缩沿用当前模型，网页任务优先沿用子任务模型。",
        "Disabled assignments are also validated. If left blank, subtasks and compression use the current model. Web tasks prefer the subtask model."), "setup-hint"));
  }
  const read = bindingFields(fields, view, deletion
    ? (ref) => model ? ref === target || ref === alias : ref.startsWith(deletion.provider_id + "/")
    : undefined, mainModel);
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
