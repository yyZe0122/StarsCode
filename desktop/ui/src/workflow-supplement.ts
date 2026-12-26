import { checkRunReceipt, workflow_supplement, type RunReceipt } from "./bridge";
import { t } from "./i18n";
import type { ThreadSession } from "./session";
import { validSupplementInput } from "./shared-wire";
import { element } from "./turn";
import type { BridgeError } from "./types";
import type { UpdateBlocker } from "./update-target";
import type { WorkflowSnapshot } from "./workflow-stream";

const title = t("补充要求", "Add requirements");
const hint = t("恒星会在当前步骤结束后处理补充要求。仍有待处理要求时，星链不能直接完成。",
  "The star handles new requirements after the current step. The chain cannot finish while any are pending.");

interface Attempt {
  seq: string;
  status: "sending" | "unknown" | "checking" | "accepted" | "rejected";
  key?: RunReceipt;
  code?: string;
  checked?: boolean;
}
interface Draft { workspace: string; input: string; attempt?: Attempt }

function locked(a?: Attempt) {
  return a?.status === "sending" || a?.status === "unknown" || a?.status === "checking";
}

function message(a: Attempt) {
  switch (a.status) {
    case "sending": return t("正在等待回执…", "Waiting for the receipt…");
    case "checking": return t("正在核对原请求…", "Checking the original receipt…");
    case "accepted": return t("已提交。处理进度以执行图为准。", "Submitted. Check the graph for progress.");
    case "unknown": return [t("结果未知。请核对原请求和「用户要求」，切勿重复提交。",
      "Outcome unknown. Check the original request and Requests before submitting again."),
      t("图版本 #", "Graph version #") + a.seq + " · " + t("请求 ", "Request ") + a.key!.request_id].join("\n");
    case "rejected": return a.code === "write_not_submitted"
      ? t("未提交，草稿已保留。", "Not submitted. Your draft is still here.")
      : a.code === "workflow_decision_conflict" ? t("进度已变化，请核对后再提交。", "Progress changed. Review it before submitting again.")
      : t("补充要求被拒绝", "Request declined") + " · " + a.code;
  }
}

