import { supportsMethod } from "./protocol-helpers";
import { t, locale } from "./i18n";
import { workflow_decide, workflow_resolve_run } from "./bridge";
import type { ThreadSession } from "./session";
import { element, modelHint } from "./turn";
import type { BridgeError, Negotiated, WorkflowDecideParams, WorkflowResolveRunParams } from "./types";
import { budgetRecovery, decisionEditor, decisionLabels } from "./workflow-decision";
import { resolutionEditor } from "./workflow-resolution";
import type { WorkflowSnapshot } from "./workflow-stream";
import "./workflow-controls.css";

type Control = WorkflowDecideParams | WorkflowResolveRunParams;
interface Panel {
  view: WorkflowSnapshot;
  ack: Negotiated;
  refresh: () => void;
}

// Keep only the target and receipt across panel changes, never the next input.
interface Receipt {
  workspace: string;
  tree: string;
  run: string;
  pending: string;
  seq: string;
  operation: string;
  status: "sending" | "accepted" | "conflict" | "unknown" | "rejected";
  error?: BridgeError;
  stale?: WeakRef<WorkflowSnapshot>;
}

const uncertain = new Set(["run_unresolved", "storage_error", "receipt_too_large", "invalid_result", "deadline_exceeded"]);

function describe(params: Control) {
  if ("state" in params) {
    const state = params.state === "failed" ? t("失败", "failed") : t("取消", "canceled");
    return t("裁决为", "Mark as ") + state + (params.terminate ? t("并终止实例", " and terminate the instance") : t("，进入新决策", " and request another decision"));
  }
  if (params.action === "continue") return t("继续", "Continue");
  if (params.action === "terminate") return t("终止实例", "Terminate instance");
  if (params.action === "redirect") {
    const a = params.args;
    return a.node_id ? t("重定向到节点 ", "Redirect to node ") + a.node_id : (locale === "zh-CN"
      ? `重定向到返工边 ${a.edge_id} · 审阅 #${a.review_seq}`
      : `Redirect to rework edge ${a.edge_id} · Review #${a.review_seq}`);
  }
  const a = params.args;
  const changes: string[] = [];
  if (a.max_total_attempts) changes.push(t("总尝试上限 ", "Total attempt limit ") + a.max_total_attempts.toLocaleString(locale));
  for (const [id, n] of Object.entries(a.max_retries ?? {})) changes.push((locale === "zh-CN" ? `${id} 重试上限 ${n}` : `${id} · Retry limit ${n}`));
  for (const [id, n] of Object.entries(a.max_reworks ?? {})) changes.push((locale === "zh-CN" ? `${id} 返工上限 ${n}` : `${id} · Rework limit ${n}`));
  if (a.node_id) changes.push(t("目标节点 ", "Target node ") + a.node_id);
  if (a.model) changes.push(t("模型 ", "Model ") + a.model);
  if (a.input) {
    const bytes = new TextEncoder().encode(a.input).length.toLocaleString(locale);
    changes.push(locale === "zh-CN" ? `使用上方输入（${bytes} 字节）` : `Use the input above (${bytes} bytes)`);
  }
  return t("改参后继续\n", "Apply changes and continue\n") + changes.join("\n");
}

function identity(r: Receipt) {
  return [r.workspace, t("树 ", "Tree ") + r.tree, t("原轮 ", "Original turn ") + r.run, t("待项 ", "Pending item ") + r.pending, t("图版本 #", "Graph version #") + r.seq].join("\n");
}

function message(r: Receipt) {
  if (r.status === "sending") return t("正在等待回执，请勿重复提交。", "Waiting for confirmation. Do not resubmit.");
  if (r.status === "accepted") return t("已收到成功回执，以最新执行图为准。", "Request accepted. Check the latest execution graph for the current state.");
  if (r.status === "unknown") return t("结果未知。请核实原项目进度或其他端的结果。待项消失不能证明本窗口提交成功。",
    "Outcome unknown. Check progress in the original project or on another client. A missing item does not prove this window’s submission succeeded.");
  if (r.status === "conflict") return t("决策冲突。请重新核实待项、额度和可执行的下一步。",
    "Decision conflict. Recheck the pending item, limits and available next steps.");
  return r.error?.code === "write_not_submitted" ? t("未提交。请核对连接、目标及参数后重试。",
    "Nothing was submitted. Check the connection, target and parameters before retrying.")
    : modelHint(r.error?.code) || t("Core 拒绝了本次操作。", "Core rejected this action.");
}

