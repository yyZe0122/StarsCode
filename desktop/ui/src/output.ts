import { t, locale } from "./i18n";
import { candidateNotice } from "./candidate-notice";
import { createChoice, type ChoiceItem } from "./choice";
import {
  hasInputHistory, HistoryWindow, LiveTail, mediaHistory, modelFallbackNotice, readFinishMedia, readRunStart, readSteer, rootRecord,
  type Direction, type RunFinish, type RunStart,
} from "./history";
import { InputMessages } from "./history-input";
import { MarkdownReply } from "./markdown";
import { reveal } from "./motion";
import { ReplyActivity } from "./reply-activity";
import { ToolActivity } from "./tool-activity";
import type { MediaViewer } from "./media-view";
import type { ThreadSession } from "./session";
import { showState } from "./tree";
import { modelHint } from "./turn";
import type { BridgeError, Negotiated, RootHistoryRecord, RootReply, Sequence, TreeEvent } from "./types";

const viewport = document.querySelector<HTMLElement>("#output-scroll")!;
const transcript = document.getElementById("transcript")!;
const cards = document.getElementById("conversation-cards")!;
const older = document.querySelector<HTMLButtonElement>("#history-older")!;
const newer = document.querySelector<HTMLButtonElement>("#history-newer")!;
const latest = document.querySelector<HTMLButtonElement>("#output-latest")!;
const search = document.querySelector<HTMLDetailsElement>("#history-search")!;
const form = document.querySelector<HTMLFormElement>("#history-form")!;
const runInput = document.querySelector<HTMLInputElement>("#history-run")!;
const status = document.querySelector<HTMLElement>("#history-status")!;
const scope = document.querySelector<HTMLElement>("#history-scope")!;
const pinnedId = document.querySelector<HTMLElement>("#history-id")!;

type Excerpt = RootReply & { run_id: string };
type Fold = { open: boolean; revision: number };

// Expose only IDs in the current, bounded output window. Handoff can also
// look up newer live turns. History itself retains the original fixed head.
const turns = new WeakMap<ThreadSession, (live: boolean) => ChoiceItem[]>();

export function loadedTurns(session: ThreadSession, live: boolean) {
  return turns.get(session)?.(live) ?? [];
}

function line(className: string, text: string) {
  const item = document.createElement("p");
  item.className = className;
  item.textContent = text;
  return item;
}

function atBottom() {
  return viewport.scrollHeight - viewport.scrollTop - viewport.clientHeight <= 1;
}

function readingCard() {
  const { top, bottom } = viewport.getBoundingClientRect();
  const rect = cards.getBoundingClientRect();
  // A sliver of the cards at the bottom does not mean the reader has
  // stopped reading the transcript above them.
  if (rect.top > top && !cards.contains(document.activeElement)) return;
  return rect.height && rect.top < bottom && rect.bottom > top ? { offset: rect.top - top } : undefined;
}

function restoreCards(anchor: { offset: number }) {
  viewport.scrollTop += cards.getBoundingClientRect().top - viewport.getBoundingClientRect().top - anchor.offset;
}

// The scroll observer runs after layout. Capture the reader's position before
// an asynchronous form or a newly arrived item can resize the conversation.
let followBottom = true;

function following() {
  return !latest.classList.contains("return-live") && !cards.contains(document.activeElement)
    && (viewport.clientHeight ? atBottom() : followBottom);
}

// Docking the diff can reflow the entire transcript. Keep the first visible
// line or card in place without moving focus or changing the history window.
export function resizeConversation(change: () => void) {
  const follow = following();
  const top = viewport.getBoundingClientRect().top;
  const anchor = follow ? undefined : Array.from(viewport.querySelectorAll(".md-line, #transcript > :not(.output-body), #items > li, .chat-card:not(#pending-view)"))
    .find(node => node.getBoundingClientRect().bottom > top);
  const before = anchor?.getBoundingClientRect().top;
  change();
  if (follow) viewport.scrollTop = viewport.scrollHeight;
  else if (anchor && before !== undefined) viewport.scrollTop += anchor.getBoundingClientRect().top - before;
  followBottom = following();
}

