import { openRewind, rewindProblem } from "./rewind";
import { bindContextMenu, contextMenuInside, disclosureItem, menuButton, type MenuItem } from "./context-menu";
import { t, locale } from "./i18n";
import { candidateNotice } from "./candidate-notice";
import { failureCapsule } from "./failure";
import type { ChoiceItem } from "./choice";
import type { createComposer } from "./composer";
import type { createInspector } from "./inspector";
import { iconButton, starIcon } from "./star-icons";
import {
  hasInputHistory, HistoryWindow, LiveTail, mediaHistory, modelFallbackNotice, readFinishMedia, readRunStart, readSteer, rootRecord,
  type Direction, type HistoryTurn, type RunFinish, type RunStart,
} from "./history";
import { InputMessages } from "./history-input";
import { HandoffHistory } from "./handoff-history";
import { MarkdownReply } from "./markdown";
import { ReplyActivity, toolTotals } from "./reply-activity";
import { ReplyFlow } from "./reply-flow";
import { TaskActivity } from "./task-activity";
import type { WorkflowSnapshot } from "./workflow-stream";
import { issueLabel, ToolActivity, type ToolFolds } from "./tool-activity";
import { readTurnItems } from "./turn-items";
import { issueButtons, processSummary } from "./turn-process";
import type { MediaViewer } from "./media-view";
import type { ThreadSession } from "./session";
import { showState } from "./tree";
import { element, modelHint } from "./turn";
import type { BridgeError, Negotiated, RootHistoryRecord, RootReply, RunState, Sequence, TreeEvent, TurnItem, TurnProcessIssue } from "./types";

const viewport = document.querySelector<HTMLElement>("#output-scroll")!;
const transcript = document.getElementById("transcript")!;
const feedback = document.getElementById("history-feedback")!;
const dismiss = iconButton(document.querySelector<HTMLButtonElement>("#history-dismiss")!, "close", t("忽略错误", "Dismiss error"));
const historyRead = document.querySelector<HTMLButtonElement>("#history-read")!;
const latest = document.querySelector<HTMLButtonElement>("#output-latest")!;
const status = document.querySelector<HTMLElement>("#history-status")!;
const scope = document.querySelector<HTMLElement>("#history-scope")!;
const pinnedId = document.querySelector<HTMLElement>("#history-id")!;

type Excerpt = RootReply & { run_id: string; start_seq: Sequence; state: RunState };
type ReadingPosition = { run: string; seq: Sequence; offset: number; key?: string };
type Bookmark = {
  workspace: string; tree: string; run: string | undefined; position: ReadingPosition | undefined;
};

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
let observedHeight = viewport.clientHeight;
let observedWidth = 0;
let lastScroll = 0;
let readingLine: { node: Element; offset: number } | undefined;

function selecting() {
  const selection = window.getSelection();
  return !!selection?.rangeCount && !selection.isCollapsed
    && (viewport.contains(selection.anchorNode) || viewport.contains(selection.focusNode));
}

function canFollow() {
  return !selecting() && !contextMenuInside(viewport) && !latest.classList.contains("return-live");
}

function widthChanged() {
  return transcript.getBoundingClientRect().width !== observedWidth;
}

function following() {
  if (!canFollow()) return false;
  // Widening can clamp the old scroll offset to the new bottom before the
  // resize notification. Keep the reader's intent until we restore the line.
  if (!viewport.clientHeight || widthChanged()) return followBottom;
  // A pending question can shrink the viewport before the next paint or
  // ResizeObserver callback. The new gap isn't a scroll away from live output.
  return atBottom() || followBottom && viewport.clientHeight < observedHeight;
}

// Rebuilds can replace every text node while a reader is selecting a reply.
// Restore only the same text in the same visible records, never hidden details
// or new content that arrived between the two endpoints.
function preserveSelection(sources: Map<Sequence, HTMLElement>) {
  const selection = window.getSelection();
  if (!selection?.rangeCount || selection.isCollapsed) return;
  const range = selection.getRangeAt(0);
  if (!transcript.contains(range.commonAncestorContainer)) return;
  const text = range.toString();
  const reverse = selection.anchorNode === range.endContainer && selection.anchorOffset === range.endOffset;
  function point(node: Node, offset: number) {
    const entry = (node instanceof HTMLElement ? node : node.parentElement)?.closest<HTMLElement>("[data-reading]");
    if (!entry) return;
    const seq = entry.dataset.reading!;
    const prefix = document.createRange();
    prefix.selectNodeContents(entry);
    prefix.setEnd(node, offset);
    const index = prefix.toString().length;
    return () => {
      const target = sources.get(seq);
      if (!target || target.closest("details:not([open])")) return;
      const walker = document.createTreeWalker(target, NodeFilter.SHOW_TEXT);
      let rest = index;
      for (let next = walker.nextNode(); next; next = walker.nextNode()) {
        const size = (next as Text).length;
        if (rest <= size) return [next, rest] as const;
        rest -= size;
      }
    };
  }
  const start = point(range.startContainer, range.startOffset);
  const end = point(range.endContainer, range.endOffset);
  return () => {
    const a = start?.(), b = end?.();
    if (!a || !b) return;
    const next = document.createRange();
    next.setStart(...a);
    next.setEnd(...b);
    if (next.toString() !== text) return;
    if (reverse) selection.setBaseAndExtent(...b, ...a);
    else selection.setBaseAndExtent(...a, ...b);
  };
}

// Both the transcript and Markdown bodies stack their children vertically.
// Search only the visible message, even when a single reply spans many pages.
function firstVisible(parent: Element, top: number): Element | undefined {
  const rows = parent.children;
  let low = 0, high = rows.length;
  while (low < high) {
    const mid = (low + high) >>> 1;
    if (rows[mid].getBoundingClientRect().bottom > top) high = mid;
    else low = mid + 1;
  }
  const row = rows[low];
  if (!row) return;
  if (row.classList.contains("assistant-message")) return firstVisible(row.firstElementChild!, top) ?? row;
  if (row.matches(".output-body, .workflow-reply") || row instanceof HTMLDetailsElement && row.open
    && row.matches(".workflow-turn, .process-thinking")) return firstVisible(row, top) ?? row;
  return row;
}

// ResizeObserver sees the new layout. Remember a line while scrolling, and
// share it with drawer changes that may run after a media query has fired.
function syncPosition(resize = false) {
  const width = transcript.getBoundingClientRect().width;
  const reflow = width !== observedWidth;
  if (readingLine && !transcript.contains(readingLine.node)) readingLine = undefined;
  if ((resize || reflow) && followBottom && canFollow()) viewport.scrollTop = viewport.scrollHeight;
  else if (readingLine) {
    const shift = readingLine.node.getBoundingClientRect().top - viewport.getBoundingClientRect().top - readingLine.offset;
    // Keep the original offset through consecutive resizes. Rounding each
    // scrollTop back into the next anchor would accumulate visible drift.
    if (reflow) viewport.scrollTop += shift;
    else if (Math.abs(shift) >= 1) readingLine = undefined;
  }
  observedWidth = width;
  lastScroll = viewport.scrollTop;
  followBottom = following();
  if (followBottom) readingLine = undefined;
  else if (!readingLine) {
    const { top, bottom } = viewport.getBoundingClientRect();
    const node = firstVisible(transcript, top + 1);
    if (!node) return;
    const y = node.getBoundingClientRect().top;
    if (y < bottom) readingLine = { node, offset: y - top };
  }
}

