import { readRunStart, type HistoryWindow, type RunFinish, type RunStart } from "./history";
import { t } from "./i18n";
import type { ThreadSession } from "./session";
import { starIcon } from "./star-icons";
import { showState } from "./tree";
import { element } from "./turn";
import type { RootHistoryRecord, Sequence, TreeNode } from "./types";
import "./reply-activity.css";

function elapsed(ms: number) {
  const seconds = Math.floor(ms / 1000);
  const pad = (value: number) => String(value).padStart(2, "0");
  const hours = Math.floor(seconds / 3600);
  return (hours ? hours + ":" : "") + pad(Math.floor(seconds / 60) % 60) + ":" + pad(seconds % 60);
}

type Turn = {
  run_id: string;
  seq: Sequence;
  started?: number;
  observed?: number;
  checked?: boolean;
};

// One row outside the rebuilt transcript. Only the label is a live region.
export class ReplyActivity {
  private readonly row = element("details", "", "reply-activity");
  private readonly taskList = element("ul");
  private readonly events = element("div");
  private readonly run = element("code");
  private readonly locations = new Map<HTMLElement, Comment>();
  private tree?: TreeNode[];
  private taskLabel = "";
  private readonly label = element("span");
  private readonly clock = element("span");
  private interval?: number;
  private turn?: Turn;
  private phase = "";
  private readonly durations = new WeakMap<RunFinish, string>();

  constructor(private readonly session: ThreadSession, private readonly transcript: HTMLElement, private readonly resize: (change: () => void) => void) {
    this.row.hidden = true;
    this.label.setAttribute("role", "status");
    this.clock.setAttribute("role", "timer");
    this.clock.setAttribute("aria-live", "off");
    const summary = element("summary");
    summary.append(this.label, this.clock, starIcon("chevron"));
    this.run.tabIndex = 0;
    this.row.append(summary, this.run, this.taskList, this.events);
    transcript.after(this.row);
  }

  // Keep a slot for each live disclosure. When the turn ends or goes
  // offline, put the original nodes back in chronological order.
  append(run: string, fold: HTMLElement) {
    if (this.row.hidden || run !== this.turn?.run_id) return this.transcript.append(fold);
    const slot = document.createComment("activity");
    this.locations.set(fold, slot);
    this.transcript.append(slot);
    this.events.append(fold);
    if (fold.classList.contains("tool-warning")) this.row.classList.add("has-warning");
  }

  resetEvents() {
    this.events.replaceChildren();
    this.locations.clear();
    this.row.classList.remove("has-warning");
  }

  clear() {
    this.hide();
    delete this.turn;
    delete this.tree;
    this.taskList.replaceChildren();
    this.taskLabel = "";
    this.run.textContent = "";
    this.phase = "";
  }

  private hide() {
    if (this.row.hidden) return;
    window.clearInterval(this.interval);
    delete this.interval;
    this.resize(() => {
      for (const [fold, slot] of this.locations) slot.replaceWith(fold);
      this.resetEvents();
      this.row.hidden = true;
      this.row.open = false;
    });
    this.label.textContent = this.clock.textContent = "";
  }

  private tick() {
    const { started, observed } = this.turn!;
    const now = Date.now();
    this.clock.textContent = started !== undefined && now >= started ? elapsed(now - started)
      : t("已观察 ", "Observed ") + elapsed(Math.max(0, now - observed!));
  }

  private accept(row: RootHistoryRecord) {
    const turn = this.turn!;
    if (row.run_id !== turn.run_id) return;
    if (row.type === "run.started" && row.seq === turn.seq) {
      const at = Date.parse(row.at);
      if (Number.isFinite(at) && turn.started === undefined) {
        turn.started = at;
        if (!this.row.hidden) this.tick();
      }
    }
    if (row.type === "run.finished") this.duration(row);
    if (row.seq !== this.session.root!.head_seq) return;
    this.phase = row.type === "delta" ? t("正在回复", "Replying")
      : row.type === "thinking" ? t("思考中", "Thinking")
      : row.type === "tool_start" || row.type === "tool_progress"
        ? [t("工具执行中", "Running tool"), row.tool].filter(Boolean).join(" · ") : "";
  }