export function resizePending(change: () => HTMLElement | undefined) {
  const follow = following();
  const { top, bottom } = viewport.getBoundingClientRect();
  // Scrolling up to read the transcript leaves keyboard focus on the form.
  const visible = (row: Element) => {
    const rect = row.getBoundingClientRect();
    return rect.height > 0 && rect.top < bottom && rect.bottom > top;
  };
  const selector = "#items > li, .steer-row";
  const focused = document.activeElement?.closest(selector);
  const anchor = follow ? undefined : focused && visible(focused) ? focused
    : Array.from(cards.querySelectorAll(selector)).find(visible);
  const before = anchor?.getBoundingClientRect().top;
  const first = change();
  if (follow && first?.isConnected) {
    // For a tall card start at the question, never at the submit button.
    viewport.scrollTop += first.getBoundingClientRect().top - viewport.getBoundingClientRect().top;
  } else if (anchor?.isConnected && before !== undefined) {
    viewport.scrollTop += anchor.getBoundingClientRect().top - before;
  }
  followBottom = following();
}

// A sequence identifies one source within this generation's tree. A text
// block can start on a different page after a prepend or an eviction.
class OutputList {
  readonly replyActivity: ReplyActivity;
  inputs: InputMessages | undefined;
  mediaAck: Negotiated | undefined;
  readonly checked = new WeakSet<RootHistoryRecord>();
  private mediaRows = new WeakMap<RunFinish, HTMLElement>();
  private readonly sources = new Map<Sequence, HTMLElement>();
  private readonly delivered = new Set<string>();
  private readonly folds = new Map<Sequence, Fold>();
  private revision = 0;
  private run = "";
  private start?: RunStart;
  private last: RootHistoryRecord | undefined;
  private reply?: MarkdownReply;
  private activity?: ToolActivity;

  constructor(private readonly viewer: MediaViewer, session: ThreadSession) {
    this.replyActivity = new ReplyActivity(session, cards, change => this.resize(change, following()));
  }

  bindMedia(ack: Negotiated | undefined) {
    this.mediaAck = ack;
    this.mediaRows = new WeakMap();
  }

  missingMedia = (row: RootHistoryRecord): row is RunFinish =>
    row.type === "run.finished" && row.state === "completed" && !this.checked.has(row);

  private picture(row: RunFinish) {
    if (!this.mediaAck) return;
    let node = this.mediaRows.get(row);
    if (!node && row.media) {
      node = this.viewer.row(row.media, t("本轮生成图", "Image generated in this turn"), true, this.mediaAck);
      node.querySelectorAll("button").forEach((button, i) => { button.dataset.anchor = row.seq + "-media-" + i; });
      this.mediaRows.set(row, node);
    }
    return node;
  }

  finishMedia(row: RunFinish, failed = false) {
    this.checked.add(row);
    if (failed) this.mediaRows.set(row, line("output-note", t("未能核实本轮图片，可重新打开会话查看历史。",
      "Could not verify this turn's image. Reopen the conversation to view history.")));
    const end = this.sources.get(row.seq);
    const node = this.picture(row);
    if (end && node) this.resize(() => end.after(node), following());
  }

  clear() {
    this.replyActivity.clear();
    this.inputs = undefined;
    this.bindMedia(undefined);
    this.folds.clear();
    this.clearRows();
  }

  private clearRows() {
    transcript.replaceChildren();
    this.sources.clear();
    this.delivered.clear();
    this.run = "";
    delete this.start;
    this.last = undefined;
    delete this.reply;
    delete this.activity;
  }

  private position(node: HTMLElement) {
    const visible = node.closest("details:not([open])") ?? node;
    return visible.getBoundingClientRect();
  }

  anchor() {
    const { top, bottom } = viewport.getBoundingClientRect();
    let preceding;
    for (const [seq, node] of this.sources) {
      const box = this.position(node);
      // One delta may contain several fenced blocks beyond its first span.
      if (box.bottom <= top) preceding = { seq, offset: box.top - top };
      if (box.top >= bottom) break;
      if (box.bottom > top && box.top < bottom) return { seq, offset: box.top - top };
    }
    return preceding;
  }

  resize(change: () => void, follow = false) {
    const card = !follow && readingCard();
    const anchor = follow || card ? undefined : this.anchor();
    change();
    if (follow) viewport.scrollTop = viewport.scrollHeight;
    else if (card) restoreCards(card);
    else if (anchor) {
      const source = this.sources.get(anchor.seq)!;
      viewport.scrollTop += this.position(source).top - viewport.getBoundingClientRect().top - anchor.offset;
    }
  }