export function resizeConversation(change: () => void) {
  if (viewport.clientHeight && !widthChanged()) syncPosition();
  change();
  if (viewport.clientHeight) syncPosition(true);
}

// LiveTail packs consecutive root text into one bounded chunk, ignoring
// child events. Remember the public text breaks only where an admission
// actually bisects a chunk. The history cursor and size limits stay intact.
class TranscriptTail extends LiveTail {
  readonly parts = new WeakMap<RootHistoryRecord, RootHistoryRecord[]>();
  afterTask = false;

  override append(record: RootHistoryRecord) {
    const trimmed = super.append(record);
    const chunk = this.records.at(-1)!;
    if (chunk !== record && (chunk.type === "delta" || chunk.type === "thinking")) {
      const parts = this.parts.get(chunk);
      if (this.afterTask) {
        const rows = parts ?? [{ ...chunk, text: chunk.text!.slice(0, -record.text!.length) }];
        rows.push(record);
        this.parts.set(chunk, rows);
      } else if (parts) parts.at(-1)!.text += record.text!;
    }
    this.afterTask = false;
    return trimmed;
  }
}

// Rebuild on page and lifecycle changes. Stream into the final turn's
// Markdown parser in between, including the open segment crossing H.
class OutputList {
  readonly replyActivity: ReplyActivity;
  readonly flow = new ReplyFlow();
  readonly tasks: TaskActivity;
  inputs: InputMessages | undefined;
  mediaAck: Negotiated | undefined;
  readonly checked = new WeakSet<RootHistoryRecord>();
  private mediaRows = new WeakMap<RunFinish, HTMLElement>();
  private readonly sources = new Map<Sequence, HTMLElement>();
  private readonly delivered = new Set<string>();
  private readonly opened = new Map<string, boolean>();
  private locate?: { run: string; seq: Sequence };
  private run = "";
  private host: HTMLElement = transcript;
  private copyable = false;
  private previous = "";
  private last: RootHistoryRecord | undefined;
  private reply?: MarkdownReply;
  private replyText: { text?: string }[] = [];
  private activity?: ToolActivity;
  private toolFolds: ToolFolds = new Map();

  constructor(private readonly viewer: MediaViewer, private readonly session: ThreadSession,
    private readonly composer: ReturnType<typeof createComposer>,
    readonly handoffs: HandoffHistory,
    private readonly request: (turn: HistoryTurn, section: "process" | "body", index?: Sequence) => void,
    private readonly inspect: (run: string, origin: HTMLElement) => void,
    showTree: (origin: HTMLElement) => void) {
    this.replyActivity = new ReplyActivity(session, transcript, change => this.resize(change, following()), inspect);
    this.tasks = new TaskActivity(session, showTree);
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
    if (end && node) this.resize(() => (end.closest(".workflow-turn") ?? end).after(node), following());
  }

  clear(restore: boolean) {
    if (restore) this.remember();
    else this.opened.clear();
    this.replyActivity.clear();
    this.tasks.clear();
    this.handoffs.clear();
    this.inputs = undefined;
    this.bindMedia(undefined);
    delete this.locate;
    this.clearRows();
  }

  private clearRows() {
    readingLine = undefined;
    this.flow.clear();
    this.replyActivity.setPrefix();
    transcript.replaceChildren();
    this.sources.clear();
    this.toolFolds.clear();
    this.delivered.clear();
    this.run = "";
    this.replyText = [];
    this.host = transcript;
    this.previous = "";
    this.last = undefined;
    delete this.reply;
    delete this.activity;
  }

  private source(seq: Sequence, node: HTMLElement) {
    if (this.sources.has(seq)) return;
    node.dataset.turn = this.run;
    node.dataset.reading ??= seq;
    this.sources.set(seq, node);
  }

  hasSource(seq: Sequence) {
    return this.sources.has(seq);
  }

  private position(node: HTMLElement) {
    let visible = node;
    for (let parent = node.parentElement?.closest("details:not([open])"); parent;
      parent = parent.parentElement?.closest("details:not([open])")) visible = parent as HTMLElement;
    return visible.getBoundingClientRect();
  }

  anchor(): ReadingPosition | undefined {
    const { top, bottom } = viewport.getBoundingClientRect();
    let preceding;
    // Use visual order, including folded activity and the turn footer.
    for (const node of Array.from(viewport.querySelectorAll<HTMLElement>("[data-reading]"))) {
      const box = this.position(node);
      if (box.top >= bottom) break;
      const point = { run: node.dataset.turn!, seq: node.dataset.reading!, offset: box.top - top,
        ...(node.dataset.anchor && { key: node.dataset.anchor }) };
      if (box.bottom > top) return point;
      preceding = point;
    }
    return preceding;
  }

  private restorePosition(anchor: ReadingPosition) {
    const summary = anchor.key && Array.from(viewport.querySelectorAll<HTMLElement>("[data-anchor]"))
      .find(node => node.dataset.anchor === anchor.key);
    const exact = summary || this.sources.get(anchor.seq);
    const source = exact ?? Array.from(this.sources.values()).find(node => node.dataset.turn === anchor.run);
    if (!source) return false;
    viewport.scrollTop += this.position(source).top - viewport.getBoundingClientRect().top - (exact ? anchor.offset : 0);
    return true;
  }

  resize(change: () => void, follow = false) {
    const anchor = follow ? undefined : this.anchor();
    change();
    if (follow) viewport.scrollTop = viewport.scrollHeight;
    else if (anchor && this.sources.get(anchor.seq)?.isConnected) this.restorePosition(anchor);
  }

  private remember() {
    viewport.querySelectorAll<HTMLDetailsElement>("details[data-fold]").forEach(fold => {
      const key = fold.dataset.toolCall ? fold.dataset.toolCall + "-call" : fold.dataset.fold!;
      if (fold.open !== fold.matches(".workflow-turn") || fold.matches(".turn-process")) this.opened.set(key, fold.open);
      else this.opened.delete(key);
      // Loading or hiding a prefix can move a live result into a group
      // with a different first sequence. Keep its explicit disclosure.
      if (!fold.dataset.toolCall && fold.matches(".output-tools")) fold.querySelectorAll<HTMLElement>("li").forEach(row => {
        if (fold.open) this.opened.set(row.dataset.seq + "-tools", true);
        else this.opened.delete(row.dataset.seq + "-tools");
      });
    });
  }

  private fold(fold: HTMLDetailsElement, key: string, expanded = false) {
    fold.dataset.fold = key;
    fold.querySelector("summary")!.dataset.anchor = key;
    fold.open = this.opened.get(fold.dataset.toolCall ? fold.dataset.toolCall + "-call" : key) ?? expanded;
    return fold;
  }

