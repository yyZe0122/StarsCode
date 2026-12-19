import { Channel } from "@tauri-apps/api/core";
import { logs_applied, logs_query, logs_subscribe, logs_unsubscribe } from "./bridge";
import { logsErrorCodes } from "./diagnostics-types";
import type {
  ConnectionState, CoreId, LogComponent, LogEntry, LogGapRange, LogLevel, LogsError, LogsFilter, LogsFrame,
  LogsPage, LogsPush, LogsQueryParams, RequestId, Sequence,
} from "./types";

export const logLevels = ["debug", "info", "warn", "error"] as const satisfies readonly LogLevel[];
export const logComponents = [
  "core", "worktree", "proctree", "modelcatalog", "injectscan", "config", "inspection",
] as const satisfies readonly LogComponent[];

export type DiagnosticsRow = LogEntry | LogGapRange;
export type DiagnosticsChange = "reset" | "status" | "older" | "newer" | "latest" | "tail";
export interface DiagnosticsView {
  filter: Readonly<LogsFilter>;
  phase: "waiting" | "opening" | "recovering" | "live" | "failed";
  error: LogsError["code"] | null;
  paging: boolean;
  historyHead: Sequence | null;
  history: readonly DiagnosticsRow[];
  older: boolean;
  newer: boolean;
  tail: readonly DiagnosticsRow[];
  truncated: boolean;
  // Last page on this connection. Its floor is capped at that query's head.
  snapshot: Pick<LogsPage, "head_seq" | "floor_seq" | "ingress_dropped"> | null;
}

type Direction = "older" | "newer" | "latest";
type PageConflict = (evicted: readonly DiagnosticsRow[], hideTail: boolean) => boolean;
interface Page {
  first: bigint;
  last: bigint;
  rows: DiagnosticsRow[];
  snapshot: NonNullable<DiagnosticsView["snapshot"]>;
}

interface Route {
  frames: Channel<LogsFrame>;
  id?: RequestId;
  pending?: LogsPush;
  // Rust delivers only one unconfirmed push. Hold it during history or an
  // outstanding local confirmation, even if it beats the corresponding reply.
  readyAfter?: Sequence;
}

export const tailLimit = 512;
const protocolError = { code: "protocol_error" } satisfies LogsError;

function release(subscription_id: RequestId) {
  void logs_unsubscribe({ subscription_id }).catch(() => {});
}

function matches(filter: LogsFilter, entry: LogEntry) {
  return (!filter.level || filter.level === entry.level)
    && (!filter.component || filter.component === entry.component)
    && (!filter.tree_id || filter.tree_id === entry.tree_id);
}

// Rust verifies the wire format, scan budget, floor and exact gap. Keep both
// ends of the covered interval, including a missing prefix, for reverse paging.
function scanned(page: LogsPage, params: LogsQueryParams, filter: LogsFilter): Page {
  const { head_seq, floor_seq, ingress_dropped, next_after_seq, next_before_seq, has_more, gap } = page;
  const forward = params.after_seq !== undefined;
  const low = BigInt(params.after_seq ?? "0") + 1n;
  const high = params.before_seq === undefined ? BigInt(params.head_seq) : BigInt(params.before_seq) - 1n;
  if (head_seq !== params.head_seq || (forward ? next_before_seq : next_after_seq) !== undefined
    || (has_more && !(forward ? next_after_seq : next_before_seq))) throw protocolError;
  const first = !forward && has_more ? BigInt(next_before_seq!) : low;
  const last = forward && has_more ? BigInt(next_after_seq!) : high;
  if (has_more && (first > last || (forward ? last >= high : first <= low))) throw protocolError;

  const filtered = !!(filter.level || filter.component || filter.tree_id);
  let previous = first - 1n;
  if (gap) {
    if (gap.code !== "cursor_expired" || BigInt(gap.from_seq) !== first || BigInt(gap.to_seq) > last) throw protocolError;
    previous = BigInt(gap.to_seq);
  }
  for (const entry of page.entries) {
    const seq = BigInt(entry.seq);
    if (seq <= previous || seq > last || (!filtered && seq !== previous + 1n) || !matches(filter, entry)) throw protocolError;
    previous = seq;
  }
  if (!filtered && previous !== last) throw protocolError;
  const rows = gap ? [gap, ...page.entries] : page.entries;
  return { first, last, rows, snapshot: { head_seq, floor_seq, ingress_dropped } };
}