  replaceInput(record: RunStart) {
    const pending = this.sources.get(record.seq);
    if (!pending) return;
    const row = this.inputs!.render(record);
    this.resize(() => {
      pending.replaceWith(row);
      this.sources.set(record.seq, row);
    }, following());
  }

  private readingAnchor(history: HistoryWindow, excerpt: Excerpt) {
    const body = transcript.querySelector(".output-excerpt");
    if (!body || !excerpt.text) return this.anchor();
    const { top } = viewport.getBoundingClientRect();
    if (body.getBoundingClientRect().bottom <= top) return this.anchor();
    if (!history.ready) return { scrollTop: viewport.scrollTop };

    // Markdown delimiters do not occupy text nodes. Locate the visible
    // source line in the raw excerpt, then map it to the loaded deltas.
    const deltas = history.pages[0]?.records.filter(record =>
      record.run_id === excerpt.run_id && record.type === "delta" && record.text) ?? [];
    if (!deltas.length) return { scrollTop: 0 };
    const text = deltas.map(record => record.text).join("");
    let start = excerpt.truncated ? 0 : excerpt.text.length - text.length;
    if (start >= 0 && text.startsWith(excerpt.text.slice(start))) {
      const lines = Array.from(body.querySelectorAll(".md-line"));
      const index = lines.findIndex(node => node.getBoundingClientRect().bottom > top);
      if (index >= 0) {
        const offset = lines[index].getBoundingClientRect().top - top;
        const position = excerpt.text.split("\n", index).reduce((n, line) => n + line.length + 1, 0);
        for (const record of deltas) {
          start += record.text!.length;
          if (start > position) return { seq: record.seq, offset };
        }
      }
    }
    return { seq: deltas[0].seq, offset: 0 };
  }

  private remember() {
    const revision = ++this.revision;
    const focus: Sequence[] = [];
    for (const [seq, node] of this.sources) {
      const fold = node.closest("details");
      if (!fold) continue;
      if (fold.contains(document.activeElement)) focus.push(seq);
      if (fold.classList.contains("output-user")) continue;
      if (fold.open !== (this.folds.get(seq)?.open ?? false)) {
        this.folds.set(seq, { open: fold.open, revision });
      }
    }
    return focus;
  }

  private restore() {
    // Parts of a single thinking block may have been folded separately
    // before loading the intervening pages. The latest choice wins.
    const choices = new Map<HTMLDetailsElement, Fold>();
    for (const [seq, node] of this.sources) {
      const state = this.folds.get(seq);
      if (!state) continue;
      const fold = node.closest("details")!;
      if (state.revision > (choices.get(fold)?.revision ?? 0)) choices.set(fold, state);
    }
    for (const [fold, state] of choices) fold.open = state.open;
  }