export function createWorkflowControls(session: ThreadSession) {
  const section = element("section", "", "workflow-controls");
  section.hidden = true;
  const notice = element("div", "", "interaction-receipt");
  notice.hidden = true;
  document.getElementById("interaction-receipts")!.append(notice);
  const feedback = element("div");
  feedback.setAttribute("role", "status");
  feedback.tabIndex = -1;
  const form = element("fieldset");
  const shortcuts = element("fieldset", "", "progress-shortcuts");
  const dialog = element("dialog", "", "control-confirm");
  section.append(feedback, form, dialog);
  // Tree IDs are stable across path aliases and Core restarts.
  const receipts = new Map<string, Receipt>();
  let active: Panel | undefined;

  function authorized({ view, ack }: Panel) {
    const { connection, workspace, selectedTree } = session;
    return connection.status === "connected" && connection.negotiated === ack && ack.instance_id === view.instance_id
      && supportsMethod(ack, "workflow_decide") && view.workspace === workspace && view.tree_id === selectedTree
      && !session.deleteBlocked && !session.isRemoved(selectedTree);
  }

  function updateReceipt() {
    const record = receipts.get(session.selectedTree);
    const hidden = !record || record.workspace !== session.workspace || session.isRemoved(session.selectedTree);
    if (notice.hidden !== hidden) notice.hidden = hidden;
    if (!record || notice.hidden) return;
    const text = [record.operation, message(record), record.error?.code, record.error?.request_id,
      record.status === "unknown" && identity(record),
      t("打开群星进度核实。", "Open workflow progress to verify.")].filter(Boolean).join("\n");
    if (notice.textContent !== text) notice.textContent = text;
  }

  function status(panel?: Panel) {
    updateReceipt();
    const stored = receipts.get(session.selectedTree);
    const record = panel || stored?.workspace === session.workspace ? stored : undefined;
    section.hidden = !panel?.view.pending && !record;
    feedback.replaceChildren();
    feedback.hidden = !record;
    shortcuts.disabled = form.disabled = !panel;
    if (!record) return;
    const unknown = record.status === "unknown";
    feedback.className = record.status === "accepted" ? "control-success" : "control-warning";
    feedback.append(element("strong", record.operation + t(" · 图版本 #", " · Graph version #") + record.seq), element("p", message(record)));
    if (record.error) {
      feedback.append(element("code", record.error.code));
      if (record.error.request_id) feedback.append(element("code", t("请求 ID ", "Request ID ") + record.error.request_id));
    }
    if (unknown) feedback.append(element("p", identity(record)));
    // A local receipt remains readable without a live graph. Only a verified
    // panel can offer actions or let the user unlock an unknown submission.
    if (!panel) return;
    const { view } = panel;
    const stale = record.stale?.deref() === view;
    shortcuts.disabled = form.disabled = record.status === "sending" || unknown || (record.status === "conflict" && stale)
      || (record.status === "accepted" && record.pending === view.pending?.pending_id);
    if (unknown || (form.disabled && record.status !== "sending")) {
      const verify = element("button", unknown && !stale ? t("已核实原请求，解除锁定", "I verified the original request · Unlock") : t("重新核实进度", "Recheck progress"));
      verify.onclick = () => {
        if (active !== panel || !authorized(panel) || record !== receipts.get(view.tree_id)) return;
        if (!unknown || stale) return panel.refresh();
        receipts.delete(view.tree_id);
        status(panel);
      };
      feedback.append(verify);
    }
  }

  async function submit(panel: Panel, record: Receipt, params: Control, current: () => boolean) {
    const generation = session.generation;
    const { ack, view } = panel;
    receipts.set(view.tree_id, record);
    status(panel);
    try {
      if ("state" in params) await workflow_resolve_run({ ack, params, current });
      else await workflow_decide({ ack, params, current });
      record.status = "accepted";
    } catch (error) {
      const failure = error as BridgeError;
      record.error = failure;
      record.status = failure.code === "workflow_decision_conflict" ? "conflict"
        : uncertain.has(failure.code) ? "unknown" : "rejected";
    }
    if (session.isRemoved(view.tree_id)) {
      receipts.delete(view.tree_id);
      return;
    }
    // A newer delta can already contain the next decision. Never reinstall
    // the old view or route its refresh through another panel.
    const live = active && active.view.tree_id === view.tree_id && authorized(active) ? active : undefined;
    if (record.status === "unknown" || record.status === "conflict") record.stale = new WeakRef(live?.view ?? view);
    if (session.selectedTree === view.tree_id) status(live);
    if (generation !== session.generation || !authorized(panel)) return;
    if ((record.status === "accepted" || record.status === "conflict") && live?.view.state_seq === view.state_seq) {
      live.refresh();
    }
    if (record.status === "accepted" && "state" in params) void session.openTree(view.tree_id);
  }

  function edit(panel: Panel) {
    const { view } = panel;
    const { pending, tree_id, workspace, state_seq } = view;
    form.oninput = form.onchange = null;
    form.replaceChildren();
    form.hidden = !pending;
    if (!pending) return;
    const native = () => {
      const root = session.root;
      return root?.tree_id === tree_id && root.run_id === pending.run_id && root.selection.driver === "native";
    };
    let editId = 0;
    const editor = pending.kind === "needs_decision" ? decisionEditor(view, pending, native, {
      ack: panel.ack, current: () => active === panel && authorized(panel) && !form.disabled, generation: () => editId,
    }) : resolutionEditor(view);
    const preview = element("div", "", "control-preview");
    preview.setAttribute("role", "status");
    const action = element("button");
    form.append(editor.body, preview, action);
    const recovery = pending.kind === "needs_decision" && budgetRecovery(view, pending);
    const quick = recovery && recovery.args ? element("button", recovery.label, "primary") : undefined;
    const terminate = pending.kind === "needs_decision" && pending.actions.includes("terminate")
      ? element("button", t("终止实例", "Terminate instance"), "danger-outline") : undefined;
    if (recovery && recovery.notice) shortcuts.append(element("p", recovery.notice));
    if (quick) shortcuts.append(quick);
    if (pending.kind === "needs_decision" && pending.actions.includes("amend") && "adjust" in editor) {
      const adjust = element("button", t("调整参数", "Adjust parameters"), "quiet");
      adjust.onclick = () => {
        if (form.disabled || active !== panel || !authorized(panel)) return;
        editor.adjust();
        invalidate();
      };
      shortcuts.append(adjust);
    }
    if (terminate) shortcuts.append(terminate);
    function invalidate() {
      editId++;
      dialog.close();
      dialog.replaceChildren();
      action.className = editor.terminating() ? "danger-outline" : "primary";
      preview.replaceChildren();
      bind(action, editor.read);
      if (quick && recovery && recovery.args) bind(quick, () => ({ action: "amend", args: recovery.args }));
      if (terminate) bind(terminate, () => ({ action: "terminate", args: {} }));
    }
    // Card shortcuts and the full editor share the same frozen target, ticket,
    // receipt lock and irreversible termination confirmation.
    const bind = (button: HTMLButtonElement, read: () => ReturnType<typeof editor.read>) => {
      button.onclick = null;
      const choice = read();
      if (typeof choice === "string") {
        action.textContent = "label" in editor ? editor.label() : t("确认裁决", "Confirm resolution");
        action.hidden = !action.textContent;
        action.disabled = true;
        preview.append(element("p", choice, "control-warning"));
        return;
      }
      const revision = editId;
      const generation = session.generation;
      const target = { workspace, tree_id, expected_state_seq: state_seq, pending_id: pending.pending_id };
      const params: Control = "action" in choice ? { ...target, ...choice } : { ...target, run_id: pending.run_id, ...choice };
      const frozen = JSON.stringify(choice);
      const record: Receipt = {
        workspace, tree: tree_id, run: pending.run_id, pending: pending.pending_id, seq: state_seq, status: "sending",
        operation: button === quick ? button.textContent! : "action" in choice ? decisionLabels[choice.action]
          : choice.terminate ? t("裁决并终止实例", "Resolve and terminate instance") : t("裁决原轮", "Resolve original turn"),
      };
      const current = () => active === panel && authorized(panel) && generation === session.generation && editId === revision
        && view.workspace === workspace && view.tree_id === tree_id && view.pending === pending
        && pending.run_id === record.run && pending.pending_id === record.pending
        && view.state_seq === record.seq && JSON.stringify(read()) === frozen
        && ("action" in choice ? pending.kind === "needs_decision" && pending.actions.includes(choice.action)
          : pending.kind === "lost_run" && view.state.run_id === record.run && pending.actions[0] === "resolve_run");
      const terminate = "action" in choice ? choice.action === "terminate" : choice.terminate;
      if (button === action) {
        preview.append(element("p", identity(record)), element("strong", describe(params)));
        action.textContent = "state" in choice ? t("确认", "Confirm · ") + describe(params)
          : choice.action === "redirect" ? t("转至 ", "Go to ") + (choice.args.node_id ?? choice.args.edge_id)
          : record.operation;
      }
      button.hidden = button.disabled = false;
      const send = async () => {
        if (form.disabled || button.disabled || active !== panel || revision !== editId || (terminate && !dialog.open)) return;
        if (!current()) {
          invalidate();
          preview.append(element("p", t("条件已变化，请重新核对。", "Conditions changed. Review the action again."), "control-warning"));
          return;
        }
        button.disabled = true;
        if ("verifyModel" in editor && "action" in choice && choice.action === "amend" && choice.args.model) {
          const verified = await editor.verifyModel(current);
          if (active !== panel || revision !== editId || form.disabled) return;
          if (!verified || !current()) {
            invalidate();
            preview.append(element("p", t("模型、权限或决策条件已变化，或目录不可用。请重新选择并核对。",
              "Model, permissions or decision changed, or catalog unavailable. Choose and review again."), "control-warning"));
            return;
          }
        }
        dialog.close();
        void submit(panel, record, params, current).finally(() => {
          if (active === panel) invalidate();
        });
        feedback.focus();
      };
      button.onclick = event => {
        if (event.detail > 1 || form.disabled || button.disabled || active !== panel || revision !== editId) return;
        if (!terminate) return void send();
        if (!current()) return invalidate();
        const back = element("button", t("返回修改", "Back to editing"));
        const confirm = element("button", t("确认", "Confirm · ") + record.operation, "danger");
        back.autofocus = true;
        back.onclick = () => dialog.close();
        confirm.onclick = e => { if (e.detail <= 1 && dialog.contains(confirm)) void send(); };
        dialog.setAttribute("aria-label", record.operation);
        dialog.replaceChildren(element("p", identity(record)), element("strong", describe(params)),
          element("p", t("将永久终止整个工作流实例，放弃后续决策和运行。此操作无法撤销。",
            "This permanently ends the entire workflow instance and discards future decisions and runs. This cannot be undone."), "control-warning"), back, confirm);
        dialog.showModal();
      };
    };
    invalidate();
    form.oninput = form.onchange = invalidate;
  }

  function update(view: WorkflowSnapshot | undefined, refresh: () => void) {
    shortcuts.replaceChildren();
    dialog.close();
    dialog.replaceChildren();
    const { connection } = session;
    const panel = view && connection.status === "connected" ? { view, refresh, ack: connection.negotiated } : undefined;
    active = panel && authorized(panel) ? panel : undefined;
    if (!active) {
      form.oninput = form.onchange = null;
      form.replaceChildren();
      form.hidden = true;
    } else edit(active);
    status(active);
  }
  return { element: section, shortcuts, update, updateReceipt };
}
