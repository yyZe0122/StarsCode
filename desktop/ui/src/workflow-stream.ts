import { Channel } from "@tauri-apps/api/core";
import { compareBusinessIds } from "./business-id";
import { unsubscribe, workflow_applied, workflow_subscribe, workflow_view } from "./bridge";
import { workflowDecisionReasons, workflowResumeRejections, workflowViewErrorCodes } from "./workflow-view-types";
import { validNodeModel } from "./workflow-types";
import type {
  ConnectionState, CoreId, ExecutionGraph, RequestId, Sequence, WorkflowChange, WorkflowDelta, WorkflowEdgeState,
  WorkflowFrame, WorkflowItem, WorkflowNodeState, WorkflowPage, WorkflowPending, WorkflowRunState, WorkflowViewError,
  WorkflowViewParams,
} from "./types";

export interface WorkflowSnapshot {
  workspace: string;
  tree_id: CoreId;
  instance_id: CoreId;
  head_seq: Sequence;
  state_seq: Sequence;
  graph: ExecutionGraph;
  state: WorkflowRunState;
  nodes: ReadonlyMap<string, WorkflowNodeState>;
  edges: ReadonlyMap<string, WorkflowEdgeState>;
  pending: WorkflowPending | undefined;
}

type Boundary = Pick<WorkflowSnapshot, "workspace" | "tree_id" | "instance_id" | "head_seq" | "state_seq">;
export type WorkflowPhase = "reading" | "opening" | "following" | "paused" | "failed";
type Render = (view: WorkflowSnapshot | undefined, phase: WorkflowPhase, error?: WorkflowViewError) => void;
const invalid = { code: "protocol_error" } satisfies WorkflowViewError;
const expired = { code: "cursor_expired" } satisfies WorkflowViewError;
const maxKeys = 64 + 256 + 3;

function check(ok: unknown): asserts ok {
  if (!ok) throw invalid;
}

function sequence(value: Sequence) {
  check(typeof value === "string" && /^[1-9]\d{0,18}$/.test(value) && BigInt(value) <= 9223372036854775807n);
  return BigInt(value);
}

const stateFields = new Set(["run_id", "in_flight", "total_attempts", "remaining_attempts", "can_seed", "can_complete",
  "complete_requested", "completed", "terminated", "can_supplement", "pending_requirements", "requirements_seq",
  "strict_acceptance", "acceptance", "followup_attempts"]);