  rebuild(history: HistoryWindow, live: LiveTail, excerpt: Excerpt, follow: boolean) {
    const card = !follow && readingCard();
    const anchor = follow || card ? undefined : this.readingAnchor(history, excerpt);
    const focus = this.remember();
    const focused = transcript.contains(document.activeElement) ? (document.activeElement as HTMLElement).dataset.anchor : undefined;
    const offsets = new Map<string, number>();
    transcript.querySelectorAll<HTMLElement>("pre, .md-table").forEach(block => {
      if (block.scrollLeft) offsets.set(block.dataset.anchor!, block.scrollLeft);
    });
    this.clearRows();
    if (!history.ready && (excerpt.text || excerpt.truncated)) {
      this.run = excerpt.run_id;
      const label = excerpt.truncated ? t("回复节选 · 已截断", "Reply excerpt · Truncated") : t("回复节选", "Reply excerpt");
      const reply = new MarkdownReply();
      reply.body.classList.add("output-excerpt");
      reply.append(excerpt.run_id, excerpt.text);
      transcript.append(this.heading(excerpt.run_id, label), reply.body);
    }
    for (const page of history.pages) {
      for (const record of page.records) this.append(record);
    }
    if (!history.base.run_id && !history.newer) {
      if (live.truncated) {
        const first = BigInt(live.records[0].seq);
        for (const seq of this.folds.keys()) {
          if (BigInt(seq) > BigInt(history.base.head_seq) && BigInt(seq) < first) this.folds.delete(seq);
        }
        transcript.append(line("output-note", t("较早的实时输出已截断，重新打开会话可读取历史。",
          "Earlier live output was truncated. Reopen the conversation to read the history.")));
        this.last = undefined;
        delete this.activity;
      }
      for (const record of live.records) this.append(record);
    }
    this.inputs?.prune();
    this.viewer.update();
    this.restore();
    let target: HTMLElement | undefined;
    transcript.querySelectorAll<HTMLElement>("[data-anchor]").forEach(node => {
      const key = node.dataset.anchor!;
      if (key === focused) target = node;
      if (offsets.has(key)) node.scrollLeft = offsets.get(key)!;
    });
    if (focus.length || focused) {
      const source = focus.map(seq => this.sources.get(seq)).find(Boolean);
      const summary = source?.closest("details")?.querySelector("summary");
      (target ?? summary ?? viewport).focus({ preventScroll: true });
    }
    if (follow) viewport.scrollTop = viewport.scrollHeight;
    else if (card) restoreCards(card);
    else if (anchor && "scrollTop" in anchor) viewport.scrollTop = anchor.scrollTop;
    else if (anchor) {
      const source = this.sources.get(anchor.seq);
      if (source) {
        viewport.scrollTop += this.position(source).top - viewport.getBoundingClientRect().top - anchor.offset;
        return;
      }
      const last = history.pages.at(-1)?.next_after_seq;
      viewport.scrollTop = last && history.newer && BigInt(anchor.seq) > BigInt(last) ? viewport.scrollHeight : 0;
    }
  }

  renderedAfter(seq: Sequence) {
    return this.last && BigInt(this.last.seq) > BigInt(seq);
  }

  finishTime(row: RunFinish) {
    const duration = this.replyActivity.duration(row, this.start);
    const end = this.sources.get(row.seq);
    if (end && duration) this.resize(() => end.append(" · " + duration), following());
  }

  append(record: RootHistoryRecord, fresh = false) {
    const { seq, type, text, run_id } = record;
    if (type === "steer.applied" && this.delivered.has(record.steer_id)) return;
    const previous = this.last;
    if (record === previous) {
      // LiveTail extended the last text chunk in place.
      this.reply!.append(seq, text!);
      return;
    }
    if (this.run !== run_id) {
      this.run = run_id;
      const time = new Date(record.at).toLocaleString(locale, {
        month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false,
      });
      const heading = this.heading(run_id, time);
      if (record.type === "run.started") {
        this.start = record;
        const input = this.inputs?.render(record);
        if (input) {
          transcript.append(input);
          if (fresh) reveal(input, "message");
        }
        this.sources.set(seq, input ?? heading);
      }
      transcript.append(heading);
    }
    this.last = record;
    if (type !== "tool_start" && type !== "tool_progress" && type !== "tool_end") delete this.activity;
    if (record.candidate) {
      const notice = candidateNotice(record.candidate);
      // Keep the original input placeholder as the admission's replacement target.
      if (type === "candidate.switched") this.sources.set(seq, notice);
      transcript.append(notice);
    }
    if (type === "candidate.switched") return;
    if (type === "steer.applied") {
      if (this.inputs) {
        this.delivered.add(record.steer_id);
        const card = this.inputs.render(record);
        this.sources.set(seq, card);
        transcript.append(card);
        if (fresh) reveal(card, "message");
      }
      return;
    }
    if (type === "run.started" || type === "assistant_end") return;
    if (type === "model_fallback") {
      const notice = modelFallbackNotice(text);
      this.sources.set(seq, notice);
      transcript.append(notice);
      return;
    }
    if (type === "run.finished") {
      const end = line("state output-end", "");
      showState(end, record.state!);
      const duration = this.replyActivity.duration(record, this.start);
      if (duration) end.append(" · " + duration);
      this.sources.set(seq, end);
      transcript.append(end);
      if (record.reason) transcript.append(line("failure", modelHint(record.reason)));
      const picture = this.picture(record);
      if (picture) transcript.append(picture);
      return;
    }
    if (type === "delta" || type === "thinking") {
      if (previous?.type !== type || previous.run_id !== run_id) {
        this.reply = new MarkdownReply();
        const node = type === "thinking" ? this.disclosure(t("思考", "Thinking"), this.reply.body) : this.reply.body;
        if (type === "delta") transcript.append(node);
        if (fresh) reveal(node, "message");
      }
      this.sources.set(seq, this.reply!.append(seq, text ?? ""));
      return;
    }
    let row = this.activity?.append(record);
    if (!row) {
      this.activity = new ToolActivity();
      row = this.activity.append(record)!;
      transcript.append(this.activity.fold);
    }
    this.sources.set(seq, row);
    if (this.activity!.isolated) delete this.activity;
  }

