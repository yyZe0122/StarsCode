import { t, locale } from "./i18n";
import { budgetText, candidateText } from "./model-budget";
import { draftFields } from "./settings-draft";
import { config_get } from "./bridge";
import { bindingFields } from "./binding-editor";
import { invalid } from "./first-setup";
import { editorForm, input, label, row, select } from "./provider-editor";
import { addModels, firstModelNotice, httpProtocol, modelBindings, offer, values, type SavedCatalog } from "./settings-choices";
import { localModels, presetFor } from "./model-presets";
import { element } from "./turn";
import type { HttpModelChange } from "./provider-inspection";
import type { ConfigOperation, ConfigView, ModelFields } from "./types";

function numeric(value?: number, temperature = false) {
  const field = input(value?.toString(), temperature ? "0–2" : t("填 0 恢复默认", "Enter 0 to restore default"));
  // Number inputs turn incomplete text (e.g. "1e") into an empty value.
  field.inputMode = temperature ? "decimal" : "numeric";
  return field;
}

function capability(value?: boolean) {
  const field = select({ true: t("开启", "On"), false: t("关闭", "Off") });
  if (value === undefined) field.add(new Option(t("未指定（默认关闭）", "Unspecified (off by default)"), ""), 0);
  field.value = value?.toString() ?? "";
  return field;
}

export function effortChoices(supported: string[], value: string) {
  const levels = values(supported, t("继承默认", "Inherit default"));
  if (value && !supported.includes(value)) {
    levels.push({ value, label: value + t(" · 未核实", " · Unverified"), disabled: true });
  }
  return levels;
}

