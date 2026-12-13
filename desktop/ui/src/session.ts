import { Channel, isTauri } from "@tauri-apps/api/core";
import { connection_state, list_roots, root_view, subscribe_applied, subscribe_open, unsubscribe } from "./bridge";
import { ThreadProjection } from "./projection";
import type {
  BridgeError, ConnectionState, ListRootsResult, RequestId, RootView, Sequence, SubscriptionFrame, TreeEvent,
} from "./types";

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
  roots: ListRootsResult | null = null;
  generation = 0;
  private message = "";
  private lastRun = "";

  private observer?: Channel<ConnectionState>;
  private instance = "";
  private tree = "";
  private listing: object | null = null;
  private opening = false;
  private following = false;
  private stream: Stream | null = null;
  private projection: ThreadProjection | null = null;

  constructor(private readonly onChange: (event?: TreeEvent) => void) {}

  get loading(): boolean { return this.opening || !!this.listing; }
  get subscribed(): boolean { return this.connection.status === "connected" && this.following; }
  get selectedTree(): string { return this.tree; }
  get caughtUp(): boolean {
    return this.subscribed && !this.stream!.snapshot
      && BigInt(this.root!.head_seq) >= BigInt(this.stream!.wire!.boundary.head_seq);
  }
  get notice(): string {
    if (this.root || this.opening || !this.lastRun) return this.message;
    return [this.message, `跟随中断，上次核实的树 ID ${this.tree} · 轮次 ID ${this.lastRun}。请在其他端核实后接管。`]
      .filter(Boolean).join("\n");
  }
  private set notice(value: string) { this.message = value; }
  get root(): RootView | null { return this.projection?.view ?? null; }
  get admission(): ReadonlyMap<string, Sequence> { return this.projection?.admission ?? new Map(); }

  async connect(): Promise<void> {
    if (this.connection.status !== "disconnected") return;
    this.notice = "";
    this.connection = { status: "connecting" };
    this.onChange();
    let receivedOutcome = false;
    try {
      if (!isTauri()) throw new Error("请在 StarsCode 桌面应用中打开此页。");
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
    if (this.connection.status === "connected" && state.status !== "connected") this.following = false;
    this.connection = state;
    if (state.status !== "connected") {
      this.listing = null;
      if (!this.stream && this.opening) this.reset(this.tree);
      this.onChange();
      return;
    }
    const { instance_id, capabilities } = state.negotiated;
    const changed = this.instance !== instance_id;
    this.instance = instance_id;
    if (changed || !capabilities.includes("list_roots")) {
      this.listing = null;
      this.roots = null;
    }
    if (changed || (!this.stream && !this.opening)) {
      if (this.tree) void this.open(this.tree, "");
      else if (changed) this.reset();
    }
    if (this.workspace && !this.roots && !this.listing && capabilities.includes("list_roots")) {
      void this.refreshRoots();
    }
    this.onChange();
  }

  async openWorkspace(path: string): Promise<void> {
    path = path.trim();
    if (!/^(?:[a-zA-Z]:[\\/]|[\\/]{2}[^\\/]+[\\/][^\\/]+)/.test(path)) {
      this.notice = "请输入工作区的绝对路径。";
      this.onChange();
      return;
    }
    this.reset();
    this.workspace = path;
    this.roots = null;
    await this.refreshRoots();
  }

  async refreshRoots(): Promise<void> {
    if (!this.workspace || this.connection.status !== "connected"
      || !this.connection.negotiated.capabilities.includes("list_roots")) {
      this.onChange();
      return;
    }
    const request = {};
    this.listing = request;
    this.notice = "";
    this.onChange();
    try {
      const roots = await list_roots({ params: { workspace: this.workspace } });
      if (request === this.listing) this.roots = roots;
    } catch (error) {
      if (request === this.listing) this.notice = describe(error);
    } finally {
      if (request === this.listing) {
        this.listing = null;
        this.onChange();
      }
    }
  }

  async openTree(id: string): Promise<void> {
    id = id.trim();
    if (!this.workspace || !/^[0-9a-f]{32}$/.test(id) || this.connection.status !== "connected") {
      this.notice = "请先连接 Core、打开工作区并输入 32 位小写十六进制树 ID。";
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
      if (view.tree_id !== tree_id) throw new Error("首屏与当前线程不符。");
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
      this.notice = describe(error);
      this.onChange();
    }
  }

  private async receive(stream: Stream, frame: SubscriptionFrame) {
    if (stream !== this.stream) return;
    const { subscription_id } = frame;
    let awaitingBridge = false;
    try {
      if (frame.kind === "ended") {
        this.recover(stream, frame.error ? describe(frame.error) : "订阅已结束。");
        return;
      }
      if (frame.kind === "boundary") {
        stream.wire = frame;
        if (BigInt(frame.boundary.head_seq) < BigInt(this.root!.head_seq)) {
          throw new Error("订阅树头早于已应用的首屏。");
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
      if (frame.kind === "snapshot") {
        seq = frame.snapshot.snapshot_seq;
        if (!stream.snapshot || seq !== stream.wire.boundary.head_seq || frame.snapshot.tree_id !== this.tree
          || frame.root_view.tree_id !== this.tree || BigInt(frame.root_view.head_seq) < BigInt(seq)) {
          throw new Error("快照与当前订阅不符。");
        }
        stream.snapshot = false;
        this.generation++;
        this.listing = null;
        this.projection = new ThreadProjection(frame.root_view);
        this.onChange();
      } else {
        if (stream.snapshot || frame.tree_id !== this.tree) throw new Error("事件与当前订阅不符。");
        const projection = this.projection!;
        seq = frame.event.seq;
        const offset = BigInt(seq) - BigInt(projection.view.head_seq);
        if (offset > 1n) throw new Error("订阅事件序号不连续。");
        if (offset === 1n) {
          let check: RootView | undefined;
          if (projection.needsView(frame.event)) {
            awaitingBridge = true;
            check = await root_view({ params: { tree_id: this.tree, workspace: this.workspace } });
            awaitingBridge = false;
            if (stream !== this.stream || stream.wire.subscription_id !== subscription_id) return;
          }
          projection.apply(frame.event, check);
          this.onChange(frame.event);
        }
      }
      // Already rendered frames (including the prefix covered by a newer
      // root_view) still need their own acknowledgement on the current wire.
      if (stream !== this.stream || stream.wire.subscription_id !== subscription_id) return;
      awaitingBridge = true;
      await subscribe_applied({ subscription_id, seq });
    } catch (error) {
      if (stream !== this.stream || stream.wire?.subscription_id !== subscription_id) return;
      const code = (error as BridgeError)?.code;
      if (awaitingBridge && (code === "subscription_closed" || code === "transport_error" || code === "not_connected")) {
        // The bridge will send another boundary on reconnect, or end the stream.
        this.following = false;
        this.onChange();
        return;
      }
      this.recover(stream, describe(error));
    }
  }

  private recover(stream: Stream, message: string) {
    if (stream.retry && this.connection.status === "connected") {
      void this.open(this.tree, message);
      return;
    }
    this.reset(this.tree);
    this.notice = message;
    this.onChange();
  }

  private reset(tree = "", recovering = true) {
    this.lastRun = tree && recovering ? this.root?.run_id ?? this.lastRun : "";
    this.generation++;
    if (this.stream?.logical) retire(this.stream.logical);
    this.stream = null;
    this.tree = tree;
    this.listing = null;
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
    this.connection = { status: "closed" };
    this.onChange();
  }
}