  private heading(run: string, label: string) {
    const heading = line("output-run", "");
    const name = document.createElement("strong");
    name.textContent = "StarsCode";
    const id = document.createElement("code");
    id.tabIndex = 0;
    id.dataset.anchor = run;
    id.textContent = run;
    id.title = t("轮次 ID ", "Turn ID ") + run;
    id.onfocus = () => window.getSelection()?.selectAllChildren(id);
    heading.append(name, label, id);
    return heading;
  }

  private disclosure(label: string, body: HTMLElement) {
    const fold = document.createElement("details");
    const summary = document.createElement("summary");
    summary.textContent = label;
    fold.append(summary, body);
    transcript.append(fold);
    return fold;
  }
}

export class RootOutput {
  private generation = -1;
  private history: HistoryWindow | undefined;
  private excerpt!: Excerpt;
  private live = new LiveTail();
  private frame?: number;
  private readonly pending = new Map<RootHistoryRecord, boolean>();
  private readonly freshSteers = new WeakSet<TreeEvent>();
  private rebuildPending = false;
  private readonly list: OutputList;
  private busy = false;
  private filling?: Promise<void>;
  private error = "";
  private readonly turnChoice;
  private queryEdit = 0;

  constructor(private readonly session: ThreadSession, viewer: MediaViewer, private readonly pin: (run: string) => void) {
    this.list = new OutputList(viewer, session);
    turns.set(session, live => this.turns(live));
    this.turnChoice = createChoice({
      label: t("选择已加载轮次", "Choose loaded turn"),
      value: () => "", items: () => this.turns(false),
      current: () => this.available && !this.busy && search.open && this.generation === session.generation,
      onPick(value) {
        runInput.value = value;
        runInput.dispatchEvent(new Event("input"));
        runInput.focus();
      },
    });
    form.before(this.turnChoice.root);
    scope.tabIndex = status.tabIndex = 0;
    // The composer and pending items share the window with the conversation.
    // Resizing their rows should only move readers who were already following.
    viewport.onscroll = () => { followBottom = following(); };
    viewport.addEventListener("toggle", () => { followBottom = following(); }, true);
    const resize = new ResizeObserver(() => {
      if (followBottom && !latest.classList.contains("return-live") && !cards.contains(document.activeElement)) {
        viewport.scrollTop = viewport.scrollHeight;
      }
    });
    resize.observe(viewport);
    resize.observe(cards);
    older.onclick = () => void this.read(this.history!.ready ? "older" : "first");
    newer.onclick = () => void this.read("newer");
    latest.onclick = () => {
      if (this.history!.base.run_id || this.history!.newer) {
        this.history = this.current();
        this.pin("");
        this.error = "";
        this.rebuild(true);
        this.controls();
      }
      viewport.scrollTop = viewport.scrollHeight;
      followBottom = true;
      viewport.focus();
    };
    const trigger = search.querySelector("summary")!;
    search.onkeydown = event => {
      if (event.key !== "Escape" || event.isComposing || !search.open) return;
      event.preventDefault();
      search.open = false;
      trigger.focus();
    };
    form.onsubmit = (event) => {
      event.preventDefault();
      const run_id = runInput.value.trim();
      if (!/^[0-9a-f]{32}$/.test(run_id)) {
        runInput.setCustomValidity(t("请输入 32 位小写十六进制轮次 ID。", "Enter a 32-digit lowercase hexadecimal turn ID."));
        runInput.reportValidity();
        return;
      }
      void this.read("first", new HistoryWindow({ ...this.history!.base, run_id }));
    };
    runInput.oninput = () => {
      this.queryEdit++;
      runInput.setCustomValidity("");
    };
    viewport.onkeydown = (event) => {
      if (event.isComposing || event.keyCode === 229 || event.defaultPrevented) return;
      const target = event.target as HTMLElement;
      if (target !== viewport && !transcript.contains(target)) return;
      if (event.key === "Escape") {
        const fold = (event.target as HTMLElement).closest("details[open]");
        if (fold) {
          event.preventDefault();
          fold.removeAttribute("open");
          fold.querySelector("summary")!.focus();
        }
        return;
      }
      if (event.key === "PageUp" && viewport.scrollTop <= 1 && !older.disabled) {
        event.preventDefault();
        older.click();
      } else if (event.key === "PageDown" && atBottom() && !newer.disabled) {
        event.preventDefault();
        newer.click();
      }
    };
  }