// Rust checks each wire item, graph declarations and byte limits. Only the
// complete candidate can establish ownership across pages or changed keys.
function verify(view: WorkflowSnapshot) {
  const { graph, state, nodes, edges, pending, tree_id } = view;
  check(nodes.size === graph.nodes.length && edges.size === graph.edges.length);
  const star = nodes.get(graph.nodes.find(n => n.kind === "star")!.node_id);
  check(star && star.task_id === tree_id && star.run_id && star.admission_seq);
  check(!star.inputs?.length && !(state.can_seed && star.outputs?.length));
  check(state.run_id === (star.status === "running" ? star.run_id : undefined));
  check(!state.in_flight || (state.run_id && nodes.has(state.in_flight)));
  check(!(state.completed || state.terminated) || (!state.run_id && !pending));
  check(Object.keys(state).every(k => stateFields.has(k)));
  if ("strict_acceptance" in state) check(typeof state.strict_acceptance === "boolean");
  if ("acceptance" in state) {
    const a = state.acceptance;
    check(a && (state.complete_requested === true || state.completed === true) && !state.terminated
      && Object.keys(a).every(key => ["verified", "unverified", "failed", "accepted_gaps"].includes(key)));
    const total = a.verified + a.unverified + a.failed;
    check([a.verified, a.unverified, a.failed, total].every(n => Number.isSafeInteger(n) && n >= 0) && total > 0
      && (!("accepted_gaps" in a) || typeof a.accepted_gaps === "boolean")
      && !!a.accepted_gaps === (!!state.strict_acceptance && a.unverified > 0 && !a.failed));
  }
  if ("can_supplement" in state) check(state.can_supplement === true && pending?.kind !== "lost_run"
    && !state.complete_requested && !state.completed && !state.terminated);
  if ("requirements_seq" in state) check(sequence(state.requirements_seq!) <= BigInt(view.state_seq));
  if ("pending_requirements" in state) {
    const count = state.pending_requirements!;
    check(Number.isSafeInteger(count) && count > 0 && state.requirements_seq && BigInt(count) <= BigInt(state.requirements_seq)
      && !state.can_complete && !state.complete_requested && !state.completed);
  }

  const tasks = new Set<string>();
  let attempts = 0;
  for (const node of graph.nodes) {
    check(validNodeModel(node));
    if (node.kind !== "human_gate" && node.model !== undefined) {
      const pinned = node.profile_ref;
      check(graph.profiles.some(({ ref, default_slot }) => default_slot && ref.scope === pinned.scope
        && ref.profile_id === pinned.profile_id && ref.revision === pinned.revision));
    }
    const n = nodes.get(node.node_id);
    check(n && n.node_id === node.node_id);
    const admitted = n.status !== "pending";
    const gate = node.kind === "human_gate";
    check(admitted === !!n.run_id && admitted === !!n.task_id && admitted === !!n.admission_seq);
    check((admitted && !gate) === (n.attempt_no > 0));
    attempts += n.attempt_no;
    if (n.admission_seq) {
      check(sequence(n.admission_seq) <= BigInt(view.state_seq));
      if (node.kind === "planet") {
        check(n.task_id !== tree_id && !tasks.has(n.task_id!));
        tasks.add(n.task_id!);
      } else {
        check(n.task_id === tree_id);
        if (n.run_id === star.run_id) check(n.admission_seq === star.admission_seq);
      }
    }
    if (node.kind !== "planet") check(!n.retries && !n.remaining_retries);
    if (n.interaction_id) check(gate && n.admission_seq && sequence(n.interaction_id) > BigInt(n.admission_seq)
      && BigInt(n.interaction_id) <= BigInt(view.state_seq));
    check((n.status === "changes_requested") === !!n.review_seq && (!n.review_seq || n.review === "changes_requested"));
    if (node.kind !== "star") {
      const active = state.in_flight === n.node_id;
      check(active === (n.status === "running" || n.status === "waiting"));
      if (active) check(n.run_id === state.run_id && !n.ready
        && (gate ? n.status === "waiting" && n.interaction_id : n.status === "running"));
      check(n.valid === (n.status === (gate ? "approved" : "completed")));
      check(!n.valid || (!n.ready && !n.unmet));
    } else check(!n.ready && state.in_flight !== n.node_id);

    const inputs = new Set<string>();
    for (const input of n.inputs ?? []) {
      const source = nodes.get(input.node_id);
      check(source && !inputs.has(input.input_port) && input.attempt_no <= source.attempt_no);
      inputs.add(input.input_port);
      check(graph.edges.some(e => e.kind === "artifact" && e.from === input.node_id && e.to === n.node_id
        && e.output_port === input.output_port && e.input_port === input.input_port));
      check(node.inputs?.some(p => p.port_id === input.input_port && p.type_id === input.type_id && p.modality === input.modality));
      // Only planet rework can leave an invalidated consumer on an older version.
      const needsValidSource = n.valid || state.in_flight === n.node_id;
      if (needsValidSource) check(source.valid);
      if (needsValidSource || source === star || input.attempt_no === source.attempt_no) check(source.output_attempt_no === input.attempt_no);
      if (source.output_attempt_no === input.attempt_no) {
        check(source.outputs?.some(o => o.port_id === input.output_port && o.type_id === input.type_id
          && o.modality === input.modality && o.bytes === input.bytes && o.sha256 === input.sha256));
      }
    }
    check(inputs.size === (admitted ? node.inputs?.length ?? 0 : 0));
    const outputs = n.outputs ?? [];
    const producer = n.output_attempt_no;
    if (outputs.length) {
      check(producer !== undefined && Number.isSafeInteger(producer) && producer > 0 && producer <= n.attempt_no);
      if (node.kind !== "star") check(producer === n.attempt_no);
    } else check(producer === undefined);
    if (outputs.length || (node.kind === "planet" && (n.valid || n.status === "changes_requested"))) {
      check(outputs.length === (node.outputs?.length ?? 0));
      for (const [i, output] of outputs.entries()) {
        const port = node.outputs![i];
        check(port.port_id === output.port_id && port.type_id === output.type_id && port.modality === output.modality);
      }
    }
  }
  // Follow-ups spend graph budget without admitting another node.
  if ("followup_attempts" in state) check(Number.isSafeInteger(state.followup_attempts) && state.followup_attempts! > 0);
  check(attempts + (state.followup_attempts ?? 0) === state.total_attempts);
  for (const edge of graph.edges) {
    const e = edges.get(edge.edge_id);
    check(e && e.edge_id === edge.edge_id);
    if (edge.kind === "rework") {
      const from = nodes.get(edge.from)!;
      check(e.traversed === (e.reworks > 0) && e.reworks + e.remaining_reworks <= graph.limits.max_reworks_per_edge);
      if (e.review_seq) check(e.remaining_reworks && from.status === "changes_requested" && e.review_seq === from.review_seq);
    } else {
      check(!e.review_seq && !e.reworks && !e.remaining_reworks && e.traversed === !!nodes.get(edge.to)?.admission_seq);
    }
  }
  if (!pending) return;
  check(Object.keys(pending).every(key => ["kind", "reason", "pending_id", "run_id", "node_id", "edge_id", "attempt_no",
    "review_seq", "actions"].includes(key)));
  check(pending.kind === "needs_decision" ? typeof pending.reason === "string" && Object.hasOwn(workflowDecisionReasons, pending.reason)
    : pending.kind === "lost_run" && (pending.reason === undefined || ["", "lost_run", "run_unresolved"].includes(pending.reason)));
  check(pending.run_id === star.run_id && (pending.kind === "lost_run" ? state.run_id === pending.run_id : !state.run_id));
  const edge = graph.edges.find(e => e.edge_id === pending.edge_id);
  if (pending.edge_id) check(!pending.node_id && edge?.kind === "rework");
  const owner = nodes.get(pending.node_id ?? edge?.from ?? "");
  if (pending.kind === "needs_decision" && Object.hasOwn(workflowResumeRejections, pending.reason)) {
    check(owner === star && state.remaining_attempts > 0);
  }
  if (pending.node_id) check(owner);
  if (pending.attempt_no !== undefined) check(owner?.attempt_no === pending.attempt_no);
  if (pending.review_seq) check(owner?.review_seq === pending.review_seq);
}

