import { config_catalog, model_rule_get, model_rule_preview, model_rule_save, profiles_list } from "./bridge";
import { element } from "./turn";
import type {
  BridgeError, ConnectionState, ModelRuleDraft, ModelRuleSummary, ModelRuleTarget, ModelRuleView,
  Negotiated, ProfileRef, RuleLevel,
} from "./types";
import "./model-prompts.css";

const levels: Record<RuleLevel, string> = {
  global: "全局默认", "global/provider": "全局服务商", "global/model": "全局模型", "global/role": "全局职责",
  profile: "恒星或行星模板",
  project: "项目默认", "project/provider": "项目服务商", "project/model": "项目模型", "project/role": "项目职责",
};

const messages = new Map([
  ["config_conflict", "索引、正文或预览依据已变化，请重新读取并核对。"],
  ["config_invalid", "已保存配置无效，请先检查模型配置。"],
  ["config_unsafe", "目录或文件存在链接、重叠或不安全的路径。"],
  ["config_io_error", "文件读写失败，请检查文件大小、编码和权限。"],
  ["invalid_workspace", "无法核实项目，请检查目录，或仅使用全局规则。"],
  ["rules_error", "规则文件或索引无效，请检查路径、映射、编码和命名块。"],
  ["invalid_input", "请检查正文大小、字符和命名块格式。"],
  ["unknown_model", "请填写已配置的完整模型引用，注意大小写。"],
  ["invalid_selection", "当前驱动不支持此模型引用。"],
  ["binding_mismatch", "所选模板未绑定此模型。请更换模板或选择“不使用模板”。"],
  ["profile_conflict", "模板已变化，请重新读取，再选择预览角色。"],
  ["permission_unsupported", "此驱动不接受附加提示词。"],
  ["unsupported_command", "当前连接不支持此操作。"],
  ["write_not_submitted", "保存未提交，请检查连接。"],
  ["run_unresolved", "保存结果未知，请重新读取核实，勿重复提交。"],
]);

function renderSummary(root: HTMLElement, preview: ModelRuleSummary) {
  const { sources, overrides, role, truncated, bytes, sha256 } = preview;
  root.replaceChildren(element("h3", "合成预览 · " + role),
    element("p", "按生效顺序列出各来源的保留字符数与合并字符数。实际调用时会根据项目、模型和职责重新计算。"));
  if (preview.empty_rules_required) root.append(element("p", preview.blocked
    ? "此驱动不接受附加提示词。请清空正文并确保合成结果为空。"
    : "此驱动仅支持空规则。", "mp-warning"));
  if (preview.warning) root.append(element("p", "扫描发现疑似指令标记，请核对来源。", "mp-warning"));
  const list = element("ol");
  for (const source of sources) {
    const row = element("li");
    row.append(element("strong", levels[source.level]), element("code", source.file),
      element("span", source.kept_runes + " / " + source.merged_runes));
    list.append(row);
  }
  root.append(list, element("strong", overrides.length ? "命名块覆盖" : "无命名块覆盖"));
  for (const item of overrides) root.append(element("p",
    item.name + " · " + levels[item.from] + " → " + levels[item.to] + (item.cleared ? "（已清空）" : "")));
  root.append(element("p", (truncated ? "已截断" : "未截断") + " · 合成后 " + bytes + " 字节",
    truncated ? "mp-warning" : ""), element("code", sha256 ? "SHA-256 " + sha256 : "空规则"));
}