  private current() {
    const { workspace, tree_id, head_seq } = this.history!.base;
    return new HistoryWindow({ workspace, tree_id, head_seq });
  }

  private turns(live: boolean): ChoiceItem[] {
    const { generation, workspace, root, selectedTree, connection } = this.session;
    const history = this.history;
    if (!history || !root || generation !== this.generation || connection.status !== "connected"
        || workspace !== history.base.workspace || selectedTree !== history.base.tree_id || root.tree_id !== selectedTree) return [];
    const items = new Map<string, ChoiceItem>();
    function add(value: string, detail: string) {
      if (!items.has(value)) items.set(value, { value, label: value, detail });
    }
    if (live || root.run_id === this.excerpt.run_id) add(root.run_id, t("当前轮", "Current turn"));
    if (this.available) {
      add(this.excerpt.run_id, t("打开会话时的轮次", "Turn at opening"));
      const rows = history.pages.flatMap(page => page.records);
      if (live) rows.push(...this.live.records);
      for (const record of rows.reverse()) {
        if (!items.has(record.run_id)) add(record.run_id, new Date(record.at).toLocaleString(locale));
      }
    }
    return Array.from(items.values());
  }

  private cancelFrame() {
    if (this.frame !== undefined) cancelAnimationFrame(this.frame);
    delete this.frame;
    this.pending.clear();
    this.rebuildPending = false;
  }

  private rebuild(follow: boolean) {
    // A page change already includes the complete, synchronously applied tail.
    this.cancelFrame();
    this.list.replyActivity.update(this.history!);
    this.list.rebuild(this.history!, this.live, this.excerpt, follow);
  }

  // LiveTail merges short chunks in place. Paint each changed record once
  // per frame, in sequence order even if a guidance lookup has overtaken it.
  private paint(record?: RootHistoryRecord, fresh = false) {
    const history = this.history!;
    if (history.newer || history.base.run_id) return;
    if (!record) {
      this.rebuildPending = true;
      this.pending.clear();
    } else if (!this.rebuildPending && !this.pending.has(record)) this.pending.set(record, fresh);
    if (this.frame !== undefined) return;
    const frame = this.frame = requestAnimationFrame(() => {
      if (this.frame !== frame || this.history !== history || this.generation !== this.session.generation) return;
      delete this.frame;
      followBottom = following();
      if (this.rebuildPending) return this.rebuild(followBottom);
      const card = !followBottom && readingCard();
      for (const row of this.live.records) {
        const animate = this.pending.get(row);
        if (animate !== undefined) this.list.append(row, animate);
      }
      this.pending.clear();
      if (followBottom) viewport.scrollTop = viewport.scrollHeight;
      else if (card) restoreCards(card);
    });
  }

