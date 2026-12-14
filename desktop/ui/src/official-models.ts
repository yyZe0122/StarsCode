import { invalid, officialModelError } from "./first-setup";
import { localModels, productFor } from "./model-presets";
import { canDiscover, discoveredEfforts, localProduct, officialDiscovery } from "./official-discovery";
import { modelLabel, officialRows } from "./official-list";
import { editorForm, input, label } from "./provider-editor";
import { element } from "./turn";
import type { ConfigOperation, ConfigView, Negotiated, OfficialModel, OfficialProviderFields, ProviderView } from "./types";

export function createOfficialModels(provider: ProviderView, view: ConfigView,
  connection: () => Negotiated | undefined, requested = "") {
  const form = editorForm("官方模型目录", provider.id);
  const { fields } = form;
  // The paged catalog includes bindings. Only the selected config_get view
  // describes the full, ordered list this patch may replace.
  const saved = provider.model_ids ?? [];
  const prefix = provider.id + "/";
  const bound = new Set([view.main, ...Object.values(view.models ?? {})]
    .filter(ref => ref.startsWith(prefix)).map(ref => ref.slice(prefix.length)));
  const product = productFor(provider);
  const local = product ? localModels(product) : [];
  const checked = new Set(saved);
  const original = new Map(Object.entries(provider.model_efforts ?? {}));
  const efforts = new Map(original);
  const custom = input("", "可含斜线，如 vendor/model");
  const list = element("div", "", "official-models");
  const entries = new Map<string, HTMLInputElement>();
  const live = officialDiscovery({
    connection, saved: { provider, revision: view.saved_revision },
    product: () => localProduct(provider.driver, provider.auth_mode), models: render,
  });
  fields.append(live.root, element("p", "勾选要保留的模型。移出目录会清除对应强度，主模型和其他绑定不变。", "setup-hint"),
    list, label("手填模型 ID（不含实例前缀）", custom),
    element("p", "最多 128 项。离线建议来自官方文档，不代表账号权限。切换主模型请保存后返回「已添加」，点模型旁的「设为默认」。", "setup-hint"));
  if (requested && !saved.includes(requested)) {
    if (bound.has(requested) || local.includes(requested)) checked.add(requested);
    else custom.value = requested;
    form.changed();
  }
  render([]);

  function render(models: OfficialModel[]) {
    const available = new Map(models.map(model => [model.id, model]));
    const ids = new Set([...saved, ...bound, ...checked, ...available.keys(), ...local]);
    entries.clear();
    list.replaceChildren(...officialRows({
      driver: provider.driver!, models: Array.from(ids, id => available.get(id) ?? { id }), efforts,
      row(model) {
        const { id } = model;
        const toggle = element("input");
        toggle.type = "checkbox";
        toggle.checked = checked.has(id);
        toggle.oninput = () => {
          if (toggle.checked) checked.add(id);
          else checked.delete(id);
        };
        entries.set(id, toggle);
        const role = prefix + id === view.main ? "主模型" : bound.has(id) ? "已绑定" : "";
        const source = available.has(id) ? "官方发现" : saved.includes(id) || role ? "" : local.includes(id) ? "离线建议" : "草稿";
        return modelLabel(model, toggle, [saved.includes(id) && "已添加", role, source].filter(Boolean).join(" · "));
      },
      change(id, value) {
        if (value) {
          efforts.set(id, value);
          checked.add(id);
          entries.get(id)!.checked = true;
        } else efforts.delete(id);
      },
    }));
  }

  function operations(): ConfigOperation[] | undefined {
    const next: string[] = [];
    for (const [id, toggle] of entries) {
      if (!toggle.checked) continue;
      if (!saved.includes(id)) {
        const error = officialModelError(provider.driver!, id);
        if (error) return invalid(toggle, error);
      }
      next.push(id);
    }
    if (custom.value) {
      const error = officialModelError(provider.driver!, custom.value);
      if (error) return invalid(custom, error);
      if (next.includes(custom.value)) return invalid(custom, "此模型已勾选，无需重复添加。");
      next.push(custom.value);
    }
    if (next.length > 128) return form.inform("每个官方实例最多可添加 128 项，请先移出部分模型。");
    const patch: OfficialProviderFields = {};
    if (next.length !== saved.length || next.some((id, i) => id !== saved[i])) patch.model_ids = next;
    const preferences = new Map([...efforts].filter(([id]) => next.includes(id)));
    if (preferences.size !== original.size || [...preferences].some(([id, value]) => original.get(id) !== value)) {
      if (!canDiscover(connection())) return form.inform("本次连接无法保存推理强度，请重新连接后再保存。");
      const report = live.result();
      for (const [id, value] of preferences) {
        if (value !== original.get(id) && report?.state === "ok"
          && !report.models.some(model => model.id === id && model.efforts?.includes(value))) {
          return form.inform(id + " 未列出这个档位，请重新选择推理强度或沿用官方设置。");
        }
      }
      patch.model_efforts = Object.fromEntries(preferences);
    }
    const supported = discoveredEfforts(connection(), live.result(), next, provider.supported_efforts);
    if (supported) patch.supported_efforts = supported;
    if (!Object.keys(patch).length) return form.inform();
    return [{ op: "put_provider", provider_id: provider.id, fields: patch }];
  }
  return { ...form, operations, live };
}
