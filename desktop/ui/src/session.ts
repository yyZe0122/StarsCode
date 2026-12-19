import { maxBatchFrames, maxInflightBatches, maxStreamBytes, maxStreamFrames, type Method } from "./types";
import { supportsMethod, validMainConnection, supportsSessionStatus, supportsSteering, validSessionStatus } from "./protocol-helpers";
import { t } from "./i18n";
import { Channel, isTauri } from "@tauri-apps/api/core";
import {
  connection_state, list_roots, list_sessions, list_workspaces, root_view, subscribe_applied, subscribe_open, unsubscribe,
} from "./bridge";
import { driverAgent, type Agent } from "./agent-mark";
import { ThreadProjection, type ProjectedRoot } from "./projection";

import type {
  BridgeError, Capability, ConnectionState, DeleteRootParams, RequestId, RootSummary, RootView, RootViewParams, Sequence, SessionSummary,
  SessionState, SubscriptionFrame, TreeEvent, TurnSteersResult, WorkspaceProject, WorkspaceSummary,
} from "./types";

export const cleanedWorktreeHint = t("此 Worktree 已清理。仅可查阅历史，无法发送或续聊。",
  "This worktree was cleaned up. History is read-only. You can’t send or resume here.");

export function workspacePathKey(path: string) {
  return path.replaceAll("/", "\\").replace(/\\+$/, "").toLowerCase();
}

export type SessionEntry = SessionSummary | RootSummary;
type VerifiedStatus = { head_seq: Sequence; agent: Agent; state: SessionState };

function indexedSession(row: WorkspaceSummary | SessionEntry): row is SessionSummary {
  return "tree_id" in row;
}

function withPin<T extends SessionSummary>(row: T, pinnedAt: string | undefined) {
  if (row.pinned_at === pinnedAt) return row;
  const entry = { ...row };
  if (pinnedAt) entry.pinned_at = pinnedAt;
  else delete entry.pinned_at;
  return entry;
}

export interface SessionTarget extends RootViewParams {
  connection: Extract<ConnectionState, { status: "connected" }>;
  generation: number;
  base_head_seq: Sequence;
}

