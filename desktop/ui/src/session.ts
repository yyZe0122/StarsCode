import { t } from "./i18n";
import { Channel, isTauri } from "@tauri-apps/api/core";
import {
  connection_state, list_roots, list_sessions, list_workspaces, root_view, subscribe_applied, subscribe_open, unsubscribe,
} from "./bridge";
import { driverAgent, type Agent } from "./agent-mark";
import { ThreadProjection, type ProjectedRoot } from "./projection";
import { supportsSessionStatus, supportsSteering, validSessionStatus } from "./types";
import type {
  BridgeError, ConnectionState, DeleteRootParams, RequestId, RootSummary, RootView, RootViewParams, Sequence, SessionSummary,
  SessionState, SubscriptionFrame, TreeEvent, TurnSteersResult, WorkspaceSummary,
} from "./types";

export type SessionEntry = SessionSummary | RootSummary;
type VerifiedStatus = { head_seq: Sequence; agent: Agent; state: SessionState };

export interface SessionTarget extends RootViewParams {
  connection: Extract<ConnectionState, { status: "connected" }>;
  generation: number;
  base_head_seq: Sequence;
}

export function matches(target: SessionTarget, current: SessionTarget | string) {
  return typeof current !== "string" && current.connection === target.connection
    && current.generation === target.generation && current.workspace === target.workspace
    && current.tree_id === target.tree_id && current.base_head_seq === target.base_head_seq;
}

// The Core cursor follows key order, independent of the display order. UTC
// RFC3339Nano has variable precision, including timestamps with no fraction.
function timestamp(at: string) {
  return at.slice(0, 19) + at.slice(20, -1).padEnd(9, "0");
}

export class NavigationList<T extends { updated_at: string }> {
  items = new Map<string, T>();
  through = "";
  next = "";
  truncated = false;
  partial = false;
  stale = false;
  busy = false;
  failed: false | "refresh" | "more" = false;
  request = 0;

  constructor(readonly recent = false) {}
}

interface Stream {
  logical?: RequestId;
  wire?: Extract<SubscriptionFrame, { kind: "boundary" }>;
  snapshot: boolean;
  retry: boolean;
}

function describe(error: unknown) {
  if (error instanceof Error) return error.message;
  if (error && typeof error === "object" && "code" in error) {
    const { code, detail, request_id } = error as BridgeError;
    return [code, request_id, detail].filter(Boolean).join(" · ");
  }
  return String(error);
}

// Rust retires the local subscription before attempting the wire unsubscribe.
// A late transport error belongs to the retired view.
function retire(subscription_id: RequestId) {
  void unsubscribe({ subscription_id }).catch(() => {});
}

export class ThreadSession {
  connection: ConnectionState = { status: "disconnected", error: null };
  workspace = "";
  projects: NavigationList<WorkspaceSummary> | null = null;
  sessions: NavigationList<SessionEntry> | null = null;
  generation = 0;
  private message = "";
  private lastRun = "";

  private observer?: Channel<ConnectionState>;
  private instance = "";
  private effortAccess = false;
  private steeringAccess = false;
  private candidateAccess = false;
  private candidateHistory = false;
  private statusAccess = false;
  private readonly verified = new Map<string, VerifiedStatus>();
  private tree = "";
  private opening = false;
  private following = false;
  private stream: Stream | null = null;
  private projection: ThreadProjection | null = null;
  private readonly deleting = new Set<string>();
  private readonly removed = new Set<string>();
  private readonly workflowTrees = new Set<string>();

  constructor(
    private readonly onChange: (event?: TreeEvent) => void,
    private readonly onRemove: (tree: string) => void,
  ) {}

