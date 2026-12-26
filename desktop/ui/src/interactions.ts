import { videoMime, supportsMethod } from "./protocol-helpers";
import { checkpointDiff } from "./rewind";
import type { WorkflowNodeState } from "./types";
import { checkpointCall, answer_approval, answer_question, checkRunReceipt, get_interaction, type RunReceipt } from "./bridge";
import { t, locale } from "./i18n";
import { taskLabel } from "./task-labels";
import { gateMedia } from "./media-gate";
import type { createInspector } from "./inspector";
import { iconButton, starIcon } from "./star-icons";
import { submitOnEnter } from "./submit-key";

import type { MediaViewer } from "./media-view";
import type { WorkflowSnapshot } from "./workflow-stream";
import type { ThreadSession } from "./session";
import type { ApprovalDecision, BridgeError, InteractionDetail, InteractionQuestion, Pending, QuestionAnswer, RootView, Sequence } from "./types";
import "./interactions.css";

type Question = Extract<InteractionDetail, { kind: "question" }>;
type Answer = { decision: ApprovalDecision } | { answer: string } | { answers: QuestionAnswer[] };
interface PageDraft {
  key: string;
  text: string;
  selected: number[];
}
interface ItemState {
  tree: string;
  workspace: string;
  draft?: { lineage: string; index: number; pages: PageDraft[] };
  feedback?: { workspace: string; owner: string; gate: string; approval: string; text: string };
  reading?: boolean;
  write?: "sending" | "unknown";
  receipt?: RunReceipt;
  note?: HTMLElement;
  retired?: boolean;
}

function element<K extends keyof HTMLElementTagNameMap>(tag: K, text = "", className = "") {
  const node = document.createElement(tag);
  if (node instanceof HTMLButtonElement) node.type = "button";
  node.textContent = text;
  node.className = className;
  return node;
}

function describe(error: unknown) {
  const { code, request_id } = (error ?? {}) as BridgeError;
  if (!code) return t("待处理项核实失败。", "Could not verify the pending item.");
  return [code, request_id && t(`请求 ID ${request_id}`, `Request ID ${request_id}`)].filter(Boolean).join(" · ");
}

function sameItem(a: Pending, b: Pending) {
  return a.kind === b.kind && a.id === b.id && a.task_id === b.task_id;
}

function matches(root: RootView, item: Pending, detail: InteractionDetail, known: ReadonlyMap<string, Sequence>) {
  if (!sameItem(item, detail) || root.tree_id !== detail.tree_id || root.run_id !== detail.run_id
    || detail.lineage[0]?.task_id !== root.tree_id || detail.lineage[0].admission_seq !== root.start_seq
    || !/^[1-9]\d*$/.test(item.id) || BigInt(item.id) > BigInt(root.head_seq)) return false;

  let parent = "";
  let previous = 0n;
  for (const { task_id, admission_seq } of detail.lineage) {
    const node = root.tree_state.find((task) => task.task_id === task_id);
    if (node?.parent_task_id !== parent || typeof admission_seq !== "string" || !/^[1-9]\d*$/.test(admission_seq)
      || BigInt(admission_seq) <= previous || BigInt(admission_seq) >= BigInt(item.id)) return false;
    // A known admission also excludes that sequence from every other task.
    for (const [task, seq] of known) {
      if ((task === task_id) !== (seq === admission_seq)) return false;
    }
    parent = task_id;
    previous = BigInt(admission_seq);
  }
  return parent === item.task_id;
}

function effects(bits: number) {
  const labels = [t("写入文件", "Write files"), t("执行命令", "Run commands"),
    t("调用 MCP", "Call MCP tools"), t("分派子任务", "Delegate subtasks")].filter((_, i) => bits & (1 << i));
  if (bits & ~15) labels.push(t("未知影响 ", "Unknown effects ") + "0x" + (bits & ~15).toString(16));
  return labels.join(t("、", ", ")) || t("无", "None");
}

interface QuestionForm {
  index: number;
  total: number;
  select(index: number): void;
  choices: HTMLInputElement[];
  review: HTMLButtonElement;
  recap: HTMLDivElement;
}

interface Card {
  item: Pending;
  key: string;
  state: ItemState;
  row: HTMLLIElement;
  body: HTMLDivElement;
  path: HTMLDivElement;
  content: HTMLFieldSetElement;
  actions: HTMLFieldSetElement;
  status: HTMLParagraphElement;
  retry: HTMLButtonElement;
  pictures: HTMLDivElement;
  form?: QuestionForm;
  gate?: { owner: string; body: HTMLElement; feedback: HTMLTextAreaElement };
  detail?: InteractionDetail;
  query?: object;
  error?: string;
}

function interactionLabel({ kind, id }: Pending) {
  return (kind === "approval" ? t("审批 #", "Approval #") : t("提问 #", "Question #")) + id;
}

function showPath(card: Card, detail: InteractionDetail) {
  const trail = element("p");
  for (const { task_id, admission_seq } of detail.lineage) {
    if (trail.childElementCount) trail.append(" → ");
    trail.append(taskLabel(detail.tree_id, task_id, admission_seq) + " · ", element("code", task_id));
  }
  card.path.append(element("strong", t("任务路径与执行记录", "Task path and executions")),
    element("p", t("轮次 ID ", "Turn ID ") + detail.run_id + " · " + interactionLabel(detail)), trail);
  if (detail.kind === "approval") card.path.append(element("p", t("权限位 ", "Permission bits ") + detail.effects));
}

function choice(text: string, index: number, page: InteractionQuestion, checked: boolean) {
  const row = element("div", "", "interaction-choice");
  const label = element("label");
  const input = element("input");
  input.type = page.multiple ? "checkbox" : "radio";
  input.name = "question-" + page.key;
  input.checked = checked;
  const description = page.descriptions?.[index];
  const number = element("kbd", String(index + 1), "interaction-number");
  number.setAttribute("aria-hidden", "true");
  if (index < 9) input.setAttribute("aria-keyshortcuts", String(index + 1));
  else number.hidden = true;
  const caption = element("span", text, "interaction-caption");
  if (description) caption.append(element("span", " " + description, "interaction-description"));
  label.title = caption.textContent!;
  label.append(input, caption, number);
  const toggle = iconButton(element("button", "", "quiet icon"), "chevron", t("展开选项", "Expand option"));
  toggle.hidden = true;
  toggle.setAttribute("aria-expanded", "false");
  toggle.onclick = () => {
    const open = !row.classList.contains("expanded");
    row.classList.toggle("expanded", open);
    toggle.setAttribute("aria-expanded", String(open));
    toggle.title = open ? t("收起选项", "Collapse option") : t("展开选项", "Expand option");
    toggle.setAttribute("aria-label", toggle.title);
  };
  row.append(label, toggle);
  // Measure against the full collapsed width, including space the toggle
  // would give back. Watch the row so showing the button can't resize it.
  new ResizeObserver(() => {
    if (!caption.clientWidth || row.classList.contains("expanded")) return;
    toggle.hidden = !/[\r\n]/.test(label.title) && caption.scrollWidth <= caption.clientWidth + toggle.offsetWidth;
  }).observe(row);
  return { row, input };
}