// A running star may publish between views. A settled, unseeded attempt
// cannot become a producer again, even through a stale intermediate view.
function earliestSeedAttempt(star: WorkflowNodeState) {
  return star.output_attempt_no ?? (star.status === "running" ? star.attempt_no : star.attempt_no + 1);
}

function checkPublishedSeed(previous: WorkflowSnapshot, next: WorkflowSnapshot) {
  const id = previous.graph.nodes.find(n => n.kind === "star")!.node_id;
  const before = previous.nodes.get(id)!;
  const after = next.nodes.get(id)!;
  if (before === after) return;
  check(after.attempt_no >= before.attempt_no);
  if (before.output_attempt_no === undefined) {
    check(earliestSeedAttempt(after) >= earliestSeedAttempt(before));
  } else {
    check(after.output_attempt_no === before.output_attempt_no && JSON.stringify(after.outputs) === JSON.stringify(before.outputs));
  }
}

function assemble(at: Boundary, changes: WorkflowChange[], base?: WorkflowSnapshot): WorkflowSnapshot {
  let graph = base?.graph;
  let state = base?.state;
  let pending = base?.pending;
  const nodes = new Map(base?.nodes);
  const edges = new Map(base?.edges);
  let previous = "";
  check(changes.length && changes.length <= maxKeys);
  for (const item of changes) {
    const { key } = item;
    check(compareBusinessIds(key, previous) > 0 && Object.keys(item).length === 2);
    previous = key;
    if (item.deleted) {
      check(base);
      if (key === "pending" && pending) pending = undefined;
      else if (key.startsWith("node/")) check(nodes.delete(key.slice(5)));
      else if (key.startsWith("edge/")) check(edges.delete(key.slice(5)));
      else throw invalid;
    } else if ("node" in item) {
      check(key === `node/${item.node.node_id}`);
      nodes.set(item.node.node_id, item.node);
    } else if ("edge" in item) {
      check(key === `edge/${item.edge.edge_id}`);
      edges.set(item.edge.edge_id, item.edge);
    } else if ("graph" in item && key === "graph") graph = item.graph;
    else if ("state" in item && key === "state") state = item.state;
    else if ("pending" in item && key === "pending") pending = item.pending;
    else throw invalid;
  }
  check(graph && state);
  if (base && graph !== base.graph) check(JSON.stringify(graph) === JSON.stringify(base.graph));
  if (base) check(!!state.strict_acceptance === !!base.state.strict_acceptance);
  const view = { ...at, graph, state, nodes, edges, pending };
  verify(view);
  if (base) checkPublishedSeed(base, view);
  if (base?.state.requirements_seq) check(BigInt(state.requirements_seq ?? 0) >= BigInt(base.state.requirements_seq));
  if (base?.state.followup_attempts) check((state.followup_attempts ?? 0) >= base.state.followup_attempts);
  return view;
}

interface Route {
  frames?: Channel<WorkflowFrame>;
  wireReconnect?: boolean;
  logical?: RequestId;
  wire?: RequestId;
  previousWire?: RequestId;
  cursor?: Sequence;
  last?: WorkflowDelta;
}

