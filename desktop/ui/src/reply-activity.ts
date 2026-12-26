import { readRunStart, type HistoryTurn, type HistoryWindow, type RunFinish, type RunStart } from "./history";
import { closeContextMenu, contextMenuInside } from "./context-menu";
import { t } from "./i18n";
import type { DriverSnapshots } from "./projection";
import type { ThreadSession } from "./session";
import { starIcon } from "./star-icons";
import { subtaskProgress } from "./task-labels";
import { liveToolLabel, toolBadge } from "./tool-activity";
import { toolCallLabel, toolResultNote } from "./tool-call";
import { element, handoffStatus } from "./turn";
import { processSummary } from "./turn-process";
import type { RootHistoryRecord, Sequence, TreeNode, TurnProcessIssue, TurnProcessSummary } from "./types";
import "./reply-activity.css";

export function elapsed(ms: number) {
  const seconds = Math.floor(ms / 1000);
  const pad = (value: number) => String(value).padStart(2, "0");
  const hours = Math.floor(seconds / 3600);
  return (hours ? hours + ":" : "") + pad(Math.floor(seconds / 60) % 60) + ":" + pad(seconds % 60);
}

export function toolTotals({ tool_calls: calls, tool_progress: progress, tool_results: results }: TurnProcessSummary) {
  return t(`工具调用 ${calls} · 进度 ${progress} · 结果 ${results}`,
    `Tool calls ${calls} · Progress ${progress} · Results ${results}`);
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
  readonly row = element("details", "", "reply-activity");
  private readonly heading = element("summary");
  private readonly signal = element("span", "", "activity-signal");
  private readonly tool = starIcon("tool");
  private readonly toolLabel = element("span", t("工具调用 ", "Tool calls "), "visual-label");
  private readonly totals = element("span");
  private readonly breakdown = element("div", "", "activity-breakdown");
  private readonly planCount = element("span", "", "plan-count");
  private readonly planList = element("ol", "", "activity-plan");
  private plan: DriverSnapshots["plan"];
  private readonly badge = toolBadge(this.row, () => {
    const issue = this.summary.issues.find(issue => issue.kind === "failed");
    if (issue) this.locate!(issue);
    return true;
  });
  private summary = processSummary(undefined, [], false);
  private locate: ((issue: TurnProcessIssue) => void) | undefined;
  private tree?: TreeNode[];
  private taskLabel = "";
  private readonly label = element("span");
  private readonly preview = element("span", "", "message-preview");
  private readonly clock = element("span");
  private interval?: number;
  private turn?: Turn;
  private phase = "";
  private phaseKind = "working";
  private readonly durations = new WeakMap<RunFinish, string>();

  constructor(private readonly session: ThreadSession, transcript: HTMLElement, private readonly resize: (change: () => void) => void,
    inspect: (run: string, trigger: HTMLElement) => void) {
    this.row.hidden = true;
    this.label.setAttribute("role", "status");
    this.signal.setAttribute("aria-hidden", "true");
    this.planList.setAttribute("aria-label", t("模型计划", "Model plan"));
    this.planList.tabIndex = 0;
    this.planCount.hidden = this.planList.hidden = true;
    this.preview.hidden = true;
    this.preview.setAttribute("aria-live", "off");
    this.clock.setAttribute("role", "timer");
    this.clock.setAttribute("aria-live", "off");
    const summary = this.heading;
    summary.dataset.visualHint = "";
    const badge = this.badge;
    summary.append(this.signal, this.label, this.preview, this.planCount, badge.count, badge.failures, this.clock, starIcon("chevron"));
    const details = element("button", t("轮次详情", "Turn details"), "quiet");
    details.type = "button";
    details.onclick = () => inspect(this.turn!.run_id, details);
    this.breakdown.append(element("strong", t("执行记录", "Execution")), this.totals, details);
    this.row.append(summary, this.breakdown, this.planList);
    transcript.after(this.row);
  }

  active(run: string) {
    return !this.row.hidden && this.turn?.run_id === run;
  }

  // Count the fixed-head prefix once, whether its rows are loaded or not.
  // Only the subscribed suffix contributes incremental counts.
  setPrefix(prefix?: TurnProcessSummary, locate?: (issue: TurnProcessIssue) => void) {
    this.summary = processSummary(prefix, [], false);
    this.locate = locate;
    this.updateBadge();
  }

  appendTool(row: RootHistoryRecord) {
    this.summary = processSummary(this.summary, [row], false);
    this.updateBadge();
  }

  private updateBadge() {
    const { issues, tool_calls: calls } = this.summary;
    this.row.classList.toggle("has-warning", !!issues.length);
    this.badge.update(calls, issues.find(issue => issue.kind === "failed")?.count ?? 0);
    if (!this.badge.count.hidden) this.badge.count.replaceChildren(this.tool, this.toolLabel, String(calls));
    this.totals.textContent = toolTotals(this.summary);
    this.updateTitle();
  }

  private updateTitle() {
    const { tool_calls, tool_progress, tool_results } = this.summary;
    const tools = tool_calls || tool_progress || tool_results;
    this.heading.title = [this.label.textContent, tools && this.totals.textContent].filter(Boolean).join("\n");
  }

  // A driver plan is a replaceable snapshot, never evidence of execution.
  private showPlan(plan?: DriverSnapshots["plan"]) {
    if (plan === this.plan) return;
    this.plan = plan;
    const steps = plan?.entries ?? [];
    this.planCount.hidden = this.planList.hidden = !steps.length;
    this.planCount.textContent = steps.length ? t("模型计划 ", "Model plan ") + steps.length : "";
    const labels = { pending: t("待办", "Pending"), in_progress: t("进行中", "In progress"), completed: t("已完成", "Completed") };
    this.planList.replaceChildren(...steps.map(({ content, status }) => {
      const step = element("li");
      step.dataset.step = status;
      step.append(element("span", labels[status]), element("bdi", content));
      return step;
    }));
  }

  clear() {
    this.hide();
    delete this.turn;
    delete this.tree;
    this.taskLabel = "";
    this.phase = "";
    this.phaseKind = "working";
  }

  private hide() {
    if (this.row.hidden) return;
    if (contextMenuInside(this.row)) closeContextMenu();
    window.clearInterval(this.interval);
    delete this.interval;
    this.resize(() => {
      this.setPrefix();
      this.row.hidden = true;
      this.row.open = false;
    });
    this.label.textContent = this.clock.textContent = "";
    this.preview.hidden = true;
    this.preview.textContent = "";
    this.showPlan();
    delete this.row.dataset.phase;
    this.heading.title = "";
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
    this.phaseKind = row.type === "tool_start" || row.type === "tool_progress" ? "tool" : row.type;
    this.phase = row.type === "delta" ? t("正在回复", "Replying")
      : row.type === "thinking" ? t("思考中", "Thinking")
      : row.type === "tool_start" || row.type === "tool_progress" || row.type === "tool_end"
        ? [toolCallLabel(row.tool_call_seq), row.type === "tool_end" ? t("结果", "Result")
          : row.type === "tool_progress" ? t("进度", "Progress") : t("执行中", "Running"), liveToolLabel(row.tool),
          toolResultNote(row.type, row.tool, row.text)].filter(Boolean).join(" · ")
      : "";
  }

  // A page may arrive after a newer event. Only the exact current head can
  // refine the phase, but the original admission remains useful for timing.
  page(turn: HistoryTurn) {
    if (!this.turn || this.turn.run_id !== turn.run_id) return;
    this.accept(turn.start);
    const head = this.session.root!.head_seq;
    for (const item of [turn.body?.at(-1), turn.processItems?.at(-1)]) {
      if (item?.last_seq !== head || item.type === "candidate" || item.type === "steer.applied" || item.type === "model_fallback") continue;
      this.accept({ run_id: turn.run_id, seq: head, at: item.at, type: item.type,
        ...(item.tool && { tool: item.tool }), ...(item.tool_call_seq && { tool_call_seq: item.tool_call_seq }) });
    }
  }

  update(history: HistoryWindow, record?: RootHistoryRecord, event?: string) {
    const { root, selectedTree, workspace, caughtUp, deleteBlocked } = this.session;
    if (!root || workspace !== history.base.workspace || selectedTree !== history.base.tree_id
      || root.tree_id !== selectedTree) return this.clear();
    if (root.run_id !== this.turn?.run_id || root.start_seq !== this.turn.seq) {
      this.clear();
      this.turn = { run_id: root.run_id, seq: root.start_seq };
    }
    if (record) this.accept(record);
    if (root.pending.length || event === "interaction.answered" || event === "handoff.applied") this.phase = "";
    if (!caughtUp || deleteBlocked || root.state !== "running" || history.base.run_id || history.newer) return this.hide();

    const plan = root.snapshots?.get(root.tree_id)?.plan;
    if (this.row.open && this.plan !== plan) this.resize(() => this.showPlan(plan));
    else this.showPlan(plan);
    if (this.tree !== root.tree_state) {
      this.tree = root.tree_state;
      const { total, active, completed, failure } = subtaskProgress(root);
      this.taskLabel = total ? [
        t(`已完成 ${completed}/${total}`, `${completed}/${total} completed`),
        completed !== total && t(`活动 ${active}`, `${active} active`),
        failure,
      ].filter(Boolean).join(" · ") : "";
    }
    const preview = root.messagePreview ?? "";
    if (this.preview.textContent !== preview) {
      this.preview.textContent = preview;
      this.preview.hidden = !preview;
    }
    const cancelling = root.cancelRequests?.has(root.tree_id);
    const phase = cancelling ? "cancelling" : root.pending.length ? "waiting"
      : root.handoff_state === "pending" ? "handoff" : preview ? "preview" : this.phase ? this.phaseKind : "working";
    if (this.row.dataset.phase !== phase) this.row.dataset.phase = phase;
    const label = cancelling ? t("正在取消", "Cancelling")
      : root.pending.length ? t("待处理", "Pending")
      : root.handoff_state === "pending" ? handoffStatus.pending
      : preview ? t("临时预览", "Preview")
      : this.phase || t("执行中", "Working");
    const unit = this.taskLabel && t(" · 子任务 · ", " · Subtasks · ");
    if (this.label.textContent !== label + unit + this.taskLabel) {
      this.label.textContent = label;
      if (this.taskLabel) this.label.append(element("span", unit, "visual-label"), starIcon("workflow"), this.taskLabel);
      this.updateTitle();
    }
    if (!this.row.hidden) return;
    this.turn.observed ??= Date.now();
    this.tick();
    this.resize(() => { this.row.hidden = false; });
    const id = this.interval = window.setInterval(() => {
      if (this.interval === id) this.tick();
    }, 1000);
    return this.turn.started === undefined && !this.turn.checked;
  }

  // Never request input or media merely to time a turn if its page failed.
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
    const source = turn?.run_id === end.run_id && turn.started !== undefined ? turn : start;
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
