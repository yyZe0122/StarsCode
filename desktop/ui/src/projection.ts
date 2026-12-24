import { t } from "./i18n";
import { followsCandidate } from "./candidate-notice";
import { ToolCalls } from "./tool-call";
import type {
  CandidateNotice, Failure, HandoffImport, HandoffSelection, LineageEntry, Pending, RootView, RunState, Sequence, TreeEvent,
} from "./types";

interface ContextUsage { used_tokens: Sequence; window_tokens: Sequence; estimated: boolean }
type ContextUsagePayload = ContextUsage | { cleared: true };

export interface DriverSnapshots {
  context_usage?: ContextUsage & { run_id: string; binding_seq: Sequence; at: string };
  plan?: { entries: { content: string; status: "pending" | "in_progress" | "completed"; priority?: "high" | "medium" | "low" }[] };
  commands?: { commands: { name: string; description?: string; input_hint?: string }[] };
  notification?: { level: "info" | "warning" | "error"; message: string };
}

// The bridge validates the envelope. Only these fields of the raw Core records
// participate in the view. Numeric admission_seq / parent_seq can lose precision.
interface RecordData extends Pending {
  run_id: string;
  binding_seq?: Sequence;
  parent_task_id: string;
  state: string;
  selection: HandoffSelection;
  acp_profile?: { name: string; version: string };
  handoff?: { source: { selection: HandoffSelection }; confirmation_sha256: string };
  children: unknown[];
  lineage: LineageEntry[];
  event: Omit<DriverSnapshots, "context_usage"> & {
    tool_call_seq?: Sequence; tool?: string;
    type: string; task_id?: string; state: string; text?: string; purpose?: string; context_usage?: ContextUsagePayload;
  };
  failure?: Failure;
}

const projected = new Set([
  "run.started", "run.finished", "task.admitted", "task.state", "task.cancel_requested",
  "interaction.requested", "interaction.answered", "handoff.applied", "driver.event", "candidate.switched",
]);

function terminal(state: string): state is Exclude<RunState, "running"> {
  return state === "completed" || state === "failed" || state === "cancelled";
}

// A committed request closes the branch for further cancellation, but does
// not change any task's state. The initial root view has no such information.
export interface ProjectedRoot extends RootView {
  handoffConfirmation?: string;
  handoffTarget?: HandoffSelection;
  handoffReason?: string;
  // The private event proves a product exists. Only a matching read supplies its metadata.
  handoffProduct?: true | HandoffImport;
  cancelRequests?: ReadonlySet<string>;
  // A snapshot's waiting state alone does not identify the reason.
  waitingForChildren?: ReadonlyMap<string, ReadonlySet<string>>;
  candidates?: ReadonlyMap<string, CandidateNotice>;
  taskDrivers?: ReadonlyMap<string, string>;
  failedBeforeStart?: ReadonlySet<string>;
  taskFailures?: ReadonlyMap<string, Failure>;
  snapshots?: ReadonlyMap<string, DriverSnapshots>;
  messagePreview?: string;
}

export class ThreadProjection {
  readonly admission = new Map<string, Sequence>();
  private readonly cancelled = new Set<string>();
  private readonly batches = new Map<string, Set<string>>();
  private targetProfile: string | undefined;
  acpProfile: string | undefined;
  private ahead: RootView | null = null;
  private readonly initialHead: Sequence;
  private calls: ToolCalls;
  bindingHead: Sequence;
  bindingSeq: Sequence;

  constructor(public view: ProjectedRoot) {
    this.initialHead = view.head_seq;
    this.calls = new ToolCalls(BigInt(view.head_seq) + 1n);
    this.bindingHead = view.head_seq;
    // The view head includes unrelated records. A normal run binds at its
    // start. A handoff binds only at the observed application receipt.
    this.bindingSeq = view.handoff_state ? "" : view.start_seq;
    this.admission.set(view.tree_id, view.start_seq);
  }

  clearContext() {
    const id = this.view.tree_id;
    const previous = this.view.snapshots?.get(id);
    if (!previous?.context_usage) return;
    const next = { ...previous };
    delete next.context_usage;
    this.view = { ...this.view, snapshots: new Map(this.view.snapshots).set(id, next) };
  }

  // On a cold open, a switch or applied handoff may predate the first
  // subscription event. Only accept a verified binding inside that prefix.
  confirmInitialBinding(run: string, start: Sequence, binding: Sequence) {
    const root = this.view;
    if (root.run_id !== run || root.start_seq !== start || root.handoff_state === "pending" || root.handoff_state === "unconfirmed"
        || BigInt(binding) <= BigInt(start) || BigInt(binding) > BigInt(this.initialHead)
        || this.bindingSeq && BigInt(binding) <= BigInt(this.bindingSeq)) return false;
    this.bindingSeq = binding;
    this.clearContext();
    return true;
  }