  rebuild(history: HistoryWindow, live: TranscriptTail, excerpt: Excerpt, follow: boolean, position?: ReadingPosition) {
    const anchor = follow ? undefined : position ?? this.anchor();
    const restoreSelection = preserveSelection(this.sources);
    const focused = viewport.contains(document.activeElement) ? (document.activeElement as HTMLElement).dataset.anchor : undefined;
    const offsets = new Map<string, number>();
    viewport.querySelectorAll<HTMLElement>("pre, .md-table").forEach(block => {
      if (block.scrollLeft) offsets.set(block.dataset.anchor!, block.scrollLeft);
    });
    this.remember();
    this.clearRows();
    const groups = new Map<string, { turn?: HistoryTurn; rows: RootHistoryRecord[] }>();
    for (const turn of history.turns) groups.set(turn.run_id, { turn, rows: [] });
    if (!history.ready) {
      if (history.base.run_id && history.base.run_id !== excerpt.run_id) {
        transcript.append(line("output-note", t("指定轮次尚未加载，以下为当前轮节选。",
          "The selected turn has not loaded. Showing an excerpt of the current turn.")));
      }
      groups.set(excerpt.run_id, { rows: [] });
    }
    const tail = !history.base.run_id && !history.newer;
    this.tasks.retain(new Set([excerpt.run_id, this.session.root!.run_id, ...live.records.map(row => row.run_id)]));
    if (tail) for (const row of live.records) {
      if (!groups.has(row.run_id)) groups.set(row.run_id, { rows: [] });
      groups.get(row.run_id)!.rows.push(...(live.parts.get(row) ?? [row]));
    }
    if (this.locate && !groups.has(this.locate.run)) delete this.locate;
    for (const [run, { turn, rows }] of groups) {
      const initial = run === excerpt.run_id ? excerpt : undefined;
      const gap = tail && live.truncated && (initial?.state === "running" || rows[0]?.seq === live.records[0]?.seq && rows[0]?.type !== "run.started");
      this.renderTurn(run, turn, rows, initial, history.base.head_seq, live, gap, tail);
    }
    this.inputs?.prune();
    this.viewer.update();
    viewport.querySelectorAll<HTMLElement>("[data-anchor]").forEach(node => {
      const key = node.dataset.anchor!;
      if (key === focused) node.focus({ preventScroll: true });
      if (offsets.has(key)) node.scrollLeft = offsets.get(key)!;
    });
    restoreSelection?.();
    if (follow) viewport.scrollTop = viewport.scrollHeight;
    else if (anchor && !this.restorePosition(anchor)) {
      const last = history.pages.at(-1)?.turns.at(-1);
      viewport.scrollTop = last && history.newer && BigInt(anchor.seq) > BigInt(last.end_seq ?? last.start_seq) ? viewport.scrollHeight : 0;
    }
    this.jump();
  }

  private jump() {
    if (!this.locate) return;
    const { seq } = this.locate;
    const node = this.sources.get(seq);
    if (!node) return;
    delete this.locate;
    if (node.closest(".workflow-turn:not([open])")) return;
    const fold = node.closest("details");
    if (fold) fold.open = true;
    node.classList.add("process-target");
    node.tabIndex = -1;
    node.focus({ preventScroll: true });
    node.scrollIntoView({ block: "center" });
    followBottom = false;
  }

  private loading(turn: HistoryTurn, section: "body" | "process") {
    const body = section === "body";
    const failed = body ? turn.bodyError : turn.processError;
    const row = element("span", failed
      ? body ? t("回复补全失败。", "Could not load the complete reply.") : t("执行过程读取失败。", "Could not load the execution details.")
      : body ? t("正在补全回复…", "Loading the complete reply…") : t("正在读取执行过程…", "Loading execution details…"), "output-note");
    row.setAttribute("role", "status");
    if (failed) {
      const retry = element("button", t("重试", "Retry"), "quiet");
      retry.dataset.anchor = turn.start_seq + "-" + section + "-retry";
      retry.onclick = event => {
        event.preventDefault();
        this.request(turn, section, turn.processRequest);
      };
      row.append(retry);
    }
    return row;
  }

