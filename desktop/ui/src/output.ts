import { t, locale } from "./i18n";
import { candidateNotice } from "./candidate-notice";
import { failureCapsule } from "./failure";
import type { ChoiceItem } from "./choice";
import type { createComposer } from "./composer";
import type { createInspector } from "./inspector";
import { iconButton } from "./star-icons";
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
import { element, modelHint } from "./turn";
import type { BridgeError, Negotiated, RootHistoryRecord, RootReply, Sequence, TreeEvent } from "./types";

const viewport = document.querySelector<HTMLElement>("#output-scroll")!;
const transcript = document.getElementById("transcript")!;
const feedback = document.getElementById("history-feedback")!;
const dismiss = iconButton(document.querySelector<HTMLButtonElement>("#history-dismiss")!, "close", t("忽略错误", "Dismiss error"));
const historyRead = document.querySelector<HTMLButtonElement>("#history-read")!;
const latest = document.querySelector<HTMLButtonElement>("#output-latest")!;
const status = document.querySelector<HTMLElement>("#history-status")!;
const scope = document.querySelector<HTMLElement>("#history-scope")!;
const pinnedId = document.querySelector<HTMLElement>("#history-id")!;

type Excerpt = RootReply & { run_id: string };
type ReadingPosition = { seq: Sequence; offset: number };
type Bookmark = {
  workspace: string; tree: string; run: string | undefined; before: Sequence | undefined; position: ReadingPosition | undefined;
};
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

let followBottom = true;

function following() {
  return !latest.classList.contains("return-live")
    && (viewport.clientHeight ? atBottom() : followBottom);
}

