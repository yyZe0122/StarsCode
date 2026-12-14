import { answer_approval, answer_question, get_interaction } from "./bridge";
import { gateMedia } from "./media-gate";
import { videoMime } from "./types";
import type { MediaViewer } from "./media-view";
import type { WorkflowSnapshot } from "./workflow-stream";
import type { ThreadSession } from "./session";
import type { ApprovalDecision, BridgeError, InteractionDetail, Pending, RootView, Sequence } from "./types";
import "./interactions.css";

type Answer = { decision: ApprovalDecision } | { answer: string };
type QuestionDraft = { tree: string; text: string; selected: number[]; lineage: string };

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
  return [code, request_id && `请求 ID ${request_id}`, detail].filter(Boolean).join(" · ");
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
  const labels = ["写入文件", "执行命令", "调用 MCP", "启动子任务"].filter((_, i) => bits & (1 << i));
  if (bits & ~15) labels.push(`未知影响 0x${(bits & ~15).toString(16)}`);
  return labels.join("、") || "无";
}

function fields(detail: InteractionDetail, submit: (response: Answer) => void,
  drafts: Map<string, QuestionDraft>, key: string) {
  const group = element("fieldset");
  const content = element("div", "", "interaction-content");
  const actions = element("div", "", "line");
  const path = element("p", "任务路径（准入序号） ", "interaction-path");
  for (const { task_id, admission_seq } of detail.lineage) {
    if (path.childElementCount) path.append(" → ");
    path.append(element("code", task_id), ` #${admission_seq}`);
  }
  content.tabIndex = 0;
  group.setAttribute("aria-label", detail.kind === "approval" ? "审批" : "回答问题");
  group.append(content, actions);
  if (detail.kind === "approval") {
    const impact = element("p", `影响 · ${effects(detail.effects)}`, "interaction-effects");
    impact.append(element("span", `（权限位 ${detail.effects}）`));
    content.append(impact, element("p", detail.summary, "interaction-text"), path);
    const deny = element("button", "拒绝");
    const allow = element("button", "允许本次");
    deny.onclick = () => submit({ decision: "deny" });
    allow.onclick = () => submit({ decision: "allow" });
    actions.append(deny, allow);
    return group;
  }

  content.append(element("p", detail.question, "interaction-text"));
  const lineage = detail.lineage.map(entry => entry.task_id + "/" + entry.admission_seq).join(">");
  const saved = drafts.get(key);
  const draft = saved?.lineage === lineage ? saved : undefined;
  const options = detail.options ?? [];
  const choices = options.map((text, index) => {
    const input = element("input");
    input.type = detail.multiple ? "checkbox" : "radio";
    input.name = `question-${detail.task_id}-${detail.id}`;
    input.checked = draft?.selected.includes(index) ?? false;
    const label = element("label", "", "interaction-choice");
    label.append(input, element("span", text));
    content.append(label);
    return input;
  });
  const manual = element("label", options.length ? "手输答案优先于选项" : "手输答案", "interaction-manual");
  const input = element("textarea");
  input.value = draft?.text ?? "";
  input.autocomplete = "off";
  input.spellcheck = false;
  input.rows = 2;
  manual.append(input);
  content.append(manual, path);
  const bytes = element("span");
  const send = element("button", "提交回答", "primary");
  const answer = () => input.value || options.filter((_, i) => choices[i].checked).join("; ");
  function validate() {
    const value = answer();
    const size = new TextEncoder().encode(value).byteLength;
    const invalid = /[\uD800-\uDFFF]/u.test(value);
    bytes.textContent = invalid ? "答案须为有效的 UTF-8 文本" : `${size} / 8192 字节`;
    bytes.classList.toggle("invalid", invalid || size > 8192);
    send.disabled = !size || size > 8192 || invalid;
    return send.disabled ? "" : value;
  }
  group.oninput = () => {
    const selected = choices.flatMap((option, index) => option.checked ? [index] : []);
    if (input.value || selected.length) drafts.set(key, { tree: detail.tree_id, text: input.value, selected, lineage });
    else drafts.delete(key);
    validate();
  };
  send.onclick = () => {
    const value = validate();
    if (value) submit({ answer: value });
  };
  validate();
  if (options.length) actions.append(element("span", detail.multiple ? "可多选" : "单选"));
  actions.append(bytes, send);
  return group;
}