  get loading(): boolean { return this.opening || (!this.tree && !!this.sessions?.busy && !this.sessions.next); }
  get hasIndex(): boolean {
    return this.connection.status === "connected" && this.connection.negotiated.capabilities.includes("workspace_index");
  }
  get hasRecent(): boolean {
    return this.connection.status === "connected" && this.connection.negotiated.capabilities.includes("list_roots");
  }
  get subscribed(): boolean { return this.connection.status === "connected" && this.following; }
  get steeringGranted(): boolean { return this.steeringAccess; }
  get selectedTree(): string { return this.tree; }
  get workflowTree(): boolean { return this.workflowTrees.has(this.tree); }
  get deleteBlocked(): boolean { return this.deleting.has(this.tree); }
  isRemoved(id: string): boolean { return this.removed.has(id); }
  get caughtUp(): boolean {
    return this.subscribed && !this.stream!.snapshot
      && BigInt(this.root!.head_seq) >= BigInt(this.stream!.wire!.boundary.head_seq);
  }
  get notice(): string {
    if (this.root || this.opening || !this.lastRun) return this.message;
    return [this.message, t(`跟随中断，上次核实的树 ID ${this.tree} · 轮次 ID ${this.lastRun}。请在其他端核实后接管。`,
      `Live updates interrupted. Last verified tree ID ${this.tree} · Turn ID ${this.lastRun}. Verify in another client before taking over.`)]
      .filter(Boolean).join("\n");
  }
  private set notice(value: string) { this.message = value; }
  get root(): ProjectedRoot | null { return this.projection?.view ?? null; }
  get bindingSeq() { return this.projection?.bindingSeq; }
  confirmBinding({ run_id, start_seq, binding_seq }: TurnSteersResult) {
    if (this.projection?.confirmInitialBinding(run_id, start_seq, binding_seq)) this.onChange();
  }

  // The head advances on every delta. Only a new projection, turn or
  // effective binding should invalidate an otherwise current usage view.
  selectionGuard() {
    const { connection, generation, workspace, selectedTree, root, bindingSeq } = this;
    const instance = connection.status === "connected" ? connection.negotiated.instance_id : "";
    return () => this.connection === connection && this.generation === generation &&
      (connection.status !== "connected" || connection.negotiated.instance_id === instance) &&
      this.workspace === workspace && this.selectedTree === selectedTree && this.bindingSeq === bindingSeq &&
      this.root?.run_id === root?.run_id && this.root?.selection.provider === root?.selection.provider &&
      this.root?.selection.model === root?.selection.model && this.root?.handoff_state === root?.handoff_state;
  }
  get admission(): ReadonlyMap<string, Sequence> { return this.projection?.admission ?? new Map(); }

  get currentAgent(): Agent {
    const projection = this.projection;
    if (!projection) return "unknown";
    const { tree_id, selection, head_seq } = projection.view;
    // A page can identify an ACP profile only within this observed binding.
    const row = this.sessions?.items.get(tree_id);
    const profile = this.statusAccess && row && "agent" in row && BigInt(row.head_seq) >= BigInt(projection.bindingHead)
      && BigInt(row.head_seq) <= BigInt(head_seq) ? row.agent : undefined;
    return driverAgent(selection.driver, this.statusAccess ? profile ?? projection.acpProfile : undefined);
  }

  get currentState(): SessionState {
    const root = this.root;
    return root?.state === "running" && root.pending.length ? "waiting" : root?.state ?? "unknown";
  }

  // The workflow graph can retain an older attempt of the same task.
  callAgent(tree: string, run?: string, task?: string, admission?: Sequence) {
    const root = this.root;
    if (!root || root.tree_id !== tree || root.run_id !== run || !task || !admission) return;
    if (task === tree) return root.start_seq === admission ? this.currentAgent : undefined;
    const driver = root.taskDrivers?.get(task);
    const seq = this.admission.get(task) ?? root.candidates?.get(task)?.admission_seq;
    if (driver && seq === admission) return driverAgent(driver);
  }

  statusFor(tree: string): VerifiedStatus | undefined {
    const row = this.sessions?.items.get(tree);
    let status = this.verified.get(tree);
    if (row && "agent" in row && row.agent && row.state && (!status || BigInt(row.head_seq) >= BigInt(status.head_seq))) {
      status = { head_seq: row.head_seq, agent: row.agent, state: row.state };
    }
    const root = this.root;
    if (root?.tree_id === tree && (!status || BigInt(root.head_seq) >= BigInt(status.head_seq))) {
      return { head_seq: root.head_seq, agent: this.currentAgent, state: this.currentState };
    }
    return status;
  }

  // Only a start receipt or a verified workflow view establishes ownership.
  // Tree IDs survive supervisor turns, reconnects and workspace path aliases.
  markWorkflowTree(tree_id: string) {
    if (this.isRemoved(tree_id) || this.workflowTrees.has(tree_id)) return;
    this.workflowTrees.add(tree_id);
    if (this.tree === tree_id) this.onChange();
  }

