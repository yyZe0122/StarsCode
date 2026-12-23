import { supportsMethod } from "./protocol-helpers";
import { iconButton, iconReason } from "./star-icons";
import { failureOf, failureSlot } from "./failure";
import { openEdit, unresolvedEditTarget, type Edit, type EditContext } from "./edit-queue";
import { workspaceKey } from "./workspace-key";
import { sensitiveText } from "./settings-draft";
import { completedConflict, editReceipt } from "./edit-receipt";
import type { SettingsBadge, SettingsSaves } from "./settings-autosave";
import { t, locale } from "./i18n";
import { config_get, model_rule_get, model_rule_preview, model_rule_save, profiles_list } from "./bridge";
import { createModelChoice, type ModelPromptRequest, type ModelSelection } from "./model-choice";
import { promptDirectory } from "./prompt-directory";
import { element } from "./turn";
import type {
  BridgeError, ConnectionState, ModelRuleDraft, ModelRuleSummary, ModelRuleTarget, ModelRuleView,
  Negotiated, ProfileRef, RuleLevel,
} from "./types";
import "./model-prompts.css";
import "./reference-choices.css";

const levels: Record<RuleLevel, string> = {
  global: t("全局默认", "Global default"), "global/provider": t("全局服务商", "Global provider"),
  "global/model": t("全局模型", "Global model"), "global/role": t("全局职责", "Global role"),
  profile: t("恒星或行星模板", "Star or planet profile"),
  project: t("项目默认", "Project default"), "project/provider": t("项目服务商", "Project provider"),
  "project/model": t("项目模型", "Project model"), "project/role": t("项目职责", "Project role"),
};

const messages = new Map([
  ["config_conflict", t("索引、正文或预览依据已变化，请重新读取并核对。",
    "The index, content or preview inputs changed. Reload and review.")],
  ["config_invalid", t("已保存配置无效，请先检查模型配置。",
    "The saved configuration is invalid. Check your model settings.")],
  ["config_unsafe", t("目录或文件存在链接、重叠或不安全的路径。",
    "A directory or file contains a link, an overlapping path or an unsafe path.")],
  ["config_io_error", t("文件读写失败，请检查文件大小、编码和权限。",
    "File operation failed. Check the file size, encoding and permissions.")],
  ["invalid_workspace", t("无法核实项目，请检查目录，或仅使用全局规则。",
    "Can’t verify the project. Check the directory or use only global rules.")],
  ["rules_error", t("规则文件或索引无效，请检查路径、映射、编码和命名块。",
    "Invalid rules or index. Check paths, mappings, encoding and named blocks.")],
  ["invalid_input", t("请检查正文大小、字符和命名块格式。",
    "Check the content size, characters and named block syntax.")],
  ["unknown_model", t("请填写已配置的完整模型引用，注意大小写。",
    "Enter a configured model’s full, case-sensitive reference.")],
  ["invalid_selection", t("当前驱动不支持此模型引用。", "This driver doesn’t support the model reference.")],
  ["binding_mismatch", t("所选模板未绑定此模型。请更换模板或选择“不使用模板”。",
    "The selected profile isn’t bound to this model. Choose another profile or No profile.")],
  ["profile_conflict", t("模板已变化，请重新读取，再选择预览角色。",
    "The profile changed. Reload and choose a profile for the preview.")],
  ["permission_unsupported", t("此驱动不接受附加提示词。", "This driver doesn’t accept additional prompts.")],
  ["unsupported_command", t("当前连接不支持此操作。", "This connection doesn’t support that action.")],
  ["write_not_submitted", t("保存未提交，请检查连接。", "Save request not submitted. Check your connection.")],
  ["run_unresolved", t("保存结果未知，请点“核实原回执”，勿重复提交。",
    "Save outcome unknown. Select “Check original receipt”. Don’t submit again.")],
]);