interface Card {
  item: Pending;
  key: string;
  row: HTMLLIElement;
  toggle: HTMLButtonElement;
  body: HTMLDivElement;
  status: HTMLParagraphElement;
  retry: HTMLButtonElement;
  detail?: InteractionDetail;
  submitted?: boolean;
  expired?: boolean;
}

export function createInteractions(session: ThreadSession, viewer: MediaViewer) {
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
  // Reopening a tree requires fresh details. Only the user's unsubmitted
  // input survives, keyed by the exact question in this Core instance.
  const drafts = new Map<string, QuestionDraft>();
  const learned = new Map<string, Sequence>();
  // Writes can outlive the view that dispatched them, including an A → B → A switch.
  const sending = new Set<string>();
  const reminders = new Map<HTMLElement, { tree: string; workspace: string }>();
  let generation = -1;
  let instance = "";
  let run: string | undefined;
  let pending: Pending[] | undefined;
  let readOnly = "";
  let active: Card | undefined;
  let query: object | undefined;
  let workflow: WorkflowSnapshot | undefined;
  let displayed: InteractionDetail | undefined;
  let connectionAtLoad = session.connection;
  const pictures = element("div");
  trigger.onclick = () => {
    const target = active?.toggle ?? items.querySelector<HTMLButtonElement>("li > button:enabled");
    if (target && !target.disabled && !active && items.childElementCount === 1) return target.click();
    const focus = !target || target.disabled ? panel : target;
    focus.focus({ preventScroll: true });
    focus.scrollIntoView({ block: "center" });
  };

  function clearImages() {
    displayed = undefined;
    pictures.remove();
    pictures.replaceChildren();
    viewer.update();
  }

  function syncImages() {
    const card = active;
    const detail = card?.detail;
    const { connection } = session;
    const source = workflow;
    if (!card || !current(card) || detail?.kind !== "approval" || (!detail.media && !source) || readOnlyReason()
      || session.deleteBlocked || connection.status !== "connected" || connection !== connectionAtLoad
      || card.submitted || sending.has(card.key)) {
      if (displayed) clearImages();
      return;
    }
    if (displayed === detail) return;
    clearImages();
    const ack = connection.negotiated;
    const media = valid(card, detail) && gateMedia(detail, session.workspace, ack, source);
    if (!media) {
      invalidate(card, "待审版本与当前调用或执行图不符，请重新核实。");
      return;
    }
    if (!media.length) return;
    displayed = detail;
    for (const { ref, label, generated } of media) {
      pictures.append(viewer.row(ref, label, generated, ack));
    }
    if (!source && media.some(item => !videoMime(item.ref.mime))
        && ack.capabilities.includes("workflows_view") && ack.capabilities.includes("media_export")) {
      pictures.append(element("p", "可打开群星进度核对来源。只有已核实的行星生成图可另存。"));
    }
    card.body.querySelector(".interaction-content")!.append(pictures);
  }

  function progress(view: WorkflowSnapshot | undefined) {
    if (view === workflow) return;
    const previous = workflow;
    workflow = view;
    clearImages();
    // A lost lease retires every ordinary pending item in that run, even
    // when our first graph snapshot already carried the resolution request.
    if (view?.pending?.kind === "lost_run" && view.workspace === session.workspace
      && view.tree_id === session.selectedTree && view.instance_id === instance && view.pending.run_id === run) {
      for (const card of cards.values()) if (!card.expired) expire(card);
      render();
      return;
    }
    // A graph delta may retire a gate before its ordinary tree event arrives.
    const old = previous?.state.in_flight && previous.nodes.get(previous.state.in_flight);
    const next = view?.state.in_flight && view.nodes.get(view.state.in_flight);
    if (view && previous && old && old.status === "waiting" && view.workspace === previous.workspace
      && view.tree_id === previous.tree_id && view.instance_id === previous.instance_id
      && (!next || next.status !== "waiting" || view.pending || next.interaction_id !== old.interaction_id)) {
      for (const card of cards.values()) {
        if (!card.expired && card.item.kind === "approval" && run === old.run_id
          && card.item.task_id === old.task_id && card.item.id === old.interaction_id) expire(card);
      }
      render();
    } else syncImages();
  }

  function current(card: Card) {
    const { root, connection } = session;
    // The bridge can settle a write during a disconnect. Keep its original
    // card locked even then. Reading details and sending also require a live view.
    return generation === session.generation && (connection.status !== "connected"
      || connection.negotiated.instance_id === instance) && root?.tree_id === session.selectedTree
      && root.run_id === run && root.state === "running" && cards.get(card.key) === card
      && !card.expired && root.pending.some((item) => sameItem(item, card.item));
  }

  function readOnlyReason() {
    const { connection } = session;
    if (connection.status !== "connected") return "连接已断开，待项只读。";
    if (session.deleteBlocked) return "正在核实会话删除结果，待项只读。";
    if (!connection.negotiated.capabilities.includes("human_interactions")) return "本次连接不支持审批与提问，待项只读。";
    return session.caughtUp ? "" : "正在核实当前轮次，待项只读。";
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
    card.expired = true;
    drafts.delete(card.key);
    if (displayed && displayed === card.detail) clearImages();
    if (card.row.contains(document.activeElement)) {
      const next = card.row.nextElementSibling ?? card.row.previousElementSibling;
      (next?.querySelector<HTMLButtonElement>(":scope > button:enabled") ?? panel).focus();
    }
    card.row.remove();
    if (active === card) active = query = undefined;
  }

  function unknown(detail: InteractionDetail, workspace: string, core: string, error: unknown) {
    const note = element("div", "", "interaction-receipt");
    const dismiss = element("button", "已核实，关闭提示");
    dismiss.onclick = () => {
      if (note.contains(document.activeElement)) {
        (banner.hidden ? output : trigger).focus();
      }
      reminders.delete(note);
      note.remove();
    };
    const kind = detail.kind === "approval" ? "审批" : "回答";
    note.setAttribute("role", "alert");
    note.tabIndex = 0;
    note.append(element("p", `${kind} #${detail.id} 应答结果未知。请核实待项，切勿重复提交。
${describe(error)}
实例 ${core} · 树 ${detail.tree_id} · 轮次 ${detail.run_id} · 任务 ${detail.task_id}`), dismiss);
    reminders.set(note, { tree: detail.tree_id, workspace });
    receipts.append(note);
  }

  async function submit(card: Card, detail: InteractionDetail, response: Answer) {
    if (panel.hidden || active !== card || card.detail !== detail || !current(card) || readOnlyReason()
      || session.connection !== connectionAtLoad
      || card.submitted || sending.has(card.key)) return;
    const { workspace, connection } = session;
    if (connection.status !== "connected") return;
    if (!valid(card, detail) || (detail.kind === "approval" && !gateMedia(detail, workspace, connection.negotiated, workflow))) {
      invalidate(card, "任务路径或准入序号已变化，请重新核实。");
      return;
    }
    const { tree_id, task_id, id } = detail;
    // The same pending item can be mounted again while its receipt is in flight.
    const mounted = () => {
      const node = cards.get(card.key);
      return node && current(node) ? node : undefined;
    };
    sending.add(card.key);
    card.toggle.focus({ preventScroll: true });
    card.status.textContent = "正在提交应答…";
    render();
    try {
      if ("decision" in response) {
        await answer_approval({ params: { tree_id, task_id, approval_id: id, decision: response.decision } });
      } else {
        await answer_question({ params: { tree_id, task_id, question_id: id, answer: response.answer } });
        drafts.delete(card.key);
      }
      const target = mounted();
      if (target) {
        target.submitted = true;
        target.retry.hidden = true;
        target.status.textContent = "已提交，等待 Core 更新。";
      }
    } catch (error) {
      const code = (error as BridgeError)?.code;
      if (code === "run_unresolved" && !session.isRemoved(tree_id)) unknown(detail, workspace, connection.negotiated.instance_id, error);
      const target = mounted();
      if (!target) return;
      if (code === "interaction_not_pending") expire(target);
      else if (code === "run_unresolved") invalidate(target, `应答结果未知，请重新核实。\n${describe(error)}`);
      else target.status.textContent = describe(error);
    } finally {
      sending.delete(card.key);
      render();
    }
  }

  function invalidate(card: Card, message: string) {
    if (displayed && displayed === card.detail) clearImages();
    delete card.detail;
    if (card.body.contains(document.activeElement)) card.toggle.focus({ preventScroll: true });
    card.body.querySelector("fieldset")?.remove();
    card.status.textContent = message;
    card.retry.hidden = false;
  }

  async function load(card: Card) {
    if (active !== card || !current(card) || readOnlyReason() || sending.has(card.key) || card.submitted) return;
    const request = query = {};
    const connection = session.connection;
    if (document.activeElement === card.retry) card.toggle.focus({ preventScroll: true });
    card.retry.hidden = true;
    card.status.textContent = "正在读取详情…";
    try {
      const { task_id, kind, id } = card.item;
      const detail = await get_interaction({ params: { tree_id: session.selectedTree, task_id, kind, id } });
      if (connection !== session.connection || query !== request || !current(card) || readOnlyReason()) return;
      if (!valid(card, detail)) return invalidate(card, "待项身份或任务路径不符，请重新核实。");
      for (const entry of detail.lineage) learned.set(entry.task_id, entry.admission_seq);
      card.detail = detail;
      card.body.prepend(fields(detail, (response) => void submit(card, detail, response), drafts, card.key));
      card.status.textContent = "";
      syncImages();
      // The form arrives after the toggle was focused. Reveal the complete
      // row when it fits, without moving readers who already left the card.
      if (active === card && document.activeElement === card.toggle) reveal(card);
    } catch (error) {
      if (!current(card) || connection !== session.connection || query !== request) return;
      const code = (error as BridgeError)?.code;
      if (code === "interaction_not_pending") {
        expire(card);
        render();
      } else if (query === request && !readOnlyReason()) {
        const hint = code === "run_unresolved" ? "轮次状态未知，请重新核实。\n" : "";
        invalidate(card, hint + describe(error));
      }
    }
  }

  function reveal(card: Card) {
    card.row.scrollIntoView({ block: card.row.offsetHeight > output.clientHeight ? "start" : "nearest" });
  }

  function expand(card: Card) {
    if (active !== card) {
      query = undefined;
      active = card;
      render();
      if (!card.detail) void load(card);
    }
    card.toggle.focus({ preventScroll: true });
    reveal(card);
  }

  function approval(view: WorkflowSnapshot, id: string) {
    if (view !== workflow || view.workspace !== session.workspace || view.tree_id !== session.selectedTree
      || view.instance_id !== instance || view.state.run_id !== run) return;
    const card = Array.from(cards.values()).find(({ item }) => item.kind === "approval"
      && item.task_id === view.tree_id && item.id === id);
    if (!card || !current(card) || readOnlyReason() || card.submitted || sending.has(card.key)) return;
    return () => {
      if (workflow !== view || !current(card) || readOnlyReason()) return;
      expand(card);
      syncImages();
    };
  }

  function add(item: Pending, key: string) {
    const row = element("li");
    const toggle = element("button");
    const body = element("div", "", "interaction-body");
    const status = element("p");
    const retry = element("button", "重新核实");
    const card: Card = { item, key, row, toggle, body, status, retry };
    body.id = `interaction-${item.id}`;
    toggle.setAttribute("aria-controls", body.id);
    status.setAttribute("role", "status");
    retry.hidden = true;
    retry.onclick = () => void load(card);
    const task = item.task_id === session.selectedTree ? "根任务" : "子任务";
    toggle.title = `${task} ${item.task_id}`;
    toggle.append(item.kind === "approval" ? "待审批" : "待回答", ` #${item.id}`, element("span", task));
    if (item.task_id !== session.selectedTree) toggle.append(element("code", item.task_id));
    toggle.onclick = () => {
      if (!current(card) || readOnlyReason()) return;
      if (active !== card) return expand(card);
      active = query = undefined;
      render();
      if (toggle.disabled) panel.focus();
      else toggle.focus();
    };
    row.onkeydown = (event) => {
      if (event.key !== "Escape" || event.isComposing || active !== card) return;
      event.preventDefault();
      if (!event.repeat) toggle.click();
    };
    body.append(status, retry);
    row.append(toggle, body);
    items.append(row);
    cards.set(key, card);
  }

  function render() {
    for (const [note, target] of reminders) {
      note.hidden = target.tree !== session.selectedTree
        || (target.workspace !== session.workspace && target.tree !== session.root?.tree_id);
    }
    const total = items.childElementCount;
    let approvals = 0;
    for (const card of cards.values()) {
      if (!card.expired && card.item.kind === "approval") approvals++;
    }
    const kinds = [approvals && `${approvals} 项审批`, total > approvals && `${total - approvals} 个问题`];
    const breakdown = kinds.filter(Boolean).join("、");
    const label = `${total} · 当前轮 ${breakdown}`;
    if (!total && document.activeElement === trigger) document.getElementById("inspect")!.focus();
    panel.hidden = banner.hidden = !total;
    if (count.textContent !== label) count.textContent = label;
    summary.textContent = `当前轮 · ${breakdown}`;
    summary.title = run ?? "";
    if (readOnly) {
      if (items.contains(document.activeElement)) panel.focus({ preventScroll: true });
      active = query = undefined;
    }
    hint.hidden = !readOnly;
    items.tabIndex = readOnly ? 0 : -1;
    hint.textContent = readOnly;
    for (const card of cards.values()) {
      const busy = sending.has(card.key);
      card.toggle.disabled = !!readOnly || (busy && active !== card);
      card.toggle.setAttribute("aria-expanded", String(active === card));
      card.body.hidden = active !== card;
      const group = card.body.querySelector("fieldset");
      if (group) group.disabled = !!readOnly || busy || !!card.submitted;
    }
    syncImages();
  }

  function update() {
    const { root, connection } = session;
    const nextInstance = connection.status === "connected" ? connection.negotiated.instance_id : instance;
    const reason = readOnlyReason();
    if (generation !== session.generation || instance !== nextInstance || run !== root?.run_id) {
      clearImages();
      if (instance !== nextInstance) drafts.clear();
      if (items.contains(document.activeElement)) panel.focus({ preventScroll: true });
      connectionAtLoad = connection;
      generation = session.generation;
      instance = nextInstance;
      run = root?.run_id;
      active = query = pending = undefined;
      cards.clear();
      learned.clear();
      items.replaceChildren();
    } else if (connectionAtLoad !== connection) {
      connectionAtLoad = connection;
      query = undefined;
      for (const card of cards.values()) {
        if (card.detail || active === card) invalidate(card, "连接已变化，请重新核实。");
        if (card.submitted) {
          card.status.textContent = "已提交，等待 Core 更新。";
          card.retry.hidden = true;
        }
      }
    } else if (pending === root?.pending && readOnly === reason) return syncImages();
    readOnly = reason;
    if (root && pending !== root.pending) {
      pending = root.pending;
      const keys = new Set<string>();
      for (const item of pending) {
        // Core already checked this tree's workspace identity. Path aliases
        // must share the same draft and in-flight submission lock.
        const key = JSON.stringify([instance, root.tree_id, root.run_id, item.task_id, item.kind, item.id]);
        keys.add(key);
        if (!cards.has(key)) add(item, key);
      }
      for (const [key, card] of cards) {
        if (keys.has(key)) continue;
        expire(card);
        cards.delete(key);
      }
      for (const [key, draft] of drafts) {
        if (draft.tree === root.tree_id && !keys.has(key)) drafts.delete(key);
      }
    }
    render();
  }

  function forgetTree(tree: string) {
    for (const [key, draft] of drafts) if (draft.tree === tree) drafts.delete(key);
    for (const [note, target] of reminders) if (target.tree === tree) {
      reminders.delete(note);
      note.remove();
    }
  }
  return { update, progress, approval, forgetTree };
}