  private renderTurn(run: string, turn: HistoryTurn | undefined, rows: RootHistoryRecord[], initial: Excerpt | undefined,
    head: Sequence, live: LiveTail, gap: boolean, tail: boolean) {
    this.run = run;
    this.toolFolds = new Map();
    this.last = undefined;
    this.previous = "";
    this.replyText = [];
    this.host = transcript;
    delete this.activity;
    delete this.reply;
    const start = turn?.start ?? rows.find((row): row is RunStart => row.type === "run.started");
    const end = turn?.end ?? rows.find((row): row is RunFinish => row.type === "run.finished");
    const source = turn?.source ?? (start && live.sources.get(start));
    const workflow = source === "workflow_followup";
    const duration = end && this.replyActivity.duration(end, start);
    const time = start && new Date(start.at).toLocaleString(locale, {
      month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false,
    });
    const seq = start?.seq ?? initial?.start_seq;
    const state = end?.state ?? turn?.state ?? initial?.state ?? "running";
    let outer: HTMLDetailsElement | undefined;
    if (workflow) {
      outer = element("details", "", "workflow-turn");
      const title = element("summary");
      title.append(starIcon("workflow"), t("群星续轮", "Workflow follow-up"), starIcon("chevron"));
      title.title = time ?? "";
      this.host = element("div", "", "workflow-reply");
      outer.append(title, this.host);
      this.fold(outer, run + "-workflow", true);
      bindContextMenu(title, () => {
        const menu = this.turnMenu(run, title, true);
        return { ...menu, items: [disclosureItem(outer!), ...menu.items] };
      });
      transcript.append(outer);
      if (seq) this.source(seq, title);
    } else {
      const handoff = seq && this.handoffs.row(run, seq);
      if (handoff) transcript.append(this.fold(handoff, run + "-handoff"));
      const input = start && source === "user" && this.inputs && this.inputMessage(start);
      if (input) {
        input.title = time ?? "";
        transcript.append(input);
        this.source(start.seq, input);
      }
      if (start && live.failedStarts.has(start)) transcript.append(line("output-note",
        t("未能核实本轮来源或输入。", "Could not verify this turn's source or input.")));
    }

    // A fixed-head summary has no placement information. Fetch that prefix
    // only on disclosure or an explicit jump. Live rows are always inline.
    let historyFold: HTMLDetailsElement | undefined;
    const locate = (issue: TurnProcessIssue) => {
      if (outer) outer.open = true;
      this.locate = { run, seq: issue.first_seq };
      if (turn && historyFold && BigInt(issue.first_seq) <= BigInt(head)) {
        historyFold.open = true;
        if (!this.sources.has(issue.first_seq)) return this.request(turn, "process", issue.first_item_index);
      }
      this.jump();
    };
    if (this.replyActivity.active(run)) this.replyActivity.setPrefix(turn?.process, locate);
    if (outer && end) {
      const title = outer.querySelector("summary")!;
      const collapsed = element("span", "", "workflow-collapsed");
      if (state === "completed") {
        const result = element("span", "", "state");
        showState(result, state);
        collapsed.append(result);
      }
      issueButtons(collapsed, processSummary(turn?.process, rows, false), locate);
      collapsed.querySelectorAll("button").forEach(button => { button.dataset.anchor = "workflow-" + button.dataset.anchor; });
      title.insertBefore(collapsed, title.lastElementChild);
    }
    if (turn?.process.item_count) {
      const fold = historyFold = element("details", "", "turn-process");
      const label = element("summary");
      const { thinking_blocks: thinking, tool_calls, tool_progress: progress, tool_results } = turn.process;
      const counts = [thinking && t(`思考 ${thinking}`, `Thinking ${thinking}`),
        tool_calls && t(`工具调用 ${tool_calls}`, `Tool calls ${tool_calls}`),
        progress && t(`进度 ${progress}`, `Progress ${progress}`),
        tool_results && t(`结果 ${tool_results}`, `Results ${tool_results}`)];
      const totals = tool_calls || tool_results || progress ? toolTotals(turn.process) : "";
      const omitted = totals && (!tool_calls || !progress || !tool_results);
      const title = t("执行过程", "Execution");
      label.title = [title, counts[0], totals].filter(Boolean).join(" · ");
      if (omitted) label.setAttribute("aria-description", totals);
      label.dataset.visualHint = "";
      label.append(starIcon("activity"), element("span", title, "process-kind"),
        element("span", counts.filter(Boolean).join(" · "), "process-title"));
      label.dataset.turn = run;
      label.dataset.reading = turn.start_seq;
      this.source(turn.start_seq, label);
      issueButtons(label, turn.process, locate);
      label.append(starIcon("chevron"));
      bindContextMenu(fold, () => ({ items: [disclosureItem(fold), ...turn.process.issues.map(issue => ({
        label: t("定位首条", "Locate first ") + issueLabel[issue.kind], run: () => locate(issue),
      }))] }));
      fold.append(label);
      if (omitted) fold.append(element("div", totals, "activity-breakdown"));
      this.host.append(this.fold(fold, run + "-process", !!turn.processItems));
      const expanded = fold.open;
      const request = () => {
        if (!turn.processError && !turn.processRequest) this.request(turn, "process");
      };
      if (!turn.processItems) {
        fold.append(this.loading(turn, "process"));
        if (expanded) request();
      }
      fold.ontoggle = () => {
        if (!fold.isConnected) return;
        if (!fold.open && this.locate?.run === run) delete this.locate;
        if (fold.open !== expanded && (turn.processItems || fold.open)) request();
      };
    }

    // Keep a pending excerpt separate from the live suffix. Both remain
    // non-copyable as a whole until the exact history prefix is available.
    this.copyable = !gap && (turn ? !!turn.body : !!start);
    if (!turn?.body && initial && (initial.text || initial.truncated)) {
      const reply = new MarkdownReply();
      reply.body.classList.add("output-excerpt");
      reply.append(run, initial.text);
      this.host.append(line("output-note", initial.truncated ? t("回复节选 · 已截断", "Reply excerpt · Truncated") : t("回复节选", "Reply excerpt")),
        this.message(reply.body, run, "excerpt", () => undefined, false));
      if (!turn && !initial.truncated && !gap) {
        this.previous = "delta";
        this.reply = reply;
      }
    }
    if (turn && !turn.body) (outer?.querySelector("summary") ?? this.host).append(this.loading(turn, "body"));

    // Section indexes are independent. Only physical sequences order both
    // sections and the subscribed suffix. Keep the same Markdown boundaries.
    const items = [...(turn?.body ?? []), ...(historyFold?.open ? turn?.processItems ?? [] : [])]
      .sort((a, b) => BigInt(a.first_seq) < BigInt(b.first_seq) ? -1 : 1);
    // Only known admissions have an exact location. Leave other children
    // at the snapshot boundary and out of pinned historical turns.
    const tasks = tail ? this.tasks.rows(run).sort((a, b) => {
      const left = BigInt(a.admission ?? head), right = BigInt(b.admission ?? head);
      return left < right ? -1 : left > right ? 1 : 0;
    }) : [];
    let index = 0;
    const appendTasks = (before?: Sequence) => {
      while (index < tasks.length) {
        const { admission, button } = tasks[index];
        if (before && BigInt(admission ?? head) >= BigInt(before)) break;
        this.host.append(button);
        if (admission) this.source(admission, button);
        else if (seq) {
          button.dataset.turn = run;
          button.dataset.reading = seq;
          this.source(seq, button);
        }
        this.previous = "";
        delete this.activity;
        index++;
      }
    };
    for (const item of items) {
      appendTasks(item.first_seq);
      this.historyItem(item);
    }
    if (gap || turn && items.at(-1)?.last_seq !== head && live.continuation !== true) this.previous = "";
    if (gap) {
      delete this.activity;
      this.host.append(line("output-note", t("实时输出有缺失，以下内容可能不完整。", "Live output was dropped. This turn may be incomplete.")));
    }
    for (const row of rows) {
      appendTasks(row.seq);
      this.append(row);
    }
    appendTasks();
    if (end) {
      const status = line("state output-end", "");
      showState(status, state);
      if (!this.copyable) status.append(t(" · 输出未补齐", " · Output incomplete"));
      if (duration) status.append(" · " + duration);
      status.title = time ?? "";
      this.source(end.seq, status);
      if (this.session.allows("turn_diff")) {
        const diff = element("button", "Diff", "quiet");
        diff.title = t("查看本轮 Diff", "View turn diff");
        diff.setAttribute("aria-label", diff.title);
        diff.dataset.anchor = end.seq + "-diff";
        diff.onclick = () => openRewind(this.session, run, true);
        status.append(diff);
      }
      const more = menuButton(t("轮次操作", "Turn actions"));
      more.dataset.anchor = end.seq + "-more";
      status.append(more);
      bindContextMenu(status, () => this.turnMenu(run, more, true), more);
      (workflow && state === "completed" ? this.host : transcript).append(status);
      if (end.failure) {
        const capsule = failureCapsule(end.failure);
        capsule.querySelectorAll("button").forEach((button, i) => { button.dataset.anchor = end.seq + "-failure-" + i; });
        transcript.append(capsule);
      } else if (end.reason) transcript.append(line("failure", modelHint(end.reason)));
      const picture = this.picture(end);
      if (picture) transcript.append(picture);
    }
  }

  private historyItem(item: TurnItem) {
    const { type, first_seq: seq, text } = item;
    const base = { seq, run_id: this.run, at: item.at };
    this.previous = "";
    if (type === "candidate") this.append({ ...base, type: "candidate.switched", candidate: item.candidate! });
    else if (type === "steer.applied") this.append({ ...base, type, steer_id: item.steer_id!,
      ...(item.input?.kind === "user" && { input: { ...item.input, kind: "user" } }) });
    else if (type === "model_fallback") this.append({ ...base, type, text: text as "session" | "local" });
    else this.append({ ...base, type, ...(text && { text }), ...(item.tool && { tool: item.tool }),
      ...(item.tool_call_seq && { tool_call_seq: item.tool_call_seq }) }, item);
  }

  renderedAfter(seq: Sequence) {
    return this.last && BigInt(this.last.seq) > BigInt(seq);
  }

  appendPending(live: TranscriptTail, pending: Set<RootHistoryRecord>, units: number, at: number) {
    const before = units ? this.reply?.tail : undefined;
    const offset = before?.length ?? 0;
    for (const row of live.records) {
      if (pending.has(row)) this.append(live.parts.get(row)?.at(-1) ?? row);
    }
    if (!units || this.last?.type !== "delta") return;
    const tail = this.reply!.tail;
    const added = this.last.text!.slice(-units);
    // Closing Markdown delimiters can match an old suffix without adding
    // visible text. Skip the tint if parsing replaced the previous text node.
    const grew = !before || (before === tail ? tail.length >= offset + added.length : before.isConnected);
    this.flow.show(tail, grew ? added : "", at);
  }

