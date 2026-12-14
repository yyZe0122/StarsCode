import { config_apply, config_get, config_init, credential_set, open_project_page, type WriteGuard } from "./bridge";
import { createBindingEditor } from "./binding-editor";
import { createCredentialEditor, credentialBindings, submittedBindings } from "./credential-editor";
import { createFirstSetup, firstTurnHint } from "./first-setup";
import { createModelEditor } from "./model-editor";
import type { createModelPicker } from "./model-picker";
import { createOfficialModels } from "./official-models";
import { createProviderEditor, references } from "./provider-editor";
import { createSettingsDirectory } from "./settings-directory";
import { createSettingsInspections } from "./settings-inspections";
import { element } from "./turn";
import type {
  BridgeError, ConfigApplyParams, ConfigDiagnostic, ConfigGetParams, ConfigInitParams, ConfigView, ConfigWriteReceipt,
  ConnectionState, Negotiated,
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
  invalid_json: "JSON 格式错误",
  duplicate_key: "存在重复的键",
  invalid_fields: "配置字段或模型绑定无效",
  invalid_env: "环境变量文件格式错误",
};

function renderOverview(view: ConfigView) {
  const { diagnostic, runtime_revision, restart_required, models } = view;
  const where = diagnostic?.offset ? `，字节位置 ${diagnostic.offset}` : "";
  const remedy = diagnostic?.code === "invalid_fields" ? "可修复能定位的实例、模型和绑定，其余问题请手动修复原文件后刷新。"
    : "请手动修复原文件后刷新。";
  message(byId("settings-diagnostic"), diagnostic
    ? `${diagnostic.file} · ${diagnostics[diagnostic.code]}${where}。${remedy}` : "");
  byId("settings-file").textContent = view.active_file ?? "无";
  byId("settings-runtime").textContent = view.state === "invalid" ? "请先修复当前配置，新对话不会回退到旧版本"
    : runtime_revision === null ? "当前版本待加载，新对话按保存的配置核验"
    : "已加载当前版本，已有会话保留原绑定";
  byId("settings-restart").textContent = restart_required ? "需要重启才能生效" : "无需重启";
  byId("settings-restart").classList.toggle("restart", restart_required);
  byId("settings-saved-revision").textContent = view.saved_revision;
  byId("settings-runtime-revision").textContent = runtime_revision ?? "尚未加载";
  byId("binding-main").textContent = view.main || "未配置";
  for (const slot of ["subagent", "compact", "web"] as const) {
    byId("binding-" + slot).textContent = models?.[slot] || "未指定";
  }
}

function canEdit(view: ConfigView) {
  return view.state === "editable" || view.diagnostic?.code === "invalid_fields";
}

function additionSummary(params: ConfigInitParams | ConfigApplyParams) {
  if ("provider" in params) {
    const fields = params.provider.fields;
    if (fields.model_ids) return `已将 ${params.main} 加入官方模型目录并设为主模型。`;
    return `已将 ${params.main} 设为主模型。` + (fields.driver ? "本次未写入官方模型目录。" : "");
  }
  const [connection, model] = params.ops;
  if (connection.op === "put_provider" && connection.fields.model_ids) {
    const ref = connection.provider_id + "/" + connection.fields.model_ids[0];
    return model?.op === "set_binding" ? `已将 ${ref} 加入官方模型目录并设为主模型。` : `已添加模型 ${ref}，原主模型不变。`;
  }
  if (model?.op === "set_binding") return `已将 ${model.ref} 设为主模型。`;
  if (model?.op === "put_model") return `已添加模型 ${model.provider_id}/${model.model_key}，原主模型不变。`;
  return connection.op === "put_provider" ? `仅添加了连接 ${connection.provider_id}，未保存模型。原主模型不变。` : "配置已保存。";
}

