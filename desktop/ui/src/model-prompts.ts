import { failureOf, failureSlot } from "./failure";
import type { SettingsSaves } from "./settings-autosave";
import { t, locale } from "./i18n";
import { model_rule_get, model_rule_preview, model_rule_save, profiles_list } from "./bridge";
import { createModelChoice, type ModelSelection } from "./model-choice";
import { readCatalog, resolveCatalogItem } from "./model-candidates";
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
  ["run_unresolved", t("保存结果未知，请重新读取核实，勿重复提交。",
    "Save outcome unknown. Reload to verify. Don’t submit again.")],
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
  const controls = element("div", "", "mp-row");
  const scope = element("select");
  const project = new Option(t("当前项目", "Current project"), "project");
  scope.append(new Option(t("全局", "Global"), "global"), project);
  const model = element("input");
  const selector = element("div", "", "mp-model");
  const manual = element("details");
  model.placeholder = t("服务商/模型", "Provider/model");
  model.spellcheck = false;
  model.autocomplete = "off";
  const read = element("button", t("读取", "Load"));
  const reset = element("button", t("更换目标", "Change target"), "quiet");
  manual.append(element("summary", t("手填完整引用", "Enter full reference")),
    field(t("完整模型引用 · 区分大小写", "Full model reference · Case-sensitive"), model));
  selector.append(manual);
  controls.append(field(t("作用范围", "Scope"), scope), selector, read, reset);
  const includeProject = element("input");
  includeProject.type = "checkbox";
  const context = field(t("预览时包含当前项目", "Include current project in preview"), includeProject);
  context.className = "mp-context";
  const location = element("p");
  const catalogNote = element("p");
  const edit = element("div", "", "mp-edit");
  const mapping = element("p");
  const body = element("textarea");
  body.setAttribute("aria-label", t("当前模型提示词", "Current model prompt"));
  body.setAttribute("autocomplete", "off");
  body.spellcheck = false;
  body.placeholder = t("填写这个模型的专属指令。留空并保存可清空此层的内容。",
    "Enter instructions for this model. Save an empty prompt to clear this layer.");
  const count = element("span");
  const help = element("details");
  help.append(element("summary", t("如何覆盖同名规则", "How to override named rules")),
    element("p", t("后出现的同名块覆盖前面的块。留空可清除该块。每个文件内块名唯一，不能嵌套。",
      "Later blocks with the same name override earlier ones. Leave a block empty to clear it. Block names must be unique within a file. Blocks can’t be nested.")),
    element("pre", t("<!-- starscode:block style -->\n请用中文回答。\n<!-- starscode:end -->",
      "<!-- starscode:block style -->\nPlease reply in Chinese.\n<!-- starscode:end -->")));
  const profile = element("select");
  const profileLabel = field(t("搭配恒星或行星预览", "Preview with a star or planet"), profile);
  const preview = element("button", t("预览", "Preview"));
  const save = element("button", t("确认清空正文", "Confirm clear prompt"), "danger");
  const actions = element("div", "", "mp-row");
  actions.append(profileLabel, preview, save);
  const note = element("div", "", "mp-row");
  note.append(help, count);
  edit.append(mapping, body, note, actions);
  const pending = element("div", "", "mp-warning");
  // Only unresolved ticket metadata survives leaving this page, in memory.
  const unresolved = new Map<string, ModelRuleTarget>();
  function updatePending() {
    pending.replaceChildren();
    for (const [id, selection] of unresolved) {
      const scope = selection.scope === "global" ? t("全局", "Global") : t("项目", "Project");
      pending.append(element("p", t("待核实 · ", "Needs verification · ") + scope + " · " + selection.model
        + (selection.workspace ? " · " + selection.workspace : "") + " · " + id));
    }
  }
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
  const confirm = element("dialog", "", "prompt-discard");
  confirm.setAttribute("aria-label", t("放弃草稿", "Discard draft"));
  const discard = element("button", t("放弃草稿", "Discard draft"), "danger");
  const cancel = element("button", t("继续编辑", "Keep editing"));
  cancel.autofocus = true;
  confirm.append(element("strong", t("尚有未保存的编辑", "Unsaved changes")), cancel, discard);
  root.append(pending, controls, context, location, catalogNote, edit, status, failure.host, confirm, compare, summary);

  let ack: Negotiated | undefined;
  let workspace = "";
  let generation = 0;
  let modelEdited = false;
  let picked: ModelSelection | undefined;
  let picker: ReturnType<typeof createModelChoice> | undefined;
  let target: ModelRuleTarget | undefined;
  let view: ModelRuleView | undefined;
  let latest: ModelRuleView | undefined;
  let result: ModelRuleSummary | undefined;
  let busy = false;
  let autosaving = false;
  let verify = false;
  let ticket = "";
  let profiles: ProfileRef[] = [];
  const normalize = (text: string) => text.replace(/\r\n?/g, "\n");
  const dirty = () => view && body.value !== normalize(view.text);
  const online = () => ack?.major === 1 && ack.minor === 7 && ack.capabilities.includes("model_rules");

  function message(text = "", warn = false) {
    status.textContent = text + (ticket ? t(" 请求编号 ", " Request ID ") + ticket : "");
    status.classList.toggle("mp-warning", warn);
  }

  function refresh() {
    const projectScope = scope.value === "project";
    project.disabled = !workspace;
    const path = target ? target.workspace : workspace;
    context.hidden = projectScope || !workspace || !!view;
    location.textContent = projectScope ? t("项目 · ", "Project · ") + path + t("（.starscode）", " (.starscode)")
      : t("全局 · 所有项目", "Global · All projects") + (path && includeProject.checked ? t(" · 预览项目 ", " · Preview project ") + path : "");
    scope.disabled = model.disabled = includeProject.disabled = !!view || busy;
    if (picker) {
      picker.trigger.disabled = model.disabled;
      picker.refresh();
    }
    read.textContent = view ? t("重新读取", "Reload") : t("读取", "Load");
    read.disabled = busy || !online() || !model.value.trim() || !!latest
      || (!!target?.workspace && target.workspace !== workspace);
    reset.hidden = edit.hidden = !view;
    reset.disabled = busy;
    body.readOnly = busy && !autosaving || !!saves.blocked();
    profileLabel.hidden = !target?.workspace;
    profile.disabled = busy || verify || profiles.length === 0;
    const bytes = new TextEncoder().encode(body.value).length;
    const invalid = bytes > 131072 || /\p{Cs}/u.test(body.value);
    count.textContent = (dirty() ? t("已修改 · ", "Edited · ") : "")
      + bytes.toLocaleString(locale) + " / " + (131072).toLocaleString(locale) + t(" 字节", " bytes");
    count.classList.toggle("mp-warning", invalid);
    body.setAttribute("aria-invalid", String(invalid));
    preview.disabled = busy || !view || !online() || invalid || verify;
    save.hidden = !view?.text || !!body.value;
    save.disabled = preview.disabled || !dirty() || !!saves.blocked();
    compare.hidden = !latest;
    summary.hidden = !result;
    if (view) mapping.textContent = view.driver + " · " + (view.shared ? t("多处共用正文，保存将为此模型创建独立副本。",
      "This prompt is shared. Saving creates a separate copy for this model.")
      : view.mapped ? t("仅编辑此模型的正文。", "You’re editing only this model’s prompt.") : t("尚未配置。保存后将创建此模型的独立规则。",
        "No prompt configured. Saving creates separate rules for this model."));
  }

  function clearPreview() {
    result = undefined;
    summary.replaceChildren();
    confirm.close();
  }

  function clearEditor() {
    failure.show();
    clearPreview();
    target = view = latest = undefined;
    verify = false;
    ticket = disk.value = body.value = "";
    mapping.textContent = "";
    message();
    profile.selectedIndex = 0;
    help.open = false;
  }

  function leave() {
    if (busy) {
      message(t("操作尚未结束，请稍候。", "An operation is still in progress. Please wait."));
      return false;
    }
    if (!dirty() && !ticket) return true;
    confirm.showModal();
    return false;
  }

  async function loadOptions(session: Negotiated, epoch: number) {
    const current = () => generation === epoch && ack === session;
    if (session.capabilities.includes("config_catalog")) {
      const catalog = await readCatalog("saved", current).catch(() => undefined);
      if (!current()) return;
      if (!catalog) {
        catalogNote.textContent = t("模型目录不可用，可手动填写完整模型引用。",
          "Catalog unavailable. Enter the full model reference manually.");
        if (!view && !modelEdited) manual.open = true;
      } else if (!modelEdited && !model.value && !busy && !view) {
        const item = resolveCatalogItem(catalog, catalog.main);
        if (item?.configured) {
          picked = { model: item.model, driver: item.driver, provider: item.provider_id };
          model.value = item.model;
          refresh();
        }
      }
    }
    if (!current() || !workspace || !session.capabilities.includes("agent_profiles_read")
        || !session.capabilities.includes("agent_profiles_use")) return;
    try {
      let after: string | undefined;
      do {
        const page = await profiles_list({ params: { workspace, ...(after ? { after_id: after } : {}) } });
        if (!current()) return;
        for (const item of page.profiles) {
          if (item.state !== "active") continue;
          profiles.push({ profile_id: item.profile_id, scope: item.scope, revision: item.revision });
          profile.append(new Option(item.display_name + " · " + item.profile_id, String(profiles.length)));
        }
        after = page.next_after_id;
        refresh();
      } while (after);
    } catch {
      if (current()) catalogNote.textContent += t(" 恒星与行星模板目录暂不可用。",
        " Star and planet profiles are temporarily unavailable.");
    }
  }

  function mountPicker() {
    picker?.close();
    picker?.root.remove();
    picker = undefined;
    const session = ack;
    manual.open = !online() || !session?.capabilities.includes("config_catalog");
    if (manual.open || !session) return;
    const epoch = generation;
    picker = createModelChoice({
      ack: session, view: "saved", effortMode: "inherit", canCreate: true,
      label: t("选择已配置模型", "Choose configured model"),
      current: () => ack === session && generation === epoch && !busy && !view && !!online(),
      value: () => picked ?? (model.value ? { model: model.value } : {}),
      // Offline suggestions are not configured keys. The exact-entry path
      // below still allows Core to check an open model table.
      allow: item => item.configured !== false,
      describe: item => item.configured === false ? t("尚未配置", "Not configured") : "",
      onPick(next) {
        modelEdited = true;
        picked = next;
        model.value = next.model;
        manual.open = false;
        clearPreview();
        message();
        refresh();
      },
    });
    picker.menu.addEventListener("beforetoggle", event => {
      if (event.newState === "open") modelEdited = true;
    });
    selector.prepend(picker.root);
  }

  function update(connection: ConnectionState, path: string) {
    if (view) saves.cancel();
    ++generation;
    ack = connection.status === "connected" ? connection.negotiated : undefined;
    workspace = path;
    profiles = [];
    profile.replaceChildren(new Option(t("不使用模板", "No profile"), "0"));
    picked = undefined;
    catalogNote.textContent = "";
    updatePending();
    if (view) {
      clearPreview();
      latest = undefined;
      disk.value = "";
      verify = true;
      message(target?.workspace && target.workspace !== workspace
        ? t("项目已切换。这里仍是原项目的草稿。请返回原项目核实，或放弃草稿后更换目标。",
          "You switched projects. This draft still belongs to the previous project. Return there to verify it, or discard the draft before switching targets.")
        : t("连接或项目已变更。请重新读取核实。", "Connection or project changed. Reload to verify."), true);
    } else {
      scope.value = "global";
      includeProject.checked = !!workspace;
      model.value = "";
      modelEdited = false;
      message();
    }
    mountPicker();
    if (!online()) message(ack ? t("当前 Core 未提供模型提示词功能。", "This Core doesn’t support model prompts.") : t("请先连接 Core。", "Connect to Core first."), true);
    else if (ack) void loadOptions(ack, generation);
    refresh();
  }

  function useLatest(saved: ModelRuleView, retain: boolean) {
    view = saved;
    for (const [id, selection] of unresolved) {
      if (selection.model === target?.model && selection.scope === target.scope && selection.workspace === target.workspace) {
        unresolved.delete(id);
      }
    }
    updatePending();
    if (!unresolved.size) saves.verified("prompt");
    failure.show();
    if (!retain) body.value = saved.text;
    latest = undefined;
    disk.value = ticket = "";
    verify = false;
    clearPreview();
    message(retain ? t("草稿已保留。继续编辑后才会自动保存。", "Draft retained. Edit it to resume autosaving.") : t("已读取。", "Loaded."));
    if (retain) saves.draft();
    refresh();
  }

  async function run(action: "read" | "preview" | "save") {
    if (!ack || busy || !online()) return;
    const epoch = generation;
    const current = () => epoch === generation;
    const selection: ModelRuleTarget = target ?? {
      scope: scope.value === "project" ? "project" : "global", model: model.value,
      ...(workspace && (scope.value === "project" || includeProject.checked) ? { workspace } : {}),
    };
    if (selection.workspace && selection.workspace !== workspace) return;
    const write = action === "save";
    if (write && (verify || !dirty() || saves.blocked())) return;
    const text = body.value;
    let submitted = false;
    picker?.close();
    autosaving = write;
    failure.show();
    busy = true;
    confirm.close();
    message(action === "save" ? t("正在保存…", "Saving…") : action === "read" ? t("正在读取…", "Reading…") : t("正在合成…", "Combining rules…"));
    refresh();
    try {
      if (action === "read") {
        const saved = await model_rule_get({ params: selection, ack, current });
        if (!current()) return;
        if (!view && picked && picked.driver !== saved.driver) {
          message(t("模型后端已变化，请重新选择并核对。", "The model driver changed. Choose and review the model again."), true);
          return;
        }
        if (picked && picked.driver !== saved.driver) picked = undefined;
        target = selection;
        if ((dirty() || ticket) && normalize(saved.text) !== body.value) {
          latest = saved;
          disk.value = saved.text;
          verify = true;
          clearPreview();
          message(t("请核对已保存的正文，再决定如何处理当前草稿。",
            "Review the saved content before deciding what to do with this draft."), true);
        } else useLatest(saved, false);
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
      if (write && next.blocked) saves.fail(status.textContent!);
      if (write && !result.blocked && dirty()) {
        submitted = true;
        const saved = await model_rule_save({ params: { draft, preview_revision: result.preview_revision }, ack, current });
        if (!current()) return;
        view = { ...view, revision: saved.revision, text: draft.text.replace(/^\uFEFF/, ""), shared: false, mapped: true };
        if (body.value === draft.text && body.value !== view.text) body.value = view.text;
        message(t("已保存。下次调用将重新读取规则。", "Saved. Rules will be reloaded on the next call."));
      }
    } catch (error) {
      if (!current() && !submitted) return;
      failure.show(failureOf(error));
      const failureInfo = error as BridgeError | null;
      const code = failureInfo?.code ?? "";
      if (code === "run_unresolved" || code === "config_conflict" || code === "instance_changed" || code === "profile_conflict") {
        verify = true;
        clearPreview();
        if (code === "profile_conflict" && ack && current()) {
          profiles = [];
          profile.replaceChildren(new Option(t("不使用模板", "No profile"), "0"));
          generation++;
          mountPicker();
          void loadOptions(ack, generation);
        }
        if (submitted) {
          ticket = failureInfo?.request_id ?? t("编号未知", "ID unavailable");
          if (code === "run_unresolved") {
            unresolved.set(ticket, selection);
            updatePending();
          }
        }
      }
      message(messages.get(code) || t("操作未完成，请检查连接、目录和配置后重新读取。",
        "Operation incomplete. Check the connection, directory and configuration, then reload."), true);
      if (write) {
        const unknown = submitted && code === "run_unresolved";
        if ((submitted || code === "config_conflict") && !unknown && current() && view && body.value === text) {
          body.value = view.text;
          clearPreview();
        }
        saves.fail(status.textContent!, unknown ? "prompt" : undefined);
      }
    } finally {
      autosaving = busy = false;
      refresh();
    }
  }

  model.onfocus = () => model.select();
  model.oninput = () => {
    picker?.close();
    picked = undefined;
    modelEdited = true;
    clearPreview();
    refresh();
  };
  scope.onchange = includeProject.onchange = () => {
    picker?.close();
    clearPreview();
    refresh();
  };
  function schedule() {
    if (verify || saves.blocked() || !view) return;
    if (body.getAttribute("aria-invalid") === "true" || !body.value && view.text) {
      saves.discardText();
      saves.status(body.value ? t("请检查正文长度与字符。", "Check prompt size and characters.") : t("请确认清空正文。", "Confirm clearing this prompt."));
      return;
    }
    const text = body.value;
    const epoch = generation;
    saves.schedule(() => saves.enqueue(async () => {
      if (epoch !== generation || text !== body.value) return;
      if (text) await run("save");
      else if (view?.text) saves.status(t("请确认清空正文。", "Confirm clearing this prompt."));
    }), false);
  }
  body.oninput = event => {
    clearPreview();
    if (!verify) message();
    refresh();
    if (event instanceof InputEvent && event.isComposing) saves.discardText();
    else schedule();
  };
  body.onblur = () => saves.flush();
  profile.onchange = () => {
    clearPreview();
    refresh();
    if (dirty()) schedule();
  };
  read.onclick = () => { if (!saves.pending()) void run("read"); };
  preview.onclick = () => { if (!saves.pending()) void run("preview"); };
  save.onclick = event => {
    if (event.isTrusted && event.detail < 2 && !save.disabled && !save.hidden) {
      saves.enqueue(async () => { if (!body.value) await run("save"); });
    }
  };
  keep.onclick = () => { if (latest) useLatest(latest, true); };
  accept.onclick = () => { if (latest) useLatest(latest, false); };
  cancel.onclick = () => { confirm.close(); body.focus(); };
  function resetTarget() {
    saves.discardText();
    saves.status();
    clearEditor();
    if (!workspace) scope.value = "global";
    includeProject.checked = !!workspace;
    refresh();
    if (picker) picker.focus();
    else model.focus();
  }
  discard.onclick = resetTarget;
  reset.onclick = () => { if (leave()) resetTarget(); };
  function close() {
    saves.discardText();
    ++generation;
    ack = undefined;
    workspace = model.value = catalogNote.textContent = location.textContent = mapping.textContent = "";
    profiles = [];
    picker?.close();
    picker?.root.remove();
    picker = undefined;
    picked = undefined;
    pending.replaceChildren();
    profile.replaceChildren();
    clearEditor();
  }
  return { element: root, open: update, update, canLeave: leave, close };
}
