import { supportsMethod } from "./protocol-helpers";
import { t, locale } from "./i18n";
import { effortLabel } from "./effort";
import { failureOf, failureSlot, focusRepairField } from "./failure";
import { config_apply, config_get, config_init, credential_set, type WriteGuard } from "./bridge";
import { createBindingEditor, drawingNotice } from "./binding-editor";
import { createCredentialEditor, credentialBindings, submittedBindings, type Binding } from "./credential-editor";
import { currentCatalog, onCatalogChange } from "./provider-catalog";
import { settingsRevision } from "./provider-refresh";
import { createFirstSetup, firstTurnHint, permissionNames } from "./first-setup";
import { createModelEditor } from "./model-editor";
import type { createModelPicker, ProviderRepair } from "./model-picker";
import { createOfficialModels } from "./official-models";
import { createProviderEditor, references, type Removal } from "./provider-editor";
import type { SettingsSaves } from "./settings-autosave";
import { captureFields, configEdit, hydrateFields, originalFields, suppliedField, type RawFields } from "./settings-draft";
import { completedConflict, configCheck, editReceipt, readConfigReceipt, type ConfigCheck } from "./edit-receipt";
import { openEdit, type Edit, type EditContext } from "./edit-queue";
import { editorFocus } from "./settings-focus";
import { actionIcon, createProviderManagement } from "./provider-management";
import { iconButton, iconReason } from "./star-icons";
import { createProviderConsole, type ProviderConsole } from "./provider-console";
import { createSettingsDirectory, productKey } from "./settings-directory";
import { createSettingsInspections, type HttpModelChange } from "./settings-inspections";
import { savedCatalog, type SavedCatalog } from "./settings-choices";
import type { ModelCreationRequest, ModelSelection } from "./model-choice";
import { element } from "./turn";
import type {
  BridgeError, ConfigApplyParams, ConfigDiagnostic, ConfigGetParams, ConfigInitParams, ConfigOperation, ConfigView, ConfigWriteReceipt,
  ConnectionState, Failure, Negotiated, OfficialCLICheckReport, OfficialModelsDiscoverReport,
} from "./types";
import "./settings.css";
import "./providers.css";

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
  message(byId("settings-diagnostic"), !diagnostic ? "" : view.failure ? remedy
    : `${diagnostic.file} · ${diagnostics[diagnostic.code]}${where}${t("。", ". ")}${remedy}`);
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
  const main = (ref: string) => locale === "zh-CN"
    ? `已将 ${ref} 设为主模型。` : `${ref} is now the main model.`;
  const added = (ref: string) => locale === "zh-CN"
    ? `已添加模型 ${ref}，原主模型不变。` : `Added ${ref}. The main model is unchanged.`;
  const catalog = (provider: string, ids: string[], ref?: string) => (locale === "zh-CN"
    ? `已为 ${provider} 添加 ${ids.length} 个模型。` : `Added ${ids.length} model(s) to ${provider}. `)
    + (ref ? main(ref) : t("原主模型不变。", "The main model is unchanged."));
  if ("provider" in params) {
    const fields = params.provider.fields;
    if (fields.model_ids) return catalog(params.provider.id, fields.model_ids, params.main);
    return main(params.main) + (fields.driver ? t("本次未写入官方模型目录。", " No changes were made to the official model catalog.") : "");
  }
  const [connection, model] = params.ops;
  if (connection.op === "put_provider" && connection.fields.model_ids) {
    return catalog(connection.provider_id, connection.fields.model_ids, model?.op === "set_binding" ? model.ref : undefined);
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
  | { instance: string; receipt: ConfigWriteReceipt; summary: string; main?: string; added?: boolean }
  | { instance: string; message: string; verify: boolean; unknown?: boolean; failure?: Failure | undefined };

type Draft = Omit<ReturnType<typeof createProviderEditor>, "live" | "syncConnection" | "permissionBlocked" | "stage" | "removal" | "authorizeCommand"> & {
  authorizeCommand?: ReturnType<typeof createFirstSetup>["authorizeCommand"] | undefined;
  stage?(ops: ConfigOperation[]): void;
  showBudget?(view?: ConfigView): void;
  removal?(ops: ConfigOperation[]): Removal | undefined;
  live?: {
    stop(): void;
    pause?(): void;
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
  loadedRevision: string;
  revision: string;
  deleting: boolean;
  officialModels: boolean;
  newModel: boolean;
  ui?: ProviderConsole;
  baseline?: RawFields;
  failed?: { snapshot: number; ops?: ConfigOperation[] };
};

function declarationKey(params: ConfigGetParams) {
  return params.prefixed_key ? params.provider_id + "/" + params.model_key : params.model_key;
}

function retainDraft(draft: Editor, snapshot: number, ops: ConfigOperation[]) {
  // When inputs still compare to the saved configuration, omission means
  // Keep. Replaying any part of the failed patch would override that choice.
  draft.failed = draft.rebuildOnRetry ? { snapshot } : { snapshot, ops };
}

// Only editors with staged defaults need a merge on explicit retry. Env and
// limit fields are partial, model lists and effort maps are replacements.
function correctedDraft(previous: ConfigOperation[], corrections: ConfigOperation[]) {
  const ops = structuredClone(previous);
  for (const change of structuredClone(corrections)) {
    const prior = ops.find(op => op.op === change.op && (change.op !== "set_binding"
      || op.op === "set_binding" && op.slot === change.slot));
    if (prior?.op === "put_provider" && change.op === "put_provider") {
      const a = prior.fields, b = change.fields;
      if (a.env && b.env) b.env = { ...a.env, ...b.env };
      Object.assign(a, b);
    } else if (prior?.op === "put_model" && change.op === "put_model") {
      const limits = { ...prior.fields.limit, ...change.fields.limit };
      Object.assign(prior.fields, change.fields);
      if (Object.keys(limits).length) prior.fields.limit = limits;
    } else if (prior?.op === "set_binding" && change.op === "set_binding") prior.ref = change.ref;
    else ops.push(change);
  }
  return ops;
}

const superseded = Symbol();
const changedModelKey = t("原引用已无法匹配此模型条目，请重新选择。", "The original reference no longer selects this entry. Select the model again.");

// Use only known error codes and the request ID, never an exception or peer detail.
function problem(error: unknown, writing: boolean, uncertain = t("保存结果未知，请勿重复提交。", "Save outcome unknown. Don’t submit again.")) {
  if (error === superseded) return { message: completedConflict, verify: false, conflict: true, unknown: false, failure: undefined };
  const failure = error as BridgeError | null;
  const code = failure?.code ?? "";
  const id = failure?.request_id;
  const description = errors.get(code);
  const unknown = writing && (!description || code === "run_unresolved");
  const conflict = ["config_conflict", "config_exists", "instance_changed"].includes(code);
  const verify = unknown || (writing && conflict);
  const reason = unknown ? uncertain : description ?? t("无法读取本机配置，请刷新。", "Can’t read local settings. Refresh to try again.");
  const request = id && /^[A-Za-z0-9_.:-]{1,64}$/.test(id) ? (locale === "zh-CN" ? `\n请求 ID  ${id}` : `\nRequest ID  ${id}`) : "";
  return { message: reason + request, verify, unknown, conflict, failure: failure?.failure };
}

export function createSettings(links: ReturnType<typeof createModelPicker>["links"],
  refreshModels: () => void, first: () => void, page: (title: string, bindings: boolean) => void,
  workspace: () => string, saves: SettingsSaves, openProject: (event: MouseEvent) => void, finishAddition: (current: () => boolean) => void,
  openPrompt: (selection: ModelSelection, revision: string) => void) {
  const panel = byId<HTMLDialogElement>("settings-panel");
  const title = byId("settings-title");
  const existing = byId<HTMLButtonElement>("settings-manage");
  const body = byId("settings-body");
  const detail = byId("provider-detail");
  detail.addEventListener("keydown", event => {
    if ((event.repeat || event.isComposing || event.keyCode === 229) && (event.key === "Enter" || event.key === " ")
      && (event.target as Element).closest("button, summary")) event.preventDefault();
  });
  const tools = byId("providers-tools");
  const providersOpen = () => panel.open && !body.hidden;
  const status = byId("settings-status");
  const feedback = byId("settings-result");
  const configFailure = failureSlot("diagnostics");
  const saveFailure = failureSlot(f => editor?.ui?.repair(f) ?? "diagnostics");
  status.after(configFailure.host);
  feedback.after(saveFailure.host);
  const refresh = byId<HTMLButtonElement>("settings-refresh");
  const back = byId<HTMLButtonElement>("settings-back");
  const dismiss = byId<HTMLButtonElement>("settings-dismiss");
  const save = byId<HTMLButtonElement>("settings-save");
  const projectButton = element("button", t("打开项目", "Open project"), "primary");
  projectButton.hidden = true;
  dismiss.before(projectButton);
  projectButton.onclick = event => {
    if (!event.isTrusted || event.detail > 1 || !canOpenProject()) return;
    if (credentials && !credentials.ready()) return message(status, t("请先核对凭据目标，确认更改或清空输入。",
      "Check the credential target, then confirm the change or clear the input."));
    openProject(event);
  };
  const discard = element("button", t("放弃草稿", "Discard draft"), "quiet");
  const keep = element("button", t("保留输入，采用当前版本", "Keep input and use current version"), "quiet");
  keep.hidden = discard.hidden = true;
  save.before(keep, discard);
  discard.onpointerdown = event => event.preventDefault();
  let edit: Edit<RawFields> | undefined;
  let address: { kind: string; id: string; file: ConfigView["active_file"]; mode: Negotiated["mode"] } | undefined;
  const heldKeys = new Set<Edit<RawFields>>();
  let missing = new Set<string>();
  let uncertain: Edit<RawFields> | undefined;
  let requested = "";
  let source = "";
  let catalog: SavedCatalog | undefined;
  let creation: {
    request: ModelCreationRequest;
    finish(model?: string): void;
    ref?: string;
    unconfirmed: Set<ReturnType<typeof credentialBindings>[number]>;
  } | undefined;
  const selected = element("select");
  const selectLabel = element("label", t("创建后选用", "Use after creation"), "model-return");
  selectLabel.append(selected);
  selected.oninput = event => {
    selected.setCustomValidity("");
    event.stopPropagation();
  };
  function sourceOf() { return catalog; }
  const form = byId<HTMLFormElement>("setup-form");
  const setup = createFirstSetup(form, () => providersOpen() && !form.hidden && !reading && !writing
    && !needsCheck() && !saves.blocked() && setupCurrent() && (!creation || creation.request.current()) ? ack : undefined,
    references, sourceOf, () => !!creation, activateSetup);
  const directory = byId<HTMLFieldSetElement>("settings-directory");
  const host = byId("settings-editor");
  const bindings = byId<HTMLButtonElement>("settings-edit-bindings");
  const manage = element("button", t("管理本地凭据", "Manage local credentials"), "quiet settings-manage");
  const remove = actionIcon("trash", t("删除实例", "Delete instance"), true);
  const reset = actionIcon("undo", t("恢复已保存的配置", "Restore saved settings"));
  let assignments = false;
  let autoSelect = false;
  const comparison = element("div", "", "provider-comparison");
  function navigate(next: () => void, newConnection = false) {
    if (saves.beforeLeave(() => navigate(next, newConnection))) return;
    if (!providersOpen() || reading || writing || needsCheck() || saves.blocked()
      || creation && (!newConnection || !adding || !creation.request.current())) return;
    const proceed = () => {
      const direct = directAdd;
      providerPlace = undefined;
      closeEditor();
      if (newConnection) directAdd = direct;
      autoSelect = assignments = false;
      detail.scrollTop = 0;
      result = undefined;
      saves.status();
      readError = "";
      readFailure = undefined;
      next();
    };
    if (!protect(proceed)) proceed();
  }
  function addProvider(product: string) {
    if (!ack || !view || !["missing", "editable"].includes(view.state)) return;
    if (adding && setup.source() === product) return setup.selectProduct();
    const customId = adding ? requested : "";
    navigate(() => {
      if (!ack || !view || !["missing", "editable"].includes(view.state)) return render();
      startAdding(ack, view, customId, product);
      render();
      setup.selectProduct();
    }, true);
  }
  const hub = createSettingsDirectory(directory,
    (params, create) => navigate(() => void load(false, params, create ? "create" : "select")),
    setMain, addProvider, firstId => {
      if (!providersOpen() || assignments || reading || writing || needsCheck() || saves.pending()) return;
      if (autoSelect && firstId && !editor && !credentials && !adding && !creation && !readError && !result) {
        autoSelect = false;
        void load(false, { provider_id: firstId }, "select");
      } else management.inspect();
    });
  const management = createProviderManagement(hub);
  const inspections = createSettingsInspections();
  let editor: Editor | undefined;
  let adding: { instance: string; revision: string; initial: boolean } | undefined;
  let enterAdd = false;
  let directAdd: (() => boolean) | undefined;
  let origin: HTMLElement | undefined;
  let providerPlace: ReturnType<typeof providerPosition>;
  // Retain a local reading position only. Rebuild the editor from the next
  // authorised read, as usual, and never carry field values over a switch.
  function providerPosition() {
    if (!editor?.ui) return;
    return { id: editor.params.provider_id, revision: editor.revision, section: editor.ui.active(),
      filters: { ...editor.ui.filters }, top: detail.scrollTop, focus: editorFocus(document.activeElement) };
  }
  let credentials: ReturnType<typeof createCredentialEditor> | undefined;
  // Inspection capabilities are independent of the configuration write guard.
  let connection: Negotiated | undefined;
  let ack: Negotiated | undefined;
  let unavailable = "";
  let view: ConfigView | undefined;
  let viewedSelection: ConfigGetParams | undefined;
  let catalogRevision: string | undefined;
  let stopCatalog: (() => void) | undefined;
  let reading = false;
  let generation = 0;
  document.addEventListener("visibilitychange", () => {
    if (!form.hidden) setup.update();
    if (!editor?.hasDraft()) void editor?.live?.update();
  });
  let readError = "";
  let readFailure: Failure | undefined;
  let writing = false;
  let confirming = false;
  let result: SaveResult | undefined;
  let prompted = false;

  // A failed read can clear the editor's view. Keep the last observed
  // revision until a different version or an uncertain write invalidates it.
  function observeRevision(revision?: string, before?: string, ops?: ConfigOperation[]) {
    const changed = revision === undefined || catalogRevision !== undefined && catalogRevision !== revision;
    if (ack) settingsRevision(ack, revision, before, ops);
    catalogRevision = revision;
    if (changed) {
      management.clear();
      refreshModels();
    }
  }

  function updateReturnModel(restore = false) {
    if (!creation || !editor?.modelIds) return;
    const ids = new Set(editor.modelIds());
    const previous = restore || selected.options.length > 2 ? selected.value : "";
    selected.replaceChildren(new Option(t("请选择一个模型", "Choose one model"), ""));
    for (const id of ids) selected.add(new Option(id, id));
    selected.value = ids.size === 1 ? selected.options[1].value : ids.has(previous) ? previous : "";
    selected.setCustomValidity("");
  }
  function edited() {
    showDraft();
    if (adding && !setup.dirty()) saves.draft(pendingCreation);
    else if (manualEntry() || credentials || editor?.deleting) saves.draft();
    if (result && !needsCheck()) {
      result = undefined;
      message(feedback, "");
    }
  }
  function mount(kind: string, id: string, fields: HTMLElement) {
    address = { kind, id, file: view!.active_file, mode: ack!.mode };
    const handle = edit = configEdit<RawFields>(ack!, workspace(), view!, kind, id);
    missing.clear();
    originalFields(fields);
    // Persist only the user's delta for an existing object. Untouched fields
    // must come from the freshly loaded version, even after a Core restart.
    if (editor && !editor.newModel) editor.baseline = captureFields(fields).raw;
    const saved = handle.read();
    if (!saved) return;
    try {
      if (saved.base !== view?.saved_revision) {
        if (editor) editor.revision = saved.base;
        if (adding) adding.revision = saved.base;
      }
      hydrateFields(fields, saved.raw);
      if (typeof saved.raw.omitted === "string") missing = new Set(JSON.parse(saved.raw.omitted));
      if (fields === form) setup.restored(String(saved.raw.generatedKey || ""), missing.has("program"));
      else editor?.changed();
    } catch {
      missing.add("draft");
    }
    if (saved.receipt) uncertain = handle;
    if (saved.receipt) result = { instance: saved.receipt.origin_instance, verify: true,
      message: saved.reason + " · " + saved.receipt.request_id };
    if (saved.base !== view?.saved_revision && editor && view) compare(editor, view, true);
    saves.draft(missing.size ? required : saved.reason);
  }

  function activateSetup() {
    setupEdit();
    if (!needsCheck()) edited();
  }

  function setupEdit() {
    if (!adding || !view || !ack) return;
    if (source !== setup.source() || !edit) {
      source = setup.source();
      edit = undefined;
      missing.clear();
      if (source) {
        mount("setup", JSON.stringify([requested, source]), form);
        if (!setupCurrent() || needsCheck()) render();
      }
    }
    return edit;
  }
  function capture(fields: HTMLElement) {
    const data = captureFields(fields, {}, editor?.baseline);
    if (fields === form) data.raw.generatedKey = setup.generatedKey();
    if (missing.size) {
      data.raw.omitted = JSON.stringify([...missing]);
      data.safe.omitted = JSON.stringify([...missing, ...JSON.parse(String(data.safe.omitted || "[]"))]);
      data.missing = true;
    }
    return data;
  }
  function retain(fields: HTMLElement) {
    if (!edit) return;
    let { raw, safe, missing } = capture(fields);
    if (fields === form) {
      // A retarget clears the password control. Keep the old secret only
      // in memory, and return it only to the exact original destination.
      const target = (r: RawFields) => JSON.stringify([workspace(), source, r.id, r.protocol, r.url, r.path,
        r.version, r.format, r.references, r.key === r.generatedKey ? null : r.key]);
      const previous = edit.read();
      if (previous?.raw.password && target(previous.raw) !== target(raw)) {
        if (raw.password) {
          setup.detachSecret();
          ({ raw, safe, missing } = capture(fields));
        }
        const held = openEdit<RawFields>({ workspace: workspace(), scope: "setup", kind: "credential",
          id: crypto.randomUUID(), persistent: false, location: [workspace(), source, previous.raw.id, t("本机密钥", "Local key")].join(" · ") }, previous.base);
        held.change({ target: target(previous.raw), password: previous.raw.password, generatedKey: previous.raw.generatedKey }, undefined);
        heldKeys.add(held);
      }
      for (const held of heldKeys) {
        const prior = held.read();
        if (!prior) heldKeys.delete(held);
        else if (!raw.password && prior.base === view?.saved_revision && prior.raw.target === target(raw)) {
          setup.restoreSecret(String(prior.raw.password), String(prior.raw.generatedKey));
          ({ raw, safe, missing } = capture(fields));
          held.discard();
          heldKeys.delete(held);
        }
      }
    }
    saves.schedule(edit, raw, safe, missing, false);
  }
  form.addEventListener("input", event => {
    if (setupEdit()) {
      suppliedField(event.target, missing);
      retain(form);
    }
    edited();
  });
  host.addEventListener("input", event => {
    editor?.ui?.draft();
    editor?.live?.pause?.();
    invalidateInspections();
    updateReturnModel();
    edited();
    if (!editor || !edit || !editor.fields.contains(event.target as Node)) return;
    suppliedField(event.target, missing);
    const field = event.target as HTMLInputElement;
    if (event instanceof InputEvent && event.isComposing || !automatic()) {
      retain(editor.fields);
      showDraft();
      return;
    }
    scheduleDraft(field instanceof HTMLSelectElement || field.type === "checkbox" || field.hidden);
  });
  host.addEventListener("focusout", event => {
    if (event.relatedTarget === reset || !automatic() || !(event.target as Element).closest(".provider-fields")) return;
    saves.flush();
  });
  host.addEventListener("compositionend", event => {
    if (editor?.fields.contains(event.target as Node) && automatic()) scheduleDraft(false);
  });
  reset.onpointerdown = event => event.preventDefault();
  function restore() {
    if (!editor || needsCheck() || writing) return;
    if (!edit?.discard()) return;
    saves.cancel();
    if (saves.beforeLeave(restore)) return;
    const params = editor.params;
    const restoreSaved = () => {
      closeEditor();
      result = undefined;
      saves.status();
      void load(false, params, assignments ? "bindings" : "select");
    };
    if (!protect(restoreSaved)) restoreSaved();
  }
  reset.onclick = event => { if (event.detail <= 1) restore(); };

  function confirmRemoval(name: string, title: string, proceed: () => void, rollback?: () => void) {
    if (confirming) return;
    confirming = true;
    const origin = editor;
    const owner = ack;
    const dialog = element("dialog", "", "provider-dialog provider-draft");
    dialog.setAttribute("aria-label", title);
    const cancel = element("button", t("取消", "Cancel"), "model-back");
    const confirm = element("button", title, "danger");
    const actions = element("div", "", "model-actions");
    cancel.autofocus = true;
    cancel.onclick = () => finish(false);
    dialog.oncancel = event => { event.preventDefault(); finish(false); };
    confirm.onclick = event => {
      if (!event.isTrusted || event.detail > 1 || !dialog.open) return;
      finish(true);
    };
    actions.append(cancel, confirm);
    dialog.append(element("h2", title), element("bdi", name, "warning"), actions);
    function finish(accepted: boolean) {
      dialog.close();
      dialog.remove();
      confirming = false;
      if (origin !== editor || owner !== ack || !providersOpen() || needsCheck()) return;
      if (accepted) proceed();
      else rollback?.();
    }
    panel.append(dialog);
    dialog.showModal();
  }

  function confirmChanges(ops: ConfigOperation[], proceed: () => void) {
    const origin = editor!;
    const removal = origin.removal?.(ops);
    const details = [removal?.detail];
    const change = ops.find(op => op.op === "put_provider");
    if (change?.op === "put_provider") {
      const fields = change.fields;
      const options = fields.options;
      if (options?.headers || options?.apiKey !== undefined || options?.baseURL !== undefined || options?.completionPath !== undefined
        || fields.protocol !== undefined || fields.type !== undefined) {
        details.push(t("核实请求地址和凭据去向。共享变量的其他引用不会改变。",
          "Check the endpoint and credential destination. Other references to shared variables stay unchanged."));
        if (options?.baseURL || options?.completionPath) details.push([options.baseURL, options.completionPath].filter(Boolean).join(" "));
        if (options?.apiKey !== undefined) details.push(t("API 密钥", "API key") + " → " + (options.apiKey || t("移除", "Remove")));
        for (const [name, value] of Object.entries(options?.headers ?? {})) details.push(name + " → " + (value || t("移除", "Remove")));
      }
      if (fields.executable !== undefined && !fields.acp_args || fields.auth_mode && !fields.acp_args || fields.acp_mode !== undefined
        || fields.permission_mode === "full" || fields.usage_access === true || fields.driver && !fields.acp_profile) {
        details.push(t("更改运行程序、登录或访问权限。可能共用本机账号和项目访问权限。",
          "Program, sign-in or access will change. This may share a local account and project access."),
          [fields.driver, fields.executable, fields.auth_mode, fields.permission_mode, fields.acp_mode].filter(Boolean).join(" · "));
      }
    }
    if (!details.some(Boolean)) return false;
    const version = edit?.read()?.generation;
    const revision = origin.revision;
    saves.draft(t("待确认", "Awaiting confirmation"));
    confirmRemoval([origin.params.provider_id, ...details, revision].filter(Boolean).join("\n"),
      removal?.title ?? t("确认更改", "Confirm changes"), () => {
        if (edit?.read()?.generation === version && origin.revision === revision && matches(origin, view!)) proceed();
      }, () => {
        removal?.cancel();
        origin.changed();
        updateReturnModel(true);
        retain(origin.fields);
        showDraft();
      });
    return true;
  }

  function startAdding(owner: Negotiated, next: ConfigView, id = "", product = "codex") {
    requested = id;
    source = "";
    adding = { instance: owner.instance_id, revision: next.saved_revision, initial: next.state === "missing" };
    setup.begin(adding.initial, id, product);
    setupEdit();
    detail.scrollTop = 0;
  }

  function setupCurrent() {
    return !!adding && adding.instance === ack?.instance_id && view?.state === (adding.initial ? "missing" : "editable")
      && adding.revision === view.saved_revision;
  }

  function needsCheck() {
    return result !== undefined && "verify" in result && result.verify;
  }

  function canOpenProject() {
    return providersOpen() && !workspace() && !creation && !adding && !editor?.hasDraft() && !editor?.deleting && !writing && !reading && !saves.blocked()
      && result && "receipt" in result && result.added && result.instance === ack?.instance_id
      && view?.state === "editable" && result.receipt.saved_revision === view.saved_revision;
  }

  function verifyReceipt(handle: Edit<RawFields>) {
    const original = handle.read();
    const receipt = original?.receipt;
    if (!receipt || !ack) return;
    const owner = ack;
    const token = generation;
    const params = credentials?.params ?? editor?.params ?? {};
    handle.verify(async ctx => {
      const reply = await editReceipt(receipt);
      if (owner !== ack || token !== generation) return;
      if (reply?.error) {
        let reason = problem({ code: reply.error }, false).message;
        const { password, credentialTarget } = original.raw;
        const check = original.config;
        if (receipt.method === "credential_set" && check?.provider && check.credential === 0
          && typeof password === "string" && typeof credentialTarget === "string") {
          // Setup's first step was already verified. A late refusal belongs
          // to the original key only, never to the provider creation.
          reason = t("配置已保存，凭据未保存。", "Configuration saved. Credentials not saved. ") + reason;
          const key = configEdit<RawFields>(owner, handle.workspace, { active_file: check.file, saved_revision: original.base },
            "credential", JSON.stringify([check.provider, check.credential]));
          if (!key.read()) key.change({ value: password, target: credentialTarget }, undefined, { reason });
          ctx.applied(original.base);
        } else ctx.fail(reason);
        uncertain = undefined;
        result = { instance: owner.instance_id, verify: false, message: reason };
        await load(false, params);
        return;
      }
      if (!reply?.config) {
        const message = errors.get("run_unresolved")! + " · " + receipt.request_id;
        ctx.unknown(message);
        result = { instance: owner.instance_id, verify: true, message };
        return render();
      }
      const current = original.config && await readConfigReceipt(reply.config, original.config);
      if (!current || token !== generation || owner !== ack) return ctx.unknown(errors.get("run_unresolved")!);
      if (current === "conflict") {
        ctx.fail(completedConflict);
        uncertain = undefined;
        result = { instance: owner.instance_id, verify: false, message: completedConflict };
        await load(false, params);
        return;
      }
      const target = original.raw.target ?? original.raw.credentialTarget;
      if (original.config?.credential !== undefined && typeof target === "string") {
        const binding = current.provider && credentialBindings(current.provider.id, current.provider.options)[original.config.credential];
        if (JSON.stringify(binding) !== target) return ctx.unknown(errors.get("run_unresolved")!);
      }
      const password = original.raw.password;
      if (typeof password === "string" && password && receipt.method.startsWith("config_") && current.provider) {
        const binding = credentialBindings(current.provider.id, current.provider.options)[0];
        if (binding?.target.field !== "apiKey" || JSON.stringify(binding) !== original.raw.credentialTarget) return ctx.unknown(errors.get("run_unresolved")!);
        credentialEdit(owner, current, binding, handle.workspace).change(secretDraft(binding, password), undefined,
          { reason: t("配置已生效，密钥仍待确认。", "Settings applied. The key still needs confirmation.") });
      }
      ctx.applied(current.saved_revision);
      uncertain = undefined;
      result = { instance: owner.instance_id, receipt: reply.config, summary: t("已核实原回执。", "Original receipt verified.") };
      if (!handle.read()) closeEditor();
      await load(false, params, assignments ? "bindings" : "select");
    });
  }

  function hasDraft() {
    return !!credentials || !!adding && setup.dirty()
      || !!editor && (editor.hasDraft() || editor.deleting || editor.newModel);
  }

  function matches(draft: Editor, next: ConfigView) {
    return draft.instance === ack?.instance_id && draft.revision === next.saved_revision && canEdit(next);
  }

  function editorConnection() {
    return providersOpen() && editor && !editor.deleting && view && matches(editor, view)
      && !reading && !writing && !needsCheck() ? ack : undefined;
  }

  let sameInspection: (() => boolean) | undefined;
  function invalidateInspections() {
    sameInspection = undefined;
    inspections.invalidate();
    management.invalidate();
  }

  function renderInspections() {
    const saved = view;
    const draft = editor;
    const available = providersOpen() && !assignments && !reading && !writing;
    const clean = ack && !creation && !needsCheck() && !adding && !credentials && saved?.state === "editable"
      && (!draft || !draft.deleting && !draft.hasDraft() && matches(draft, saved));
    // A status repaint must not restart a pending ticket or reset the catalog.
    if (available && clean && sameInspection?.()) return;
    sameInspection = undefined;
    inspections.dispose();
    management.dispose();
    if (!available || !connection) return;
    const owner = connection;
    const token = generation;
    const current = () => providersOpen() && connection === owner && token === generation && (!creation || creation.request.current());
    const provider = view?.provider;
    if (clean) {
      sameInspection = () => current() && saved === view && draft === editor;
      const target = draft?.ui && provider && draft.params.provider_id === provider.id && !draft.params.model_key
        ? { provider, remove, reset, ui: draft.ui,
          ...(draft.version && { version: draft.version }) } : undefined;
      management.show(owner, saved.saved_revision, current, target);
    }
    if (!ack || !view || !provider || !draft || draft.params.provider_id !== provider.id || draft.params.model_key
      || draft.deleting || draft.hasDraft() || credentials || needsCheck() || !matches(draft, view)) {
      return inspections.show(owner, current);
    }
    const target = { provider_id: provider.id, expected_revision: view.saved_revision };
    if (view.state !== "editable") return inspections.show(owner, current, target);
    inspections.show(owner, current, {
      ...target, provider, view, selecting: !!creation, ...(catalog && { catalog }), ...(draft.ui && { ui: draft.ui }),
      onApply(change) {
        if (current() && draft === editor) applyHttpModel(change);
      },
      onSelect(model_key, saved_revision, discovered, configured = false) {
        if (!current() || draft !== editor || draft.hasDraft() || credentials || needsCheck() || saves.pending() || saved_revision !== draft.revision) return;
        void load(false, { provider_id: provider.id, model_key }, { revision: saved_revision, discovered, configured });
      },
    });
  }

  form.addEventListener("input", invalidateInspections);
  for (const fields of [host, form]) {
    // Adding or withdrawing a header changes the draft without an input event.
    fields.addEventListener("click", event => {
      if ((event.target as Element).closest(".provider-references + button, .provider-reference > button")) {
        if (fields === host) editor?.ui?.draft();
        invalidateInspections();
        edited();
        if (automatic()) scheduleDraft(false);
      }
    });
  }

  // A refresh never rebases a patch. Show the current projection separately.
  function compare(draft: Editor, next: ConfigView, verify: boolean) {
    comparison.replaceChildren();
    const stale = !matches(draft, next);
    if (stale) comparison.append(element("p", t("版本或连接已变化。请对照当前内容与草稿，确认后继续编辑。",
      "The version or connection changed. Compare the current settings with your draft before continuing.") +
      "\n" + draft.revision + " → " + next.saved_revision, "warning"));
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
    const key = declarationKey(draft.params);
    if (key && !next.model) {
      comparison.append(element("p", draft.params.prefixed_key ? changedModelKey
        : t("当前文件中没有此模型条目。", "This model isn’t in the current file.")));
      return;
    }
    const details = element("details");
    if (draft.officialModels && next.provider.driver) {
      const ids = next.provider.model_ids ?? [];
      const efforts = new Map(Object.entries(next.provider.model_efforts ?? {}));
      const supported = new Map(Object.entries(next.provider.supported_efforts ?? {}));
      const driver = next.provider.driver;
      const rows = ids.map(id => [id, efforts.has(id) && t("推理强度 ", "Reasoning effort ") + effortLabel(driver, efforts.get(id)!),
        supported.has(id) && t("已声明 ", "Declared ") + supported.get(id)!.map(value => effortLabel(driver, value)).join(t("、", ", "))].filter(Boolean).join(" · "));
      // Connection and catalog edits share one revision. Keep both visible
      // for comparison, without mounting a second discovery controller.
      const latest = createProviderEditor(next.provider.id, next.provider, () => ack);
      latest.fields.disabled = true;
      details.append(element("summary", t("核对已保存的实例与模型目录（只读）", "Review saved provider and catalog (read-only)")),
        latest.fields, element("h3", t("模型目录", "Model catalog")),
        element("p", rows.join("\n") || t("目录为空。", "Empty catalog."), "sc-data"));
      if (next.provider.acp_mode) details.append(element("p", t("程序模式 · ", "Program mode · ") + next.provider.acp_mode));
      comparison.append(details);
      return;
    }
    const latest = key ? createModelEditor(next.provider.id, key, next, { selected: draft.params.model_key! })
      : createProviderEditor(next.provider.id, next.provider, () => ack);
    latest.fields.disabled = true;
    latest.heading.textContent = key ? next.provider.id + "/" + draft.params.model_key : next.provider.id;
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

  function hasNewCatalogModel() {
    const saved = view?.provider?.model_ids ?? [];
    return !!editor?.modelIds?.().some(id => !saved.includes(id));
  }

  function manualEntry() {
    return !!adding || !!creation || !!editor?.newModel || hasNewCatalogModel();
  }

  function automatic() {
    return !!editor && !editor.deleting && !manualEntry() && !credentials && !reading && !writing && !confirming
      && !!view && matches(editor, view) && !needsCheck() && !!ack && providersOpen();
  }

  const pendingCreation = t("待创建", "Pending creation");
  const required = t("请补全草稿", "Incomplete draft");
  const locate = element("button", t("定位程序路径", "Locate executable"), "quiet");
  locate.hidden = true;
  byId("settings-draft").after(locate);
  locate.onclick = locateProgram;
  function locateProgram() {
    if (!missing.has("program")) return;
    editor?.ui?.select("connection");
    const field = (editor?.fields ?? form).querySelector<HTMLElement>(".provider-executable");
    if (field) focusRepairField(field);
  }
  function missingMessage() {
    if (missing.has("draft")) return t("无法恢复此草稿，请放弃后重新填写。", "Couldn’t restore this draft. Discard it and enter your settings again.");
    const names: Record<string, string> = {
      program: t("本机可执行程序", "local executable"), command: t("ACP 程序和参数", "ACP program and arguments"),
      password: t("API 密钥", "API key"), key: t("密钥变量名", "key variable"), url: t("API 基址", "API base URL"),
      path: t("请求路径", "request path"), references: t("凭据引用和请求头", "credential references and headers"),
      lang: "LANG", lc: "LC_ALL", model: t("模型", "model"), catalog: t("模型目录", "model catalog"),
      display_name: t("显示名称", "display name"), id: t("实例 ID", "instance ID"),
    };
    return t("请补填草稿中未保留的内容 · ", "Reenter private draft fields · ")
      + [...missing].map(key => names[key] ?? key).join(t("、", ", "));
  }
  function scheduleDraft(immediate: boolean, confirmed?: ConfigOperation[]) {
    if (!edit || !editor) return;
    const draft = editor;
    const { raw, safe, missing: partial } = capture(draft.fields);
    const owner = ack;
    saves.schedule(edit, raw, safe, partial, immediate, missing.size ? undefined : async ctx => {
      if (owner !== ack || draft.revision !== ctx.base) return ctx.fail(errors.get("config_conflict")!);
      await saveDraft(draft, ctx, confirmed);
    }, missing.size ? required : undefined);
    showDraft();
  }

  function editorIntent() {
    return assignments ? "bindings" : "select";
  }

  // A receipt can advance the revision while newer input keeps the form
  // mounted. Even a later no-op edit must finish the deferred readback.
  async function reconcileClean(draft: Editor) {
    if (draft.loadedRevision === draft.revision) renderInspections();
    else await load(false, draft.params, editorIntent(), true);
  }

  async function saveDraft(draft: Editor, ctx: EditContext, confirmed?: ConfigOperation[]) {
    if (draft !== editor || !automatic() || saves.blocked() || draft.fields.disabled) return;
    if (!draft.dirty() && !draft.failed) {
      ctx.applied(draft.revision);
      showDraft();
      return;
    }
    const delta = confirmed ?? draft.operations();
    const ops = !confirmed && draft.failed?.ops && (delta || !draft.dirty())
      ? correctedDraft(draft.failed.ops, delta ?? []) : delta;
    if (!ops) {
      if (draft.dirty()) {
        const invalid = draft.fields.querySelector<HTMLInputElement>("input:invalid, select:invalid, textarea:invalid");
        const reason = invalid?.validationMessage || t("请检查输入内容。", "Check your changes.");
        message(status, reason);
        status.classList.add("warning");
        saves.status(reason);
        ctx.fail(reason);
      } else {
        ctx.applied(draft.revision);
        message(status, "");
        showDraft();
        if (!saves.more()) await reconcileClean(draft);
      }
      return;
    }
    if (!confirmed && confirmChanges(ops, () => scheduleDraft(true, ops))) return ctx.fail(t("待确认", "Awaiting confirmation"));
    const snapshot = draft.staged();
    const submitted = edit!.read()!.raw;
    const baseline = draft.baseline;
    if (baseline) {
      // Preserve a revert typed while this patch is in flight, including on
      // refusal. Only the verified receipt can make these fields defaults.
      draft.baseline = { ...baseline };
      for (const key of Object.keys(submitted)) delete draft.baseline[key];
    }
    draft.stage?.(ops);
    message(status, "");
    showDraft();
    await applyConfig(ops, { snapshot }, ctx);
    if (baseline) draft.baseline = draft.failed ? baseline : { ...baseline, ...submitted };
  }

  function toggleProvider(provider_id: string, enabled: boolean) {
    if (!providersOpen() || !ack || view?.state !== "editable" || reading || writing || manualEntry()
      || confirming || credentials || editor?.deleting || needsCheck() || saves.blocked()) return false;
    const box = editor?.fields.querySelector<HTMLInputElement>(".provider-enabled");
    if (box && editor?.params.provider_id === provider_id) {
      if (editor.fields.disabled) return false;
      box.checked = enabled;
      box.dispatchEvent(new Event("input", { bubbles: true }));
    } else {
      saves.flush();
      if (saves.pending() || editor?.hasDraft()) return false;
      queueAction([{ op: "put_provider", provider_id, fields: { enabled } }]);
    }
    return true;
  }

  function setMain(model: string) {
    if (!automatic() || !view || saves.blocked()) return;
    if (saves.pending() || editor?.hasDraft()) {
      message(status, t("请先完成当前更改，再设置默认主模型。", "Finish the current changes before setting the default model."));
      return;
    }
    queueAction([{ op: "set_binding", slot: "main", ref: model }], { main: model });
  }

  function applyHttpModel(change: HttpModelChange) {
    const { provider_id, expected_revision, ops, selectModel } = change;
    if (!ack || !editor || editor.hasDraft() || reading || writing || needsCheck() || saves.pending() || saves.blocked()
      || view?.state !== "editable" || !view.provider?.options || view.provider.id !== provider_id
      || !matches(editor, view) || expected_revision !== editor.revision
      || selectModel && (!creation || !selectModel.startsWith(provider_id + "/"))) return;
    const binding = ops.find(op => op.op === "set_binding" && op.slot === "main");
    const main = binding?.op === "set_binding" && binding.ref;
    queueAction(ops, { expected_revision, ...(main && { main }), ...(selectModel && { selectModel }) });
  }

  type Action = { snapshot?: number; main?: string; expected_revision?: string; selectModel?: string };
  function authorizedCommand(owner: Negotiated, params: ConfigApplyParams | ConfigInitParams) {
    const change = "ops" in params ? params.ops.find(op => op.op === "put_provider") : params.provider;
    const fields = change?.fields;
    if (!fields?.acp_args) return true;
    const authorize = adding ? setup.authorizeCommand : editor?.authorizeCommand;
    return !!fields.executable && !!authorize?.(owner, fields.executable, fields.acp_args);
  }
  function queueAction(ops: ConfigOperation[], action: Action = {}) {
    const owner = ack!, origin = view!;
    const op = ops[0];
    const key = "provider_id" in op ? op.provider_id : "bindings";
    const handle = configEdit<RawFields>(owner, workspace(), origin, "action", key);
    if (handle.blocked()) return message(status, t("请先核实上次配置写入。", "Check the previous settings receipt first."));
    saves.schedule(handle, { change: JSON.stringify(ops) }, {}, true, true, async ctx => {
      if (owner !== ack || origin !== view || !providersOpen()) return ctx.fail(errors.get("write_not_submitted")!);
      await applyConfig(ops, action, ctx);
      if (handle.read()?.receipt) uncertain = handle;
    });
  }

  async function applyConfig(ops: ConfigOperation[], action: Action, ctx: EditContext) {
    const owner = ack!;
    const check = configCheck(view!.active_file, ops);
    const guard = writeGuard(owner, ctx, check);
    const { snapshot, main, selectModel } = action;
    const draft = editor;
    const source = creation;
    const expected_revision = action.expected_revision ?? view!.saved_revision;
    const params = draft?.params ?? (main ? { provider_id: main.split("/")[0] } : {});
    const intent = editorIntent();
    invalidateInspections();
    result = undefined;
    message(feedback, "");
    saveFailure.show();
    if (!snapshot) {
      directory.disabled = true;
      if (draft) draft.fields.disabled = true;
    }
    let receipt: ConfigWriteReceipt;
    try {
      const params = { expected_revision, ops };
      receipt = await config_apply({ ...guard, params, current: () => ctx.current() && guard.current() && authorizedCommand(owner, params) });
      await readBack(owner, receipt, check);
    } catch (error) {
      const failure = problem(error, true);
      if (draft && snapshot) retainDraft(draft, snapshot, ops);
      const reason = failure.message + (snapshot && !failure.conflict ? t(" 草稿已保留，修正后自动生效。", " Draft retained. Correct the fields to resume.") : "");
      if (failure.unknown) {
        uncertain = edit;
        ctx.unknown(reason);
      } else {
        ctx.fail(reason);
        if (error === superseded && draft === editor && snapshot && saves.more()) edit?.pause(reason);
      }
      result = { instance: owner.instance_id, verify: failure.verify, message: reason, failure: failure.failure };
      saves.fail(reason);
      if (owner === ack && (failure.verify || error === superseded)) observeRevision();
      hub.reset();
      if (guard.current() && draft === editor) await load(false, params, snapshot ? "open" : intent);
      else render();
      return;
    }
    ctx.applied(receipt.saved_revision);
    if (draft && snapshot) {
      draft.confirmed(snapshot, ops);
      delete draft.failed;
    }
    if (!guard.current() || draft !== editor) {
      if (owner === ack) observeRevision(receipt.saved_revision, expected_revision, ops);
      const message = t("原连接已确认保存，请核实当前配置。", "Saved on the previous connection. Verify current settings.");
      saves.fail(message);
      result = { instance: owner.instance_id, verify: true, message };
      render();
      return;
    }
    view = { ...view!, ...receipt };
    if (main) result = { instance: owner.instance_id, receipt, main,
      summary: t("已设为主模型 · ", "Main model set to ") + main };
    if (draft) draft.revision = receipt.saved_revision;
    for (const op of ops) if (op.op === "put_provider" && op.fields.enabled !== undefined) hub.settle(op.provider_id, op.fields.enabled);
    observeRevision(receipt.saved_revision, expected_revision, ops);
    if (selectModel && source && source === creation && source.request.current()) {
      source.finish(selectModel);
      return;
    }
    if (saves.more() || draft?.hasDraft()) return;
    await load(false, params, intent, true);
  }

  function canKeep() {
    if (!providersOpen() || !ack || !view || !address || !edit || edit.workspace !== workspace()
      || address.file !== view.active_file || address.mode !== ack.mode || reading || writing || confirming
      || needsCheck() || saves.blocked() || edit.blocked() || !edit.read() || missing.has("draft")) return false;
    if (adding) return !setupCurrent() && source === setup.source()
      && view.state === (adding.initial ? "missing" : "editable");
    if (!editor || editor.deleting || matches(editor, view) || !canEdit(view)) return false;
    const { provider_id, model_key } = editor.params;
    return !provider_id || view.provider?.id === provider_id && (!model_key || editor.newModel === !view.model);
  }

  keep.onclick = event => {
    if (!event.isTrusted || event.detail > 1 || !canKeep()) return;
    const { raw, safe, missing } = capture(editor?.fields ?? form);
    if (!edit!.discard()) return;
    const handle = configEdit<RawFields>(ack!, workspace(), view!, address!.kind, address!.id);
    handle.change(raw, safe, { missing, reason: t("已保留输入。请核对后继续编辑。", "Input retained. Review it before editing.") });
    result = undefined;
    if (editor) {
      // Rebuild controls and confirmations from the reviewed version. A
      // concurrent change during this reread will require another comparison.
      const { params, newModel } = editor;
      closeEditor();
      void load(false, params, newModel ? "create" : editorIntent());
    } else {
      edit = handle;
      adding!.instance = ack!.instance_id;
      adding!.revision = view!.saved_revision;
      setup.restored();
      render();
    }
  };

  function showDraft() {
    const local = edit?.read();
    const dirty = (local || editor?.hasDraft() || adding && setup.dirty() || credentials?.hasSecret()) && !writing;
    if (editor && !editor.deleting && !creation) {
      save.hidden = !manualEntry();
      if (!save.hidden) save.textContent = t("创建模型", "Create model");
      if (editor.ui) editor.ui.toggle.disabled = editor.fields.disabled || save.disabled || !save.hidden || editor.hasDraft();
    }
    keep.hidden = !canKeep();
    discard.hidden = !dirty || !!local?.receipt || !providersOpen();
    if (providersOpen() && (!discard.hidden || !save.hidden)) byId("settings-actions").hidden = false;
    locate.hidden = !dirty || !missing.has("program") || !!local?.receipt || !providersOpen();
    const reason = missing.size ? missingMessage() : local?.reason;
    message(byId("settings-draft"), dirty ? reason || t("草稿", "Draft") : "");
  }

  function render() {
    const editing = !!editor || !!credentials || !!adding;
    const needsSetup = view?.state === "missing";
    const check = needsCheck();
    const busy = reading || writing;
    const blocked = saves.blocked();
    if (check) saves.fail(outcome());
    saves.manual(writing);
    const restart = view?.restart_required ?? (result && "receipt" in result
      && result.instance === ack?.instance_id && result.receipt.restart_required);
    const badge = writing ? t("保存中", "Saving") : check ? t("待核实", "Verify") : readError ? t("读取失败", "Load failed")
      : needsSetup ? t("待设置", "Setup needed") : view?.state === "invalid" ? t("需修复", "Needs repair") : restart ? t("需重启", "Restart needed") : "";
    const settingsBadge = byId("settings-badge");
    settingsBadge.textContent = badge;
    if (settingsBadge.title !== badge) settingsBadge.title = badge;
    const canInspect = supportsMethod(connection,"provider_probe");
    const canBrowse = connection?.capabilities.includes("profiles") ?? false;
    const access = !connection ? t("未连接", "Disconnected")
      : !ack ? canBrowse ? t("目录只读", "Read-only catalog") : canInspect ? t("仅可检查", "Checks only") : t("无配置管理权限", "No configuration access") : "";
    const state = [badge || (reading ? t("读取中", "Loading") : ""), access, !busy && !check && hasDraft() && t("继续编辑", "Keep editing")].filter(Boolean).join(" · ");
    const providerState = byId("settings-provider-state");
    providerState.textContent = links.state.textContent = state;
    providerState.classList.toggle("warning", check || !!readError || !!restart);
    links.add.disabled = !ack;
    existing.disabled = links.manage.disabled = !ack && !canBrowse && !canInspect && !editing && !writing && !result;
    if (providersOpen()) {
      page(adding?.initial ? t("首次设置", "First setup")
        : credentials ? t("本地凭据", "Local credentials") : editor?.params.model_key ? t("模型设置", "Model settings")
        : assignments ? t("默认分配", "Default assignments") : t("模型与连接", "Models & connections"), assignments);
    }
    feedback.classList.toggle("warning", !!result && "message" in result);
    message(feedback, outcome());
    if (result && "receipt" in result && result.main && !assignments && view?.main === result.main
      && result.instance === ack?.instance_id && result.receipt.saved_revision === view.saved_revision) {
      const shortcut = element("button", t("查看绑定", "View assignments"), "quiet");
      shortcut.onclick = event => { if (event.detail <= 1) bindings.click(); };
      feedback.replaceChildren(result.summary + " ", shortcut);
    }
    saveFailure.show(result && "message" in result ? result.failure : undefined);
    const inConsole = editor?.ui && view && matches(editor, view) && !editor.hasDraft();
    configFailure.show(readError ? readFailure : reading || inConsole || adding && view?.provider ? undefined : view?.failure);
    const stale = adding && view && !setupCurrent() ? t("配置版本或连接已变化。请核对当前配置和输入，再决定保留或放弃。",
      "Settings or the connection changed. Compare the current settings with your input before keeping or discarding it.")
      + "\n" + adding.revision + " → " + view.saved_revision : "";
    const readOnly = !ack && canBrowse && !editing && !check && !busy;
    const readOnlyModels = !!editor?.officialModels && !(ack?.mode === "persistent");
    const hint = readOnly ? t("本次连接没有配置管理权限，已添加的模型仅供查看。",
      "No configuration management permission. Saved models are read-only.")
      : blocked ? t("更新期间暂时无法修改。", "Editing paused during update.")
      : writing ? t("正在等待保存回执…", "Waiting for save confirmation…")
      : reading ? t("正在读取本机配置…", "Reading local settings…") : unavailable || readError || stale
      || (readOnlyModels ? t("官方模型目录只读。请重新连接支持配置修改的持久 Core 后保存。",
        "The official model catalog is read-only. Reconnect to a Core that allows configuration changes in persistent mode before saving.") : "");
    message(status, hint);
    status.classList.toggle("sc-busy", busy && !blocked && !readOnly && !check);
    status.classList.toggle("warning", !!readError || !!stale || readOnlyModels);
    byId("settings-overview").hidden = !stale && !readOnly && (!view || (needsSetup && !view.runtime_revision)
      || editing && !comparison.childElementCount && !view.diagnostic);
    byId("settings-versions").hidden = !view;
    byId("settings-diagnostic").hidden = !view?.diagnostic;
    byId("settings-file").parentElement!.hidden = !view;
    if (!reading && !editing) {
      origin = undefined;
      directAdd = undefined;
    }
    if (!directory.hidden && (busy || editing) && document.activeElement instanceof HTMLElement
      && directory.contains(document.activeElement)) {
      origin = document.activeElement;
    }
    byId("settings-bindings").hidden = (!stale && editing && !comparison.childElementCount) || !view || needsSetup
      || view.diagnostic?.code === "invalid_json" || view.diagnostic?.code === "duplicate_key";
    // Keep the original assignment editor reachable for receipt verification.
    bindings.disabled = !ack || !!creation || writing || !assignments && (check || !view || !canEdit(view));
    directory.disabled = busy || check || blocked;
    const directoryView = readOnly ? "readonly" : view && (canEdit(view) || needsSetup) ? view : undefined;
    if (!providersOpen() || creation && !adding || assignments || editor?.deleting || check) hub.show(undefined);
    else if (!busy) hub.show(directoryView, catalog, !!creation);
    tools.hidden = directory.hidden;
    hub.search.disabled = busy || check || blocked;
    const product = adding ? setup.source() : editor?.ui && view?.provider ? productKey(view.provider) : undefined;
    hub.select(editor?.params.provider_id ?? credentials?.params.provider_id ?? "", !!editor?.params.provider_id
      && !editor.ui && !editor.params.model_key && !editor.deleting && !creation && !check && !busy && !!view && matches(editor, view),
      product, adding ? byId("setup-provider-name") : editor?.ui?.name);
    host.hidden = !editor && !credentials;
    const initial = adding?.initial && (!view || needsSetup);
    back.hidden = !providersOpen() || assignments || !creation && (!!editor?.ui || !editing && !enterAdd && !origin || !!initial || !!directAdd);
    back.textContent = creation ? t("取消选用", "Cancel selection") : t("返回", "Back");
    back.disabled = writing || check;
    dismiss.hidden = !back.hidden || !!editor || !initial && !directAdd;
    dismiss.textContent = writing || check ? t("暂时关闭", "Close for now") : initial ? t("稍后配置", "Set up later")
      : directAdd ? t("返回", "Back") : t("完成", "Done");
    if (editor) {
      const current = editorConnection();
      editor.showBudget?.(current && view && editor.loadedRevision === view.saved_revision
        && editor.params.provider_id === view.provider?.id && editor.params === viewedSelection ? view : undefined);
      editor.fields.hidden = !!creation && !editor.officialModels && !editor.params.model_key;
      editor.fields.disabled = busy || check || blocked || !view || !matches(editor, view) || readOnlyModels || (!!(editor.syncConnection || editor.live) && !current);
      if (!current) editor.live?.stop();
      else {
        editor.syncConnection?.();
        if (editor.loadedRevision === editor.revision && !editor.hasDraft()) void editor.live?.update();
      }
    }
    if (credentials) {
      credentials.fields.disabled = busy || check || blocked || !view || !ack || !providersOpen();
      if (credentials.fields.disabled) credentials.suspend();
    }
    if (!view) comparison.replaceChildren();
    form.hidden = !adding;
    byId<HTMLFieldSetElement>("setup-fields").disabled = busy || check || blocked || !ack || !setupCurrent();
    save.hidden = form.hidden && (!editor || !manualEntry() && !editor.deleting);
    save.disabled = !providersOpen() || busy || check || blocked || !ack || !view || (editor ? !matches(editor, view) : !setupCurrent());
    if (editor) {
      save.textContent = editor.deleting
        ? editor.params.model_key ? t("确认删除模型", "Confirm model deletion") : t("确认删除实例", "Confirm instance deletion")
        : t("创建模型", "Create model");
      remove.title = editor.params.model_key ? t("删除模型…", "Delete model…") : t("删除实例…", "Delete instance…");
      remove.setAttribute("aria-label", remove.title);
    } else if (!form.hidden) setup.update();
    if (creation && editor) {
      save.hidden = editor.fields.hidden;
      save.textContent = manualEntry() && (editor.newModel || hasNewCatalogModel()) ? t("创建并选用", "Create and use") : t("选用", "Use");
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
    panel.classList.toggle("confirm-deletion", providersOpen() && !!editor?.deleting);
    if (form.hidden) save.className = editor?.deleting ? "danger"
      : editor && (view?.provider || view?.model || !editor.params.provider_id) ? "warning" : "primary";
    if (readOnlyModels || editor?.permissionBlocked?.()) save.disabled = true;
    remove.hidden = !!creation || !editor?.params.provider_id || editor.deleting || !(editor.params.model_key ? view?.model : view?.provider);
    manage.disabled = remove.disabled = save.disabled;
    iconReason(remove, !remove.disabled ? "" : busy ? t("正在处理配置", "Processing settings")
      : check || blocked ? t("请先核实更改", "Verify changes first") : t("当前无法修改此配置", "These settings cannot be changed right now"));
    refresh.hidden = !check && !readError && !!editor && !comparison.childElementCount && view?.state === "editable" || !ack && !check;
    refresh.disabled = busy || !ack;
    refresh.setAttribute("aria-busy", String(reading && !!ack && !check));
    if (check) {
      refresh.classList.remove("icon");
      refresh.textContent = credentials ? t("核实凭据目标", "Verify credential target") : t("核实配置", "Verify configuration");
      refresh.setAttribute("aria-label", refresh.textContent);
    } else if (!refresh.classList.contains("icon")) {
      iconButton(refresh, "refresh", t("重新读取本机配置", "Reload local settings"));
    }
    iconReason(refresh, busy ? t("正在处理配置", "Processing settings") : !ack ? t("当前无法读取配置", "Settings unavailable") : "");
    if (providersOpen() && result && !check) saves.status("message" in result ? result.message : "");
    else if (providersOpen() && adding && !busy && !check && !saves.pending()) {
      saves.draft(missing.size ? required : setup.dirty() ? undefined : pendingCreation);
    } else if (providersOpen() && editor?.hasDraft() && !check && !saves.pending()) saves.draft();
    if (readError && providersOpen()) saves.status(readError);
    projectButton.hidden = !canOpenProject();
    byId("settings-actions").hidden = !providersOpen() || save.hidden && refresh.hidden && dismiss.hidden && back.hidden && projectButton.hidden;
    showDraft();
    renderInspections();
    if (editor?.ui && !reset.isConnected && !busy && !check && ack) {
      if (editor.fields.disabled) host.prepend(reset);
      else editor.ui.advanced.append(reset);
    }
    if (providersOpen() && !panel.contains(document.activeElement)) title.focus();
  }

  function open(add: boolean, shortcut?: (() => boolean) | ProviderRepair, assign = false) {
    if (uncertain && !uncertain.read()?.receipt) {
      uncertain = result = undefined;
      closeEditor();
    }
    if (providersOpen()) {
      if (writing || needsCheck()) return title.focus();
      if (adding?.initial && setupCurrent()) return hub.search.focus();
      if (!assign && !shortcut && !add && !assignments && (editor?.ui || adding)) return hub.search.focus();
      if (reading) {
        generation++;
        reading = false;
      }
      closeEditor();
      result = undefined;
    }
    if (!needsCheck()) {
      assignments = assign;
      saves.status();
    }
    const repair = typeof shortcut === "object" && !needsCheck() && !hasDraft() ? shortcut : undefined;
    autoSelect = !assignments && !add && !repair && !needsCheck();
    body.hidden = byId("settings-actions").hidden = false;
    detail.scrollTop = 0;
    enterAdd = add && !!ack && !editor && !credentials && !writing && !needsCheck();
    directAdd = enterAdd && typeof shortcut === "function" ? shortcut : undefined;
    if (ack && !reading && !writing && !needsCheck()) {
      if (repair) void load(false, { provider_id: repair.provider_id }, "select", false, repair);
      else void load();
    } else render();
    if (!form.hidden && !reading && !writing && !needsCheck()) hub.search.focus();
    else title.focus();
  }

  // One read per ACK at a time. A reconnect invalidates even a same-instance
  // read, but never clears a draft or resolves an outstanding write.
  async function load(verify = false, params: ConfigGetParams = credentials?.params ?? editor?.params ?? {},
    intent: "open" | "select" | "reuse" | "create" | "bindings" | "delete"
      | { revision: string; discovered?: readonly string[]; configured?: boolean } = assignments ? "bindings" : "open",
    reconcile = false, repair?: ProviderRepair, returning?: ReturnType<typeof providerPosition>) {
    if (!ack || reading || writing) return;
    const owner = ack;
    const from = typeof intent === "object" || intent === "delete" ? providerPosition() : undefined;
    if (!form.hidden) setup.stop();
    const token = ++generation;
    reading = !reconcile;
    readError = "";
    readFailure = undefined;
    if (!reconcile) render();
    const previous = editor;
    const previousSetup = adding;
    const candidate = typeof intent === "object";
    let restoreFocus: (() => void) | undefined;
    try {
      let next = await config_get({ params: params.provider_id && params.model_key && !params.prefixed_key
        ? { provider_id: params.provider_id, model_key: params.model_key, include_budget: true, include_candidates: true } : params });
      if (token !== generation) return;
      if (reconcile) {
        if (saves.more() || editor?.hasDraft()) return;
        const existing = editor?.fields;
        if (existing) {
          const selectedSection = editor?.ui?.active();
          const tabFocused = document.activeElement?.getAttribute("role") === "tab";
          const restore = editorFocus(document.activeElement);
          const expanded = new Set(Array.from(existing.querySelectorAll("details[open] > summary"), node => node.textContent));
          const scroll = detail.scrollTop;
          restoreFocus = () => {
            if (!editor) return;
            editor.fields.querySelectorAll("details").forEach(node => {
              const summary = node.querySelector("summary");
              if (summary && expanded.has(summary.textContent)) node.open = true;
            });
            if (selectedSection) editor.ui?.select(selectedSection);
            if (tabFocused) editor.ui?.root.querySelector<HTMLElement>('[aria-selected="true"]')?.focus({ preventScroll: true });
            else if (restore && !restore()) title.focus({ preventScroll: true });
            detail.scrollTop = scroll;
          };
        }
        closeEditor();
      }
      observeRevision(next.saved_revision);
      if (repair && (!repair.current() || owner !== ack || !supportsMethod(owner, "config_apply")
        || next.state !== "editable" || next.provider?.id !== repair.provider_id || (next.provider.driver ?? "native") !== repair.driver)) {
        reading = false;
        readError = t("会话或提供方已变化，请重新核对实例。", "The conversation or provider changed. Check the instance again.");
        return render();
      }
      const { provider_id, model_key: selectedModel } = params;
      if (returning && (returning.id !== provider_id || returning.revision !== next.saved_revision
          || next.provider?.id !== provider_id || owner !== ack)) returning = undefined;
      if (intent === "reuse" && (next.state !== "editable" || next.provider?.id !== provider_id
        || !creation && view?.saved_revision !== next.saved_revision)) {
        throw { code: "config_conflict" };
      }
      // An editor switch requires a clean draft and the same saved version,
      // even when only the local credentials changed.
      if (candidate && (!providersOpen() || owner !== ack || !previous || previous !== editor || previous.hasDraft()
        || credentials || needsCheck() || !provider_id || previous.params.provider_id !== provider_id
        || previous.revision !== intent.revision || next.saved_revision !== intent.revision
        || next.state !== "editable" || next.provider?.id !== provider_id
        || !selectedModel || !next.provider.options)) {
        throw { code: "config_conflict" };
      }
      let alias: string | undefined;
      // Resolve a new selection exact-first. A reread stays on the original
      // declaration even if a different key now matches the same reference.
      const selecting = intent === "select" && previous?.params !== params || candidate && intent.configured;
      if (selecting && provider_id && selectedModel && !params.prefixed_key && next.provider?.options && !next.model) {
        const lookup = { provider_id, model_key: selectedModel, prefixed_key: true, include_budget: true, include_candidates: true } as const;
        const fallback = await config_get({ params: lookup });
        if (token !== generation) return;
        observeRevision(fallback.saved_revision);
        if (fallback.saved_revision !== next.saved_revision) throw { code: "config_conflict" };
        if (fallback.model) {
          next = fallback;
          params = lookup;
        }
      }
      const model_key = declarationKey(params);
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
      viewedSelection = params;
      if (!editor || candidate || intent === "delete" || verify || editor.loadedRevision !== next.saved_revision) {
        const revision = next.saved_revision;
        catalog = next.state === "editable" && owner.capabilities.includes("profiles")
          ? savedCatalog(revision, () => providersOpen() && ack && owner.instance_id === ack.instance_id
            && ack.capabilities.includes("profiles") && view?.saved_revision === revision && !needsCheck() ? ack : undefined)
          : undefined;
      }
      // An unstarted form has no changes to protect and must not hide repairs.
      if (adding && !setup.dirty() && !setupCurrent()) closeEditor();
      if (verify && result && "message" in result && result.verify) {
        result.verify = false;
        saves.status();
        result.message += t("\n已重新读取，原请求未重发。", "\nReloaded. The original request was not resent.");
      }
      renderOverview(next);
      const create = (intent === "create" || candidate) && next.state === "editable";
      let draft: Draft | undefined;
      let officialModels = false;
      let ui: ProviderConsole | undefined;
      if (credentials) {
        credentials.verify(next);
      } else if (editor && !candidate) {
        if (intent === "delete" && matches(editor, next) && provider_id && next.provider && (!model_key || next.model)) {
          draft = createBindingEditor(next, catalog, {
            deletion: model_key ? { op: "delete_model", provider_id, model_key } : { op: "delete_provider", provider_id },
            alias,
          });
        } else compare(editor, next, verify || needsCheck() || editor.hasDraft());
      } else if (!editor && !adding && (next.state === "missing" || enterAdd && next.state === "editable")) {
        assignments = false;
        startAdding(owner, next);
      } else if (!adding && canEdit(next)) {
        if (!creation && provider_id && next.provider && next.state === "editable" && (!model_key || next.provider.driver)) {
          const provider = next.provider;
          const prompt = (model: string) => {
            if (!providersOpen() || editor?.ui !== ui || !automatic() || saves.pending() || saves.blocked()
              || view?.saved_revision !== next.saved_revision || owner !== ack) return;
            openPrompt({ model, provider: provider.id, driver: provider.driver ?? "native" }, next.saved_revision);
          };
          ui = createProviderConsole(provider, {
            title: hub.name(productKey(provider)), setMain, toggle: enabled => toggleProvider(provider.id, enabled),
            ...(supportsMethod(owner, "model_rule_save") && provider.enabled !== false && { prompt }),
          }, next.failure, reconcile ? previous?.ui?.filters : returning?.filters);
        }
        if (intent === "bindings") draft = createBindingEditor(next, catalog);
        else if (provider_id && next.provider?.driver && next.state === "editable" && !candidate) {
          officialModels = true;
          params = { provider_id };
          draft = createOfficialModels(next.provider, next, editorConnection, workspace,
            create && (owner?.mode === "persistent") ? model_key : undefined, ui, sourceOf);
        } else if (provider_id && model_key) {
          if (next.provider?.driver) readError = t("请打开对应的官方连接选模型，或在「默认分配」中填写完整引用。",
            "Open the official connection to choose a model or enter a full reference under Default assignments.");
          else if (!next.provider) readError = t("无法定位此 HTTP 实例，请先核对实例 ID。",
            "Can’t locate this HTTP instance. Check the instance ID first.");
          else if (params.prefixed_key && !next.model) readError = changedModelKey;
          else if (next.model || create) draft = createModelEditor(provider_id, model_key, next, {
            selected: selectedModel!, catalog, discovered: candidate ? intent.discovered : undefined,
            saveLimits(saved, change) {
              if (saved !== view || !automatic() || editor?.fields !== draft?.fields || editor?.params !== params || edit?.read()) return;
              applyHttpModel(change);
            },
          });
          else readError = t("此引用没有同名模型条目。请按「实例 ID/完整模型键」查找。若实例为 p、模型键本身为 p/m，请输入 p/p/m。",
            "No model matches that reference. Search by instance ID/full model key. For instance p with model key p/m, enter p/p/m.");
        } else if (provider_id) {
          if (next.provider) draft = createProviderEditor(provider_id, next.provider, editorConnection,
            ui, sourceOf);
          else if (create) startAdding(owner, next, provider_id);
          else readError = next.state === "invalid" ? t("无法定位此实例，请核对 ID 或手动修复原文件。",
            "Can’t locate the instance. Check the ID or repair the original file manually.") : t("该实例已不存在，请重新选择。", "The instance no longer exists. Choose another one.");
        }
      }
      if (draft) {
        if (from) providerPlace = from;
        host.dataset.direction = returning ? "back" : "forward";
        editor = { ...draft, params, instance: owner.instance_id, loadedRevision: next.saved_revision, revision: next.saved_revision, deleting: intent === "delete", officialModels,
          newModel: !!params.model_key && !next.model, ...(ui && { ui }) };
        const target = [params.provider_id, params.model_key];
        if (params.prefixed_key) target.push(model_key);
        editor.fields.dataset.editorScope = JSON.stringify([editor.instance, ...target, officialModels, editor.deleting]);
        comparison.replaceChildren();
        if (ui) editor.fields.append(ui.catalog, ui.connection, ui.advanced);
        host.replaceChildren(comparison, ...(ui ? [ui.root] : []), editor.fields, remove);
        mount(editor.deleting ? "deletion" : provider_id ? "provider" : "bindings", JSON.stringify(target), editor.fields);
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
              if (saves.pending() || editor.hasDraft()) return editor.inform(t("实例更改尚未生效，请核对字段和写入状态。",
                "Provider changes are pending. Check the fields and write status."));
              result = undefined;
              openCredentials(targets, editor.revision, false);
            };
          }
        }
      }
    } catch (error) {
      if (token !== generation) return;
      if (reconcile && (saves.more() || editor?.hasDraft())) return;
      if (editor || credentials || !params.provider_id) view = undefined;
      readError = problem(error, false).message;
      readFailure = failureOf(error);
      if (candidate) readError += t("\n请刷新设置并重新打开实例。", "\nRefresh settings and reopen the instance.");
    }
    reading = false;
    const focusSetup = (enterAdd || adding !== previousSetup) && setupCurrent();
    enterAdd = false;
    render();
    restoreFocus?.();
    if (intent === "create" && editor?.officialModels && editor.dirty()) retain(editor.fields);
    if (focusSetup && providersOpen() && document.activeElement === title) hub.search.focus();
    if (repair && editor?.ui && repair.current() && providersOpen() && document.activeElement === title) {
      const destination = editor.ui.repair(repair.failure);
      if (repair.credentials && editor.fields.contains(manage)) {
        editor.ui.select("connection");
        focusRepairField(manage);
      } else if (destination !== "diagnostics") destination.run();
      else {
        editor.ui.select("connection");
        editor.ui.root.querySelector<HTMLElement>('[aria-selected="true"]')?.focus();
      }
    } else if (returning && editor?.ui && !readError && providersOpen() && !needsCheck()) {
      editor.ui.select(returning.section);
      detail.scrollTop = returning.top;
      if ((document.activeElement === title || document.activeElement === back) && !returning.focus?.()) {
        if (detail.scrollTop) detail.focus({ preventScroll: true });
        else editor.ui.focus();
      }
    } else if (editor?.deleting && editor !== previous && providersOpen()) {
      detail.scrollTop = 0;
      back.focus({ preventScroll: true });
    } else if (editor && editor !== previous && providersOpen() && document.activeElement === title) {
      detail.scrollTop = 0;
      const chooser = editor.fields.hidden && body.querySelector<HTMLButtonElement>(".provider-inspection .choice-trigger");
      (chooser || editor.ui?.root.querySelector<HTMLElement>('[aria-selected="true"]') || editor.heading).focus({ preventScroll: true });
    }
    if (readError) detail.scrollTop = 0;
    if (!prompted && view) {
      prompted = true;
      if (view.state === "missing" && !document.querySelector("dialog:modal")) first();
    }
  }

  remove.onclick = (event) => {
    if (event.detail > 1 || !providersOpen() || !editor || remove.disabled || remove.hidden) return;
    if (saves.pending() || editor.hasDraft()) return editor.inform(t("请核对未生效的更改后再删除。",
      "Review unapplied edits before deleting."));
    result = undefined;
    void load(false, editor.params, "delete");
  };

  function openCredentials(targets: ReturnType<typeof credentialBindings>, revision: string, secondStep: boolean) {
    const source = directAdd;
    providerPlace = secondStep ? undefined : providerPosition();
    host.dataset.direction = "forward";
    closeEditor();
    if (secondStep) directAdd = source;
    credentials = createCredentialEditor(targets, revision, secondStep, saveCredential, undefined, (binding, value) => {
      if (!ack || !view) return "";
      const handle = edit = credentialEdit(ack, view, binding);
      if (value !== undefined) {
        if (value) handle.change(secretDraft(binding, value), undefined, { reason: t("密钥仅在本窗保留，待确认", "Key held in this window, awaiting confirmation") });
        else handle.discard();
      }
      const draft = handle.read();
      if (!draft) return "";
      if (draft.receipt) {
        uncertain = handle;
        result = { instance: draft.receipt.origin_instance, verify: true, message: draft.reason + " · " + draft.receipt.request_id };
      }
      return draft.base === view.saved_revision && draft.raw.target === JSON.stringify(binding) ? String(draft.raw.value || "") : "";
    });
    if (supportsMethod(ack, "provider_models_discover")) credentials.fields.append(element("p",
      t("预置服务可自动获取模型。使用自定义地址或请求头时，需为该连接单独开启自动获取。",
        "Presets can fetch models automatically. For custom endpoints or headers, enable automatic fetching for that connection."), "setup-hint"));
    host.replaceChildren(credentials.fields);
    detail.scrollTop = 0;
    view = undefined;
    void load();
    credentials.heading.focus({ preventScroll: true });
  }

  async function readBack(owner: Negotiated, receipt: ConfigWriteReceipt, check: ConfigCheck) {
    const current = await readConfigReceipt(receipt, check);
    if (!current || owner !== ack) throw { code: "run_unresolved" };
    if (current === "conflict") throw superseded;
    return current;
  }

  function writeGuard(owner: Negotiated, ctx: EditContext, check: ConfigCheck) {
    const token = generation;
    const project = workspace();
    const confirmed = view;
    const source = creation;
    const original = directAdd;
    return {
      ack: owner,
      remember: (params: Parameters<EditContext["remember"]>[0]) => ctx.remember(params, check),
      current: () => providersOpen() && owner === ack && generation === token && view === confirmed && workspace() === project
        && source === creation && (!source || source.request.current()) && (!original || original()),
    };
  }

  function credentialEdit(owner: Negotiated, current: ConfigView, binding: Binding, project = workspace()) {
    const index = credentialBindings(binding.target.provider_id, current.provider?.options)
      .findIndex(item => JSON.stringify(item) === JSON.stringify(binding));
    return configEdit<RawFields>(owner, project, current, "credential", JSON.stringify([binding.target.provider_id, index]));
  }

  function secretDraft(binding: Binding, value: string) {
    return { value, target: JSON.stringify(binding) };
  }

  function saveCredential(deleting: boolean) {
    if (!providersOpen() || !ack || !view || !credentials || !edit || reading || writing || needsCheck() || saves.pending() || edit.blocked()) return;
    const form = credentials, handle = edit, binding = form.binding(), value = form.value();
    const owner = ack;
    const base = view.saved_revision;
    saves.schedule(handle, secretDraft(binding, value), undefined, true, true, async ctx => {
      if (owner !== ack || !view || base !== view.saved_revision || ctx.base !== base || credentials !== form
        || form.binding() !== binding || form.value() !== value || !providersOpen()) return ctx.fail(errors.get("write_not_submitted")!);
      await writeCredential(owner, form, deleting, ctx);
    });
  }

  async function writeCredential(owner: Negotiated, credentials: ReturnType<typeof createCredentialEditor>, deleting: boolean, ctx: EditContext) {
    const binding = credentials.binding();
    const original = directAdd;
    const check: ConfigCheck = { file: view!.active_file, provider: binding.target.provider_id, localSet: !deleting,
      credential: credentialBindings(binding.target.provider_id, view!.provider?.options).findIndex(b => JSON.stringify(b) === JSON.stringify(binding)) };
    const guard = writeGuard(owner, ctx, check);
    const request = credentials.write(deleting, { ...guard, current: () => ctx.current() && guard.current() });
    if (!request) return ctx.fail(errors.get("credential_invalid")!);
    const instance = owner.instance_id;
    creation?.unconfirmed.add(request.binding);
    writing = true;
    result = undefined;
    detail.scrollTop = 0;
    render();
    try {
      const receipt = await request.pending;
      const latest = await readBack(owner, receipt, check);
      const { target, key } = request.binding;
      const options = latest.provider?.options;
      const ref = target.field === "apiKey" ? options?.apiKey : options?.headers?.[target.header];
      if (ref?.source !== "env" || ref.key !== key || ref.local_set === deleting) throw { code: "run_unresolved" };
      const current = guard.current();
      if (current && !deleting) creation?.unconfirmed.delete(request.binding);
      if (current) credentials.saved(receipt.saved_revision);
      ctx.applied(receipt.saved_revision);
      result = { instance, receipt, added: current && credentials.secondStep && !deleting, summary: request.name + (deleting
        ? t(" 的本地值已删除，引用已保留。", " · Local value deleted. Reference retained.")
        : t(" 的本地值已保存。", " · Local value saved.")) };
      if (owner === ack) observeRevision(receipt.saved_revision);
      if (!current) {
        writing = false;
        return render();
      }
      view = undefined;
    } catch (error) {
      const failure = problem(error, true, deleting ? t("删除结果未知，请勿重复提交。", "Deletion outcome unknown. Don’t submit again.")
        : t("凭据保存结果未知，请勿重复提交。「本地已设置」不能证明新值已写入。",
          "Credential save outcome unknown. Don’t submit again. “Set locally” doesn’t prove the new value was written."));
      const saved = credentials.secondStep && !deleting;
      const summary = failure.unknown || error === superseded ? (saved ? t("配置已保存。", "Configuration saved.") : "")
        : deleting ? t("本地凭据未删除。", "Local credentials were not deleted.")
        : saved ? t("配置已保存，凭据未保存。", "Configuration saved. Credentials not saved.") : t("凭据未保存。", "Credentials were not saved.");
      if (failure.unknown && edit?.read()?.receipt) {
        uncertain = edit;
        ctx.unknown(failure.message);
      } else ctx.fail(failure.message);
      result = { instance, verify: failure.verify, failure: failure.failure, message: `${request.name}\n` + [summary, failure.message].filter(Boolean).join(t("", " ")) };
      if (owner === ack && (failure.verify || error === superseded)) observeRevision();
    }
    writing = false;
    if (!providersOpen() && !needsCheck()) closeEditor();
    if (ack) void load();
    else render();
    if (original && workspace() && "receipt" in result && result.added && credentials.single) finishAddition(original);
  }

  async function saveSetupCredential(guard: WriteGuard, revision: string,
    binding: ReturnType<typeof credentialBindings>[number], summary: string, value: string): Promise<SaveResult> {
    const instance = guard.ack.instance_id;
    const { target, key } = binding;
    const provider_id = target.provider_id;
    const name = (locale === "zh-CN" ? `${provider_id} · API 密钥 · ${key}\n` : `${provider_id} · API key · ${key}\n`);
    const skipped = (reason: string, failure?: Failure) => ({
      instance, verify: false, failure, message: name + t("配置已保存，凭据未保存。", "Configuration saved. Credentials not saved. ") + reason,
    });
    const interrupted = t("连接或页面已变化，请重新打开该实例核对引用。",
      "Connection or page changed. Reopen the instance to verify references.");
    if (!guard.current()) return skipped(interrupted);
    let confirmed: ConfigView;
    try {
      confirmed = await config_get({ params: { provider_id } });
    } catch (error) {
      return skipped(problem(error, false).message, failureOf(error));
    }
    if (!guard.current() || setup.secret() !== value) return skipped(interrupted);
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
      const params = { expected_revision: revision, target, key, value };
      const receipt = await credential_set({ ...guard, params, current: () => guard.current() && setup.secret() === value });
      const final = await readBack(guard.ack, receipt, { provider: provider_id, file: confirmed.active_file, credential: 0, localSet: true });
      const savedRef = final.provider?.options?.apiKey;
      if (final.provider?.id !== provider_id || savedRef?.source !== "env" || savedRef.key !== key || !savedRef.local_set
        || savedRef.process_override) throw { code: "run_unresolved" };
      const saved = setup.credentialSaved(guard, receipt);
      if (saved) observeRevision(saved.saved_revision);
      return { instance, receipt, summary: summary + "\n" + name + t("本地凭据已保存。", "Local credentials saved.") };
    } catch (error) {
      if (error === superseded) return { instance, verify: false, message: name + completedConflict };
      const failure = problem(error, true, t("凭据保存结果未知，请勿重复提交。「本地已设置」不能证明新值已写入。",
        "Credential save outcome unknown. Don’t submit again. “Set locally” doesn’t prove the new value was written."));
      return failure.unknown ? { instance, verify: true, unknown: true, failure: failure.failure, message: name + t("配置已保存。", "Configuration saved. ") + failure.message }
        : skipped(failure.message, failure.failure);
    }
  }

  function modelToUse(params: ConfigInitParams | ConfigApplyParams) {
    if ("provider" in params) return params.main;
    if (editor?.modelIds) {
      const op = params.ops[0];
      if (op.op !== "put_provider" || !selected.value || !(op.fields.model_ids ?? view?.provider?.model_ids)?.includes(selected.value)) {
        selected.setCustomValidity(t("请选择创建后要使用的模型。", "Choose the model to use after creation."));
        selected.reportValidity();
        return;
      }
      return op.provider_id + "/" + selected.value;
    }
    if (editor?.params.model_key) return editor.params.provider_id + "/" + editor.params.model_key;
    const [provider, model] = params.ops;
    if (provider.op !== "put_provider") return;
    if (!editor && provider.fields.model_ids) {
      const target = setup.target();
      if (provider.fields.model_ids.includes(target)) return provider.provider_id + "/" + target;
      return;
    }
    if (model?.op === "set_binding") return model.ref;
    if (model?.op === "put_model") return model.provider_id + "/" + model.model_key;
  }

  save.onclick = event => {
    if (!event.isTrusted || event.detail > 1) return;
    void submit();
  };

  async function submit(confirmed?: ConfigOperation[], ctx?: EditContext) {
    if (save.hidden || save.disabled || !providersOpen() || !ack || !view || reading || writing || confirming || needsCheck() || !ctx && saves.pending() || saves.blocked()) return;
    if (creation && !creation.request.current() || directAdd && !directAdd()) {
      message(status, t("来源已变化，请返回原页面重新选择。", "The source changed. Return and choose again."));
      detail.scrollTop = 0;
      return;
    }
    if (credentials) {
      if (!creation?.ref || creation.unconfirmed.size) return;
      if (credentials.ready()) {
        closeEditor();
        creation.finish(creation.ref);
      } else {
        message(status, t("请先核对凭据目标，确认更改或清空输入。", "Check the credential target, then confirm the change or clear the input."));
        detail.scrollTop = 0;
      }
      return;
    }
    if (editor ? !matches(editor, view) : !setupCurrent()) return;
    if (editor?.officialModels && !(ack?.mode === "persistent")) return;
    if (missing.has("program")) return locateProgram();
    if (adding && missing.has("password")) return focusRepairField(byId("setup-password"));
    if (missing.size) return message(status, missingMessage());
    const delta = confirmed ?? editor?.operations();
    if (!delta && editor?.dirty()) return;
    const ops = confirmed ?? (editor?.failed?.ops ? correctedDraft(editor.failed.ops, delta ?? []) : delta);
    if (!ops && editor?.failed) return;
    const params = editor ? ops && { expected_revision: editor.revision, ops } : setup.read(view.saved_revision);
    if (!params) return;
    const ref = creation && modelToUse(params);
    if (creation && (!ref || creation.request.provider && !ref.startsWith(creation.request.provider + "/"))) return;
    if (ops && !confirmed && confirmChanges(ops, () => void submit(ops))) return;
    const targets = submittedBindings(params);
    const owner = ack;
    const withSecret = !editor && setup.hasSecret();
    const secret = withSecret ? setup.secret() : "";
    if (!ctx) {
      const handle = editor ? edit : setupEdit();
      if (!handle || handle.blocked()) return message(status, t("请先核实上次配置写入。", "Verify the previous settings receipt first."));
      const { raw, safe, missing: partial } = capture(editor?.fields ?? form);
      if (withSecret) {
        raw.password = secret;
        raw.credentialTarget = JSON.stringify(targets[0]);
      }
      const token = generation;
      saves.schedule(handle, raw, safe, partial, true, async context => {
        if (!context.current() || handle !== edit || ack !== owner || generation !== token || view?.saved_revision !== context.base
          || withSecret && secret !== setup.secret()
          || !editor && (JSON.stringify(setup.read(context.base)) !== JSON.stringify(params)
            || creation && modelToUse(params) !== ref)) return context.fail(errors.get("write_not_submitted")!);
        await submit(ops, context);
      });
      return;
    }
    const check: ConfigCheck = "ops" in params ? configCheck(view.active_file, params.ops)
      : { provider: params.provider.id, assignments: { main: params.main }, file: view.active_file };
    const project = workspace();
    const submittedSetup = adding;
    const guard = writeGuard(owner, ctx, check);
    const write = { ...guard, current: () => ctx.current() && guard.current() && authorizedCommand(owner, params) };
    if (!editor) setup.stop();
    if (editor?.failed && ops && delta) {
      const snapshot = editor.staged();
      editor.stage?.(delta);
      retainDraft(editor, snapshot, ops);
    }
    writing = true;
    readError = "";
    result = undefined;
    detail.scrollTop = 0;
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
          ctx.fail(t("连接 ID 已存在。", "Connection ID already exists."));
          render();
          setup.duplicate();
          return;
        }
      } catch (error) {
        ctx.fail(problem(error, false).message);
        writing = false;
        if (!guard.current()) {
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
        readFailure = failure.failure;
        render();
        return;
      }
    }
    let configRevision: string | undefined;
    let completedWithConflict = false;
    try {
      const receipt = "ops" in params ? await config_apply({ params, ...write }) : await config_init({ params, ...write });
      const confirm = await readBack(owner, receipt, check);
      configRevision = receipt.saved_revision;
      if (editor?.failed && ops && guard.current()) editor.confirmed(editor.failed.snapshot, ops);
      const driver = "provider" in params && params.provider.fields.driver;
      const hint = driver ? firstTurnHint(driver) : targets.length && !guard.current()
        ? t("请重新打开实例核对凭据引用，再按需保存本地值。",
          "Reopen the instance to verify credential references, then save local values as needed.") : "";
      const fields = "provider" in params ? params.provider.fields
        : params.ops[0].op === "put_provider" ? params.ops[0].fields : undefined;
      const command = fields?.acp_profile === "local-command";
      const mode = fields?.permission_mode ?? (!editor && fields?.driver && !command ? "full" : undefined);
      const access = command ? t("登录与权限由程序管理。可在「提供方」中手动检查程序。", "The program manages sign-in and permissions. Check it manually under Providers.")
        : mode ? t("已保存的连接权限 · ", "Saved connection permissions · ") + permissionNames[mode]
        + t("。下轮生效，仍受官方策略限制。", ". Applies from the next turn, subject to official policies.") : "";
      const summary = fields?.enabled === false ? t("提供方已停用。运行中的轮次继续，后续执行和续接已阻止。",
        "Provider disabled. Active turns continue. New runs and resumptions are blocked.")
        : editor?.officialModels ? t("提供方已保存。主模型和其他绑定不变。", "Provider saved. The main model and other assignments are unchanged.")
        : editor ? t("配置已保存。", "Configuration saved.") : additionSummary(params);
      if (withSecret) ctx.advance(configRevision);
      result = withSecret ? await saveSetupCredential({ ...write, remember: params => ctx.remember(params, {
        file: confirm.active_file, provider: targets[0].target.provider_id, credential: 0, localSet: true,
      }) }, configRevision, targets[0], summary, secret)
        : { instance: owner.instance_id, receipt, summary: [summary, access, hint].filter(Boolean).join(t("", " ")) };
      if ("receipt" in result) ctx.applied(result.receipt.saved_revision);
      else if (edit?.read()?.receipt && result.unknown) {
        uncertain = edit;
        ctx.unknown(result.message);
      } else {
        // The provider is already live. Only the key may be retried.
        const keyDraft = credentialEdit(owner, confirm, targets[0], project);
        keyDraft.change(secretDraft(targets[0], secret), undefined, { reason: result.message });
        ctx.applied(configRevision);
      }
    } catch (error) {
      const failure = problem(error, true);
      completedWithConflict = error === superseded;
      if (withSecret) failure.message += t("\n未提交本地凭据。", "\nLocal credentials not submitted.");
      if (failure.unknown && edit?.read()?.receipt) {
        uncertain = edit;
        ctx.unknown(failure.message);
      } else ctx.fail(failure.message);
      result = { instance: owner.instance_id, ...failure };
    }
    writing = false;
    // A partial save is published, and an unresolved write may be published
    // even if its receipt arrives after the editor closes.
    if (owner === ack && (configRevision || needsCheck() || completedWithConflict)) {
      if ("receipt" in result && "ops" in params && !withSecret) {
        observeRevision(result.receipt.saved_revision, params.expected_revision, params.ops);
      } else observeRevision("receipt" in result ? result.receipt.saved_revision : undefined);
    }
    // Keep late receipts, but only the initiating page may advance to a new editor.
    const current = guard.current();
    const original = directAdd;
    if (current && adding && "receipt" in result) result.added = true;
    if (!current && configRevision && withSecret && "message" in result) {
      result.message += t("\n核实配置后，请重新打开上述实例，在「管理本地凭据」中检查该键。",
        "\nAfter verifying the configuration, reopen the instance above and check the key under Manage local credentials.");
    }
    const addedId = "provider" in params ? params.provider.id : params.ops[0]?.op === "put_provider" ? params.ops[0].provider_id : undefined;
    const selected = !current ? undefined : editor?.deleting && configRevision
      ? editor.params.model_key ? { provider_id: editor.params.provider_id! } : {}
      : editor?.params ?? (addedId && configRevision ? { provider_id: addedId } : undefined);
    const intent = editor?.failed && configRevision ? editorIntent() : "open";
    if (configRevision && current && targets.length && (!withSecret || !("receipt" in result) || targets.length > 1)) {
      const saved = withSecret && "receipt" in result;
      if (creation && ref) {
        creation.ref = ref;
        if (withSecret && !saved) creation.unconfirmed.add(targets[0]);
      }
      openCredentials(saved ? targets.slice(1) : targets, "receipt" in result ? result.receipt.saved_revision : configRevision, true);
      return;
    }
    // A closed page may retire its own completed form. Never touch a replacement.
    if (configRevision && !needsCheck() && (current || !providersOpen() && submittedSetup && submittedSetup === adding)) closeEditor();
    if ("receipt" in result || ack !== owner || needsCheck()) view = undefined;
    if (current && creation && ref && "receipt" in result) {
      creation.finish(ref);
      return;
    }
    if (!current) return render();
    if (ack && (needsCheck() || "receipt" in result || completedWithConflict)) void load(false, selected, intent);
    else render();
    if (original && "receipt" in result && project) finishAddition(original);
  }

  function protect(_next: () => void) {
    // Input is already captured under its original object. Navigation never
    // grants permission to create, delete or dispatch an external action.
    return confirming || writing;
  }

  discard.onclick = event => {
    if (!event.isTrusted || event.detail > 1 || discard.hidden || !edit?.discard()) return;
    saves.cancel();
    if (credentials) {
      credentials.clear();
      if (view) credentials.verify(view);
      return showDraft();
    }
    if (adding && ack && view) {
      edit = undefined;
      missing.clear();
      startAdding(ack, view, requested, setup.source());
      return render();
    }
    restore();
  };

  function closeEditor() {
    edit?.pause(t("草稿已保留。", "Draft retained."));
    edit = undefined;
    address = undefined;
    missing.clear();
    editor?.live?.stop();
    if (adding) {
      setup.begin(true);
      readError = "";
    }
    adding = undefined;
    credentials?.clear();
    credentials = undefined;
    editor = undefined;
    directAdd = undefined;
    host.replaceChildren();
    comparison.replaceChildren();
  }

  function returnToList() {
    const returning = providerPlace;
    providerPlace = undefined;
    const provider_id = credentials?.params.provider_id ?? editor?.params.provider_id ?? hub.preferred();
    const parent = editor?.deleting ? editor.params : provider_id ? { provider_id } : undefined;
    generation++;
    autoSelect = assignments = false;
    reading = enterAdd = false;
    saves.status();
    closeEditor();
    detail.scrollTop = 0;
    const target = origin;
    if (ack && parent && view?.state === "editable") return void load(false, parent, "select", false, undefined, returning);
    if (ack && !view) {
      origin = undefined;
      void load();
      return;
    }
    if (ack && view?.state === "missing") startAdding(ack, view);
    render();
    if (adding) hub.search.focus();
    else if (target?.isConnected && !target.closest("[hidden]")) target.focus();
    else if (!directory.hidden) hub.search.focus();
    else title.focus();
  }
  function goBack(escape = false) {
    if (escape && (adding || editor?.ui) && !creation) return false;
    if (!providersOpen() || back.hidden || writing || needsCheck()) return false;
    const next = () => { if (creation) creation.finish(); else returnToList(); };
    if (!saves.beforeLeave(() => goBack(escape)) && !protect(next)) next();
    return true;
  }
  back.onclick = event => {
    if (event.detail <= 1) goBack();
  };
  function leave(navigating = false) {
    providerPlace = undefined;
    // A changed source cancels selection, not an unsaved settings edit.
    const interrupted = creation && !creation.request.current() && (editor?.hasDraft() || adding && setup.dirty());
    creation = undefined;
    selectLabel.remove();
    body.hidden = byId("settings-actions").hidden = back.hidden = true;
    generation++;
    reading = false;
    enterAdd = false;
    directAdd = undefined;
    origin = undefined;
    inspections.dispose();
    if (navigating) management.dispose();
    else management.clear();
    if (!needsCheck()) assignments = autoSelect = false;
    if (writing || needsCheck() || interrupted) {
      editor?.live?.stop();
      if (!form.hidden) setup.clear();
      credentials?.suspend();
    } else closeEditor();
    render();
  }
  function create(request: ModelCreationRequest, finish: (model?: string) => void) {
    if (!ack || ack !== request.ack || reading || writing || needsCheck() || hasDraft() || !request.current()) return false;
    closeEditor();
    result = undefined;
    autoSelect = assignments = false;
    creation = { request, finish, unconfirmed: new Set() };
    body.hidden = byId("settings-actions").hidden = false;
    detail.scrollTop = 0;
    enterAdd = !request.provider;
    title.focus();
    if (request.provider) void load(false, { provider_id: request.provider }, "reuse");
    else void load();
    return true;
  }
  window.addEventListener("pagehide", () => { saves.cancel(); leave(); });
  refresh.onclick = () => {
    if (!providersOpen() || saves.beforeLeave(() => refresh.click())) return;
    if (uncertain?.read()?.receipt) return verifyReceipt(uncertain);
    detail.scrollTop = 0;
    if (creation && !editor && !credentials && !adding && !needsCheck()) {
      const provider_id = creation.request.provider;
      if (provider_id) return void load(false, { provider_id }, "reuse");
      enterAdd = true;
    }
    if (needsCheck() && editor && !editor.deleting && !manualEntry() && !editor.hasDraft()) {
      return void load(true, editor.params, editorIntent(), true);
    }
    void load(needsCheck());
  };
  // Another window can change the saved configuration before a refresh.
  // Let the initiating read or save finish publishing its own revision first.
  function syncDirectory() {
    if (!ack || !providersOpen() || assignments || creation || !view || reading || writing || confirming
      || needsCheck() || saves.pending() || saves.blocked()) return;
    const revision = currentCatalog(ack)?.revision;
    if (!revision || revision === view.saved_revision) return;
    if (adding || hasDraft() || edit?.read()) {
      message(status, t("配置已在其他位置更改。草稿已保留，请重新读取本机配置后核对。",
        "Settings changed elsewhere. Your draft is safe. Reload local settings to compare."));
      byId("settings-actions").hidden = refresh.hidden = false;
      return;
    }
    void load(false, editor?.params, "select", true);
  }
  function update(state: ConnectionState) {
    providerPlace = undefined;
    if (providersOpen()) saves.cancel();
    generation++;
    hub.show(undefined);
    management.clear();
    enterAdd = false;
    origin = undefined;
    if (!form.hidden) setup.stop();
    credentials?.invalidate();
    if (!writing && !needsCheck() && !hasDraft() && (editor || adding)) closeEditor();
    connection = state.status === "connected" ? state.negotiated : undefined;
    ack = supportsMethod(connection, "config_apply") ? connection : undefined;
    stopCatalog?.();
    stopCatalog = ack && onCatalogChange(ack, () => queueMicrotask(syncDirectory));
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
  return { open, create, leave, goBack, protect, update, closed: management.clear, writing: () => writing, workspaceChanged() {
    providerPlace = undefined;
    if (!providersOpen()) return;
    generation++;
    saves.cancel();
    if (writing || needsCheck()) return;
    const params = editor?.params ?? {};
    const intent = editorIntent();
    reading = false;
    closeEditor();
    if (ack) void load(false, params, intent);
    else render();
  } };
}