export function createInteractions(session: ThreadSession, viewer: MediaViewer, inspector: ReturnType<typeof createInspector>) {
  const panel = document.getElementById("pending-view")!;
  const banner = document.getElementById("pending")!;
  const trigger = document.querySelector<HTMLButtonElement>("#inspect-pending")!;
  const count = document.querySelector("#pending-count")!;
  const summary = document.getElementById("pending-summary")!;
  const hint = document.getElementById("pending-reason")!;
  const items = document.querySelector<HTMLElement>("#items")!;
  const receipts = document.querySelector<HTMLElement>("#interaction-receipts")!;
  const output = document.querySelector<HTMLElement>("#output-scroll")!;
  const cards = new Map<string, Card>();
  // Only user choices and request locks survive a view change. Identity uses
  // the Core-verified tree, so workspace aliases cannot bypass a lock.
  const states = new Map<string, ItemState>();
  const feedbackUnavailable = t("返工意见仍在本窗口。请确认有工作流权限并重新核实群星进度，看到原意见后再拒绝。",
    "Your feedback is still in this window. Check workflow access and recheck Stars progress. Deny only after the original feedback is visible.");
  const learned = new Map<string, Sequence>();
  const reminders = new Map<HTMLElement, { tree: string; workspace: string }>();
  let generation = -1;
  let instance = "";
  let workspaceAtLoad = "";
  let run: string | undefined;
  let pending: Pending[] | undefined;
  let readOnly = "";
  let workflow: WorkflowSnapshot | undefined;
  let connectionAtLoad = session.connection;

  const foldedRuns = new Map<string, string>();
  let gateOrigin: HTMLElement | undefined;
  let active: Card | undefined;
  let selectedKey: string | undefined;
  let blockClicksUntil = 0;

  const title = element("strong");
  const symbol = element("span", "", "interaction-symbol");
  const source = element("span");
  const badge = element("span", "", "interaction-badge");
  badge.setAttribute("role", "status");
  summary.append(symbol, title, source);
  const categories = element("div", "", "interaction-categories");
  const questions = element("button", "", "quiet");
  const approvals = element("button", "", "quiet");
  categories.append(questions, approvals);
  const pager = element("div", "", "interaction-pager");
  const previous = iconButton(element("button", "", "quiet icon"), "chevron", t("上一项", "Previous item"));
  const position = element("span");
  const next = iconButton(element("button", "", "quiet icon"), "chevron", t("下一项", "Next item"));
  position.setAttribute("aria-live", "polite");
  pager.append(previous, position, next);
  const more = iconButton(element("button", "", "quiet icon"), "info", t("详情", "Details"));
  const progressLabel = element("span", "", "question-progress");
  const progressGroup = element("span", t("组内题号", "Question"), "question-position");
  progressGroup.setAttribute("aria-live", "polite");
  progressGroup.append(progressLabel);
  const fold = iconButton(document.querySelector<HTMLButtonElement>("#collapse-pending")!, "chevron", t("收起", "Collapse"));
  const close = iconButton(element("button", "", "quiet icon"), "close", t("关闭卡片，保留草稿", "Close card and keep draft"));
  for (const part of [badge, categories, pager, progressGroup, more]) fold.before(part);
  fold.after(close);

  function pages(kind: Pending["kind"]) {
    return Array.from(cards.values()).filter(card => card.item.kind === kind);
  }

  function select(card: Card) {
    if (!current(card)) return;
    if (active !== card) blockClicksUntil = performance.now() + 240;
    active = card;
    card.path.hidden = true;
    if (card.form) {
      card.form.recap.hidden = true;
      card.form.review.setAttribute("aria-expanded", "false");
    }
    render();
    card.body.scrollTop = 0;
    panel.focus({ preventScroll: true });
    viewer.update();
  }

  function step(delta: number) {
    if (!active) return;
    const list = pages(active.item.kind);
    const target = list[list.indexOf(active) + delta];
    if (target) select(target);
  }

  // Navigate requests, never the individual questions or answer controls.
  function pendingTarget(first = false) {
    if (!active || readOnlyReason() || !current(active)) return;
    const list = [...pages("question"), ...pages("approval")];
    const index = first ? 0 : list.indexOf(active) + Number(visible(active));
    const card = list[index] ?? list[0];
    return { key: card.key, wrap: index === list.length, open() {
      if (readOnlyReason() || !current(card)) return;
      if (panel.hidden) trigger.click(); // Also closes an obscuring floating drawer.
      select(card);
    } };
  }

  previous.onclick = () => step(-1);
  next.onclick = () => step(1);
  questions.onclick = () => { if (active?.item.kind !== "question") select(pages("question")[0]); };
  approvals.onclick = () => { if (active?.item.kind !== "approval") select(pages("approval")[0]); };
  more.onclick = () => {
    if (!active?.detail) return;
    active.path.hidden = !active.path.hidden;
    more.setAttribute("aria-expanded", String(!active.path.hidden));
    active.body.scrollTop = 0;
  };

  function visibility() {
    inspector.setPending(!cards.size ? "empty" : foldedRuns.get(session.selectedTree) === run ? "folded" : "open");
  }
  function collapse() {
    foldedRuns.set(session.selectedTree, run!);
    visibility();
    viewer.update();
    const origin = gateOrigin?.getClientRects().length ? gateOrigin : trigger;
    gateOrigin = undefined;
    origin.focus({ preventScroll: true });
  }
  trigger.onclick = () => {
    if (!panel.hidden) return collapse();
    foldedRuns.delete(session.selectedTree);
    visibility();
    panel.focus({ preventScroll: true });
  };
  fold.onclick = close.onclick = collapse;

  // The global button guard doesn't cover labels or a different control
  // newly exposed under the pointer after a page change.
  panel.addEventListener("click", event => {
    const target = event.target as Element;
    if (!target.closest("button, .interaction-choice")) return;
    if (event.detail > 1 || event.detail > 0 && items.contains(target) && performance.now() < blockClicksUntil) {
      event.preventDefault();
      event.stopPropagation();
    }
  }, true);

  panel.onkeydown = event => {
    if (event.defaultPrevented || !active || panel.hidden) return;
    const { key } = event;
    const target = event.target as HTMLElement;
    const editing = target.matches('textarea, input[type="text"]');
    if (event.isComposing || event.keyCode === 229 || event.repeat) {
      if (key === "Escape" || key === "Enter" && (!editing || event.ctrlKey)
        || !editing && (key.startsWith("Arrow") || key === " ")) event.preventDefault();
      return;
    }
    const { form, detail } = active;
    if (key === "Escape") {
      event.preventDefault();
      const expanded = active.body.querySelector<HTMLButtonElement>(".interaction-choice.expanded button");
      if (!active.path.hidden) {
        more.click();
        more.focus();
      } else if (form && !form.recap.hidden && !active.actions.disabled) {
        form.review.click();
        form.review.focus();
      } else if (expanded && !active.content.disabled) {
        expanded.click();
        expanded.focus();
      } else collapse();
      return;
    }
    if (editing) return;
    if (event.ctrlKey || event.altKey || event.metaKey || event.shiftKey) {
      if (key === "Enter" || key === " " || key.startsWith("Arrow") && target.matches("input")) event.preventDefault();
      return;
    }
    if (key === "ArrowLeft" || key === "ArrowRight") {
      event.preventDefault();
      const delta = key === "ArrowLeft" ? -1 : 1;
      if (form && form.total > 1) form.select(form.index + delta);
      else step(delta);
      return;
    }
    // Buttons, including both approval decisions, require native activation.
    if (!form || detail?.kind !== "question" || active.content.disabled) return;
    const { choices } = form;
    const index = choices.findIndex(input => input === target);
    if (/^[1-9]$/.test(key)) {
      event.preventDefault();
      const input = choices[Number(key) - 1];
      if (input) {
        input.focus();
        input.click();
      }
    } else if (choices.length && (key === "ArrowUp" || key === "ArrowDown")) {
      event.preventDefault();
      const delta = key === "ArrowUp" ? -1 : 1;
      const start = index < 0 && delta < 0 ? 0 : index;
      choices[(start + delta + choices.length) % choices.length].focus();
    } else if (key === "Enter" && !target.matches("button")) {
      event.preventDefault();
      if (index >= 0) choices[index].click();
    }
  };

  function clearImages(card: Card) {
    if (!card.pictures.isConnected) return;
    card.pictures.remove();
    card.pictures.replaceChildren();
    viewer.update();
  }

  function syncImages(card: Card) {
    const { detail, pictures } = card;
    const { connection } = session;
    if (!detail || detail.kind !== "approval" || !current(card) || readOnlyReason()
      || connection.status !== "connected" || connection !== connectionAtLoad || card.state.write) return;
    const ack = connection.negotiated;
    const media = valid(card, detail) && gateMedia(detail, session.workspace, ack, workflow);
    if (!media) {
      invalidate(card, t("待审版本与本次执行或执行图不符，请重新核实。",
        "This version does not match this execution or workflow. Check again."));
      return;
    }
    if (!media.length) return;
    for (const { ref, label, generated } of media) {
      pictures.append(viewer.row(ref, label, generated, ack));
    }
    if (!workflow && media.some(item => !videoMime(item.ref.mime))
        && ack.capabilities.includes("workflows") && supportsMethod(ack, "media_export")) {
      pictures.append(element("p", t("可打开群星进度核对来源。只有已核实的行星生成图可另存。",
        "Check the source in workflow progress. Only verified images generated by a planet can be saved.")));
    }
    card.content.append(pictures);
  }

  function progress(view: WorkflowSnapshot | undefined) {
    if (view === workflow) return;
    if (view && (view.workspace !== session.workspace || view.tree_id !== session.selectedTree
      || view.instance_id !== instance || !session.supports("workflows"))) return;
    const previous = workflow;
    const sameTree = view && previous && view.workspace === previous.workspace
      && view.tree_id === previous.tree_id && view.instance_id === previous.instance_id;
    if (sameTree && BigInt(view.state_seq) < BigInt(previous.state_seq)) return;
    workflow = view;
    if (!view) gateOrigin = undefined;
    const old = previous?.state.in_flight && previous.nodes.get(previous.state.in_flight);
    const next = view?.state.in_flight && view.nodes.get(view.state.in_flight);
    // The graph may retire a gate before the ordinary tree event arrives.
    const retired = sameTree && old && old.status === "waiting"
      && (!next || next.status !== "waiting" || view.pending || next.interaction_id !== old.interaction_id);
    // After a detour there may be no previous graph or root card. Only a
    // verified graph that covers this approval can retire its hidden draft.
    if (view) for (const [key, state] of states) {
      const saved = state.feedback;
      if (!saved || state.tree !== view.tree_id || session.directoryKey(saved.workspace) !== session.directoryKey(view.workspace)
        || BigInt(view.state_seq) < BigInt(saved.approval)
        || next && next.status === "waiting" && !view.pending && next.interaction_id === saved.approval) continue;
      const card = cards.get(key);
      if (card) expire(card);
      else retire(state);
    }
    for (const card of cards.values()) {
      if (retired && card.item.kind === "approval" && run === old.run_id
        && card.item.task_id === old.task_id && card.item.id === old.interaction_id) expire(card);
      else {
        clearImages(card);
        syncImages(card);
      }
    }
    render();
  }

  function current(card: Card) {
    const { root, connection } = session;
    // The bridge can settle a write during a disconnect. Keep its original
    // card locked even then. Reading details and sending also require a live view.
    return generation === session.generation && session.workspace === workspaceAtLoad && (connection.status !== "connected"
      || connection.negotiated.instance_id === instance) && root?.tree_id === session.selectedTree
      && root.run_id === run && root.state === "running" && cards.get(card.key) === card
      && !card.state.retired && root.pending.some((item) => sameItem(item, card.item));
  }

  function readOnlyReason() {
    const { connection } = session;
    if (connection.status !== "connected") return t("连接已断开，待处理项只读。", "Disconnected. Pending items are read-only.");
    if (session.deleteBlocked) return t("正在核实会话删除结果，待处理项只读。", "Checking the deletion result. Pending items are read-only.");
    if (!connection.negotiated.capabilities.includes("core")) return t("本次连接不支持审批与提问，待处理项只读。",
      "This connection cannot answer questions or approve requests. Pending items are read-only.");
    return session.caughtUp ? "" : t("正在核实当前轮次，待处理项只读。", "Syncing the current turn. Pending items are read-only.");
  }

  function valid(card: Card, detail: InteractionDetail) {
    if (!matches(session.root!, card.item, detail, new Map([...learned, ...session.admission]))) return false;
    const view = workflow;
    if (!view || view.workspace !== session.workspace || view.tree_id !== detail.tree_id
      || view.instance_id !== instance || BigInt(view.state_seq) < BigInt(detail.id)) return true;
    if (view.pending?.kind === "lost_run" && view.pending.run_id === detail.run_id) return false;
    const gate = view.state.in_flight && view.nodes.get(view.state.in_flight);
    if (!gate || gate.interaction_id !== detail.id) return true;
    return detail.kind === "approval" && !view.pending && gate.status === "waiting"
      && view.state.run_id === detail.run_id && gate.run_id === detail.run_id
      && gate.task_id === detail.task_id && gate.admission_seq === detail.lineage[0].admission_seq
      && view.graph.nodes.some(n => n.node_id === gate.node_id && n.kind === "human_gate");
  }

  function humanGate(card: Card) {
    const { item, state } = card;
    const gate = workflow?.state.in_flight && workflow.nodes.get(workflow.state.in_flight);
    const human = gate && item.kind === "approval" && gate.interaction_id === item.id && gate.status === "waiting"
      && gate.task_id === item.task_id && gate.run_id === run && workflow?.tree_id === state.tree
      && workflow.workspace === session.workspace && workflow.instance_id === instance && !workflow.pending
      && workflow.state.run_id === run && gate.admission_seq === session.root?.start_seq && item.task_id === state.tree
      && workflow.graph.nodes.some(node => node.node_id === gate.node_id && node.kind === "human_gate");
    return human && BigInt(workflow!.state_seq) >= BigInt(item.id) ? gate : undefined;
  }

  function gateOwner(detail: InteractionDetail, gate: WorkflowNodeState) {
    return JSON.stringify([detail.lineage, gate.node_id, gate.inputs ?? []]);
  }

  function showGate(card: Card, detail: InteractionDetail, gate?: WorkflowNodeState) {
    const { connection, workspace } = session;
    const owner = gate && session.supports("workflows") && gateOwner(detail, gate);
    if (owner && card.gate?.owner === owner) return;
    card.gate?.body.remove();
    delete card.gate;
    if (!gate || !owner || connection.status !== "connected") return;
    const ack = connection.negotiated;
    const { tree_id, run_id, id: approval_id } = detail;
    const gate_id = gate.node_id;
    const body = element("div", "", "gate-review");
    const feedback = element("textarea");
    card.gate = { owner, body, feedback };
    card.content.append(body);
    const allowed = () => current(card) && card.detail === detail && !card.state.write && !readOnlyReason()
      && connection === session.connection && session.supports("workflows")
      && card.gate?.body === body && humanGate(card)?.node_id === gate_id;
    if (gate.inputs) {
      for (const input of gate.inputs) {
        const label = input.node_id + " · #" + input.attempt_no + " · " + input.output_port;
        const open = element("button", t("预览产物与改动 · ", "Preview artifact and diff · ") + label, "quiet");
        const section = element("div");
        body.append(open, section);
        const load = (offset: number, entry_id?: string) => checkpointCall("workflow_gate_preview", {
          ack, current: allowed, params: { workspace, tree_id, run_id, gate_id, approval_id, input, offset, entry_id },
        });
        open.onclick = async () => {
          if (!allowed()) return;
          if (section.childElementCount) {
            section.hidden = !section.hidden;
            open.setAttribute("aria-expanded", String(!section.hidden));
            return;
          }
          open.disabled = true;
          section.textContent = t("正在核实输入版本…", "Checking the input version…");
          try {
            const result = await load(0);
            if (!allowed()) return;
            section.replaceChildren();
            open.setAttribute("aria-expanded", "true");
            if (result.text !== undefined) section.append(element("pre", result.text, "gate-text"));
            const diff = element("section");
            section.append(diff);
            checkpointDiff(diff, async (offset, entry) => (await load(offset, entry)).diff, allowed, result.diff);
          } catch {
            if (allowed()) section.textContent = t("无法预览该输入，请重新核实人工门。", "Cannot preview this input. Check the gate again.");
          } finally {
            open.disabled = false;
          }
        };
      }
    }
    const label = element("label", t("返工意见（可选，仅拒绝时提交，最多 8 KiB）", "Revision feedback (optional, sent only on denial, up to 8 KiB)"));
    feedback.rows = 3;
    feedback.maxLength = 8192;
    feedback.autocomplete = "off";
    feedback.spellcheck = false;
    const { state } = card;
    const saved = state.feedback;
    if (saved && session.directoryKey(saved.workspace) === session.directoryKey(workspace)) {
      if (saved.owner === owner) feedback.value = saved.text;
      else delete state.feedback;
      if (card.status.textContent === feedbackUnavailable) card.status.textContent = "";
    }
    feedback.oninput = () => {
      if (!allowed() || !visible(card)) return;
      if (feedback.value) state.feedback = { workspace, owner, gate: gate_id, approval: approval_id, text: feedback.value };
      else delete state.feedback;
      if (card.status.textContent === feedbackUnavailable) card.status.textContent = "";
    };
    label.append(feedback);
    body.append(label);
  }

  function fields(card: Card, detail: InteractionDetail) {
    const { content, actions } = card;
    showPath(card, detail);
    content.setAttribute("aria-label", detail.kind === "approval" ? t("审批", "Approval") : t("回答问题", "Answer question"));
    if (detail.kind === "approval") {
      const impact = element("p", t("影响 · ", "Effects · ") + effects(detail.effects), "interaction-effects");
      impact.id = "approval-effects-" + detail.id;
      content.append(element("p", detail.summary, "interaction-text"), impact,
        element("p", t("允许本次将放行，拒绝将要求修改。", "Allow once to proceed or deny to request changes."), "interaction-gate"));
      const review = inspector.reviewButton();
      if (review) content.append(review);
      const deny = element("button", t("拒绝", "Deny"), "danger-outline");
      const allow = element("button", t("允许本次", "Allow once"), "success");
      const scope = element("span", t("仅授权本次请求，结果以执行记录为准。",
        "This request only. Check execution records for the outcome."), "interaction-scope");
      scope.id = "approval-scope-" + detail.id;
      allow.setAttribute("aria-describedby", impact.id + " " + scope.id);
      deny.setAttribute("aria-describedby", impact.id);
      deny.onclick = () => void submit(card, detail, { decision: "deny" });
      allow.onclick = () => void submit(card, detail, { decision: "allow" });
      actions.append(scope, deny, allow);
      return;
    }

    const { state } = card;
    const lineage = detail.lineage.map(entry => entry.task_id + "/" + entry.admission_seq).join(">");
    const pages: InteractionQuestion[] = "questions" in detail ? detail.questions : [{ ...detail, key: detail.id }];
    const saved = state.draft;
    if (!saved || saved.lineage !== lineage || saved.pages.length !== pages.length
      || pages.some((page, i) => saved.pages[i].key !== page.key)) {
      state.draft = { lineage, index: 0, pages: pages.map(({ key }) => ({ key, selected: [], text: "" })) };
    }
    questionPage(card, detail, pages, state.draft!);
  }

  function questionPage(card: Card, detail: Question, pages: InteractionQuestion[], draft: NonNullable<ItemState["draft"]>) {
    const { content, actions } = card;
    const { index } = draft;
    const page = pages[index];
    const edit = draft.pages[index];
    const total = pages.length;
    const last = index === total - 1;
    const options = page.options ?? [];
    const recap = element("div", "", "interaction-recap");
    recap.hidden = true;
    const prompt = element("p", page.question, "interaction-text");
    prompt.id = "question-" + page.key;
    if (page.multiple || page.choice_only) {
      prompt.append(element("span", page.multiple ? t("多选", "Select multiple") : t("仅限点选", "Choose one"), "question-mode"));
    }
    content.setAttribute("aria-labelledby", prompt.id);
    content.replaceChildren(recap, prompt);
    actions.replaceChildren();
    const manual = page.choice_only ? undefined : element("textarea");
    const bytes = element("p", "", "interaction-bytes");
    bytes.setAttribute("role", "status");
    const review = element("button", "", "quiet interaction-review");
    const back = element("button", t("上一步", "Back"), "quiet interaction-back");
    const primary = element("button", !last ? t("下一题", "Next") : total === 1 ? t("回复", "Reply")
      : t("回复 " + total + " 题", "Reply to " + total), "primary");
    const form: QuestionForm = { index, total, choices: [], recap, review, select: jump };
    card.form = form;

    function editable() {
      return card.form === form && card.detail === detail && visible(card) && !content.disabled
        && !actions.disabled && !card.state.write && current(card) && !readOnlyReason();
    }

    function jump(to: number) {
      if (to < 0 || to >= total || !editable()) return;
      blockClicksUntil = performance.now() + 300;
      // Removing the focused control can force layout with an empty form
      // and clamp the transcript's scroll position between question pages.
      if (card.row.contains(document.activeElement)) panel.focus({ preventScroll: true });
      draft.index = to;
      questionPage(card, detail, pages, draft);
      select(card);
    }

    // Keep labels, punctuation, whitespace and option order intact. Neither
    // descriptions nor prompt text are part of an answer.
    function textAt(i: number) {
      const question = pages[i];
      const { text, selected } = draft.pages[i];
      if (question.choice_only) return selected.length === 1 ? question.options![selected[0]] ?? "" : "";
      if (text) return text;
      return selected.map(n => question.options![n]).join(question.answer_separator ?? "; ");
    }
    function answerAt(i: number) {
      const text = textAt(i);
      return !/\p{Cs}/u.test(text) && new TextEncoder().encode(text).length <= 8192 ? text : "";
    }

    function updateActions() {
      const values = pages.map((_, i) => answerAt(i));
      review.textContent = t("已答 ", "Answered ") + values.filter(Boolean).length + "/" + total;
      review.setAttribute("aria-expanded", String(!recap.hidden));
      if (!recap.hidden) {
        recap.replaceChildren(...pages.map((item, i) => {
          const button = element("button", "", "quiet");
          button.append(element("span", (i + 1) + ". " + item.question),
            element("strong", values[i] || t("未答", "Unanswered")));
          button.onclick = () => jump(i);
          return button;
        }));
      }
      primary.disabled = total === 1 && !values[index];
      const text = textAt(index);
      const size = new TextEncoder().encode(text).length;
      const invalid = /\p{Cs}/u.test(text);
      bytes.hidden = !invalid && size < 6000;
      bytes.classList.toggle("invalid", invalid || size > 8192);
      bytes.textContent = invalid ? t("答案须为有效的 UTF-8 文本", "Use valid UTF-8 text")
        : size.toLocaleString(locale) + " / " + (8192).toLocaleString(locale) + t(" 字节", " bytes");
    }

    form.choices = options.map((text, i) => {
      const { row, input } = choice(text, i, page, edit.selected.includes(i));
      content.append(row);
      input.onclick = () => {
        if (!editable() || composing()) return;
        edit.selected = form.choices.flatMap((option, n) => option.checked ? [n] : []);
        card.status.textContent = "";
        updateActions();
        if (manual && input.checked && /^(?:其[他它]|other\b).*(?:请(?:具体)?说明|请注明|\bspecify\b)/is.test(text.trim())) {
          manual.focus();
        } else if (!page.multiple && !edit.text && answerAt(index)) {
          const next = pages.findIndex((_, n) => n > index && !answerAt(n));
          if (next >= 0) jump(next);
        }
      };
      return input;
    });
    const composing = manual ? submitOnEnter(manual, () => primary.click()) : () => false;
    if (manual) {
      manual.value = edit.text;
      manual.placeholder = options.length
        ? t("输入你自己的回答，或留空以使用选中的选项", "Type your answer, or leave blank to use your selection")
        : t("输入回答…", "Type your answer…");
      manual.setAttribute("aria-label", manual.placeholder);
      manual.autocomplete = "off";
      manual.spellcheck = false;
      manual.rows = 1;
      manual.oninput = () => {
        if (!editable()) return;
        edit.text = manual.value;
        card.status.textContent = "";
        updateActions();
      };
      actions.append(manual);
    }
    review.hidden = back.hidden = total === 1;
    back.disabled = index === 0;
    back.onclick = () => jump(index - 1);
    review.onclick = () => {
      if (!editable()) return;
      recap.hidden = !recap.hidden;
      updateActions();
      card.body.scrollTop = 0;
    };
    primary.onclick = () => {
      if (!editable() || composing()) return;
      if (!last) return jump(index + 1);
      const answers = pages.map(({ key }, i) => ({ key, answer: answerAt(i) }));
      const missing = answers.findIndex(item => !item.answer);
      if (missing >= 0) {
        jump(missing);
        card.status.textContent = t("请先填写有效的回答。", "Enter a valid answer first.");
        return;
      }
      void submit(card, detail, "questions" in detail ? { answers } : { answer: answers[0].answer });
    };
    actions.append(review, bytes, back, primary);
    updateActions();
  }

  function retire(state: ItemState) {
    state.retired = true;
    delete state.draft;
    delete state.feedback;
  }

  function expire(card: Card) {
    retire(card.state);
    if (active === card) {
      const list = pages(card.item.kind);
      const index = list.indexOf(card);
      active = list[index + 1] ?? list[index - 1];
      if (card.row.contains(document.activeElement)) panel.focus({ preventScroll: true });
      // Finishing the question queue must never expose an approval by advancing.
      if (!active && card.item.kind === "question" && pages("approval").length) {
        if (panel.contains(document.activeElement)) collapse();
        else foldedRuns.set(session.selectedTree, run!);
      }
      blockClicksUntil = performance.now() + 240;
    }
    cards.delete(card.key);
    clearImages(card);
    card.row.remove();
  }

  function hideReceipt(tree: string, workspace: string) {
    return tree !== session.selectedTree || (workspace !== session.workspace && tree !== session.root?.tree_id);
  }

  function unknown(key: string, state: ItemState, detail: InteractionDetail, workspace: string, core: string, error: BridgeError) {
    const note = element("div", "", "interaction-receipt");
    state.note = note;
    const dismiss = element("button", t("已核实，关闭提示", "Verified, dismiss"));
    dismiss.onclick = () => {
      if (note.contains(document.activeElement)) (cards.size ? banner.hidden ? panel : trigger : output).focus();
      reminders.delete(note);
      note.remove();
      delete state.note;
    };
    const task = taskLabel(detail.tree_id, detail.task_id, detail.lineage.at(-1)!.admission_seq);
    note.setAttribute("role", "alert");
    note.tabIndex = 0;
    note.append(element("p", task + " · " + interactionLabel(detail) + t(" 应答结果未知。请核实待处理项，切勿重复提交。",
      " · Result unknown. Check the pending item. Do not submit again.") + "\n" + describe(error)
      + t("\n实例 ", "\nInstance ") + core + t(" · 树 ID ", " · Tree ID ") + detail.tree_id
      + t(" · 轮次 ID ", " · Turn ID ") + detail.run_id + t(" · 任务 ID ", " · Task ID ") + detail.task_id));
    if (state.receipt) {
      const verify = element("button", t("核实原回执", "Check original receipt"));
      const status = element("p");
      status.setAttribute("role", "status");
      verify.onclick = async () => {
        verify.disabled = true;
        await check(key, state);
        if (state.receipt) status.textContent = t("尚未核实，切勿重复提交。", "Unconfirmed. Do not resubmit.");
        verify.disabled = false;
      };
      note.append(verify, status);
    }
    note.append(dismiss);
    note.hidden = hideReceipt(detail.tree_id, workspace);
    reminders.set(note, { tree: detail.tree_id, workspace });
    receipts.append(note);
  }

  function visible(card: Card) {
    return active === card && !panel.hidden && !card.row.hidden && card.row.getClientRects().length > 0;
  }

  function writable(card: Card, detail: InteractionDetail) {
    const { connection, workspace } = session;
    if (card.detail !== detail || !current(card) || readOnlyReason()
      || connection !== connectionAtLoad || connection.status !== "connected") return false;
    if (!valid(card, detail) || (detail.kind === "approval" && !gateMedia(detail, workspace, connection.negotiated, workflow))) {
      invalidate(card, t("任务路径或执行记录已变化，请重新核实。", "The task path or execution has changed. Check again."));
      return false;
    }
    return true;
  }

  async function check(key: string, state: ItemState) {
    const { receipt } = state;
    const { connection } = session;
    if (!receipt || state.reading || connection.status !== "connected"
      || !supportsMethod(connection.negotiated, "get_command_receipt")) return;
    state.reading = true;
    render();
    const outcome = await checkRunReceipt(receipt);
    delete state.reading;
    if (connection !== session.connection || state.receipt !== receipt || !outcome) {
      const target = cards.get(key);
      if (target?.state === state) target.error = t("尚未核实，切勿重复提交。", "Unconfirmed. Do not resubmit.");
      render();
      return;
    }
    if (state.note) {
      reminders.delete(state.note);
      state.note.remove();
      delete state.note;
    }
    delete state.receipt;
    settle(key, state, outcome);
  }

  function settle(key: string, state: ItemState, outcome: string) {
    // Only the original pending request owns this result, even after A → B → A.
    delete state.write;
    if (outcome === "accepted" || outcome === "interaction_not_pending") retire(state);
    const target = cards.get(key);
    if (target?.state !== state) return;
    delete target.error;
    if (state.retired) expire(target);
    else if (outcome === "write_not_submitted") {
      target.status.textContent = t("未提交，请核对当前连接和待处理项。", "Not submitted. Check the connection and pending item.");
    } else {
      // A definite refusal does not prove that the item is still ours.
      discardDetails(target);
      target.error = t("应答已被拒绝，请重新核实待处理项。", "Response rejected. Check the pending item again.") + " · " + outcome;
    }
    render();
  }

  async function submit(card: Card, detail: InteractionDetail, response: Answer) {
    const { connection, workspace } = session;
    const { state, key } = card;
    if (connection.status !== "connected" || state.write || !visible(card) || !writable(card, detail)
      || ("decision" in response) !== (detail.kind === "approval")) return;
    const { tree_id, task_id, id } = detail;
    const gate = humanGate(card);
    // A plain approval answer can also consume the gate while its graph reloads.
    // Only send a saved review when it still matches the field the user saw.
    const deny = "decision" in response && response.decision === "deny";
    const saved = deny && state.feedback;
    const reviewed = (current?: WorkflowNodeState) => !saved || !!current && session.supports("workflows")
      && state.feedback === saved && session.directoryKey(saved.workspace) === session.directoryKey(session.workspace)
      && gateOwner(detail, current) === saved.owner && card.gate?.owner === saved.owner
      && card.gate.feedback.value === saved.text && visible(card) && card.gate.feedback.getClientRects().length > 0;
    if (!reviewed(gate)) {
      card.status.textContent = feedbackUnavailable;
      return;
    }
    const feedback = deny ? card.gate?.feedback.value.trim() : undefined;
    if (feedback && (!gate || new TextEncoder().encode(feedback).byteLength > 8192 || /\p{Cs}/u.test(feedback))) {
      card.status.textContent = t("请核实人工门，返工意见须为有效文字且不超过 8 KiB。", "Check the gate and enter valid feedback up to 8 KiB.");
      return;
    }
    const ack = connection.negotiated;
    const guard = { ack, current: () => {
      const current = humanGate(card);
      return state.write === "sending" && session.connection === connection
        && writable(card, detail) && current?.node_id === gate?.node_id && reviewed(current);
    } };
    state.write = "sending";
    panel.focus({ preventScroll: true });
    refresh(card);
    const gateAnswer = !!gate && session.supports("workflows");
    try {
      if ("decision" in response) {
        if (gate && gateAnswer) {
          await checkpointCall("workflow_gate_answer", {
            ...guard,
            params: { workspace, tree_id, run_id: detail.run_id, gate_id: gate.node_id, approval_id: id,
              decision: response.decision, ...(feedback && { feedback }) },
          });
        } else {
          await answer_approval({ ...guard, params: { tree_id, task_id, approval_id: id, decision: response.decision } });
        }
      } else {
        await answer_question({ ...guard, params: { tree_id, task_id, question_id: id, ...response } });
      }
    } catch (error) {
      const { code = "run_unresolved", request_id } = (error ?? {}) as BridgeError;
      if (code === "run_unresolved" || code === "storage_error") {
        state.write = "unknown";
        if (request_id && !gateAnswer) {
          state.receipt = { origin_instance: ack.instance_id, request_id,
            method: detail.kind === "question" ? "answer_question" : "answer_approval" };
        }
        if (!session.isRemoved(tree_id)) unknown(key, state, detail, workspace, ack.instance_id, { code, ...(request_id && { request_id }) });
        const target = cards.get(key);
        if (target?.state === state) discardDetails(target);
        render();
      } else settle(key, state, code);
      return;
    }
    settle(key, state, "accepted");
  }

  function discardDetails(card: Card) {
    delete card.query;
    delete card.detail;
    delete card.form;
    delete card.gate;
    clearImages(card);
    if (card.row.contains(document.activeElement)) panel.focus({ preventScroll: true });
    card.path.hidden = true;
    card.path.replaceChildren();
    card.content.replaceChildren();
    card.actions.replaceChildren();
    card.status.textContent = "";
  }

  function invalidate(card: Card, message: string) {
    discardDetails(card);
    card.error = message;
    refresh(card);
  }

  async function load(card: Card) {
    const { state } = card;
    if (card.detail || state.reading || state.write
      || !current(card) || readOnlyReason()) return;
    const connection = session.connection;
    const request = card.query = {};
    state.reading = true;
    delete card.error;
    if (document.activeElement === card.retry) panel.focus({ preventScroll: true });
    refresh(card);
    const fresh = () => card.query === request && connection === session.connection && current(card) && !readOnlyReason();
    const { task_id, kind, id } = card.item;
    try {
      const detail = await get_interaction({ params: { tree_id: session.selectedTree, task_id, kind, id } });
      if (!fresh()) return;
      if (!valid(card, detail)) {
        invalidate(card, t("待处理项身份或任务路径不符，请重新核实。", "Item identity or task path mismatch. Check again."));
        return;
      }
      for (const entry of detail.lineage) learned.set(entry.task_id, entry.admission_seq);
      delete card.query;
      card.detail = detail;
      card.status.textContent = "";
      fields(card, detail);
      syncImages(card);
    } catch (error) {
      if (!fresh()) return;
      const code = (error as BridgeError)?.code;
      if (code === "interaction_not_pending") {
        expire(card);
        render();
      } else {
        const hint = code === "run_unresolved" ? t("轮次状态未知，请重新核实。\n", "Turn status unknown. Check again.\n") : "";
        invalidate(card, hint + describe(error));
      }
    } finally {
      delete state.reading;
      // A refreshed view may have waited for this old read to settle.
      const target = cards.get(card.key);
      if (target?.state === state) render();
    }
  }

  function approval(view: WorkflowSnapshot, id: string) {
    if (view !== workflow || view.workspace !== session.workspace || view.tree_id !== session.selectedTree
      || view.instance_id !== instance || view.state.run_id !== run) return;
    const card = Array.from(cards.values()).find(({ item }) => item.kind === "approval"
      && item.task_id === view.tree_id && item.id === id);
    if (!card || !current(card) || readOnlyReason()) return;
    return () => {
      if (workflow !== view || !current(card) || readOnlyReason()) return;
      gateOrigin = document.querySelector<HTMLElement>("#workflow-gate button")!;
      foldedRuns.delete(session.selectedTree);
      select(card);
    };
  }

  function add(item: Pending, key: string, state: ItemState) {
    const row = element("li");
    const body = element("div", "", "interaction-body");
    const path = element("div", "", "interaction-path");
    const content = element("fieldset", "", "interaction-content");
    const actions = element("fieldset", "", "interaction-actions");
    const status = element("p");
    const retry = element("button", t("重新核实", "Check again"));
    const pictures = element("div");
    const card: Card = { item, key, state, row, body, path, content, actions, status, retry, pictures };
    row.className = item.kind;
    path.id = "interaction-path-" + item.id;
    path.hidden = true;
    status.setAttribute("role", "status");
    retry.hidden = true;
    retry.onclick = () => state.write === "unknown" ? void check(key, state) : void load(card);
    body.append(status, retry, path, content);
    row.append(body, actions);
    items.append(row);
    cards.set(key, card);
    return card;
  }

  function refresh(card: Card) {
    const { state, item, detail, row, content, actions } = card;
    row.hidden = active !== card;
    content.hidden = actions.hidden = !detail;
    content.disabled = actions.disabled = !!readOnly || !!state.write;
    const unknown = state.write === "unknown";
    card.retry.hidden = !!readOnly || !!state.reading || (unknown ? !state.receipt : !card.error);
    card.retry.textContent = unknown ? t("核实原回执", "Check original receipt") : t("重新核实", "Check again");
    if (!detail || state.write) {
      const message = readOnly || card.query || state.write === "sending" ? ""
        : card.error || (unknown ? t("请先核实原回执，切勿重复提交。", "Check the original receipt. Do not resubmit.") : "");
      if (card.status.textContent !== message) card.status.textContent = message;
    }
    if (!readOnly && !state.write && !state.reading && !detail && !card.error) {
      void load(card);
      return;
    }
    if (row.hidden) return;
    const gate = humanGate(card);
    const human = !!gate;
    if (detail?.kind === "approval") showGate(card, detail, gate);
    const kind = (human ? t("人工门 · ", "Human gate · ") : "") + interactionLabel(item);
    const form = card.form;
    progressGroup.hidden = !form || form.total < 2;
    if (form && form.total > 1) {
      const progress = (form.index + 1) + "/" + form.total;
      if (progressLabel.textContent !== progress) progressLabel.textContent = progress;
    }
    close.hidden = item.kind !== "question";
    if (title.textContent !== kind) {
      title.textContent = kind;
      symbol.replaceChildren(starIcon(item.kind === "question" ? "question" : "key"));
    }
    const task = taskLabel(session.selectedTree, item.task_id, detail?.lineage.at(-1)?.admission_seq);
    if (source.textContent !== task) source.textContent = task;
    summary.title = [kind, task, item.task_id].join(" · ");
    summary.setAttribute("aria-label", summary.title);
    panel.classList.toggle("approval", item.kind === "approval");
    more.hidden = !detail;
    more.setAttribute("aria-expanded", String(!card.path.hidden));
    more.setAttribute("aria-controls", card.path.id);
    if (detail?.kind === "approval") content.querySelector<HTMLElement>(".interaction-gate")!.hidden = !human;
    const label = readOnly ? t("只读", "Read-only")
      : state.reading ? t("读取中", "Loading")
      : state.write === "sending" ? t("提交中", "Submitting")
      : unknown ? t("结果未知", "Unknown")
      : card.error ? t("需核实", "Check required")
      : "";
    badge.hidden = !label;
    badge.classList.toggle("sc-busy", !readOnly && (!!state.reading || state.write === "sending"));
    if (badge.textContent !== label) badge.textContent = label;
  }

  function render() {
    for (const [note, target] of reminders) {
      note.hidden = hideReceipt(target.tree, target.workspace);
    }
    const view = workflow;
    if (view?.pending?.kind === "lost_run" && view.workspace === session.workspace
      && view.tree_id === session.selectedTree && view.instance_id === instance && view.pending.run_id === run) {
      for (const card of cards.values()) expire(card);
    }
    const asks = pages("question");
    const gates = pages("approval");
    const total = cards.size;
    active ??= asks[0] ?? gates[0];
    if (active) {
      const list = active.item.kind === "question" ? asks : gates;
      const index = list.indexOf(active);
      categories.hidden = !asks.length || !gates.length;
      questions.textContent = t("提问 ", "Questions ") + asks.length;
      approvals.textContent = t("审批 ", "Approvals ") + gates.length;
      questions.setAttribute("aria-pressed", String(list === asks));
      approvals.setAttribute("aria-pressed", String(list === gates));
      pager.hidden = list.length < 2;
      const page = t("请求 ", "Request ") + (index + 1) + " / " + list.length;
      if (position.textContent !== page) position.textContent = page;
      previous.disabled = index === 0;
      next.disabled = index === list.length - 1;
    }
    for (const card of cards.values()) refresh(card);
    const label = [
      gates.length && t("待审批 ", "Pending approval ") + gates.length,
      asks.length && t("待回答 ", "Pending answer ") + asks.length,
    ].filter(Boolean).join(" · ");
    if (!total && (document.activeElement === trigger || panel.contains(document.activeElement))) {
      (gateOrigin?.getClientRects().length ? gateOrigin : output).focus({ preventScroll: true });
    }
    if (!total) gateOrigin = undefined;
    visibility();
    if (count.textContent !== label) count.textContent = label;
    hint.hidden = !readOnly;
    hint.textContent = readOnly;
  }

  function update() {
    const { root, connection } = session;
    const nextInstance = connection.status === "connected" ? connection.negotiated.instance_id : instance;
    const reason = readOnlyReason();
    const reset = generation !== session.generation || workspaceAtLoad !== session.workspace
      || instance !== nextInstance || run !== root?.run_id;
    if (!reset && connectionAtLoad === connection && readOnly === reason && pending === root?.pending) return;
    if (reset) {
      if (instance !== nextInstance) {
        states.clear();
        foldedRuns.clear();
      }
      if (items.contains(document.activeElement)) output.focus({ preventScroll: true });
      generation = session.generation;
      workspaceAtLoad = session.workspace;
      instance = nextInstance;
      run = root?.run_id;
      pending = undefined;
      // The projection can be temporarily absent between two snapshots.
      if (active) selectedKey = active.key;
      active = undefined;
      gateOrigin = undefined;
      cards.clear();
      learned.clear();
      items.replaceChildren();
      viewer.update();
    } else if (connectionAtLoad !== connection || reason) {
      for (const card of cards.values()) discardDetails(card);
      learned.clear();
    }
    connectionAtLoad = connection;
    readOnly = reason;
    // Reconcile again when the same projection becomes caught up. Its initial
    // pending list alone was not proof that a hidden request had ended.
    if (root) {
      pending = root.pending;
      const keys = new Set<string>();
      for (const item of pending) {
        const key = JSON.stringify([instance, root.tree_id, root.run_id, item.task_id, item.kind, item.id]);
        keys.add(key);
        const state = states.get(key) ?? { tree: root.tree_id, workspace: session.workspace };
        states.set(key, state);
        if (!cards.has(key) && !state.retired) {
          const card = add(item, key, state);
          if (reset && key === selectedKey) active = card;
        }
      }
      if (!reason) {
        for (const [key, card] of cards) if (!keys.has(key)) expire(card);
        for (const [key, state] of states) if (state.tree === root.tree_id && !keys.has(key)) {
          if (state.write === "sending") retire(state);
          else states.delete(key);
        }
      }
    }
    render();
  }

  function workflowFinished(tree: string) {
    // Keep the retired keys until the root catches up. A terminal summary
    // says nothing about who submitted a response or its receipt.
    let changed = false;
    for (const [key, state] of states) {
      if (state.tree !== tree) continue;
      const card = cards.get(key);
      if (card) {
        expire(card);
        changed = true;
      } else retire(state);
    }
    if (changed) render();
  }

  function forgetTree(tree: string) {
    foldedRuns.delete(tree);
    for (const [key, state] of states) if (state.tree === tree) states.delete(key);
    for (const [note, target] of reminders) if (target.tree === tree) {
      reminders.delete(note);
      note.remove();
    }
  }
  function updateBlockers() {
    const owners = new Map<string, string>();
    const notes = new Map<string, HTMLElement>();
    const gates = new Map<string, string>();
    for (const [note, { tree, workspace }] of reminders) {
      owners.set(tree, workspace);
      notes.set(tree, note);
    }
    for (const state of states.values()) {
      // The reminder protects an unknown response even after retirement,
      // until the user verifies and dismisses it.
      if (state.write === "sending" || !state.retired) owners.set(state.tree, state.feedback?.workspace ?? state.workspace);
      if (state.feedback && !state.write) gates.set(state.tree, state.feedback.gate);
    }
    return [...owners].map(([tree, workspace]) => ({ location: workspace + " · " + tree,
      target: notes.has(tree) ? { kind: "receipts" as const, workspace, tree, row: () => notes.get(tree) }
        : { kind: gates.has(tree) ? "progress" as const : "conversation" as const, workspace, tree },
      reason: gates.has(tree) ? t("请回到群星人工门 " + gates.get(tree) + "，核对返工意见并处理审批。",
        "Return to Stars human gate " + gates.get(tree) + " to review the feedback and resolve the approval.")
      : t("请在原会话处理审批或提问，并核实未确认的应答回执。",
        "Resolve approvals or questions and verify unconfirmed responses in the original conversation.") }));
  }
  return { update, progress, approval, pendingTarget, workflowFinished, forgetTree, updateBlockers };
}
