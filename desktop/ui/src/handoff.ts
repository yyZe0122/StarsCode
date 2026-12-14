import { t, locale } from "./i18n";
import { get_turn_handoff, prepare_handoff } from "./bridge";
import type { ThreadSession } from "./session";
import { choices, element, writeError, type Draft, type HandoffRequest } from "./turn";
import type { HandoffSelection, PreparedHandoff, RootView, RunParams, StartTurnParams, TurnHandoff } from "./types";

const states = {
  pending: t("等待投递回执，源绑定仍生效", "Awaiting delivery receipt, source binding still active"),
  unconfirmed: t("投递未确认，保留源绑定", "Delivery unconfirmed, source binding retained"),
  applied: t("交接已生效，使用目标绑定", "Handoff active, using the target binding"),
};

function sameSelection(a: HandoffSelection, b: HandoffSelection) {
  return a.driver === b.driver && a.provider === b.provider && a.model === b.model && a.role === b.role
    && a.requested_mode === b.requested_mode && a.effective_mode === b.effective_mode
    && a.effective_permission === b.effective_permission && a.backend_ref === b.backend_ref;
}

function binding(title: string, selection: HandoffSelection) {
  const box = element("section");
  const fields = element("dl", "", "fields");
  for (const [label, value] of [
    [t("后端", "Driver"), selection.driver], [t("提供方", "Provider"), selection.provider], [t("模型", "Model"), selection.model], [t("职责", "Role"), selection.role],
    [t("请求模式", "Requested mode"), selection.requested_mode], [t("生效模式", "Effective mode"), selection.effective_mode],
    [t("权限位", "Permission bits"), String(selection.effective_permission)], [t("后端引用", "Driver reference"), selection.backend_ref ?? t("尚未创建", "Not created yet")],
  ]) fields.append(element("dt", label), element("dd", value));
  box.append(element("h3", title), fields);
  return box;
}

function metadata(record: PreparedHandoff | TurnHandoff) {
  const { source, target, base_seq, bytes, sha256, confirmation_sha256 } = record;
  const bindings = element("div", "", "bindings");
  bindings.append(binding(t(`源绑定 · 序号 ${source.seq}`, `Source binding · Sequence ${source.seq}`), source.selection), binding(t("交接目标", "Handoff target"), target));
  const size = bytes.toLocaleString(locale);
  const hashes = element("p", t(`树头 ${base_seq} · 正文 ${size} 字节\nSHA-256  ${sha256}\n确认 SHA-256  ${confirmation_sha256}`,
    `Tree head ${base_seq} · Body ${size} bytes\nSHA-256  ${sha256}\nConfirmation SHA-256  ${confirmation_sha256}`));
  return [bindings, hashes];
}

const encoder = new TextEncoder();

function validBody(body: string, bytes: number) {
  return bytes <= 8192 && /\P{White_Space}/u.test(body) && !/[\uD800-\uDFFF]/u.test(body);
}

function matches(record: PreparedHandoff, root: RootView, { prepare }: HandoffRequest) {
  const { source, target, body, bytes, base_seq } = record;
  const mode = prepare.mode ?? root.selection.requested_mode;
  return base_seq === root.head_seq && BigInt(source.seq) > 0n && BigInt(source.seq) <= BigInt(base_seq)
    && sameSelection(source.selection, root.selection)
    && target.driver === prepare.driver && target.model === prepare.model
    && target.provider === prepare.model.split("/", 1)[0] && target.role === root.selection.role
    && target.requested_mode === mode && (mode !== "plan" || target.effective_mode === "plan")
    && validBody(body, bytes) && bytes === encoder.encode(body).length
    && /^[0-9a-f]{64}$/.test(record.sha256) && /^[0-9a-f]{64}$/.test(record.confirmation_sha256);
}