  private node(id: string) {
    const node = this.view.tree_state.find((item) => item.task_id === id);
    if (!node) throw new Error(t("事件引用了未知任务。", "Event references an unknown task."));
    return node;
  }

  private inCancelledScope(id: string): boolean {
    while (id) {
      if (this.cancelled.has(id)) return true;
      id = this.node(id).parent_task_id;
    }
    return false;
  }

  // A call has only one active admission. If the batch covers all eligible
  // children, their IDs are exact even when none of the JSON numbers are.
  private batch(row: RecordData) {
    const children = this.view.tree_state.filter((node) => node.parent_task_id === row.task_id
      && node.state === "admitted" && !this.cancelled.has(node.task_id));
    return children.length && children.length === row.children.length ? children : null;
  }

  needsView(event: TreeEvent, effort: boolean): boolean {
    if (this.ahead) return false;
    if (effort && (event.type === "run.started" || event.type === "handoff.applied")) return true;
    const row = event.payload as RecordData;
    if (event.type === "candidate.switched") return row.task_id === this.view.tree_id;
    if (event.type === "handoff.applied") return !this.view.handoffTarget;
    if (event.type === "task.state" && row.state === "waiting") return !this.batch(row);
    const id = event.type === "driver.event" && row.event.type === "task_end" ? row.event.task_id
      : event.type === "task.state" && terminal(row.state) ? row.task_id : "";
    if (!id) return false;
    const parent = this.node(id).parent_task_id;
    return this.node(parent).state === "waiting" && !this.batches.has(parent)
      && !this.inCancelledScope(parent) && !this.view.pending.some((p) => p.task_id === parent)
      && !this.view.tree_state.some((node) => node.parent_task_id === parent && node.task_id !== id
        && node.state !== "admitted" && !terminal(node.state));
  }

  apply(event: TreeEvent, check?: RootView, access?: { archive?: boolean; pin?: boolean }) {
    if (event.type === "run.started") {
      const row = event.payload as RecordData;
      const h = row.handoff;
      if ("import" in row || h && (typeof h.confirmation_sha256 !== "string" || !/^[0-9a-f]{64}$/.test(h.confirmation_sha256)
        || Object.keys(h).some(key => !["source", "base_seq", "bytes", "sha256", "confirmation_sha256"].includes(key)))) {
        throw new Error(t("交接起始记录无效。", "Invalid handoff start record."));
      }
    }
    if (["root.archived", "root.unarchived", "root.pinned", "root.unpinned",
      "context.changed", "turn.rewound", "backend.progress", "backend.baseline", "context.recall", "context.received", "handoff.compacted",
      "model.called", "model.measured"].includes(event.type)
      && (!event.payload || typeof event.payload !== "object" || Array.isArray(event.payload)
        || Object.keys(event.payload).length || event.candidate)) {
      throw new Error(t("资料或进度事件格式无效。", "Invalid context or progress event."));
    }
    if (check) {
      const starting = event.type === "run.started";
      if (check.tree_id !== this.view.tree_id || check.run_id !== (starting ? (event.payload as RecordData).run_id : this.view.run_id)
        || check.start_seq !== (starting ? event.seq : this.view.start_seq)
        || BigInt(check.head_seq) < BigInt(event.seq)) throw new Error(t("任务状态已变化，正在重新打开线程。", "Task status changed. Reopening the conversation."));
      this.ahead = check;
    }
    this.view = { ...this.view, head_seq: event.seq };
    switch (event.type) {
      case "root.archived":
        if (access?.archive ?? true) this.view.archived_at = event.at;
        delete this.view.pinned_at;
        break;
      case "root.unarchived":
        delete this.view.archived_at;
        break;
      case "root.pinned":
        if (access?.pin ?? true) this.view.pinned_at = event.at;
        break;
      case "root.unpinned": delete this.view.pinned_at; break;
    }
    if (event.type === "handoff.compacted" || event.type === "context.changed" || event.type === "turn.rewound") this.clearContext();
    if (event.type === "handoff.compacted" && this.view.handoff_state === "pending") {
      this.view.handoffProduct ??= true;
    }
    if (projected.has(event.type)) {
      const row = event.payload as RecordData;
      this.project(event, row);
      if (event.candidate || event.type === "task.admitted") this.candidate(event, row);
    }
    // A calibration can overtake output or other task events. Keep streaming
    // through its head and correct only the task projection at that point.
    if (this.ahead?.head_seq === event.seq) {
      const target = this.view.candidates?.get(this.view.tree_id)?.steps.at(-1);
      if (target?.reason === "selected" && (target.driver !== this.ahead.selection.driver
        || target.model !== this.ahead.selection.model)) throw new Error(t("主任务的角色候选与生效模型不符。", "Main task candidate does not match the active model."));
      this.view.tree_state = this.ahead.tree_state;
      this.syncEffort(this.ahead);
      this.view.pending = this.ahead.pending;
      this.ahead = null;
    }
  }

