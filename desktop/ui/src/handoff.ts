import { get_turn_handoff, prepare_handoff } from "./bridge";
import type { ThreadSession } from "./session";
import { choices, element, writeError, type Draft, type HandoffRequest } from "./turn";
import type { HandoffSelection, PreparedHandoff, RootView, RunParams, StartTurnParams, TurnHandoff } from "./types";

const states = {
  pending: "等待投递回执，源绑定仍生效",
  unconfirmed: "投递未确认，保留源绑定",
  applied: "交接已生效，使用目标绑定",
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
    ["后端", selection.driver], ["提供方", selection.provider], ["模型", selection.model], ["角色", selection.role],
    ["请求模式", selection.requested_mode], ["生效模式", selection.effective_mode],
    ["权限位", String(selection.effective_permission)], ["后端引用", selection.backend_ref ?? "尚未创建"],
  ]) fields.append(element("dt", label), element("dd", value));
  box.append(element("h3", title), fields);
  return box;
}

function metadata(record: PreparedHandoff | TurnHandoff) {
  const { source, target, base_seq, bytes, sha256, confirmation_sha256 } = record;
  const bindings = element("div", "", "bindings");
  bindings.append(binding(`源绑定 · 序号 ${source.seq}`, source.selection), binding("交接目标", target));
  const hashes = element("p", `树头 ${base_seq} · 正文 ${bytes} 字节\nSHA-256  ${sha256}\n确认 SHA-256  ${confirmation_sha256}`);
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

export function createHandoff(session: ThreadSession, panel: HTMLElement, submit: (params: StartTurnParams) => void) {
  const details = element("button", "交接详情", "quiet");
  let active: { dialog: HTMLDialogElement; valid: () => boolean; refresh: () => void } | undefined;

  function negotiated() {
    const { connection } = session;
    if (!session.workflowTree && connection.status === "connected" && connection.negotiated.capabilities.includes("turn_handoff")) {
      return connection.negotiated;
    }
  }

  function open(title: string) {
    const { generation, root, workspace } = session;
    const instance = negotiated()?.instance_id;
    if (active?.dialog.open || !instance || !root) return;
    const dialog = element("dialog", "", "handoff");
    dialog.setAttribute("aria-label", title);
    const header = element("div", "", "line");
    const close = element("button", "关闭");
    close.onclick = () => dialog.close();
    header.append(element("h2", title), close);
    dialog.append(header);
    panel.append(dialog);
    const page = {
      dialog, root,
      valid: () => dialog.open && negotiated()?.instance_id === instance
        && session.generation === generation && session.workspace === workspace
        && session.selectedTree === root.tree_id && session.root?.run_id === root.run_id,
      refresh() {},
    };
    active = page;
    dialog.onclose = () => {
      if (active === page) active = undefined;
      dialog.remove();
    };
    dialog.showModal();
    return page;
  }

  function update() {
    const state = session.root?.handoff_state;
    details.hidden = !session.root || session.workflowTree;
    details.disabled = !negotiated();
    const label = state ? `交接详情 · ${states[state]}` : "交接详情";
    if (details.textContent !== label) details.textContent = label;
    if (!active?.dialog.open) return;
    if (active.valid()) active.refresh();
    else active.dialog.close();
  }

  function preview(request: HandoffRequest, draft: Draft) {
    if (draft.attachment || session.deleteBlocked) return;
    const page = open("交接预览");
    if (!page) return;
    const { root, dialog, valid } = page;
    const { prepare, input, drawing } = request;
    const ack = negotiated();
    const revision = draft.revision;
    const edits = { ...draft.edits };
    // Every new event replaces the projection view. An edit also has a new
    // identity, even if the user changes a field back to its original value.
    page.valid = () => valid() && session.root === root && session.caughtUp && !draft.attachment && !session.deleteBlocked
      && negotiated() === ack && !!ack?.capabilities.includes("turn_selection") && !draft.sending && draft.unresolvedAt === undefined
      && draft.revision === revision && drawing === !!draft.drawing?.enabled && (!drawing || ack.capabilities.includes("media_output"))
      && draft.edits.input === edits.input && draft.edits.input?.value === input && choices.every((key) => draft.edits[key] === edits[key]);

    const info = element("div");
    const label = element("label", "交接正文");
    const editor = element("textarea");
    editor.rows = 7;
    editor.autocomplete = "off";
    editor.spellcheck = false;
    label.append(editor);
    label.hidden = true;
    const status = element("p", "", "feedback");
    status.setAttribute("role", "status");
    const actions = element("div", "", "line");
    const refresh = element("button", "重新准备");
    const confirm = element("button", "确认交接并发送", "primary");
    actions.append(refresh, confirm);
    dialog.append(element("p", `工作区 ${prepare.workspace}\n树 ID ${root.tree_id}\n上一轮 ID ${root.run_id}`),
      info, label, status, element("h3", "下一轮任务"), element("p", input, "sent"),
      element("p", drawing ? "本轮绘图已开启。将在目标 Native 模型请求生成一张 WebP 图片。" : "本轮绘图已关闭。"),
      element("p", "确认后将在目标后端新建会话，发送以上交接正文和任务。"), actions);

    let prepared: PreparedHandoff | undefined;
    function edit() {
      if (prepared) {
        prepared = undefined;
        info.lastElementChild!.remove();
      }
      confirm.disabled = true;
      const bytes = encoder.encode(editor.value).length;
      refresh.disabled = !validBody(editor.value, bytes);
      status.textContent = `${bytes} / 8192 字节 · ` + (refresh.disabled
        ? "请填写非空白 UTF-8 正文且不要超过字节上限。" : "正文已修改，请重新准备并核对返回内容。");
    }
    editor.oninput = edit;

    const load = async () => {
      if (refresh.disabled || !page.valid()) return;
      editor.readOnly = confirm.disabled = refresh.disabled = true;
      status.textContent = "正在准备交接…";
      try {
        const params = label.hidden ? prepare : { ...prepare, body: editor.value };
        const record = await prepare_handoff({ params });
        if (!page.valid()) return;
        if (!matches(record, root, request)) throw new Error("预览与当前绑定、目标或树头不符，请重新核实线程。");
        prepared = record;
        info.replaceChildren(...metadata(record));
        // Core may prepend a media notice. Preserve its exact bytes, including
        // line endings which the textarea normalizes for display.
        editor.value = record.body;
        editor.scrollTop = 0;
        label.hidden = confirm.disabled = false;
        status.textContent = "body" in params && params.body !== record.body
          ? "Core 已补充正文，请重新核对完整内容。" : "修改正文后须重新准备。";
      } catch (error) {
        if (!page.valid()) return;
        status.textContent = "准备失败 · " + writeError(error).message;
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
      dialog.close();
      submit({ ...target, input, session_id: tree_id, ...(drawing ? { output_modality: "image" } : {}),
        handoff: { confirmed: true, base_seq, body, confirmation_sha256 } });
    };
    void load();
  }

  details.onclick = () => {
    const page = open("交接详情 · 只读");
    if (!page) return;
    const { root, dialog } = page;
    const form = element("form", "", "line");
    const current = element("button", "查看当前轮");
    current.type = "button";
    const id = element("input");
    id.placeholder = "指定轮次 ID";
    id.setAttribute("aria-label", "指定交接轮次 ID");
    id.autocomplete = "off";
    id.spellcheck = false;
    form.append(current, id, element("button", "只读查询"));
    const scope = element("p");
    const result = element("div");
    result.setAttribute("role", "status");
    dialog.append(element("p", `树 ID ${root.tree_id}。查询不会改变当前轮次或下一轮选择。`), form, scope, result);
    let query: RunParams | undefined;
    let observed = root.handoff_state;
    const read = async (run_id: string) => {
      if (!page.valid()) return;
      const params = { tree_id: root.tree_id, run_id };
      query = params;
      scope.textContent = `${run_id === root.run_id ? "当前轮" : "指定轮（只读）"} · ${run_id}`;
      result.replaceChildren("正在读取交接详情…");
      try {
        const record = await get_turn_handoff({ params });
        if (query !== params || !page.valid()) return;
        if (!record) return result.replaceChildren("普通轮次，无交接记录。");
        const effective = record.effective_binding;
        const applied = record.state === "applied";
        if (!sameSelection(effective.selection, applied ? record.target : record.source.selection)) {
          throw new Error("交接状态与生效绑定不符。");
        }
        result.replaceChildren(element("h3", `${states[record.state]} · 生效序号 ${effective.seq}`), ...metadata(record));
      } catch (error) {
        if (query === params && page.valid()) result.replaceChildren("读取失败 · " + writeError(error).message);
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
        id.setCustomValidity("请输入 32 位小写十六进制轮次 ID。");
        id.reportValidity();
      }
    };
    void read(root.run_id);
  };

  return { update, preview, details };
}