  managementTarget(pendingDelete?: string): SessionTarget | string {
    const { connection, generation, workspace, tree, root } = this;
    if (connection.status !== "connected") return t("请先重新连接本机 Core。", "Reconnect to the local Core first.");
    if (!connection.negotiated.capabilities.includes("session_manage")) return t("本次连接不支持会话管理。", "This connection cannot manage conversations.");
    if (!tree || !workspace) return t("请先打开已有会话。", "Open an existing conversation first.");
    if (this.deleteBlocked && tree !== pendingDelete) return t("请先等待删除回执或核实上次删除的结果。",
      "Wait for the deletion receipt or verify the last deletion result.");
    if (!root && !this.opening) return t("当前会话未核实，请重新打开。", "Conversation unverified. Reopen it.");
    if (!root || root.tree_id !== tree || !this.caughtUp) return t("请等待当前会话同步完成。", "Wait for the current conversation to sync.");
    if (root.state === "running") return t("当前轮次运行中，结束后才能管理会话。", "Wait for this turn to end before managing the conversation.");
    // A list can be ahead of the stream, but cannot establish that the root is idle.
    const entry = this.sessions?.items.get(tree);
    if (entry && "head_seq" in entry && BigInt(entry.head_seq) > BigInt(root.head_seq)) {
      return t("会话有新变更，请等待实时进度同步。", "Conversation changed. Wait for live updates to sync.");
    }
    return { connection, generation, workspace, tree_id: tree, base_head_seq: root.head_seq };
  }

  blockForDelete(id: string, blocked: boolean) {
    if (blocked) this.deleting.add(id);
    else this.deleting.delete(id);
    this.onChange();
  }

  // Only a delete receipt can retire the tree. Its stream may already have
  // ended, or a new view of the same tree may have opened through a path alias.
  removeTree({ workspace, tree_id }: DeleteRootParams) {
    this.deleting.delete(tree_id);
    this.removed.add(tree_id);
    this.workflowTrees.delete(tree_id);
    this.verified.delete(tree_id);
    this.onRemove(tree_id);
    const listed = this.sessions?.items.has(tree_id);
    if (listed && this.sessions) {
      // Navigation renders by Map identity. Remove before any refresh can fail.
      this.sessions.items = new Map(this.sessions.items);
      this.sessions.items.delete(tree_id);
    }
    const selected = this.tree === tree_id;
    if (selected) this.reset();
    if (selected || listed || workspace === this.workspace) this.refreshRoots();
    else void this.loadProjects();
  }

  async connect(): Promise<void> {
    if (this.connection.status !== "disconnected") return;
    this.notice = "";
    this.connection = { status: "connecting" };
    this.onChange();
    let receivedOutcome = false;
    try {
      if (!isTauri()) throw new Error(t("请在 StarsCode 桌面应用中打开此页。", "Open this page in StarsCode Desktop."));
      if (this.observer) this.observer.onmessage = () => {};
      const observer = new Channel<ConnectionState>((state) => {
        receivedOutcome ||= state.status === "connected" || state.status === "closed"
          || (state.status === "disconnected" && state.error !== null);
        this.observe(state);
      });
      this.observer = observer;
      const state = await connection_state({ connection_changed: observer });
      // The channel can report a disconnect before the command returns.
      if (!receivedOutcome && this.observer === observer) this.observe(state);
    } catch (error) {
      if (!receivedOutcome && this.connection.status === "connecting") {
        const failure = error && typeof error === "object" && "code" in error
          ? error as BridgeError : { code: "connection_error", detail: describe(error) };
        this.observe({ status: "disconnected", error: failure });
      }
    }
  }

