import { ended, graphStatus, permitted, workflowSessionPages } from "./workflow-summaries";
import type { ThreadSession } from "./session";
import type { createSessionActions } from "./session-actions";
import type { ListWorkflowSessionsParams, Negotiated, WorkflowRef, WorkflowSessionSummary } from "./types";
import { createWorkflowSessionList } from "./workflow-session-list";
import type { WorkflowSnapshot } from "./workflow-stream";

type View = ListWorkflowSessionsParams["view"];
type Row = WorkflowSessionSummary;
type Status = Row["status"];

function pageState() {
  return { items: new Map<string, Row>(), epoch: 0, next: "", pages: 0, partial: false, failed: false, loading: false };
}
export type WorkflowPages = Record<View, ReturnType<typeof pageState>>;

export function createWorkflowRuns(session: ThreadSession, loaded: () => void,
  actions: ReturnType<typeof createSessionActions>["workflowActions"],
  prepare: (ref: WorkflowRef, workspace: string, name: string) => void, onFinished?: (tree: string) => void,
  filterChains?: (archived: boolean) => void) {
  const pages: WorkflowPages = { active: pageState(), ended: pageState(), archived: pageState() };
  const reading = new Map<View, Map<string, Row>>();
  const navigation = document.getElementById("stars-navigation")!;
  let epoch = 0;
  let scheduled = false;
  // Retain only the last confirmed status, never a previous tree's graph.
  const projections = new Map<string, { head: bigint; status: Status }>();
  let summaries = new Map<string, Row>();
  let readable: (row: Row) => boolean;
  // Missing rows never release a definition. A launch receipt may arrive
  // before the tree is indexed or after its first terminal snapshot.
  const active = new Map<string, { workspace: string; key: string | undefined; ref: WorkflowRef }>();
  const finished = new Set<string>();
  const list = createWorkflowSessionList(session, actions, prepare, reload, more, filterChains);
  session.notifications?.onWorkflows(mergeObserved);

  function remember(id: string, workspace: string, ref: WorkflowRef | undefined, terminal: boolean, key?: string) {
    if (terminal || session.isRemoved(id)) {
      active.delete(id);
      // A verified terminal summary can retire a draft in another project.
      if (terminal && !finished.has(id)) onFinished?.(id);
      finished.add(id);
      return;
    }
    const prior = active.get(id);
    if (finished.has(id) || prior && !key) return;
    // The first summary identifies the launch directory even if Core
    // returned its canonical path instead of the spelling used to start it.
    if (prior && key && !prior.key && session.knownDirectory(prior.workspace, key)) {
      session.indexWorkspace({ workspace: prior.workspace, workspace_key: key });
    }
    ref ??= prior?.ref;
    if (ref) active.set(id, { workspace, key: key ?? session.indexedKey(workspace), ref });
  }

  function recordStarted(workspace: string, id: string, ref: WorkflowRef, ack: Negotiated) {
    if (!permitted(session)) return;
    if (session.connection.status === "connected" && session.connection.negotiated === ack) {
      session.notifications?.started("workflow", workspace, id);
    }
    remember(id, workspace, ref, false);
    if (!navigation.hidden) reload();
  }

  // Questions and tool approvals live on the root, not the graph. Once
  // confirmed at this head, a running graph cannot dismiss them.
  function waiting(id: string, seq: string) {
    const graph = projections.get(id);
    if (graph?.status !== "running" || graph.head !== BigInt(seq)) return;
    graph.status = "waiting";
    render();
  }

  function withGraph(row: Row) {
    const graph = projections.get(row.tree_id);
    const head = BigInt(row.head_seq);
    if (!graph || graph.head < head || ended(row.status)) return row;
    if (graph.head === head && graph.status === "running" && row.status === "waiting") graph.status = "waiting";
    // Only a summary owns its title, archive state and writable base head.
    return graph.status === row.status ? row : { ...row, status: graph.status };
  }

  function render() {
    const rows = new Map<string, Row>();
    const fresh = new Set<Row>();
    for (const page of Object.values(pages)) {
      for (const [id, row] of page.items) {
        if (session.isRemoved(id) || session.isArchived(id) !== !!row.archived_at) continue;
        const prior = rows.get(id);
        if (prior && BigInt(prior.head_seq) >= BigInt(row.head_seq)) continue;
        const item = withGraph(row);
        rows.set(id, item);
        if (page.epoch === epoch) fresh.add(item);
      }
    }
    summaries = rows;
    const token = epoch;
    const owner = session.connection;
    const current = (row: Row) => token === epoch && fresh.has(row) && summaries.get(row.tree_id) === row
      && owner === session.connection && permitted(session) && session.knownDirectory(row.workspace, row.workspace_key)
      && !session.isRemoved(row.tree_id) && session.isArchived(row.tree_id) === !!row.archived_at;
    readable = current;
    list.render(pages, rows, permitted(session), (row, writing) => current(row)
      && (!writing || (projections.get(row.tree_id)?.head ?? 0n) <= BigInt(row.head_seq)
        && (session.root?.tree_id !== row.tree_id || BigInt(session.root.head_seq) <= BigInt(row.head_seq))));
  }

  function* conversations() {
    const current = readable;
    for (const row of summaries.values()) {
      // A graph can prove a newer status without changing the list's write precondition.
      const graph = projections.get(row.tree_id);
      const statusHead = graph && graph.status === row.status && graph.head > BigInt(row.head_seq)
        ? String(graph.head) : row.head_seq;
      if (current(row)) yield { row, statusHead, current: () => current(row) };
    }
  }

  // The observer has already checked the connection, directory and head.
  // Patch both the displayed page and any copy awaiting its next cursor.
  // A terminal beyond loaded history releases its lock without adding a row.
  function mergeObserved(rows: Row[]) {
    let changed = false;
    for (const row of rows) {
      const id = row.tree_id;
      const terminal = ended(row.status);
      session.indexWorkspace(row);
      remember(id, row.workspace, row.workflow_ref, terminal, row.workspace_key);
      const prior = pages.active.items.get(id);
      if (terminal) {
        reading.get("active")?.delete(id);
        if (!pages.active.items.delete(id)) continue;
        const history = pages.ended;
        if (history.pages && (!history.next || id <= history.next)) {
          history.items.set(id, row);
          reading.get("ended")?.set(id, row);
        }
      } else {
        const incoming = reading.get("active");
        if (incoming?.has(id)) incoming.set(id, row);
        if (!prior || prior.head_seq === row.head_seq && prior.status === row.status
          && (!session.showSessionModels || prior.model_ref === row.model_ref)) continue;
        pages.active.items.set(id, row);
      }
      changed = true;
    }
    if (changed) render();
  }

  async function read(view: View, append: boolean) {
    const token = epoch;
    const owner = session.connection;
    const current = () => token === epoch && session.connection === owner && permitted(session);
    const target = pages[view];
    const count = append ? target.pages + 1 : Math.max(1, target.pages);
    const result = append ? { ...target, items: new Map(target.items) } : pageState();
    reading.set(view, result.items);
    result.epoch = token;
    target.loading = true;
    target.failed = false;
    list.notice(pages, true);
    try {
      for await (const page of workflowSessionPages(session, view, current, result.next)) {
        if (!current()) return;
        result.partial ||= page.partial;
        result.next = page.next_after_id ?? "";
        result.pages++;
        for (const row of page.workflow_sessions) {
          const id = row.tree_id;
          if (session.isRemoved(id)) continue;
          if (!session.rememberHead(row)) {
            const known = summaries.get(id);
            if (known && !session.isRemoved(id) && session.isArchived(id) === !!known.archived_at
              && (view === "active") !== ended(known.status)) result.items.set(id, known);
            else result.partial = true;
            continue;
          }
          session.indexWorkspace(row);
          session.markWorkflowTree(id);
          remember(id, row.workspace, row.workflow_ref, ended(row.status), row.workspace_key);
          session.notifications?.workflow(row);
          result.items.set(id, row);
        }
        if (view === "active" && result.next && !target.pages && result.pages === 1) {
          Object.assign(target, result, { items: new Map(result.items), loading: true });
          render();
        }
        if (view !== "active" && result.pages >= count) break;
      }
      if (!current()) return;
      Object.assign(target, result);
    } catch {
      if (!current()) return;
      target.failed = true;
      target.partial ||= result.partial;
      for (const [id, row] of result.items) target.items.set(id, row);
    }
    reading.delete(view);
    target.loading = false;
    render();
    loaded();
  }

  function more(view: "ended" | "archived") {
    const page = pages[view];
    if (!scheduled && !page.loading && permitted(session) && (page.next || !page.pages || page.failed)) {
      void read(view, !!page.next && !page.failed && page.epoch === epoch);
    }
  }

  // One refresh per synchronous burst, including a write receipt followed by
  // a root refresh. Invalidate an older read before it can publish another page.
  function reload() {
    if (scheduled) return;
    scheduled = true;
    const token = ++epoch;
    queueMicrotask(() => {
      if (token !== epoch) return;
      scheduled = false;
      if (!permitted(session)) return reset();
      void read("active", false);
      void read("ended", false);
      if (list.archived) void read("archived", false);
      else pages.archived = pageState();
    });
  }

  function reset() {
    ++epoch;
    scheduled = false;
    reading.clear();
    projections.clear();
    if (session.connection.status === "connected" || session.connection.status === "closed") {
      pages.active = pageState();
      pages.ended = pageState();
      pages.archived = pageState();
      if (!permitted(session)) {
        active.clear();
        finished.clear();
        list.clear();
      }
    }
    render();
    if (!navigation.hidden && permitted(session)) reload();
  }

  function follow(view: WorkflowSnapshot) {
    const { connection } = session;
    if (connection.status !== "connected" || view.instance_id !== connection.negotiated.instance_id || !permitted(session)
      || view.workspace !== session.workspace || view.tree_id !== session.selectedTree || session.isRemoved(view.tree_id)) return;
    const previous = projections.get(view.tree_id);
    const known = summaries.get(view.tree_id);
    const head = BigInt(view.head_seq);
    if (previous && previous.head > head || known && BigInt(known.head_seq) > head) return;
    let status = graphStatus(view, session);
    if (finished.has(view.tree_id) && !ended(status)) return;
    if (status === "running" && (previous?.head === head && previous.status === "waiting"
      || known?.head_seq === view.head_seq && known.status === "waiting")) status = "waiting";
    const changed = (known?.status ?? previous?.status) !== status;
    projections.set(view.tree_id, { head, status });
    remember(view.tree_id, view.workspace, undefined, ended(status));
    if (changed) {
      render();
      reload();
    }
  }

  function unfinished(ref: WorkflowRef) {
    const key = session.directoryKey(session.workspace);
    return [...active].filter(([id, run]) => !session.isRemoved(id) && run.ref.scope === ref.scope
      && run.ref.workflow_id === ref.workflow_id
      && (ref.scope === "global" || key === (run.key ?? session.directoryKey(run.workspace)))).map(([id]) => id);
  }

  return { follow, waiting, reset, render, reload, recordStarted, unfinished, conversations, resetFilter: list.resetFilter,
    viewed(row: Pick<Row, "tree_id" | "head_seq">) { list.viewed(row.tree_id, row.head_seq); },
    enter(workspace: string) { list.enter(workspace); render(); reload(); },
    reference: (id: string) => summaries.has(id) ? summaries.get(id)?.workflow_ref : active.get(id)?.ref,
    summary: (id: string) => summaries.get(id),
    workspace: (id: string) => summaries.get(id)?.workspace ?? active.get(id)?.workspace,
    get loading() { return scheduled || pages.active.loading; } };
}
