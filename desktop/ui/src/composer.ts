import { cancel_run, start_turn } from "./bridge";
import { createHandoff } from "./handoff";
import type { ThreadSession } from "./session";
import { choices, element, nextTurn, writeError, type Draft, type Field } from "./turn";
import type { RunParams, StartTurnParams } from "./types";
import "./composer.css";

function select(...values: string[]) {
  const menu = element("select");
  menu.append(new Option("不指定", ""), ...values.map((value) => new Option(value, value)));
  return menu;
}

function field(placeholder: string) {
  const input = element("input");
  input.placeholder = placeholder;
  input.autocomplete = "off";
  input.spellcheck = false;
  return input;
}

function show(node: HTMLElement, text: string) {
  if (node.textContent !== text) node.textContent = text;
  node.hidden = !text;
}

function draftKey(workspace: string, tree: string) {
  return JSON.stringify([workspace, tree]);
}

export function createComposer(session: ThreadSession) {
  const panel = element("section", "", "composer");
  panel.setAttribute("aria-label", "轮次控制");
  const last = element("details");
  const receipt = element("summary");
  const sent = element("p", "", "sent");
  last.append(receipt, sent);

  const options = element("details");
  const summary = element("summary");
  const note = element("p", "", "hint");
  const fields = element("div", "", "choices");
  const reset = element("button", "清除选择", "quiet");
  const labels = { driver: "后端", model: "模型", mode: "请求模式", provider: "提供方校验", role: "根角色" };
  const input = element("textarea");
  input.rows = 3;
  input.autocomplete = "off";
  const controls = {
    input, driver: select("native", "codex", "claude", "acp"), model: field("provider/model"),
    mode: select("agent", "plan"), provider: field("可选，核对模型前缀"), role: field("general / explore / 自定义"),
  };
  for (const key of choices) {
    const label = element("label", labels[key]);
    label.append(controls[key]);
    fields.append(label);
  }
  fields.append(reset);
  options.append(summary, note, fields);

  const hint = element("p", "", "hint");
  const feedback = element("p", "", "feedback");
  const actions = element("div", "", "line");
  const check = element("button");
  const cancel = element("button", "取消当前整轮", "cancel");
  const send = element("button", "", "primary");
  hint.setAttribute("role", "status");
  feedback.setAttribute("role", "status");
  const handoff = createHandoff(session, panel, submit);
  actions.append(handoff.details, check, cancel, send);
  const dialog = element("dialog");
  dialog.setAttribute("aria-label", "确认取消整轮");
  const identity = element("p");
  const keep = element("button", "继续运行");
  const confirm = element("button", "确认取消整轮", "cancel");
  const buttons = element("div", "", "line");
  buttons.append(keep, confirm);
  dialog.append(element("h3", "请求取消当前轮次及其所有子任务？"), identity, buttons);
  panel.append(last, options, input, hint, feedback, actions, dialog);
  panel.hidden = true;
  document.querySelector("main")!.append(panel);

  const drafts = new Map<string, Draft>();
  const names = Object.keys(controls) as Field[];
  let draft: Draft;
  let target: (RunParams & { generation: number; instance: string }) | undefined;

  function canCancel() {
    const { root } = session;
    return session.caughtUp && root?.state === "running" && root.tree_id === session.selectedTree
      && !(draft.cancel?.run === root.run_id && draft.cancel.blocked);
  }

  function confirmedTarget() {
    const { connection, generation, root } = session;
    return target && dialog.open && connection.status === "connected"
      && target.instance === connection.negotiated.instance_id && target.generation === generation
      && target.tree_id === root?.tree_id && target.run_id === root.run_id && canCancel();
  }

  function update() {
    const { workspace, selectedTree, root, connection, generation } = session;
    handoff.update();
    panel.hidden = !workspace || connection.status === "closed";
    if (panel.hidden) {
      if (dialog.open) dialog.close();
      return;
    }
    panel.classList.toggle("blank", !root);
    const key = draftKey(workspace, selectedTree);
    const current = drafts.get(key) ?? { edits: {} };
    if (draft !== current) {
      draft = current;
      drafts.set(key, draft);
      last.open = options.open = false;
    }
    if (dialog.open && !confirmedTarget()) dialog.close();
    for (const name of names) {
      const value = draft.edits[name]?.value ?? "";
      if (controls[name].value !== value) controls[name].value = value;
    }
    const selected = choices.filter((name) => draft.edits[name]);
    const capable = connection.status !== "connected" || connection.negotiated.capabilities.includes("turn_selection");
    for (const name of choices) controls[name].disabled = !capable;
    reset.disabled = !selected.length;
    const defaults = selectedTree ? "沿用生效绑定" : "默认 native · agent";
    const selection = selected.map((name) => `${labels[name]} ${controls[name].value}`).join(" · ");
    show(summary, `下一轮选择 · ${selection || (capable ? defaults : "本次连接不支持选择")}`);
    const inherited = selectedTree ? "留空沿用当前绑定。" : "新建默认使用 Native、主模型和 agent 模式。";
    show(note, `${inherited}填写模型不会切换后端。explore 始终只读。`);

    const result = draft.sent;
    last.hidden = !result || !!(root && result.run_id !== root.run_id && result.previous !== root.run_id);
    if (!last.hidden && result) {
      show(receipt, `本窗口已发送 · 树 ${result.tree_id} · 轮次 ${result.run_id}`);
      show(sent, result.input);
    }
    const next = nextTurn(session, draft);
    const preview = typeof next !== "string" && "prepare" in next;
    const waiting = draft.unresolvedAt !== undefined;
    if (root && draft.cancel && (root.run_id !== draft.cancel.run || root.state !== "running")) {
      delete draft.cancel;
    }
    const cancellation = draft.cancel;
    const cancelMessage = cancellation && !root ? `轮次 ${cancellation.run} · ${cancellation.message}` : cancellation?.message;
    show(hint, typeof next === "string" ? next : preview ? "先核对交接正文，确认后才会发送下一轮。" : "");
    show(feedback, [draft.error, cancelMessage].filter(Boolean).join("\n"));
    check.hidden = !waiting;
    check.disabled = connection.status !== "connected" || session.loading;
    if (waiting) check.textContent = selectedTree && (draft.unresolvedAt === generation || !session.caughtUp)
      ? "重新核实线程" : "已核实，恢复发送";
    cancel.hidden = root?.state !== "running";
    cancel.disabled = !canCancel();
    input.setAttribute("aria-label", selectedTree ? "下一轮草稿" : "新线程草稿");
    input.placeholder = preview ? "输入任务，Ctrl+Enter 准备交接" : "输入任务，Ctrl+Enter 发送";
    show(send, preview ? "准备交接" : selectedTree ? "发送下一轮" : "新建并发送");
    send.disabled = typeof next === "string" || !next.input.trim();
  }

  for (const name of names) {
    const control = controls[name];
    control.oninput = () => {
      if (control.value) draft.edits[name] = { value: control.value };
      else delete draft.edits[name];
      if (draft.unresolvedAt === undefined) delete draft.error;
      update();
    };
  }
  reset.onclick = () => {
    for (const name of choices) delete draft.edits[name];
    if (draft.unresolvedAt === undefined) delete draft.error;
    update();
  };
  check.onclick = () => {
    if (check.disabled || draft.unresolvedAt === undefined) return;
    if (session.selectedTree && (draft.unresolvedAt === session.generation || !session.caughtUp)) {
      void session.openTree(session.selectedTree);
      return;
    }
    delete draft.unresolvedAt;
    delete draft.error;
    update();
  };

  async function submit(params: StartTurnParams) {
    const { generation, connection, root } = session;
    const owner = draft;
    const submitted = { ...owner.edits };
    owner.sending = true;
    delete owner.error;
    update();
    try {
      const result = await start_turn({ params });
      // Each edit has its own identity, including edits back to the same value.
      for (const name of Object.keys(submitted) as Field[]) {
        if (owner.edits[name] === submitted[name]) delete owner.edits[name];
      }
      owner.sent = { ...result, input: params.input, previous: root?.run_id ?? "" };
      // Continuations already have a stream. Never replace a run that beat its receipt.
      if (!params.session_id && generation === session.generation && connection.status === "connected"
        && session.connection.status === "connected"
        && connection.negotiated.instance_id === session.connection.negotiated.instance_id) {
        drafts.delete(draftKey(params.workspace, ""));
        drafts.set(draftKey(params.workspace, result.tree_id), owner);
        void session.openTree(result.tree_id);
        void session.refreshRoots();
      }
    } catch (error) {
      const { message, unknown } = writeError(error);
      owner.error = unknown ? `发送结果未知，请在最近线程或其他端核实，切勿重复发送。\n${message}` : message;
      if (unknown) owner.unresolvedAt = session.generation;
    } finally {
      owner.sending = false;
      update();
    }
  }

  send.onclick = () => {
    const next = nextTurn(session, draft);
    if (typeof next === "string" || !next.input.trim()) return;
    if (new TextEncoder().encode(next.input).byteLength > 2 ** 20) {
      draft.error = "任务正文不能超过 1 MiB，请缩短后再发送。";
      update();
      return;
    }
    if ("prepare" in next) handoff.preview(next, draft);
    else void submit(next);
  };
  input.onkeydown = (event) => {
    if (event.key !== "Enter" || !event.ctrlKey || event.isComposing) return;
    event.preventDefault();
    if (!event.repeat) send.click();
  };

  cancel.onclick = () => {
    const { connection, generation, root } = session;
    if (connection.status !== "connected" || !root || !canCancel()) return;
    const { tree_id, run_id } = root;
    target = { tree_id, run_id, generation, instance: connection.negotiated.instance_id };
    identity.textContent = `树 ID ${tree_id}\n轮次 ID ${run_id}`;
    dialog.showModal();
  };
  keep.onclick = () => dialog.close();
  confirm.onclick = async () => {
    if (!target || !confirmedTarget()) return;
    const { tree_id, run_id } = target;
    dialog.close();
    const request = { run: run_id, message: "正在请求取消…", blocked: true };
    draft.cancel = request;
    update();
    try {
      await cancel_run({ params: { tree_id, run_id } });
      request.message = "已请求取消，等待 Core 返回终态。";
    } catch (error) {
      const { message, unknown } = writeError(error);
      request.blocked = unknown;
      request.message = unknown ? `取消结果未知，请核实轮次 ${run_id}。\n${message}` : message;
    }
    update();
  };
  return update;
}