  private observe(state: ConnectionState) {
    if (state.status === "closed") return this.close();
    this.projection?.clearContext();
    if (this.connection.status === "connected" && state.status !== "connected") this.following = false;
    this.connection = state;
    if (state.status !== "connected") {
      this.projects = null;
      if (this.sessions) {
        this.sessions.request++;
        this.sessions.busy = false;
        this.sessions.stale = true;
      }
      if (!this.stream && this.opening) this.reset(this.tree);
      this.onChange();
      return;
    }
    const { instance_id, capabilities } = state.negotiated;
    const changed = this.instance !== instance_id;
    this.instance = instance_id;
    const candidates = capabilities.includes("profile_model_candidates");
    const history = candidates && capabilities.includes("root_history");
    // A different projection cannot resume the old live tail or accept its
    // outstanding history reads, even when the Core instance has not changed.
    const effort = capabilities.includes("turn_effort");
    const steering = supportsSteering(state.negotiated);
    const status = supportsSessionStatus(state.negotiated);
    const statusChanged = status !== this.statusAccess;
    this.statusAccess = status;
    const projectionChanged = candidates !== this.candidateAccess || history !== this.candidateHistory
      || effort !== this.effortAccess || steering !== this.steeringAccess;
    this.steeringAccess = steering;
    this.effortAccess = effort;
    this.candidateAccess = candidates;
    this.candidateHistory = history;
    if (changed || !this.hasIndex) this.projects = null;
    if (changed || statusChanged || !(this.sessions?.recent ? this.hasRecent : this.hasIndex)) {
      this.sessions = null;
      this.verified.clear();
    }
    if (changed || projectionChanged || (!this.stream && !this.opening)) {
      if (this.tree) void this.open(this.tree, "");
      else if (changed) this.reset();
    }
    this.refreshRoots();
  }

  openWorkspace(path: string): void {
    if (this.connection.status !== "connected") return;
    if (!/^(?:[a-zA-Z]:[\\/]|[\\/]{2}[^\\/]+[\\/][^\\/]+)/.test(path)) {
      this.notice = t("请输入工作区的绝对路径。", "Enter an absolute workspace path.");
      this.onChange();
      return;
    }
    this.reset();
    this.workspace = path;
    this.sessions = null;
    this.verified.clear();
    void this.loadSessions();
  }

  refreshRoots(): void {
    void this.loadProjects();
    void this.loadSessions();
  }

  async loadProjects(more = false): Promise<void> {
    if (!this.hasIndex) return;
    const list = this.projects ??= new NavigationList<WorkspaceSummary>();
    return this.loadList(list, more, () => this.projects === list, async (after) => {
      const page = await list_workspaces({ params: after ? { after_key: after } : {} });
      return { ...page, rows: page.workspaces, next: page.next_after_key };
    });
  }

  async loadSessions(more = false, recent = this.sessions?.recent ?? !this.hasIndex): Promise<void> {
    const { workspace } = this;
    if (!workspace || !(recent ? this.hasRecent : this.hasIndex)) {
      this.onChange();
      return;
    }
    if (!this.sessions || this.sessions.recent !== recent) this.sessions = new NavigationList<SessionEntry>(recent);
    const list = this.sessions;
    const owner = this.connection;
    const status = this.statusAccess;
    return this.loadList(list, more, () => this.sessions === list && this.connection === owner, async (after) => {
      if (recent) {
        const page = await list_roots({ params: { workspace } });
        return { ...page, rows: page.roots, next: undefined };
      }
      const params = after ? { workspace, after_id: after } : { workspace };
      const page = await list_sessions({ params });
      if (!page.sessions.every(row => validSessionStatus(row, status))) throw { code: "protocol_error" };
      return { ...page, rows: page.sessions, next: page.next_after_id };
    });
  }

