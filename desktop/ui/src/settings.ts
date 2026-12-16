import { t, locale } from "./i18n";
import { managedByProgram } from "./acp-command";
import { config_apply, config_get, config_init, credential_set, type WriteGuard } from "./bridge";
import { createBindingEditor, drawingNotice } from "./binding-editor";
import { createCredentialEditor, credentialBindings, submittedBindings } from "./credential-editor";
import { createFirstSetup, firstTurnHint, permissionNames } from "./first-setup";
import { createModelEditor } from "./model-editor";
import type { createModelPicker } from "./model-picker";
import { createOfficialModels } from "./official-models";
import { createProviderEditor, references } from "./provider-editor";
import { createSettingsDirectory } from "./settings-directory";
import { createSettingsInspections } from "./settings-inspections";
import { savedCatalog, type SavedCatalog } from "./settings-choices";
import type { ModelCreationRequest } from "./model-choice";
import { element } from "./turn";
import type {
  BridgeError, ConfigApplyParams, ConfigDiagnostic, ConfigGetParams, ConfigInitParams, ConfigView, ConfigWriteReceipt,
  ConnectionState, Negotiated, OfficialCLICheckReport, OfficialModelsDiscoverReport,
} from "./types";
import "./settings.css";

function byId<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

function message(node: HTMLElement, text: string) {
  node.textContent = text;
  node.hidden = !text;
}

const diagnostics: Record<ConfigDiagnostic["code"], string> = {
  invalid_json: t("JSON 格式错误", "Invalid JSON"),
  duplicate_key: t("存在重复的键", "Duplicate key"),
  invalid_fields: t("配置字段或模型绑定无效", "Invalid configuration field or model binding"),
  invalid_env: t("环境变量文件格式错误", "Invalid environment file format"),
};

function renderOverview(view: ConfigView) {
  const { diagnostic, runtime_revision, restart_required, models } = view;
  const where = diagnostic?.offset ? (locale === "zh-CN" ? `，字节位置 ${diagnostic.offset}` : `, byte offset ${diagnostic.offset}`) : "";
  const remedy = diagnostic?.code === "invalid_fields" ? t("可修复能定位的实例、模型和绑定，其余问题请手动修复原文件后刷新。",
    "You can repair identifiable instances, models and bindings here. Fix other issues in the original file, then refresh.")
    : t("请手动修复原文件后刷新。", "Fix the original file, then refresh.");
  message(byId("settings-diagnostic"), diagnostic
    ? `${diagnostic.file} · ${diagnostics[diagnostic.code]}${where}${t("。", ". ")}${remedy}` : "");
  byId("settings-file").textContent = view.active_file ?? t("无", "None");
  byId("settings-runtime").textContent = view.state === "invalid" ? t("请先修复当前配置，新对话不会回退到旧版本",
    "Fix the current configuration first. New conversations won’t fall back to an older version.")
    : runtime_revision === null ? t("当前版本待加载，新对话按保存的配置核验",
      "Current version not loaded yet. New conversations are checked against the saved configuration.")
    : t("已加载当前版本，已有会话保留原绑定",
      "Current version loaded. Existing conversations keep their bindings.");
  byId("settings-restart").textContent = restart_required ? t("需要重启才能生效", "Restart required") : t("无需重启", "No restart required");
  byId("settings-restart").classList.toggle("restart", restart_required);
  byId("settings-saved-revision").textContent = view.saved_revision;
  byId("settings-runtime-revision").textContent = runtime_revision ?? t("尚未加载", "Not loaded");
  byId("binding-main").textContent = view.main || t("未配置", "Not configured");
  for (const slot of ["subagent", "compact", "web", "image"] as const) {
    byId("binding-" + slot).textContent = models?.[slot] || t("未指定", "Unspecified");
  }
  byId("binding-image-notice").textContent = drawingNotice;
}

function canEdit(view: ConfigView) {
  return view.state === "editable" || view.diagnostic?.code === "invalid_fields";
}

function additionSummary(params: ConfigInitParams | ConfigApplyParams) {
  const catalogMain = (ref: string) => locale === "zh-CN"
    ? `已将 ${ref} 加入官方模型目录并设为主模型。`
    : `Added ${ref} to the official model catalog and set it as the main model.`;
  const main = (ref: string) => locale === "zh-CN"
    ? `已将 ${ref} 设为主模型。` : `${ref} is now the main model.`;
  const added = (ref: string) => locale === "zh-CN"
    ? `已添加模型 ${ref}，原主模型不变。` : `Added ${ref}. The main model is unchanged.`;
  if ("provider" in params) {
    const fields = params.provider.fields;
    if (fields.model_ids) return catalogMain(params.main);
    return main(params.main) + (fields.driver ? t("本次未写入官方模型目录。", " No changes were made to the official model catalog.") : "");
  }
  const [connection, model] = params.ops;
  if (connection.op === "put_provider" && connection.fields.model_ids) {
    const ref = connection.provider_id + "/" + connection.fields.model_ids[0];
    return model?.op === "set_binding" ? catalogMain(ref) : added(ref);
  }
  if (model?.op === "set_binding") return main(model.ref);
  if (model?.op === "put_model") return added(model.provider_id + "/" + model.model_key);
  return connection.op === "put_provider" ? (locale === "zh-CN"
    ? `仅添加了连接 ${connection.provider_id}，未保存模型。原主模型不变。`
    : `Added only the connection ${connection.provider_id}. No model was saved. The main model is unchanged.`) : t("配置已保存。", "Configuration saved.");
}

const errors = new Map([
  ["config_conflict", t("配置或凭据文件已变化，未覆盖现有内容。",
    "Configuration or credentials changed. Existing content was not overwritten.")],
  ["config_exists", t("已有配置文件，无法再次创建。",
    "A configuration file already exists. Can’t create another.")],
  ["config_unsafe", t("文件不符合安全要求，请检查文件类型和权限。",
    "The file failed a safety check. Check the file type and permissions.")],
  ["config_io_error", t("无法读写配置，请检查文件和访问权限。",
    "Can’t read or write the configuration. Check the file and permissions.")],
  ["config_invalid", t("配置无效，请检查实例、模型参数和全部用途绑定。HTTP 实例有模型目录时，引用必须命中目录。",
    "Invalid configuration. Review instance settings, model parameters and all assignments. References to an HTTP instance with a model catalog must match a catalog entry.")],
  ["config_in_use", t("实例或模型仍被引用，请核对已保存的绑定。",
    "The instance or model is still in use. Review saved bindings.")],
  ["credential_invalid", t("凭据目标、键名或值无效。请核对引用，值须为非空单行且无首尾空白。",
    "Invalid credential target, key or value. Check the reference. Use a nonempty, single-line value without surrounding whitespace.")],
  ["credential_in_use", t("此键还有其他引用。请先解除共享或改绑到独立的键。",
    "Other references use this key. Remove sharing or bind a separate key first.")],
  ["idempotency_full", t("本机 Core 的写入记录已满，本次未保存。请在活动任务结束并重启 Core 后重试。",
    "The local Core’s write history is full. Changes weren’t saved. Wait for active tasks to finish, restart Core and try again.")],
  ["request_id_conflict", t("请求编号已用于其他操作，本次未保存。请刷新配置后重试。",
    "This request ID was used for another action. Changes weren’t saved. Refresh the configuration and try again.")],
  ["invalid_argument", t("请检查配置字段和引用格式。", "Check the configuration fields and reference format.")],
  ["unsupported_command", t("本次连接不支持配置管理。",
    "Configuration management isn’t available on this connection.")],
  ["instance_changed", t("本机 Core 已更换。", "The local Core has changed.")],
  ["write_not_submitted", t("本次操作未提交，请核对连接和设置后重新确认。",
    "Action not submitted. Check your connection and settings, then confirm again.")],
  ["run_unresolved", t("保存结果未知，请勿重复提交。", "Save outcome unknown. Don’t submit again.")],
  ["not_connected", t("本机 Core 未连接。", "Not connected to the local Core.")],
  ["closed", t("连接已关闭。", "Connection closed.")],
  ["random_failed", t("未能生成请求 ID，本次未提交。",
    "Couldn’t generate a request ID. Nothing was submitted.")],
  ["slow_consumer", t("本机连接繁忙。", "The local connection is busy.")],
  ["core_closing", t("本机 Core 正在关闭。", "The local Core is shutting down.")],
]);

