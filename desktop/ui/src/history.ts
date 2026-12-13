import { root_history } from "./bridge";
import type { RootHistoryPage, RootHistoryParams, RootHistoryRecord, RootView, Sequence, TreeEvent } from "./types";

export type Direction = "first" | "older" | "newer";

// Each window has a fixed head, even as the subscription advances to later runs.
export class HistoryWindow {
  readonly pages: RootHistoryPage[] = [];
  ready = false;
  older = false;
  newer = false;

  constructor(readonly base: Pick<RootHistoryParams, "workspace" | "tree_id" | "head_seq" | "run_id">) {}

  async read(direction: Direction) {
    const params: RootHistoryParams = { ...this.base };
    if (direction === "older") params.before_seq = this.pages[0].next_before_seq!;
    if (direction === "newer") params.after_seq = this.pages.at(-1)!.next_after_seq!;
    const page = await root_history({ params });
    const { next_before_seq: first, next_after_seq: last } = page;
    // The bridge validates each page internally. Also require contiguous
    // physical ranges here, including pages with no visible records.
    if (page.tree_id !== params.tree_id || page.head_seq !== params.head_seq || page.run_id !== params.run_id
      || (first && last && (
        (params.before_seq && BigInt(last) + 1n !== BigInt(params.before_seq))
        || (params.after_seq && BigInt(first) !== BigInt(params.after_seq) + 1n)
        || (direction === "first" && !params.run_id && last !== params.head_seq)
      ))) throw new Error("历史页与请求范围不符。");
    return page;
  }

  evicts(direction: Direction, seq?: Sequence) {
    if (!seq || this.pages.length < 3) return false;
    return direction === "older" ? BigInt(seq) >= BigInt(this.pages.at(-1)!.next_before_seq!)
      : direction === "newer" && BigInt(seq) <= BigInt(this.pages[0].next_after_seq!);
  }

  insert(direction: Direction, page: RootHistoryPage) {
    this.ready = true;
    if (direction === "newer") this.newer = page.has_more;
    else this.older = page.has_more;
    if (!page.next_before_seq) return;
    if (direction === "older") {
      if (this.pages.length === 3) {
        this.pages.pop();
        this.newer = true;
      }
      this.pages.unshift(page);
    } else {
      if (this.pages.length === 3) {
        this.pages.shift();
        this.older = true;
      }
      this.pages.push(page);
    }
  }
}

// ThreadProjection has already checked the run and its lifecycle. Read only
// fields also present in the ordinary root_history projection.
export function rootRecord({ seq, at, type, payload }: TreeEvent, root: RootView): RootHistoryRecord | undefined {
  if (type !== "run.started" && type !== "run.finished" && type !== "driver.event") return;
  const { run_id, event } = payload as {
    run_id: string;
    event: { task_id?: string; type: string; tool?: string; text?: string };
  };
  if (run_id !== root.run_id) return;
  const base = { seq, at, run_id };
  if (type === "run.started") return { ...base, type };
  if (type === "run.finished") return { ...base, type, state: root.state };
  if (event.task_id && event.task_id !== root.tree_id) return;
  const { tool = "", text = "" } = event;
  switch (event.type) {
    case "delta":
    case "thinking":
      if (text) return { ...base, type: event.type, text };
      return;
    case "assistant_end":
      return { ...base, type: event.type };
    case "tool_start":
    case "tool_progress":
    case "tool_end":
      return { ...base, type: event.type, tool, text: tool === "ask_user" ? "" : text };
  }
}

// Coalesce tiny deltas into bounded text nodes. Keep the first sequence as
// their stable reading anchor and never join across an end marker or tool.
export class LiveTail {
  readonly records: RootHistoryRecord[] = [];
  truncated = false;
  private units = 0;

  append(record: RootHistoryRecord) {
    const last = this.records.at(-1);
    this.units += (record.text?.length ?? 0) + (record.tool?.length ?? 0);
    if ((record.type === "delta" || record.type === "thinking") && last?.type === record.type
      && last.run_id === record.run_id && last.text!.length + record.text!.length <= 4096) {
      last.text += record.text!;
    } else {
      this.records.push(record);
    }
    if (this.records.length <= 512 && this.units <= (1 << 20)) return false;
    // Leave room for more arrivals before the next viewport rebuild.
    while (this.records.length > 1 && (this.records.length > 384 || this.units > 768 * 1024)) {
      const first = this.records.shift()!;
      this.units -= (first.text?.length ?? 0) + (first.tool?.length ?? 0);
    }
    this.truncated = true;
    return true;
  }
}