export function createHandoff(session: ThreadSession, inputField: HTMLTextAreaElement, submit: (params: StartTurnParams) => void) {
  const panel = document.getElementById("conversation-cards")!;
  const details = element("button", t("查询交接记录", "Look up handoff"), "quiet");
  let active: { card: HTMLElement; valid: () => boolean; refresh: () => void; close: () => void } | undefined;

  function negotiated() {
    const { connection } = session;
    if (!session.workflowTree && connection.status === "connected" && connection.negotiated.capabilities.includes("turn_handoff")) {
      return connection.negotiated;
    }
  }

  function open(title: string) {
    const { generation, root, workspace } = session;
    const instance = negotiated()?.instance_id;
    if (!instance || !root) return;
    if (active) {
      active.card.scrollIntoView({ block: "start" });
      active.card.focus({ preventScroll: true });
      return;
    }
    const card = element("section", "", "chat-card handoff");
    card.tabIndex = -1;
    card.setAttribute("aria-label", title);
    const header = element("div", "", "line");
    const close = element("button", t("关闭", "Close"), "quiet");
    header.append(element("h2", title), close);
    card.append(header);
    panel.append(card);
    const page = {
      root, card,
      valid: () => active?.card === card && negotiated()?.instance_id === instance
        && session.generation === generation && session.workspace === workspace
        && session.selectedTree === root.tree_id && session.root?.run_id === root.run_id,
      refresh() {},
      close() {
        if (active?.card !== card) return;
        active = undefined;
        if (card.contains(document.activeElement)) inputField.focus({ preventScroll: true });
        card.remove();
      },
    };
    active = page;
    close.onclick = page.close;
    card.onkeydown = event => {
      if (event.key !== "Escape" || event.isComposing || event.keyCode === 229) return;
      event.preventDefault();
      page.close();
    };
    close.focus({ preventScroll: true });
    card.scrollIntoView({ block: "start" });
    return page;
  }

  function update() {
    const state = session.root?.handoff_state;
    details.hidden = !session.root || session.workflowTree;
    details.disabled = !negotiated();
    const label = state ? t(`交接 · ${states[state]}`, `Handoff · ${states[state]}`) : t("查询交接记录", "Look up handoff");
    if (details.textContent !== label) details.textContent = label;
    if (!active) return;
    if (active.valid()) active.refresh();
    else active.close();
  }

  function preview(request: HandoffRequest, draft: Draft) {
    if (draft.attachment || session.deleteBlocked) return;
    const page = open(t("交接预览", "Handoff preview"));
    if (!page) return;
    const { root, card, valid } = page;
    const { prepare, input } = request;
    const ack = negotiated();
    const revision = draft.revision;
    const edits = { ...draft.edits };
    const effort = draft.effort;
    // Every new event replaces the projection view. An edit also has a new
    // identity, even if the user changes a field back to its original value.
    page.valid = () => valid() && session.root === root && session.caughtUp && !draft.attachment && !session.deleteBlocked
      && negotiated() === ack && !!ack?.capabilities.includes("turn_selection") && !draft.sending && draft.unresolvedAt === undefined
      && draft.revision === revision && draft.effort === effort && prepare.effort === effort?.value
      && draft.edits.input === edits.input && draft.edits.input?.value === input && choices.every((key) => draft.edits[key] === edits[key]);

    const info = element("div");
    const label = element("label", t("交接正文", "Handoff text"));
    const editor = element("textarea");
    editor.rows = 7;
    editor.autocomplete = "off";
    editor.spellcheck = false;
    label.append(editor);
    label.hidden = true;
    const status = element("p", "", "feedback");
    status.setAttribute("role", "status");
    const actions = element("div", "", "line");
    const refresh = element("button", t("重新准备", "Prepare again"));
    const confirm = element("button", t("确认交接并发送", "Confirm handoff and send"), "primary");
    actions.append(refresh, confirm);
    card.append(element("p", t(`工作区 ${prepare.workspace}\n树 ID ${root.tree_id}\n上一轮 ID ${root.run_id}`,
      `Workspace ${prepare.workspace}\nTree ID ${root.tree_id}\nPrevious turn ID ${root.run_id}`)),
      ...(ack?.capabilities.includes("turn_effort") ? [element("p", t("目标强度 · ", "Target effort · ") + (prepare.effort ?? t("模型默认", "Model default")))] : []),
      info, label, status, element("h3", t("下一轮任务", "Next task")), element("p", input, "sent"),
      element("p", t("确认后将在目标后端新建会话，发送以上交接正文和任务。",
        "Confirm to start a conversation on the target driver and send the handoff text and task above.")), actions);

    let prepared: PreparedHandoff | undefined;
    function edit() {
      if (prepared) {
        prepared = undefined;
        info.lastElementChild!.remove();
      }
      confirm.disabled = true;
      const bytes = encoder.encode(editor.value).length;
      refresh.disabled = !validBody(editor.value, bytes);
      const size = bytes.toLocaleString(locale);
      status.textContent = t(`${size} / 8,192 字节 · `, `${size} / 8,192 bytes · `) + (refresh.disabled
        ? t("请填写非空白 UTF-8 正文且不要超过字节上限。", "Enter nonblank UTF-8 text within the byte limit.") : t("正文已修改，请重新准备并核对返回内容。", "The text changed. Prepare again and review the returned text."));
    }
    editor.oninput = edit;

    const load = async () => {
      if (refresh.disabled || !page.valid()) return;
      editor.readOnly = confirm.disabled = refresh.disabled = true;
      status.textContent = t("正在准备交接…", "Preparing handoff…");
      try {
        const params = label.hidden ? prepare : { ...prepare, body: editor.value };
        const record = await prepare_handoff({ params });
        if (!page.valid()) return;
        if (!matches(record, root, request)) throw new Error(t("预览与当前绑定、目标或树头不符，请重新核实线程。",
          "The preview does not match the current binding, target or tree head. Recheck the conversation."));
        prepared = record;
        info.replaceChildren(...metadata(record));
        // Core may prepend a media notice. Preserve its exact bytes, including
        // line endings which the textarea normalizes for display.
        editor.value = record.body;
        editor.scrollTop = 0;
        label.hidden = confirm.disabled = false;
        status.textContent = "body" in params && params.body !== record.body
          ? t("Core 已补充正文，请重新核对完整内容。", "Core added text. Review the entire message again.") : t("修改正文后须重新准备。", "Prepare again after editing the text.");
      } catch (error) {
        if (!page.valid()) return;
        status.textContent = t("准备失败 · ", "Preparation failed · ") + writeError(error).message;
        refresh.disabled = false;
      } finally {
        editor.readOnly = false;
      }
    };
    refresh.onclick = load;
    confirm.onclick = () => {
      if (!prepared || !page.valid() || !matches(prepared, root, request)) return;
      const { tree_id, ...target } = prepare;
      const { base_seq, body, confirmation_sha256 } = prepared;
      page.close();
      submit({ ...target, input, session_id: tree_id,
        handoff: { confirmed: true, base_seq, body, confirmation_sha256 } });
    };
    void load();
  }

  details.onclick = () => {
    details.closest<HTMLElement>(":popover-open")?.hidePopover();
    const page = open(t("交接记录 · 只读", "Handoff record · Read-only"));
    if (!page) return;
    const { root, card } = page;
    const form = element("form", "", "line");
    const current = element("button", t("查看当前轮", "View current turn"));
    current.type = "button";
    const id = element("input");
    id.placeholder = t("指定轮次 ID", "Turn ID");
    id.setAttribute("aria-label", t("指定交接轮次 ID", "Turn ID for handoff lookup"));
    id.autocomplete = "off";
    id.spellcheck = false;
    form.append(current, id, element("button", t("只读查询", "Look up")));
    const scope = element("p");
    const result = element("div");
    result.setAttribute("role", "status");
    card.append(element("p", t(`树 ID ${root.tree_id}。查询不会改变当前轮次或下一轮选择。`,
      `Tree ID ${root.tree_id}. This lookup leaves the current turn and next-turn settings unchanged.`)), form, scope, result);
    let query: RunParams | undefined;
    let observed = root.handoff_state;
    const read = async (run_id: string) => {
      if (!page.valid()) return;
      const params = { tree_id: root.tree_id, run_id };
      query = params;
      scope.textContent = `${run_id === root.run_id ? t("当前轮", "Current turn") : t("指定轮（只读）", "Specified turn (read-only)")} · ${run_id}`;
      result.replaceChildren(t("正在读取交接详情…", "Loading handoff details…"));
      try {
        const record = await get_turn_handoff({ params });
        if (query !== params || !page.valid()) return;
        if (!record) return result.replaceChildren(t("普通轮次，无交接记录。", "Regular turn, no handoff."));
        const effective = record.effective_binding;
        const applied = record.state === "applied";
        if (!sameSelection(effective.selection, applied ? record.target : record.source.selection)) {
          throw new Error(t("交接状态与生效绑定不符。", "Handoff status does not match the active binding."));
        }
        result.replaceChildren(element("h3", t(`${states[record.state]} · 生效序号 ${effective.seq}`,
          `${states[record.state]} · Effective sequence ${effective.seq}`)), ...metadata(record));
      } catch (error) {
        if (query === params && page.valid()) result.replaceChildren(t("读取失败 · ", "Could not load · ") + writeError(error).message);
      }
    };
    page.refresh = () => {
      const state = session.root!.handoff_state;
      if (state === observed) return;
      observed = state;
      if (query?.run_id === root.run_id) void read(root.run_id);
    };
    id.oninput = () => {
      query = undefined;
      scope.textContent = "";
      result.replaceChildren();
      id.setCustomValidity("");
    };
    current.onclick = () => {
      id.value = "";
      id.setCustomValidity("");
      void read(root.run_id);
    };
    form.onsubmit = (event) => {
      event.preventDefault();
      const run = id.value.trim();
      if (/^[0-9a-f]{32}$/.test(run)) void read(run);
      else {
        id.setCustomValidity(t("请输入 32 位小写十六进制轮次 ID。", "Enter a 32-digit lowercase hexadecimal turn ID."));
        id.reportValidity();
      }
    };
    void read(root.run_id);
  };

  return { update, preview, details };
}