export interface SessionActionTarget extends SessionTarget {
  current(): boolean;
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

function newestFirst<T extends { updated_at: string }>(pinned: boolean) {
  function key(row: T) {
    return pinned && "pinned_at" in row && typeof row.pinned_at === "string"
      ? "1" + timestamp(row.pinned_at) : "0" + timestamp(row.updated_at);
  }
  return ([a, left]: [string, T], [b, right]: [string, T]) => {
    const x = key(left);
    const y = key(right);
    return x === y ? a.localeCompare(b) : x > y ? -1 : 1;
  };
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
  // Rows seen by the pin scan while an ordinary page is in flight.
  pendingPage?: Map<string, T>;

  constructor(readonly recent = false) {}
}

type Delivery = Exclude<SubscriptionFrame, { kind: "boundary" | "ended" }>;
type WireStream = Extract<SubscriptionFrame, { kind: "boundary" }> & {
  received: bigint;
  delivered: bigint;
  applied: bigint;
  batches: number;
  frames: number;
  bytes: number;
  serial: Promise<void>;
};

interface Stream {
  logical?: RequestId;
  wire?: WireStream;
  snapshot: boolean;
  retry: boolean;
}

export function archiveError(code?: string) {
  if (code === "worktree_cleaned") return cleanedWorktreeHint;
  if (code === "session_archived") return t("此会话已归档，请先恢复后再发送或编辑。", "Restore this conversation from the archive before sending or editing.");
  if (code === "not_archived") return t("会话尚未归档，无法永久删除。请刷新列表。", "This conversation is not archived and cannot be permanently deleted. Refresh the list.");
  return "";
}

function describe(error: unknown) {
  if (error instanceof Error) return error.message;
  if (error && typeof error === "object" && "code" in error) {
    const { code, detail, request_id } = error as BridgeError;
    return [archiveError(code) || code, request_id, detail].filter(Boolean).join(" · ");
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
  private historyAccess = "";
  private statusAccess = false;
  private archiveAccess = false;
  private pinAccess = false;
  private readonly workspaceProjects = new Map<string, WorkspaceProject>();
  private readonly verified = new Map<string, VerifiedStatus>();
  private readonly metadata = new Map<string, { head_seq: Sequence; archived: boolean; pinned_at: string | undefined }>();
  private tree = "";
  private opening = false;
  private unresolved = false;
  private following = false;
  private stream: Stream | null = null;
  private projection: ThreadProjection | null = null;
  private readonly deleting = new Set<string>();
  private readonly removed = new Set<string>();
  private readonly workflowTrees = new Set<string>();

  constructor(
    private readonly onChange: (event?: TreeEvent) => void,
    private readonly onRemove: (tree: string) => void,
    private readonly onArchive?: (tree: string) => void,
  ) {}

  get workspaceProject() { return this.workspaceProjects.get(workspacePathKey(this.workspace)); }
  get worktreeCleaned() { return this.workspaceProject?.worktree_state === "cleaned"; }

  rememberProject(workspace: string, project: WorkspaceProject) {
    const key = workspacePathKey(workspace);
    // Cleanup is final even if an earlier index read completes later.
    if (this.workspaceProjects.get(key)?.worktree_state === "cleaned") return;
    // Session rows also contain conversation titles. Cache only the grouping fields.
    const { project_root, project_id, branch, worktree_id, worktree_state, base_oid, base_ref } = project;
    this.workspaceProjects.set(key, {
      ...(project_root && { project_root }), ...(project_id && { project_id }), ...(branch && { branch }),
      ...(worktree_id && { worktree_id }), ...(worktree_state && { worktree_state }),
      ...(base_oid && { base_oid }), ...(base_ref && { base_ref }),
    });
  }

  markWorktreeCleaned() {
    if (this.workspaceProject?.worktree_id) {
      this.rememberProject(this.workspace, { ...this.workspaceProject, worktree_state: "cleaned" });
    }
    this.refreshRoots();
  }

  supports(capability: Capability) {
    return this.connection.status === "connected" && this.connection.negotiated.capabilities.includes(capability);
  }
  allows(method: Method) {
    return this.connection.status === "connected" && supportsMethod(this.connection.negotiated, method);
  }
  canManage() {
    return !this.worktreeCleaned && this.supports("core");
  }
  // Reading the sidebar never establishes or changes a turn's binding.
  get loading(): boolean { return this.opening; }
  get hasIndex(): boolean {
    return this.connection.status === "connected" && this.connection.negotiated.capabilities.includes("core");
  }
  get hasRecent(): boolean {
    return this.connection.status === "connected" && this.connection.negotiated.capabilities.includes("core");
  }
  get subscribed(): boolean { return this.connection.status === "connected" && this.following; }
  get steeringGranted(): boolean { return this.steeringAccess; }
  get selectedTree(): string { return this.tree; }
  get workflowTree(): boolean { return this.isWorkflow(this.tree); }
  get deleteBlocked(): boolean { return this.deleting.has(this.tree); }
  deletingTree(id: string) { return this.deleting.has(id); }
  isWorkflow(id: string) {
    return this.workflowTrees.has(id) || this.sessions?.items.get(id)?.tree_kind === "workflow";
  }
  unresolvedTree(id: string) {
    const row = this.sessions?.items.get(id);
    return id === this.tree && this.unresolved || !!row && "state" in row && row.state === "unresolved"
      && (!this.root || this.root.tree_id !== id || BigInt(this.root.head_seq) < BigInt(row.head_seq));
  }
  pinnedAt(id: string) {
    const row = this.sessions?.items.get(id);
    const view = this.root;
    if (view?.tree_id === id && (!row || !("head_seq" in row) || BigInt(view.head_seq) >= BigInt(row.head_seq))) return view.pinned_at;
    return row && "pinned_at" in row ? row.pinned_at : undefined;
  }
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

  // A launch receipt or verified snapshot can precede the workspace index.
  // Tree IDs survive supervisor turns, reconnects and workspace path aliases.
  markWorkflowTree(tree_id: string) {
    if (this.isRemoved(tree_id) || this.workflowTrees.has(tree_id)) return;
    this.workflowTrees.add(tree_id);
    if (this.tree === tree_id) this.onChange();
  }

  managementTarget(pendingDelete?: string): SessionTarget | string {
    if (this.worktreeCleaned) return cleanedWorktreeHint;
    const { connection, generation, workspace, tree, root } = this;
    if (connection.status !== "connected") return t("请先重新连接本机 Core。", "Reconnect to the local Core first.");
    if (!connection.negotiated.capabilities.includes("core")) return t("本次连接不支持会话管理。", "This connection cannot manage conversations.");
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

  private unlist(id: string) {
    if (!this.sessions?.items.has(id)) return false;
    // Navigation renders by Map identity. Remove before any refresh can fail.
    this.sessions.items = new Map(this.sessions.items);
    this.sessions.items.delete(id);
    return true;
  }

  private syncMetadata(view: RootView, updatedAt?: string) {
    const { tree_id, archived_at, pinned_at, head_seq } = view;
    if (view.tree_kind === "workflow") this.workflowTrees.add(tree_id);
    const list = this.sessions;
    const row = list?.items.get(tree_id);
    if (row && "head_seq" in row && BigInt(row.head_seq) > BigInt(head_seq)) return;
    // A later page can arrive after the user has already left this tree.
    this.metadata.set(tree_id, { head_seq, archived: !!archived_at, pinned_at });
    if (archived_at) {
      this.unlist(tree_id);
      this.onArchive?.(tree_id);
    } else if (this.pinAccess && list && row && "head_seq" in row && row.pinned_at !== pinned_at) {
      // Preserve the head that actually vouched for the indexed title and
      // agent. A stream event can reorder the row before the next page arrives.
      const entry = withPin(row, pinned_at);
      if (updatedAt) entry.updated_at = updatedAt;
      const items = new Map(list.items).set(tree_id, entry);
      list.items = new Map([...items].sort(newestFirst<SessionEntry>(true)));
    }
  }

  // Archiving releases the selection, never the tree's drafts or receipts.
  archived({ tree_id: tree, generation, base_head_seq }: SessionTarget) {
    const view = this.root;
    if (view?.tree_id === tree && !view.archived_at && BigInt(view.head_seq) > BigInt(base_head_seq)) return this.refreshRoots();
    this.metadata.set(tree, { head_seq: String(BigInt(base_head_seq) + 1n), archived: true, pinned_at: undefined });
    this.unlist(tree);
    if (this.tree === tree && this.generation === generation) this.reset();
    this.onArchive?.(tree);
    this.refreshRoots();
  }

  // Only a delete receipt can retire the tree. Its stream may already have
  // ended, or a new view of the same tree may have opened through a path alias.
  removeTree({ workspace, tree_id }: DeleteRootParams) {
    this.deleting.delete(tree_id);
    this.removed.add(tree_id);
    this.workflowTrees.delete(tree_id);
    this.verified.delete(tree_id);
    this.metadata.delete(tree_id);
    this.onRemove(tree_id);
    const listed = this.unlist(tree_id);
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
    if (state.status === "connected" && !validMainConnection(state.negotiated)) {
      state = { status: "disconnected", error: { code: "version_mismatch" } };
    }
    this.projection?.clearContext();
    if (this.connection.status === "connected" && state.status !== "connected") this.following = false;
    this.connection = state;
    if (state.status !== "connected") {
      this.projects = null;
      if (this.sessions) {
        this.sessions.request++;
        delete this.sessions.pendingPage;
        this.sessions.busy = false;
        this.sessions.stale = true;
      }
      if (!this.stream && this.opening) this.reset(this.tree);
      this.onChange();
      return;
    }
    const { instance_id, capabilities } = state.negotiated;
    const changed = this.instance !== instance_id;
    if (changed) this.workspaceProjects.clear();
    this.instance = instance_id;
    const candidates = capabilities.includes("profiles");
    const history = (["core","media"] as const).filter(name => capabilities.includes(name)).join(",");
    // A different projection cannot resume the old live tail or accept its
    // outstanding history reads, even when the Core instance has not changed.
    const effort = capabilities.includes("core");
    const steering = supportsSteering(state.negotiated);
    const status = supportsSessionStatus(state.negotiated);
    const pin = capabilities.includes("core");
    const archive = capabilities.includes("core");
    const statusChanged = status !== this.statusAccess || pin !== this.pinAccess;
    this.statusAccess = status;
    const projectionChanged = candidates !== this.candidateAccess || history !== this.historyAccess
      || effort !== this.effortAccess || steering !== this.steeringAccess || archive !== this.archiveAccess || pin !== this.pinAccess;
    this.archiveAccess = archive;
    this.pinAccess = pin;
    this.steeringAccess = steering;
    this.effortAccess = effort;
    this.candidateAccess = candidates;
    this.historyAccess = history;
    if (changed || !this.hasIndex) this.projects = null;
    if (changed || statusChanged || !(this.sessions?.recent ? this.hasRecent : this.hasIndex)) {
      this.sessions = null;
      this.verified.clear();
      this.metadata.clear();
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
    this.metadata.clear();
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
    if (this.worktreeCleaned && this.hasIndex) recent = false;
    const { workspace } = this;
    if (!workspace || !(recent ? this.hasRecent : this.hasIndex)) {
      this.onChange();
      return;
    }
    if (!this.sessions || this.sessions.recent !== recent) this.sessions = new NavigationList<SessionEntry>(recent);
    const list = this.sessions;
    const owner = this.connection;
    const status = this.statusAccess;
    return this.loadList(list, more, () => this.sessions === list && this.connection === owner && this.workspace === workspace, async (after) => {
      if (recent) {
        const page = await list_roots({ params: { workspace } });
        return { ...page, rows: page.roots, next: undefined };
      }
      const params = after ? { workspace, after_id: after } : { workspace };
      const page = await list_sessions({ params });
      if (!page.sessions.every(row => !row.archived_at && validSessionStatus(row, status))) throw { code: "protocol_error" };
      return { ...page, rows: page.sessions, next: page.next_after_id };
    }, { collectPinned: !recent && this.supports("core") });
  }

  async listArchivedSessions(workspace: string, after_id = "") {
    const owner = this.connection;
    if (!this.hasIndex || !this.supports("core")) throw { code: "unsupported_command" };
    const page = await list_sessions({ params: { workspace, archived: true, limit: 50, ...(after_id && { after_id }) } });
    if (this.connection !== owner) throw { code: "not_connected" };
    if (!page.sessions.every(row => row.archived_at && !row.pinned_at && validSessionStatus(row, this.statusAccess))) {
      throw { code: "protocol_error" };
    }
    for (const row of page.sessions) if (row.tree_kind === "workflow") this.workflowTrees.add(row.tree_id);
    return page;
  }

  private async loadList<T extends SessionEntry | WorkspaceSummary>(
    list: NavigationList<T>, more: boolean, current: () => boolean,
    read: (after: string) => Promise<{ rows: T[]; partial: boolean; truncated: boolean; next: string | undefined }>,
    sessions?: { collectPinned: boolean },
  ) {
    if (more && (!list.next || list.busy)) return;
    const collectPinned = !!sessions?.collectPinned;
    // A refresh retires both readers. Loading more joins the current refresh
    // without cancelling its scan or sharing its cursor.
    const request = more ? list.request : ++list.request;
    const active = () => current() && list.request === request;
    const previous = list.items;
    const refreshThrough = list.through;
    let after = more ? list.next : "";
    let scanning = false;
    if (more && collectPinned) list.pendingPage = new Map();
    else delete list.pendingPage;
    list.busy = true;
    list.failed = false;
    this.onChange();
    try {
      let items = new Map<string, T>();
      let partial = false;
      while (active()) {
        const page = await read(after);
        if (!active()) return;
        const next = page.truncated ? page.next ?? "" : "";
        for (const row of page.rows) {
          if ("workspace" in row && row.project_id) this.rememberProject(row.workspace, row);
          else if (indexedSession(row) && row.project_id) {
            this.rememberProject(this.workspace, row);
            break;
          }
        }
        // Refill previously expanded pages in order. Only the reader at the
        // current boundary may advance it, never a speculative pin lookup.
        const regular = !sessions || !after || after === list.next && (more || after < refreshThrough);
        if (more || scanning) items = new Map(list.items);
        // Replace pins in the range just covered by the ordinary page. A
        // missing row may have been archived or been permanently deleted.
        if (collectPinned && regular && after && !page.partial) {
          for (const id of items.keys()) if (id > after && (!next || id <= next)) items.delete(id);
        }
        let through = after;
        let changed = regular;
        for (const row of page.rows) {
          const id = "workspace_key" in row ? row.workspace_key : "tree_id" in row ? row.tree_id : row.root_id;
          through = id;
          if (!("workspace_key" in row) && this.isRemoved(id)) continue;
          const prior = items.get(id) ?? list.items.get(id) ?? list.pendingPage?.get(id) ?? previous.get(id);
          let entry = prior && "head_seq" in prior && "head_seq" in row
            && BigInt(prior.head_seq) > BigInt(row.head_seq) ? prior : row;
          if ("tree_kind" in entry && entry.tree_kind === "workflow") this.workflowTrees.add(id);
          if (indexedSession(entry)) {
            const known = this.metadata.get(id);
            const newer = known && BigInt(known.head_seq) >= BigInt(entry.head_seq);
            if (newer && known.archived) continue;
            const merged = newer ? withPin(entry, known.pinned_at) : entry;
            if (!regular && !items.has(id)) {
              // A foreground page may already have passed a now-absent tree.
              if (!list.next || id <= list.through) continue;
              if (!collectPinned || !merged.pinned_at) {
                list.pendingPage?.set(id, merged);
                continue;
              }
            }
            entry = merged;
          } else if ("root_id" in entry && this.root?.tree_id === id && this.root.archived_at) continue;
          if (entry !== items.get(id)) {
            items.set(id, entry);
            changed = true;
          }
        }
        partial ||= page.partial;
        // Projects refresh as a batch. Sessions publish the first page before
        // refilling the old range, regardless of pin support.
        if (!sessions && next && next < refreshThrough) {
          after = next;
          continue;
        }
        if (changed) list.items = new Map([...items].sort(newestFirst<T>(collectPinned)));
        if (regular) {
          list.through = through;
          list.truncated = page.truncated;
          list.next = next;
        }
        if (!more && !scanning) list.stale = list.partial = false;
        list.partial ||= partial;
        if (!scanning) {
          delete list.pendingPage;
          list.busy = false;
        }
        if (changed || !scanning || page.partial) this.onChange();
        if (more || !sessions || !next || !collectPinned && next >= refreshThrough) return;
        scanning = true;
        after = next;
      }
    } catch {
      if (!active()) return;
      if (scanning) list.partial = true;
      else {
        list.failed = more ? "more" : "refresh";
        if (!more) list.stale = true;
        delete list.pendingPage;
        list.busy = false;
      }
      this.onChange();
    }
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
      this.syncMetadata(view);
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
      this.unresolved = problem?.code === "run_unresolved";
      this.notice = this.deleteBlocked ? t("会话暂时不可读，请核实删除结果。", "Conversation temporarily unavailable. Verify the deletion result.")
        : problem?.code === "run_unresolved"
          ? [this.workflowTree ? t("轮次失租，请在执行台核实并裁决。", "Turn lease lost. Review and resolve it in the console.") : t("轮次失租，请核实后人工裁决。", "Turn lease lost. Verify and resolve it manually."), problem.request_id].filter(Boolean).join(" · ")
        : describe(error);
      this.onChange();
    }
  }

  private receive(stream: Stream, frame: SubscriptionFrame) {
    if (stream !== this.stream) return;
    // Control messages bypass any pending projection or acknowledgement.
    if (frame.kind === "ended") {
      this.recover(stream, frame.error ? describe(frame.error) : t("订阅已结束。", "Subscription ended."));
      return;
    }
    try {
      if (frame.kind === "boundary") {
        const after = BigInt(frame.after_seq);
        if (BigInt(frame.boundary.head_seq) < BigInt(this.root!.head_seq) || after > BigInt(this.root!.head_seq)) {
          throw new Error(t("订阅树头与已应用的首屏不符。", "Subscription head does not match the initial view."));
        }
        stream.wire = {
          ...frame, received: after, delivered: after, applied: after,
          batches: 0, frames: 0, bytes: 0, serial: Promise.resolve(),
        };
        stream.snapshot = frame.boundary.mode === "snapshot";
        this.opening = false;
        this.following = true;
        this.notice = "";
        this.onChange();
        stream.retry = true;
        return;
      }
      const wire = stream.wire;
      if (!wire || wire.subscription_id !== frame.subscription_id) return;
      const events = frame.kind === "events_batch" ? frame.events : frame.kind === "event" ? [frame.event] : [];
      const count = frame.kind === "snapshot" ? 1 : events.length;
      const bytes = new TextEncoder().encode(JSON.stringify(frame)).byteLength;
      if (count < 1 || count > maxBatchFrames || wire.batches >= maxInflightBatches
        || wire.frames + count > maxStreamFrames || wire.bytes + bytes > maxStreamBytes) {
        this.recover(stream, "slow_consumer");
        return;
      }
      let seq: Sequence;
      if (frame.kind === "snapshot") {
        seq = frame.snapshot.snapshot_seq;
        if (!stream.snapshot || seq !== wire.boundary.head_seq || frame.snapshot.tree_id !== this.tree
          || frame.root_view.tree_id !== this.tree || BigInt(frame.root_view.head_seq) < BigInt(seq)) {
          throw new Error(t("快照与当前订阅不符。", "Snapshot does not match the current subscription."));
        }
      } else {
        if (stream.snapshot || frame.tree_id !== this.tree) throw new Error(t("事件与当前订阅不符。", "Event does not match the current subscription."));
        let expected = wire.received;
        for (const event of events) {
          if (BigInt(event.seq) !== ++expected) throw new Error(t("订阅事件序号不连续。", "Gap in subscription event sequence."));
          if (event.candidate && !this.candidateAccess) throw new Error(t("模板候选的查看权限已变化。", "Permission to view profile candidates changed."));
        }
        seq = events[events.length - 1].seq;
      }
      wire.received = BigInt(seq);
      wire.batches++;
      wire.frames += count;
      wire.bytes += bytes;
      wire.serial = wire.serial.then(() => this.applyDelivery(stream, wire, frame, events, seq, count, bytes));
    } catch (error) {
      this.recover(stream, describe(error));
    }
  }

  private async applyDelivery(stream: Stream, wire: WireStream, frame: Delivery, events: TreeEvent[],
    seq: Sequence, count: number, bytes: number) {
    const current = () => stream === this.stream && wire === stream.wire;
    if (!current()) return;
    let awaitingBridge = false;
    try {
      wire.delivered = BigInt(seq);
      let refresh = false;
      let rewind = false;
      if (frame.kind === "snapshot") {
        stream.snapshot = false;
        this.generation++;
        refresh = true;
        this.projection = new ThreadProjection(frame.root_view);
        this.syncMetadata(frame.root_view);
        this.onChange();
      } else {
        const projection = this.projection!;
        for (const event of events) {
          if (!current() || projection !== this.projection) return;
          const offset = BigInt(event.seq) - BigInt(projection.view.head_seq);
          if (offset > 1n) throw new Error(t("订阅事件序号不连续。", "Gap in subscription event sequence."));
          if (offset <= 0n) continue; // Already projected by a newer root_view.
          let check: RootView | undefined;
          if (projection.needsView(event, this.effortAccess)) {
            awaitingBridge = true;
            check = await root_view({ params: { tree_id: this.tree, workspace: this.workspace } });
            awaitingBridge = false;
            if (!current() || projection !== this.projection) return;
          }
          projection.apply(event, check, { archive: this.supports("core"), pin: this.supports("core") });
          if (["root.renamed", "root.archived", "root.unarchived", "root.pinned", "root.unpinned"].includes(event.type)) {
            refresh = true;
            this.syncMetadata(projection.view, event.at);
          }
          rewind ||= event.type === "turn.rewound";
          this.onChange(event);
        }
      }
      if (!current()) return;
      // This cursor follows delivered data, even when the separately fetched
      // root_view already covers some of the next batch.
      wire.applied = wire.delivered;
      wire.batches--;
      wire.frames -= count;
      wire.bytes -= bytes;
      awaitingBridge = true;
      const applied = subscribe_applied({ subscription_id: wire.subscription_id, seq: wire.applied.toString() });
      if (refresh) this.refreshRoots();
      await applied;
      if (rewind && current()) {
        this.refreshRoots();
        void this.openTree(this.tree);
      }
    } catch (error) {
      if (!current()) return;
      const code = (error as BridgeError)?.code;
      if (awaitingBridge && (code === "subscription_closed" || code === "transport_error" || code === "not_connected")) {
        // A fresh boundary or terminal will follow on the logical channel.
        delete stream.wire;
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
    this.unresolved = false;
    this.projection = null;
    this.following = false;
    this.notice = "";
  }

  // Dropping the view is also valid for read-only historical worktrees.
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
    this.metadata.clear();
    this.connection = { status: "closed" };
    this.onChange();
  }
}
