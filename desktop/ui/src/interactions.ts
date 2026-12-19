import { videoMime, supportsMethod } from "./protocol-helpers";
import { checkpointDiff } from "./rewind";
import type { WorkflowNodeState } from "./types";
import { checkpointCall, answer_approval, answer_question, get_interaction } from "./bridge";
import { t, locale } from "./i18n";
import { gateMedia } from "./media-gate";

import type { MediaViewer } from "./media-view";
import type { WorkflowSnapshot } from "./workflow-stream";
import type { ThreadSession } from "./session";
import type { ApprovalDecision, BridgeError, InteractionDetail, Pending, RootView, Sequence } from "./types";
import "./interactions.css";

type Question = Extract<InteractionDetail, { kind: "question" }>;
type Answer = { decision: ApprovalDecision } | { answer: string };
interface ItemState {
  tree: string;
  draft?: { text: string; selected: number[]; lineage: string };
  reading?: boolean;
  write?: "sending" | "sent" | "unknown";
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
  if (!error || typeof error !== "object" || !("code" in error)) return String(error);
  const { code, request_id, detail } = error as BridgeError;
  return [code, request_id && t(`请求 ID ${request_id}`, `Request ID ${request_id}`), detail].filter(Boolean).join(" · ");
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
    t("调用 MCP", "Call MCP tools"), t("启动子任务", "Start subtasks")].filter((_, i) => bits & (1 << i));
  if (bits & ~15) labels.push(t("未知影响 ", "Unknown effects ") + "0x" + (bits & ~15).toString(16));
  return labels.join(t("、", ", ")) || t("无", "None");
}

interface QuestionForm {
  value: string;
  choices: HTMLInputElement[];
  review: HTMLButtonElement;
  recap: HTMLDivElement;
  primary: HTMLButtonElement;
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
  gate?: { id: string; body: HTMLElement; feedback?: HTMLTextAreaElement };
  detail?: InteractionDetail;
  query?: object;
  error?: string;
}

function showPath(card: Card, detail: InteractionDetail) {
  const trail = element("p");
  for (const { task_id, admission_seq } of detail.lineage) {
    if (trail.childElementCount) trail.append(" → ");
    trail.append(element("code", task_id), " #" + admission_seq);
  }
  card.path.append(element("strong", t("任务路径与准入序号", "Task path and admission numbers")),
    element("p", t("轮次 ID ", "Turn ID ") + detail.run_id), trail);
  if (detail.kind === "approval") card.path.append(element("p", t("权限位 ", "Permission bits ") + detail.effects));
}

function choice(text: string, index: number, detail: Question, checked: boolean) {
  const row = element("div", "", "interaction-choice");
  const label = element("label");
  const input = element("input");
  input.type = detail.multiple ? "checkbox" : "radio";
  input.name = "question-" + detail.task_id + "-" + detail.id;
  input.checked = checked;
  input.setAttribute("aria-label", text);
  const number = element("span", (index + 1) + ".", "interaction-number");
  number.setAttribute("aria-hidden", "true");
  const caption = element("span", text, "interaction-caption");
  label.title = text;
  label.append(input, number, caption);
  const toggle = element("button", t("展开", "Expand"), "quiet");
  toggle.hidden = true;
  toggle.setAttribute("aria-expanded", "false");
  toggle.onclick = () => {
    const open = row.classList.toggle("expanded");
    toggle.setAttribute("aria-expanded", String(open));
    toggle.textContent = open ? t("收起", "Collapse") : t("展开", "Expand");
  };
  row.append(label, toggle);
  // Measure against the full collapsed width, including space the toggle
  // would give back. Watch the row so showing the button can't resize it.
  new ResizeObserver(() => {
    if (!caption.clientWidth || row.classList.contains("expanded")) return;
    toggle.hidden = !/[\r\n]/.test(text) && caption.scrollWidth <= caption.clientWidth + toggle.offsetWidth;
  }).observe(row);
  return { row, input };
}