  private async loadList<T extends SessionEntry | WorkspaceSummary>(
    list: NavigationList<T>, more: boolean, current: () => boolean,
    read: (after: string) => Promise<{ rows: T[]; partial: boolean; truncated: boolean; next: string | undefined }>,
  ) {
    if (more && (!list.next || list.busy)) return;
    const request = ++list.request;
    list.busy = true;
    list.failed = false;
    this.onChange();
    try {
      // Refresh through the last loaded key, even after short pages or inserts.
      // Keep the old rows and cursor together until the entire read succeeds.
      const items = more ? new Map(list.items) : new Map<string, T>();
      let partial = more && list.partial;
      let after = more ? list.next : "";
      let through = after;
      for (;;) {
        const page = await read(after);
        if (!current() || list.request !== request) return;
        for (const row of page.rows) {
          through = "workspace_key" in row ? row.workspace_key : "tree_id" in row ? row.tree_id : row.root_id;
          const prior = list.items.get(through);
          items.set(through, prior && "head_seq" in prior && "head_seq" in row
            && BigInt(prior.head_seq) > BigInt(row.head_seq) ? prior : row);
        }
        partial ||= page.partial;
        after = page.truncated ? page.next ?? "" : "";
        if (after && after < list.through) continue;
        // An earlier page or the original copy for "more" can predate a removal.
        const visible = [...items].filter(([id, row]) => "workspace_key" in row || !this.isRemoved(id));
        list.items = new Map(visible.sort(([a, left], [b, right]) => {
          const x = timestamp(left.updated_at);
          const y = timestamp(right.updated_at);
          return x === y ? a.localeCompare(b) : x > y ? -1 : 1;
        }));
        list.through = through;
        if (!more) list.stale = false;
        list.partial = partial;
        list.truncated = page.truncated;
        list.next = after;
        break;
      }
    } catch {
      if (!current() || list.request !== request) return;
      list.failed = more ? "more" : "refresh";
      if (!more) list.stale = true;
    }
    list.busy = false;
    this.onChange();
  }

  async openTree(id: string): Promise<void> {
    id = id.trim();
    if (this.isRemoved(id)) {
      this.notice = t("该会话已移出，无法再次打开。", "This conversation was removed and cannot be reopened.");
      this.onChange();
      return;
    }
    if (!this.workspace || !/^[0-9a-f]{32}$/.test(id) || this.connection.status !== "connected") {
      this.notice = t("请先连接 Core、打开工作区并输入 32 位小写十六进制树 ID。",
        "Connect to Core, open a workspace and enter a 32-digit lowercase hexadecimal tree ID.");
      this.onChange();
      return;
    }
    await this.open(id);
  }

  private async open(tree_id: string, recovery?: string) {
    // Only automatic recovery retains the last verified IDs, never the projection.
    this.reset(tree_id, recovery !== undefined);
    const generation = this.generation;
    this.opening = true;
    this.notice = recovery ?? "";
    this.onChange();
    try {
      if (recovery) {
        const before = this.connection;
        const state = await connection_state();
        if (generation !== this.generation) return;
        if (before === this.connection) this.observe(state);
        if (generation !== this.generation) return;
      }
      const view = await root_view({ params: { tree_id, workspace: this.workspace } });
      if (generation !== this.generation) return;
      if (view.tree_id !== tree_id) throw new Error(t("首屏与当前线程不符。", "The initial view does not match this conversation."));
      this.projection = new ThreadProjection(view);
      this.onChange();
      if (generation !== this.generation) return;

      // A boundary or snapshot can precede the open reply. Stream identity
      // survives a snapshot, while consumers of the old view are invalidated.
      const stream: Stream = { snapshot: false, retry: !recovery };
      this.stream = stream;
      const subscription_frame = new Channel<SubscriptionFrame>((frame) => void this.receive(stream, frame));
      const logical = await subscribe_open({ params: { tree_id, after_seq: view.head_seq }, subscription_frame });
      if (stream === this.stream) stream.logical = logical;
      else retire(logical);
    } catch (error) {
      if (generation !== this.generation) return;
      if (this.stream) return this.recover(this.stream, describe(error));
      this.opening = false;
      const problem = error as BridgeError;
      const verify = this.workflowTree ? t("群星进度", "Workflow progress") : t("核实群星", "Check workflow");
      this.notice = this.deleteBlocked ? t("会话暂时不可读，请核实删除结果。", "Conversation temporarily unavailable. Verify the deletion result.")
        : problem?.code === "run_unresolved"
          ? [t(`轮次状态未核实，若为群星系统请从顶部点“${verify}”。`, `Turn status unverified. For workflows, select “${verify}” at the top.`), problem.code, problem.request_id].filter(Boolean).join(" · ")
        : describe(error);
      this.onChange();
    }
  }