  render(event?: TreeEvent, fresh = false) {
    const { generation, workspace, root } = this.session;
    if (this.generation !== generation) {
      this.cancelFrame();
      this.turnChoice.close();
      this.generation = generation;
      if (this.history?.base.run_id) this.pin("");
      this.history = undefined;
      this.live = new LiveTail();
      this.error = "";
      followBottom = true;
      this.list.clear();
      status.textContent = "";
      scope.hidden = true;
      latest.classList.remove("return-live");
      search.open = false;
      runInput.value = "";
      runInput.setCustomValidity("");
    }
    if (!root) return;
    if (!this.history) {
      this.history = new HistoryWindow({ workspace, tree_id: root.tree_id, head_seq: root.head_seq });
      this.excerpt = { ...root.root_reply, run_id: root.run_id };
      this.rebuild(!cards.contains(document.activeElement));
    }
    if (!event) {
      this.list.replyActivity.update(this.history);
      const { connection, subscribed } = this.session;
      const enabled = subscribed && !this.session.deleteBlocked && hasInputHistory(connection);
      const ack = subscribed && !this.session.deleteBlocked ? mediaHistory(connection) : undefined;
      if (this.list.inputs?.connection !== (enabled ? connection : undefined) || this.list.mediaAck !== ack) {
        this.list.inputs = enabled
          ? new InputMessages(connection, this.history.base, change => this.list.resize(change)) : undefined;
        this.list.bindMedia(ack);
        if (this.history.ready || this.live.records.length) {
          this.rebuild(following());
        }
      }
      return this.controls();
    }
    const record = rootRecord(event, root);
    // The last catch-up frame can be an event with no visible output.
    if (this.list.replyActivity.update(this.history, record, event.type)) queueMicrotask(() => this.controls());
    if (event.type === "steer.state" && root.state === "running"
        && (event.payload as { run_id: string }).run_id === root.run_id
        && BigInt(event.seq) > BigInt(this.history.base.head_seq)
        && this.session.steeringGranted) {
      this.live.markSteer(event);
      if (fresh) this.freshSteers.add(event);
      queueMicrotask(() => this.controls());
      return;
    }
    if (!record || BigInt(record.seq) <= BigInt(this.history.base.head_seq)) return;
    const trimmed = this.live.append(record);
    // Let the subscription acknowledge this frame before starting any read.
    if ((record.type === "run.started" && this.list.inputs)
      || (this.list.mediaAck && this.list.missingMedia(record))) queueMicrotask(() => this.controls());
    this.paint(trimmed ? undefined : this.live.records.at(-1), fresh);
  }

  private get available() {
    const { connection, subscribed } = this.session;
    return subscribed && connection.status === "connected" && connection.negotiated.capabilities.includes("root_history");
  }

  private controls() {
    const history = this.history;
    if (!history) return;
    if (this.available && !this.busy && !history.ready && !this.error) {
      void this.read("first");
      return;
    }
    // Use the same single page slot for live admissions, including starts
    // received while reading an older run or before the first page arrived.
    const { inputs, mediaAck } = this.list;
    if (this.available && !this.busy && !this.filling) {
      const records = [...this.live.records, ...history.pages.flatMap(page => page.records)];
      const start = inputs && records.find(inputs.missing);
      const steer = inputs && this.live.pendingSteers.values().next().value;
      const end = mediaAck && records.find(this.list.missingMedia);
      const fill = inputs && start ? this.fillInput(history, inputs, start)
        : inputs && steer ? this.fillSteer(history, inputs, steer)
        : mediaAck && end ? this.fillMedia(history, mediaAck, end)
        : this.list.replyActivity.recover(history, run => {
          const finish = this.live.records.find(row => row.run_id === run && row.type === "run.finished");
          if (finish?.type === "run.finished") this.list.finishTime(finish);
        });
      if (fill) {
        this.filling = fill.finally(() => {
          delete this.filling;
          this.controls();
        });
      }
    }
    const pinned = history.base.run_id;
    const disabled = this.busy || !this.available;
    this.turnChoice.trigger.disabled = disabled;
    if (disabled) this.turnChoice.close();
    older.textContent = !history.ready && this.error ? t("重试", "Retry") : t("更早", "Older");
    older.disabled = disabled || (history.ready && !history.older);
    newer.disabled = disabled || !history.newer;
    form.querySelector("button")!.disabled = disabled;
    scope.hidden = !pinned;
    if (pinnedId.textContent !== (pinned ?? "")) pinnedId.textContent = pinned ?? "";
    latest.textContent = pinned || history.newer ? t("返回当前流", "Return to live") : t("回到底部", "Scroll to bottom");
    latest.classList.toggle("return-live", !!pinned || history.newer);
    status.classList.toggle("error", this.available && !!this.error);
    status.textContent = this.session.connection.status !== "connected" ? t("连接已断开，历史和实时更新已暂停。", "Disconnected. History and live updates paused.")
      : !this.session.subscribed ? t("等待订阅后读取历史。", "Waiting for subscription to load history.")
      : !this.available ? t("本次连接不支持读取历史。", "This connection cannot read history.")
      : this.busy ? t("正在读取历史…", "Loading history…") : this.error;
  }