// Docking the drawer can reflow the entire transcript. Keep the first visible
// line in place without moving focus or changing the history window.
export function resizeConversation(change: () => void) {
  const follow = following();
  const top = viewport.getBoundingClientRect().top;
  const anchor = follow ? undefined : Array.from(viewport.querySelectorAll(".md-line, #transcript > :not(.output-message:has(> .output-body))"))
    .find(node => node.getBoundingClientRect().bottom > top);
  const before = anchor?.getBoundingClientRect().top;
  change();
  if (follow) viewport.scrollTop = viewport.scrollHeight;
  else if (anchor && before !== undefined) viewport.scrollTop += anchor.getBoundingClientRect().top - before;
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
  private textRows: RootHistoryRecord[] = [];
  private activity?: ToolActivity;

  constructor(private readonly viewer: MediaViewer, session: ThreadSession,
    private readonly composer: ReturnType<typeof createComposer>,
    private readonly inspect: (run: string, origin: HTMLElement) => void) {
    this.replyActivity = new ReplyActivity(session, transcript, change => this.resize(change, following()));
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
    this.replyActivity.resetEvents();
    transcript.replaceChildren();
    this.sources.clear();
    this.delivered.clear();
    this.run = "";
    this.textRows = [];
    delete this.start;
    this.last = undefined;
    delete this.reply;
    delete this.activity;
  }

  private position(node: HTMLElement) {
    const visible = node.closest(".reply-activity:not([open])") ?? node.closest("details:not([open])") ?? node;
    return visible.getBoundingClientRect();
  }

  anchor() {
    const { top, bottom } = viewport.getBoundingClientRect();
    let preceding, activity;
    for (const [seq, node] of this.sources) {
      const box = this.position(node);
      // One delta may contain several fenced blocks beyond its first span.
      if (box.bottom <= top) preceding = { seq, offset: box.top - top };
      // Live activity sits after all text even when its sequence is earlier.
      if (node.closest(".reply-activity")) {
        if (box.bottom > top && box.top < bottom) activity ??= { seq, offset: box.top - top };
        continue;
      }
      if (box.top >= bottom) break;
      if (box.bottom > top) return { seq, offset: box.top - top };
    }
    return activity ?? preceding;
  }

  resize(change: () => void, follow = false) {
    const anchor = follow ? undefined : this.anchor();
    change();
    if (follow) viewport.scrollTop = viewport.scrollHeight;
    else if (anchor) {
      const source = this.sources.get(anchor.seq)!;
      viewport.scrollTop += this.position(source).top - viewport.getBoundingClientRect().top - anchor.offset;
    }
  }

  replaceInput(record: RunStart) {
    const pending = this.sources.get(record.seq);
    if (!pending) return;
    const row = this.inputMessage(record);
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

  rebuild(history: HistoryWindow, live: LiveTail, excerpt: Excerpt, follow: boolean, position?: ReadingPosition) {
    const anchor = follow ? undefined : position ?? this.readingAnchor(history, excerpt);
    const focus = this.remember();
    const focused = viewport.contains(document.activeElement) ? (document.activeElement as HTMLElement).dataset.anchor : undefined;
    const offsets = new Map<string, number>();
    viewport.querySelectorAll<HTMLElement>("pre, .md-table").forEach(block => {
      if (block.scrollLeft) offsets.set(block.dataset.anchor!, block.scrollLeft);
    });
    this.clearRows();
    if (!history.ready && (excerpt.text || excerpt.truncated)) {
      this.run = excerpt.run_id;
      const label = excerpt.truncated ? t("回复节选 · 已截断", "Reply excerpt · Truncated") : t("回复节选", "Reply excerpt");
      const reply = new MarkdownReply();
      reply.body.classList.add("output-excerpt");
      reply.append(excerpt.run_id, excerpt.text);
      transcript.append(this.heading(excerpt.run_id, label),
        this.message(reply.body, excerpt.run_id, "excerpt", () => excerpt.text));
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
    viewport.querySelectorAll<HTMLElement>("[data-anchor]").forEach(node => {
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
        const input = this.inputs && this.inputMessage(record);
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
        const card = this.inputMessage(record);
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
      if (record.state === "failed" && record.failure) {
        const capsule = failureCapsule(record.failure);
        capsule.querySelectorAll("button").forEach((button, i) => { button.dataset.anchor = seq + "-failure-" + i; });
        transcript.append(capsule);
      } else if (record.reason) transcript.append(line("failure", modelHint(record.reason)));
      const picture = this.picture(record);
      if (picture) transcript.append(picture);
      return;
    }
    if (type === "delta" || type === "thinking") {
      if (previous?.type !== type || previous.run_id !== run_id) {
        this.reply = new MarkdownReply();
        if (type === "thinking") this.disclosure(t("思考", "Thinking"), this.reply.body);
        else {
          const source: RootHistoryRecord[] = this.textRows = [];
          const node = this.message(this.reply.body, run_id, seq, () => source.map(row => row.text).join(""));
          transcript.append(node);
          if (fresh) reveal(node, "message");
        }
      }
      if (type === "delta") this.textRows.push(record);
      this.sources.set(seq, this.reply!.append(seq, text ?? ""));
      return;
    }
    let row = this.activity?.append(record);
    if (!row) {
      this.activity = new ToolActivity();
      row = this.activity.append(record)!;
      this.replyActivity.append(run_id, this.activity.fold);
    }
    this.sources.set(seq, row);
    if (this.activity!.isolated) delete this.activity;
  }

  private inputMessage(record: RunStart | Extract<RootHistoryRecord, { type: "steer.applied" }>) {
    const row = this.inputs!.render(record);
    if (row.classList.contains("output-input-note")) return row;
    if (row instanceof HTMLDetailsElement) row.querySelector("summary")!.dataset.anchor = record.seq + "-input";
    // Large inputs are copyable only while their verified disclosure is open.
    return this.message(row, record.run_id, record.seq, () => row instanceof HTMLDetailsElement
      ? row.open ? row.querySelector("p[data-recorded]")?.textContent : undefined : record.input?.text);
  }

  private message(body: HTMLElement, run: string, key: string, raw: () => string | null | undefined) {
    const message = element("div", "", "output-message");
    const actions = element("div", "", "message-actions");
    const copyTitle = t("复制 Markdown", "Copy Markdown");
    const copy = iconButton(element("button", "", "quiet icon"), "copy", copyTitle);
    const info = iconButton(element("button", "", "quiet icon"), "info", t("轮次详情", "Turn details"));
    const handoff = iconButton(element("button", "", "quiet icon"), "handoff", t("交接 · 选择目标模型", "Handoff · Choose target model"));
    handoff.hidden = true;
    copy.dataset.anchor = key + "-copy";
    info.dataset.anchor = key + "-info";
    handoff.dataset.anchor = key + "-handoff";
    actions.append(copy, info, handoff);
    message.append(body, actions);
    const update = () => {
      handoff.hidden = !this.composer.canHandoff(run);
    };
    message.onmouseenter = update;
    message.addEventListener("focusin", update);
    let reset: number;
    copy.onclick = async () => {
      const text = raw();
      if (!text) return;
      try {
        await navigator.clipboard.writeText(text);
        iconButton(copy, "check", t("已复制", "Copied"));
      } catch {
        iconButton(copy, "issues", t("复制失败，请手动复制", "Copy failed. Copy manually."));
      }
      window.clearTimeout(reset);
      reset = window.setTimeout(() => iconButton(copy, "copy", copyTitle), 1400);
    };
    info.onclick = () => this.inspect(run, info);
    handoff.onclick = () => {
      if (this.composer.canHandoff(run)) this.composer.chooseModel();
      else update();
    };
    return message;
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
    this.replyActivity.append(this.run, fold);
  }
}

export class RootOutput {
  private generation = -1;
  private history: HistoryWindow | undefined;
  private bookmark: Bookmark | undefined;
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
  private lastScroll = 0;
  private retry?: { direction: Direction; target: HistoryWindow };
  private readonly pin: (run: string) => void;

  constructor(private readonly session: ThreadSession, viewer: MediaViewer, composer: ReturnType<typeof createComposer>,
    inspector: ReturnType<typeof createInspector>) {
    this.pin = composer.pinHistory;
    this.list = new OutputList(viewer, session, composer, (run, origin) => {
      if (session.root?.run_id === run) inspector.showTurn(origin);
      else {
        const rows = [...this.history!.pages.flatMap(page => page.records), ...this.live.records].filter(row => row.run_id === run);
        inspector.showPast(origin, run, rows, this.canReadTurn && rows.some(row => BigInt(row.seq) <= BigInt(this.history!.base.head_seq))
          ? () => this.readTurn(run) : undefined);
      }
    });
    turns.set(session, live => this.turns(live));
    iconButton(latest, "down", t("回到底部", "Scroll to bottom"));
    scope.tabIndex = status.tabIndex = 0;
    // A composer resize should only move readers already following live output.
    viewport.onscroll = () => {
      if (!viewport.clientHeight) return;
      const up = viewport.scrollTop < this.lastScroll;
      const down = viewport.scrollTop > this.lastScroll;
      this.syncScroll();
      if (up && viewport.scrollTop < 72) this.page("older");
      else if (down && atBottom()) this.page("newer");
    };
    // A short page or an empty physical range may have no scrollbar.
    viewport.addEventListener("wheel", event => {
      if (event.ctrlKey || event.defaultPrevented || (event.target as Element).closest("pre, .md-table")) return;
      if (event.deltaY < 0 && viewport.scrollTop <= 1) this.page("older");
      else if (event.deltaY > 0 && atBottom()) this.page("newer");
    }, { passive: true });
    const resize = new ResizeObserver(() => {
      if (!viewport.clientHeight) return;
      if (followBottom && !latest.classList.contains("return-live")) viewport.scrollTop = viewport.scrollHeight;
      this.syncScroll();
    });
    resize.observe(viewport);
    resize.observe(transcript);
    historyRead.onclick = () => {
      if (this.retry) void this.read(this.retry.direction, this.retry.target);
    };
    dismiss.onclick = () => {
      viewport.focus({ preventScroll: true });
      delete this.retry;
      this.error = "";
      this.controls();
    };
    latest.onclick = () => {
      if (!this.history) return;
      viewport.focus({ preventScroll: true });
      followBottom = true;
      if (this.bookmark || this.history.base.run_id || this.history.newer || this.busy && this.history.ready) {
        // Replacing the window also retires any outstanding read against it.
        this.bookmark = undefined;
        this.history = this.current();
        this.pin("");
        this.error = "";
        delete this.retry;
        latest.classList.remove("return-live");
        this.rebuild(true);
        this.controls();
      }
      viewport.scrollTop = viewport.scrollHeight;
      this.syncScroll();
    };
    viewport.onkeydown = (event) => {
      if (event.isComposing || event.keyCode === 229 || event.defaultPrevented) return;
      const target = event.target as HTMLElement;
      if (!viewport.contains(target)) return;
      if (event.key === "Escape") {
        const fold = (event.target as HTMLElement).closest("details[open]");
        if (fold) {
          event.preventDefault();
          fold.removeAttribute("open");
          fold.querySelector("summary")!.focus();
        }
        return;
      }
      if (event.key === "PageUp" && viewport.scrollTop <= 1 && this.history?.older) {
        event.preventDefault();
        this.page("older");
      } else if (event.key === "PageDown" && atBottom() && this.history?.newer) {
        event.preventDefault();
        this.page("newer");
      }
    };
  }

  get canReadTurn() {
    return this.available && !!this.history && !this.busy && this.generation === this.session.generation;
  }

  readTurn(run_id: string) {
    if (!this.canReadTurn || !/^[0-9a-f]{32}$/.test(run_id)) return;
    viewport.focus({ preventScroll: true });
    void this.read("first", new HistoryWindow({ ...this.history!.base, run_id }));
  }

  private page(direction: "older" | "newer") {
    if (this.history?.[direction] && !this.busy && this.retry?.direction !== direction) void this.read(direction);
  }

  private syncScroll() {
    if (!viewport.clientHeight) return;
    this.lastScroll = viewport.scrollTop;
    followBottom = following();
    latest.hidden = !this.history || !latest.classList.contains("return-live")
      && viewport.scrollHeight - viewport.clientHeight - viewport.scrollTop <= 32;
    if (latest.hidden) latest.classList.remove("info-dot");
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

  private rebuild(follow: boolean, position?: ReadingPosition) {
    // A page change already includes the complete, synchronously applied tail.
    this.cancelFrame();
    this.list.replyActivity.update(this.history!);
    this.list.rebuild(this.history!, this.live, this.excerpt, follow, position);
    this.syncScroll();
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
      for (const row of this.live.records) {
        const animate = this.pending.get(row);
        if (animate !== undefined) this.list.append(row, animate);
      }
      this.pending.clear();
      if (followBottom) viewport.scrollTop = viewport.scrollHeight;
    });
  }

  // A reconnect replaces the projection. Retain only coordinates, never a
  // previous page, and re-read against the new snapshot and permissions.
  rememberPosition() {
    const { workspace, selectedTree } = this.session;
    const history = this.history;
    if (!this.bookmark && history && !following() && selectedTree === history.base.tree_id && workspace === history.base.workspace) {
      const position = this.list.anchor();
      const page = position && history.pages.find(p => p.records.some(r => r.seq === position.seq));
      const end = page?.next_after_seq ?? (position && this.live.records.some(r => r.seq === position.seq) ? position.seq : undefined);
      const run = history.base.run_id;
      const before = end && (!run || history.newer || !page || page !== history.pages.at(-1)) ? String(BigInt(end) + 1n) : undefined;
      if (position || run) this.bookmark = { tree: selectedTree, workspace, run, position, before };
    }
    if (this.bookmark && (workspace !== this.bookmark.workspace || selectedTree !== this.bookmark.tree)) this.bookmark = undefined;
  }

  render(event?: TreeEvent, fresh = false) {
    const { generation, workspace, root } = this.session;
    if (this.generation !== generation) {
      this.cancelFrame();
      delete this.retry;
      this.generation = generation;
      this.pin(this.bookmark?.run ?? "");
      this.history = undefined;
      this.live = new LiveTail();
      this.error = "";
      followBottom = !this.bookmark;
      this.list.clear();
      status.textContent = "";
      scope.hidden = feedback.hidden = latest.hidden = true;
      latest.classList.remove("return-live", "info-dot");
    }
    if (!root) return;
    if (!this.history) {
      if (this.bookmark?.position && BigInt(this.bookmark.position.seq) > BigInt(root.head_seq)) {
        this.bookmark = undefined;
        this.pin("");
      }
      const run = this.bookmark?.run;
      this.history = new HistoryWindow({ workspace, tree_id: root.tree_id, head_seq: root.head_seq, ...(run && { run_id: run }) });
      this.excerpt = { ...root.root_reply, run_id: root.run_id };
      if (this.bookmark && this.session.connection.status === "connected"
          && !this.session.connection.negotiated.capabilities.includes("root_history")) {
        this.bookmark = undefined;
        this.history = this.current();
        this.pin("");
      }
      if (!this.bookmark) this.rebuild(followBottom);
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
    if (fresh && !latest.hidden) latest.classList.add("info-dot");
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
    feedback.hidden = !this.available || !this.busy && !this.retry;
    dismiss.hidden = !history.ready || !this.retry;
    historyRead.disabled = this.busy;
    historyRead.textContent = this.busy ? t("正在读取历史…", "Loading history…")
      : this.error + t(" 点击重试", " Click to retry");
    scope.hidden = !pinned;
    if (pinnedId.textContent !== (pinned ?? "")) pinnedId.textContent = pinned ?? "";
    const past = !!pinned || history.newer || !!this.bookmark;
    latest.title = past ? t("返回当前流", "Return to live") : t("回到底部", "Scroll to bottom");
    latest.setAttribute("aria-label", latest.title);
    latest.classList.toggle("return-live", past);
    this.syncScroll();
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
    const current = () => this.history === original && this.available && this.session.connection === connection
      && this.list.inputs === inputs && this.list.mediaAck === mediaAck;
    if (document.activeElement === historyRead) viewport.focus({ preventScroll: true });
    delete this.retry;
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
      const restore = !switching && direction === "first" ? this.bookmark : undefined;
      const before = restore?.before && BigInt(restore.before) <= BigInt(target.base.head_seq) ? restore.before : undefined;
      const page = await target.read(direction, !!inputs, !!mediaAck, before);
      if (!current()) return;
      // While waiting, the reader may have moved to the page about to be
      // evicted. In that case leave the visible window and its cursors intact.
      if (page.next_before_seq && target.evicts(direction, this.list.anchor()?.seq)
        && !target.evicts(direction, requested?.seq)) return;
      const follow = switching || (!restore && direction === "first" && following());
      if (mediaAck) for (const row of page.records) this.list.checked.add(row);
      const prepend = direction === "older" && target.pages.length < 3 && viewport.clientHeight > 0
        && !this.pending.size && !this.rebuildPending;
      const top = viewport.scrollTop;
      const height = viewport.scrollHeight;
      target.insert(direction, page);
      if (before) target.newer = true;
      this.history = target;
      this.list.replyActivity.page(page.records);
      this.rebuild(follow, restore?.position);
      // A pure prepend grows only above the viewport. When the opposite
      // page is evicted, rebuild's sequence anchor excludes the removed tail.
      if (prepend) viewport.scrollTop = top + viewport.scrollHeight - height;
      if (restore) this.bookmark = undefined;
      if (switching) this.pin(target.base.run_id ?? "");
    } catch (error) {
      if (current()) {
        const code = (error as BridgeError)?.code;
        this.retry = { direction, target };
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