function renderSummary(root: HTMLElement, preview: ModelRuleSummary) {
  const { sources, overrides, role, truncated, bytes, sha256 } = preview;
  root.replaceChildren(element("h3", t("合成预览 · ", "Combined preview · ") + role),
    element("p", t("按生效顺序列出各来源的保留字符数与合并字符数。实际调用时会根据项目、模型和职责重新计算。",
      "Sources are shown in order with retained and merged character counts. These are recalculated for the project, model and role on each call.")));
  if (preview.empty_rules_required) root.append(element("p", preview.blocked
    ? t("此驱动不接受附加提示词。请清空正文并确保合成结果为空。",
      "This driver doesn’t accept additional prompts. Clear the content and ensure the combined result is empty.")
    : t("此驱动仅支持空规则。", "This driver requires an empty set of rules."), "mp-warning"));
  if (preview.warning) root.append(element("p", t("扫描发现疑似指令标记，请核对来源。",
    "Possible instruction markers detected. Review the source."), "mp-warning"));
  const list = element("ol");
  for (const source of sources) {
    const row = element("li");
    row.append(element("strong", levels[source.level]), element("code", source.file),
      element("span", source.kept_runes.toLocaleString(locale) + " / " + source.merged_runes.toLocaleString(locale)));
    list.append(row);
  }
  root.append(list, element("strong", overrides.length ? t("命名块覆盖", "Named block overrides") : t("无命名块覆盖", "No named block overrides")));
  for (const item of overrides) root.append(element("p",
    item.name + " · " + levels[item.from] + " → " + levels[item.to] + (item.cleared ? t("（已清空）", " (cleared)") : "")));
  root.append(element("p", (truncated ? t("已截断", "Truncated") : t("未截断", "Not truncated"))
    + t(" · 合成后 ", " · Combined size ") + bytes.toLocaleString(locale) + t(" 字节", " bytes"),
    truncated ? "mp-warning" : ""), element("code", sha256 ? "SHA-256 " + sha256 : t("空规则", "Empty rules")));
}

