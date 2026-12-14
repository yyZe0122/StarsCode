import { workflow_decide, workflow_resolve_run } from "./bridge";
import type { ThreadSession } from "./session";
import { element, modelHint } from "./turn";
import type { BridgeError, Negotiated, WorkflowDecideParams, WorkflowResolveRunParams } from "./types";
import { decisionEditor, decisionLabels } from "./workflow-decision";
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
    const state = params.state === "failed" ? "失败" : "取消";
    return "裁决为" + state + (params.terminate ? "并终止实例" : "，进入新决策");
  }
  if (params.action === "continue") return "继续";
  if (params.action === "terminate") return "终止实例";
  if (params.action === "redirect") {
    const a = params.args;
    return a.node_id ? "重定向到节点 " + a.node_id : `重定向到返工边 ${a.edge_id} · 审阅 #${a.review_seq}`;
  }
  const a = params.args;
  const changes: string[] = [];
  if (a.max_total_attempts) changes.push("总尝试上限 " + a.max_total_attempts);
  for (const [id, n] of Object.entries(a.max_retries ?? {})) changes.push(`${id} 重试上限 ${n}`);
  for (const [id, n] of Object.entries(a.max_reworks ?? {})) changes.push(`${id} 返工上限 ${n}`);
  if (a.node_id) changes.push("目标节点 " + a.node_id);
  if (a.model) changes.push("模型 " + a.model);
  if (a.input) changes.push(`使用上方输入（${new TextEncoder().encode(a.input).length} 字节）`);
  return "改参后继续\n" + changes.join("\n");
}

function identity(r: Receipt) {
  return [r.workspace, "树 " + r.tree, "原轮 " + r.run, "待项 " + r.pending, "图版本 #" + r.seq].join("\n");
}

function message(r: Receipt) {
  if (r.status === "sending") return "正在等待回执，请勿重复提交。";
  if (r.status === "accepted") return "已收到成功回执，以最新执行图为准。";
  if (r.status === "unknown") return "结果未知。请核实原项目进度或其他端的结果。待项消失不能证明本窗口提交成功。";
  if (r.status === "conflict") return "决策冲突。请重新核实待项、额度和可执行的下一步。";
  return r.error?.code === "write_not_submitted" ? "未提交。请核对连接、目标及参数后重试。"
    : modelHint(r.error?.code) || "Core 拒绝了本次操作。";
}

export function createWorkflowControls(session: ThreadSession) {
  const section = element("section", "", "workflow-controls");
  section.hidden = true;
  const feedback = element("div");
  feedback.setAttribute("role", "status");
  feedback.tabIndex = -1;
  const form = element("fieldset");
  section.append(feedback, form);
  // Tree IDs are stable across path aliases and Core restarts.
  const receipts = new Map<string, Receipt>();
  let active: Panel | undefined;

  function authorized({ view, ack }: Panel) {
    const { connection, workspace, selectedTree } = session;
    return connection.status === "connected" && connection.negotiated === ack && ack.instance_id === view.instance_id
      && ack.major === 1 && ack.minor === 7 && ack.capabilities.includes("workflows_view")
      && ack.capabilities.includes("workflows_control") && view.workspace === workspace && view.tree_id === selectedTree
      && !session.deleteBlocked && !session.isRemoved(selectedTree);
  }

  function status(panel?: Panel) {
    const stored = receipts.get(session.selectedTree);
    const record = panel || stored?.workspace === session.workspace ? stored : undefined;
    section.hidden = !panel && !record;
    feedback.replaceChildren();
    feedback.hidden = !record;
    form.disabled = !panel;
    if (!record) return;
    const unknown = record.status === "unknown";
    feedback.className = record.status === "accepted" ? "control-success" : "control-warning";
    feedback.append(element("strong", record.operation + " · 图版本 #" + record.seq), element("p", message(record)));
    if (record.error) {
      feedback.append(element("code", record.error.code));
      if (record.error.request_id) feedback.append(element("code", "请求 ID " + record.error.request_id));
    }
    if (unknown) feedback.append(element("p", identity(record)));
    // A local receipt remains readable without a live graph. Only a verified
    // panel can offer actions or let the user unlock an unknown submission.
    if (!panel) return;
    const { view } = panel;
    const stale = record.stale?.deref() === view;
    form.disabled = record.status === "sending" || unknown || (record.status === "conflict" && stale)
      || (record.status === "accepted" && record.pending === view.pending?.pending_id);
    if (unknown || (form.disabled && record.status !== "sending")) {
      const verify = element("button", unknown && !stale ? "已核实原请求，解除锁定" : "重新核实进度");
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
    const editor = pending.kind === "needs_decision" ? decisionEditor(view, pending, native) : resolutionEditor(view);
    const check = element("button", "核对操作");
    const preview = element("div", "", "control-preview");
    preview.setAttribute("role", "status");
    form.append(editor.body, check, preview);
    let editId = 0;
    function invalidate() {
      editId++;
      preview.replaceChildren();
      check.hidden = false;
    }
    form.oninput = form.onchange = invalidate;
    check.onclick = () => {
      if (active !== panel || !authorized(panel) || form.disabled) return;
      invalidate();
      const choice = editor.read();
      if (typeof choice === "string") {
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
        operation: "action" in choice ? decisionLabels[choice.action]
          : choice.terminate ? "裁决并终止实例" : "裁决原轮",
      };
      const current = () => active === panel && authorized(panel) && generation === session.generation && editId === revision
        && view.workspace === workspace && view.tree_id === tree_id && view.pending === pending
        && pending.run_id === record.run && pending.pending_id === record.pending
        && view.state_seq === record.seq && JSON.stringify(editor.read()) === frozen
        && ("action" in choice ? pending.kind === "needs_decision" && pending.actions.includes(choice.action)
          : pending.kind === "lost_run" && view.state.run_id === record.run && pending.actions[0] === "resolve_run");
      const back = element("button", "返回修改");
      const terminate = "action" in choice ? choice.action === "terminate" : choice.terminate;
      const confirm = element("button", "确认" + record.operation, terminate ? "control-danger" : "primary");
      check.hidden = true;
      preview.append(element("p", identity(record)), element("p", describe(params)), back, confirm);
      back.onclick = () => {
        invalidate();
        check.focus();
      };
      confirm.onclick = () => {
        if (form.disabled || active !== panel) return;
        if (!current()) {
          invalidate();
          preview.append(element("p", "条件已变化，请重新核对。", "control-warning"));
          return;
        }
        confirm.disabled = true;
        void submit(panel, record, params, current).finally(() => {
          if (active === panel) invalidate();
        });
        feedback.focus();
      };
      back.focus();
    };
  }

  function update(view: WorkflowSnapshot | undefined, refresh: () => void) {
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
  return { element: section, update };
}