type SaveResult =
  | { instance: string; receipt: ConfigWriteReceipt; summary: string }
  | { instance: string; message: string; verify: boolean };

type Draft = Omit<ReturnType<typeof createProviderEditor>, "live" | "syncConnection" | "permissionBlocked"> & {
  live?: {
    stop(): void;
    update(discover?: boolean, reuse?: OfficialModelsDiscoverReport): void | Promise<void>;
    result(): OfficialModelsDiscoverReport | undefined;
  };
  syncConnection?(): void;
  permissionBlocked?(): boolean;
  version?(report?: OfficialCLICheckReport): void;
  modelIds?(): string[];
};

type Editor = Draft & {
  params: ConfigGetParams;
  instance: string;
  revision: string;
  deleting: boolean;
  officialModels: boolean;
};

// Use only known error codes and the request ID, never an exception or peer detail.
function problem(error: unknown, writing: boolean, uncertain = t("保存结果未知，请勿重复提交。", "Save outcome unknown. Don’t submit again.")) {
  const failure = error as BridgeError | null;
  const code = failure?.code ?? "";
  const id = failure?.request_id;
  const description = errors.get(code);
  const unknown = writing && (!description || code === "run_unresolved");
  const conflict = ["config_conflict", "config_exists", "instance_changed"].includes(code);
  const verify = unknown || (writing && conflict);
  const reason = unknown ? uncertain : description ?? t("无法读取本机配置，请刷新。", "Can’t read local settings. Refresh to try again.");
  const request = id && /^[A-Za-z0-9_.:-]{1,64}$/.test(id) ? (locale === "zh-CN" ? `\n请求 ID  ${id}` : `\nRequest ID  ${id}`) : "";
  return { message: reason + request, verify, unknown, conflict };
}

