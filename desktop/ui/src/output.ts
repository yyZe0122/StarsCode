import { candidateNotice } from "./candidate-notice";
import {
  hasInputHistory, HistoryWindow, LiveTail, mediaHistory, modelFallbackNotice, readFinishMedia, readStartInput, rootRecord,
  type Direction, type RunFinish, type RunStart,
} from "./history";
import { InputMessages } from "./history-input";
import type { MediaViewer } from "./media-view";
import type { ThreadSession } from "./session";
import { showState } from "./tree";
import type { BridgeError, Negotiated, RootHistoryRecord, RootReply, Sequence, TreeEvent } from "./types";

const viewport = document.querySelector<HTMLElement>("#output-scroll")!;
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

function line(className: string, text: string) {
  const item = document.createElement("p");
  item.className = className;
  item.textContent = text;
  return item;
}

function atBottom() {
  return viewport.scrollHeight - viewport.scrollTop - viewport.clientHeight <= 1;
}

function codeBlock(anchor: string) {
  const block = document.createElement("pre");
  block.dataset.anchor = anchor;
  block.tabIndex = 0;
  return block;
}

// Keep the original text, including fence lines. Only the layout changes.
// A candidate fence can span several deltas, even across a page boundary.
class Reply {
  readonly body = document.createElement("div");
  private code?: HTMLPreElement;
  private fence = "";
  private partial?: HTMLSpanElement;
  private lineStart = true;
  private offset = 0;
  private seq = "";
  private blocks = 0;

  constructor() {
    this.body.className = "output-body";
  }

  append(seq: string, text: string) {
    const from = this.seq === seq ? this.offset : 0;
    if (this.seq !== seq) this.blocks = 0;
    this.seq = seq;
    this.offset = text.length;
    let first: HTMLElement | undefined;
    let destination: HTMLElement | undefined;
    let data = "";
    function flush() {
      if (!destination) return;
      if (destination.firstChild) (destination.firstChild as Text).appendData(data);
      else destination.textContent = data;
      data = "";
    }
    for (const part of text.slice(from).split(/(?<=\n)/)) {
      const complete = part.endsWith("\n");
      const line = (this.partial?.textContent ?? "") + part;
      const pending = this.lineStart && !complete && /^ {0,3}((`+|~+)[ \t\r]*)?$/.test(line);
      const marker = this.lineStart && !pending && /^ {0,3}(`{3,}|~{3,})(.*)/.exec(line);
      const closing = this.code && marker && marker[1].startsWith(this.fence) && !marker[2].trim();
      if (pending && !this.partial) {
        this.partial = document.createElement("span");
        (this.code ?? this.body).append(this.partial);
      } else if (!this.code && marker) {
        this.fence = marker[1];
        this.code = codeBlock(`${seq}-${this.blocks++}`);
        if (this.partial) this.code.append(this.partial);
        this.body.append(this.code);
      }
      const block = this.partial ?? this.code ?? this.body;
      let span = block.lastElementChild as HTMLElement | null;
      if (span?.dataset.seq !== seq) {
        span = document.createElement("span");
        span.dataset.seq = seq;
        block.append(span);
      }
      if (span !== destination) flush();
      destination = span;
      data += part;
      first ??= span;
      if (closing) delete this.code;
      if (!pending) delete this.partial;
      this.lineStart = complete || pending;
    }
    flush();
    return first!;
  }
}

// A sequence identifies one source within this generation's tree. A text
// block can start on a different page after a prepend or an eviction.
class OutputList {
  inputs: InputMessages | undefined;
  mediaAck: Negotiated | undefined;
  readonly checked = new WeakSet<RootHistoryRecord>();
  private mediaRows = new WeakMap<RunFinish, HTMLElement>();
  private readonly sources = new Map<Sequence, HTMLElement>();
  private readonly folds = new Map<Sequence, Fold>();
  private revision = 0;
  private run = "";
  private last: RootHistoryRecord | undefined;
  private reply?: Reply;