  private syncEffort(view: RootView) {
    if (view.effort) this.view.effort = view.effort;
    else delete this.view.effort;
    if (view.effort_locked !== undefined) this.view.effort_locked = view.effort_locked;
    else delete this.view.effort_locked;
  }

  private taskDriver(id: string, driver?: string) {
    if (this.view.taskDrivers?.get(id) === driver) return;
    const drivers = new Map(this.view.taskDrivers);
    if (driver) drivers.set(id, driver);
    else drivers.delete(id);
    this.view.taskDrivers = drivers;
  }

  private candidate(event: TreeEvent, row: RecordData) {
    const root = this.view;
    const task = event.type === "driver.event" ? row.event.task_id!
      : event.type === "task.admitted" || event.type === "candidate.switched" ? row.task_id : root.tree_id;
    const prior = root.candidates?.get(task);
    const notice = event.candidate;
    if (!notice && !prior) return;
    const next = new Map(root.candidates);
    if (notice) {
      const admission = this.admission.get(task);
      const seq = BigInt(notice.admission_seq);
      if ((admission && notice.admission_seq !== admission)
        || (task !== root.tree_id && seq <= BigInt(root.start_seq))
        || (event.seq !== notice.admission_seq
          && (prior ? !followsCandidate(prior, notice) : seq > BigInt(this.initialHead)))) {
        throw new Error(t("角色候选与本次执行不符。", "Role candidate does not match this execution."));
      }
      next.set(task, notice);
    } else {
      // A new admission of the same task must not inherit an older decision.
      next.delete(task);
    }
    root.candidates = next;
  }