const reconnectLimit = 3;
const gapLimit = 2;

function release(subscription_id: RequestId) {
  void unsubscribe({ subscription_id }).catch(() => {});
}

// One owner per selected workflow, independent of the inspector. A view read and its eventual subscription share
// the same route token. The ordinary tree subscription is never touched.
export class WorkflowStream {
  private connection?: ConnectionState;
  private instance = "";
  private route: Route | undefined;
  private view: WorkflowSnapshot | undefined;
  private reconnects = reconnectLimit;
  private gaps = gapLimit;
  private resume: "read" | "gap" | "wire" | undefined;

  constructor(readonly workspace: string, readonly tree_id: CoreId, private readonly render: Render) {}

  owns(workspace: string, tree: CoreId) {
    return this.workspace === workspace && this.tree_id === tree;
  }

  connectionChanged(connection: ConnectionState) {
    if (this.connection === connection) return;
    const wasConnected = this.connection?.status === "connected";
    this.connection = connection;
    if (connection.status === "closed") return this.close();
    if (connection.status !== "connected") {
      // Connection notifications can trail a replacement boundary. Pause
      // controls, but let the graph channel alone retire a physical cursor.
      if (wasConnected && this.route && !this.route.frames) {
        this.resume = "read";
        this.retire();
      }
      this.render(this.view, "paused");
      return;
    }
    const { instance_id, capabilities } = connection.negotiated;
    const changed = !!this.instance && instance_id !== this.instance;
    const initial = !this.instance;
    this.instance = instance_id;
    if (changed) {
      this.retire();
      this.view = undefined;
    }
    if (!capabilities.includes("workflows")) return this.fail({ code: "unsupported_command" });
    if (initial || (!changed && this.resume === "gap")) return this.refresh();
    if (changed || this.resume === "read") {
      if (!this.reconnects) return this.fail({ code: changed ? "instance_changed" : "transport_error" });
      this.reconnects--;
      return this.refresh();
    }
    // Rust resumes an existing logical route on a new physical boundary.
    if (this.route?.frames) this.status(this.route);
  }

  refresh(restart = false) {
    const state = this.connection;
    if (state?.status !== "connected" || !state.negotiated.capabilities.includes("workflows")) return;
    this.retire();
    if (restart) {
      this.gaps = gapLimit;
      this.reconnects = reconnectLimit;
    }
    this.resume = undefined;
    const route: Route = {};
    this.route = route;
    this.render(this.view, "reading");
    void this.read(route).catch(error => {
      if (this.route === route) this.stop(error);
    });
  }

  close() {
    this.retire();
    this.view = undefined;
  }

  private retire() {
    const route = this.route;
    this.route = undefined;
    if (route?.frames) route.frames.onmessage = () => {};
    if (route?.logical) release(route.logical);
  }

  private fail(error: WorkflowViewError) {
    this.retire();
    this.resume = undefined;
    this.render(this.view, "failed", error);
  }

  private stop(error: unknown) {
    const problem = error as WorkflowViewError | null;
    const code = workflowViewErrorCodes.find(c => c === problem?.code) ?? "command_failed";
    if ((code === "cursor_expired" || code === "slow_consumer") && this.gaps) {
      this.gaps--;
      this.retire();
      if (this.connection?.status === "connected") this.refresh();
      else this.resume = "gap";
      return;
    }
    if ((code === "transport_error" || code === "not_connected") && this.reconnects) {
      this.retire();
      if (this.connection?.status === "connected") {
        this.reconnects--;
        this.refresh();
      } else this.resume = "read";
      return;
    }
    const id = problem?.request_id;
    this.fail(id && /^[0-9a-f]{32}$/.test(id) ? { code, request_id: id } : { code });
  }

  private status(route: Route) {
    const phase = this.resume || this.connection?.status !== "connected" ? "paused"
      : route.wire && route.logical && route.cursor === this.view?.state_seq ? "following" : "opening";
    this.render(this.view, phase);
  }

