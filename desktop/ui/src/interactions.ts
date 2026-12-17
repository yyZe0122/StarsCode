import { answer_approval, answer_question, get_interaction } from "./bridge";
import { t, locale } from "./i18n";
import { reveal } from "./motion";
import { gateMedia } from "./media-gate";
import { videoMime } from "./types";
import type { MediaViewer } from "./media-view";
import type { WorkflowSnapshot } from "./workflow-stream";
import type { ThreadSession } from "./session";
import type { ApprovalDecision, BridgeError, InteractionDetail, Pending, RootView, Sequence } from "./types";
import "./interactions.css";

type Answer = { decision: ApprovalDecision } | { answer: string };
interface ItemState {
  tree: string;
  collapsed?: boolean;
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

function fields(detail: InteractionDetail, submit: (response: Answer) => void, state: ItemState) {
  const group = element("fieldset");
  const content = element("div", "", "interaction-content");
  const actions = element("div", "", "line");
  const path = element("details", "", "interaction-path");
  path.append(element("summary", t("任务路径与准入序号", "Task path and admission numbers")),
    element("p", t("轮次 ID ", "Turn ID ") + detail.run_id));
  const trail = element("p");
  for (const { task_id, admission_seq } of detail.lineage) {
    if (trail.childElementCount) trail.append(" → ");
    trail.append(element("code", task_id), " #" + admission_seq);
  }
  path.append(trail);
  group.setAttribute("aria-label", detail.kind === "approval" ? t("审批", "Approval") : t("回答问题", "Answer question"));
  group.append(content, path, actions);
  if (detail.kind === "approval") {
    const impact = element("p", t("影响 · ", "Effects · ") + effects(detail.effects), "interaction-effects");
    path.append(element("p", t("权限位 ", "Permission bits ") + detail.effects));
    const gate = element("p", t("允许本次将放行，拒绝将要求修改。", "Allow once to proceed or deny to request changes."),
      "interaction-gate");
    content.append(element("p", detail.summary, "interaction-text"), impact, gate);
    const deny = element("button", t("拒绝", "Deny"), "danger-outline");
    const allow = element("button", t("允许本次", "Allow once"), "success");
    deny.onclick = () => submit({ decision: "deny" });
    allow.onclick = () => submit({ decision: "allow" });
    actions.append(deny, allow);
    return group;
  }

  content.append(element("p", detail.question, "interaction-text"));
  const lineage = detail.lineage.map(entry => entry.task_id + "/" + entry.admission_seq).join(">");
  const draft = state.draft?.lineage === lineage ? state.draft : undefined;
  const options = detail.options ?? [];
  if (options.length) content.append(element("p", detail.multiple
    ? t("可多选", "Select one or more") : t("单选", "Select one"), "interaction-instruction"));
  const choices = options.map((text, index) => {
    const input = element("input");
    input.type = detail.multiple ? "checkbox" : "radio";
    input.name = "question-" + detail.task_id + "-" + detail.id;
    input.checked = draft?.selected.includes(index) ?? false;
    const label = element("label", "", "interaction-choice");
    label.append(input, element("span", text));
    content.append(label);
    return input;
  });
  const manual = element("label", options.length ? t("或手动输入（优先于选项）", "Or type an answer to override your selection")
    : t("你的回答", "Your answer"), "interaction-manual");
  const input = element("textarea");
  input.value = draft?.text ?? "";
  input.placeholder = t("输入回答…", "Type your answer…");
  input.autocomplete = "off";
  input.spellcheck = false;
  input.rows = 2;
  manual.append(input);
  content.append(manual);
  const bytes = element("span");
  const limit = (8192).toLocaleString(locale);
  const send = element("button", t("提交回答", "Submit answer"), "primary");
  const answer = () => input.value || options.filter((_, i) => choices[i].checked).join("; ");
  function validate() {
    const value = answer();
    const size = new TextEncoder().encode(value).byteLength;
    const invalid = /[\uD800-\uDFFF]/u.test(value);
    bytes.textContent = invalid ? t("答案须为有效的 UTF-8 文本", "Use valid UTF-8 text")
      : size.toLocaleString(locale) + " / " + limit + t(" 字节", " bytes");
    bytes.classList.toggle("invalid", invalid || size > 8192);
    send.disabled = !size || size > 8192 || invalid;
    return send.disabled ? "" : value;
  }
  group.oninput = () => {
    if (group.disabled || !group.isConnected) return;
    const selected = choices.flatMap((option, index) => option.checked ? [index] : []);
    if (input.value || selected.length) state.draft = { text: input.value, selected, lineage };
    else delete state.draft;
    validate();
  };
  send.onclick = () => {
    const value = validate();
    if (value) submit({ answer: value });
  };
  validate();
  actions.append(bytes, send);
  return group;
}

interface Card {
  item: Pending;
  key: string;
  state: ItemState;
  row: HTMLLIElement;
  toggle: HTMLButtonElement;
  title: HTMLElement;
  badge: HTMLElement;
  body: HTMLDivElement;
  status: HTMLParagraphElement;
  retry: HTMLButtonElement;
  pictures: HTMLDivElement;
  detail?: InteractionDetail;
  query?: object;
  error?: string;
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
  function visibility() {
    panel.hidden = banner.hidden || foldedRun === run;
    trigger.setAttribute("aria-expanded", String(!panel.hidden));
  }
  function collapse() {
    foldedRun = run;
    visibility();
    const origin = gateOrigin?.getClientRects().length ? gateOrigin : trigger;
    gateOrigin = undefined;
    origin.focus({ preventScroll: true });
  }
  trigger.onclick = () => {
    gateOrigin = undefined;
    if (!panel.hidden) return collapse();
    foldedRun = undefined;
    visibility();
    panel.focus({ preventScroll: true });
  };
  document.getElementById("collapse-pending")!.onclick = collapse;
  panel.onkeydown = event => {
    if (event.key !== "Escape" || event.isComposing || event.defaultPrevented || event.keyCode === 229) return;
    event.preventDefault();
    collapse();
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
        && ack.capabilities.includes("workflows_view") && ack.capabilities.includes("media_export")) {
      pictures.append(element("p", t("可打开群星进度核对来源。只有已核实的行星生成图可另存。",
        "Check the source in workflow progress. Only verified images generated by a planet can be saved.")));
    }
    card.body.querySelector(".interaction-content")!.append(pictures);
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
    if (!connection.negotiated.capabilities.includes("human_interactions")) return t("本次连接不支持审批与提问，待项只读。",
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

  function expire(card: Card) {
    card.state.retired = true;
    delete card.state.draft;
    cards.delete(card.key);
    clearImages(card);
    if (card.row.contains(document.activeElement)) {
      const next = card.row.nextElementSibling ?? card.row.previousElementSibling;
      (next?.querySelector<HTMLButtonElement>(":scope > button") ?? output).focus({ preventScroll: true });
    }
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

  async function submit(card: Card, detail: InteractionDetail, response: Answer) {
    const { workspace, connection } = session;
    const { state } = card;
    if (panel.hidden || !panel.getClientRects().length || card.body.hidden || card.detail !== detail || !current(card) || readOnlyReason()
      || connection !== connectionAtLoad || connection.status !== "connected" || state.write) return;
    if (!valid(card, detail) || (detail.kind === "approval" && !gateMedia(detail, workspace, connection.negotiated, workflow))) {
      invalidate(card, t("任务路径或准入序号已变化，请重新核实。", "The task path or admission has changed. Check again."));
      return;
    }
    const { tree_id, task_id, id } = detail;
    state.write = "sending";
    card.toggle.focus({ preventScroll: true });
    refresh(card);
    let failure: string | undefined;
    try {
      if ("decision" in response) {
        await answer_approval({ params: { tree_id, task_id, approval_id: id, decision: response.decision } });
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
    if (target?.state !== state) return;
    if (state.retired) expire(target);
    else if (state.write) discardDetails(target);
    else if (failure) target.status.textContent = failure;
    render();
  }

  function discardDetails(card: Card) {
    delete card.query;
    delete card.detail;
    clearImages(card);
    if (card.body.contains(document.activeElement)) card.toggle.focus({ preventScroll: true });
    card.body.querySelector("fieldset")?.remove();
    card.status.textContent = "";
  }

  function invalidate(card: Card, message: string) {
    discardDetails(card);
    card.error = message;
    refresh(card);
  }

  async function load(card: Card) {
    const { state } = card;
    if (card.detail || card.body.hidden || state.reading || state.write === "sending" || state.write === "sent"
      || !current(card) || readOnlyReason()) return;
    const connection = session.connection;
    const request = card.query = {};
    state.reading = true;
    delete card.error;
    if (document.activeElement === card.retry) card.toggle.focus({ preventScroll: true });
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
      const form = fields(detail, response => void submit(card, detail, response), state);
      if (detail.kind === "approval") {
        const review = inspector.reviewButton();
        if (review) form.querySelector(".interaction-content")!.append(review);
      }
      card.body.prepend(form);
      syncImages(card);
      refresh(card);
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
      if (target?.state === state) refresh(target);
    }
  }

  function expand(card: Card) {
    if (!current(card)) return;
    foldedRun = undefined;
    visibility();
    const collapsed = card.state.collapsed;
    card.state.collapsed = false;
    refresh(card);
    if (collapsed) reveal(card.body, "message");
    card.toggle.focus({ preventScroll: true });
    const header = panel.querySelector("header")!.getBoundingClientRect();
    const row = card.row.getBoundingClientRect();
    if (row.top < header.bottom || row.bottom > panel.getBoundingClientRect().bottom) {
      panel.scrollTop += row.top - header.bottom;
    }
  }

  function approval(view: WorkflowSnapshot, id: string) {
    if (view !== workflow || view.workspace !== session.workspace || view.tree_id !== session.selectedTree
      || view.instance_id !== instance || view.state.run_id !== run) return;
    const card = Array.from(cards.values()).find(({ item }) => item.kind === "approval"
      && item.task_id === view.tree_id && item.id === id);
    if (!card || !current(card) || readOnlyReason()) return;
    return () => {
      if (workflow !== view || readOnlyReason()) return;
      gateOrigin = document.querySelector<HTMLElement>("#workflow-gate button")!;
      expand(card);
    };
  }

  function add(item: Pending, key: string, state: ItemState) {
    const row = element("li");
    const toggle = element("button");
    const title = element("strong");
    const badge = element("span", "", "interaction-badge");
    const body = element("div", "", "interaction-body");
    const status = element("p");
    const retry = element("button", t("重新核实", "Check again"));
    const pictures = element("div");
    const card: Card = { item, key, state, row, toggle, title, badge, body, status, retry, pictures };
    row.className = item.kind;
    body.id = "interaction-" + item.id;
    toggle.setAttribute("aria-controls", body.id);
    badge.setAttribute("role", "status");
    status.setAttribute("role", "status");
    retry.hidden = true;
    retry.onclick = () => void load(card);
    const root = item.task_id === session.selectedTree;
    const task = root ? t("根任务", "Root task") : t("子任务", "Subtask");
    toggle.title = task + " " + item.task_id;
    toggle.append(title, element("span", task + (root ? "" : " " + item.task_id.slice(0, 8)) + " · #" + item.id), badge);
    toggle.onclick = () => {
      if (!current(card)) return;
      if (state.collapsed) return expand(card);
      state.collapsed = true;
      toggle.focus({ preventScroll: true });
      refresh(card);
      viewer.update();
    };
    row.onkeydown = event => {
      if (event.key !== "Escape" || event.defaultPrevented || event.isComposing || event.keyCode === 229 || state.collapsed) return;
      event.preventDefault();
      const fold = (event.target as Element).closest("details[open]");
      if (fold) {
        fold.removeAttribute("open");
        fold.querySelector("summary")!.focus({ preventScroll: true });
      } else toggle.click();
    };
    body.append(status, retry);
    row.append(toggle, body);
    items.append(row);
    cards.set(key, card);
    return card;
  }

  function refresh(card: Card) {
    const { state, item, toggle, body, title, badge } = card;
    const gate = workflow?.state.in_flight && workflow.nodes.get(workflow.state.in_flight);
    const human = gate && item.kind === "approval" && gate.interaction_id === item.id && gate.status === "waiting"
      && gate.task_id === item.task_id && gate.run_id === run && workflow?.tree_id === state.tree
      && workflow.workspace === session.workspace && workflow.instance_id === instance && !workflow.pending
      && workflow.state.run_id === run && gate.admission_seq === session.root?.start_seq && item.task_id === state.tree
      && workflow.graph.nodes.some(node => node.node_id === gate.node_id && node.kind === "human_gate");
    const kind = item.kind === "question" ? t("提问", "Question")
      : human ? t("人工门", "Human gate") : t("审批", "Approval");
    if (title.textContent !== kind) title.textContent = kind;
    toggle.setAttribute("aria-expanded", String(!state.collapsed));
    body.hidden = !!state.collapsed;
    const group = body.querySelector("fieldset");
    if (group) {
      group.disabled = !!readOnly || !!state.write;
      if (item.kind === "approval") group.querySelector<HTMLElement>(".interaction-gate")!.hidden = !human;
    }
    const unknown = state.write === "unknown";
    const retry = !readOnly && !card.query && (unknown || !!card.error);
    card.retry.hidden = !retry;
    const label = readOnly ? t("只读", "Read-only")
      : card.query ? t("读取中", "Loading")
      : state.write === "sending" ? t("提交中", "Submitting")
      : state.write === "sent" ? t("已提交", "Submitted")
      : unknown ? t("结果未知", "Unknown")
      : card.error ? t("需核实", "Check required")
      : item.kind === "question" ? t("待回答", "Awaiting answer") : t("待审批", "Awaiting approval");
    if (badge.textContent !== label) badge.textContent = label;
    if (!group || state.write) {
      const message = readOnly || card.query || state.write === "sending" ? ""
        : state.write === "sent" ? t("等待 Core 更新。", "Waiting for Core to update the conversation.")
        : card.error || (unknown ? t("请先核实此待项，切勿重复提交。", "Check this item. Do not resubmit.") : "");
      if (card.status.textContent !== message) card.status.textContent = message;
    }
    if (!readOnly && !state.write && !state.reading && !group && !card.error && !state.collapsed) void load(card);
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
    let approvals = 0;
    for (const card of cards.values()) {
      if (card.item.kind === "approval") approvals++;
      refresh(card);
    }
    const total = cards.size;
    const questions = total - approvals;
    const breakdown = [
      approvals && (approvals + t(" 项审批", approvals === 1 ? " approval" : " approvals")),
      questions && (questions + t(" 个问题", questions === 1 ? " question" : " questions")),
    ].filter(Boolean).join(t("、", ", "));
    const label = t(`待处理 ${total} 项`, `${total} pending`);
    trigger.title = breakdown;
    if (!total && (document.activeElement === trigger || panel.contains(document.activeElement))) output.focus({ preventScroll: true });
    banner.hidden = !total;
    if (!total) {
      gateOrigin = undefined;
      if (session.root || !session.selectedTree) foldedRun = undefined;
    }
    visibility();
    if (count.textContent !== label) count.textContent = label;
    summary.textContent = t("当前轮 · ", "Current turn · ") + breakdown;
    summary.title = run ?? "";
    hint.hidden = !readOnly;
    hint.textContent = readOnly;
  }

  function update(liveRequest = false) {
    const { root, connection } = session;
    const nextInstance = connection.status === "connected" ? connection.negotiated.instance_id : instance;
    const reason = readOnlyReason();
    const reset = generation !== session.generation || workspaceAtLoad !== session.workspace
      || instance !== nextInstance || run !== root?.run_id;
    if (!reset && connectionAtLoad === connection && readOnly === reason && pending === root?.pending) return;
    if (reset) {
      if (instance !== nextInstance || workspaceAtLoad !== session.workspace || root && foldedRun !== root.run_id) foldedRun = undefined;
      if (instance !== nextInstance) states.clear();
      if (items.contains(document.activeElement)) output.focus({ preventScroll: true });
      generation = session.generation;
      workspaceAtLoad = session.workspace;
      instance = nextInstance;
      run = root?.run_id;
      pending = undefined;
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
          if (liveRequest && !reset && !reason) reveal(card.row, "message");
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