export function createSettings(links: ReturnType<typeof createModelPicker>["links"],
  refreshModels: () => void, first: () => void, page: (add: boolean, title: string) => void,
  workspace: () => string) {
  const panel = byId<HTMLDialogElement>("settings-panel");
  const title = byId("settings-title");
  const providers = byId<HTMLButtonElement>("settings-providers");
  const existing = byId<HTMLButtonElement>("settings-manage");
  const body = byId("settings-body");
  const providersOpen = () => panel.open && !body.hidden;
  const status = byId("settings-status");
  const feedback = byId("settings-result");
  const refresh = byId<HTMLButtonElement>("settings-refresh");
  const back = byId<HTMLButtonElement>("settings-back");
  const dismiss = byId<HTMLButtonElement>("settings-dismiss");
  const save = byId<HTMLButtonElement>("settings-save");
  let catalog: SavedCatalog | undefined;
  let creation: {
    request: ModelCreationRequest;
    finish(model?: string): void;
    ref?: string;
    unconfirmed: Set<ReturnType<typeof credentialBindings>[number]>;
  } | undefined;
  const selected = element("select");
  const selectLabel = element("label", t("保存后选用", "Use after saving"), "model-return");
  selectLabel.append(selected);
  selected.oninput = event => {
    selected.setCustomValidity("");
    event.stopPropagation();
  };
  function sourceOf() { return catalog; }
  function reuse(id: string) {
    if (!providersOpen() || !adding || setup.dirty() || creation || reading || writing || needsCheck()) return;
    closeEditor();
    result = undefined;
    void load(false, { provider_id: id }, "reuse");
  }
  const form = byId<HTMLFormElement>("setup-form");
  const setup = createFirstSetup(form, () => providersOpen() && !form.hidden && !reading && !writing
    && !needsCheck() && setupCurrent() ? ack : undefined, references, sourceOf, reuse, () => !!creation);
  const directory = byId<HTMLFieldSetElement>("settings-directory");
  const host = byId("settings-editor");
  const bindings = byId<HTMLButtonElement>("settings-edit-bindings");
  const manage = element("button", t("管理本地凭据", "Manage local credentials"), "quiet settings-manage");
  const editInstance = element("button", t("编辑实例", "Edit instance"), "quiet settings-manage");
  const remove = element("button", "", "quiet settings-remove");
  const comparison = element("div", "", "provider-comparison");
  const showDirectory = createSettingsDirectory(directory, (params, create) => {
    if (!providersOpen() || reading || writing || editor || credentials || adding || needsCheck()) return;
    result = undefined;
    void load(false, params, create ? "create" : "select");
  }, () => {
    if (!providersOpen() || !ack || reading || writing || editor || credentials || adding || needsCheck()
      || view?.state !== "editable") return;
    result = undefined;
    startAdding(ack, view);
    render();
    setup.focus();
  }, model => {
    if (!providersOpen() || !view || view.state !== "editable" || reading || writing || needsCheck()) return;
    result = undefined;
    void load(false, {}, "bindings", model);
  });
  const inspections = createSettingsInspections(byId("settings-overview"), directory);
  let editor: Editor | undefined;
  let adding: { instance: string; revision: string; initial: boolean } | undefined;
  let enterAdd = false;
  let directAdd = false;
  let origin: HTMLElement | undefined;
  let credentials: ReturnType<typeof createCredentialEditor> | undefined;
  // Inspection capabilities are independent of the configuration write guard.
  let connection: Negotiated | undefined;
  let ack: Negotiated | undefined;
  let unavailable = "";
  let view: ConfigView | undefined;
  let catalogRevision: string | undefined;
  let reading = false;
  let generation = 0;
  let discoverOnLoad = false;
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) discoverOnLoad = false;
    if (!form.hidden) setup.update();
    void editor?.live?.update();
  });
  let readError = "";
  let writing = false;
  let result: SaveResult | undefined;
  let prompted = false;

  // A failed read can clear the editor's view. Keep the last observed
  // revision until a different version or an uncertain write invalidates it.
  function observeRevision(revision?: string) {
    const changed = revision === undefined || catalogRevision !== undefined && catalogRevision !== revision;
    catalogRevision = revision;
    if (changed) refreshModels();
  }

  function updateReturnModel() {
    if (!creation || !editor?.modelIds) return;
    const ids = new Set(editor.modelIds());
    const previous = selected.options.length > 2 ? selected.value : "";
    selected.replaceChildren(new Option(t("请选择一个模型", "Choose one model"), ""));
    for (const id of ids) selected.add(new Option(id, id));
    selected.value = ids.size === 1 ? selected.options[1].value : ids.has(previous) ? previous : "";
    selected.setCustomValidity("");
  }
  function edited() {
    showDraft();
    if (result && "receipt" in result) {
      result = undefined;
      message(feedback, "");
    }
  }
  form.addEventListener("input", edited);
  host.addEventListener("input", () => {
    updateReturnModel();
    edited();
  });

  function startAdding(owner: Negotiated, next: ConfigView, id = "") {
    adding = { instance: owner.instance_id, revision: next.saved_revision, initial: next.state === "missing" };
    setup.begin(adding.initial, id);
    body.scrollTop = 0;
  }

  function setupCurrent() {
    return !!adding && adding.instance === ack?.instance_id && view?.state === (adding.initial ? "missing" : "editable")
      && adding.revision === view.saved_revision;
  }

  function needsCheck() {
    return result !== undefined && "verify" in result && result.verify;
  }

  function hasDraft() {
    return !!credentials || !!adding && setup.dirty()
      || !!editor && (editor.dirty() || editor.deleting || !!editor.params.model_key && !view?.model);
  }

  function matches(draft: Editor, next: ConfigView) {
    return draft.instance === ack?.instance_id && draft.revision === next.saved_revision && canEdit(next);
  }

  function editorConnection() {
    return providersOpen() && editor && !editor.deleting && view && matches(editor, view)
      && !reading && !writing && !needsCheck() ? ack : undefined;
  }

  function renderInspections(discover: boolean) {
    inspections.dispose();
    if (!providersOpen() || !connection || reading || writing) return;
    const owner = connection;
    const token = generation;
    const current = () => providersOpen() && connection === owner && token === generation && (!creation || creation.request.current());
    const draft = editor;
    const provider = view?.provider;
    if (!ack || !view || !provider || !draft || draft.params.provider_id !== provider.id || draft.params.model_key
      || draft.deleting || draft.dirty() || credentials || needsCheck() || !matches(draft, view)) {
      return inspections.show(owner, current);
    }
    const target = { provider_id: provider.id, expected_revision: view.saved_revision, official: !!provider.driver };
    if (view.state !== "editable") return inspections.show(owner, current, target);
    inspections.show(owner, current, {
      ...target, provider, discover, ...(catalog && { catalog }), ...(draft.version && { version: draft.version }),
      onSelect(model_key, saved_revision, discovered, configured = false) {
        if (!current() || draft !== editor || draft.dirty() || credentials || needsCheck() || saved_revision !== draft.revision) return;
        void load(false, { provider_id: provider.id, model_key }, { revision: saved_revision, discovered, configured });
      },
    });
  }

  for (const fields of [host, form]) {
    fields.addEventListener("input", inspections.invalidate);
    // Adding or withdrawing a header changes the draft without an input event.
    fields.addEventListener("click", event => {
      if ((event.target as Element).closest(".provider-references + button, .provider-reference > button")) {
        inspections.invalidate();
        edited();
      }
    });
  }

  // A refresh never rebases a patch. Keep the original controls and show
  // the latest projection separately until the user leaves the old draft.
  function compare(draft: Editor, next: ConfigView, verify: boolean) {
    comparison.replaceChildren();
    const stale = !matches(draft, next);
    if (stale) comparison.append(element("p", t("版本或连接已变化。已保留草稿，请核对后返回目录重新打开。",
      "The version or connection changed. Your draft is retained. Review it, then return to the list and reopen."), "warning"));
    if (!stale && !verify) return;
    if (!draft.params.provider_id) {
      if (canEdit(next)) comparison.append(element("p", t("请核对上方已保存的绑定。", "Review the saved bindings above.")));
      return;
    }
    if (!next.provider) {
      comparison.append(element("p", next.state === "editable" ? t("当前文件中没有此实例。", "This instance isn’t in the current file.") : t("当前配置无法定位此实例。",
        "Can’t locate this instance in the current configuration.")));
      return;
    }
    const key = draft.params.model_key;
    if (key && !next.model) {
      comparison.append(element("p", t("当前文件中没有此模型条目。", "This model isn’t in the current file.")));
      return;
    }
    const details = element("details");
    if (draft.officialModels && next.provider.driver) {
      const ids = next.provider.model_ids ?? [];
      const efforts = new Map(Object.entries(next.provider.model_efforts ?? {}));
      const supported = new Map(Object.entries(next.provider.supported_efforts ?? {}));
      const rows = ids.map(id => [id, efforts.has(id) && t("推理强度 ", "Reasoning effort ") + efforts.get(id),
        supported.has(id) && t("可选 ", "Available ") + supported.get(id)!.join(t("、", ", "))].filter(Boolean).join(" · "));
      details.append(element("summary", t("核对已保存的官方模型目录（只读）", "Review saved official model catalog (read-only)")),
        element("p", t("连接权限 · ", "Connection permissions · ") + (next.provider.acp_profile === "local-command"
          ? [managedByProgram, next.provider.acp_mode].filter(Boolean).join(" · ") : permissionNames[next.provider.permission_mode ?? "full"])),
        element("p", rows.join("\n") || t("目录为空。", "Empty catalog.")));
      comparison.append(details);
      return;
    }
    const latest = key ? createModelEditor(next.provider.id, key, next) : createProviderEditor(next.provider.id, next.provider, () => ack);
    latest.fields.disabled = true;
    latest.heading.textContent = key ? next.provider.id + "/" + key : next.provider.id;
    details.append(element("summary", key ? t("核对已保存的模型（只读）", "Review saved model (read-only)") : t("核对已保存的实例（只读）", "Review saved instance (read-only)")), latest.fields);
    comparison.append(details);
  }

  function outcome() {
    if (!result) return "";
    if ("message" in result) {
      const previous = ack && ack.instance_id !== result.instance ? t("先前 Core 的保存请求\n", "Save request from the previous Core\n") : "";
      const next = credentials ? t("请先核实凭据目标。确认后可重新输入，无需再次保存配置。",
        "Verify the credential target first. You can reenter the value without saving the configuration again.")
        : t("请先核实配置，再决定下一步。", "Verify the configuration before continuing.");
      return previous + result.message + (result.verify ? "\n" + next : "");
    }
    if (ack?.instance_id !== result.instance) return t("先前的 Core 已确认操作，请核对当前配置。\n",
      "The previous Core confirmed the action. Verify the current configuration.\n") + result.summary;
    if (view && view.saved_revision !== result.receipt.saved_revision) return result.summary + t("保存后文件又有变化，以下为当前配置。",
      " The file changed again after saving. Current settings are shown below.");
    return result.summary + (result.receipt.restart_required ? t("重启 Core 后生效。", " Changes take effect after Core restarts.")
      : t("\n新对话使用已保存的配置。已有会话保留原绑定，仅轮换密钥时下轮使用新值，进程环境变量优先。",
        "\nNew conversations use the saved settings. Existing ones keep their bindings. If you only rotate a key, the next turn uses the new value. Process environment variables take priority."));
  }

  function showDraft() {
    const dirty = (editor?.dirty() || adding && setup.dirty() || credentials?.hasSecret()) && !writing && !needsCheck();
    message(byId("settings-draft"), dirty ? t("未保存", "Unsaved")
      + (credentials?.hasSecret() || adding && setup.hasSecret() ? t(" · 离开会清空密钥", " · Leaving clears the key") : "") : "");
  }

  function render(discover = false) {
    const editing = !!editor || !!credentials || !!adding;
    const missing = view?.state === "missing";
    const first = adding?.initial && setupCurrent();
    const check = needsCheck();
    const busy = reading || writing;
    const restart = view?.restart_required ?? (result && "receipt" in result
      && result.instance === ack?.instance_id && result.receipt.restart_required);
    const badge = writing ? t("保存中", "Saving") : check ? t("待核实", "Verify") : readError ? t("读取失败", "Load failed")
      : missing ? t("待设置", "Setup needed") : view?.state === "invalid" ? t("需修复", "Needs repair") : restart ? t("需重启", "Restart needed") : "";
    byId("settings-badge").textContent = badge;
    const canInspect = connection?.capabilities.some(name => name === "provider_probe" || name === "provider_models_discover"
      || name === "official_cli_check" || name === "model_metadata_refresh");
    const canBrowse = connection?.capabilities.includes("config_catalog") ?? false;
    const access = !connection ? t("未连接", "Disconnected")
      : !ack ? canBrowse ? t("目录只读", "Read-only catalog") : canInspect ? t("仅可检查", "Checks only") : t("无配置管理权限", "No configuration access") : "";
    const state = [badge || (reading ? t("读取中", "Loading") : ""), access, !busy && !check && hasDraft() && t("继续编辑", "Keep editing")].filter(Boolean).join(" · ");
    const providerState = byId("settings-provider-state");
    providerState.textContent = links.state.textContent = state;
    providerState.classList.toggle("warning", check || !!readError || !!restart);
    providers.disabled = links.add.disabled = !ack;
    existing.disabled = links.manage.disabled = !ack && !canBrowse && !canInspect && !editing && !writing && !result;
    if (providersOpen()) {
      page(!!adding || enterAdd, adding?.initial ? t("首次设置", "First setup") : adding || enterAdd ? t("添加模型", "Add model")
        : credentials ? t("本地凭据", "Local credentials")
        : editor?.officialModels && view?.provider?.acp_profile === "local-command" ? t("程序与模型", "Program and models")
        : editor?.officialModels ? t("官方模型目录", "Official model catalog") : editor?.params.model_key ? t("模型设置", "Model settings")
        : editor?.params.provider_id ? t("连接设置", "Connection settings")
        : editor ? t("默认模型与用途", "Default model and assignments") : t("已添加的连接与模型", "Saved connections and models"));
    }
    feedback.classList.toggle("warning", !!result && "message" in result);
    message(feedback, outcome());
    const stale = adding && !setupCurrent() ? t("版本或连接已变化。请核对草稿后返回，重新打开设置。",
      "The version or connection changed. Review your draft, then go back and reopen settings.") : "";
    const readOnly = !ack && canBrowse && !editing && !check && !busy;
    const readOnlyModels = !!editor?.officialModels && !ack?.capabilities.includes("official_local_auth");
    const hint = readOnly ? t("本次连接没有配置管理权限，已添加的模型仅供查看。",
      "No configuration management permission. Saved models are read-only.")
      : writing ? t("正在等待保存回执…", "Waiting for save confirmation…")
      : reading ? t("正在读取本机配置…", "Reading local settings…") : unavailable || readError || stale
      || (readOnlyModels ? t("官方模型目录只读。请重新连接支持 official_local_auth 的 Core 后保存。",
        "The official model catalog is read-only. Reconnect to a Core that supports official_local_auth before saving.") : "");
    message(status, hint || (first ? t("首次添加的模型将用作主模型。可稍后配置，添加不会发送任务。",
      "Your first model becomes the main model. You can set it up later. Adding it won’t send a task.") : ""));
    status.classList.toggle("warning", !!readError || !!stale || readOnlyModels);
    byId("settings-overview").hidden = !readOnly && (!view || (missing && !view.runtime_revision));
    byId("settings-versions").hidden = !view;
    byId("settings-diagnostic").hidden = !view?.diagnostic;
    byId("settings-file").parentElement!.hidden = !view;
    if (!reading && !editing) {
      origin = undefined;
      directAdd = false;
    }
    if (!directory.hidden && (busy || editing) && document.activeElement instanceof HTMLElement
      && (directory.contains(document.activeElement) || document.activeElement === bindings || document.activeElement === providers)) {
      origin = document.activeElement;
    }
    byId("settings-bindings").hidden = (editing && !comparison.childElementCount) || !view || missing
      || view.diagnostic?.code === "invalid_json" || view.diagnostic?.code === "duplicate_key";
    bindings.hidden = !!creation || editing || !view || !canEdit(view);
    bindings.disabled = busy || check;
    directory.disabled = busy || check;
    const directoryView = readOnly ? "readonly" : !editing && !check && !busy && view && canEdit(view) ? view : undefined;
    showDirectory(providersOpen() && !creation ? directoryView : undefined, canBrowse,
      providersOpen() && !!origin && (reading || editing));
    host.hidden = !editor && !credentials;
    const initial = adding?.initial && (!view || missing);
    back.hidden = !providersOpen() || !creation && (!editing && !enterAdd && !origin || !!initial || directAdd);
    back.textContent = creation ? t("取消选用", "Cancel selection") : t("返回", "Back");
    back.disabled = writing || check;
    dismiss.hidden = !back.hidden;
    dismiss.textContent = writing || check ? t("暂时关闭", "Close for now") : initial ? t("稍后配置", "Set up later")
      : directAdd ? t("返回", "Back") : t("完成", "Done");
    if (editor) {
      const current = editorConnection();
      editor.fields.hidden = !!creation && !editor.officialModels && !editor.params.model_key;
      editor.fields.disabled = busy || check || !view || !matches(editor, view) || readOnlyModels || (!!(editor.syncConnection || editor.live) && !current);
      if (!current) editor.live?.stop();
      else {
        editor.syncConnection?.();
        void editor.live?.update();
      }
    }
    if (credentials) {
      credentials.fields.disabled = busy || check || !view || !ack || !providersOpen();
      if (credentials.fields.disabled) credentials.clear();
    }
    if (!view) comparison.replaceChildren();
    form.hidden = !adding;
    byId<HTMLFieldSetElement>("setup-fields").disabled = busy || check || !ack || !setupCurrent();
    save.hidden = form.hidden && !editor;
    save.disabled = !providersOpen() || busy || check || !ack || !view || (editor ? !matches(editor, view) : !setupCurrent());
    if (editor) {
      save.textContent = editor.deleting
        ? editor.params.model_key ? t("确认删除模型", "Confirm model deletion") : t("确认删除实例", "Confirm instance deletion")
        : editor.officialModels && view?.provider?.acp_profile === "local-command" ? t("保存模型与模式", "Save models and mode")
        : editor.officialModels ? t("保存目录与权限", "Save catalog and permissions")
        : editor.params.model_key ? t("保存模型", "Save model")
        : editor.params.provider_id ? t("保存实例", "Save instance") : t("保存绑定", "Save bindings");
      remove.textContent = editor.params.model_key ? t("删除模型…", "Delete model…") : t("删除实例…", "Delete instance…");
    } else if (!form.hidden) setup.update();
    editInstance.hidden = !!creation;
    if (creation && editor) {
      save.hidden = editor.fields.hidden;
      save.textContent = t("保存并选用", "Save and use");
    }
    if (creation?.ref && credentials) {
      save.hidden = false;
      save.textContent = t("完成并选用", "Finish and use");
      save.disabled = busy || check || !ack || !view || creation.unconfirmed.size > 0;
      if (!hint && creation.unconfirmed.size) {
        const keys = Array.from(creation.unconfirmed, binding => binding.key).join(t("、", ", "));
        message(status, t("以下凭据尚未确认保存，核对后再选用或取消返回。", "These credentials have no confirmed save. Verify them or cancel. ") + keys);
      }
    }
    save.classList.toggle("deleting", !!editor?.deleting);
    editInstance.disabled = save.disabled;
    if (readOnlyModels || editor?.permissionBlocked?.()) save.disabled = true;
    remove.hidden = !!creation || !editor?.params.provider_id || editor.officialModels || editor.deleting || !(editor.params.model_key ? view?.model : view?.provider);
    manage.disabled = remove.disabled = save.disabled;
    refresh.hidden = !ack && !check;
    refresh.disabled = busy || !ack;
    refresh.textContent = check ? credentials ? t("核实凭据目标", "Verify credential target") : t("核实配置", "Verify configuration") : t("刷新", "Refresh");
    showDraft();
    renderInspections(discover);
    if (providersOpen() && !panel.contains(document.activeElement)) title.focus();
  }

  function open(add: boolean, shortcut = false) {
    if (providersOpen()) {
      if (writing || needsCheck()) return title.focus();
      if (!add) {
        if (adding?.initial && setupCurrent()) return setup.focus();
        if (editor || adding || credentials || enterAdd || origin) return returnToList();
        return title.focus();
      }
      if (reading) return title.focus();
      if (adding) return setup.focus();
      closeEditor();
    }
    body.hidden = byId("settings-actions").hidden = false;
    body.scrollTop = 0;
    enterAdd = add && !!ack && !editor && !credentials && !writing && !needsCheck();
    directAdd = shortcut && enterAdd;
    if (ack && !reading && !writing && !needsCheck()) void load();
    else render();
    if (!form.hidden && !reading && !writing && !needsCheck()) setup.focus();
    else title.focus();
  }

  // One read per ACK at a time. A reconnect invalidates even a same-instance
  // read, but never clears a draft or resolves an outstanding write.
  async function load(verify = false, params: ConfigGetParams = credentials?.params ?? editor?.params ?? {},
    intent: "open" | "select" | "reuse" | "create" | "bindings" | "delete"
      | { revision: string; instance?: true; discovered?: readonly string[]; configured?: boolean } = "open", mainModel?: string) {
    if (!ack || reading || writing) return;
    const owner = ack;
    if (!form.hidden) setup.clear();
    const token = ++generation;
    const editProgram = typeof intent === "object" && intent.instance;
    const reuse = editProgram ? editor?.live?.result() : undefined;
    discoverOnLoad = !document.hidden && (intent === "create" || intent === "select" || !!editProgram);
    reading = true;
    readError = "";
    render();
    const previous = editor;
    const previousSetup = adding;
    const candidate = typeof intent === "object";
    try {
      let next = await config_get({ params });
      if (token !== generation) return;
      observeRevision(next.saved_revision);
      const { provider_id } = params;
      let { model_key } = params;
      if (intent === "reuse" && (next.state !== "editable" || next.provider?.id !== provider_id
        || !creation && view?.saved_revision !== next.saved_revision)) {
        throw { code: "config_conflict" };
      }
      if (mainModel && view?.saved_revision !== next.saved_revision) throw { code: "config_conflict" };
      // An editor switch requires a clean draft and the same saved version,
      // even when only the local credentials changed.
      if (candidate && (!providersOpen() || owner !== ack || !previous || previous !== editor || previous.dirty()
        || credentials || needsCheck() || !provider_id || previous.params.provider_id !== provider_id
        || previous.revision !== intent.revision || next.saved_revision !== intent.revision
        || next.state !== "editable" || next.provider?.id !== provider_id
        || (intent.instance ? !previous.officialModels || !next.provider.driver : !model_key || !next.provider.options))) {
        throw { code: "config_conflict" };
      }
      let alias: string | undefined;
      // As in Core, p/m only selects the key "p/m" if "m" is absent.
      // Catalog rows may be inferred from bindings, so query the exact key.
      if ((intent === "select" || candidate && intent.configured) && provider_id && model_key && next.provider?.options && !next.model) {
        const full = provider_id + "/" + model_key;
        const fallback = await config_get({ params: { provider_id, model_key: full } });
        if (token !== generation) return;
        observeRevision(fallback.saved_revision);
        if (fallback.saved_revision !== next.saved_revision) throw { code: "config_conflict" };
        if (fallback.model) {
          next = fallback;
          model_key = full;
          params = { provider_id, model_key };
        }
      }
      if (intent === "delete" && provider_id && model_key?.startsWith(provider_id + "/") && next.model) {
        const key = model_key.slice(provider_id.length + 1);
        if (key) {
          const exact = await config_get({ params: { provider_id, model_key: key } });
          if (token !== generation) return;
          observeRevision(exact.saved_revision);
          if (exact.saved_revision !== next.saved_revision) throw { code: "config_conflict" };
          if (!exact.model) alias = model_key;
        }
      }
      view = next;
      if (!editor || candidate || intent === "delete") {
        const revision = next.saved_revision;
        catalog = next.state === "editable" && owner.capabilities.includes("config_catalog")
          ? savedCatalog(revision, () => providersOpen() && ack && owner.instance_id === ack.instance_id
            && ack.capabilities.includes("config_catalog") && view?.saved_revision === revision && !needsCheck() ? ack : undefined)
          : undefined;
      }
      // An unstarted form has no changes to protect and must not hide repairs.
      if (adding && !setup.dirty() && !setupCurrent()) closeEditor();
      if (verify && result && "message" in result && result.verify) {
        result.verify = false;
        result.message += t("\n已重新读取，原请求未重发。", "\nReloaded. The original request was not resent.");
      }
      renderOverview(next);
      const create = (intent === "create" || candidate) && next.state === "editable";
      let draft: Draft | undefined;
      let officialModels = false;
      if (credentials) {
        credentials.verify(next);
      } else if (editor && !candidate) {
        if (intent === "delete" && matches(editor, next) && provider_id && next.provider && (!model_key || next.model)) {
          draft = createBindingEditor(next, catalog, {
            deletion: model_key ? { op: "delete_model", provider_id, model_key } : { op: "delete_provider", provider_id },
            alias,
          });
        } else compare(editor, next, verify);
      } else if (!editor && !adding && (next.state === "missing" || enterAdd && next.state === "editable")) {
        startAdding(owner, next);
      } else if (!adding && canEdit(next)) {
        if (intent === "bindings") draft = createBindingEditor(next, catalog, { mainModel });
        else if (provider_id && next.provider?.driver && next.state === "editable" && !candidate) {
          officialModels = true;
          params = { provider_id };
          draft = createOfficialModels(next.provider, next, editorConnection, workspace,
            create && owner.capabilities.includes("official_local_auth") ? model_key : undefined);
        } else if (provider_id && model_key) {
          if (next.provider?.driver) readError = t("请打开对应的官方连接选模型，或在「更改默认与用途」中填写完整引用。",
            "Open the official connection to choose a model or enter a full reference under Change default and assignments.");
          else if (!next.provider) readError = t("无法定位此 HTTP 实例，请先核对实例 ID。",
            "Can’t locate this HTTP instance. Check the instance ID first.");
          else if (next.model || create) draft = createModelEditor(provider_id, model_key, next, catalog, candidate ? intent.discovered : undefined);
          else readError = t("此引用没有同名模型条目。请按「实例 ID/完整模型键」查找。若实例为 p、模型键本身为 p/m，请输入 p/p/m。",
            "No model matches that reference. Search by instance ID/full model key. For instance p with model key p/m, enter p/p/m.");
        } else if (provider_id) {
          if (next.provider) draft = createProviderEditor(provider_id, next.provider, editorConnection,
            next.state === "editable" ? next.saved_revision : undefined, sourceOf);
          else if (create) startAdding(owner, next, provider_id);
          else readError = next.state === "invalid" ? t("无法定位此实例，请核对 ID 或手动修复原文件。",
            "Can’t locate the instance. Check the ID or repair the original file manually.") : t("该实例已不存在，请重新选择。", "The instance no longer exists. Choose another one.");
        }
      }
      if (draft) {
        editor = { ...draft, params, instance: owner.instance_id, revision: next.saved_revision, deleting: intent === "delete", officialModels };
        comparison.replaceChildren();
        host.replaceChildren(comparison, editor.fields, officialModels ? editInstance : remove);
        if (officialModels) editor.heading.append(editInstance);
        if (creation && editor.modelIds) {
          selected.replaceChildren();
          updateReturnModel();
          editor.heading.after(selectLabel);
        }
        if (params.provider_id && provider_id && !model_key && !editor.deleting && next.state === "editable") {
          const targets = credentialBindings(provider_id, next.provider?.options);
          if (targets.length) {
            editor.fields.querySelector(".provider-references")!.before(manage);
            manage.onclick = (event) => {
              if (event.detail > 1 || !providersOpen() || manage.disabled || !editor || !view || !matches(editor, view)) return;
              if (editor.dirty()) return editor.inform(t("请先保存实例更改，或返回目录放弃草稿后再管理凭据。",
                "Save instance changes or return to the list to discard the draft before managing credentials."));
              result = undefined;
              openCredentials(targets, editor.revision, false);
            };
          }
        }
      }
    } catch (error) {
      if (token !== generation) return;
      if (editor || credentials || !params.provider_id) view = undefined;
      readError = problem(error, false).message;
      if (candidate) readError += t("\n请刷新设置并重新打开实例。", "\nRefresh settings and reopen the instance.");
    }
    reading = false;
    const focusSetup = (enterAdd || adding !== previousSetup) && setupCurrent();
    enterAdd = false;
    render(discoverOnLoad && !document.hidden);
    if (editor?.live && editor !== previous && discoverOnLoad && !document.hidden && providersOpen()) {
      void editor.live.update(true, reuse);
    }
    if (focusSetup && providersOpen() && document.activeElement === title) setup.focus();
    if (editor && editor !== previous && providersOpen() && document.activeElement === title) {
      body.scrollTop = 0;
      const chooser = editor.fields.hidden && body.querySelector<HTMLButtonElement>(".provider-inspection .choice-trigger");
      (chooser || editor.heading).focus({ preventScroll: true });
    }
    if (readError) body.scrollTop = 0;
    if (!prompted && view) {
      prompted = true;
      if (view.state === "missing" && !document.querySelector("dialog:modal")) first();
    }
  }

  bindings.onclick = () => {
    if (!providersOpen() || editor || credentials || adding || reading || writing || needsCheck()) return;
    result = undefined;
    void load(false, {}, "bindings");
  };
  editInstance.onclick = event => {
    if (event.detail > 1 || !providersOpen() || !editor?.officialModels || editInstance.disabled) return;
    if (editor.dirty()) return editor.inform(t("请先保存更改，或返回目录放弃草稿后再编辑实例。",
      "Save changes or return to the list to discard the draft before editing the instance."));
    result = undefined;
    void load(false, editor.params, { revision: editor.revision, instance: true });
  };
  remove.onclick = (event) => {
    if (event.detail > 1 || !providersOpen() || !editor || remove.disabled || remove.hidden) return;
    if (editor.dirty()) return editor.inform(t("请先保存更改，或返回目录放弃草稿后再删除。",
      "Save changes or return to the list to discard the draft before deleting."));
    result = undefined;
    void load(false, editor.params, "delete");
  };

  function openCredentials(targets: ReturnType<typeof credentialBindings>, revision: string, secondStep: boolean) {
    closeEditor();
    credentials = createCredentialEditor(targets, revision, secondStep, saveCredential);
    host.replaceChildren(credentials.fields);
    body.scrollTop = 0;
    view = undefined;
    if (needsCheck()) render();
    else void load();
    credentials.heading.focus({ preventScroll: true });
  }

  function writeGuard(owner: Negotiated) {
    const token = generation;
    const confirmed = view;
    const source = creation;
    return {
      ack: owner,
      current: () => providersOpen() && owner === ack && generation === token && view === confirmed
        && source === creation && (!source || source.request.current()),
    };
  }

  async function saveCredential(deleting: boolean) {
    if (!providersOpen() || !ack || !view || !credentials || reading || writing || needsCheck()) return;
    const owner = ack;
    const guard = writeGuard(owner);
    const request = credentials.write(deleting, guard);
    if (!request) return;
    const instance = owner.instance_id;
    creation?.unconfirmed.add(request.binding);
    writing = true;
    result = undefined;
    body.scrollTop = 0;
    render();
    try {
      const receipt = await request.pending;
      if (guard.current() && !deleting) creation?.unconfirmed.delete(request.binding);
      if (owner === ack) credentials.saved(receipt.saved_revision);
      result = { instance, receipt, summary: request.name + (deleting
        ? t(" 的本地值已删除，引用已保留。", " · Local value deleted. Reference retained.")
        : t(" 的本地值已保存。", " · Local value saved.")) };
      view = undefined;
      if (owner === ack) observeRevision(receipt.saved_revision);
    } catch (error) {
      const failure = problem(error, true, deleting ? t("删除结果未知，请勿重复提交。", "Deletion outcome unknown. Don’t submit again.")
        : t("凭据保存结果未知，请勿重复提交。「本地已设置」不能证明新值已写入。",
          "Credential save outcome unknown. Don’t submit again. “Set locally” doesn’t prove the new value was written."));
      const saved = credentials.secondStep && !deleting;
      const summary = failure.unknown ? (saved ? t("配置已保存。", "Configuration saved.") : "")
        : deleting ? t("本地凭据未删除。", "Local credentials were not deleted.")
        : saved ? t("配置已保存，凭据未保存。", "Configuration saved. Credentials not saved.") : t("凭据未保存。", "Credentials were not saved.");
      result = { instance, verify: true, message: `${request.name}\n` + [summary, failure.message].filter(Boolean).join(t("", " ")) };
      if (owner === ack && failure.verify) observeRevision();
    }
    writing = false;
    if (!providersOpen() && !needsCheck()) closeEditor();
    if (ack && !needsCheck()) void load();
    else render();
  }

  async function saveSetupCredential(guard: WriteGuard, revision: string,
    binding: ReturnType<typeof credentialBindings>[number], summary: string): Promise<SaveResult> {
    const instance = guard.ack.instance_id;
    const { target, key } = binding;
    const provider_id = target.provider_id;
    const name = (locale === "zh-CN" ? `${provider_id} · API 密钥 · ${key}\n` : `${provider_id} · API key · ${key}\n`);
    const skipped = (reason: string) => ({
      instance, verify: true, message: name + t("配置已保存，凭据未保存。", "Configuration saved. Credentials not saved. ") + reason,
    });
    const interrupted = t("连接或页面已变化，请重新打开该实例核对引用。",
      "Connection or page changed. Reopen the instance to verify references.");
    if (!guard.current()) return skipped(interrupted);
    let confirmed: ConfigView;
    try {
      confirmed = await config_get({ params: { provider_id } });
    } catch (error) {
      return skipped(problem(error, false).message);
    }
    if (!guard.current() || !setup.hasSecret()) return skipped(interrupted);
    const ref = confirmed.provider?.options?.apiKey;
    if (confirmed.state !== "editable" || confirmed.saved_revision !== revision || confirmed.provider?.id !== provider_id
      || target.field !== "apiKey" || ref?.source !== "env" || ref.key !== key) {
      return skipped(t("版本或凭据引用已变，请重新核对。",
        "The version or credential reference changed. Check again."));
    }
    if (ref.process_override) return skipped(t("进程环境已有优先值，本机值未改变。",
      "A process environment override takes priority. The local value is unchanged."));
    if (ref.local_set) return skipped(t("已保留该键原有的本地值，核实后可手动更新。",
      "The previous local value was kept. Verify it before updating manually."));
    try {
      const params = { expected_revision: revision, target, key, value: setup.takeSecret() };
      const receipt = await credential_set({ ...guard, params });
      return { instance, receipt, summary: summary + "\n" + name + t("本地凭据已保存。", "Local credentials saved.") };
    } catch (error) {
      const failure = problem(error, true, t("凭据保存结果未知，请勿重复提交。「本地已设置」不能证明新值已写入。",
        "Credential save outcome unknown. Don’t submit again. “Set locally” doesn’t prove the new value was written."));
      return failure.unknown ? { instance, verify: true, message: name + t("配置已保存。", "Configuration saved. ") + failure.message }
        : skipped(failure.message);
    }
  }

  function modelToUse(params: ConfigInitParams | ConfigApplyParams) {
    if ("provider" in params) return params.main;
    if (editor?.modelIds) {
      const op = params.ops[0];
      if (op.op !== "put_provider" || !selected.value || !(op.fields.model_ids ?? view?.provider?.model_ids)?.includes(selected.value)) {
        selected.setCustomValidity(t("请选择保存后要使用的模型。", "Choose the model to use after saving."));
        selected.reportValidity();
        return;
      }
      return op.provider_id + "/" + selected.value;
    }
    if (editor?.params.model_key) return editor.params.provider_id + "/" + editor.params.model_key;
    const [provider, model] = params.ops;
    if (provider.op !== "put_provider") return;
    if (model?.op === "set_binding") return model.ref;
    if (model?.op === "put_model") return model.provider_id + "/" + model.model_key;
    if (provider.fields.model_ids?.length === 1) return provider.provider_id + "/" + provider.fields.model_ids[0];
  }

  save.onclick = async (event) => {
    if (event.detail > 1 || save.hidden || save.disabled || !providersOpen() || !ack || !view || reading || writing || needsCheck()) return;
    if (creation && !creation.request.current()) {
      message(status, t("来源已变化，请返回原页面重新选择。", "The source changed. Return and choose again."));
      body.scrollTop = 0;
      return;
    }
    if (credentials) {
      if (!creation?.ref || creation.unconfirmed.size) return;
      if (credentials.ready()) {
        closeEditor();
        creation.finish(creation.ref);
      } else {
        message(status, t("请先保存或清空凭据输入，并核对目标。", "Save or clear the credential input and verify the target first."));
        body.scrollTop = 0;
      }
      return;
    }
    if (editor ? !matches(editor, view) : !setupCurrent()) return;
    if (editor?.officialModels && !ack.capabilities.includes("official_local_auth")) return;
    const ops = editor?.operations();
    const params = editor ? ops && { expected_revision: editor.revision, ops } : setup.read(view.saved_revision);
    if (!params) return;
    const ref = creation && modelToUse(params);
    if (creation && (!ref || creation.request.provider && !ref.startsWith(creation.request.provider + "/"))) return;
    const targets = submittedBindings(params);
    const owner = ack;
    const guard = writeGuard(owner);
    const withSecret = !editor && setup.hasSecret();
    if (!editor) setup.stop();
    writing = true;
    readError = "";
    result = undefined;
    body.scrollTop = 0;
    render();
    // put_provider merges. Never use it to create over an existing ID,
    // including an instance outside the currently visible catalog page.
    if (adding && "ops" in params && params.ops[0].op === "put_provider") {
      const provider_id = params.ops[0].provider_id;
      try {
        const existing = await config_get({ params: { provider_id } });
        if (!guard.current()) throw { code: "write_not_submitted" };
        if (existing.saved_revision !== params.expected_revision || existing.state !== "editable") throw { code: "config_conflict" };
        if (existing.provider) {
          writing = false;
          setup.clear();
          render();
          setup.duplicate();
          return;
        }
      } catch (error) {
        setup.clear();
        writing = false;
        if (!guard.current()) {
          closeEditor();
          render();
          return;
        }
        // No write was submitted. A conflicting version invalidates the
        // editor's snapshot, but the user can still discard the draft.
        const failure = problem(error, false);
        if (failure.conflict) {
          view = undefined;
          observeRevision();
        }
        readError = t("未提交新连接。", "New connection not submitted. ") + failure.message;
        render();
        return;
      }
    }
    let configRevision: string | undefined;
    try {
      const receipt = "ops" in params ? await config_apply({ params, ...guard }) : await config_init({ params, ...guard });
      configRevision = receipt.saved_revision;
      const driver = "provider" in params && params.provider.fields.driver;
      const hint = driver ? firstTurnHint(driver) : targets.length && !guard.current()
        ? t("请重新打开实例核对凭据引用，再按需保存本地值。",
          "Reopen the instance to verify credential references, then save local values as needed.") : "";
      const fields = "provider" in params ? params.provider.fields
        : params.ops[0].op === "put_provider" ? params.ops[0].fields : undefined;
      const command = fields?.acp_profile === "local-command";
      const mode = fields?.permission_mode ?? (!editor && fields?.driver && !command ? "full" : undefined);
      const access = command ? t("登录与权限由程序管理。可在「已添加」中手动检查程序。", "The program manages sign-in and permissions. Check it manually under Saved connections.")
        : mode ? t("已保存的连接权限 · ", "Saved connection permissions · ") + permissionNames[mode]
        + t("。下轮生效，仍受官方策略限制。", ". Applies from the next turn, subject to official policies.") : "";
      const summary = command && editor?.officialModels ? t("已保存本机 ACP 设置。主模型和其他绑定不变。", "Local ACP settings saved. Existing bindings are unchanged.")
        : editor?.officialModels && !mode ? t("官方模型目录已保存。主模型和其他绑定不变，仍可手填模型名。",
        "Official model catalog saved. The main model and other bindings are unchanged. You can still enter model names manually.")
        : editor ? t("配置已保存。", "Configuration saved.") : additionSummary(params);
      result = withSecret ? await saveSetupCredential(guard, configRevision, targets[0], summary)
        : { instance: owner.instance_id, receipt, summary: [summary, access, hint].filter(Boolean).join(t("", " ")) };
    } catch (error) {
      const failure = problem(error, true);
      if (withSecret) failure.message += t("\n未提交本地凭据。", "\nLocal credentials not submitted.");
      result = { instance: owner.instance_id, ...failure };
    }
    if (!editor) setup.clear();
    writing = false;
    // A partial save is published, and an unresolved write may be published
    // even if its receipt arrives after the editor closes.
    if (owner === ack && (configRevision || needsCheck())) {
      observeRevision("receipt" in result ? result.receipt.saved_revision : undefined);
    }
    // Keep late receipts, but only the initiating page may advance to a new editor.
    const current = guard.current();
    if (!current && configRevision && withSecret && "message" in result) {
      result.message += t("\n核实配置后，请重新打开上述实例，在「管理本地凭据」中检查该键。",
        "\nAfter verifying the configuration, reopen the instance above and check the key under Manage local credentials.");
    }
    const selected = editor?.deleting || !current ? {} : editor?.params;
    if (configRevision && current && targets.length && (!withSecret || needsCheck() || targets.length > 1)) {
      const saved = withSecret && "receipt" in result;
      if (creation && ref) {
        creation.ref = ref;
        if (withSecret && !saved) creation.unconfirmed.add(targets[0]);
      }
      openCredentials(saved ? targets.slice(1) : targets, "receipt" in result ? result.receipt.saved_revision : configRevision, true);
      return;
    }
    if ((configRevision && (owner === ack || withSecret)) || (!providersOpen() && !needsCheck())) closeEditor();
    if ("receipt" in result || ack !== owner || needsCheck()) view = undefined;
    if (current && creation && ref && "receipt" in result) {
      creation.finish(ref);
      return;
    }
    if (ack && !needsCheck() && ("receipt" in result || ack !== owner)) void load(false, owner === ack ? selected : undefined);
    else render();
  };

  function closeEditor() {
    editor?.live?.stop();
    if (adding) {
      setup.begin(true);
      readError = "";
    }
    adding = undefined;
    credentials?.clear();
    credentials = undefined;
    editor = undefined;
    directAdd = false;
    host.replaceChildren();
    comparison.replaceChildren();
  }

  function returnToList() {
    generation++;
    reading = enterAdd = false;
    closeEditor();
    body.scrollTop = 0;
    const target = origin;
    if (ack && !view) {
      origin = undefined;
      void load();
      return;
    }
    if (ack && view?.state === "missing") startAdding(ack, view);
    render();
    if (adding) setup.focus();
    else if (target?.isConnected && !target.closest("[hidden]")) target.focus();
    else if (!directory.hidden) directory.querySelector<HTMLInputElement>("input:not([hidden])")!.focus();
    else title.focus();
  }
  function goBack() {
    if (!providersOpen() || back.hidden || writing || needsCheck()) return false;
    if (creation) creation.finish();
    else returnToList();
    return true;
  }
  back.onclick = event => {
    if (event.detail <= 1) goBack();
  };
  function leave() {
    creation = undefined;
    selectLabel.remove();
    body.hidden = byId("settings-actions").hidden = back.hidden = true;
    generation++;
    reading = false;
    enterAdd = directAdd = false;
    origin = undefined;
    inspections.dispose();
    if (writing || needsCheck()) {
      editor?.live?.stop();
      if (!form.hidden) setup.clear();
      credentials?.clear();
    } else closeEditor();
    render();
  }
  function create(request: ModelCreationRequest, finish: (model?: string) => void) {
    if (!ack || ack !== request.ack || reading || writing || needsCheck() || hasDraft() || !request.current()) return false;
    closeEditor();
    result = undefined;
    creation = { request, finish, unconfirmed: new Set() };
    body.hidden = byId("settings-actions").hidden = false;
    body.scrollTop = 0;
    enterAdd = !request.provider;
    title.focus();
    if (request.provider) void load(false, { provider_id: request.provider }, "reuse");
    else void load();
    return true;
  }
  window.addEventListener("pagehide", leave);
  refresh.onclick = () => {
    if (!providersOpen()) return;
    body.scrollTop = 0;
    if (creation && !editor && !credentials && !adding && !needsCheck()) {
      const provider_id = creation.request.provider;
      if (provider_id) return void load(false, { provider_id }, "reuse");
      enterAdd = true;
    }
    void load(needsCheck());
  };
  function update(state: ConnectionState) {
    generation++;
    showDirectory(undefined, false);
    enterAdd = false;
    origin = undefined;
    if (!form.hidden) setup.clear();
    credentials?.invalidate();
    if (!writing && !needsCheck() && !hasDraft() && (editor || adding)) closeEditor();
    connection = state.status === "connected" ? state.negotiated : undefined;
    ack = connection?.capabilities.includes("config_manage") ? connection : undefined;
    catalogRevision = undefined;
    unavailable = ack ? "" : state.status === "connected" ? t("本次连接不支持配置管理。",
      "Configuration management isn’t available on this connection.")
      : t("本机 Core 未连接，请回到工作台重新连接。",
        "Disconnected from the local Core. Return to the workspace and reconnect.");
    view = undefined;
    readError = "";
    reading = false;
    if (ack && !writing && !needsCheck()) void load();
    else render();
  }
  return { open, create, leave, goBack, update, workspaceChanged() {
    if (view?.provider?.acp_profile === "local-command") void editor?.live?.update();
  } };
}