  private project(event: TreeEvent, row: RecordData) {
    const root = this.view;
    const { task_id, parent_task_id, run_id, state } = row;
    if (event.type === "run.started") {
      if (root.state === "running" || run_id === root.run_id || !/^[0-9a-f]{32}$/.test(run_id)
        || !row.selection.driver) throw new Error(t("轮次起始事件无效。", "Invalid turn start event."));
      this.view = {
        tree_id: root.tree_id, run_id, start_seq: event.seq, head_seq: event.seq, state: "running",
        ...(root.pinned_at && { pinned_at: root.pinned_at }),
        selection: row.selection, pending: [], root_reply: { text: "", truncated: false },
        tree_state: [{ task_id: root.tree_id, parent_task_id: "", state: "queued" }],
      };
      this.admission.clear();
      this.calls = new ToolCalls(BigInt(event.seq));
      this.admission.set(root.tree_id, event.seq);
      this.cancelled.clear();
      this.batches.clear();
      const profile = row.selection.driver === "acp" && row.acp_profile?.version ? row.acp_profile.name : undefined;
      if (row.handoff) {
        this.bindingSeq = "";
        this.view.handoffConfirmation = row.handoff.confirmation_sha256;
        this.view.handoffTarget = row.selection;
        this.targetProfile = profile;
        this.view.selection = row.handoff.source.selection;
        this.view.handoff_state = "pending";
        this.syncEffort(root);
      } else {
        this.bindingHead = event.seq;
        this.bindingSeq = event.seq;
        this.acpProfile = profile;
        if (this.ahead && this.ahead.selection.model === row.selection.model
            && this.ahead.selection.driver === row.selection.driver) this.syncEffort(this.ahead);
      }
      return;
    }
    if (run_id !== root.run_id || root.state !== "running") {
      if (event.type === "driver.event" && (row.event.type === "context_usage" || row.event.type === "message_preview")) return;
      throw new Error(t("事件与活动轮次不符。", "Event does not match the active turn."));
    }
    if ((event.type === "task.admitted" || event.type === "candidate.switched") && root.snapshots?.has(task_id)) {
      const snapshots = new Map(root.snapshots);
      snapshots.delete(task_id);
      root.snapshots = snapshots;
    }
    switch (event.type) {
      case "candidate.switched":
        if (this.node(task_id).state !== "running") throw new Error(t("角色候选切换与任务状态不符。", "Role candidate switch does not match task status."));
        if (task_id === root.tree_id) {
          delete root.messagePreview;
          if (!this.ahead || root.handoff_state) throw new Error(t("无法核实主任务的模型切换。", "Could not verify the main task's model change."));
          // The public switch payload has no binding. Keep the original run,
          // admission and cursor, even when the view already covers later events.
          root.selection = this.ahead.selection;
          this.bindingHead = event.seq;
          this.bindingSeq = event.seq;
          this.acpProfile = undefined;
          this.syncEffort(this.ahead);
        } else {
          // A switch without candidate access invalidates the old identity.
          const step = event.candidate?.steps.at(-1);
          this.taskDriver(task_id, step?.reason === "selected" ? step.driver : undefined);
        }
        break;
      case "run.finished":
        if (!terminal(state)) throw new Error(t("轮次终态无效。", "Invalid final turn status."));
        root.state = state;
        delete root.messagePreview;
        root.tree_state = root.tree_state.map((node) => terminal(node.state) ? node : { ...node, state });
        root.pending = [];
        if (state === "failed" && row.failure) {
          const failures = new Map(root.taskFailures);
          failures.set(root.tree_id, row.failure);
          root.taskFailures = failures;
        }
        if (root.handoff_state === "pending") root.handoff_state = "unconfirmed";
        break;
      case "handoff.applied":
        if (root.handoff_state !== "pending" || task_id !== root.tree_id
          || (!root.handoffTarget && this.ahead?.handoff_state !== "applied")) throw new Error(t("交接回执与当前轮次不符。", "Handoff receipt does not match this turn."));
        root.selection = root.handoffTarget ?? this.ahead!.selection;
        this.bindingHead = event.seq;
        this.bindingSeq = event.seq;
        this.acpProfile = this.targetProfile;
        root.handoff_state = "applied";
        if (this.ahead) this.syncEffort(this.ahead);
        break;
      case "task.admitted": {
        const prior = root.tree_state.find((node) => node.task_id === task_id);
        if (!/^[0-9a-f]{32}$/.test(task_id) || this.node(parent_task_id).state !== "running"
          || (prior && (prior.parent_task_id !== parent_task_id || !terminal(prior.state)))) {
          throw new Error(t("子任务准入与当前任务树不符。", "Subtask admission does not match the task tree."));
        }
        this.admission.set(task_id, event.seq);
        this.taskDriver(task_id, row.selection?.driver);
        this.cancelled.delete(task_id);
        if (root.taskFailures?.has(task_id)) {
          const failures = new Map(root.taskFailures);
          failures.delete(task_id);
          root.taskFailures = failures;
        }
        if (root.failedBeforeStart?.has(task_id)) {
          const failures = new Set(root.failedBeforeStart);
          failures.delete(task_id);
          root.failedBeforeStart = failures;
        }
        const node = { task_id, parent_task_id, state: "admitted" };
        root.tree_state = prior ? root.tree_state.map((item) => item === prior ? node : item)
          : [...root.tree_state, node];
        break;
      }
      case "task.state":
        if (state === "waiting") {
          const children = this.batch(row);
          if (children) {
            const ids = new Set(children.map((child) => child.task_id));
            this.batches.set(task_id, ids);
            root.waitingForChildren = this.batches;
            root.tree_state = root.tree_state.map((item) => ids.has(item.task_id) ? { ...item, state: "queued" } : item);
          }
        }
        this.setState(task_id, state);
        // Only this terminal record, never task_end or a failed snapshot,
        // proves the child did not start. A new admission resets the evidence.
        if (state === "failed" && task_id !== root.tree_id) {
          root.failedBeforeStart = new Set(root.failedBeforeStart).add(task_id);
          if (row.failure) root.taskFailures = new Map(root.taskFailures).set(task_id, row.failure);
        }
        break;
      case "task.cancel_requested":
        this.node(task_id);
        if (task_id === root.tree_id) delete root.messagePreview;
        this.cancelled.add(task_id);
        root.cancelRequests = this.cancelled;
        root.pending = root.pending.filter((item) => !this.inCancelledScope(item.task_id));
        break;
      case "interaction.requested":
      case "interaction.answered":
        this.interaction(row, event.type === "interaction.requested");
        break;
      case "driver.event": {
        const driver = row.event;
        const kind = driver.type;
        if (driver.tool_call_seq !== undefined) {
          const task = driver.task_id || root.tree_id;
          const admission = this.admission.get(task) ?? root.start_seq;
          this.calls.accept(driver, event.seq, task, admission);
        }
        if (kind === "message_preview") {
          if (driver.task_id !== undefined || root.selection.driver !== "codex" || this.cancelled.has(root.tree_id)) break;
          if (driver.text) root.messagePreview = Array.from((root.messagePreview ?? "") + driver.text).slice(-256).join("");
          else delete root.messagePreview;
          break;
        }
        // Never turn a command announcement into an action or a window
        // reading into billable usage. Empty lists replace prior lists.
        if (kind === "context_usage") {
          const usage = driver.context_usage;
          if (driver.task_id !== undefined || !this.bindingSeq || row.binding_seq !== this.bindingSeq
              || BigInt(row.binding_seq) >= BigInt(event.seq) || root.selection.driver === "native") break;
          const nonNegative = (value: string) => typeof value === "string" && /^(0|[1-9]\d{0,18})$/.test(value);
          const positive = (value: string) => typeof value === "string" && /^[1-9]\d{0,18}$/.test(value);
          if (!usage || "cleared" in usage || usage.estimated !== false || !nonNegative(usage.used_tokens)
              || !positive(usage.window_tokens) || !Number.isFinite(Date.parse(event.at))) {
            this.clearContext();
            break;
          }
          const snapshots = new Map(root.snapshots);
          snapshots.set(root.tree_id, { ...snapshots.get(root.tree_id), context_usage: {
            used_tokens: usage.used_tokens, window_tokens: usage.window_tokens, estimated: false,
            run_id, binding_seq: row.binding_seq, at: event.at,
          } });
          root.snapshots = snapshots;
          break;
        }
        if (!driver.task_id && (kind === "compact" || kind === "usage" && driver.purpose === "compact")) this.clearContext();
        if (kind === "plan" || kind === "commands" || kind === "notification") {
          const id = driver.task_id ?? root.tree_id;
          const snapshots = new Map(root.snapshots);
          snapshots.set(id, { ...snapshots.get(id), [kind]: driver[kind] });
          root.snapshots = snapshots;
          break;
        }
        if (!driver.task_id || driver.task_id === root.tree_id) break;
        if (driver.type === "task_start") {
          if (row.selection?.driver) this.taskDriver(driver.task_id, row.selection.driver);
          this.setState(driver.task_id, "running");
        }
        if (driver.type === "task_end") {
          if (!terminal(driver.state)) throw new Error(t("子任务终态无效。", "Invalid final subtask status."));
          this.setState(driver.task_id, driver.state);
          if (driver.state === "failed" && row.failure) {
            root.taskFailures = new Map(root.taskFailures).set(driver.task_id, row.failure);
          }
        }
        break;
      }
    }
  }