  private async receive(stream: Stream, frame: SubscriptionFrame) {
    if (stream !== this.stream) return;
    const { subscription_id } = frame;
    let awaitingBridge = false;
    try {
      if (frame.kind === "ended") {
        this.recover(stream, frame.error ? describe(frame.error) : t("订阅已结束。", "Subscription ended."));
        return;
      }
      if (frame.kind === "boundary") {
        stream.wire = frame;
        if (BigInt(frame.boundary.head_seq) < BigInt(this.root!.head_seq)) {
          throw new Error(t("订阅树头早于已应用的首屏。", "Subscription head predates the initial view."));
        }
        stream.snapshot = frame.boundary.mode === "snapshot";
        this.opening = false;
        this.following = true;
        this.notice = "";
        this.onChange();
        stream.retry = true;
        return;
      }
      if (stream.wire?.subscription_id !== subscription_id) return;
      let seq: Sequence;
      let refresh = false;
      if (frame.kind === "snapshot") {
        seq = frame.snapshot.snapshot_seq;
        if (!stream.snapshot || seq !== stream.wire.boundary.head_seq || frame.snapshot.tree_id !== this.tree
          || frame.root_view.tree_id !== this.tree || BigInt(frame.root_view.head_seq) < BigInt(seq)) {
          throw new Error(t("快照与当前订阅不符。", "Snapshot does not match the current subscription."));
        }
        stream.snapshot = false;
        this.generation++;
        refresh = true;
        this.projection = new ThreadProjection(frame.root_view);
        this.onChange();
      } else {
        if (stream.snapshot || frame.tree_id !== this.tree) throw new Error(t("事件与当前订阅不符。", "Event does not match the current subscription."));
        if (frame.event.candidate && !this.candidateAccess) throw new Error(t("模板候选的查看权限已变化。", "Permission to view profile candidates changed."));
        const projection = this.projection!;
        seq = frame.event.seq;
        const offset = BigInt(seq) - BigInt(projection.view.head_seq);
        if (offset > 1n) throw new Error(t("订阅事件序号不连续。", "Gap in subscription event sequence."));
        if (offset === 1n) {
          let check: RootView | undefined;
          if (projection.needsView(frame.event, this.effortAccess)) {
            awaitingBridge = true;
            check = await root_view({ params: { tree_id: this.tree, workspace: this.workspace } });
            awaitingBridge = false;
            if (stream !== this.stream || stream.wire.subscription_id !== subscription_id
              || projection !== this.projection) return;
          }
          projection.apply(frame.event, check);
          refresh = frame.event.type === "root.renamed";
          this.onChange(frame.event);
        }
      }
      // Already rendered frames (including the prefix covered by a newer
      // root_view) still need their own acknowledgement on the current wire.
      if (stream !== this.stream || stream.wire.subscription_id !== subscription_id) return;
      awaitingBridge = true;
      const applied = subscribe_applied({ subscription_id, seq });
      if (refresh) this.refreshRoots();
      await applied;
    } catch (error) {
      if (stream !== this.stream || stream.wire?.subscription_id !== subscription_id) return;
      const code = (error as BridgeError)?.code;
      if (awaitingBridge && (code === "subscription_closed" || code === "transport_error" || code === "not_connected")) {
        // The bridge will send another boundary on reconnect, or end the stream.
        this.projection?.clearContext();
        this.following = false;
        this.onChange();
        return;
      }
      this.recover(stream, describe(error));
    }
  }

  private recover(stream: Stream, message: string) {
    if (this.deleteBlocked) message = t("跟随已中断，请核实删除结果。", "Live updates interrupted. Verify the deletion result.");
    if (stream.retry && this.connection.status === "connected") {
      void this.open(this.tree, message);
      return;
    }
    this.reset(this.tree);
    this.notice = message;
    this.onChange();
  }

  private reset(tree = "", recovering = true) {
    if (this.statusAccess && this.root && this.sessions && !this.sessions.recent && !this.isRemoved(this.tree)) {
      this.verified.set(this.tree, this.statusFor(this.tree)!);
    }
    this.lastRun = tree && recovering ? this.root?.run_id ?? this.lastRun : "";
    this.generation++;
    if (this.stream?.logical) retire(this.stream.logical);
    this.stream = null;
    this.tree = tree;
    this.opening = false;
    this.projection = null;
    this.following = false;
    this.notice = "";
  }

  newThread(): void {
    this.reset();
    this.onChange();
  }

  close(): void {
    if (this.observer) this.observer.onmessage = () => {};
    delete this.observer;
    this.reset();
    this.projects = null;
    this.sessions = null;
    this.verified.clear();
    this.connection = { status: "closed" };
    this.onChange();
  }
}