  private append(record: RootHistoryRecord, item?: TurnItem) {
    const { seq, type, text, run_id } = record;
    if (record === this.last) {
      // LiveTail extended the last text chunk in place.
      this.reply!.append(seq, text!);
      return;
    }
    const previous = this.previous;
    this.previous = type;
    this.last = record;
    if (type !== "tool_start" && type !== "tool_progress" && type !== "tool_end") delete this.activity;
    if (record.candidate) {
      const notice = candidateNotice(record.candidate);
      if (type === "candidate.switched") this.source(seq, notice);
      this.host.append(notice);
    }
    if (type === "candidate.switched" || type === "run.started" || type === "assistant_end" || type === "run.finished") return;
    if (type === "steer.applied") {
      if (this.inputs && !this.delivered.has(record.steer_id)) {
        this.delivered.add(record.steer_id);
        const card = this.inputMessage(record);
        this.source(seq, card);
        this.host.append(card);
      }
      return;
    }
    if (type === "model_fallback") {
      const notice = modelFallbackNotice(text);
      this.source(seq, notice);
      this.host.append(notice);
      return;
    }
    if (type === "delta" || type === "thinking") {
      if (previous !== type) {
        this.reply = new MarkdownReply();
        if (type === "thinking") {
          const fold = element("details", "", "process-thinking");
          bindContextMenu(fold, () => ({ items: [disclosureItem(fold)] }));
          const label = element("summary");
          label.append(starIcon("activity"), t("思考", "Thinking"), starIcon("chevron"));
          fold.append(label, this.reply.body);
          this.host.append(this.fold(fold, seq + "-thinking"));
        } else {
          const rows = this.replyText;
          const node = this.message(this.reply.body, run_id, seq, () => rows.map(row => row.text).join(""), this.copyable);
          this.host.append(node);
        }
      }
      if (type === "delta") this.replyText.push(record);
      const first = this.reply!.append(seq, text ?? "");
      this.source(seq, previous === type ? first : this.reply!.body);
      return;
    }
    if (!item && this.replyActivity.active(run_id)) this.replyActivity.appendTool(record);
    const tool = item?.issues ? { ...record, issues: item.issues } : record;
    let row = this.activity?.append(tool);
    if (!row) {
      this.activity = new ToolActivity(this.toolFolds);
      row = this.activity.append(tool)!;
      this.host.append(this.fold(this.activity.fold, seq + "-tools", this.activity.fold.open));
    }
    if (!tool.tool_call_seq && this.opened.get(seq + "-tools")) this.activity!.fold.open = true;
    this.source(seq, row);
    if (this.activity!.isolated) delete this.activity;
  }

  private inputMessage(record: RunStart | Extract<RootHistoryRecord, { type: "steer.applied" }>) {
    const row = this.inputs!.render(record);
    if (row.classList.contains("output-input-note")) {
      bindContextMenu(row, () => this.turnMenu(record.run_id, row, false));
      return row;
    }
    if (row instanceof HTMLDetailsElement) row.querySelector("summary")!.dataset.anchor = record.seq + "-input";
    // Large inputs are copyable only while their verified disclosure is open.
    return this.message(row, record.run_id, record.seq, () => row instanceof HTMLDetailsElement
      ? row.open ? row.querySelector("p[data-recorded]")?.textContent : undefined : record.input?.text);
  }

  private turnMenu(run: string, origin: HTMLElement, assistant: boolean, copy?: MenuItem) {
    const items: MenuItem[] = copy ? [copy] : [];
    items.push({ label: t("轮次详情", "Turn details"), run: () => this.inspect(run, origin) });
    if (assistant && run !== this.session.root?.run_id && !this.session.workflowTree && !this.session.deleteBlocked && this.session.allows("get_turn_handoff")) {
      items.push({ label: t("查询本轮交接记录", "Look up this turn’s handoff"), run: () => this.composer.lookupHandoff(run) });
    }
    if (assistant && this.composer.canHandoff(run)) {
      items.push({ label: t("交接到其他模型…", "Hand off to another model…"), run: () => {
        if (this.composer.canHandoff(run)) this.composer.chooseModel();
      } });
    }
    if (this.session.allows("turn_diff")) {
      items.push({ label: t("查看本轮 Diff", "View turn diff"), disabled: rewindProblem(this.session, true),
        run: () => openRewind(this.session, run, true) });
    }
    if (assistant && this.session.allows("rewind_preview")) {
      items.push({ label: t("回滚到此轮前…", "Rewind to before this turn…"), danger: true, separator: true,
        disabled: rewindProblem(this.session), run: () => openRewind(this.session, run) });
    }
    const { generation, connection, workspace, selectedTree } = this.session;
    return { items, current: () => origin.isConnected && generation === this.session.generation
      && connection === this.session.connection && workspace === this.session.workspace && selectedTree === this.session.selectedTree };
  }

  private message(body: HTMLElement, run: string, key: string, raw: () => string | null | undefined, copyable = true) {
    const message = element("div", "", "output-message");
    const assistant = body.classList.contains("output-body");
    if (assistant) message.classList.add("assistant-message");
    const actions = element("div", "", "message-actions");
    const copyTitle = assistant ? t("复制 Markdown", "Copy Markdown") : t("复制原文", "Copy original text");
    const copy = iconButton(element("button", "", "quiet icon"), "copy", copyTitle);
    copy.hidden = !copyable;
    const more = menuButton(t("消息操作", "Message actions"));
    copy.dataset.anchor = key + "-copy";
    more.dataset.anchor = key + "-more";
    actions.append(copy, more);
    message.append(body, actions);
    let reset: number;
    let attempt = 0;
    copy.onclick = async () => {
      if (!copyable) return;
      const text = raw();
      if (!text) return;
      const id = ++attempt;
      window.clearTimeout(reset);
      if (copy.dataset.result) iconButton(copy, "copy", copyTitle);
      delete copy.dataset.result;
      copy.setAttribute("aria-busy", "true");
      try {
        await navigator.clipboard.writeText(text);
        if (id !== attempt || !copy.isConnected) return;
        copy.dataset.result = "ok";
        iconButton(copy, "check", t("已复制", "Copied"));
      } catch {
        if (id !== attempt || !copy.isConnected) return;
        copy.dataset.result = "error";
        iconButton(copy, "issues", t("复制失败，请手动复制", "Copy failed. Copy manually."));
      } finally {
        if (id === attempt && copy.isConnected) copy.removeAttribute("aria-busy");
      }
      reset = window.setTimeout(() => {
        if (id !== attempt || !copy.isConnected) return;
        delete copy.dataset.result;
        iconButton(copy, "copy", copyTitle);
      }, 1400);
    };
    const copyItem = { label: copyTitle, run: () => copy.click() };
    bindContextMenu(message, () => this.turnMenu(run, more, assistant, copyable ? {
      ...copyItem,
      disabled: !assistant && !raw() ? t("请先展开并读完原文。", "Open and load the full input first.") : "",
    } : undefined), more);
    return message;
  }

}

export class RootOutput {
  workflowTasks(view?: WorkflowSnapshot) {
    this.list.tasks.workflow(view);
  }

  private generation = -1;
  private history: HistoryWindow | undefined;
  private bookmark: Bookmark | undefined;
  private pendingPosition: ReadingPosition | undefined;
  private excerpt!: Excerpt;
  private live = new TranscriptTail();
  private frame?: number;
  private freshUnits = 0;
  private arrivedAt = 0;
  private readonly pending = new Set<RootHistoryRecord>();
  private rebuildPending = false;
  private readonly list: OutputList;
  private busy = false;
  private filling?: Promise<void>;
  private error = "";
  private retry?: { direction: Direction; target: HistoryWindow };
  private readonly pin: (run: string) => void;