  private setState(id: string, state: string) {
    const root = this.view;
    const node = this.node(id);
    if (terminal(node.state) || (!terminal(state) && !["waiting", "queued", "running"].includes(state))) {
      throw new Error(t("任务状态转换无效。", "Invalid task status transition."));
    }
    root.tree_state = root.tree_state.map((item) => item === node ? { ...node, state } : item);
    if (state !== "waiting") this.batches.delete(id);
    if (!terminal(state)) return;
    const parent = node.parent_task_id;
    const batch = this.batches.get(parent);
    if (batch?.delete(id) && !batch.size && !this.inCancelledScope(parent)) this.setState(parent, "queued");
  }

  private interaction(row: RecordData, requested: boolean) {
    const { task_id, kind, id } = row;
    const root = this.view;
    const pending = root.pending.find((p) => p.task_id === task_id);
    if ((kind !== "approval" && kind !== "question") || this.inCancelledScope(task_id)
      || (requested ? pending || id !== root.head_seq : pending?.id !== id || pending.kind !== kind)) {
      throw new Error(t("待处理项与当前任务不符。", "Pending item does not match the current task."));
    }
    let parent = "";
    let previous = 0n;
    for (const { task_id: task, admission_seq } of row.lineage) {
      const known = this.admission.get(task) ?? root.candidates?.get(task)?.admission_seq;
      if (this.node(task).parent_task_id !== parent || typeof admission_seq !== "string"
        || !/^[1-9]\d*$/.test(admission_seq) || BigInt(admission_seq) <= previous
        || BigInt(admission_seq) >= BigInt(id) || (known && admission_seq !== known)) {
        throw new Error(t("待处理项的任务谱系无效。", "Invalid task lineage for pending item."));
      }
      this.admission.set(task, admission_seq);
      parent = task;
      previous = BigInt(admission_seq);
    }
    if (parent !== task_id) throw new Error(t("待处理项的任务谱系不完整。", "Incomplete task lineage for pending item."));
    root.pending = requested ? [...root.pending, { task_id, kind, id }] : root.pending.filter((p) => p !== pending);
    this.setState(task_id, requested ? "waiting" : "queued");
  }
}