export class DiagnosticsStream {
  private connection?: ConnectionState;
  private view: DiagnosticsView | null = null;
  private route: Route | null = null;
  private pages: Page[] = [];
  private applied: Sequence | null = null;
  private idle = Promise.resolve();

  // Apply both lists synchronously, preserving the reader's anchor and focus.
  // "latest" explicitly seeks the bottom. Only follow "tail" if already there.
  constructor(private readonly render: (view: Readonly<DiagnosticsView>, change: DiagnosticsChange) => void) {}

  connectionChanged(state: ConnectionState) {
    if (this.connection === state) return;
    this.connection = state;
    if (state.status === "closed") return this.close();
    if (this.view) this.start();
  }

  // An invalid form must leave the active filter and subscription intact.
  // Opening again explicitly starts from the latest page, even after cursor_ahead.
  open(input: { level?: string; component?: string; tree_id?: string } = {}): boolean {
    const filter: LogsFilter = {};
    const tree = input.tree_id?.trim();
    if (tree) {
      if (!/^[0-9a-f]{32}$/.test(tree)) return false;
      filter.tree_id = tree;
    }
    if (input.level) {
      const level = logLevels.find(value => value === input.level);
      if (!level) return false;
      filter.level = level;
    }
    if (input.component) {
      const component = logComponents.find(value => value === input.component);
      if (!component) return false;
      filter.component = component;
    }
    this.close();
    this.view = {
      filter, phase: "waiting", error: null, paging: false, historyHead: null,
      history: [], older: false, newer: false, tail: [], truncated: false, snapshot: null,
    };
    this.start("reset");
    return true;
  }

  retry() {
    if (this.view?.phase === "failed" && this.view.error !== "cursor_ahead") this.start();
  }

  close() {
    this.retire();
    this.view = null;
    this.pages = [];
    this.applied = null;
  }

  private retire() {
    const route = this.route;
    if (!route) return;
    this.route = null;
    route.frames.onmessage = () => {};
    if (route.id) release(route.id);
  }

  private show(patch: Partial<DiagnosticsView>, change: DiagnosticsChange = "status") {
    const previous = this.view!;
    const next = { ...previous, ...patch };
    this.render(next, change);
    if (this.view !== previous) return false;
    this.view = next;
    return true;
  }

  private fail(route: Route, error: unknown) {
    if (this.route !== route) return;
    this.retire();
    const code = (error as LogsError | null)?.code;
    this.show({ phase: "failed", paging: false, error: logsErrorCodes.find(value => value === code) ?? "command_failed" });
  }

  private start(change: DiagnosticsChange = "status") {
    this.retire();
    const state = this.connection;
    if (state?.status !== "connected" || this.view!.error === "cursor_ahead") {
      this.show({ phase: state?.status === "connected" ? "failed" : "waiting", paging: false }, change);
      return;
    }
    if (!this.show({ phase: "opening", paging: false, error: null, snapshot: null }, change)) return;
    const route: Route = { frames: new Channel<LogsFrame>() };
    this.route = route;
    route.frames.onmessage = frame => this.receive(route, frame);
    void this.subscribe(route, state.negotiated.instance_id).catch(error => this.fail(route, error));
  }

  private async subscribe(route: Route, expected_instance: CoreId) {
    const { subscription_id, head_seq } = await logs_subscribe({
      expected_instance, filter: this.view!.filter, frames: route.frames,
    });
    if (route !== this.route) return release(subscription_id);
    route.id = subscription_id;
    if (route.pending && route.pending.subscription_id !== subscription_id) throw protocolError;
    if (this.applied === null) {
      const page = await this.read(route, { head_seq });
      if (route !== this.route || !page || !this.insert("latest", page)) return;
      this.applied = head_seq;
    } else {
      let scan = this.applied;
      if (BigInt(scan) > BigInt(head_seq)) throw { code: "cursor_ahead" } satisfies LogsError;
      if (!this.show({ phase: "recovering" })) return;
      // A filtered page can advance the scan without applying anything.
      // Even at H a read refreshes the current instance's drop counter.
      do {
        const page = await this.read(route, { head_seq, after_seq: scan });
        if (route !== this.route || !page || !this.append(page.rows, page.snapshot)) return;
        scan = page.last.toString();
      } while (scan !== head_seq);
    }
    if (!this.show({ phase: "live" })) return;
    route.readyAfter = head_seq;
    void this.deliver(route);
  }

