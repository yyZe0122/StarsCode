import { t } from "./i18n";
import { root_history, root_turns } from "./bridge";
import { element } from "./turn";
import { inlineBody } from "./turn-items";
import { hiddenToolText } from "./tool-call";
import type {
  ConnectionState, ConversationTurn, Failure, ModelFallback, RootHistoryRecord, RootTurnsPage, RootTurnsParams,
  RootView, RootViewParams, Sequence, TreeEvent, TurnItem,
} from "./types";

export type Direction = "first" | "older" | "newer";
export type RunStart = Extract<RootHistoryRecord, { type: "run.started" }>;
export type RunFinish = Extract<RootHistoryRecord, { type: "run.finished" }>;

export function mediaHistory(connection: ConnectionState) {
  if (connection.status === "connected" && connection.negotiated.capabilities.includes("core")
    && connection.negotiated.capabilities.includes("media")) return connection.negotiated;
}

export function hasInputHistory(connection: ConnectionState) {
  return connection.status === "connected" && connection.negotiated.capabilities.includes("core");
}

export interface HistoryTurn extends ConversationTurn {
  start: RunStart;
  end?: RunFinish;
  body?: TurnItem[];
  processItems?: TurnItem[];
  bodyError?: boolean;
  processError?: boolean;
  processRequest?: Sequence;
}

type TurnPage = Omit<RootTurnsPage, "turns"> & { before: Sequence | undefined; turns: HistoryTurn[] };
type Snapshot = RootViewParams & { head_seq: Sequence; run_id?: string };

function invalidPage(): never {
  throw new Error(t("轮次页与请求范围不符。", "Turn page does not match the requested range."));
}

function project(turn: ConversationTurn, params: RootTurnsParams): HistoryTurn {
  const { run_id, start_seq, started_at, state, input, media, end_seq, ended_at, source, process } = turn;
  if (BigInt(start_seq) <= 0n || BigInt(start_seq) > BigInt(params.head_seq)
    || (state === "running" ? end_seq || ended_at : !end_seq || !ended_at || BigInt(end_seq) <= BigInt(start_seq)
      || BigInt(end_seq) > BigInt(params.head_seq))
    || source !== "user" && source !== "workflow_followup"
    || input && (source !== "user" || !params.include_input || input.kind !== "user")
    || params.include_input && source === "user" && !input
    || media && (!params.include_media || state !== "completed" || media.tree_id !== params.tree_id || media.mime !== "image/webp")
    || !Number.isSafeInteger(turn.body_count) || turn.body_count < 0
    || process.item_count !== process.thinking_blocks + process.tool_calls + process.tool_progress + process.tool_results
    || process.issues.some(issue => BigInt(issue.first_item_index) < 0n || BigInt(issue.first_item_index) >= BigInt(process.item_count))) invalidPage();
  const start: RunStart = { type: "run.started", run_id, seq: start_seq, at: started_at,
    ...(source === "user" && input && { input: { ...input, kind: "user" } }), ...(turn.steered && { steered: true }) };
  const result: HistoryTurn = { ...turn, start };
  if (end_seq && ended_at) result.end = { type: "run.finished", run_id, seq: end_seq, at: ended_at, state,
    ...(media && { media }), ...(turn.failure && { failure: turn.failure }),
    ...(turn.reason === "official_permission_unavailable" && { reason: turn.reason }) };
  const body = inlineBody(turn, params.head_seq, !!params.include_input);
  if (body) result.body = body;
  return result;
}

// Pages are chronological. The wire only pages backwards. To move forward
// replay exactly the request that produced each evicted newer page at H.
export class HistoryWindow {
  readonly pages: TurnPage[] = [];
  private readonly forward: (Sequence | undefined)[] = [];

  constructor(readonly base: Snapshot) {}

  get ready() { return this.pages.length > 0; }
  get older() { return !!this.pages[0]?.has_more; }
  get newer() { return this.forward.length > 0; }
  get turns() { return this.pages.flatMap(page => page.turns); }

  async read(direction: Direction, includeInput: boolean, includeMedia = false) {
    const { workspace, tree_id, head_seq, run_id } = this.base;
    const before = direction === "older" ? this.pages[0].next_before_start_seq!
      : direction === "newer" ? this.forward.at(-1) : undefined;
    const params: RootTurnsParams = { workspace, tree_id, head_seq,
      ...(run_id ? { run_id } : { limit: 16, ...(before && { before_start_seq: before }) }),
      ...(includeInput && { include_input: true }), ...(includeMedia && { include_media: true }) };
    const page = await root_turns({ params });
    if (page.tree_id !== tree_id || page.head_seq !== head_seq || page.run_id !== run_id
      || page.turns.length > (params.limit ?? 1)
      || run_id && (page.turns[0]?.run_id !== run_id || page.has_more)) invalidPage();
    const turns = page.turns.map(turn => project(turn, params));
    if (!turns.length) {
      if (before || run_id || page.has_more || page.next_before_start_seq || direction !== "first") invalidPage();
      return { ...page, before, turns };
    }
    const first = turns[0].start_seq;
    const last = turns.at(-1)!;
    if (new Set(turns.map(turn => turn.run_id)).size !== turns.length
      || page.has_more !== (page.next_before_start_seq !== undefined)
      || turns.some((turn, i) => i && BigInt(turns[i - 1].end_seq ?? head_seq) >= BigInt(turn.start_seq))
      || page.has_more && page.next_before_start_seq !== first
      || before && BigInt(last.end_seq ?? head_seq) >= BigInt(before)
      || direction === "newer" && (!page.has_more || this.pages.at(-1)!.before !== first)) invalidPage();
    return { ...page, before, turns };
  }

  evicts(direction: Direction, run?: string) {
    if (!run || this.pages.length < 3) return false;
    if (direction === "older") return !this.pages.slice(0, 2).some(page => page.turns.some(turn => turn.run_id === run));
    return direction === "newer" && this.pages[0].turns.some(turn => turn.run_id === run);
  }

  insert(direction: Direction, page: TurnPage) {
    if (direction === "older") {
      if (this.pages.length === 3) this.forward.push(this.pages.pop()!.before);
      this.pages.unshift(page);
    } else {
      if (direction === "newer") this.forward.pop();
      if (this.pages.length === 3) this.pages.shift();
      this.pages.push(page);
    }
  }
}

// At this run's admission head, the selected run covers exactly one row.
// This query has its own head and never updates the browsing window.
export async function readRunStart({ workspace, tree_id }: RootViewParams, { run_id, seq }: Pick<RunStart, "run_id" | "seq">,
  includeInput: boolean) {
  const page = await root_history({ params: { workspace, tree_id, head_seq: seq, run_id,
    ...(includeInput && { include_input: true }) } });
  const [row] = page.records;
  if (page.tree_id !== tree_id || page.head_seq !== seq || page.run_id !== run_id
    || page.records.length !== 1 || page.has_more || page.next_before_seq !== seq || page.next_after_seq !== seq
    || row.type !== "run.started" || row.seq !== seq || row.run_id !== run_id
    || (includeInput ? row.input?.kind !== "user" : !!row.input)) {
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
    event: { task_id?: string; type: string; tool?: string; tool_call_seq?: Sequence; text?: string };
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
      return { ...base, type: event.type, tool, text: hiddenToolText(event.type, tool) ? "" : text,
        ...(event.tool_call_seq && { tool_call_seq: event.tool_call_seq }) };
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
  readonly sources = new WeakMap<RunStart, ConversationTurn["source"]>();
  readonly failedStarts = new WeakSet<RunStart>();
  continuation?: boolean;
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