export function createModelPrompts() {
  const root = element("section", "", "model-prompts");
  function field(name: string, control: HTMLElement) {
    const label = element("label", name);
    label.append(control);
    return label;
  }
  const controls = element("div", "", "mp-row");
  const scope = element("select");
  const project = new Option("当前项目", "project");
  scope.append(new Option("全局", "global"), project);
  const model = element("input");
  const options = element("datalist");
  options.id = "model-prompt-options";
  model.setAttribute("list", options.id);
  model.placeholder = "服务商/模型";
  model.spellcheck = false;
  model.autocomplete = "off";
  const read = element("button", "读取");
  const reset = element("button", "更换目标", "quiet");
  controls.append(field("作用范围", scope), field("完整模型引用 · 区分大小写", model), options, read, reset);
  const includeProject = element("input");
  includeProject.type = "checkbox";
  const context = field("预览时包含当前项目", includeProject);
  context.className = "mp-context";
  const location = element("p");
  const catalogNote = element("p");
  const edit = element("div", "", "mp-edit");
  const mapping = element("p");
  const body = element("textarea");
  body.setAttribute("aria-label", "当前模型提示词");
  body.setAttribute("autocomplete", "off");
  body.spellcheck = false;
  body.placeholder = "填写这个模型的专属指令。留空并保存可清空此层的内容。";
  const count = element("span");
  const help = element("details");
  help.append(element("summary", "如何覆盖同名规则"),
    element("p", "后出现的同名块覆盖前面的块。留空可清除该块。每个文件内块名唯一，不能嵌套。"),
    element("pre", "<!-- starscode:block style -->\n请用中文回答。\n<!-- starscode:end -->"));
  const profile = element("select");
  const profileLabel = field("搭配恒星或行星预览", profile);
  const preview = element("button", "预览");
  const save = element("button", "保存", "primary");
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
      const scope = selection.scope === "global" ? "全局" : "项目";
      pending.append(element("p", "待核实 · " + scope + " · " + selection.model
        + (selection.workspace ? " · " + selection.workspace : "") + " · " + id));
    }
  }
  const status = element("p");
  status.setAttribute("role", "status");
  const summary = element("section", "", "mp-summary");
  const compare = element("div", "", "mp-compare");
  const disk = element("textarea");
  disk.readOnly = true;
  const keep = element("button", "保留草稿，基于新版本编辑");
  const accept = element("button", "放弃草稿，采用已保存内容", "quiet");
  compare.append(field("重新读取的正文", disk), keep, accept);
  const confirm = element("div", "", "mp-row");
  const discard = element("button", "放弃草稿", "quiet");
  const cancel = element("button", "继续编辑");
  confirm.append(element("strong", "尚有未保存的编辑"), discard, cancel);
  root.append(pending, controls, context, location, catalogNote, edit, status, confirm, compare, summary);

  let ack: Negotiated | undefined;
  let workspace = "";
  let generation = 0;
  let modelEdited = false;
  let target: ModelRuleTarget | undefined;
  let view: ModelRuleView | undefined;
  let latest: ModelRuleView | undefined;
  let result: ModelRuleSummary | undefined;
  let busy = false;
  let verify = false;
  let ticket = "";
  let profiles: ProfileRef[] = [];
  const normalize = (text: string) => text.replace(/\r\n?/g, "\n");
  const dirty = () => view && body.value !== normalize(view.text);
  const online = () => ack?.major === 1 && ack.minor === 7 && ack.capabilities.includes("model_rules");

  function message(text = "", warn = false) {
    status.textContent = text + (ticket ? " 请求编号 " + ticket : "");
    status.classList.toggle("mp-warning", warn);
  }

  function refresh() {
    const projectScope = scope.value === "project";
    project.disabled = !workspace;
    const path = target ? target.workspace : workspace;
    context.hidden = projectScope || !workspace || !!view;
    location.textContent = projectScope ? "项目 · " + path + "（.starscode）"
      : "全局 · 所有项目" + (path && includeProject.checked ? " · 预览项目 " + path : "");
    scope.disabled = model.disabled = includeProject.disabled = !!view || busy;
    read.textContent = view ? "重新读取" : "读取";
    read.disabled = busy || !online() || !model.value.trim() || !!latest
      || (!!target?.workspace && target.workspace !== workspace);
    reset.hidden = edit.hidden = !view;
    reset.disabled = busy;
    body.readOnly = busy;
    profileLabel.hidden = !target?.workspace;
    profile.disabled = busy || verify || profiles.length === 0;
    const bytes = new TextEncoder().encode(body.value).length;
    const invalid = bytes > 131072 || /\p{Cs}/u.test(body.value);
    count.textContent = (dirty() ? "已修改 · " : "") + bytes + " / 131072 字节";
    count.classList.toggle("mp-warning", invalid);
    preview.disabled = busy || !view || !online() || invalid || verify;
    save.disabled = preview.disabled || !dirty() || !result || result.blocked;
    compare.hidden = !latest;
    summary.hidden = !result;
    if (view) mapping.textContent = view.driver + " · " + (view.shared ? "多处共用正文，保存将为此模型创建独立副本。"
      : view.mapped ? "仅编辑此模型的正文。" : "尚未配置。保存后将创建此模型的独立规则。");
  }

  function clearPreview() {
    result = undefined;
    summary.replaceChildren();
    confirm.hidden = true;
  }

  function clearEditor() {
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
      message("操作尚未结束，请稍候。");
      return false;
    }
    if (!dirty() && !ticket) return true;
    confirm.hidden = false;
    cancel.focus();
    return false;
  }

  async function loadOptions(session: Negotiated, epoch: number) {
    const current = () => generation === epoch && ack === session;
    if (session.capabilities.includes("config_catalog")) {
      // A cursor is tied to one saved revision. Publish only a complete set.
      for (let attempt = 0; attempt < 2; attempt++) {
        const choices = document.createDocumentFragment();
        let main = "";
        let cursor: string | undefined;
        try {
          do {
            const page = await config_catalog({ params: { view: "saved", ...(cursor ? { cursor } : {}) } });
            if (!current()) return;
            if (page.view !== "saved" || page.basis !== "saved") throw new Error();
            if (!cursor) main = page.main;
            for (const item of page.items) {
              if (item.model) choices.append(new Option(item.name || item.driver, item.model));
              else if (item.manual) choices.append(new Option("手填模型 · " + item.driver, item.provider_id + "/"));
            }
            cursor = page.next_cursor;
          } while (cursor);
          options.replaceChildren(choices);
          if (!modelEdited && !model.value && !busy && !view) model.value = main;
          refresh();
        } catch (error) {
          if (!current()) return;
          if (!attempt && (error as BridgeError)?.code === "config_conflict") continue;
          catalogNote.textContent = "模型目录不可用，可手动填写完整模型引用。";
        }
        break;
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
      if (current()) catalogNote.textContent += " 恒星与行星模板目录暂不可用。";
    }
  }

  function update(connection: ConnectionState, path: string) {
    ++generation;
    ack = connection.status === "connected" ? connection.negotiated : undefined;
    workspace = path;
    profiles = [];
    profile.replaceChildren(new Option("不使用模板", "0"));
    options.replaceChildren();
    catalogNote.textContent = "";
    updatePending();
    if (view) {
      clearPreview();
      latest = undefined;
      disk.value = "";
      verify = true;
      message(target?.workspace && target.workspace !== workspace
        ? "项目已切换。这里仍是原项目的草稿。请返回原项目核实，或放弃草稿后更换目标。"
        : "连接或项目已变更。请重新读取核实。", true);
    } else {
      scope.value = "global";
      includeProject.checked = !!workspace;
      model.value = "";
      modelEdited = false;
      message();
    }
    if (!online()) message(ack ? "当前 Core 未提供模型提示词功能。" : "请先连接 Core。", true);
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
    if (!retain) body.value = saved.text;
    latest = undefined;
    disk.value = ticket = "";
    verify = false;
    clearPreview();
    message(retain ? "已保留草稿。请重新预览后再保存。" : "已读取。");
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
    busy = true;
    confirm.hidden = true;
    message(action === "save" ? "正在保存…" : action === "read" ? "正在读取…" : "正在合成…");
    refresh();
    try {
      if (action === "read") {
        const saved = await model_rule_get({ params: selection, ack, current });
        if (!current()) return;
        target = selection;
        if ((dirty() || ticket) && normalize(saved.text) !== body.value) {
          latest = saved;
          disk.value = saved.text;
          verify = true;
          clearPreview();
          message("请核对已保存的正文，再决定如何处理当前草稿。", true);
        } else useLatest(saved, false);
        return;
      }
      if (!view || verify) return;
      const ref = profiles[profile.selectedIndex - 1];
      const draft: ModelRuleDraft = {
        target: selection, expected_revision: view.revision, text: body.value,
        ...(ref && selection.workspace ? { profile_ref: ref } : {}),
      };
      if (action === "preview") {
        clearPreview();
        const next = await model_rule_preview({ params: draft, ack, current });
        if (!current()) return;
        result = next;
        renderSummary(summary, next);
        message(next.blocked ? "当前驱动限制了保存。" : "已生成预览。", next.blocked);
      } else if (result && !result.blocked && dirty()) {
        const saved = await model_rule_save({ params: { draft, preview_revision: result.preview_revision }, ack, current });
        if (!current()) return;
        view = { ...view, revision: saved.revision, text: draft.text.replace(/^\uFEFF/, ""), shared: false, mapped: true };
        body.value = view.text;
        clearPreview();
        message("已保存。下次调用将重新读取规则。");
      }
    } catch (error) {
      const failure = error as BridgeError | null;
      if (!current() && (action !== "save" || !view)) return;
      const code = failure?.code ?? "";
      if (code === "run_unresolved" || code === "config_conflict" || code === "instance_changed" || code === "profile_conflict") {
        verify = true;
        clearPreview();
        if (code === "profile_conflict" && ack && current()) {
          profiles = [];
          profile.replaceChildren(new Option("不使用模板", "0"));
          options.replaceChildren();
          void loadOptions(ack, ++generation);
        }
        if (action === "save" && failure?.request_id) {
          ticket = failure.request_id;
          if (code === "run_unresolved") {
            unresolved.set(ticket, selection);
            updatePending();
          }
        }
      }
      message(messages.get(code) || "操作未完成，请检查连接、目录和配置后重新读取。", true);
    } finally {
      busy = false;
      refresh();
    }
  }

  model.onfocus = () => model.select();
  model.oninput = () => { modelEdited = true; refresh(); };
  scope.onchange = includeProject.onchange = refresh;
  body.oninput = profile.onchange = () => {
    clearPreview();
    if (!verify) message();
    refresh();
  };
  read.onclick = () => run("read");
  preview.onclick = () => run("preview");
  save.onclick = event => {
    if (event.isTrusted && event.detail < 2 && !save.disabled) void run("save");
  };
  keep.onclick = () => { if (latest) useLatest(latest, true); };
  accept.onclick = () => { if (latest) useLatest(latest, false); };
  cancel.onclick = () => { confirm.hidden = true; body.focus(); };
  function resetTarget() {
    clearEditor();
    if (!workspace) scope.value = "global";
    includeProject.checked = !!workspace;
    refresh();
    model.focus();
  }
  discard.onclick = resetTarget;
  reset.onclick = () => { if (leave()) resetTarget(); };
  function close() {
    ++generation;
    ack = undefined;
    workspace = model.value = catalogNote.textContent = location.textContent = mapping.textContent = "";
    profiles = [];
    options.replaceChildren();
    pending.replaceChildren();
    profile.replaceChildren();
    clearEditor();
  }
  return { element: root, open: update, update, canLeave: leave, close };
}
