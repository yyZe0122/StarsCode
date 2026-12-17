import { t } from "./i18n";
import { root_history } from "./bridge";
import { candidateRows, checkCandidatePages } from "./candidate-notice";
import { element } from "./turn";
import type {
  ConnectionState, Failure, ModelFallback, RootHistoryPage, RootHistoryParams, RootHistoryRecord, RootView, RootViewParams, Sequence, TreeEvent,
} from "./types";

export type Direction = "first" | "older" | "newer";
export type RunStart = Extract<RootHistoryRecord, { type: "run.started" }>;
export type RunFinish = Extract<RootHistoryRecord, { type: "run.finished" }>;

export function mediaHistory(connection: ConnectionState) {
  if (connection.status === "connected" && connection.negotiated.capabilities.includes("root_history")
    && connection.negotiated.capabilities.includes("media_read")) return connection.negotiated;
}

export function hasInputHistory(connection: ConnectionState) {
  return connection.status === "connected" && connection.negotiated.capabilities.includes("root_history")
    && connection.negotiated.capabilities.includes("task_history");
}

// Each window has a fixed head, even as the subscription advances to later runs.
export class HistoryWindow {
  readonly pages: RootHistoryPage[] = [];
  ready = false;
  older = false;
  newer = false;

  constructor(readonly base: Pick<RootHistoryParams, "workspace" | "tree_id" | "head_seq" | "run_id">) {}

  async read(direction: Direction, includeInput: boolean, includeMedia = false, before?: Sequence) {
    const params: RootHistoryParams = { ...this.base };
    if (includeInput) params.include_input = true;
    if (includeMedia) params.include_media = true;
    if (direction === "first" && before) params.before_seq = before;
    if (direction === "older") params.before_seq = this.pages[0].next_before_seq!;
    if (direction === "newer") params.after_seq = this.pages.at(-1)!.next_after_seq!;
    const page = await root_history({ params });
    const { next_before_seq: first, next_after_seq: last } = page;
    // The bridge validates each page internally. Also require contiguous
    // physical ranges here, including pages with no visible records.
    if (page.tree_id !== params.tree_id || page.head_seq !== params.head_seq || page.run_id !== params.run_id
      || page.records.some(row => (row.type === "run.started" || row.type === "steer.applied")
        && (includeInput ? row.input?.kind !== "user" : !!row.input))
      || page.records.some(row => row.media && (!includeMedia || row.type !== "run.finished"
        || row.state !== "completed" || row.media.tree_id !== params.tree_id || row.media.mime !== "image/webp"))
      || (first && last && (
        (params.before_seq && BigInt(last) + 1n !== BigInt(params.before_seq))
        || (params.after_seq && BigInt(first) !== BigInt(params.after_seq) + 1n)
        || (direction === "first" && !params.before_seq && !params.run_id && last !== params.head_seq)
      ))) throw new Error(t("历史页与请求范围不符。", "History page does not match the requested range."));
    return page;
  }

  evicts(direction: Direction, seq?: Sequence) {
    if (!seq || this.pages.length < 3) return false;
    return direction === "older" ? BigInt(seq) >= BigInt(this.pages.at(-1)!.next_before_seq!)
      : direction === "newer" && BigInt(seq) <= BigInt(this.pages[0].next_after_seq!);
  }