  private async read(route: Route) {
    const { workspace, tree_id, instance: instance_id } = this;
    const items: WorkflowItem[] = [];
    let params: WorkflowViewParams = { workspace, tree_id };
    let at: Boundary | undefined;
    for (;;) {
      if (this.route !== route) return;
      const page: WorkflowPage = await workflow_view({ expected_instance: instance_id, params });
      if (this.route !== route) return;
      const { head_seq, state_seq, next_after_key } = page;
      at ??= { workspace, tree_id, instance_id, head_seq, state_seq };
      check(page.tree_id === tree_id && at.head_seq === head_seq && at.state_seq === state_seq
        && sequence(state_seq) <= sequence(head_seq) && page.items.length > 0 && page.items.length <= 64
        && compareBusinessIds(page.items[0].key, params.after_key ?? "") > 0 && items.length + page.items.length <= maxKeys);
      items.push(...page.items);
      if (next_after_key === undefined) break;
      check(next_after_key === items.at(-1)!.key && items.length < maxKeys);
      params = { workspace, tree_id, head_seq, after_key: next_after_key };
    }
    const next = assemble(at, items);
    if (this.view) {
      check(BigInt(next.state_seq) >= BigInt(this.view.state_seq) && BigInt(next.head_seq) >= BigInt(this.view.head_seq));
      check(BigInt(next.state.requirements_seq ?? 0) >= BigInt(this.view.state.requirements_seq ?? 0));
      check(JSON.stringify(next.graph) === JSON.stringify(this.view.graph));
      checkPublishedSeed(this.view, next);
    }
    this.render(next, "opening");
    if (this.route !== route) return;
    this.view = next;
    const frames = route.frames = new Channel<WorkflowFrame>();
    frames.onmessage = frame => this.receive(route, frame);
    route.wireReconnect = this.reconnects > 0;
    const logical = await workflow_subscribe({
      expected_instance: instance_id, params: { workspace, tree_id, after_state_seq: next.state_seq },
      frames, allow_reconnect: route.wireReconnect,
    });
    if (this.route !== route) return release(logical);
    route.logical = logical;
    this.status(route);
  }

  private receive(route: Route, frame: WorkflowFrame) {
    if (route !== this.route || frame.subscription_id === route.previousWire) return;
    const { subscription_id } = frame;
    try {
      if (frame.kind === "ended") {
        // Rust can spend one of the read-only reconnects without reaching a boundary.
        if (route.wireReconnect && !frame.reconnect_available) this.reconnects--;
        return this.stop(frame.error ?? { code: "subscription_closed" });
      }
      const view = this.view!;
      check(frame.tree_id === view.tree_id);
      if (frame.kind === "boundary") {
        check(route.wire !== subscription_id);
        if (route.wire) {
          route.previousWire = route.wire;
          // Rust can apply a delta and resume from it before its IPC reply
          // reaches us. The replacement cursor confirms that acknowledgement.
          if (route.last && frame.after_state_seq === view.state_seq) {
            delete route.last;
            this.reconnects = reconnectLimit;
          }
          this.reconnects = Math.max(0, this.reconnects - 1);
          route.wireReconnect = false;
          // The graph channel can report a replacement before the connection
          // observer. Invalidate confirmations tied to the previous wire now.
          this.render(view, "opening");
          if (this.route !== route) return;
        }
        if (frame.after_state_seq !== view.state_seq && frame.after_state_seq !== route.last?.prev_state_seq) throw expired;
        route.wire = subscription_id;
        route.cursor = frame.after_state_seq;
        this.resume = undefined;
        this.status(route);
        return;
      }
      if (route.wire !== subscription_id || this.resume) return;
      const { state_seq, prev_state_seq, changes } = frame;
      if (route.cursor !== prev_state_seq || sequence(state_seq) <= sequence(prev_state_seq)) throw expired;
      const replay = prev_state_seq !== view.state_seq;
      if (!replay) {
        check(BigInt(state_seq) > BigInt(view.head_seq));
        const next = assemble({ ...view, head_seq: state_seq, state_seq }, changes, view);
        this.render(next, this.connection?.status !== "connected" ? "paused" : route.logical ? "following" : "opening");
        if (this.route !== route) return;
        this.view = next;
        route.last = frame;
        this.gaps = gapLimit;
      } else {
        // At most one displayed update may have lost its local confirmation.
        if (!route.last || state_seq !== view.state_seq || prev_state_seq !== route.last.prev_state_seq) throw expired;
        check(JSON.stringify(changes) === JSON.stringify(route.last.changes));
      }
      route.cursor = state_seq;
      if (replay) this.status(route);
      if (this.route !== route) return;
      void workflow_applied({ subscription_id, state_seq }).then(() => {
        if (this.route !== route || route.wire !== subscription_id || route.cursor !== state_seq) return;
        delete route.last;
        this.reconnects = reconnectLimit;
        route.wireReconnect = true;
      }, error => {
        if (this.route !== route || route.wire !== subscription_id || route.cursor !== state_seq) return;
        if ((error as WorkflowViewError)?.code === "subscription_closed") {
          this.resume = "wire";
          this.status(route);
        } else this.stop(error);
      });
    } catch (error) {
      if (this.route === route) this.stop(error);
    }
  }
}
