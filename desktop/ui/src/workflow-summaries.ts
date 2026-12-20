import { list_workflow_sessions, supportsWorkflowSessions } from "./bridge";
import type { ThreadSession } from "./session";
import type { ListWorkflowSessionsParams, WorkflowSessionSummary } from "./types";
import type { WorkflowSnapshot } from "./workflow-stream";

type View = ListWorkflowSessionsParams["view"];
type Row = WorkflowSessionSummary;
type Status = Row["status"];

export function ended(status: Status) {
  return status === "completed" || status === "terminated";
}

export function needsAttention(status: Status): status is "waiting" | "needs_decision" | "lost_run" | "unknown" {
  return status === "waiting" || status === "needs_decision" || status === "lost_run" || status === "unknown";
}

export function permitted(session: ThreadSession) {
  const { connection } = session;
  return connection.status === "connected" && supportsWorkflowSessions(connection.negotiated);
}

// Each consumer owns its cursor. A background observer can stop at a known
// tree without extending the visible history page or changing selection.
export async function* workflowSessionPages(session: ThreadSession, view: View, current: () => boolean, after = "") {
  const owner = session.connection;
  const live = () => current() && session.connection === owner && permitted(session);
  while (live()) {
    const page = await list_workflow_sessions({ params: { view, ...(after && { after_id: after }),
      ...(session.showSessionModels && { include_model: true }) } });
    if (!live()) return;
    const next = page.next_after_id;
    if (next && (next <= after || next !== page.workflow_sessions.at(-1)?.tree_id)) throw new Error();
    yield page;
    if (!next) return;
    after = next;
  }
}

export function graphStatus(view: WorkflowSnapshot, session: ThreadSession): Status {
  if (view.state.completed) return "completed";
  if (view.state.terminated) return "terminated";
  if (view.pending) return view.pending.kind;
  if (!view.state.run_id) return "between_turns";
  if (view.state.in_flight && view.nodes.get(view.state.in_flight)?.status === "waiting") return "waiting";
  const root = session.root;
  return session.caughtUp && root?.tree_id === view.tree_id && root.head_seq === view.head_seq && root.run_id === view.state.run_id
    && root.pending.length ? "waiting" : "running";
}