  constructor(private readonly session: ThreadSession, viewer: MediaViewer, composer: ReturnType<typeof createComposer>,
    inspector: ReturnType<typeof createInspector>) {
    this.pin = composer.pinHistory;
    const handoffs = new HandoffHistory(session, () => {
      if (this.history && this.generation === session.generation && session.root) this.rebuild(following());
    });
    this.list = new OutputList(viewer, session, composer, handoffs, (turn, section, index) => {
      if (!this.history?.turns.includes(turn)) return;
      if (section === "process" && turn.processItems) return this.rebuild(false);
      const retry = section === "body" ? turn.bodyError : turn.processError;
      if (section === "body") delete turn.bodyError;
      else {
        delete turn.processError;
        turn.processRequest = index ?? "0";
      }
      if (retry) this.rebuild(false);
      queueMicrotask(() => this.controls());
    }, (run, origin) => {
      if (!this.history) return;
      if (session.root?.run_id === run) inspector.showTurn(origin);
      else {
        const turn = this.history.turns.find(item => item.run_id === run);
        const rows: RootHistoryRecord[] = turn ? [turn.start] : [];
        for (const item of turn?.body ?? []) {
          if (item.type === "candidate" && item.candidate) rows.push({ type: "candidate.switched",
            run_id: run, seq: item.first_seq, at: item.at, candidate: item.candidate });
        }
        if (turn?.end) rows.push(turn.end);
        if (!this.history.base.run_id) rows.push(...this.live.records.filter(row =>
          row.run_id === run && (row.type === "run.started" || row.type === "run.finished" || row.type === "candidate.switched")));
        inspector.showPast(origin, run, rows, this.canReadTurn && turn ? () => this.readTurn(run) : undefined,
          turn?.end ? this.history.base.head_seq : undefined);
      }
    }, inspector.showTree);
    composer.drainOutput = () => {
      this.endFlow();
      if (this.frame !== undefined) this.flush();
    };
    turns.set(session, live => this.turns(live));
    iconButton(latest, "down", t("回到底部", "Scroll to bottom"));
    latest.append(element("span", t("返回实时对话", "Return to live chat")));
    scope.tabIndex = status.tabIndex = 0;
    viewport.addEventListener("click", event => {
      if ((event.target as Element).closest("summary")) followBottom = false;
    }, true);
    document.addEventListener("selectionchange", () => {
      if (!selecting()) return;
      followBottom = false;
      this.endFlow();
    });
    document.addEventListener("visibilitychange", () => {
      if (document.hidden) this.endFlow();
    });
    // A composer resize should only move readers already following live output.
    viewport.onscroll = () => {
      if (!viewport.clientHeight) return;
      if (widthChanged() && atBottom()) return this.syncScroll();
      const up = viewport.scrollTop < lastScroll;
      const down = viewport.scrollTop > lastScroll;
      if (up) {
        followBottom = false;
        this.endFlow();
      }
      if (up || down) {
        readingLine = undefined;
        this.pendingPosition = undefined;
      }
      this.syncScroll();
      if (up && viewport.scrollTop < 72) this.page("older");
      else if (down && atBottom()) this.page("newer");
    };
    // A short page may have no scrollbar.
    viewport.addEventListener("wheel", event => {
      if (event.ctrlKey || event.defaultPrevented) return;
      if (event.deltaY < 0) followBottom = false;
      if ((event.target as Element).closest("pre, .md-table")) return;
      if (event.deltaY < 0 && viewport.scrollTop <= 1) this.page("older");
      else if (event.deltaY > 0 && atBottom()) this.page("newer");
    }, { passive: true });
    const resize = new ResizeObserver(() => {
      if (!viewport.clientHeight) return;
      observedHeight = viewport.clientHeight;
      this.syncScroll(true);
    });
    resize.observe(viewport);
    resize.observe(transcript);
    historyRead.onclick = () => {
      if (this.retry) void this.read(this.retry.direction, this.retry.target);
      else if (!this.available || this.live.truncated) {
        this.bookmark = undefined;
        latest.classList.remove("return-live");
        viewport.scrollTop = viewport.scrollHeight;
        followBottom = true;
        void session.openTree(session.selectedTree);
      }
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

  private syncScroll(resize = false) {
    if (!viewport.clientHeight) return;
    syncPosition(resize);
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
    if (history.ready && !history.turns.length && !this.live.records.length) return [];
    if (live || root.run_id === this.excerpt.run_id) add(root.run_id, t("当前轮", "Current turn"));
    if (this.available) {
      add(this.excerpt.run_id, t("打开会话时的轮次", "Turn at opening"));
      const rows: RootHistoryRecord[] = history.turns.map(turn => turn.start);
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
    this.endFlow();
    this.rebuildPending = false;
  }

  private endFlow() {
    this.freshUnits = 0;
    this.list.flow.clear();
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
  private paint(record?: RootHistoryRecord) {
    const history = this.history!;
    if (history.newer || history.base.run_id) return;
    if (!record) {
      this.rebuildPending = true;
      this.pending.clear();
    } else if (!this.rebuildPending) this.pending.add(record);
    if (this.frame !== undefined) return;
    const frame = this.frame = requestAnimationFrame(() => {
      if (this.frame !== frame || this.history !== history || this.generation !== this.session.generation) return;
      delete this.frame;
      this.flush();
    });
  }

  // End markers and cancellation also drain a suspended paint. Never queue
  // characters behind an effect or play a delayed batch as a new reply.
  private flush() {
    if (this.frame !== undefined) cancelAnimationFrame(this.frame);
    delete this.frame;
    followBottom = following();
    if (this.rebuildPending) return this.rebuild(followBottom);
    const units = this.freshUnits && followBottom && viewport.clientHeight && !document.hidden ? this.freshUnits : 0;
    this.list.appendPending(this.live, this.pending, units, this.arrivedAt);
    this.pending.clear();
    this.freshUnits = 0;
    if (followBottom) viewport.scrollTop = viewport.scrollHeight;
  }

  // A reconnect replaces the projection. Retain only coordinates, never a
  // previous page, and re-read against the new snapshot and permissions.
  rememberPosition() {
    const { workspace, selectedTree } = this.session;
    const history = this.history;
    if (!this.bookmark && history && !following() && selectedTree === history.base.tree_id && workspace === history.base.workspace) {
      const position = this.list.anchor();
      const run = history.base.run_id;
      if (position || run) this.bookmark = { tree: selectedTree, workspace, run, position };
    }
    if (this.bookmark && (workspace !== this.bookmark.workspace || selectedTree !== this.bookmark.tree)) this.bookmark = undefined;
  }

  render(event?: TreeEvent, fresh = false) {
    if (event?.type === "turn.rewound") {
      this.cancelFrame();
      this.list.clear(false);
      this.live = new TranscriptTail();
      this.bookmark = undefined;
      this.history = undefined;
      this.pin("");
      return;
    }
    const { generation, workspace, root } = this.session;
    if (this.generation !== generation) {
      this.cancelFrame();
      delete this.retry;
      this.generation = generation;
      this.pin(this.bookmark?.run ?? "");
      this.history = undefined;
      this.pendingPosition = undefined;
      this.live = new TranscriptTail();
      this.error = "";
      followBottom = !this.bookmark;
      this.list.clear(!!this.bookmark);
      status.textContent = "";
      scope.hidden = feedback.hidden = latest.hidden = true;
      latest.classList.remove("return-live", "info-dot");
    }
    if (!root) return;
    const handoffChanged = this.list.handoffs.track(root, event?.type);
    if (!this.history) {
      if (this.bookmark?.position && BigInt(this.bookmark.position.seq) > BigInt(root.head_seq)) {
        this.bookmark = undefined;
        this.pin("");
      }
      const run = this.bookmark?.run;
      this.history = new HistoryWindow({ workspace, tree_id: root.tree_id, head_seq: root.head_seq, ...(run && { run_id: run }) });
      this.excerpt = { ...root.root_reply, run_id: root.run_id, start_seq: root.start_seq, state: root.state };
      this.list.tasks.update(root);
      if (this.bookmark && this.session.connection.status === "connected"
          && !this.session.connection.negotiated.capabilities.includes("core")) {
        this.bookmark = undefined;
        this.history = this.current();
        this.pin("");
      }
      this.rebuild(followBottom);
    }
    if (!event) {
      const active = this.list.replyActivity.active(root.run_id);
      this.list.replyActivity.update(this.history);
      if (!this.list.replyActivity.active(root.run_id)) this.endFlow();
      const { connection, subscribed } = this.session;
      const enabled = subscribed && !this.session.deleteBlocked && hasInputHistory(connection);
      const ack = subscribed && !this.session.deleteBlocked ? mediaHistory(connection) : undefined;
      if (this.list.inputs?.connection !== (enabled ? connection : undefined) || this.list.mediaAck !== ack) {
        this.list.inputs = enabled
          ? new InputMessages(connection, this.history.base, change => this.list.resize(change)) : undefined;
        this.list.bindMedia(ack);
        this.rebuild(following());
      } else if (handoffChanged || active !== this.list.replyActivity.active(root.run_id)) {
        this.rebuild(following());
      }
      return this.controls();
    }
    if (BigInt(event.seq) <= BigInt(this.history.base.head_seq)) return;
    if (this.list.tasks.update(root, event)) {
      this.live.afterTask = true;
      this.paint();
    }
    const record = rootRecord(event, root);
    const wasActive = this.list.replyActivity.active(root.run_id);
    // The last catch-up frame can be an event with no visible output.
    if (this.list.replyActivity.update(this.history, record, event.type)) queueMicrotask(() => this.controls());
    const active = this.list.replyActivity.active(root.run_id);
    const stopping = root.cancelRequests?.has(root.tree_id);
    if (!fresh || !active || document.hidden || stopping || root.pending.length || root.messagePreview || record && record.type !== "delta") {
      this.endFlow();
    } else if (record?.type === "delta") {
      if (!this.freshUnits) this.arrivedAt = performance.now();
      this.freshUnits += record.text!.length;
    }
    if (wasActive !== active || handoffChanged) this.paint();
    if (event.type === "steer.state" && root.state === "running"
        && (event.payload as { run_id: string }).run_id === root.run_id
        && this.session.steeringGranted) {
      this.live.markSteer(event);
      queueMicrotask(() => this.controls());
      return;
    }
    if (!record) {
      if (stopping && this.frame !== undefined) this.flush();
      return;
    }
    if (fresh && !latest.hidden) latest.classList.add("info-dot");
    const trimmed = this.live.append(record);
    if (trimmed && (this.history.newer || this.history.base.run_id)) {
      this.list.tasks.retain(new Set([this.excerpt.run_id, root.run_id, ...this.live.records.map(row => row.run_id)]));
    }
    // Let the subscription acknowledge this frame before starting any read.
    if (record.type === "run.started" || record.type === "run.finished" || trimmed
      || this.live.records.length === 1 && record === this.live.records[0]) queueMicrotask(() => this.controls());
    this.paint(trimmed || !active || record.type === "run.started" ? undefined : this.live.records.at(-1));
    if (this.frame !== undefined && (record.type === "run.finished" || stopping || record.type === "assistant_end")) this.flush();
  }

  private get available() {
    return this.session.subscribed && !this.session.deleteBlocked && this.session.supports("core");
  }

  private controls() {
    const history = this.history;
    if (!history) return;
    if (this.available && !this.busy && !history.ready && !this.error) {
      void this.read("first");
      return;
    }
    // Serialize automatic repairs. A page switch or a new grant retires the
    // caller before it can publish a partial body or obsolete details.
    const { inputs, mediaAck } = this.list;
    const exact = this.session.supports("core");
    if (this.session.subscribed && !this.session.deleteBlocked && !this.busy && !this.filling) {
      const records = this.live.records;
      const start = (this.available || inputs) && records.find((row): row is RunStart =>
        row.type === "run.started" && !this.live.sources.has(row) && !this.live.failedStarts.has(row));
      const steer = inputs && this.live.pendingSteers.values().next().value;
      const end = mediaAck && records.find(this.list.missingMedia);
      const turns = this.available ? history.turns : [];
      const process = turns.find(turn => turn.processRequest && !turn.processItems && !turn.processError);
      const prefix = turns.at(-1);
      const first = records[0];
      const last = prefix?.body?.at(-1);
      const boundary = !history.newer && !history.base.run_id && !this.live.truncated && this.live.continuation === undefined
        && prefix && prefix.run_id === first?.run_id && prefix.body && last?.last_seq !== history.base.head_seq
        && (first.type === "delta" && last?.type === "delta" || first.type === "thinking" && prefix.process.thinking_blocks);
      const body = turns.reverse().find(turn => !turn.body && !turn.bodyError);
      const fill = start ? this.fillInput(history, inputs, start)
        : inputs && steer ? this.fillSteer(history, inputs, steer)
        : mediaAck && end ? this.fillMedia(history, mediaAck, end)
        : process ? this.fillItems(history, process, "process")
        : body ? this.fillItems(history, body, "body")
        : boundary ? this.checkBoundary(history, prefix, first)
        : exact && this.list.replyActivity.recover(history, () => this.rebuild(following()));
      if (fill) {
        this.filling = fill.finally(() => {
          delete this.filling;
          this.controls();
        });
      }
    }
    const pinned = history.base.run_id;
    feedback.hidden = !this.session.subscribed || this.session.deleteBlocked
      || this.available && !this.busy && !this.retry && !this.live.truncated;
    dismiss.hidden = !history.ready || !this.retry;
    historyRead.disabled = this.busy;
    historyRead.classList.toggle("sc-busy", this.busy);
    historyRead.textContent = this.busy ? t("正在读取历史…", "Loading history…")
      : !this.available ? t("本次连接不支持完整轮次 · 重新打开会话", "Turn history unavailable · Reopen conversation")
      : !this.retry && this.live.truncated ? t("实时输出有缺失 · 重新加载完整轮次", "Live output was dropped · Reload complete turns")
      : this.error + t(" 点击重试", " Click to retry");
    scope.hidden = !pinned;
    if (pinnedId.textContent !== (pinned ?? "")) pinnedId.textContent = pinned ?? "";
    const past = !!pinned || history.newer || !!this.bookmark;
    latest.title = past ? t("返回实时对话", "Return to live chat") : t("回到底部", "Scroll to bottom");
    latest.setAttribute("aria-label", latest.title);
    latest.classList.toggle("return-live", past);
    this.syncScroll();
    status.classList.toggle("error", this.available && !!this.error);
    status.textContent = this.session.connection.status !== "connected" ? t("连接已断开，历史和实时更新已暂停。", "Disconnected. History and live updates paused.")
      : !this.session.subscribed ? t("等待订阅后读取历史。", "Waiting for subscription to load history.")
      : this.session.deleteBlocked ? t("删除结果待核实，已暂停读取。", "Reading paused until deletion is verified.")
      : !this.available ? t("缺少 root_turns 能力，保留回复节选与实时输出。", "Missing root_turns. Showing the excerpt and live output.")
      : this.busy ? t("正在读取历史…", "Loading history…") : this.error;
  }

  private async fillMedia(history: HistoryWindow, ack: Negotiated, row: RunFinish) {
    const current = () => this.history === history && this.list.mediaAck === ack && this.live.records.includes(row);
    try {
      const ref = await readFinishMedia(history.base, row);
      if (!current()) return;
      if (ref) row.media = ref;
      this.list.finishMedia(row);
    } catch {
      if (current()) this.list.finishMedia(row, true);
    }
  }

  // A child event can occupy H without closing the current paragraph. An
  // assistant_end, on the other hand, closes it but has no visible item.
  // Compare only counts at the first live record. Neither its body nor its
  // head is adopted into the history window or acknowledged on the stream.
  private async checkBoundary(history: HistoryWindow, prefix: HistoryTurn, first: RootHistoryRecord) {
    const { workspace, tree_id } = history.base;
    const { connection } = this.session;
    const current = () => this.history === history && this.session.connection === connection
      && this.available && this.live.records[0] === first && !this.live.truncated;
    try {
      const snapshot = new HistoryWindow({ workspace, tree_id, head_seq: first.seq, run_id: prefix.run_id });
      const [next] = (await snapshot.read("first", false)).turns;
      if (!current()) return;
      if (next.start_seq !== prefix.start_seq) throw new Error();
      this.live.continuation = first.type === "delta" ? next.body_count === prefix.body_count
        : next.process.thinking_blocks === prefix.process.thinking_blocks;
    } catch {
      if (!current()) return;
      this.live.continuation = false;
      this.error = t("无法核实实时输出的分段，请重新打开会话。", "Could not verify the live segment boundary. Reopen the conversation.");
    }
    this.rebuild(following());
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
        this.paint(this.list.renderedAfter(row.seq) ? undefined : row);
      }
    } catch {
      if (current()) this.error = t("引导记录读取失败，请重新打开会话核实。", "Could not read guidance. Reopen the conversation to verify.");
    } finally {
      if (current()) this.live.pendingSteers.delete(event);
    }
  }

  private async fillInput(history: HistoryWindow, inputs: InputMessages | undefined, start: RunStart) {
    const { connection } = this.session;
    const current = () => this.history === history && this.session.connection === connection && this.session.subscribed
      && this.list.inputs === inputs && this.live.records.includes(start);
    try {
      // A workflow successor deliberately has no archived user prompt. The
      // raw subscription hides workflow metadata, so confirm its source at
      // admission before displaying any user bubble for an ambiguous start.
      const { workspace, tree_id } = history.base;
      const row = inputs && await readRunStart(history.base, start, true);
      if (!current()) return;
      if (this.available && (!row || row.input?.state === "unrecorded")) {
        const admission = new HistoryWindow({ workspace, tree_id, head_seq: start.seq, run_id: start.run_id });
        const [turn] = (await admission.read("first", false)).turns;
        if (!current()) return;
        if (turn.start_seq !== start.seq) throw new Error();
        this.live.sources.set(start, turn.source);
      } else if (row?.input?.state === "unrecorded" && !this.session.workflowTree && start.seq !== "1") {
        // Without a source grant, an unrecorded successor is ambiguous.
        this.live.failedStarts.add(start);
      } else {
        this.live.sources.set(start, this.session.workflowTree && start.seq !== "1" ? "workflow_followup" : "user");
      }
      if (row?.input && this.live.sources.get(start) === "user") {
        start.input = row.input;
        if (row.steered) start.steered = true;
        this.live.accountInput(start);
      }
    } catch {
      if (!current()) return;
      this.live.failedStarts.add(start);
      this.error = t("未能核实本轮来源或输入，请重新打开会话。", "Could not verify the turn source or input. Reopen the conversation.");
    }
    if (!history.newer && !history.base.run_id) this.rebuild(following());
  }

  private checkExcerpt(turn: HistoryTurn, items = turn.body) {
    const excerpt = this.excerpt;
    if (turn.run_id !== excerpt.run_id) return;
    if (turn.start_seq !== excerpt.start_seq || turn.state !== excerpt.state) throw new Error();
    if (!items || !excerpt.text && !excerpt.truncated) return;
    const text = items.filter(item => item.type === "delta").map(item => item.text).join("");
    if (!text.startsWith(excerpt.text) || excerpt.truncated && text.length === excerpt.text.length) throw new Error();
  }

  private async fillItems(history: HistoryWindow, turn: HistoryTurn, section: "body" | "process") {
    const { connection } = this.session;
    const current = () => this.history === history && this.session.connection === connection && this.available
      && history.turns.includes(turn);
    try {
      const items = await readTurnItems(history.base, turn, section, !!this.list.inputs, current,
        section === "process" ? turn.processRequest : "0");
      if (!items || !current()) return;
      if (section === "body") {
        this.checkExcerpt(turn, items);
        turn.body = items;
      } else {
        turn.processItems = items;
        delete turn.processRequest;
      }
      this.list.replyActivity.page(turn);
    } catch {
      if (!current()) return;
      if (section === "body") turn.bodyError = true;
      else turn.processError = true;
    }
    const position = this.pendingPosition;
    const items = section === "body" ? turn.body : turn.processItems;
    const restore = position?.run === turn.run_id && items?.some(item => item.first_seq === position.seq);
    this.rebuild(section === "body" && !restore && following(), restore ? position : undefined);
    if (restore) this.pendingPosition = undefined;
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
      // Restore against the new fixed head, retaining the request cursor of
      // every newer page. Never resume inside a physical delta or tool row.
      const window = restore ? new HistoryWindow(target.base) : target;
      let next = direction;
      for (;;) {
        const page = await window.read(next, !!inputs, !!mediaAck);
        if (!current()) return;
        if (page.turns.length && !page.before && !page.run_id && page.turns.at(-1)!.run_id !== this.excerpt.run_id) throw new Error();
        for (const turn of page.turns) this.checkExcerpt(turn);
        if (!restore && window.evicts(next, this.list.anchor()?.run) && !window.evicts(next, requested?.run)) return;
        window.insert(next, page);
        if (!restore?.position || window.base.run_id || !window.older
          || page.turns.some(turn => turn.run_id === restore.position!.run)) break;
        next = "older";
      }
      const follow = switching || (!restore && direction === "first" && following());
      this.history = window;
      const position = restore?.position;
      const latest = window.pages.at(-1)!.turns.at(-1);
      if (latest) this.list.replyActivity.page(latest);
      this.bookmark = undefined;
      this.rebuild(follow, position);
      this.pendingPosition = position && !this.list.hasSource(position.seq)
        && window.turns.some(turn => turn.run_id === position.run && (!turn.body || turn.processRequest)) ? position : undefined;
      if (switching) this.pin(window.base.run_id ?? "");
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