  insert(direction: Direction, page: RootHistoryPage) {
    if (page.next_before_seq && this.pages.length) {
      const joined = direction === "older" ? [page, ...this.pages] : [...this.pages, page];
      checkCandidatePages(joined[0].next_before_seq!, joined.flatMap(p => candidateRows(p.records)));
    }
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

// At this run's admission head, the selected run covers exactly one row.
// This query has its own head and never updates the browsing window.
export async function readRunStart({ workspace, tree_id }: RootViewParams, { run_id, seq }: Pick<RunStart, "run_id" | "seq">,
  includeInput: boolean) {
  const start = new HistoryWindow({ workspace, tree_id, head_seq: seq, run_id });
  const page = await start.read("first", includeInput);
  const [row] = page.records;
  if (page.records.length !== 1 || page.has_more || page.next_before_seq !== seq || page.next_after_seq !== seq
    || row.type !== "run.started" || row.seq !== seq || row.run_id !== run_id) {
    throw new Error(t("未能核实本轮起始记录。", "Could not verify the start of this turn."));
  }
  return row;
}

// The state push contains no outcome or input. Only an applied state has
// a visible history row, at this exact physical sequence.
export async function readSteer({ workspace, tree_id }: RootViewParams, { seq, payload }: TreeEvent) {
  const { run_id, steer_id } = payload as { run_id: string; steer_id: string };
  const page = await root_history({ params: {
    workspace, tree_id, head_seq: seq, after_seq: (BigInt(seq) - 1n).toString(), include_input: true,
  } });
  const [row] = page.records;
  if (page.tree_id !== tree_id || page.run_id || page.head_seq !== seq || page.has_more
    || page.next_before_seq !== seq || page.next_after_seq !== seq || page.records.length > 1
    || row && (row.type !== "steer.applied" || row.seq !== seq || row.run_id !== run_id
      || row.steer_id !== steer_id || row.input?.kind !== "user")) {
    throw new Error(t("未能核实引导记录。", "Could not verify this guidance."));
  }
  if (row?.type === "steer.applied") return row;
}

// Live events never disclose references. Ask for exactly the committed
// physical finish row, without moving either paging or subscription cursors.
export async function readFinishMedia({ workspace, tree_id }: RootViewParams, { run_id, seq }: RunFinish) {
  const page = await root_history({ params: {
    workspace, tree_id, run_id, head_seq: seq, after_seq: (BigInt(seq) - 1n).toString(), include_media: true,
  } });
  const [row] = page.records;
  if (page.tree_id !== tree_id || page.run_id !== run_id || page.head_seq !== seq || page.has_more
    || page.next_before_seq !== seq || page.next_after_seq !== seq || page.records.length !== 1
    || row.type !== "run.finished" || row.seq !== seq || row.run_id !== run_id || row.state !== "completed"
    || (row.media && (row.media.tree_id !== tree_id || row.media.mime !== "image/webp"))) {
    throw new Error(t("未能核实本轮产物。", "Could not verify this turn's output."));
  }
  return row.media;
}

// ThreadProjection has already checked the run and its lifecycle. Read only
// fields also present in the ordinary root_history projection.
export function rootRecord({ seq, at, type, payload, candidate }: TreeEvent, root: RootView): RootHistoryRecord | undefined {
  if (type !== "run.started" && type !== "run.finished" && type !== "candidate.switched" && type !== "driver.event") return;
  const { run_id, task_id, event, error, failure, steered } = payload as {
    run_id: string;
    steered?: true;
    task_id?: string;
    error?: string;
    failure?: Failure;
    event: { task_id?: string; type: string; tool?: string; text?: string };
  };
  if (run_id !== root.run_id) return;
  const base = { seq, at, run_id };
  if (type === "run.started") return { ...base, type, ...(candidate && { candidate }), ...(steered && { steered }) };
  if (type === "run.finished") {
    const reason = root.state === "failed" && error === "official_permission_unavailable" ? error : undefined;
    return { ...base, type, state: root.state, ...(candidate && { candidate }), ...(reason && { reason }),
      ...(root.state === "failed" && failure && { failure }) };
  }
  if (type === "candidate.switched") {
    if (task_id === root.tree_id && candidate) return { ...base, type, candidate };
    return;
  }
  if (event.task_id && event.task_id !== root.tree_id) return;
  const { tool = "", text = "" } = event;
  switch (event.type) {
    case "delta":
    case "thinking":
      if (text) return { ...base, type: event.type, text };
      return;
    case "assistant_end":
      return { ...base, type: event.type };
    case "model_fallback":
      if (root.selection.driver !== "claude" || (text !== "session" && text !== "local")
        || Object.keys(event).some(key => key !== "type" && key !== "text" && key !== "task_id")) return;
      return { ...base, type: event.type, text };
    case "tool_start":
    case "tool_progress":
    case "tool_end":
      return { ...base, type: event.type, tool, text: tool === "ask_user" ? "" : text };
  }
}

export function modelFallbackNotice(scope: ModelFallback["text"]) {
  const notice = element("p", "", "model-fallback");
  notice.setAttribute("role", "note");
  notice.append(element("strong", t("Claude 官方回退", "Official Claude fallback")), scope === "session"
    ? t("主会话使用了备用模型。StarsCode 保留原模型选择。", "The main session used a fallback model. StarsCode kept the original model selection.")
    : t("仅局部响应使用了备用模型。StarsCode 保留原模型选择。",
      "Only part of the response used a fallback model. StarsCode kept the original model selection."));
  return notice;
}

const encoder = new TextEncoder();

function recordUnits(row: RootHistoryRecord) {
  return (row.text?.length ?? 0) + (row.tool?.length ?? 0) + (row.input?.text?.length ?? 0)
    + (row.candidate ? encoder.encode(JSON.stringify(row.candidate)).byteLength : 0);
}

// Coalesce tiny deltas into bounded text nodes. Keep the first sequence as
// their stable reading anchor and never join across an end marker or tool.
export class LiveTail {
  readonly records: RootHistoryRecord[] = [];
  readonly pendingSteers = new Set<TreeEvent>();
  truncated = false;
  private units = 0;
  private split = false;

  markSteer(event: TreeEvent) {
    this.pendingSteers.add(event);
    this.split = true;
  }

  append(record: RootHistoryRecord) {
    const last = this.records.at(-1);
    this.units += recordUnits(record);
    if ((record.type === "delta" || record.type === "thinking") && last?.type === record.type
      && last.run_id === record.run_id && last.text!.length + record.text!.length <= 4096
      && !this.split) {
      last.text += record.text!;
    } else {
      this.records.push(record);
    }
    this.split = false;
    return this.trim();
  }

  insertSteer(row: Extract<RootHistoryRecord, { type: "steer.applied" }>) {
    // Deltas, tool output and even the next turn can precede this read.
    const index = this.records.findIndex(r => BigInt(r.seq) >= BigInt(row.seq));
    if (index === 0 && this.truncated || index >= 0 && this.records[index].seq === row.seq) return;
    this.records.splice(index < 0 ? this.records.length : index, 0, row);
    this.units += recordUnits(row);
    this.trim();
  }

  accountInput(record: RunStart) {
    this.units += record.input?.text?.length ?? 0;
    return this.trim();
  }

  private trim() {
    if (this.records.length <= 512 && this.units <= (1 << 20)) return false;
    // Leave room for more arrivals before the next viewport rebuild.
    while (this.records.length > 1 && (this.records.length > 384 || this.units > 768 * 1024)) {
      const first = this.records.shift()!;
      this.units -= recordUnits(first);
    }
    this.truncated = true;
    return true;
  }
}