export function createWorkflowSupplement(session: ThreadSession, available: () => boolean) {
  const trigger = document.getElementById("workflow-supplement") as HTMLButtonElement;
  // Only the live graph can authorize a write. Keep each original ticket
  // outside the drawer and its subscription, across reopens and reconnects.
  const drafts = new Map<string, Draft>();
  let graph: WorkflowSnapshot | undefined;
  let retired = "";
  let refresh: () => void;
  let render: (() => void) | undefined;
  let epoch = 0;

  function currentGraph() {
    const { connection, workspace, selectedTree } = session;
    return session.workflowTree && graph && graph.tree_id === selectedTree && graph.workspace === workspace
      && connection.status === "connected" && connection.negotiated.instance_id === graph.instance_id
      && session.allows("workflow_supplement") ? graph : undefined;
  }

  function writable(view?: WorkflowSnapshot) {
    return !!view?.state.can_supplement && view.tree_id !== retired && !view.state.complete_requested && !view.state.completed
      && !view.state.terminated && view.pending?.kind !== "lost_run" && !session.worktreeCleaned
      && !session.root?.archived_at && available();
  }

  function update() {
    const view = currentGraph();
    const draft = drafts.get(session.selectedTree);
    const count = view?.state.pending_requirements;
    trigger.hidden = !session.workflowTree || !writable(view) && !count && !draft?.input && !locked(draft?.attempt);
    const label = [title, count && (t("待处理 ", "Pending ") + count),
      locked(draft?.attempt) && (draft?.attempt?.status === "sending" ? t("提交中", "Sending") : t("待核对", "Verify"))].filter(Boolean).join(" · ");
    if (trigger.textContent !== label) trigger.textContent = label;
    trigger.dataset.receipt = draft?.attempt?.status ?? "";
    trigger.disabled = !available() || !view;
    trigger.title = hint;
    render?.();
  }

  function mount() {
    const { workspace, selectedTree: tree } = session;
    const draft = drafts.get(tree) ?? { workspace, input: "" };
    const panel = element("details");
    panel.id = "notebook-supplement";
    const summary = element("summary");
    const info = element("p", hint, "notebook-note");
    const input = element("textarea");
    input.setAttribute("aria-label", title);
    input.autocomplete = "off";
    input.rows = 3;
    const status = element("p", "", "notebook-note");
    status.setAttribute("role", "status");
    const send = element("button", t("提交要求", "Submit requirements"), "primary");
    const check = element("button", t("核对原回执", "Check original receipt"), "quiet");
    const unlock = element("button", t("已核对这笔请求，解除锁定", "I verified this request · Unlock"), "quiet");
    const discard = element("button", t("清空草稿", "Clear draft"), "quiet");
    const actions = element("div", "", "line");
    actions.append(check, unlock, send, discard);
    panel.append(summary, info, input, actions, status);

    function current() {
      return render === draw && session.workflowTree && session.selectedTree === tree && session.workspace === workspace
        && (draft.workspace === workspace || session.directoryKey(draft.workspace) === session.directoryKey(workspace));
    }

    function draw() {
      const view = currentGraph();
      const a = draft.attempt;
      const blocked = locked(a);
      panel.hidden = !current() || trigger.hidden;
      if (panel.hidden) return;
      if (summary.textContent !== trigger.textContent) summary.textContent = trigger.textContent;
      if (input.value !== draft.input) input.value = draft.input;
      input.disabled = blocked || !writable(view);
      const valid = validSupplementInput(draft.input);
      send.disabled = input.disabled || !valid;
      send.hidden = blocked;
      discard.hidden = blocked || !input.disabled || !draft.input;
      check.hidden = a?.status !== "unknown";
      check.disabled = !view || !session.allows("get_command_receipt");
      unlock.hidden = a?.status !== "unknown" || !a.checked;
      unlock.disabled = !view;
      const invalid = !!draft.input && !valid;
      status.dataset.receipt = a?.status ?? "";
      const busy = !!view && (a?.status === "sending" || a?.status === "checking");
      status.classList.toggle("sc-busy", busy);
      status.setAttribute("aria-busy", String(busy));
      status.classList.toggle("warning", invalid || a?.status === "unknown" || a?.status === "rejected");
      const text = a ? message(a) : invalid ? t("请输入有效文字，最多 128 KiB。", "Enter valid text up to 128 KiB.")
        : input.disabled ? t("当前无法补充要求。", "Requirements cannot be added right now.") : "";
      if (status.textContent !== text) status.textContent = text;
    }

    input.oninput = () => {
      if (!current() || input.disabled) return;
      draft.input = input.value;
      delete draft.attempt;
      if (draft.input) drafts.set(tree, draft);
      else drafts.delete(tree);
      update();
    };
    discard.onclick = () => {
      if (!current() || discard.hidden || locked(draft.attempt)) return;
      draft.input = input.value = "";
      delete draft.attempt;
      drafts.delete(tree);
      update();
    };
    send.onclick = async event => {
      const view = currentGraph();
      const { connection } = session;
      if (!current() || !panel.open || send.disabled || event.detail > 1 || !view || !writable(view)
        || connection.status !== "connected" || locked(draft.attempt) || !validSupplementInput(draft.input)) return;
      const params = { workspace, tree_id: tree, expected_state_seq: view.state_seq, input: draft.input };
      const a: Attempt = { seq: view.state_seq, status: "sending" };
      draft.attempt = a;
      const started = epoch;
      const selected = session.selectionGuard();
      const live = () => started === epoch && current() && panel.open && selected() && draft.attempt === a;
      update();
      try {
        await workflow_supplement({ ack: connection.negotiated, params,
          current: () => live() && view === currentGraph() && writable(view) && params.input === input.value,
          remember: key => { a.key = { ...key, method: "workflow_supplement" }; },
        });
        a.status = live() ? "accepted" : "unknown";
        if (a.status === "accepted") draft.input = "";
      } catch (error) {
        a.code = (error as BridgeError).code;
        a.status = a.key && (!live() || a.code === "run_unresolved") ? "unknown" : "rejected";
      }
      update();
      if (live() && currentGraph() === view && (a.status === "accepted" || a.code === "workflow_decision_conflict")) refresh();
    };
    check.onclick = async () => {
      const a = draft.attempt;
      if (!current() || !a?.key || a.status !== "unknown" || check.disabled) return;
      const started = epoch;
      a.status = "checking";
      update();
      const outcome = await checkRunReceipt(a.key);
      a.status = "unknown";
      if (current() && started === epoch && panel.open) {
        a.checked = true;
        if (outcome === "accepted") {
          a.status = "accepted";
          draft.input = "";
          refresh();
        } else if (outcome) {
          a.status = "rejected";
          a.code = outcome;
        }
      }
      update();
    };
    unlock.onclick = () => {
      const a = draft.attempt;
      if (!current() || !currentGraph() || a?.status !== "unknown" || !a.checked) return;
      delete draft.attempt;
      update();
    };
    render = draw;
    update();
    return {
      element: panel,
      focus() {
        panel.open = true;
        (input.disabled ? check.hidden ? summary : check : input).focus();
      },
      close() { render = undefined; input.value = ""; },
    };
  }

  function progress(view: WorkflowSnapshot | undefined, reload: () => void) {
    if (!view && graph) ++epoch;
    if (retired !== session.selectedTree) retired = "";
    graph = view;
    refresh = reload;
    update();
  }

  function workflowFinished(tree: string) {
    // A terminal summary can arrive before the last graph delta. Preserve
    // the text for copying or explicit discard, and any original receipt.
    if (session.selectedTree === tree) retired = tree;
    update();
  }

  function updateBlockers(): UpdateBlocker[] {
    const blocks: UpdateBlocker[] = [];
    for (const [tree, draft] of drafts) {
      if (session.isRemoved(tree) && !locked(draft.attempt)) {
        drafts.delete(tree);
        continue;
      }
      if (!draft.input && !locked(draft.attempt)) continue;
      blocks.push({ location: draft.workspace + " · " + tree, target: { kind: "progress", workspace: draft.workspace, tree },
        reason: locked(draft.attempt) ? t("请在「补充要求」核对原请求。", "Verify the original request under Add requirements.")
          : t("请先处理「补充要求」中的草稿。", "Review the draft under Add requirements.") });
    }
    return blocks;
  }
  return { trigger, mount, progress, update, workflowFinished, updateBlockers };
}