export function createModelPrompts(saves: SettingsSaves) {
  const root = element("section", "", "model-prompts");
  function field(name: string, control: HTMLElement) {
    const label = element("label", name);
    label.append(control);
    return label;
  }
  const directory = promptDirectory(selectModel);
  const panel = element("div", "", "mp-editor");
  const controls = element("div", "", "mp-row mp-controls");
  const heading = element("bdi", "", "mp-heading");
  let scope: ModelRuleTarget["scope"] = "global";
  const scopes = element("div", "", "mp-scopes");
  scopes.setAttribute("role", "group");
  scopes.setAttribute("aria-label", t("作用范围", "Scope"));
  const global = element("button", t("全局", "Global"), "quiet");
  const project = element("button", t("当前项目", "Current project"), "quiet");
  scopes.append(global, project);
  const more = element("details", "", "mp-more");
  const model = element("input");
  const selector = element("div", "", "mp-model");
  const manual = element("div", "", "mp-row");
  model.placeholder = t("服务商/模型", "Provider/model");
  model.spellcheck = false;
  model.autocomplete = "off";
  const read = element("button", t("重新读取", "Reload"), "quiet");
  const enter = element("button", t("读取", "Load"));
  manual.append(field(t("手填完整模型引用 · 区分大小写", "Enter full model reference · Case-sensitive"), model), enter);
  selector.append(manual);
  controls.append(heading, scopes, read);
  const includeProject = element("input");
  includeProject.type = "checkbox";
  includeProject.setAttribute("role", "switch");
  const context = field(t("预览时包含当前项目", "Include current project in preview"), includeProject);
  context.className = "mp-context";
  const location = element("p");
  const catalogNote = element("p");
  const placeholder = element("p", "", "mp-empty");
  const edit = element("div", "", "mp-edit");
  const mapping = element("p");
  const body = element("textarea");
  body.setAttribute("aria-label", t("当前模型提示词", "Current model prompt"));
  body.setAttribute("autocomplete", "off");
  body.spellcheck = false;
  body.placeholder = t("填写这个模型的专属指令。留空后需确认清空。",
    "Enter instructions for this model. Clearing this layer needs confirmation.");
  const count = element("span");
  const help = element("details");
  help.append(element("summary", t("如何覆盖同名规则", "How to override named rules")),
    element("p", t("后出现的同名块覆盖前面的块。留空可清除该块。每个文件内块名唯一，不能嵌套。",
      "Later blocks with the same name override earlier ones. Leave a block empty to clear it. Block names must be unique within a file. Blocks can’t be nested.")),
    element("pre", t("<!-- starscode:block style -->\n请用中文回答。\n<!-- starscode:end -->",
      "<!-- starscode:block style -->\nPlease reply in Chinese.\n<!-- starscode:end -->")));
  const profile = element("select");
  const profileLabel = field(t("搭配恒星或行星预览", "Preview with a star or planet"), profile);
  const preview = iconButton(element("button"), "preview", t("刷新生效预览", "Refresh effective preview"));
  const previewPanel = element("details", "", "mp-preview");
  const previewTitle = element("summary", t("生效预览", "Effective preview"));
  const save = element("button", t("确认清空正文", "Confirm clear prompt"), "danger");
  const actions = element("div", "", "mp-row");
  actions.append(save);
  const state = element("span");
  const note = element("div", "", "mp-row mp-stats");
  note.append(state, count);
  edit.append(mapping, body, note);
  more.append(element("summary", t("更多", "More")), selector, context, profileLabel, catalogNote, help);
  const pending = element("div", "", "mp-warning");
  const status = element("p");
  status.setAttribute("role", "status");
  const failure = failureSlot("diagnostics");
  const summary = element("section", "", "mp-summary");
  const compare = element("div", "", "mp-compare");
  const disk = element("textarea");
  disk.readOnly = true;
  const keep = element("button", t("保留草稿，基于新版本编辑", "Keep draft and edit against the new version"));
  const accept = element("button", t("放弃草稿，采用已保存内容", "Discard draft and use saved content"), "warning");
  compare.append(field(t("重新读取的正文", "Reloaded content"), disk), keep, accept);
  const discard = element("button", t("放弃此稿", "Discard draft"), "danger-outline");
  actions.append(discard);
  previewPanel.append(previewTitle, preview, summary);
  panel.append(controls, location, pending, placeholder, edit, actions, status, failure.host, compare, previewPanel, more);
  root.append(directory.root, panel);

  let ack: Negotiated | undefined;
  let workspace = "";
  let generation = 0;
  let selectionEpoch = 0;
  let reference = "";
  let modelEdited = false;
  let origin: ModelPromptRequest | undefined;
  let catalogRevision: string | undefined;
  let picked: ModelSelection | undefined;
  let picker: ReturnType<typeof createModelChoice> | undefined;
  let target: ModelRuleTarget | undefined;
  let view: ModelRuleView | undefined;
  // A failed reload can leave the previous view open for editing.
  let readState: "reading" | "failed" | undefined;
  let latest: ModelRuleView | undefined;
  let result: ModelRuleSummary | undefined;
  let busy = false;
  let autosaving = false;
  let inFlight: ModelRuleDraft | undefined;
  type Prompt = { text: string; driver: ModelRuleView["driver"]; profile?: ProfileRef };
  let local: Edit<Prompt> | undefined;
  let savedProfile: ProfileRef | undefined;
  let composing = false;
  let verify = false;
  let ticket = "";
  let profiles: ProfileRef[] = [];
  const normalize = (text: string) => text.replace(/\r\n?/g, "\n");
  const dirty = () => !!view && (body.value !== normalize(view.text) || !!inFlight && body.value !== inFlight.text);
  const empty = () => !body.value.replace(/^\uFEFF/, "").trim();
  const currentSource = () => !origin || origin.current();
  const online = () => currentSource() && supportsMethod(ack, "model_rule_get");
  const writable = () => online() && supportsMethod(ack, "model_rule_save") && !saves.blocked();

  function message(text = "", warn = false) {
    status.textContent = text + (ticket ? t(" 请求编号 ", " Request ID ") + ticket : "");
    status.classList.toggle("mp-warning", warn);
  }

  // Global prompts share a write lock, but only the original draft can verify it.
  // While this editor is saving, its reserved ID still allows typing a newer draft.
  function globalLock() {
    if (scope !== "global" || !reference || autosaving) return;
    return unresolvedEditTarget(JSON.stringify(["prompt", reference]));
  }

  function verificationHint(owner: { workspace: string; draftId: string }) {
    if (owner.workspace !== workspaceKey(workspace)) return owner.workspace
      ? t("请回到原项目，在此模型的全局提示词中核实原回执。",
        "Return to the original project to check the receipt for this global prompt.")
      : t("请在未打开项目时回到此模型，核实原回执。",
        "Return to this model with no project open to check the original receipt.");
    const included = owner.draftId === "project-preview";
    if (included === includeProject.checked) return t("读取正文后，请点“核实原回执”。",
      "After loading the prompt, select “Check original receipt”.");
    return included
      ? t("请在“更多”中勾选“预览时包含当前项目”，再点“核实原回执”。",
        "Under More, enable “Include current project in preview”, then select “Check original receipt”.")
      : t("请在“更多”中取消勾选“预览时包含当前项目”，再点“核实原回执”。",
        "Under More, disable “Include current project in preview”, then select “Check original receipt”.");
  }

  function readStatus(): SettingsBadge {
    if (readState === "reading") return ["reading", t("读取中…", "Loading…")];
    if (readState === "failed") return ["error", t("读取失败", "Load failed")];
    if (!view) return ["idle", t("未读取", "Not loaded")];
    if (!writable()) return ["idle", t("只读", "Read only")];
    return view.mapped ? ["saved", t("已保存", "Saved")] : ["idle", t("尚未设置", "Not set")];
  }

  function badge(): SettingsBadge {
    const draft = local?.read();
    if (ticket || draft?.receipt || globalLock() || verify && (draft || latest)) return ["draft", t("待核实", "Needs verification")];
    return draft || dirty() ? ["draft", t("草稿", "Draft")] : readStatus();
  }

  function syncStatus() {
    if (!saves.pending() && !root.closest("[hidden]")) saves.status();
  }

  function refresh() {
    const projectScope = scope === "project";
    const owner = globalLock();
    const checking = verify || !!owner;
    pending.textContent = owner && !ticket ? verificationHint(owner) : "";
    global.setAttribute("aria-pressed", String(!projectScope));
    project.setAttribute("aria-pressed", String(projectScope));
    project.disabled = !workspace;
    project.title = workspace || t("请先打开项目。", "Open a project first.");
    heading.textContent = reference || t("选择已配置模型", "Choose a configured model");
    heading.title = reference;
    const path = target ? target.workspace : workspace;
    context.hidden = projectScope || !workspace;
    location.textContent = projectScope ? t("项目 · ", "Project · ") + path + t("（.starscode）", " (.starscode)")
      : t("全局 · 所有项目", "Global · All projects") + (!workspace ? t(" · 尚未打开项目", " · No project open")
        : path && includeProject.checked ? t(" · 预览项目 ", " · Preview project ") + path : "");
    model.disabled = includeProject.disabled = !online();
    enter.disabled = !online() || !model.value.trim();
    if (picker) {
      picker.trigger.disabled = model.disabled || busy;
      picker.refresh();
    }
    read.textContent = ticket ? t("核实原回执", "Check original receipt") : t("重新读取", "Reload");
    read.disabled = busy || !online() || !reference || !!latest
      || (!!target?.workspace && target.workspace !== workspace);
    edit.hidden = previewPanel.hidden = !view;
    placeholder.hidden = !!view;
    placeholder.textContent = busy ? t("正在读取提示词…", "Loading prompt…")
      : reference ? t("未读取到正文。请核对下方提示。", "Could not load this prompt. See details below.")
      : t("从左侧选择模型，或在“更多”中输入完整引用。", "Choose a model or enter a full reference under More.");
    body.readOnly = !writable() || busy && !autosaving || checking;
    state.textContent = checking ? t("待核实", "Verify") : autosaving ? t("保存中…", "Saving…")
      : !writable() ? t("只读", "Read only") : dirty() ? t("已修改", "Edited")
      : readStatus()[1];
    profileLabel.hidden = !target?.workspace;
    profile.disabled = busy || checking || profiles.length === 0;
    const bytes = new TextEncoder().encode(body.value).length;
    const invalid = bytes > 131072 || /\p{Cs}/u.test(body.value);
    count.textContent = Array.from(body.value).length.toLocaleString(locale) + t(" 字符 · ", " characters · ")
      + bytes.toLocaleString(locale) + " / " + (131072).toLocaleString(locale) + t(" 字节", " bytes");
    count.classList.toggle("mp-warning", invalid);
    body.setAttribute("aria-invalid", String(invalid));
    const blocked = busy ? t("正在处理…", "Working…") : checking ? t("请先核对保存结果。", "Verify the save first.")
      : !online() ? t("模型提示词不可用。", "Model prompts unavailable.") : !view ? t("请先读取正文。", "Load the prompt first.")
      : invalid ? t("请检查正文内容和长度。", "Check prompt content and size.") : "";
    preview.disabled = !!blocked;
    iconReason(preview, blocked);
    save.hidden = !dirty() || !empty() || composing;
    discard.hidden = !local?.read() || !!latest;
    discard.disabled = busy || !!owner || !!local?.read()?.receipt;
    save.disabled = preview.disabled || !dirty() || !writable();
    actions.hidden = save.hidden && discard.hidden;
    compare.hidden = !latest || !!owner;
    summary.hidden = !result;
    previewTitle.textContent = t("生效预览", "Effective preview") + (!result ? ""
      : result.blocked ? t(" · 已阻止", " · Blocked") : result.truncated ? t(" · 已截断", " · Truncated")
      : result.warning ? t(" · 请核对来源", " · Check sources") : "");
    if (view) mapping.textContent = view.driver + " · " + (view.shared ? t("多处共用正文，保存将为此模型创建独立副本。",
      "This prompt is shared. Saving creates a separate copy for this model.")
      : view.mapped ? t("仅编辑此模型的正文。", "You’re editing only this model’s prompt.") : t("尚未配置。保存后将创建此模型的独立规则。",
        "No prompt configured. Saving creates separate rules for this model."));
  }

  function clearPreview() {
    result = undefined;
    summary.replaceChildren();
  }

  function clearEditor() {
    failure.show();
    clearPreview();
    target = view = latest = undefined;
    readState = undefined;
    verify = composing = false;
    local = savedProfile = undefined;
    ticket = disk.value = body.value = "";
    mapping.textContent = "";
    message();
    profile.selectedIndex = 0;
    help.open = previewPanel.open = false;
  }

  async function loadOptions(session: Negotiated, epoch: number) {
    const current = () => generation === epoch && ack === session && online();
    if (session.capabilities.includes("profiles")) {
      const first = await directory.load(session, current);
      if (!current()) return;
      if (first && !modelEdited && !reference && !busy && !view) selectModel(first.selection, first.revision);
    }
    if (!current() || !workspace || !session.capabilities.includes("profiles")) return;
    try {
      let after: string | undefined;
      do {
        const page = await profiles_list({ params: { workspace, ...(after ? { after_id: after } : {}) } });
        if (!current()) return;
        for (const item of page.profiles) {
          if (item.state !== "active") continue;
          const ref = { profile_id: item.profile_id, scope: item.scope, revision: item.revision };
          profiles.push(ref);
          profile.append(new Option(item.display_name + " · " + item.profile_id, String(profiles.length)));
          if (savedProfile && JSON.stringify(savedProfile) === JSON.stringify(ref)) profile.selectedIndex = profiles.length;
        }
        after = page.next_after_id;
        refresh();
      } while (after);
    } catch {
      if (current()) catalogNote.textContent += t(" 恒星与行星模板目录暂不可用。",
        " Star and planet profiles are temporarily unavailable.");
    }
  }

  function switchTarget(ref: string, next: ModelSelection | undefined, revision: string | undefined,
    layer: ModelRuleTarget["scope"], include: boolean) {
    const epoch = generation;
    const change = () => {
      if (epoch !== generation || !online() || autosaving || layer === "project" && !workspace) return;
      // A read or preview can finish after another row has been selected.
      // Writes and receipt locks remain owned by the old draft in edit-queue.
      ++selectionEpoch;
      local?.pause(t("草稿已保留。", "Draft retained."));
      busy = false;
      clearEditor();
      picked = next;
      catalogRevision = revision;
      reference = model.value = ref;
      scope = layer;
      includeProject.checked = include;
      directory.select(reference);
      panel.scrollTop = 0;
      refresh();
      if (reference) loadModel();
      else syncStatus();
    };
    if (!saves.beforeLeave(change)) change();
  }

  function selectModel(next: ModelSelection, revision?: string) {
    modelEdited = true;
    switchTarget(next.model, next, revision, scope, includeProject.checked);
  }
  function mountPicker() {
    picker?.close();
    picker?.root.remove();
    picker = undefined;
    const session = ack;
    if (!online() || !session?.capabilities.includes("profiles")) return;
    const epoch = generation;
    picker = createModelChoice({
      ack: session, view: "saved", effortMode: "inherit", canCreate: !origin,
      label: t("选择已配置模型", "Choose configured model"),
      current: () => ack === session && generation === epoch && !busy && !!online(),
      value: () => picked ?? (reference ? { model: reference } : {}),
      // Offline suggestions are not configured keys. The exact-entry path
      // below still allows Core to check an open model table.
      allow: item => item.configured !== false,
      describe: item => item.configured === false ? t("尚未配置", "Not configured") : "",
      onPick(next) {
        selectModel(next);
        // The picker may have just created a connection or model.
        void directory.load(session, () => ack === session && generation === epoch && online());
      },
    });
    picker.menu.addEventListener("beforetoggle", event => {
      if (event.newState === "open") modelEdited = true;
    });
    selector.prepend(picker.root);
  }

  function update(connection: ConnectionState, path: string, request?: ModelPromptRequest) {
    if (view && connection.status === "connected" && connection.negotiated === ack && workspace === path) {
      syncStatus();
      refresh();
      return;
    }
    if (view) saves.cancel();
    clearEditor();
    directory.clear();
    ++generation;
    inFlight = undefined;
    busy = autosaving = false;
    ack = connection.status === "connected" ? connection.negotiated : undefined;
    origin = request;
    catalogRevision = undefined;
    workspace = path;
    profiles = [];
    profile.replaceChildren(new Option(t("不使用模板", "No profile"), "0"));
    picked = undefined;
    catalogNote.textContent = "";
    scope = "global";
    includeProject.checked = !!workspace;
    reference = model.value = "";
    more.open = false;
    modelEdited = false;
    message();
    mountPicker();
    syncStatus();
    if (!online()) message(ack ? t("当前 Core 未提供模型提示词功能。", "This Core doesn’t support model prompts.") : t("请先连接 Core。", "Connect to Core first."), true);
    else if (ack) {
      if (request) selectModel(request.selection, request.revision);
      void loadOptions(ack, generation);
    }
    refresh();
  }

  function useLatest(saved: ModelRuleView, retain: boolean) {
    view = saved;
    failure.show();
    if (!retain) body.value = saved.text;
    latest = undefined;
    disk.value = ticket = "";
    verify = false;
    clearPreview();
    message(retain ? t("草稿已保留。继续编辑后才会自动保存。", "Draft retained. Edit it to resume autosaving.") : t("已读取。", "Loaded."));
    refresh();
  }

  function compareCompleted(saved: ModelRuleView, ctx: EditContext) {
    ctx.fail(completedConflict);
    local!.pause(completedConflict);
    ticket = "";
    latest = saved;
    disk.value = saved.text;
    verify = true;
    clearPreview();
    message(completedConflict, true);
    saves.fail(completedConflict);
    refresh();
  }

  function attach(saved: ModelRuleView) {
    const selection = target!;
    const handle = local = openEdit<Prompt>({
      workspace, scope: selection.scope, kind: "prompt", id: selection.model,
      draftId: selection.workspace ? "project-preview" : "global-preview",
      persistent: ack!.mode === "persistent", location: [workspace, selection.scope, selection.model].filter(Boolean).join(" · "),
    }, saved.revision);
    const draft = handle.read();
    if (!draft) return;
    if (typeof draft.raw.text === "string") body.value = draft.raw.text;
    savedProfile = draft.raw.profile;
    if (savedProfile) profile.selectedIndex = profiles.findIndex(ref => JSON.stringify(ref) === JSON.stringify(savedProfile)) + 1;
    if (draft.receipt) {
      ticket = draft.receipt.request_id;
      verify = true;
    } else if (draft.base !== saved.revision || draft.raw.driver !== saved.driver) {
      latest = saved;
      disk.value = saved.text;
      verify = true;
    }
    message(draft.reason, true);
    refresh();
  }

  async function run(action: "read" | "preview" | "save", clearConfirmed = false, ctx?: EditContext): Promise<void> {
    if (!ack || busy || !online() || action !== "read" && globalLock()) return;
    const epoch = generation;
    const currentSelection = selectionEpoch;
    const owner = ack;
    const current = () => epoch === generation && currentSelection === selectionEpoch && ack === owner && online();
    const selection: ModelRuleTarget = target ?? {
      scope, model: reference,
      ...(workspace && (scope === "project" || includeProject.checked) ? { workspace } : {}),
    };
    if (selection.workspace && selection.workspace !== workspace) return;
    const write = action === "save";
    if (write && (verify || !dirty() || !writable() || empty() && !clearConfirmed)) return;
    const text = body.value;
    let readBack = false;
    picker?.close();
    autosaving = write;
    failure.show();
    busy = true;
    if (action === "read") {
      readState = "reading";
      syncStatus();
    }
    message(action === "save" ? t("正在保存…", "Saving…") : action === "read" ? t("正在读取…", "Reading…") : t("正在合成…", "Combining rules…"));
    refresh();
    try {
      if (action === "read") {
        const saved = await model_rule_get({ params: selection, ack, current });
        if (!current()) return;
        if (catalogRevision) {
          const config = await config_get({ params: {} });
          if (!current()) return;
          if (config.state !== "editable" || config.saved_revision !== catalogRevision) {
            message(t("目录已变化，请重新选择模型。", "Catalog changed. Choose the model again."), true);
            void directory.load(owner, () => epoch === generation && ack === owner && online());
            return;
          }
        }
        if (!view && picked && picked.driver !== saved.driver) {
          message(t("模型后端已变化，请重新选择并核对。", "The model driver changed. Choose and review the model again."), true);
          return;
        }
        if (picked && picked.driver !== saved.driver) picked = undefined;
        target = selection;
        if (view && (verify || ticket || dirty() && normalize(saved.text) !== body.value)) {
          latest = saved;
          disk.value = saved.text;
          verify = true;
          clearPreview();
          message(t("请核对已保存的正文，再决定如何处理当前草稿。原请求不会重发。",
            "Compare your draft with the saved content. The original request will not be resent."), true);
        } else {
          useLatest(saved, false);
          attach(saved);
        }
        readState = undefined;
        return;
      }
      if (!view || verify) return;
      const ref = profiles[profile.selectedIndex - 1];
      const draft: ModelRuleDraft = {
        target: selection, expected_revision: view.revision, text,
        ...(ref && selection.workspace ? { profile_ref: ref } : {}),
      };
      clearPreview();
      const next = await model_rule_preview({ params: draft, ack, current });
      if (!current() || body.value !== text) return;
      result = next;
      renderSummary(summary, next);
      message(next.blocked ? t("当前驱动限制了保存。", "The current driver restricts saving.") : t("已生成预览。", "Preview ready."), next.blocked);
      if (write && next.blocked) {
        ctx?.fail(status.textContent!);
        saves.fail(status.textContent!);
      }
      if (write && !result.blocked && dirty()) {
        inFlight = draft;
        const preview_revision = result.preview_revision;
        const receipt = await model_rule_save({ params: { draft, preview_revision }, ack,
          current: () => current() && ctx!.current() && body.value === text && view?.revision === draft.expected_revision,
          remember: params => ctx!.remember(params, preview_revision) });
        const saved = await model_rule_get({ params: selection, ack, current }).catch(() => undefined);
        if (current() && saved?.revision && saved.revision !== receipt.revision) return compareCompleted(saved, ctx!);
        if (!current() || !saved?.revision || saved.driver !== view.driver
          || normalize(saved.text) !== text.replace(/^\uFEFF/, "")) throw { code: "run_unresolved" };
        ctx!.applied(saved.revision);
        view = saved;
        readState = undefined;
        inFlight = undefined;
        if (body.value === draft.text && body.value !== view.text) body.value = view.text;
        if (dirty()) {
          message(t("上一版已保存。当前修改尚未保存。", "Previous version saved. Current edits are unsaved."));
          if (!saves.more()) saves.draft();
        } else message(t("已保存。下次调用将重新读取规则。", "Saved. Rules will be reloaded on the next call."));
      }
    } catch (error) {
      if (!current()) return;
      failure.show(failureOf(error));
      const failureInfo = error as BridgeError | null;
      const code = failureInfo?.code ?? (inFlight ? "run_unresolved" : "");
      if (code === "run_unresolved" || code === "config_conflict" || code === "instance_changed" || code === "profile_conflict") {
        verify = true;
        clearPreview();
        readBack = code !== "run_unresolved" && action !== "read" && current() && !!online();
        if (code === "profile_conflict" && ack && current()) {
          profiles = [];
          profile.replaceChildren(new Option(t("不使用模板", "No profile"), "0"));
          mountPicker();
          void loadOptions(ack, generation);
        }
        if (inFlight) {
          ticket = failureInfo?.request_id ?? local?.read()?.receipt?.request_id ?? t("编号未知", "ID unavailable");
        }
      }
      message(messages.get(code) || t("操作未完成，请检查连接、目录和配置后重新读取。",
        "Operation incomplete. Check the connection, directory and configuration, then reload."), true);
      if (write) {
        const reason = status.textContent!;
        const unknown = code === "run_unresolved" && inFlight;
        if (unknown) ctx?.unknown(reason);
        else ctx?.fail(reason);
        saves.fail(reason, unknown ? badge() : undefined);
      }
    } finally {
      if (!current()) return;
      inFlight = undefined;
      autosaving = busy = false;
      if (action === "read") {
        if (readState === "reading") readState = "failed";
        syncStatus();
      }
      refresh();
      if (readBack) await run("read");
    }
  }

  model.onfocus = () => model.select();
  model.oninput = () => {
    modelEdited = true;
    enter.disabled = !online() || !model.value.trim();
  };
  function manualRead() {
    if (enter.disabled) return;
    if (reference === model.value) return loadModel();
    modelEdited = true;
    switchTarget(model.value, undefined, undefined, scope, includeProject.checked);
  }
  enter.onclick = manualRead;
  global.onclick = () => {
    if (scope !== "global") switchTarget(reference, picked, catalogRevision, "global", includeProject.checked);
  };
  project.onclick = () => {
    if (scope !== "project") switchTarget(reference, picked, catalogRevision, "project", includeProject.checked);
  };
  includeProject.onchange = () => {
    const next = includeProject.checked;
    includeProject.checked = !next;
    switchTarget(reference, picked, catalogRevision, scope, next);
  };
  function schedule(immediate = false, clear = false, retain = false) {
    if (verify || !local || !view || !writable() || globalLock()) return;
    if (!dirty() && !inFlight) {
      local.discard();
      saves.cancel();
      syncStatus();
      return;
    }
    const text = body.value, epoch = generation, selectedTarget = selectionEpoch;
    const selected = profiles[profile.selectedIndex - 1];
    const ref = selected ?? savedProfile;
    const raw: Prompt = { text, driver: view.driver, ...(ref && { profile: ref }) };
    const reason = body.getAttribute("aria-invalid") === "true" ? t("请检查正文长度与字符。", "Check prompt size and characters.")
      : empty() && !clear ? t("请确认清空正文。", "Confirm clearing this prompt.")
      : ref && !selected ? t("请重新选择预览角色。", "Reselect the preview profile.") : "";
    const sensitive = sensitiveText(text) || !!ref && sensitiveText(ref.profile_id);
    saves.schedule(local, raw, sensitive ? undefined : raw, sensitive, immediate,
      composing || retain || reason ? undefined : async ctx => {
        if (epoch !== generation || selectedTarget !== selectionEpoch || text !== body.value || ctx.base !== view?.revision
          || JSON.stringify(ref) !== JSON.stringify(profiles[profile.selectedIndex - 1])) return;
        await run("save", clear, ctx);
      }, reason);
    if (reason || local.problem()) message(reason || local.problem(), true);
    refresh();
  }
  body.oninput = event => {
    composing = !!(event as InputEvent).isComposing;
    clearPreview();
    if (!verify) message();
    refresh();
    schedule();
  };
  body.addEventListener("compositionend", () => {
    if (!composing) return;
    composing = false;
    schedule();
  });
  body.onblur = event => {
    if (event.relatedTarget !== profile && event.relatedTarget !== preview && event.relatedTarget !== read) saves.flush();
  };
  profile.onchange = () => {
    savedProfile = undefined;
    clearPreview();
    if (dirty() && local?.pending()) schedule();
    else if (!preview.disabled && !saves.pending()) void run("preview");
  };
  function loadModel() {
    if (read.disabled || saves.pending()) return;
    const handle = local;
    const original = handle?.read();
    if (!handle || !original?.receipt) return void run("read");
    const key = original.receipt, selection = target!, owner = ack!;
    const current = () => local === handle && ack === owner && target === selection && online();
    handle.verify(async ctx => {
      const result = await editReceipt(key);
      if (!current()) return;
      if (result?.error) {
        ctx.fail(messages.get(result.error) ?? t("原请求失败。", "Original request rejected."));
      } else {
        if (!result?.rule || result.rule.preview_revision !== original.preview) return ctx.unknown(messages.get("run_unresolved")!);
        const saved = await model_rule_get({ params: selection, ack: owner, current });
        if (!current() || !saved.revision) return ctx.unknown(messages.get("run_unresolved")!);
        if (saved.revision !== result.rule.revision) return compareCompleted(saved, ctx);
        if (saved.driver !== view?.driver
          || original.generation === original.receiptGeneration && typeof original.raw.text === "string"
            && normalize(saved.text) !== normalize(original.raw.text).replace(/^\uFEFF/, "")) return ctx.unknown(messages.get("config_conflict")!);
        ctx.applied(saved.revision);
      }
      ticket = "";
      verify = !!handle.read();
      await run("read");
    });
  }
  read.onclick = loadModel;
  model.onkeydown = event => {
    if (event.key !== "Enter" || event.isComposing || event.keyCode === 229 || event.repeat) return;
    event.preventDefault();
    manualRead();
  };
  function previewRules() {
    if (!preview.disabled && !saves.pending()) void run("preview");
  }
  preview.onclick = previewRules;
  previewPanel.ontoggle = () => { if (previewPanel.open && !result) previewRules(); };
  save.onclick = event => {
    if (event.isTrusted && event.detail < 2 && !save.disabled && !save.hidden && empty()) schedule(true, true);
  };
  function compareWithLatest(retain: boolean) {
    if (!latest || globalLock() || !local?.discard()) return;
    useLatest(latest, retain);
    attach(view!);
    if (retain) schedule(false, false, true);
    else syncStatus();
  }
  keep.onclick = () => compareWithLatest(true);
  accept.onclick = () => compareWithLatest(false);
  discard.onclick = event => {
    if (event.isTrusted && event.detail <= 1 && !discard.disabled && view && local?.discard()) {
      saves.cancel();
      useLatest(view, false);
      syncStatus();
    }
  };
  function close(interrupted = false) {
    if (busy && autosaving && !interrupted) return false;
    if (interrupted) saves.cancel();
    local?.pause(t("草稿已保留。", "Draft retained."));
    picker?.close();
    ++generation;
    ack = undefined;
    origin = undefined;
    catalogRevision = undefined;
    workspace = reference = model.value = catalogNote.textContent = location.textContent = mapping.textContent = "";
    directory.clear();
    profiles = [];
    picker?.root.remove();
    picker = undefined;
    picked = undefined;
    pending.replaceChildren();
    profile.replaceChildren();
    clearEditor();
    return true;
  }
  return { element: root, open: update, update, close, currentSource, selectModel, badge };
}