export function createInteractions(session: ThreadSession, viewer: MediaViewer, inspector: { reviewButton(): HTMLButtonElement | undefined }) {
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

  let foldedRun: string | undefined;
  let gateOrigin: HTMLElement | undefined;
  let active: Card | undefined;
  let selectedKey: string | undefined;
  let batch: Set<Card> | undefined;
  let blockClicksUntil = 0;

  const title = element("strong");
  const source = element("span");
  const badge = element("span", "", "interaction-badge");
  badge.setAttribute("role", "status");
  summary.append(title, source);
  const categories = element("div", "", "interaction-categories");
  const questions = element("button", "", "quiet");
  const approvals = element("button", "", "quiet");
  categories.append(questions, approvals);
  const pager = element("div", "", "interaction-pager");
  const previous = element("button", "‹", "quiet");
  const position = element("span");
  const next = element("button", "›", "quiet");
  previous.setAttribute("aria-label", t("上一项", "Previous item"));
  next.setAttribute("aria-label", t("下一项", "Next item"));
  position.setAttribute("aria-live", "polite");
  pager.append(previous, position, next);
  const more = element("button", t("详情", "Details"), "quiet");
  const fold = document.getElementById("collapse-pending")!;
  for (const part of [badge, categories, pager, more]) fold.before(part);

  function pages(kind: Pending["kind"]) {
    return Array.from(cards.values()).filter(card => card.item.kind === kind);
  }

  function select(card: Card) {
    if (!current(card)) return;
    if (active !== card) blockClicksUntil = performance.now() + 240;
    active = card;
    card.path.hidden = true;
    if (card.form) card.form.recap.hidden = true;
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
    panel.hidden = banner.hidden || foldedRun === run;
    trigger.setAttribute("aria-expanded", String(!panel.hidden));
  }
  function collapse() {
    foldedRun = run;
    visibility();
    viewer.update();
    const origin = gateOrigin?.getClientRects().length ? gateOrigin : trigger;
    gateOrigin = undefined;
    origin.focus({ preventScroll: true });
  }
  trigger.onclick = () => {
    if (!panel.hidden) return collapse();
    foldedRun = undefined;
    visibility();
    panel.focus({ preventScroll: true });
  };
  fold.onclick = collapse;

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
    if (event.defaultPrevented || !active) return;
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
    if (editing) {
      if (event.ctrlKey && key === "Enter" && form && !event.shiftKey && !event.altKey && !event.metaKey) {
        event.preventDefault();
        form.primary.click();
      }
      return;
    }
    if (event.ctrlKey || event.altKey || event.metaKey || event.shiftKey) {
      if (key === "Enter" || key.startsWith("Arrow") && target.matches("input")) event.preventDefault();
      return;
    }
    if (key === "ArrowLeft" || key === "ArrowRight") {
      event.preventDefault();
      step(key === "ArrowLeft" ? -1 : 1);
      return;
    }
    // Buttons, including both approval decisions, require native activation.
    if (!form || detail?.kind !== "question" || active.content.disabled) return;
    const { choices, primary } = form;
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
    } else if (key === "Enter" && !(target instanceof HTMLButtonElement)) {
      event.preventDefault();
      if (!detail.multiple && index >= 0 && !choices[index].checked) choices[index].click();
      else primary.click();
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
      invalidate(card, t("待审版本与当前调用或执行图不符，请重新核实。",
        "This version does not match the current call or workflow. Check again."));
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
    const previous = workflow;
    workflow = view;
    if (!view) gateOrigin = undefined;
    const old = previous?.state.in_flight && previous.nodes.get(previous.state.in_flight);
    const next = view?.state.in_flight && view.nodes.get(view.state.in_flight);
    // The graph may retire a gate before the ordinary tree event arrives.
    const retired = view && previous && old && old.status === "waiting" && view.workspace === previous.workspace
      && view.tree_id === previous.tree_id && view.instance_id === previous.instance_id
      && (!next || next.status !== "waiting" || view.pending || next.interaction_id !== old.interaction_id);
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
    if (connection.status !== "connected") return t("连接已断开，待项只读。", "Disconnected. Pending items are read-only.");
    if (session.deleteBlocked) return t("正在核实会话删除结果，待项只读。", "Checking the deletion result. Pending items are read-only.");
    if (!connection.negotiated.capabilities.includes("core")) return t("本次连接不支持审批与提问，待项只读。",
      "This connection cannot answer questions or approve requests. Pending items are read-only.");
    return session.caughtUp ? "" : t("正在核实当前轮次，待项只读。", "Syncing the current turn. Pending items are read-only.");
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

  function showGate(card: Card, detail: InteractionDetail, gate?: WorkflowNodeState) {
    const { connection, workspace } = session;
    if (gate && card.gate?.id === gate.node_id) return;
    card.gate?.body.remove();
    delete card.gate;
    if (!gate || connection.status !== "connected") return;
    const ack = connection.negotiated;
    const { tree_id, run_id, id: approval_id } = detail;
    const gate_id = gate.node_id;
    const body = element("div", "", "gate-review");
    card.gate = { id: gate_id, body };
    card.content.append(body);
    if (session.supports("workflows")) {
      for (const input of gate.inputs ?? []) {
        const label = input.node_id + " · #" + input.attempt_no + " · " + input.output_port;
        const open = element("button", t("预览产物与改动 · ", "Preview artifact and diff · ") + label, "quiet");
        const section = element("div");
        body.append(open, section);
        const allowed = () => current(card) && card.detail === detail && !card.state.write && !readOnlyReason()
          && connection === session.connection && card.gate?.body === body && humanGate(card)?.node_id === gate_id;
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
    if (session.supports("workflows")) {
      const label = element("label", t("返工意见（可选，仅拒绝时提交，最多 8 KiB）", "Revision feedback (optional, sent only on denial, up to 8 KiB)"));
      const feedback = card.gate.feedback = element("textarea");
      feedback.rows = 3;
      feedback.maxLength = 8192;
      label.append(feedback);
      body.append(label);
    }
  }

  function fields(card: Card, detail: InteractionDetail) {
    const { content, actions } = card;
    showPath(card, detail);
    content.setAttribute("aria-label", detail.kind === "approval" ? t("审批", "Approval") : t("回答问题", "Answer question"));
    if (detail.kind === "approval") {
      content.append(element("p", detail.summary, "interaction-text"),
        element("p", t("影响 · ", "Effects · ") + effects(detail.effects), "interaction-effects"),
        element("p", t("允许本次将放行，拒绝将要求修改。", "Allow once to proceed or deny to request changes."), "interaction-gate"));
      const review = inspector.reviewButton();
      if (review) content.append(review);
      const deny = element("button", t("拒绝", "Deny"), "danger-outline");
      const allow = element("button", t("允许本次", "Allow once"), "success");
      deny.onclick = () => void submit(card, detail, { decision: "deny" });
      allow.onclick = () => void submit(card, detail, { decision: "allow" });
      actions.append(deny, allow);
      return;
    }

    const { state } = card;
    const lineage = detail.lineage.map(entry => entry.task_id + "/" + entry.admission_seq).join(">");
    const draft = state.draft?.lineage === lineage ? state.draft : undefined;
    const options = detail.options ?? [];
    const recap = element("div", "", "interaction-recap");
    recap.hidden = true;
    content.append(recap, element("p", detail.question, "interaction-text"));
    const choices = options.map((text, index) => {
      const { row, input } = choice(text, index, detail, draft?.selected.includes(index) ?? false);
      content.append(row);
      input.onclick = () => {
        if (card !== active || card.detail !== detail || content.disabled) return;
        save();
        if (input.checked && /^(?:其[他它]|other\b).*(?:请(?:具体)?说明|请注明|\bspecify\b)/is.test(text.trim())) {
          openManual(true);
        } else if (!detail.multiple && !manual.value && form.value) {
          const list = pages("question");
          const following = list.slice(list.indexOf(card) + 1).find(item => !item.state.write && !item.form?.value);
          if (following) select(following);
        }
      };
      return input;
    });
    const manual = element("textarea");
    manual.value = draft?.text ?? "";
    manual.placeholder = t("输入回答…", "Type your answer…");
    manual.setAttribute("aria-label", t("你的回答", "Your answer"));
    manual.autocomplete = "off";
    manual.spellcheck = false;
    manual.rows = 1;
    const editor = element("label", options.length ? t("手输将覆盖已选项", "Typed text overrides your selection") : "", "interaction-manual");
    const toggle = element("button", t("手动回答", "Type answer"), "quiet");
    toggle.hidden = !options.length;
    editor.append(manual);
    editor.hidden = !!options.length && !manual.value;
    toggle.setAttribute("aria-expanded", String(!editor.hidden));
    function openManual(open: boolean) {
      editor.hidden = !open;
      toggle.setAttribute("aria-expanded", String(open));
      if (open) manual.focus();
    }
    toggle.onclick = () => openManual(editor.hidden);
    const bytes = element("p", "", "interaction-bytes");
    bytes.setAttribute("role", "status");
    content.append(editor, bytes);
    const review = element("button", "", "quiet");
    const primary = element("button", "", "primary");
    const form: QuestionForm = { value: "", choices, review, recap, primary };
    card.form = form;
    review.onclick = () => {
      recap.hidden = !recap.hidden;
      updateActions(card, form);
      card.body.scrollTop = 0;
    };
    primary.onclick = () => {
      if (card !== active || card.detail !== detail || actions.disabled) return;
      const list = editable();
      const following = list[list.indexOf(card) + 1];
      if (following) select(following);
      else void reply(list);
    };
    actions.append(toggle, review, primary);

    function save() {
      const selected = choices.flatMap((option, index) => option.checked ? [index] : []);
      if (manual.value || selected.length) state.draft = { text: manual.value, selected, lineage };
      else delete state.draft;
      toggle.disabled = !!manual.value;
      // Only the ordered original strings (or the manual override) go to Core.
      const value = manual.value || selected.map(i => options[i]).join("; ");
      const size = new TextEncoder().encode(value).byteLength;
      const invalid = /[\uD800-\uDFFF]/u.test(value);
      form.value = !invalid && size <= 8192 ? value : "";
      bytes.hidden = !invalid && size <= 8192 && (!manual.value || size < 6000);
      bytes.classList.toggle("invalid", invalid || size > 8192);
      bytes.textContent = invalid ? t("答案须为有效的 UTF-8 文本", "Use valid UTF-8 text")
        : size.toLocaleString(locale) + " / " + (8192).toLocaleString(locale) + t(" 字节", " bytes");
      card.status.textContent = "";
      updateActions(card, form);
    }
    manual.oninput = () => {
      if (card === active && card.detail === detail && !content.disabled) save();
    };
    save();
  }

  function editable() {
    return pages("question").filter(card => !card.state.write);
  }

  function updateActions(card: Card, form: QuestionForm) {
    const { review, recap, primary } = form;
    const list = editable();
    const total = list.length;
    const answered = list.filter(item => item.form?.value).length;
    review.hidden = total < 2;
    if (review.hidden) recap.hidden = true;
    review.setAttribute("aria-expanded", String(!recap.hidden));
    review.textContent = t("已答 ", "Answered ") + answered + " / " + total;
    if (!recap.hidden) {
      // Keep focused buttons in place when another question arrives.
      list.forEach((item, index) => {
        const answer = item.form?.value || t("未答", "Unanswered");
        const prompt = item.detail?.kind === "question" ? item.detail.question : "#" + item.item.id;
        if (!recap.children[index]) recap.append(element("button", "", "quiet"));
        const button = recap.children[index] as HTMLButtonElement;
        button.replaceChildren(element("span", (index + 1) + ". " + prompt), element("strong", answer));
        button.onclick = () => select(item);
      });
      while (recap.childElementCount > total) recap.lastElementChild!.remove();
    }
    const last = list.at(-1) === card;
    primary.textContent = !last ? t("下一题", "Next")
      : total === 1 ? t("回复", "Reply") : t("回复 " + total + " 题", "Reply to " + total);
    // On the final page an incomplete batch locates the first missing answer.
    primary.disabled = total === 1 && !form.value || last && !!batch;
  }

  function expire(card: Card) {
    card.state.retired = true;
    delete card.state.draft;
    // Losing an unsent target invalidates the remaining batch immediately.
    if (!card.state.write) batch?.delete(card);
    if (active === card) {
      const list = pages(card.item.kind);
      const index = list.indexOf(card);
      active = list[index + 1] ?? list[index - 1];
      if (card.row.contains(document.activeElement)) panel.focus({ preventScroll: true });
      // Finishing the question queue must never expose an approval by advancing.
      if (!active && card.item.kind === "question" && pages("approval").length) {
        if (panel.contains(document.activeElement)) collapse();
        else foldedRun = run;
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

  function unknown(detail: InteractionDetail, workspace: string, core: string, error: unknown) {
    const note = element("div", "", "interaction-receipt");
    const dismiss = element("button", t("已核实，关闭提示", "Verified, dismiss"));
    dismiss.onclick = () => {
      if (note.contains(document.activeElement)) (banner.hidden ? output : trigger).focus();
      reminders.delete(note);
      note.remove();
    };
    const kind = detail.kind === "approval" ? t("审批", "Approval") : t("回答", "Answer");
    note.setAttribute("role", "alert");
    note.tabIndex = 0;
    note.append(element("p", kind + " #" + detail.id + t(" 应答结果未知。请核实待项，切勿重复提交。",
      " · Result unknown. Check the pending item. Do not submit again.") + "\n" + describe(error)
      + t("\n实例 ", "\nInstance ") + core + t(" · 树 ", " · Tree ") + detail.tree_id
      + t(" · 轮次 ", " · Turn ") + detail.run_id + t(" · 任务 ", " · Task ") + detail.task_id), dismiss);
    note.hidden = hideReceipt(detail.tree_id, workspace);
    reminders.set(note, { tree: detail.tree_id, workspace });
    receipts.append(note);
  }

  function visible(card: Card) {
    return active === card && !panel.hidden && !card.row.hidden && card.row.getClientRects().length > 0;
  }

  function writable(card: Card, detail: InteractionDetail) {
    const { connection, workspace } = session;
    if (card.detail !== detail || !current(card) || readOnlyReason() || card.state.write
      || connection !== connectionAtLoad || connection.status !== "connected") return false;
    if (!valid(card, detail) || (detail.kind === "approval" && !gateMedia(detail, workspace, connection.negotiated, workflow))) {
      invalidate(card, t("任务路径或准入序号已变化，请重新核实。", "The task path or admission has changed. Check again."));
      return false;
    }
    return true;
  }

  async function reply(list: Card[]) {
    if (batch || !active || !visible(active) || active !== list.at(-1) || readOnlyReason()) return;
    const targets: { card: Card; detail: Question; answer: string }[] = [];
    for (const card of list) {
      const { detail, form } = card;
      if (detail?.kind !== "question" || !form?.value || !writable(card, detail)) {
        select(card);
        if (card.form) card.status.textContent = t("请先填写有效的回答。", "Enter a valid answer first.");
        return;
      }
      targets.push({ card, detail, answer: form.value });
    }
    // Freeze the exact cards and answers. A normal consumption event can
    // remove a successful card before its response reaches the bridge.
    const locked = batch = new Set(list);
    panel.focus({ preventScroll: true });
    render();
    try {
      for (const { card, detail, answer } of targets) {
        if (batch !== locked || locked.size !== targets.length) break;
        if (!await submit(card, detail, { answer })) {
          if (batch === locked && active === list.at(-1) && panel.contains(document.activeElement) && current(card)) select(card);
          break;
        }
      }
    } finally {
      if (batch === locked) {
        batch = undefined;
        render();
      }
    }
  }

  async function submit(card: Card, detail: InteractionDetail, response: Answer) {
    const { connection, workspace } = session;
    const { state } = card;
    if (connection.status !== "connected" || !writable(card, detail)) return false;
    if ("decision" in response) {
      if (detail.kind !== "approval" || !visible(card)) return false;
      panel.focus({ preventScroll: true });
    } else if (detail.kind !== "question" || !batch?.has(card) || !response.answer || response.answer !== card.form?.value) {
      return false;
    }
    const { tree_id, task_id, id } = detail;
    const gate = humanGate(card);
    const feedback = "decision" in response && response.decision === "deny" ? card.gate?.feedback?.value.trim() : undefined;
    if (feedback && (!gate || new TextEncoder().encode(feedback).byteLength > 8192 || /[\uD800-\uDFFF]/u.test(feedback))) {
      card.status.textContent = t("请核实人工门，返工意见须为有效文字且不超过 8 KiB。", "Check the gate and enter valid feedback up to 8 KiB.");
      return false;
    }
    state.write = "sending";
    refresh(card);
    let failure: string | undefined;
    try {
      if ("decision" in response) {
        if (gate && session.supports("workflows")) {
          await checkpointCall("workflow_gate_answer", {
            ack: connection.negotiated, current: () => current(card) && connection === session.connection && humanGate(card)?.node_id === gate.node_id,
            params: { workspace, tree_id, run_id: detail.run_id, gate_id: gate.node_id, approval_id: id,
              decision: response.decision, ...(feedback && { feedback }) },
          });
        } else {
          await answer_approval({ params: { tree_id, task_id, approval_id: id, decision: response.decision } });
        }
      } else {
        await answer_question({ params: { tree_id, task_id, question_id: id, answer: response.answer } });
        delete state.draft;
      }
      state.write = "sent";
    } catch (error) {
      const code = (error as BridgeError)?.code;
      if (code === "run_unresolved") {
        state.write = "unknown";
        if (!session.isRemoved(tree_id)) unknown(detail, workspace, connection.negotiated.instance_id, error);
      } else {
        delete state.write;
        if (code === "interaction_not_pending") state.retired = true;
        else failure = describe(error);
      }
    }
    // An answer can settle after a disconnect or A → B → A. Only the
    // original item owns it, even if the original DOM is gone.
    const target = cards.get(card.key);
    if (target?.state === state) {
      if (state.retired) expire(target);
      else if (state.write) discardDetails(target);
      else if (failure) target.status.textContent = failure;
      render();
    }
    return state.write === "sent";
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
    if (card.detail || state.reading || state.write === "sending" || state.write === "sent"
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
        invalidate(card, t("待项身份或任务路径不符，请重新核实。", "Item identity or task path mismatch. Check again."));
        return;
      }
      for (const entry of detail.lineage) learned.set(entry.task_id, entry.admission_seq);
      // Unknown answers require an explicit, successful read of this very item.
      delete state.write;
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
      foldedRun = undefined;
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
    retry.onclick = () => void load(card);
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
    content.disabled = actions.disabled = !!readOnly || !!state.write || !!batch?.has(card);
    const unknown = state.write === "unknown";
    card.retry.hidden = !!readOnly || !!card.query || !unknown && !card.error;
    if (!detail || state.write) {
      const message = readOnly || card.query || state.write === "sending" ? ""
        : state.write === "sent" ? t("等待 Core 更新。", "Waiting for Core to update the conversation.")
        : card.error || (unknown ? t("请先核实此待项，切勿重复提交。", "Check this item. Do not resubmit.") : "");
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
    const kind = item.kind === "approval" ? human ? t("人工门", "Human gate") : t("审批", "Approval")
      : detail?.kind !== "question" || !detail.options?.length ? t("提问", "Question")
      : detail.multiple ? t("多选", "Multiple") : t("单选", "Single");
    if (title.textContent !== kind) title.textContent = kind;
    const root = item.task_id === session.selectedTree;
    const task = root ? t("根任务", "Root task") : t("子任务", "Subtask");
    source.textContent = task + (root ? "" : " " + item.task_id.slice(0, 8)) + " #" + item.id;
    summary.title = task + " " + item.task_id + " #" + item.id;
    panel.classList.toggle("approval", item.kind === "approval");
    more.hidden = !detail;
    more.setAttribute("aria-expanded", String(!card.path.hidden));
    more.setAttribute("aria-controls", card.path.id);
    if (detail?.kind === "approval") content.querySelector<HTMLElement>(".interaction-gate")!.hidden = !human;
    if (card.form && !state.write) updateActions(card, card.form);
    const label = readOnly ? t("只读", "Read-only")
      : card.query ? t("读取中", "Loading")
      : state.write === "sending" || batch?.has(card) && !state.write ? t("提交中", "Submitting")
      : state.write === "sent" ? t("已提交", "Submitted")
      : unknown ? t("结果未知", "Unknown")
      : card.error ? t("需核实", "Check required")
      : "";
    badge.hidden = !label;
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
      const page = (index + 1) + " / " + list.length;
      if (position.textContent !== page) position.textContent = page;
      previous.disabled = index === 0;
      next.disabled = index === list.length - 1;
    }
    for (const card of cards.values()) refresh(card);
    const label = [
      gates.length && t("审批 ", "Approvals ") + gates.length,
      asks.length && t("提问 ", "Questions ") + asks.length,
    ].filter(Boolean).join(" · ");
    if (!total && (document.activeElement === trigger || panel.contains(document.activeElement))) {
      (gateOrigin?.getClientRects().length ? gateOrigin : output).focus({ preventScroll: true });
    }
    banner.hidden = !total;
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
    if (reset || connectionAtLoad !== connection || reason) batch = undefined;
    if (reset) {
      if (instance !== nextInstance || workspaceAtLoad !== session.workspace || root && foldedRun !== root.run_id) foldedRun = undefined;
      if (instance !== nextInstance) states.clear();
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
    if (root && pending !== root.pending) {
      pending = root.pending;
      const keys = new Set<string>();
      for (const item of pending) {
        const key = JSON.stringify([instance, root.tree_id, root.run_id, item.task_id, item.kind, item.id]);
        keys.add(key);
        const state = states.get(key) ?? { tree: root.tree_id };
        states.set(key, state);
        if (!cards.has(key) && !state.retired) {
          const card = add(item, key, state);
          if (reset && key === selectedKey) active = card;
        }
      }
      for (const [key, card] of cards) if (!keys.has(key)) expire(card);
      for (const [key, state] of states) if (state.tree === root.tree_id && !keys.has(key)) states.delete(key);
    }
    render();
  }

  function forgetTree(tree: string) {
    for (const [key, state] of states) if (state.tree === tree) states.delete(key);
    for (const [note, target] of reminders) if (target.tree === tree) {
      reminders.delete(note);
      note.remove();
    }
  }
  return { update, progress, approval, forgetTree };
}