  private async read(route: Route, params: LogsQueryParams) {
    // Retiring a route can race an outstanding page. Serialize across that
    // change too, without letting a stale receipt populate the new window.
    await this.idle;
    if (route !== this.route) return;
    const filter = this.view!.filter;
    const request = logs_query({ subscription_id: route.id!, params: { ...params, limit: 128 } });
    this.idle = request.then(() => {}, () => {});
    return scanned(await request, params, filter);
  }

  async page(direction: Direction, conflict?: PageConflict) {
    const { route, view } = this;
    if (!route || !view || view.phase !== "live" || view.paging) return;
    if (direction !== "latest" && !view[direction]) return;
    if (direction === "latest" && !view.newer) {
      this.show({}, "latest");
      return;
    }
    const head_seq = view.historyHead!;
    const params: LogsQueryParams = direction === "older" ? { head_seq, before_seq: this.pages[0].first.toString() }
      : direction === "newer" ? { head_seq, after_seq: this.pages.at(-1)!.last.toString() }
      : { head_seq };
    if (!this.show({ paging: true })) return;
    try {
      const page = await this.read(route, params);
      if (route === this.route && page) this.insert(direction, page, conflict);
    } catch (error) {
      this.fail(route, error);
    }
  }

  private insert(direction: Direction, page: Page, conflict?: PageConflict) {
    const pages = direction === "latest" ? [page]
      : direction === "older" ? [page, ...this.pages].slice(0, 3) : [...this.pages, page].slice(-3);
    const historyHead = page.snapshot.head_seq;
    const newer = pages.at(-1)!.last < BigInt(historyHead);
    const evicted = this.pages.find(part => !pages.includes(part));
    if (evicted && conflict?.(evicted.rows, newer && !this.view!.newer)) {
      this.show({ paging: false });
      return false;
    }
    if (!this.show({
      historyHead, snapshot: page.snapshot, history: pages.flatMap(part => part.rows), paging: false,
      older: pages[0].first > 1n, newer,
    }, direction)) return false;
    this.pages = pages;
    return true;
  }

  private append(rows: DiagnosticsRow[], snapshot = this.view!.snapshot) {
    if (!rows.length) return this.show({ snapshot });
    const { tail, truncated } = this.view!;
    const next = [...tail, ...rows];
    if (!this.show({ tail: next.slice(-tailLimit), truncated: truncated || next.length > tailLimit, snapshot }, "tail")) {
      return false;
    }
    const last = rows.at(-1)!;
    this.applied = "seq" in last ? last.seq : last.to_seq;
    return true;
  }

  private receive(route: Route, frame: LogsFrame) {
    if (this.route !== route) return;
    if ((route.id && route.id !== frame.subscription_id)
      || (route.pending && route.pending.subscription_id !== frame.subscription_id)) return this.fail(route, protocolError);
    if (frame.kind === "ended") return this.fail(route, frame.error ?? { code: "subscription_closed" });
    if (route.pending) return this.fail(route, protocolError);
    route.pending = frame;
    void this.deliver(route);
  }

  private async deliver(route: Route) {
    if (!route.pending || route.readyAfter === undefined) return;
    const { pending, readyAfter } = route;
    delete route.pending;
    delete route.readyAfter;
    try {
      const { filter } = this.view!;
      const row: DiagnosticsRow = pending.kind === "log_entry" ? pending.entry
        : { code: pending.code, from_seq: pending.from_seq, to_seq: pending.to_seq };
      const first = BigInt("seq" in row ? row.seq : row.from_seq);
      const seq = "seq" in row ? row.seq : row.to_seq;
      if (first <= BigInt(readyAfter) || BigInt(seq) < first
        || (!filter.level && !filter.component && !filter.tree_id && first !== BigInt(readyAfter) + 1n)
        || ("seq" in row ? !matches(filter, row) : row.code !== "slow_consumer")) throw protocolError;
      if (!this.append([row])) return;
      await logs_applied({ subscription_id: pending.subscription_id, seq });
      if (this.route !== route) return;
      route.readyAfter = seq;
      void this.deliver(route);
    } catch (error) {
      this.fail(route, error);
    }
  }
}