const errors = new Map([
  ["config_conflict", "配置或凭据文件已变化，未覆盖现有内容。"],
  ["config_exists", "已有配置文件，无法再次创建。"],
  ["config_unsafe", "文件不符合安全要求，请检查文件类型和权限。"],
  ["config_io_error", "无法读写配置，请检查文件和访问权限。"],
  ["config_invalid", "配置无效，请检查实例、模型参数和全部用途绑定。HTTP 实例有模型目录时，引用必须命中目录。"],
  ["config_in_use", "实例或模型仍被引用，请核对已保存的绑定。"],
  ["credential_invalid", "凭据目标、键名或值无效。请核对引用，值须为非空单行且无首尾空白。"],
  ["credential_in_use", "此键还有其他引用。请先解除共享或改绑到独立的键。"],
  ["idempotency_full", "本机 Core 的写入记录已满，本次未保存。请在活动任务结束并重启 Core 后重试。"],
  ["request_id_conflict", "请求编号已用于其他操作，本次未保存。请刷新配置后重试。"],
  ["invalid_argument", "请检查配置字段和引用格式。"],
  ["unsupported_command", "本次连接不支持配置管理。"],
  ["instance_changed", "本机 Core 已更换。"],
  ["write_not_submitted", "本次操作未提交，请核对连接和设置后重新确认。"],
  ["run_unresolved", "保存结果未知，请勿重复提交。"],
  ["not_connected", "本机 Core 未连接。"],
  ["closed", "连接已关闭。"],
  ["random_failed", "未能生成请求 ID，本次未提交。"],
  ["slow_consumer", "本机连接繁忙。"],
  ["core_closing", "本机 Core 正在关闭。"],
]);

type SaveResult =
  | { instance: string; receipt: ConfigWriteReceipt; summary: string }
  | { instance: string; message: string; verify: boolean };

type Editor = ReturnType<typeof createProviderEditor> & {
  params: ConfigGetParams;
  instance: string;
  revision: string;
  deleting: boolean;
  officialModels: boolean;
};

// Use only known error codes and the request ID, never an exception or peer detail.
function problem(error: unknown, writing: boolean, uncertain = "保存结果未知，请勿重复提交。") {
  const failure = error as BridgeError | null;
  const code = failure?.code ?? "";
  const id = failure?.request_id;
  const description = errors.get(code);
  const unknown = writing && (!description || code === "run_unresolved");
  const verify = unknown || (writing && ["config_conflict", "config_exists", "instance_changed"].includes(code));
  const reason = unknown ? uncertain : description ?? "无法读取本机配置，请刷新。";
  const request = id && /^[A-Za-z0-9_.:-]{1,64}$/.test(id) ? `\n请求 ID  ${id}` : "";
  return { message: reason + request, verify, unknown };
}

