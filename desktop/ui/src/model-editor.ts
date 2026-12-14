import { bindingFields } from "./binding-editor";
import { invalid } from "./first-setup";
import { editorForm, input, label, row, select } from "./provider-editor";
import { element } from "./turn";
import type { ConfigOperation, ConfigView, ModelFields } from "./types";

function numeric(value?: number, temperature = false) {
  const field = input(value?.toString(), temperature ? "0–2" : "填 0 恢复默认");
  field.type = "number";
  field.min = "0";
  field.step = temperature ? "any" : "1";
  if (temperature) field.max = "2";
  return field;
}

function capability(value?: boolean) {
  const field = select({ true: "开启", false: "关闭" });
  if (value === undefined) field.add(new Option("未指定（默认关闭）", ""), 0);
  field.value = value?.toString() ?? "";
  return field;
}

export function createModelEditor(id: string, key: string, view: ConfigView) {
  const saved = view.model;
  const form = editorForm(saved ? "编辑模型" : "新建模型", id + "/" + key);
  const { fields } = form;
  const ref = id + "/" + key;
  const main = element("input");
  main.type = "checkbox";
  const changeMain = label("同时设为主模型", main);
  changeMain.className = "provider-replace";
  if (view.main !== ref) fields.append(changeMain);
  else fields.append(element("p", "当前主模型", "setup-hint"));
  if (saved?.id && saved.id !== key) {
    fields.append(element("p", "这是已配置的模型别名。保留 API 模型 ID 将继续使用 " + saved.id + "。", "setup-hint"));
  }
  const text = {
    name: input(saved?.name, "可选"), id: input(saved?.id, "默认使用引用中的模型段"),
    reasoningEffort: input(saved?.reasoningEffort, "Chat / Responses"),
  };
  const format = select({ "": "继承实例", auto: "auto", json_schema: "json_schema", json_object: "json_object" });
  const currentFormat = saved?.responseFormat ?? "";
  format.value = currentFormat;
  if (format.selectedIndex === -1) format.add(new Option("保留 · " + currentFormat, currentFormat, true, true));
  const numbers = {
    temperature: numeric(saved?.temperature, true), contextWindow: numeric(saved?.contextWindow), maxTokens: numeric(saved?.maxTokens),
    context: numeric(saved?.limit?.context), output: numeric(saved?.limit?.output),
  };
  const flags = {
    nativeCompaction: capability(saved?.nativeCompaction), imageInput: capability(saved?.imageInput),
    imageOutput: capability(saved?.imageOutput), videoInput: capability(saved?.videoInput),
  };
  fields.append(row(label("显示名", text.name), label("API 模型 ID", text.id)),
    row(label("温度", numbers.temperature), label("推理强度", text.reasoningEffort)),
    row(label("上下文窗口", numbers.contextWindow), label("输出上限", numbers.maxTokens)));
  const limits = element("details");
  limits.open = !!saved?.limit;
  limits.append(element("summary", "限额别名"),
    element("p", "仅在对应的窗口或上限为 0 或未填写时使用。", "setup-hint"),
    row(label("limit.context", numbers.context), label("limit.output", numbers.output)));
  fields.append(limits, row(label("响应格式 · Chat", format), label("原生压缩 · Responses", flags.nativeCompaction)),
    element("h3", "媒体能力"), element("p", "仅开启服务支持的能力。识图适用于 Chat 和 Responses，视频适用于 Gemini。Responses 开启图片输出后可按需绘图，可能另行计费。高级用途绑定中的专用绘图模型优先。", "setup-hint"),
    row(label("图片输入", flags.imageInput), label("图片输出", flags.imageOutput), label("视频输入", flags.videoInput)));
  const bindings = element("details");
  bindings.append(element("summary", "同时调整用途绑定"));
  const readBindings = saved ? undefined : bindingFields(bindings, view);
  const binding = bindings.querySelector<HTMLInputElement>("input[required]");
  if (binding) {
    let previous = binding.value;
    main.onchange = () => {
      if (main.checked) previous = binding.value;
      binding.value = main.checked ? ref : previous;
      binding.readOnly = main.checked;
    };
  }
  if (!saved) fields.append(element("p", "首次添加模型后，该实例仅接受目录中的模型。请同时调整其他透传引用。", "setup-hint"), bindings);

  function operations(): ConfigOperation[] | undefined {
    const patch: ModelFields = {};
    for (const name of Object.keys(text) as (keyof typeof text)[]) {
      const field = text[name];
      if (field.value === field.defaultValue) continue;
      if (field.value.includes("{file:")) return invalid(field, "模型字段不接受文件引用。");
      patch[name] = field.value;
    }
    if (format.value !== currentFormat) patch.responseFormat = format.value;
    for (const name of Object.keys(numbers) as (keyof typeof numbers)[]) {
      const field = numbers[name];
      if (!field.validity.badInput && field.value === field.defaultValue) continue;
      const value = field.valueAsNumber;
      if (name === "temperature") {
        if (!Number.isFinite(value) || value < 0 || value > 2) return invalid(field, "请输入 0 到 2 之间的温度，已设置的温度不能直接清空。");
      } else if (!Number.isSafeInteger(value) || value < 0) {
        return invalid(field, "请输入非负整数。已设置的限额可填 0 恢复默认。");
      }
      if (name === "context" || name === "output") {
        if (value === saved?.limit?.[name]) continue;
        patch.limit ??= {};
        patch.limit[name] = value;
      } else if (value !== saved?.[name]) patch[name] = value;
    }
    for (const name of Object.keys(flags) as (keyof typeof flags)[]) {
      const { value } = flags[name];
      if (value && value !== saved?.[name]?.toString()) patch[name] = value === "true";
    }
    if (saved && !Object.keys(patch).length && !main.checked) return form.inform();
    const changes = readBindings ? readBindings() : [];
    if (!changes) return;
    if (saved && main.checked) changes.push({ op: "set_binding", slot: "main", ref });
    if (!saved || Object.keys(patch).length) changes.unshift({ op: "put_model", provider_id: id, model_key: key, fields: patch });
    return changes;
  }
  return { ...form, operations };
}
