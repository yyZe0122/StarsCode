import { agentCapabilities } from "./agent-capabilities";
import { commandModels } from "./acp-models";
import { offlineEffort } from "./effort";
import { t } from "./i18n";
import { invalid, officialModelError, officialPermissions } from "./first-setup";
import { localModels, productFor } from "./model-presets";
import { canDiscover, discoveredEfforts, localProduct, officialDiscovery } from "./official-discovery";
import { catalogRow, catalogTable, modelCatalog, officialRows } from "./official-list";
import type { ProviderConsole } from "./provider-console";
import { modelBindings, slotNames, type SavedSource } from "./settings-choices";
import { editorForm, input, label, officialFields } from "./provider-editor";
import { providerMetadata } from "./provider-metadata";
import { element } from "./turn";
import type {
  ConfigOperation, ConfigView, Negotiated, OfficialAccountReport, OfficialCLICheckReport, OfficialModel, OfficialProviderFields, ProviderView,
} from "./types";

export function createOfficialModels(provider: ProviderView, view: ConfigView,
  connection: () => Negotiated | undefined, workspace: () => string, requested = "",
  ui?: ProviderConsole, sourceOf: SavedSource = () => undefined) {
  if (provider.acp_profile === "local-command") return commandModels(provider, view, connection, workspace, requested, ui);
  const info = agentCapabilities(provider, connection);
  const form = editorForm(provider.display_name || provider.id);
  const { fields } = form;
  const permissions = ui ? undefined : officialPermissions(connection, provider);
  const metadata = providerMetadata(provider);
  const catalog = element("h3", t("模型目录", "Model catalog"));
  const help = element("span", "?", "setting-help");
  help.tabIndex = 0;
  help.title = t("最多 128 项。移出模型会清除对应强度，已有绑定保留。离线建议不代表账号权限。",
    "Up to 128 models. Removing a model clears its effort and keeps assignments. Offline suggestions don’t guarantee account access.");
  help.setAttribute("aria-label", help.title);
  catalog.append(help);
  const controls = element("fieldset");
  if (ui) {
    ui.connection.append(metadata.root, controls);
    ui.advanced.append(info.root);
  } else fields.append(metadata.root, info.root, permissions!.label, permissions!.hint, catalog);
  // The paged catalog includes bindings. Only the selected config_get view
  // describes the full, ordered list this patch may replace.
  const prefix = provider.id + "/";
  const bound = modelBindings(view, provider.id);
  const product = productFor(provider);
  const local = product ? localModels(product) : [];
  let canReuseEffort = false;
  const custom = input("", t("可含斜线，如 vendor/model", "Slashes allowed, e.g. vendor/model"));
  const models = modelCatalog(provider, custom, () => render(live.result()?.models ?? []));
  const { saved, checked, original, efforts, supported } = models;
  custom.className = "catalog-entry";
  const list = catalogTable(ui?.filters);
  const entries = new Map<string, HTMLInputElement>();
  const runtime = ui ? officialFields(controls, provider, connection, sourceOf, { ui, revision: view.saved_revision, render }) : undefined;
  const live = runtime?.live ?? officialDiscovery({
    connection, saved: { provider, revision: view.saved_revision },
    product: () => localProduct(provider.driver, provider.auth_mode), models: render,
  });
  const manual = label(t("手填模型 ID", "Custom model ID"), custom);
  if (ui) {
    const caption = element("span", manual.firstChild!.textContent!);
    caption.append(help);
    manual.firstChild!.replaceWith(caption);
    ui.catalog.append(live.root, manual, list.root);
  } else fields.append(live.root, manual, list.root);
  if (requested && !saved.includes(requested)) {
    if (bound.has(requested) || local.includes(requested)) checked.add(requested);
    else custom.value = requested;
    form.changed();
  }
  render([]);

  function render(models: OfficialModel[]) {
    canReuseEffort = canDiscover(connection());
    info.models(live.result());
    const available = new Map(models.map(model => [model.id, model]));
    const ids = new Set([...available.keys(), ...saved, ...bound.keys(), ...checked, ...local]);
    const report = live.result();
    const reported = report?.state === "ok" || report?.state === "empty";
    entries.clear();
    list.replace(officialRows({
      driver: provider.driver!, models: Array.from(ids, id => available.get(id) ?? {
        id, efforts: !reported && canReuseEffort ? supported.get(id)?.filter(level => offlineEffort(provider.driver!, level)) ?? [] : [],
      }), efforts,
      row(model) {
        const { id } = model;
        const toggle = element("input");
        toggle.type = "checkbox";
        toggle.value = id;
        toggle.checked = checked.has(id);
        toggle.defaultChecked = saved.includes(id);
        toggle.oninput = () => {
          if (toggle.checked) checked.add(id);
          else checked.delete(id);
        };
        entries.set(id, toggle);
        const main = prefix + id === view.main;
        const assigned = bound.get(id);
        const added = saved.includes(id);
        const role = assigned?.map(slot => slotNames[slot]).join(" · ") ?? "";
        const kind = available.has(id) ? "reported" : added || assigned ? "saved" : local.includes(id) ? "offline" : "draft";
        const source = kind === "reported" ? t("官方发现", "Reported") : kind === "saved" ? t("已保存", "Saved")
          : kind === "offline" ? t("离线建议", "Offline") : t("草稿", "Draft");
        const makeMain = !main && (added || assigned) && provider.enabled !== false ? ui?.makeMain(id) : undefined;
        return catalogRow(model, toggle, source, role, kind, prefix + id, makeMain);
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
    // Report order is for display. A refresh never reorders the saved IDs.
    const next = saved.filter(id => entries.get(id)!.checked);
    for (const [id, toggle] of entries) {
      if (!toggle.checked || saved.includes(id)) continue;
      const error = officialModelError(provider.driver!, id);
      if (error) return invalid(toggle, error);
      next.push(id);
    }
    if (custom.value) {
      const error = officialModelError(provider.driver!, custom.value);
      if (error) return invalid(custom, error);
      if (next.includes(custom.value)) return invalid(custom, t("此模型已勾选，无需重复添加。", "This model is already selected."));
      next.push(custom.value);
    }
    if (next.length > 128) return form.inform(t("每个官方实例最多可添加 128 项，请先移出部分模型。",
      "Each official instance can have up to 128 models. Remove some first."));
    const patch: OfficialProviderFields | undefined = runtime ? runtime.read() : permissions!.read();
    if (!patch) return;
    if (next.length !== saved.length || next.some((id, i) => id !== saved[i])) patch.model_ids = next;
    const report = live.result();
    const sameSource = !patch.driver && !patch.executable && !patch.auth_mode;
    const current = sameSource && report?.provider_id === provider.id && report.expected_revision === view.saved_revision
      && report.product === provider.driver ? report : undefined;
    const preferences = new Map([...efforts].filter(([id]) => next.includes(id)));
    if (preferences.size !== original.size || [...preferences].some(([id, value]) => original.get(id) !== value)) {
      if (!canDiscover(connection())) return form.inform(t("本次连接无法保存推理强度，请重新连接后再保存。",
        "This connection can’t save reasoning effort. Reconnect before saving."));
      for (const [id, value] of preferences) {
        if (value === original.get(id)) continue;
        const offline = sameSource && offlineEffort(provider.driver!, value) && supported.get(id)?.includes(value);
        if (!(current?.state === "ok" || current?.state === "empty"
          ? current.models.some(model => model.id === id && model.efforts?.includes(value)) : offline)) {
          return form.inform(id + t(" 未列出这个档位，请重新选择推理强度或沿用官方设置。",
            " didn’t list this reasoning level. Choose another level or use the program default."));
        }
      }
      patch.model_efforts = Object.fromEntries(preferences);
    }
    // A permissions-only edit must not replace saved levels with a discovery result.
    Object.assign(patch, metadata.read());
    if (patch.model_ids || patch.model_efforts) {
      const edited = next.filter(id => !saved.includes(id) || preferences.get(id) !== original.get(id));
      const levels = discoveredEfforts(connection(), current, next, Object.fromEntries(supported), edited);
      if (levels) patch.supported_efforts = levels;
    }
    if (!Object.keys(patch).length) return form.inform();
    return [{ op: "put_provider", provider_id: provider.id, fields: patch }];
  }
  function stage(ops: ConfigOperation[]) {
    metadata.stage();
    permissions?.stage();
    const op = ops[0];
    if (op.op === "put_provider") {
      runtime?.stage(op.fields as OfficialProviderFields);
      if (op.fields.driver || op.fields.executable || op.fields.auth_mode) supported.clear();
    }
    models.stage(ops);
  }
  let lastAccount: OfficialAccountReport | undefined;
  function version(cli?: OfficialCLICheckReport, account?: OfficialAccountReport) {
    info.version(cli);
    if (!account || account === lastAccount || account.provider_id !== provider.id || account.saved_revision !== view.saved_revision) return;
    const discovered = live.result();
    const signedOut = lastAccount?.state === "signed_out" || discovered?.state === "signed_out"
      && Date.parse(discovered.checked_at) < Date.parse(account.checked_at);
    lastAccount = account;
    if (signedOut && account.state === "ok") void live.update(true);
  }
  return { ...form, operations, live, stage, removal: models.removal, version,
    ...(runtime && { permissionBlocked: runtime.permissionBlocked }),
    modelIds: () => [...checked, ...(custom.value ? [custom.value] : [])],
    syncConnection() {
      if (canReuseEffort !== canDiscover(connection())) render(live.result()?.models ?? []);
      permissions?.show(provider.driver!);
      runtime?.show();
      info.render();
    },
  };
}