export function createSettings(links: ReturnType<typeof createModelPicker>["links"],
  openProfiles: (back: () => void) => void, refreshModels: () => void) {
  const entry = byId<HTMLButtonElement>("open-settings");
  const panel = byId<HTMLDialogElement>("settings-panel");
  const title = byId("settings-title");
  const home = byId("settings-home");
  const providers = byId<HTMLButtonElement>("settings-providers");
  const existing = byId<HTMLButtonElement>("settings-manage");
  const profiles = byId<HTMLButtonElement>("settings-profiles");
  const about = byId<HTMLButtonElement>("settings-about");
  let returning = providers;
  const aboutPage = byId("about-page");
  const projectURL = byId("about-project-url");
  const up = byId("settings-up");
  const body = byId("settings-body");
  const providersOpen = () => panel.open && !body.hidden;
  const status = byId("settings-status");
  const feedback = byId("settings-result");
  const refresh = byId<HTMLButtonElement>("settings-refresh");
  const back = byId<HTMLButtonElement>("settings-back");
  const dismiss = byId<HTMLButtonElement>("settings-dismiss");
  const save = byId<HTMLButtonElement>("settings-save");
  const form = byId<HTMLFormElement>("setup-form");
  const setup = createFirstSetup(form, () => providersOpen() && !form.hidden && !reading && !writing
    && !needsCheck() && setupCurrent() ? ack : undefined, references);
  const directory = byId<HTMLFieldSetElement>("settings-directory");
  const host = byId("settings-editor");
  const bindings = byId<HTMLButtonElement>("settings-edit-bindings");
  const manage = element("button", "管理本地凭据", "quiet settings-manage");
  const editInstance = element("button", "编辑实例", "quiet settings-manage");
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
  });
  const inspections = createSettingsInspections(byId("settings-overview"), directory);
  let editor: Editor | undefined;
  let adding: { instance: string; revision: string; initial: boolean } | undefined;
  let enterAdd = false;
  let credentials: ReturnType<typeof createCredentialEditor> | undefined;
  let confirmDiscard = false;
  // Inspection capabilities are independent of the configuration write guard.
  let connection: Negotiated | undefined;
  let ack: Negotiated | undefined;
  let unavailable = "";
  let view: ConfigView | undefined;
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

  function resetDiscard() {
    confirmDiscard = false;
    back.textContent = adding?.initial ? "退出草稿" : adding ? "已添加" : "返回目录";
  }
  function edited() {
    resetDiscard();
    if (result && "receipt" in result) {
      result = undefined;
      message(feedback, "");
    }
  }
  form.addEventListener("input", edited);

  function startAdding(owner: Negotiated, next: ConfigView, id = "") {
    adding = { instance: owner.instance_id, revision: next.saved_revision, initial: next.state === "missing" };
    setup.begin(adding.initial, id);
    resetDiscard();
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
    const current = () => providersOpen() && connection === owner && token === generation;
    const draft = editor;
    const provider = view?.provider;
    if (!ack || !view || !provider || !draft || draft.params.provider_id !== provider.id || draft.params.model_key
      || draft.deleting || draft.dirty() || credentials || needsCheck() || !matches(draft, view)) {
      return inspections.show(owner, current);
    }
    const target = { provider_id: provider.id, expected_revision: view.saved_revision, official: !!provider.driver };
    if (view.state !== "editable") return inspections.show(owner, current, target);
    inspections.show(owner, current, {
      ...target, provider, discover,
      onSelect(model_key, saved_revision) {
        if (!current() || draft !== editor || draft.dirty() || credentials || needsCheck() || saved_revision !== draft.revision) return;
        void load(false, { provider_id: provider.id, model_key }, { revision: saved_revision });
      },
    });
  }

  for (const fields of [host, form]) {
    fields.addEventListener("input", inspections.invalidate);
    // Adding or withdrawing a header changes the draft without an input event.
    fields.addEventListener("click", event => {
      if ((event.target as Element).closest(".provider-references + button, .provider-reference button")) inspections.invalidate();
    });
  }

  // A refresh never rebases a patch. Keep the original controls and show
  // the latest projection separately until the user leaves the old draft.
  function compare(draft: Editor, next: ConfigView, verify: boolean) {
    comparison.replaceChildren();
    const stale = !matches(draft, next);
    if (stale) comparison.append(element("p", "版本或连接已变化。已保留草稿，请核对后返回目录重新打开。", "warning"));
    if (!stale && !verify) return;
    if (!draft.params.provider_id) {
      if (canEdit(next)) comparison.append(element("p", "请核对上方已保存的绑定。"));
      return;
    }
    if (!next.provider) {
      comparison.append(element("p", next.state === "editable" ? "当前文件中没有此实例。" : "当前配置无法定位此实例。"));
      return;
    }
    const key = draft.params.model_key;
    if (key && !next.model) {
      comparison.append(element("p", "当前文件中没有此模型条目。"));
      return;
    }
    const details = element("details");
    if (draft.officialModels && next.provider.driver) {
      const ids = next.provider.model_ids ?? [];
      const efforts = new Map(Object.entries(next.provider.model_efforts ?? {}));
      const rows = ids.map(id => efforts.has(id) ? id + " · 推理强度 " + efforts.get(id) : id);
      details.append(element("summary", "核对已保存的官方模型目录（只读）"), element("p", rows.join("\n") || "目录为空。"));
      comparison.append(details);
      return;
    }
    const latest = key ? createModelEditor(next.provider.id, key, next) : createProviderEditor(next.provider.id, next.provider, () => ack);
    latest.fields.disabled = true;
    latest.heading.textContent = key ? next.provider.id + "/" + key : next.provider.id;
    details.append(element("summary", key ? "核对已保存的模型（只读）" : "核对已保存的实例（只读）"), latest.fields);
    comparison.append(details);
  }

  function outcome() {
    if (!result) return "";
    if ("message" in result) {
      const previous = ack && ack.instance_id !== result.instance ? "先前 Core 的保存请求\n" : "";
      const next = credentials ? "请先核实凭据目标。确认后可重新输入，无需再次保存配置。" : "请先核实配置，再决定下一步。";
      return previous + result.message + (result.verify ? "\n" + next : "");
    }
    if (ack?.instance_id !== result.instance) return "先前的 Core 已确认操作，请核对当前配置。\n" + result.summary;
    if (view && view.saved_revision !== result.receipt.saved_revision) return result.summary + "保存后文件又有变化，以下为当前配置。";
    return result.summary + (result.receipt.restart_required ? "重启 Core 后生效。"
      : "\n新对话使用已保存的配置。已有会话保留原绑定，仅轮换密钥时下轮使用新值，进程环境变量优先。");
  }

  function render(discover = false) {
    const editing = !!editor || !!credentials || !!adding;
    const missing = view?.state === "missing";
    const first = adding?.initial && setupCurrent();
    const check = needsCheck();
    const busy = reading || writing;
    const restart = view?.restart_required ?? (result && "receipt" in result
      && result.instance === ack?.instance_id && result.receipt.restart_required);
    const badge = writing ? "保存中" : check ? "待核实" : readError ? "读取失败"
      : missing ? "待设置" : view?.state === "invalid" ? "需修复" : restart ? "需重启" : "";
    byId("settings-badge").textContent = badge;
    const canInspect = connection?.capabilities.some(name => name === "provider_probe" || name === "provider_models_discover"
      || name === "official_cli_check" || name === "model_metadata_refresh");
    const access = !connection ? "未连接" : !ack ? canInspect ? "仅可检查" : "无配置管理权限" : "";
    const state = [badge || (reading ? "读取中" : ""), access, !busy && !check && hasDraft() && "继续编辑"].filter(Boolean).join(" · ");
    const providerState = byId("settings-provider-state");
    providerState.textContent = links.state.textContent = state;
    providerState.classList.toggle("warning", check || !!readError || !!restart);
    providers.disabled = links.add.disabled = !ack;
    existing.disabled = links.manage.disabled = !ack && !canInspect && !editing && !writing && !result;
    byId("settings-manage-hint").textContent = !ack && canInspect ? "检查已保存的实例或查看可用的检查项"
      : "复用已添加的连接，管理模型、凭据和主模型";
    title.textContent = !home.hidden ? "设置" : !aboutPage.hidden ? "关于" : adding?.initial ? "首次设置"
      : adding || enterAdd ? "添加模型或连接" : "管理实例与模型";
    feedback.classList.toggle("warning", !!result && "message" in result);
    message(feedback, outcome());
    const stale = adding && !setupCurrent() ? "版本或连接已变化。已保留草稿，请退出草稿并重新核对。" : "";
    const readOnlyModels = !!editor?.officialModels && !ack?.capabilities.includes("official_local_auth");
    const hint = writing ? "正在等待保存回执…" : reading ? "正在读取本机配置…" : unavailable || readError || stale
      || (readOnlyModels ? "官方模型目录只读。请重新连接支持 official_local_auth 的 Core 后保存。" : "");
    message(status, hint || (first ? "首次添加的模型将用作主模型。可稍后配置，添加不会发送任务。" : ""));
    status.classList.toggle("warning", !!readError || !!stale || readOnlyModels);
    byId("settings-overview").hidden = !view || (missing && !view.runtime_revision);
    byId("settings-bindings").hidden = (editing && !comparison.childElementCount) || !view || missing
      || view.diagnostic?.code === "invalid_json" || view.diagnostic?.code === "duplicate_key";
    bindings.hidden = editing || !view || !canEdit(view);
    bindings.disabled = busy || check;
    directory.disabled = busy || check;
    showDirectory(providersOpen() && !editing && !check && !busy && view && canEdit(view) ? view : undefined,
      !!ack?.capabilities.includes("config_catalog"));
    host.hidden = !editor && !credentials;
    back.hidden = !providersOpen() || !editing || !!first;
    back.disabled = busy || check;
    if (editor) {
      editor.fields.disabled = busy || readOnlyModels || (editor.officialModels && check);
      if (!editorConnection()) editor.live?.stop();
      else {
        editor.syncLogin?.();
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
    const kind = editor?.officialModels ? "模型目录" : editor?.params.model_key ? "模型" : editor?.params.provider_id ? "实例" : "绑定";
    if (editor) save.textContent = (editor.deleting ? "确认删除" : "保存") + kind;
    else if (!form.hidden) setup.update();
    save.classList.toggle("deleting", !!editor?.deleting);
    save.disabled = !providersOpen() || busy || check || !ack || !view || (editor ? !matches(editor, view) : !setupCurrent());
    editInstance.disabled = save.disabled;
    if (readOnlyModels) save.disabled = true;
    remove.hidden = !editor?.params.provider_id || editor.officialModels || editor.deleting || !(editor.params.model_key ? view?.model : view?.provider);
    remove.textContent = "删除" + kind + "…";
    manage.disabled = remove.disabled = save.disabled;
    refresh.hidden = !ack && !check;
    refresh.disabled = busy || !ack;
    refresh.textContent = check ? credentials ? "核实凭据目标" : "核实配置" : "刷新";
    dismiss.textContent = first && !writing ? "稍后配置" : "关闭";
    renderInspections(discover);
    if (panel.open && !panel.contains(document.activeElement)) title.focus();
  }

  function show(page: HTMLElement, from?: HTMLButtonElement) {
    prompted = true;
    if (from) returning = from;
    if (providersOpen()) leave();
    home.hidden = page !== home;
    aboutPage.hidden = page !== aboutPage;
    body.hidden = byId("settings-actions").hidden = page !== body;
    up.hidden = page === home;
    body.scrollTop = 0;
    if (!panel.open) panel.showModal();
    // A visit to About or Profiles alone doesn't change the model catalog.
    if (page === body) panel.addEventListener("close", refreshModels, { once: true });
    // Only an explicit entry from Settings requests a fresh form. An initial
    // config_get may already be pending when the user opens the drawer.
    enterAdd = page === body && from === providers && !!ack && !editor && !credentials && !writing && !needsCheck();
    if (page === body && from && ack && !reading && !writing && !needsCheck()) void load();
    else render();
    if (page === home) (returning.disabled ? home.querySelector<HTMLButtonElement>("button:enabled")! : returning).focus();
    else if (page === aboutPage) projectURL.focus();
    else if (!form.hidden && !reading && !writing && !needsCheck()) setup.focus();
    else title.focus();
  }

  // One read per ACK at a time. A reconnect invalidates even a same-instance
  // read, but never clears a draft or resolves an outstanding write.
  async function load(verify = false, params: ConfigGetParams = credentials?.params ?? editor?.params ?? {},
    intent: "open" | "select" | "create" | "bindings" | "delete" | { revision: string; instance?: true } = "open") {
    if (!ack || reading || writing) return;
    const owner = ack;
    resetDiscard();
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
      const next = await config_get({ params });
      if (token !== generation) return;
      const { provider_id, model_key } = params;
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
      if (intent === "delete" && provider_id && model_key?.startsWith(provider_id + "/") && next.model) {
        const key = model_key.slice(provider_id.length + 1);
        if (key) {
          const exact = await config_get({ params: { provider_id, model_key: key } });
          if (token !== generation) return;
          if (exact.saved_revision !== next.saved_revision) throw { code: "config_conflict" };
          if (!exact.model) alias = model_key;
        }
      }
      view = next;
      // An unstarted form has no changes to protect and must not hide repairs.
      if (adding && !setup.dirty() && !setupCurrent()) closeEditor();
      if (verify && result && "message" in result && result.verify) {
        result.verify = false;
        result.message += "\n已重新读取，原请求未重发。";
      }
      renderOverview(next);
      const create = (intent === "create" || candidate) && next.state === "editable";
      let draft: ReturnType<typeof createProviderEditor> | undefined;
      let officialModels = false;
      if (credentials) {
        credentials.verify(next);
      } else if (editor && !candidate) {
        if (intent === "delete" && matches(editor, next) && provider_id && next.provider && (!model_key || next.model)) {
          draft = createBindingEditor(next, model_key ? { op: "delete_model", provider_id, model_key }
            : { op: "delete_provider", provider_id }, alias);
        } else compare(editor, next, verify);
      } else if (!editor && !adding && (next.state === "missing" || enterAdd && next.state === "editable")) {
        startAdding(owner, next);
      } else if (!adding && canEdit(next)) {
        if (intent === "bindings") draft = createBindingEditor(next);
        else if (provider_id && next.provider?.driver && next.state === "editable" && !candidate) {
          officialModels = true;
          params = { provider_id };
          draft = createOfficialModels(next.provider, next, editorConnection,
            create && owner.capabilities.includes("official_local_auth") ? model_key : undefined);
        } else if (provider_id && model_key) {
          if (next.provider?.driver) readError = "请打开对应的官方连接选模型，或在「编辑绑定」中填写完整引用。";
          else if (!next.provider) readError = "无法定位此 HTTP 实例，请先核对实例 ID。";
          else if (next.model || create) draft = createModelEditor(provider_id, model_key, next);
          else readError = "此引用没有同名模型条目。请按「实例 ID/完整模型键」查找。若实例为 p、模型键本身为 p/m，请输入 p/p/m。";
        } else if (provider_id) {
          if (next.provider) draft = createProviderEditor(provider_id, next.provider, editorConnection,
            next.state === "editable" ? next.saved_revision : undefined);
          else if (create) startAdding(owner, next, provider_id);
          else readError = next.state === "invalid" ? "无法定位此实例，请核对 ID 或手动修复原文件。" : "该实例已不存在，请重新选择。";
        }
      }
      if (draft) {
        editor = { ...draft, params, instance: owner.instance_id, revision: next.saved_revision, deleting: intent === "delete", officialModels };
        comparison.replaceChildren();
        host.replaceChildren(comparison, editor.fields, officialModels ? editInstance : remove);
        if (params.provider_id && provider_id && !model_key && !editor.deleting && next.state === "editable") {
          const targets = credentialBindings(provider_id, next.provider?.options);
          if (targets.length) {
            editor.fields.querySelector(".provider-references")!.before(manage);
            manage.onclick = (event) => {
              if (event.detail > 1 || !providersOpen() || manage.disabled || !editor || !view || !matches(editor, view)) return;
              if (editor.dirty()) return editor.inform("请先保存实例更改，或返回目录放弃草稿后再管理凭据。");
              result = undefined;
              openCredentials(targets, editor.revision, false);
            };
          }
        }
        editor.fields.addEventListener("input", edited);
      }
    } catch (error) {
      if (token !== generation) return;
      if (editor || credentials || !params.provider_id) view = undefined;
      readError = problem(error, false).message;
      if (candidate) readError += "\n请刷新设置并重新打开实例。";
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
      editor.heading.focus({ preventScroll: true });
    }
    if (readError) body.scrollTop = 0;
    if (!prompted && view) {
      prompted = true;
      if (view.state === "missing" && !document.querySelector("dialog:modal")) show(body);
    }
  }

  bindings.onclick = () => {
    if (!providersOpen() || editor || credentials || adding || reading || writing || needsCheck()) return;
    result = undefined;
    void load(false, {}, "bindings");
  };
  editInstance.onclick = event => {
    if (event.detail > 1 || !providersOpen() || !editor?.officialModels || editInstance.disabled) return;
    if (editor.dirty()) return editor.inform("请先保存模型目录，或返回目录放弃草稿后再编辑实例。");
    result = undefined;
    void load(false, editor.params, { revision: editor.revision, instance: true });
  };
  remove.onclick = (event) => {
    if (event.detail > 1 || !providersOpen() || !editor || remove.disabled || remove.hidden) return;
    if (editor.dirty()) return editor.inform("请先保存更改，或返回目录放弃草稿后再删除。");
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
    return {
      ack: owner,
      current: () => providersOpen() && owner === ack && generation === token && view === confirmed,
    };
  }

  async function saveCredential(deleting: boolean) {
    if (!providersOpen() || !ack || !view || !credentials || reading || writing || needsCheck()) return;
    const owner = ack;
    const request = credentials.write(deleting, writeGuard(owner));
    if (!request) return;
    const instance = owner.instance_id;
    writing = true;
    result = undefined;
    body.scrollTop = 0;
    render();
    try {
      const receipt = await request.pending;
      if (owner === ack) credentials.saved(receipt.saved_revision);
      result = { instance, receipt, summary: request.name + (deleting ? " 的本地值已删除，引用已保留。" : " 的本地值已保存。") };
      view = undefined;
      if (owner === ack) refreshModels();
    } catch (error) {
      const failure = problem(error, true, deleting ? "删除结果未知，请勿重复提交。"
        : "凭据保存结果未知，请勿重复提交。「本地已设置」不能证明新值已写入。");
      const saved = credentials.secondStep && !deleting;
      const summary = failure.unknown ? (saved ? "配置已保存。" : "")
        : deleting ? "本地凭据未删除。" : saved ? "配置已保存，凭据未保存。" : "凭据未保存。";
      result = { instance, verify: true, message: `${request.name}\n${summary}${failure.message}` };
    }
    writing = false;
    if (ack && !needsCheck()) void load();
    else render();
  }

  async function saveSetupCredential(guard: WriteGuard, revision: string,
    binding: ReturnType<typeof credentialBindings>[number], summary: string): Promise<SaveResult> {
    const instance = guard.ack.instance_id;
    const { target, key } = binding;
    const provider_id = target.provider_id;
    const name = `${provider_id} · API 密钥 · ${key}\n`;
    const skipped = (reason: string) => ({
      instance, verify: true, message: name + "配置已保存，凭据未保存。" + reason,
    });
    const interrupted = "连接或页面已变化，请重新打开该实例核对引用。";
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
      return skipped("版本或凭据引用已变，请重新核对。");
    }
    if (ref.process_override) return skipped("进程环境已有优先值，本机值未改变。");
    if (ref.local_set) return skipped("已保留该键原有的本地值，核实后可手动更新。");
    try {
      const params = { expected_revision: revision, target, key, value: setup.takeSecret() };
      const receipt = await credential_set({ ...guard, params });
      return { instance, receipt, summary: summary + "\n" + name + "本地凭据已保存。" };
    } catch (error) {
      const failure = problem(error, true, "凭据保存结果未知，请勿重复提交。「本地已设置」不能证明新值已写入。");
      return failure.unknown ? { instance, verify: true, message: name + "配置已保存。" + failure.message }
        : skipped(failure.message);
    }
  }

  save.onclick = async (event) => {
    if (event.detail > 1 || !providersOpen() || !ack || !view || credentials || reading || writing || needsCheck()) return;
    if (editor ? !matches(editor, view) : !setupCurrent()) return;
    if (editor?.officialModels && !ack.capabilities.includes("official_local_auth")) return;
    const ops = editor?.operations();
    const params = editor ? ops && { expected_revision: editor.revision, ops } : setup.read(view.saved_revision);
    if (!params) return;
    const targets = submittedBindings(params);
    const owner = ack;
    const guard = writeGuard(owner);
    const withSecret = !editor && setup.hasSecret();
    if (!editor) setup.stop();
    writing = true;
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
        result = { instance: owner.instance_id, verify: true, message: "未提交新连接。" + problem(error, false).message };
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
        ? "请重新打开实例核对凭据引用，再按需保存本地值。" : "";
      const summary = editor?.officialModels ? "官方模型目录已保存。主模型和其他绑定不变，仍可手填模型名。"
        : editor ? "配置已保存。" : additionSummary(params);
      result = withSecret ? await saveSetupCredential(guard, configRevision, targets[0], summary)
        : { instance: owner.instance_id, receipt, summary: summary + hint };
    } catch (error) {
      const failure = problem(error, true);
      if (withSecret) failure.message += "\n未提交本地凭据。";
      result = { instance: owner.instance_id, ...failure };
    }
    if (!editor) setup.clear();
    writing = false;
    // The configuration is already published even if its credential step failed.
    if (configRevision && owner === ack) refreshModels();
    // Keep late receipts, but only the initiating drawer may advance to a new editor.
    const current = guard.current();
    if (!current && configRevision && withSecret && "message" in result) {
      result.message += "\n核实配置后，请重新打开上述实例，在「管理本地凭据」中检查该键。";
    }
    const selected = editor?.deleting || !current ? {} : editor?.params;
    if (configRevision && current && targets.length && (!withSecret || needsCheck() || targets.length > 1)) {
      const saved = withSecret && "receipt" in result;
      openCredentials(saved ? targets.slice(1) : targets, "receipt" in result ? result.receipt.saved_revision : configRevision, true);
      return;
    }
    if (configRevision && (owner === ack || withSecret)) closeEditor();
    if ("receipt" in result || ack !== owner || needsCheck()) view = undefined;
    if (ack && !needsCheck() && ("receipt" in result || ack !== owner)) void load(false, owner === ack ? selected : undefined);
    else render();
  };

  function closeEditor() {
    editor?.live?.stop();
    if (adding) setup.begin(true);
    adding = undefined;
    credentials?.clear();
    credentials = undefined;
    editor = undefined;
    resetDiscard();
    host.replaceChildren();
    comparison.replaceChildren();
  }

  back.onclick = (event) => {
    if (!providersOpen() || back.hidden || reading || writing || needsCheck() || event.detail > 1) return;
    if ((editor?.dirty() || adding && setup.dirty()) && !confirmDiscard) {
      confirmDiscard = true;
      back.textContent = "放弃草稿并返回";
      return;
    }
    closeEditor();
    result = undefined;
    body.scrollTop = 0;
    if (ack && view?.state === "missing") startAdding(ack, view);
    render();
    if (adding) setup.focus();
    else if (!directory.hidden) directory.querySelector("input")!.focus();
    else title.focus();
  };
  function leave() {
    generation++;
    reading = false;
    enterAdd = false;
    inspections.dispose();
    editor?.live?.stop();
    if (!form.hidden) setup.clear();
    credentials?.clear();
    resetDiscard();
  }
  function close() {
    if (providersOpen()) leave();
    panel.close();
    render();
    if (document.activeElement === document.body) entry.focus();
  }
  window.addEventListener("pagehide", leave);
  function openModels(from: HTMLButtonElement) {
    if (from.disabled || providersOpen()) return;
    // Only untouched forms may yield to a different entry. Never retire a
    // target that still owns a write, a credential step or a receipt check.
    if (!reading && !writing && !needsCheck() && !hasDraft() && (editor || adding && !adding.initial)) closeEditor();
    show(body, from);
  }
  entry.onclick = () => show(home, providers);
  up.onclick = () => show(home);
  links.add.onclick = links.navigate(() => openModels(providers));
  links.manage.onclick = links.navigate(() => openModels(existing));
  providers.onclick = () => openModels(providers);
  existing.onclick = () => openModels(existing);
  profiles.onclick = () => {
    if (profiles.disabled || home.hidden || !panel.open) return;
    close();
    openProfiles(() => show(home, profiles));
  };
  const star = byId<HTMLButtonElement>("about-star");
  const starError = byId("about-star-error");
  about.onclick = () => {
    starError.hidden = true;
    show(aboutPage, about);
  };
  star.onclick = async event => {
    if (!event.isTrusted || event.detail > 1 || star.disabled || !panel.open || aboutPage.hidden) return;
    starError.hidden = true;
    star.disabled = true;
    try {
      await open_project_page();
    } catch {
      if (panel.open && !aboutPage.hidden) starError.hidden = false;
    } finally {
      star.disabled = false;
    }
  };
  projectURL.onfocus = () => window.getSelection()?.selectAllChildren(projectURL);
  dismiss.onclick = byId("settings-close").onclick = close;
  panel.onkeydown = event => {
    if (event.isComposing || event.keyCode === 229) return;
    if (event.key === "Enter" && event.repeat && event.target instanceof HTMLButtonElement) event.preventDefault();
  };
  panel.oncancel = event => {
    event.preventDefault();
    if (home.hidden) show(home);
    else close();
  };
  refresh.onclick = () => {
    if (!providersOpen()) return;
    body.scrollTop = 0;
    void load(needsCheck());
  };
  return (state: ConnectionState) => {
    generation++;
    enterAdd = false;
    resetDiscard();
    if (!form.hidden) setup.clear();
    credentials?.invalidate();
    connection = state.status === "connected" ? { ...state.negotiated } : undefined;
    ack = connection?.capabilities.includes("config_manage") ? connection : undefined;
    unavailable = ack ? "" : state.status === "connected" ? "本次连接不支持配置管理。"
      : "本机 Core 未连接，请回到工作台重新连接。";
    view = undefined;
    readError = "";
    reading = false;
    if (ack && !writing && !needsCheck()) void load();
    else render();
  };
}