export function createModelEditor(id: string, key: string, view: ConfigView, {
  selected = key, catalog, discovered = [], saveLimits,
}: {
  selected?: string;
  catalog?: SavedCatalog | undefined;
  discovered?: readonly string[] | undefined;
  saveLimits?: (origin: ConfigView, change: HttpModelChange) => void;
} = {}) {
  const saved = structuredClone(view.model);
  const provider = view.provider!;
  const protocol = httpProtocol(provider);
  const chat = protocol === "openai-chat";
  const responses = protocol === "openai-responses";
  const openAI = chat || responses;
  const gemini = protocol === "gemini-generate-content";
  const ref = id + "/" + selected;
  const form = editorForm(saved ? t("编辑模型", "Edit model") : t("新建模型", "New model"), ref);
  const { fields } = form;
  if (key !== selected) fields.append(element("p", t("保存到模型键 · ", "Saved under model key · ") + key, "setup-hint"));
  const budget = element("section", "", "model-budget");
  let displayed: ConfigView | undefined;
  budget.hidden = true;
  function stale() {
    return form.hasDraft() || [text.id, numbers.contextWindow, numbers.maxTokens, numbers.context, numbers.output]
      .some(field => field.value !== field.defaultValue);
  }
  function syncButtons() {
    budget.querySelectorAll("button").forEach(button => { button.disabled = stale(); });
  }
  function showBudget(current?: ConfigView) {
    if (displayed === current) return syncButtons();
    displayed = current;
    budget.hidden = !current?.budget;
    budget.replaceChildren();
    if (!current?.budget) return;
    const heading = current.runtime_revision === current.saved_revision
      ? t("当前生效预算（Token）", "Current budget (tokens)") : t("已保存预算预览（Token）", "Saved budget preview (tokens)");
    budget.append(element("h3", heading), element("p", budgetText(current.budget)),
      element("p", t("预算不含未保存的修改。单次输出是本地请求上限，实际用量和服务端限制可能不同。",
        "Unsaved edits are excluded. The local output limit per request may differ from actual usage and service limits."), "setup-hint"));
    if (!current.candidates?.length || !current.model) return;
    const m = current.model;
    const fillWindow = !m.contextWindow && !m.limit?.context;
    const fillOutput = !m.maxTokens && !m.limit?.output;
    const offerSave = saveLimits && (fillWindow || fillOutput);
    budget.append(element("h3", current.budget.catalog_matched ? t("目录匹配", "Catalog match") : t("目录候选", "Catalog suggestions")));
    if (offerSave) budget.append(element("p", t("采用后，仅把未设置的限额保存为固定值。保留手填值和限额别名，API 模型 ID 不变。",
      "Save only unset limits as fixed values. Existing limits, limit aliases and the API model ID stay unchanged."), "setup-hint"));
    for (const c of current.candidates) {
      const line = element("div", "", "model-limit-choice");
      const description = candidateText(c);
      line.append(element("bdi", description));
      if (offerSave && Number.isSafeInteger(Number(c.context_window)) && Number.isSafeInteger(Number(c.max_tokens))) {
        const button = element("button", t("采用限额并保存", "Apply limits and save"), "quiet");
        button.type = "button";
        button.setAttribute("aria-label", button.textContent + " · " + description);
        button.onclick = event => {
          if (!event.isTrusted || event.detail > 1 || fields.disabled || button.disabled || displayed !== current || stale()) return;
          const patch: ModelFields = {};
          if (fillWindow) patch.contextWindow = Number(c.context_window);
          if (fillOutput) patch.maxTokens = Number(c.max_tokens);
          saveLimits(current, { provider_id: id, expected_revision: current.saved_revision,
            ops: [{ op: "put_model", provider_id: id, model_key: key, fields: patch }] });
        };
        line.append(button);
      }
      budget.append(line);
    }
    syncButtons();
  }
  fields.append(budget);
  const enabled = provider.enabled !== false;
  async function hasKey(model_key: string) {
    const params = { provider_id: id, model_key };
    const exact = catalog ? await catalog.get(params) : await config_get({ params });
    if (exact.state !== "editable" || exact.saved_revision !== view.saved_revision || exact.provider?.id !== id) throw new Error();
    return !!exact.model;
  }
  const main = element("input");
  main.type = "checkbox";
  const changeMain = label(t("同时设为主模型", "Also set as main model"), main);
  changeMain.className = "provider-replace";
  const current = element("p", t("当前主模型", "Current main model"), "setup-hint");
  if (view.main === ref) fields.append(current);
  else if (enabled) fields.append(changeMain);
  else fields.append(element("p", t("实例已停用，重新启用后才能设为默认主模型。", "This instance is disabled. Enable it before setting it as the main model."), "setup-hint"));
  const advanced = element("details");
  advanced.append(element("summary", t("高级参数 · 别名、API 模型 ID 与限额", "Advanced · Alias, API model ID and limits")));
  if (saved?.id && saved.id !== selected) {
    advanced.append(element("p", locale === "zh-CN"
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
  fields.addEventListener("input", syncButtons);
  showBudget(view);
  const flags = {
    nativeCompaction: capability(saved?.nativeCompaction), imageInput: capability(saved?.imageInput),
    imageOutput: capability(saved?.imageOutput), videoInput: capability(saved?.videoInput),
  };
  draftFields({ ...text, ...numbers, ...flags, format, main });
  advanced.append(row(label(t("显示名", "Display name"), text.name), label(t("API 模型 ID", "API model ID"), text.id)),
    label(t("温度", "Temperature"), numbers.temperature),
    row(label(t("上下文窗口", "Context window"), numbers.contextWindow), label(t("输出上限", "Output limit"), numbers.maxTokens)));
  const limits = element("details");
  limits.append(element("summary", t("限额别名", "Limit aliases")),
    element("p", t("仅在对应的窗口或上限为 0 或未填写时使用。",
      "Used only if the corresponding window or limit is zero or blank."), "setup-hint"),
    row(label("limit.context", numbers.context), label("limit.output", numbers.output)));
  advanced.append(limits);
  // Leave an invalid saved declaration accessible so it can be cleared.
  const repairing = view.state === "invalid";
  if (chat || repairing && currentFormat) advanced.append(label(t("响应格式", "Response format"), format));
  if (responses || repairing && saved?.nativeCompaction) fields.append(label(t("原生压缩", "Native compaction"), flags.nativeCompaction));
  const media = [];
  if (openAI || gemini || protocol === "anthropic-messages") media.push(label(t("图片输入", "Image input"), flags.imageInput));
  if (responses) media.push(label(t("图片输出", "Image output"), flags.imageOutput));
  if (gemini) media.push(label(t("视频输入", "Video input"), flags.videoInput));
  if (media.length) fields.append(element("h3", t("媒体能力", "Media capabilities")), row(...media));
  if (responses) fields.append(element("p", t("图片输出可按需绘图，可能另行计费。优先使用已分配的专用绘图模型。",
    "Image output enables on-demand drawing and may cost extra. A dedicated drawing model takes priority."), "setup-hint"));
  if (repairing) {
    advanced.open = true;
    limits.open = !!saved?.limit;
  }
  const preset = presetFor(provider);
  let keys: string[] = [];
  offer(text.id, t("API 模型 ID", "API model ID"), () =>
    values([selected, saved?.id ?? "", ...(catalog?.connection() ? keys : []), ...discovered, ...(preset ? localModels(preset) : [])],
      t("默认 · 使用引用中的模型段", "Default · Use the model part of the reference")), {
    async load(live) {
      if (!catalog) return;
      const page = await catalog.read();
      if (live()) keys = page.items.flatMap(item =>
        item.provider_id === id && item.model ? [item.model.slice(id.length + 1)] : []);
    },
  });
  const supported = new Map(Object.entries(provider.supported_efforts ?? {})).get(key) ?? [];
  const effort = text.reasoningEffort;
  const levels = effortChoices(openAI ? supported : [], effort.value);
  if (openAI || repairing && effort.value) {
    fields.append(label(t("推理强度", "Reasoning effort"), effort));
    offer(effort, t("推理强度", "Reasoning effort"), () => levels, { custom: openAI && !supported.length });
  }
  fields.append(advanced);
  for (const [name, field] of Object.entries(numbers)) {
    const temperature = name === "temperature";
    const context = name === "context" || name === "contextWindow";
    const common = temperature ? ["0", "0.2", "0.5", "0.7", "1", "1.5", "2"]
      : context ? ["8192", "32768", "65536", "128000", "200000", "262144", "1000000"] : ["1024", "2048", "4096", "8192", "16384", "32768", "65536", "131072"];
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
    id, ref, enabled, draws: () => responses && flags.imageOutput.value === "true",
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
  let checked = !!saved;
  let preserve: ReturnType<typeof modelBindings> | undefined;
  if (!saved) {
    const notice = element("div", t("正在核对原有绑定…", "Checking existing assignments…"), "setup-hint");
    fields.append(notice, bindings);
    const bound = modelBindings(view, id);
    async function passThrough() {
      if (catalog) {
        const instance = (await catalog.read()).items.find(item => item.provider_id === id);
        if (!instance) throw new Error();
        return instance.manual;
      }
      // Without config_catalog a valid binding resolves through one of the
      // two exact keys, or proves that the instance permits pass-through.
      const first = bound.keys().next().value;
      if (first) return !(await hasKey(first) || await hasKey(id + "/" + first));
    }
    void passThrough().then(manual => {
      if (manual) {
        preserve = bound;
        notice.replaceWith(firstModelNotice(preserve));
      } else if (bound.has(key)) {
        notice.textContent = t("该引用已绑定到带实例前缀的模型键，请打开原条目编辑。", "This reference already uses a provider-prefixed key. Edit that entry instead.");
        return;
      } else if (manual === undefined) {
        notice.textContent = t("若这是首个模型，添加后此实例将只接受目录中的模型。",
          "If this is the first model, the instance will accept only listed models.");
      } else notice.remove();
      checked = true;
    }, () => { notice.textContent = t("无法核对目录，请刷新设置。", "Couldn’t verify the catalog. Refresh settings."); });
  }

  function operations(): ConfigOperation[] | undefined {
    if (!checked) return form.inform(t("请先核对已保存的目录和绑定。", "Verify the saved catalog and assignments first."));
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
      if (field.value === field.defaultValue) continue;
      const value = /^(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?$/i.test(field.value) ? Number(field.value) : NaN;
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
    if (!saved || Object.keys(patch).length) changes.unshift(...addModels(id, key, patch, preserve));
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
  return { ...form, operations, stage, showBudget };
}