  constructor(private readonly viewer: MediaViewer) {}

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
      node = this.viewer.row(row.media, "本轮生成图", true, this.mediaAck);
      node.querySelectorAll("button").forEach((button, i) => { button.dataset.anchor = row.seq + "-media-" + i; });
      this.mediaRows.set(row, node);
    }
    return node;
  }

  finishMedia(row: RunFinish, failed = false) {
    this.checked.add(row);
    if (failed) this.mediaRows.set(row, line("output-note", "未能核实本轮图片，可重新打开会话查看历史。"));
    const end = this.sources.get(row.seq);
    const node = this.picture(row);
    if (end && node) this.resize(() => end.after(node), atBottom());
  }

  clear() {
    this.inputs = undefined;
    this.bindMedia(undefined);
    this.folds.clear();
    this.clearRows();
  }

  private clearRows() {
    viewport.replaceChildren();
    this.sources.clear();
    this.run = "";
    this.last = undefined;
    delete this.reply;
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
    const row = this.inputs!.render(record);
    this.resize(() => {
      pending.replaceWith(row);
      this.sources.set(record.seq, row);
    }, atBottom());
  }

  private readingAnchor(history: HistoryWindow, excerpt: Excerpt) {
    const body = viewport.querySelector(".output-excerpt");
    if (!body || !excerpt.text) return this.anchor();
    const { top, bottom } = viewport.getBoundingClientRect();
    const range = document.createRange();
    range.selectNodeContents(body);
    if (range.getBoundingClientRect().bottom <= top) return this.anchor();
    if (!history.ready) return { scrollTop: viewport.scrollTop };

    // The excerpt concatenates only this run's root deltas. The first page
    // ends at the same head, but may start partway through that reply.
    const deltas = history.pages[0]?.records.filter(record =>
      record.run_id === excerpt.run_id && record.type === "delta" && record.text) ?? [];
    if (!deltas.length) return { scrollTop: 0 };
    const text = deltas.map(record => record.text).join("");
    let start = excerpt.truncated ? 0 : excerpt.text.length - text.length;
    if (start >= 0 && text.startsWith(excerpt.text.slice(start))) {
      // Measure the matching span before thinking and tools split the text.
      const nodes = document.createTreeWalker(body, NodeFilter.SHOW_TEXT);
      let node = nodes.nextNode() as Text;
      let offset = 0;
      function locate(index: number) {
        while (index > offset + node.length) {
          offset += node.length;
          node = nodes.nextNode() as Text;
        }
        return index - offset;
      }
      for (const record of deltas) {
        const end = Math.min(start + record.text!.length, excerpt.text.length);
        const left = locate(start);
        range.setStart(node, left);
        const right = locate(end);
        range.setEnd(node, right);
        const box = range.getBoundingClientRect();
        if (box.top >= bottom) break;
        if (box.bottom > top) return { seq: record.seq, offset: box.top - top };
        if (end === excerpt.text.length) break;
        start = end;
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
    const anchor = follow ? undefined : this.readingAnchor(history, excerpt);
    const focus = this.remember();
    const focused = viewport.contains(document.activeElement) ? (document.activeElement as HTMLElement).dataset.anchor : undefined;
    const offsets = new Map<string, number>();
    viewport.querySelectorAll("pre").forEach(block => {
      if (block.scrollLeft) offsets.set(block.dataset.anchor!, block.scrollLeft);
    });
    this.clearRows();
    if (!history.ready && (excerpt.text || excerpt.truncated)) {
      this.run = excerpt.run_id;
      const label = excerpt.truncated ? "回复节选 · 已截断" : "回复节选";
      const reply = new Reply();
      reply.body.classList.add("output-excerpt");
      reply.append(excerpt.run_id, excerpt.text);
      viewport.append(this.heading(excerpt.run_id, label), reply.body);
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
        viewport.append(line("output-note", "较早的实时输出已截断，重新打开会话可读取历史。"));
        this.last = undefined;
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

  append(record: RootHistoryRecord) {
    const { seq, type, text, run_id } = record;
    const previous = this.last;
    if (record === previous) {
      // LiveTail extended the last text chunk in place.
      this.reply!.append(seq, text!);
      return;
    }
    if (this.run !== run_id) {
      this.run = run_id;
      const time = new Date(record.at).toLocaleString("zh-CN", {
        month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false,
      });
      const heading = this.heading(run_id, time);
      if (record.type === "run.started") {
        const input = this.inputs?.render(record);
        if (input) viewport.append(input);
        this.sources.set(seq, input ?? heading);
      }
      viewport.append(heading);
    }
    this.last = record;
    if (record.candidate) {
      const notice = candidateNotice(record.candidate);
      // Keep the original input placeholder as the admission's replacement target.
      if (type === "candidate.switched") this.sources.set(seq, notice);
      viewport.append(notice);
    }
    if (type === "candidate.switched") return;
    if (type === "run.started" || type === "assistant_end") return;
    if (type === "model_fallback") {
      const notice = modelFallbackNotice(text);
      this.sources.set(seq, notice);
      viewport.append(notice);
      return;
    }
    if (type === "run.finished") {
      const end = line("state output-end", "");
      showState(end, record.state!);
      this.sources.set(seq, end);
      viewport.append(end);
      const picture = this.picture(record);
      if (picture) viewport.append(picture);
      return;
    }
    if (type === "delta" || type === "thinking") {
      if (previous?.type !== type || previous.run_id !== run_id) {
        this.reply = new Reply();
        if (type === "thinking") this.disclosure("思考", this.reply.body);
        else viewport.append(this.reply.body);
      }
      this.sources.set(seq, this.reply!.append(seq, text ?? ""));
      return;
    }
    // Tool calls may overlap and have no call identifier. Each event keeps
    // its own sequence, label and text, even across a history/live boundary.
    const kind = { tool_start: "调用", tool_progress: "进度", tool_end: "结果" }[type];
    const label = kind + " · " + (record.tool || "未命名工具");
    if (text && record.tool !== "ask_user") {
      const content = codeBlock(seq);
      content.textContent = text;
      const fold = this.disclosure(label, content);
      this.sources.set(seq, fold);
    } else {
      const item = line("output-meta", label);
      this.sources.set(seq, item);
      viewport.append(item);
    }
  }

  private heading(run: string, label: string) {
    const heading = line("output-run", "");
    const name = document.createElement("strong");
    name.textContent = "StarsCode";
    const id = document.createElement("code");
    id.tabIndex = 0;
    id.dataset.anchor = run;
    id.textContent = run;
    id.title = "轮次 ID " + run;
    id.onfocus = () => window.getSelection()?.selectAllChildren(id);
    heading.append(name, label, id);
    return heading;
  }

  private disclosure(label: string, body: HTMLElement) {
    const fold = document.createElement("details");
    const summary = document.createElement("summary");
    summary.textContent = label;
    fold.append(summary, body);
    viewport.append(fold);
    return fold;
  }
}

export class RootOutput {
  private generation = -1;
  private history: HistoryWindow | undefined;
  private excerpt!: Excerpt;
  private live = new LiveTail();
  private readonly list: OutputList;
  private busy = false;
  private filling?: Promise<void>;
  private error = "";
  private follow = true;

  constructor(private readonly session: ThreadSession, viewer: MediaViewer) {
    this.list = new OutputList(viewer);
    scope.tabIndex = status.tabIndex = 0;
    // The composer and pending items share the window with the conversation.
    // Resizing their rows should only move readers who were already following.
    viewport.onscroll = () => { this.follow = atBottom(); };
    viewport.addEventListener("toggle", () => { this.follow = atBottom(); }, true);
    new ResizeObserver(() => {
      if (this.follow) viewport.scrollTop = viewport.scrollHeight;
    }).observe(viewport);
    older.onclick = () => void this.read(this.history!.ready ? "older" : "first");
    newer.onclick = () => void this.read("newer");
    latest.onclick = () => {
      if (this.history!.base.run_id || this.history!.newer) {
        this.history = this.current();
        this.error = "";
        this.list.rebuild(this.history, this.live, this.excerpt, true);
        this.controls();
      }
      viewport.scrollTop = viewport.scrollHeight;
      this.follow = true;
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
        runInput.setCustomValidity("请输入 32 位小写十六进制轮次 ID。");
        runInput.reportValidity();
        return;
      }
      void this.read("first", new HistoryWindow({ ...this.history!.base, run_id }));
    };
    runInput.oninput = () => runInput.setCustomValidity("");
    viewport.onkeydown = (event) => {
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

  render(event?: TreeEvent) {
    const { generation, workspace, root } = this.session;
    if (this.generation !== generation) {
      this.generation = generation;
      this.history = undefined;
      this.live = new LiveTail();
      this.error = "";
      this.follow = true;
      this.list.clear();
      search.open = false;
      runInput.value = "";
      runInput.setCustomValidity("");
    }
    if (!root) return;
    if (!this.history) {
      this.history = new HistoryWindow({ workspace, tree_id: root.tree_id, head_seq: root.head_seq });
      this.excerpt = { ...root.root_reply, run_id: root.run_id };
      this.list.rebuild(this.history, this.live, this.excerpt, true);
    }
    if (!event) {
      const { connection, subscribed } = this.session;
      const enabled = subscribed && hasInputHistory(connection);
      const ack = subscribed && !this.session.deleteBlocked ? mediaHistory(connection) : undefined;
      if (this.list.inputs?.connection !== (enabled ? connection : undefined) || this.list.mediaAck !== ack) {
        this.list.inputs = enabled
          ? new InputMessages(connection, this.history.base, change => this.list.resize(change)) : undefined;
        this.list.bindMedia(ack);
        if (this.history.ready || this.live.records.length) {
          this.list.rebuild(this.history, this.live, this.excerpt, atBottom());
        }
      }
      return this.controls();
    }
    const record = rootRecord(event, root);
    if (!record || BigInt(record.seq) <= BigInt(this.history.base.head_seq)) return;
    const trimmed = this.live.append(record);
    // Let the subscription acknowledge this frame before starting any read.
    if ((record.type === "run.started" && this.list.inputs)
      || (this.list.mediaAck && this.list.missingMedia(record))) queueMicrotask(() => this.controls());
    if (this.history.newer || this.history.base.run_id) return;
    this.follow = atBottom();
    if (trimmed) this.list.rebuild(this.history, this.live, this.excerpt, this.follow);
    else {
      this.list.append(this.live.records.at(-1)!);
      if (this.follow) viewport.scrollTop = viewport.scrollHeight;
    }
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
    if ((inputs || mediaAck) && !this.busy && !this.filling) {
      const records = [...this.live.records, ...history.pages.flatMap(page => page.records)];
      const start = inputs && records.find(inputs.missing);
      const end = mediaAck && records.find(this.list.missingMedia);
      const fill = inputs && start ? this.fillInput(history, inputs, start)
        : mediaAck && end ? this.fillMedia(history, mediaAck, end) : undefined;
      if (fill) {
        this.filling = fill.finally(() => {
          delete this.filling;
          this.controls();
        });
      }
    }
    const pinned = history.base.run_id;
    const disabled = this.busy || !this.available;
    older.textContent = !history.ready && this.error ? "重试" : "更早";
    older.disabled = disabled || (history.ready && !history.older);
    newer.disabled = disabled || !history.newer;
    form.querySelector("button")!.disabled = disabled;
    scope.hidden = !pinned;
    if (pinnedId.textContent !== (pinned ?? "")) pinnedId.textContent = pinned ?? "";
    latest.textContent = pinned || history.newer ? "返回当前流" : "回到底部";
    latest.classList.toggle("return-live", !!pinned || history.newer);
    status.classList.toggle("error", this.available && !!this.error);
    status.textContent = this.session.connection.status !== "connected" ? "连接已断开，历史和实时更新已暂停。"
      : !this.session.subscribed ? "等待订阅后读取历史。"
      : !this.available ? "本次连接不支持读取历史。"
      : this.busy ? "正在读取历史…" : this.error;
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

  private async fillInput(history: HistoryWindow, inputs: InputMessages, start: RunStart) {
    const live = BigInt(start.seq) > BigInt(history.base.head_seq);
    const current = () => this.history === history && this.list.inputs === inputs
      && (!live || this.live.records.includes(start));
    try {
      const input = await readStartInput(history.base, start);
      if (!current()) return;
      start.input = input;
    } catch {
      if (!current()) return;
      inputs.failed.add(start);
    }
    if (live && this.live.accountInput(start) && !history.newer && !history.base.run_id) {
      this.list.rebuild(history, this.live, this.excerpt, atBottom());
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
      && this.list.inputs === inputs && this.list.mediaAck === mediaAck
      && (!switching || (search.open && target.base.run_id === runInput.value.trim()));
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
      const follow = switching || (direction === "first" && atBottom());
      if (mediaAck) for (const row of page.records) this.list.checked.add(row);
      target.insert(direction, page);
      this.history = target;
      this.list.rebuild(target, this.live, this.excerpt, follow);
      this.follow = atBottom();
      if (switching) {
        const reading = search.contains(document.activeElement);
        search.open = false;
        if (reading) search.querySelector("summary")!.focus();
      }
    } catch (error) {
      if (current()) {
        const code = (error as BridgeError)?.code;
        this.error = code === "not_found" ? "未找到指定会话或轮次。"
          : code === "storage_error" && inputs ? "读取历史或归档输入失败。"
          : "读取历史失败，请重试。";
      }
    } finally {
      // Only one bridge read at a time, even across a generation change.
      this.busy = false;
      this.controls();
    }
  }
}
