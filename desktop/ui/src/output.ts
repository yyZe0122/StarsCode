import { HistoryWindow, LiveTail, rootRecord, type Direction } from "./history";
import type { ThreadSession } from "./session";
import { showState } from "./tree";
import type { BridgeError, RootHistoryRecord, RootReply, Sequence, TreeEvent } from "./types";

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

// A sequence identifies one source within this generation's tree. A text
// block can start on a different page after a prepend or an eviction.
class OutputList {
  private readonly sources = new Map<Sequence, HTMLElement>();
  private readonly folds = new Map<Sequence, Fold>();
  private revision = 0;
  private last: RootHistoryRecord | undefined;

  clear() {
    viewport.replaceChildren();
    this.sources.clear();
    this.folds.clear();
    this.last = undefined;
  }

  private position(node: HTMLElement) {
    const visible = node.closest("details:not([open])") ?? node;
    return visible.getBoundingClientRect();
  }

  anchor() {
    const { top, bottom } = viewport.getBoundingClientRect();
    for (const [seq, node] of this.sources) {
      const box = this.position(node);
      if (box.bottom > top && box.top < bottom) return { seq, offset: box.top - top };
    }
  }

  private readingAnchor(history: HistoryWindow, excerpt: Excerpt) {
    const body = viewport.querySelector(".output-excerpt")?.firstChild;
    if (!body) return this.anchor();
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
      for (const record of deltas) {
        const end = Math.min(start + record.text!.length, excerpt.text.length);
        range.setStart(body, start);
        range.setEnd(body, end);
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
    this.sources.clear();
    this.last = undefined;
    viewport.replaceChildren();
    if (!history.ready && (excerpt.text || excerpt.truncated)) {
      const label = excerpt.truncated ? "根回复节选 · 已截断" : "根回复节选";
      viewport.append(line("output-note", label + " · " + excerpt.run_id),
        line("output-body output-excerpt", excerpt.text));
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
        viewport.append(line("output-note", "较早的实时输出已截断，可重新打开线程读取历史。"));
        this.last = undefined;
      }
      for (const record of live.records) this.append(record);
    }
    this.restore();
    if (focus.length) {
      const source = focus.map(seq => this.sources.get(seq)).find(Boolean);
      const summary = source?.closest("details")?.querySelector("summary");
      (summary ?? viewport).focus({ preventScroll: true });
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
      this.sources.get(seq)!.textContent = text!;
      return;
    }
    if (previous?.run_id !== run_id) {
      const heading = line("output-run", "轮次 ");
      const code = document.createElement("code");
      code.textContent = run_id;
      heading.append(code);
      viewport.append(heading);
      if (type === "run.started") this.sources.set(seq, heading);
    }
    this.last = record;
    if (type === "run.started" || type === "assistant_end") return;
    if (type === "run.finished") {
      const end = line("state", "");
      showState(end, record.state!);
      this.sources.set(seq, end);
      viewport.append(end);
      return;
    }
    if (type === "delta" || type === "thinking") {
      const span = document.createElement("span");
      span.textContent = text ?? "";
      this.sources.set(seq, span);
      const joins = previous?.type === type && previous.run_id === run_id;
      const body = joins ? this.sources.get(previous.seq)!.parentElement! : line("output-body", "");
      body.append(span);
      if (!joins) {
        if (type === "thinking") this.disclosure("思考", body);
        else viewport.append(body);
      }
      return;
    }
    // Tool calls may overlap and have no call identifier. Each event keeps
    // its own sequence, label and text, even across a history/live boundary.
    const kind = { tool_start: "调用", tool_progress: "进度", tool_end: "结果" }[type];
    const label = kind + " · " + (record.tool || "未命名工具");
    if (text && record.tool !== "ask_user") {
      const fold = this.disclosure(label, line("output-tool", text));
      this.sources.set(seq, fold);
    } else {
      const item = line("output-meta", label);
      this.sources.set(seq, item);
      viewport.append(item);
    }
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
  private readonly list = new OutputList();
  private busy = false;
  private error = "";

  constructor(private readonly session: ThreadSession) {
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
      viewport.focus();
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
    if (!event) return this.controls();
    const record = rootRecord(event, root);
    if (!record || BigInt(record.seq) <= BigInt(this.history.base.head_seq)) return;
    const trimmed = this.live.append(record);
    if (this.history.newer || this.history.base.run_id) return;
    const follow = atBottom();
    if (trimmed) this.list.rebuild(this.history, this.live, this.excerpt, follow);
    else {
      this.list.append(this.live.records.at(-1)!);
      if (follow) viewport.scrollTop = viewport.scrollHeight;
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
    const pinned = history.base.run_id;
    const disabled = this.busy || !this.available;
    older.textContent = !history.ready && this.error ? "重试" : "更早";
    older.disabled = disabled || (history.ready && !history.older);
    newer.disabled = disabled || !history.newer;
    form.querySelector("button")!.disabled = disabled;
    scope.hidden = !pinned;
    pinnedId.textContent = pinned ?? "";
    latest.textContent = pinned || history.newer ? "返回当前流" : "回到底部";
    status.textContent = !this.session.subscribed ? "等待订阅后读取历史。"
      : !this.available ? "本次连接不支持读取历史。"
      : this.busy ? "正在读取历史…" : this.error;
  }

  private async read(direction: Direction, target = this.history!) {
    if (this.busy || !this.available) return;
    const original = this.history;
    const requested = this.list.anchor();
    this.busy = true;
    this.error = "";
    this.controls();
    try {
      const page = await target.read(direction);
      if (this.history !== original || !this.available) return;
      const switching = target !== original;
      // While waiting, the reader may have moved to the page about to be
      // evicted. In that case leave the visible window and its cursors intact.
      if (page.next_before_seq && target.evicts(direction, this.list.anchor()?.seq)
        && !target.evicts(direction, requested?.seq)) return;
      const follow = switching || (direction === "first" && atBottom());
      target.insert(direction, page);
      this.history = target;
      this.list.rebuild(target, this.live, this.excerpt, follow);
      if (switching) {
        const reading = search.contains(document.activeElement) || document.activeElement === document.body;
        search.open = false;
        if (reading) viewport.focus();
      }
    } catch (error) {
      if (this.history === original && this.available) {
        const reason = error instanceof Error ? error.message : (error as BridgeError)?.code ?? String(error);
        this.error = "读取历史失败 · " + reason;
      }
    } finally {
      // Only one bridge read at a time, even across a generation change.
      this.busy = false;
      this.controls();
    }
  }
}