  private async fillMedia(history: HistoryWindow, ack: Negotiated, row: RunFinish) {
    const current = () => this.history === history && this.list.mediaAck === ack
      && (this.live.records.includes(row) || history.pages.some(page => page.records.includes(row)));
    try {
      const ref = await readFinishMedia(history.base, row);
      if (!current()) return;
      if (ref) row.media = ref;
      this.list.finishMedia(row);
    } catch {
      if (current()) this.list.finishMedia(row, true);
    }
  }

  private async fillSteer(history: HistoryWindow, inputs: InputMessages, event: TreeEvent) {
    const current = () => this.history === history && this.list.inputs === inputs;
    try {
      const row = await readSteer(history.base, event);
      if (!current() || !row) return;
      const first = this.live.records[0];
      this.live.insertSteer(row);
      if (first && !this.live.records.includes(first)) this.paint();
      else if (this.live.records.includes(row)) {
        // Only a late insertion into already parsed Markdown needs regrouping.
        this.paint(this.list.renderedAfter(row.seq) ? undefined : row, this.freshSteers.has(event));
      }
    } catch {
      if (current()) this.error = t("引导记录读取失败，请重新打开会话核实。", "Could not read guidance. Reopen the conversation to verify.");
    } finally {
      if (current()) this.live.pendingSteers.delete(event);
    }
  }

  private async fillInput(history: HistoryWindow, inputs: InputMessages, start: RunStart) {
    const live = BigInt(start.seq) > BigInt(history.base.head_seq);
    const current = () => this.history === history && this.list.inputs === inputs
      && (!live || this.live.records.includes(start));
    try {
      const { input, steered } = await readRunStart(history.base, start, true);
      if (!current()) return;
      start.input = input!;
      if (steered) start.steered = true;
    } catch {
      if (!current()) return;
      inputs.failed.add(start);
    }
    if (live && this.live.accountInput(start) && !history.newer && !history.base.run_id) {
      this.rebuild(following());
    } else this.list.replaceInput(start);
  }

  private async read(direction: Direction, target = this.history!) {
    if (this.busy || !this.available) return;
    const original = this.history;
    const { connection } = this.session;
    const { inputs, mediaAck } = this.list;
    const requested = this.list.anchor();
    const switching = target !== original;
    const queryEdit = this.queryEdit;
    const current = () => this.history === original && this.available && this.session.connection === connection
      && this.list.inputs === inputs && this.list.mediaAck === mediaAck
      && (!switching || (search.open && queryEdit === this.queryEdit && target.base.run_id === runInput.value.trim()));
    if (document.activeElement === older || document.activeElement === newer) viewport.focus({ preventScroll: true });
    if (switching && document.activeElement === form.querySelector("button")) runInput.focus();
    this.busy = true;
    this.error = "";
    this.controls();
    try {
      // Queue a user page request behind the one live read in flight without
      // temporarily disabling or blurring the controls on every run start.
      if (this.filling) {
        await this.filling;
        if (!current()) return;
      }
      const page = await target.read(direction, !!inputs, !!mediaAck);
      if (!current()) return;
      // While waiting, the reader may have moved to the page about to be
      // evicted. In that case leave the visible window and its cursors intact.
      if (page.next_before_seq && target.evicts(direction, this.list.anchor()?.seq)
        && !target.evicts(direction, requested?.seq)) return;
      const follow = switching || (direction === "first" && following());
      if (mediaAck) for (const row of page.records) this.list.checked.add(row);
      target.insert(direction, page);
      this.history = target;
      this.list.replyActivity.page(page.records);
      this.rebuild(follow);
      followBottom = following();
      if (switching) {
        this.pin(target.base.run_id ?? "");
        const reading = search.contains(document.activeElement);
        search.open = false;
        if (reading) search.querySelector("summary")!.focus();
      }
    } catch (error) {
      if (current()) {
        const code = (error as BridgeError)?.code;
        this.error = code === "not_found" ? t("未找到指定会话或轮次。", "Conversation or turn not found.")
          : code === "storage_error" && inputs ? t("读取历史或归档输入失败。", "Could not read history or archived input.")
          : t("读取历史失败，请重试。", "Could not load history. Try again.");
      }
    } finally {
      // Only one bridge read at a time, even across a generation change.
      this.busy = false;
      this.controls();
    }
  }
}