  // A page may arrive after a newer event. Only the exact current head can
  // refine the phase, but the original admission remains useful for timing.
  page(records: RootHistoryRecord[]) {
    if (!this.turn) return;
    for (const row of records) this.accept(row);
  }

  update(history: HistoryWindow, record?: RootHistoryRecord, event?: string) {
    const { root, selectedTree, workspace, caughtUp, deleteBlocked } = this.session;
    if (!root || workspace !== history.base.workspace || selectedTree !== history.base.tree_id
      || root.tree_id !== selectedTree) return this.clear();
    if (root.run_id !== this.turn?.run_id || root.start_seq !== this.turn.seq) {
      this.clear();
      this.turn = { run_id: root.run_id, seq: root.start_seq };
      this.run.textContent = t("轮次 ", "Turn ") + root.run_id;
    }
    if (record) this.accept(record);
    if (root.pending.length || event === "interaction.answered" || event === "handoff.applied") this.phase = "";
    if (!caughtUp || deleteBlocked || root.state !== "running" || history.base.run_id || history.newer) return this.hide();

    if (this.tree !== root.tree_state) {
      this.tree = root.tree_state;
      const children = new Map(root.tree_state.filter(task => task.task_id !== root.tree_id && task.parent_task_id)
        .map(task => [task.task_id, task.state]));
      const active = [...children.values()].filter(state => ["admitted", "running", "waiting", "queued"].includes(state)).length;
      this.taskLabel = children.size ? t(`子任务 · 活动 ${active}/${children.size}`, `Subtasks · ${active}/${children.size} active`) : "";
      this.resize(() => this.taskList.replaceChildren(...Array.from(children, ([id, state]) => {
        const item = element("li");
        const value = element("span", "", "state");
        showState(value, state);
        item.append(element("code", id), value);
        return item;
      })));
    }
    const label = root.cancelRequests?.has(root.tree_id) ? t("正在取消", "Cancelling")
      : root.pending.length ? t("等待你处理", "Waiting for you")
      : root.handoff_state === "pending" ? t("交接中", "Handing off")
      : this.phase || t("执行中", "Working");
    const text = [label, this.taskLabel].filter(Boolean).join(" · ");
    if (this.label.textContent !== text) this.label.textContent = text;
    if (!this.row.hidden) return;
    this.turn.observed ??= Date.now();
    this.tick();
    this.resize(() => { this.row.hidden = false; });
    const id = this.interval = window.setInterval(() => {
      if (this.interval === id) this.tick();
    }, 1000);
    return this.turn.started === undefined && !this.turn.checked;
  }

  // Share the output's single history slot. Never request input or media
  // merely to time an already-running turn that predates the first page.
  recover(history: HistoryWindow, finished: (run: string) => void) {
    const turn = this.turn;
    if (!turn || this.row.hidden || turn.started !== undefined || turn.checked) return;
    turn.checked = true;
    const { connection, generation } = this.session;
    return readRunStart(history.base, turn, false).then(row => {
      const { root, workspace, selectedTree } = this.session;
      if (this.turn !== turn || this.session.generation !== generation || this.session.connection !== connection
        || !this.session.caughtUp || this.session.deleteBlocked || workspace !== history.base.workspace
        || selectedTree !== history.base.tree_id || root?.tree_id !== selectedTree
        || root.run_id !== turn.run_id || root.start_seq !== turn.seq) return;
      this.accept(row);
      if (root.state !== "running") finished(turn.run_id);
    }, () => { /* Keep the explicitly labelled observation time. */ });
  }

  // Cache a verified duration on the finish record, so tail trimming or
  // another admission before the next paint cannot erase it.
  duration(end: RunFinish, start?: RunStart) {
    const known = this.durations.get(end);
    if (known) return known;
    const turn = this.turn;
    const source = turn?.run_id === end.run_id ? turn : start;
    if (!source || source.run_id !== end.run_id || BigInt(source.seq) >= BigInt(end.seq)) return;
    const from = "at" in source ? Date.parse(source.at) : source.started;
    if (from === undefined) return;
    const ms = Date.parse(end.at) - from;
    if (!Number.isFinite(ms) || ms < 0) return;
    const time = elapsed(ms);
    const label = t(`用时 ${time}`, `${time} elapsed`);
    this.durations.set(end, label);
    return label;
  }
}
