import { invalid } from "./first-setup";
import { editorForm, input, label } from "./provider-editor";
import { element } from "./turn";
import type { ConfigOperation, ConfigSlot, ConfigView } from "./types";

const names = {
  main: "默认主模型", subagent: "子任务", compact: "上下文压缩", web: "网页任务", image: "专用绘图模型",
} satisfies Record<ConfigSlot, string>;

export const drawingNotice = "对话中按需绘图，优先用专用模型。留空时仅用支持绘图的当前模型。绘图模型会收到绘图指令和本轮选用的图片，可能另行计费。失败后不会自动换模型。";

type Deletion = Extract<ConfigOperation, { op: "delete_provider" | "delete_model" }>;

export function bindingFields(root: HTMLElement, view: ConfigView, removed?: (ref: string) => boolean, mainModel?: string) {
  const entries: { slot: ConfigSlot; field: HTMLInputElement }[] = [];
  const optional = element("details");
  optional.append(element("summary", "高级用途绑定"));
  for (const slot of Object.keys(names) as ConfigSlot[]) {
    const ref = slot === "main" ? view.main : view.models?.[slot] ?? "";
    if (removed && !removed(ref)) continue;
    const field = input(ref, slot === "main" ? "实例 ID/模型键" : slot === "image" ? "留空仅用当前模型" : "留空使用回退模型");
    field.required = slot === "main";
    if (field.required && mainModel) field.value = mainModel;
    const group = label(names[slot] + (field.required ? " · 必填" : ""), field);
    if (removed) {
      const previous = element("span", "原绑定 · ", "setup-hint");
      previous.append(element("bdi", ref));
      group.append(previous);
    }
    const target = removed || field.required ? root : optional;
    target.append(group);
    if (slot === "image") {
      target.append(element("p", "专用模型须为已开启图片输出（imageOutput）的 Native Responses 模型。" + drawingNotice, "setup-hint"));
    }
    entries.push({ slot, field });
  }
  if (!removed) root.append(optional);
  if (!entries.length) root.append(element("p", "主模型和高级用途均未引用此项。", "setup-hint"));
  else root.append(element("p", "填完整引用，如 router/vendor/model。上下文压缩仅支持 HTTP，ACP 和 Antigravity 仅可作主模型。", "setup-hint"));

  return (): ConfigOperation[] | undefined => {
    const ops: ConfigOperation[] = [];
    for (const { slot, field } of entries) {
      const ref = field.value;
      if (!ref && slot === "main") return invalid(field, "请指定主模型。");
      if (ref) {
        const slash = ref.indexOf("/");
        const id = ref.slice(0, slash);
        const key = ref.slice(slash + 1);
        if (slash < 1 || !key || id.trim() !== id || key.trim() !== key || /\p{Cc}/u.test(ref)) {
          return invalid(field, "请按 实例 ID/模型键 填写，两段都不能有首尾空格。");
        }
        if (removed?.(ref)) return invalid(field, slot === "main" ? "主模型必须改绑到其他模型。" : "请改绑到其他模型或清空此项。");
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
  const form = editorForm(!deletion ? "编辑用途绑定" : model ? "删除模型" : "删除实例", target);
  const { fields } = form;
  if (deletion) {
    const scope = model ? "仅移除此模型条目，保留实例。删除最后一项后，该实例将透传模型名。"
      : view.provider?.driver ? "仅移除此官方实例声明，保留登录资料。" : "移除此实例及其全部模型和凭据引用，保留本地密钥。";
    fields.append(element("p", `${view.active_file} · ${scope}`, "warning"),
      element("h3", "受影响的绑定（含未启用的用途）"),
      element("p", "请逐项改绑，主模型以外也可清空。所有修改与删除将一起保存。", "setup-hint"));
  } else {
    fields.append(element("p", "保存后仅影响新对话，已有会话保留原绑定。也可在「已添加」中点模型旁的「设为默认」。", "setup-hint"),
      element("p", "未启用的用途也会校验。清空可选项后，子任务和压缩沿用当前模型，网页任务优先沿用子任务模型。", "setup-hint"));
  }
  const read = bindingFields(fields, view, deletion
    ? (ref) => model ? ref === target || ref === alias : ref.startsWith(deletion.provider_id + "/")
    : undefined, mainModel);
  if (mainModel) form.changed();
  const confirm = element("input");
  if (deletion) {
    confirm.type = "checkbox";
    const check = label("我已核对删除目标和绑定变更", confirm);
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
      if (!confirm.checked) return invalid(confirm, "请先核对并确认删除。");
      confirm.checked = false;
      ops.push(deletion);
    }
    return ops.length ? ops : form.inform();
  }
  return { ...form, operations };
}
