import { answer_approval, answer_question, get_interaction } from "./bridge";
import type { ThreadSession } from "./session";
import type { ApprovalDecision, BridgeError, InteractionDetail, Pending, RootView, Sequence } from "./types";
import "./interactions.css";

type Answer = { decision: ApprovalDecision } | { answer: string };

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

function fields(detail: InteractionDetail, submit: (response: Answer) => void) {
  const group = element("fieldset");
  const path = detail.lineage.map((entry) => `${entry.task_id} (#${entry.admission_seq})`).join(" → ");
  group.append(element("legend", detail.kind === "approval" ? "审批" : detail.multiple ? "提问 · 多选" : "提问 · 单选"),
    element("p", `任务路径（准入序号） · ${path}`, "interaction-path"));
  if (detail.kind === "approval") {
    const actions = element("div", "", "line");
    const deny = element("button", "拒绝");
    const allow = element("button", "允许本次");
    deny.onclick = () => submit({ decision: "deny" });
    allow.onclick = () => submit({ decision: "allow" });
    actions.append(deny, allow);
    group.append(element("p", detail.summary, "interaction-text"),
      element("p", `影响 · ${effects(detail.effects)}（权限位 ${detail.effects}）`), actions);
    return group;
  }

  group.append(element("p", detail.question, "interaction-text"));
  const options = detail.options ?? [];
  const choices = options.map((text) => {
    const input = element("input");
    input.type = detail.multiple ? "checkbox" : "radio";
    input.name = `question-${detail.task_id}-${detail.id}`;
    const label = element("label", "", "interaction-choice");
    label.append(input, element("span", text));
    group.append(label);
    return input;
  });
  const manual = element("label", options.length ? "手输答案（优先于选项）" : "手输答案");
  const input = element("textarea");
  input.autocomplete = "off";
  input.spellcheck = false;
  input.rows = 2;
  manual.append(input);
  const actions = element("div", "", "line");
  const bytes = element("span");
  const send = element("button", "提交回答", "primary");
  const answer = () => input.value || options.filter((_, i) => choices[i].checked).join("; ");
  function validate() {
    const value = answer();
    const size = new TextEncoder().encode(value).byteLength;
    const invalid = /[\uD800-\uDFFF]/u.test(value);
    bytes.textContent = invalid ? "答案须为有效的 UTF-8 文本" : `${size} / 8192 字节`;
    send.disabled = !size || size > 8192 || invalid;
    return send.disabled ? "" : value;
  }
  group.oninput = validate;
  send.onclick = () => {
    const value = validate();
    if (value) submit({ answer: value });
  };
  validate();
  actions.append(send, bytes);
  group.append(manual, actions);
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

export function createInteractions(session: ThreadSession) {
  const panel = document.querySelector<HTMLElement>("#pending")!;
  const count = document.querySelector("#pending-count")!;
  const items = document.querySelector("#items")!;
  const hint = element("p");
  items.before(hint);
  const cards = new Map<string, Card>();
  const learned = new Map<string, Sequence>();
  // Writes can outlive the view that dispatched them, including an A → B → A switch.
  const sending = new Set<string>();
  const reminders = new Map<HTMLElement, string>();
  let generation = -1;
  let instance = "";
  let run: string | undefined;
  let pending: Pending[] | undefined;
  let readOnly = "";
  let active: Card | undefined;
  let query: object | undefined;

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
    if (!connection.negotiated.capabilities.includes("human_interactions")) return "本次连接不支持审批与提问，待项只读。";
    return session.caughtUp ? "" : "正在核实当前轮次，待项只读。";
  }

  function valid(card: Card, detail: InteractionDetail) {
    return matches(session.root!, card.item, detail, new Map([...learned, ...session.admission]));
  }

  function expire(card: Card) {
    card.expired = true;
    card.row.remove();
    if (active === card) active = query = undefined;
  }

  function unknown(detail: InteractionDetail, error: unknown) {
    const note = element("div", "", "interaction-receipt");
    const dismiss = element("button", "已核实，关闭提示");
    dismiss.onclick = () => {
      reminders.delete(note);
      note.remove();
    };
    const kind = detail.kind === "approval" ? "审批" : "回答";
    note.setAttribute("role", "alert");
    note.append(element("p", `${kind} #${detail.id} 的应答结果未知。请重新核实待项，切勿重复提交。
树 ${detail.tree_id} · 轮次 ${detail.run_id} · 任务 ${detail.task_id}
${describe(error)}`), dismiss);
    reminders.set(note, detail.tree_id);
    document.querySelector("main")!.prepend(note);
  }

  async function submit(card: Card, detail: InteractionDetail, response: Answer) {
    if (active !== card || card.detail !== detail || !current(card) || readOnlyReason()
      || card.submitted || sending.has(card.key)) return;
    if (!valid(card, detail)) {
      invalidate(card, "任务路径或准入序号已变化，请重新核实。");
      return;
    }
    const { tree_id, task_id, id } = detail;
    sending.add(card.key);
    card.status.textContent = "正在提交应答…";
    render();
    try {
      if ("decision" in response) {
        await answer_approval({ params: { tree_id, task_id, approval_id: id, decision: response.decision } });
      } else {
        await answer_question({ params: { tree_id, task_id, question_id: id, answer: response.answer } });
      }
      if (current(card)) {
        card.submitted = true;
        card.status.textContent = "已提交，等待 Core 更新。";
      }
    } catch (error) {
      const code = (error as BridgeError)?.code;
      if (code === "run_unresolved") unknown(detail, error);
      if (!current(card)) return;
      if (code === "interaction_not_pending") expire(card);
      else if (code === "run_unresolved") invalidate(card, `应答结果未知，请重新核实。\n${describe(error)}`);
      else card.status.textContent = describe(error);
    } finally {
      sending.delete(card.key);
      render();
    }
  }

  function invalidate(card: Card, message: string) {
    delete card.detail;
    card.body.querySelector("fieldset")?.remove();
    card.status.textContent = message;
    card.retry.hidden = false;
  }

  async function load(card: Card) {
    if (active !== card || !current(card) || readOnlyReason() || sending.has(card.key) || card.submitted) return;
    const request = query = {};
    card.retry.hidden = true;
    card.status.textContent = "正在读取详情…";
    try {
      const { task_id, kind, id } = card.item;
      const detail = await get_interaction({ params: { tree_id: session.selectedTree, task_id, kind, id } });
      if (query !== request || !current(card) || readOnlyReason()) return;
      if (!valid(card, detail)) return invalidate(card, "待项身份或任务路径不符，请重新核实。");
      for (const entry of detail.lineage) learned.set(entry.task_id, entry.admission_seq);
      card.detail = detail;
      card.body.prepend(fields(detail, (response) => void submit(card, detail, response)));
      card.status.textContent = "";
    } catch (error) {
      if (!current(card)) return;
      const code = (error as BridgeError)?.code;
      if (code === "interaction_not_pending") {
        expire(card);
        render();
      } else if (query === request) {
        const hint = code === "run_unresolved" ? "轮次状态未知，请重新核实。\n" : "";
        invalidate(card, hint + describe(error));
      }
    }
  }

  function add(item: Pending, key: string) {
    const row = element("li");
    const toggle = element("button");
    const body = element("div", "", "interaction-body");
    const status = element("p");
    const retry = element("button", "重新核实");
    const card: Card = { item, key, row, toggle, body, status, retry };
    status.setAttribute("role", "status");
    retry.hidden = true;
    retry.onclick = () => void load(card);
    toggle.append(item.kind === "approval" ? "待审批" : "待回答", ` #${item.id}`, element("code", item.task_id));
    toggle.onclick = () => {
      if (!current(card) || readOnlyReason()) return;
      query = undefined;
      active = active === card ? undefined : card;
      render();
      if (active === card && !card.detail) void load(card);
    };
    body.append(status, retry);
    row.append(toggle, body);
    items.append(row);
    cards.set(key, card);
  }

  function render() {
    for (const [note, tree] of reminders) note.hidden = tree !== session.selectedTree;
    panel.hidden = !items.childElementCount;
    count.textContent = String(items.childElementCount);
    if (panel.hidden) return;
    if (readOnly) active = query = undefined;
    hint.hidden = !readOnly;
    hint.textContent = readOnly;
    for (const card of cards.values()) {
      const busy = sending.has(card.key);
      card.toggle.disabled = !!readOnly || (busy && active !== card);
      card.toggle.setAttribute("aria-expanded", String(active === card));
      card.body.hidden = active !== card;
      const group = card.body.querySelector("fieldset");
      if (group) group.disabled = !!readOnly || busy || !!card.submitted;
    }
  }

  return function update() {
    const { root, connection } = session;
    const nextInstance = connection.status === "connected" ? connection.negotiated.instance_id : instance;
    const reason = readOnlyReason();
    if (generation !== session.generation || instance !== nextInstance || run !== root?.run_id) {
      generation = session.generation;
      instance = nextInstance;
      run = root?.run_id;
      active = query = pending = undefined;
      cards.clear();
      learned.clear();
      items.replaceChildren();
    } else if (pending === root?.pending && readOnly === reason) return;
    readOnly = reason;
    if (root && pending !== root.pending) {
      pending = root.pending;
      const keys = new Set<string>();
      for (const item of pending) {
        const key = JSON.stringify([root.tree_id, root.run_id, item.task_id, item.kind, item.id]);
        keys.add(key);
        if (!cards.has(key)) add(item, key);
      }
      for (const [key, card] of cards) {
        if (keys.has(key)) continue;
        expire(card);
        cards.delete(key);
      }
    }
    render();
  };
}
