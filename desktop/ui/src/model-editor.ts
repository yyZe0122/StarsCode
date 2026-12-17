import { t, locale } from "./i18n";
import { bindingFields } from "./binding-editor";
import { invalid } from "./first-setup";
import { editorForm, input, label, row, select } from "./provider-editor";
import { httpProtocol, offer, values, type SavedCatalog } from "./settings-choices";
import { localModels, presetFor } from "./model-presets";
import { element } from "./turn";
import type { ConfigOperation, ConfigView, ModelFields } from "./types";

function numeric(value?: number, temperature = false) {
  const field = input(value?.toString(), temperature ? "0–2" : t("填 0 恢复默认", "Enter 0 to restore default"));
  field.type = "number";
  field.min = "0";
  field.step = temperature ? "any" : "1";
  if (temperature) field.max = "2";
  return field;
}

function capability(value?: boolean) {
  const field = select({ true: t("开启", "On"), false: t("关闭", "Off") });
  if (value === undefined) field.add(new Option(t("未指定（默认关闭）", "Unspecified (off by default)"), ""), 0);
  field.value = value?.toString() ?? "";
  return field;
}

export function createModelEditor(id: string, key: string, view: ConfigView, catalog?: SavedCatalog,
  discovered: readonly string[] = []) {
  const saved = structuredClone(view.model);
  const provider = view.provider!;
  const protocol = httpProtocol(provider);
  const form = editorForm(saved ? t("编辑模型", "Edit model") : t("新建模型", "New model"), id + "/" + key);
  const { fields } = form;
  const ref = id + "/" + key;
  const enabled = provider.enabled !== false;
  const main = element("input");
  main.type = "checkbox";
  const changeMain = label(t("同时设为主模型", "Also set as main model"), main);
  changeMain.className = "provider-replace";
  if (view.main === ref) fields.append(element("p", t("当前主模型", "Current main model"), "setup-hint"));
  else if (enabled) fields.append(changeMain);
  else fields.append(element("p", t("实例已停用，重新启用后才能设为默认主模型。", "This instance is disabled. Enable it before setting it as the main model."), "setup-hint"));
  if (saved?.id && saved.id !== key) {
    fields.append(element("p", locale === "zh-CN"
      ? `这是已配置的模型别名。保留 API 模型 ID 将继续使用 ${saved.id}。`
      : `This model is an alias. Keeping the API model ID will continue to use ${saved.id}.`, "setup-hint"));
  }
  const text = {
    name: input(saved?.name, t("可选", "Optional")), id: input(saved?.id, t("默认使用引用中的模型段", "Defaults to the model part of the reference")),
    reasoningEffort: input(saved?.reasoningEffort, "Chat / Responses"),
  };
  const format = select({ "": t("继承实例", "Inherit from instance"), auto: "auto", json_schema: "json_schema", json_object: "json_object" });
  const currentFormat = saved?.responseFormat ?? "";
  format.value = currentFormat;
  if (format.selectedIndex === -1) format.add(new Option(t("保留 · ", "Keep · ") + currentFormat, currentFormat, true, true));
  const numbers = {
    temperature: numeric(saved?.temperature, true), contextWindow: numeric(saved?.contextWindow), maxTokens: numeric(saved?.maxTokens),
    context: numeric(saved?.limit?.context), output: numeric(saved?.limit?.output),
  };
  const flags = {
    nativeCompaction: capability(saved?.nativeCompaction), imageInput: capability(saved?.imageInput),
    imageOutput: capability(saved?.imageOutput), videoInput: capability(saved?.videoInput),
  };
  fields.append(row(label(t("显示名", "Display name"), text.name), label(t("API 模型 ID", "API model ID"), text.id)),
    row(label(t("温度", "Temperature"), numbers.temperature), label(t("推理强度", "Reasoning effort"), text.reasoningEffort)),
    row(label(t("上下文窗口", "Context window"), numbers.contextWindow), label(t("输出上限", "Output limit"), numbers.maxTokens)));
  const limits = element("details");
  limits.open = !!saved?.limit;
  limits.append(element("summary", t("限额别名", "Limit aliases")),
    element("p", t("仅在对应的窗口或上限为 0 或未填写时使用。",
      "Used only if the corresponding window or limit is zero or blank."), "setup-hint"),
    row(label("limit.context", numbers.context), label("limit.output", numbers.output)));
  fields.append(limits, row(label(t("响应格式 · Chat", "Response format · Chat"), format), label(t("原生压缩 · Responses", "Native compaction · Responses"), flags.nativeCompaction)),
    element("h3", t("媒体能力", "Media capabilities")), element("p", t("仅开启模型支持的能力。Chat、Responses、Anthropic 和 Gemini 每轮最多 64 张图片，单张上限 10 MiB（Anthropic 为 5 MiB）。实际可发数量还取决于请求总量。视频仅限 Gemini。Responses 开启图片输出后可按需绘图，可能另行计费。高级用途绑定中的专用绘图模型优先。",
      "Enable only what the model supports. Chat, Responses, Anthropic and Gemini allow up to 64 images per turn, 10 MiB each (5 MiB for Anthropic), subject to total request limits. Only Gemini accepts video. Responses can draw on demand with image output enabled. Extra charges may apply. A dedicated drawing model in advanced assignments takes priority."), "setup-hint"),
    row(label(t("图片输入", "Image input"), flags.imageInput), label(t("图片输出", "Image output"), flags.imageOutput), label(t("视频输入", "Video input"), flags.videoInput)));
  const preset = presetFor(provider);
  let keys: string[] = [];
  offer(text.id, t("API 模型 ID", "API model ID"), () =>
    values([key, saved?.id ?? "", ...(catalog?.connection() ? keys : []), ...discovered, ...(preset ? localModels(preset) : [])],
      t("默认 · 使用模型键", "Default · Use model key")), {
    async load(live) {
      if (!catalog) return;
      const page = await catalog.read();
      if (live()) keys = page.items.flatMap(item =>
        item.provider_id === id && item.model ? [item.model.slice(id.length + 1)] : []);
    },
  });
  const supported = new Map(Object.entries(provider.supported_efforts ?? {})).get(key) ?? [];
  const openAI = protocol === "openai-chat" || protocol === "openai-responses";
  // Keep an existing incompatible declaration visible and repairable.
  format.disabled = protocol !== "openai-chat" && !currentFormat;
  flags.nativeCompaction.disabled = protocol !== "openai-responses" && !saved?.nativeCompaction;
  flags.imageInput.disabled = !openAI && protocol !== "anthropic-messages" && protocol !== "gemini-generate-content" && !saved?.imageInput;
  flags.imageOutput.disabled = protocol !== "openai-responses" && !saved?.imageOutput;
  flags.videoInput.disabled = protocol !== "gemini-generate-content" && !saved?.videoInput;
  const effort = text.reasoningEffort;
  const levels = values(openAI ? supported : [], t("继承默认", "Inherit default"));
  if (effort.value && !levels.some(item => item.value === effort.value)) {
    levels.push({ value: effort.value, label: effort.value + t(" · 未核实", " · Unverified"), disabled: true });
  }
  const pref = offer(effort, t("推理强度", "Reasoning effort"), () => levels, { custom: openAI && !supported.length });
  pref.trigger.disabled = !openAI && !effort.value;
  for (const [name, field] of Object.entries(numbers)) {
    const temperature = name === "temperature";
    const context = name === "context" || name === "contextWindow";
    const common = temperature ? ["0", "0.2", "0.5", "0.7", "1", "1.5", "2"]
      : context ? ["8192", "32768", "65536", "128000", "200000", "1000000"] : ["1024", "2048", "4096", "8192", "16384", "32768"];
    const options = values([...common, field.defaultValue]);
    if (field.defaultValue) options.shift();
    if (!temperature && field.defaultValue) {
      if (field.defaultValue === "0") options.pop();
      options.unshift({ value: "0", label: t("恢复默认", "Restore default") });
    }
    offer(field, temperature ? t("温度 · 0–2", "Temperature · 0–2") : name, () => options);
  }
  const bindings = element("details");
  bindings.append(element("summary", t("同时调整用途绑定", "Update assignments too")));
  const assignments = saved ? undefined : bindingFields(bindings, view, catalog, {
    id, ref, enabled, draws: () => protocol === "openai-responses" && flags.imageOutput.value === "true",
  });
  if (assignments?.mainChoice) {
    const choice = assignments.mainChoice;
    const binding = bindings.querySelector<HTMLInputElement>("input[required]")!;
    let previous = binding.value;
    main.onchange = () => {
      if (main.checked) previous = binding.value;
      binding.value = main.checked ? ref : previous;
      binding.readOnly = main.checked;
      choice.trigger.disabled = main.checked;
      binding.dispatchEvent(new Event("input", { bubbles: true }));
    };
  }
  if (!saved) fields.append(element("p", t("首次添加模型后，该实例仅接受目录中的模型。请同时调整其他透传引用。",
    "After you add the first model, this instance accepts only models in its catalog. Update other pass-through references too."), "setup-hint"), bindings);

  function operations(): ConfigOperation[] | undefined {
    const patch: ModelFields = {};
    for (const name of Object.keys(text) as (keyof typeof text)[]) {
      const field = text[name];
      if (field.value === field.defaultValue) continue;
      if (field.value.includes("{file:")) return invalid(field, t("模型字段不接受文件引用。", "Model fields can’t contain file references."));
      patch[name] = field.value;
    }
    if (format.value !== (saved?.responseFormat ?? "")) patch.responseFormat = format.value;
    for (const name of Object.keys(numbers) as (keyof typeof numbers)[]) {
      const field = numbers[name];
      if (!field.validity.badInput && field.value === field.defaultValue) continue;
      const value = field.valueAsNumber;
      if (name === "temperature") {
        if (!Number.isFinite(value) || value < 0 || value > 2) return invalid(field, t("请输入 0 到 2 之间的温度，已设置的温度不能直接清空。",
          "Enter a temperature from 0 to 2. Once set, it can’t be cleared."));
      } else if (!Number.isSafeInteger(value) || value < 0) {
        return invalid(field, t("请输入非负整数。已设置的限额可填 0 恢复默认。",
          "Enter a nonnegative integer. Enter 0 to reset a limit to its default."));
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
    const setMain = saved && enabled && main.checked && !main.defaultChecked;
    if (saved && !Object.keys(patch).length && !setMain) return form.inform();
    const changes = assignments ? assignments.read() : [];
    if (!changes) return;
    if (setMain) changes.push({ op: "set_binding", slot: "main", ref });
    if (!saved || Object.keys(patch).length) changes.unshift({ op: "put_model", provider_id: id, model_key: key, fields: patch });
    return changes;
  }
  function stage(ops: ConfigOperation[]) {
    for (const op of ops) {
      if (op.op === "put_model" && saved) {
        const limit = { ...saved.limit, ...op.fields.limit };
        Object.assign(saved, op.fields);
        if (op.fields.limit) saved.limit = limit;
        for (const [name, field] of Object.entries(flags)) {
          if (Object.hasOwn(op.fields, name)) field.querySelector('option[value=""]')?.remove();
        }
      }
      if (op.op === "set_binding" && op.slot === "main") main.disabled = true;
    }
  }
  return { ...form, operations, stage };
}
