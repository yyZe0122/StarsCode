import { agentMark, agentNames, driverAgent } from "./agent-mark";
import { bindContextMenu, copyItem, type MenuItem } from "./context-menu";
import { t } from "./i18n";
import type { ProjectedRoot } from "./projection";
import { elapsed } from "./reply-activity";
import type { ThreadSession } from "./session";
import { starIcon } from "./star-icons";
import { openTaskHistory } from "./task-history";
import { taskTime } from "./task-history-rows";
import { allExecutions, cancelExecution, execution, taskLabel, taskStatus, thisExecution } from "./task-labels";
import { revealTask, showState, taskBranch } from "./tree";
import { element } from "./turn";
import type { TreeEvent, TreeNode } from "./types";
import type { WorkflowSnapshot } from "./workflow-stream";

type Task = {
  id: string; button: HTMLButtonElement;
  admission?: string; started?: string; ended?: string; role?: string; model?: string; node?: string;
};

const roles = new Map([
  ["general", t("通用", "General")], ["explore", t("探索", "Explore")], ["web", t("网页", "Web")],
]);

// Keep only public identity and timing, never the delegation, child output,
// interaction text or backend reference. A snapshot has no admission clock.
export class TaskActivity {
  private readonly runs = new Map<string, Map<string, Task>>();
  private tree?: TreeNode[];

  constructor(private readonly session: ThreadSession, private readonly showTree: (origin: HTMLElement) => void) {}

  clear() {
    this.runs.clear();
    delete this.tree;
  }

  retain(runs: Set<string>) {
    for (const run of this.runs.keys()) if (!runs.has(run)) this.runs.delete(run);
  }

  rows(run: string) {
    return Array.from(this.runs.get(run)?.values() ?? []);
  }

  // The graph and transcript arrive independently. A retry can reuse the task ID.
  workflow(view?: WorkflowSnapshot) {
    const { root, connection, workspace, selectedTree } = this.session;
    if (!root) return;
    const tasks = this.runs.get(root.run_id);
    if (!tasks) return;
    const names = new Map<string, string>();
    if (view && connection.status === "connected" && view.instance_id === connection.negotiated.instance_id
      && view.workspace === workspace && view.tree_id === selectedTree && view.tree_id === root.tree_id) {
      for (const node of view.nodes.values()) {
        if (!node.task_id || !node.admission_seq || node.run_id !== root.run_id) continue;
        const seq = tasks.get(node.task_id)?.admission ?? root.candidates?.get(node.task_id)?.admission_seq;
        if (seq === node.admission_seq) names.set(node.task_id, node.node_id);
      }
    }
    for (const task of tasks.values()) {
      const name = names.get(task.id);
      if (name === task.node) continue;
      if (name) task.node = name;
      else delete task.node;
      this.render(task, task.button.dataset.state!, root);
    }
  }

  update(root: ProjectedRoot, event?: TreeEvent) {
    const { run_id: run, tree_state: tree } = root;
    if (this.tree === tree && event?.type !== "candidate.switched" && event?.type !== "task.cancel_requested") return false;
    this.tree = tree;
    let changed = false;
    const tasks = this.runs.get(run) ?? new Map<string, Task>();
    const data = event?.payload as { task_id?: string; selection?: { role: string; model: string };
      event?: { type: string; task_id?: string } } | undefined;
    const target = event?.type === "driver.event" ? data?.event?.task_id : data?.task_id;
    for (const node of tree) {
      const id = node.task_id;
      if (!node.parent_task_id || id === root.tree_id) continue;
      const admission = this.session.admission.get(id);
      let task = tasks.get(id);
      if (!task || admission && task.admission && task.admission !== admission
        || target === id && event?.type === "task.admitted" && task.admission !== event.seq) {
        tasks.delete(id);
        task = this.create(run, id);
        tasks.set(id, task);
        changed = true;
      }
      const learned = admission && task.admission !== admission;
      if (learned) {
        task.admission = admission;
        changed = true;
      }
      // A calibration or cancellation can change the reason without changing "waiting".
      const kind = taskStatus(root, id, node.state);
      if (!learned && task.button.dataset.state === node.state && task.button.dataset.status === kind && id !== target) continue;
      if (target === id && event) {
        if (event.type === "task.admitted" && admission === event.seq) task.started = event.at;
        if (data?.event?.type === "task_start") task.started ??= event.at;
        if (event.type === "task.admitted" || data?.event?.type === "task_start") {
          if (data?.selection) {
            task.role = data.selection.role;
            task.model = data.selection.model;
          }
        }
        if (event.type === "candidate.switched") {
          const step = event.candidate?.steps.at(-1);
          if (step?.reason === "selected") task.model = step.model;
          else delete task.model;
        }
        if (data?.event?.type === "task_end" || event.type === "task.state" && ["failed", "cancelled"].includes(node.state)) {
          task.ended = event.at;
        }
      }
      this.render(task, node.state, root, kind);
    }
    if (tasks.size) this.runs.set(run, tasks);
    return changed;
  }

  private render(task: Task, state: string, root: ProjectedRoot, kind = taskStatus(root, task.id, state)) {
    const { id, button, admission, started, ended } = task;
    const driver = root.taskDrivers?.get(id);
    const agent = driver && driverAgent(driver);
    const role = task.role && (roles.get(task.role) ?? task.role);
    const name = taskLabel(root.tree_id, id);
    // A verified switch after a cold open can label the row without changing its action target.
    const displayed = admission ?? root.candidates?.get(id)?.admission_seq;
    const snippet = [displayed && execution + " #" + displayed, task.node, role !== task.node && role,
      agent && agentNames[agent], task.model].filter(Boolean).join(" · ");
    const status = element("span", "", "state");
    showState(status, state, state === "failed" && root.failedBeforeStart?.has(id), true, kind);
    status.append(starIcon(kind === "approval" || kind === "question" ? "question"
      : kind === "completed" ? "check" : kind === "failed" ? "issues"
      : kind === "cancelled" ? "close" : kind === "running" ? "activity" : "clock"));
    const at = ended ?? started;
    const time = at && taskTime(at);
    const duration = started && ended && Date.parse(ended) >= Date.parse(started) ? elapsed(Date.parse(ended) - Date.parse(started)) : "";
    if (time && duration) time.textContent = duration;
    const action = admission ? thisExecution : allExecutions;
    button.title = [action, name, snippet, status.textContent, duration, time && time.title].filter(Boolean).join(" · ");
    button.setAttribute("aria-label", button.title);
    button.dataset.state = state;
    button.dataset.status = kind;
    button.replaceChildren(agent ? agentMark(agent) : starIcon("agent"), element("strong", name),
      element("bdi", snippet, "task-snippet"));
    if (time) button.append(time);
    button.append(status);
  }

  private create(run: string, id: string): Task {
    const { session } = this;
    const { generation, workspace, selectedTree } = session;
    const button = element("button", "", "quiet task-activity");
    button.type = "button";
    button.dataset.visualHint = "";
    button.dataset.anchor = run + "-" + id;
    const task: Task = { id, button };
    const valid = () => button.isConnected && session.generation === generation && session.workspace === workspace
      && session.selectedTree === selectedTree && this.runs.get(run)?.get(id) === task;
    const canRead = () => session.subscribed && !session.deleteBlocked && session.supports("core");
    const history = () => {
      if (!valid() || !canRead()) return;
      this.showTree(button);
      openTaskHistory.get(session)!(button, id, task.admission
        ? { task_id: id, run_id: run, admission_seq: task.admission } : undefined);
    };
    button.onclick = history;
    bindContextMenu(button, () => {
      const { connection } = session;
      const { admission } = task;
      const current = () => valid() && connection === session.connection && admission === task.admission;
      const items: MenuItem[] = [
        { label: admission ? thisExecution : allExecutions,
          disabled: canRead() ? "" : t("当前无法读取任务历史。", "Task history is unavailable."), run: history },
        copyItem(t("复制任务 ID", "Copy task ID"), id),
      ];
      const branch = taskBranch(id);
      if (!branch || session.root?.run_id !== run) return { items, current };
      const reveal = () => { this.showTree(button); revealTask(id); };
      items.push({ label: t("在任务树中查看", "Show in task tree"), run: reveal });
      const cancel = branch.row.querySelector<HTMLButtonElement>(".task-cancel-open");
      const disabled = cancel?.disabled;
      if (cancel) items.push({
        label: cancelExecution, danger: true, separator: true,
        disabled: disabled ? cancel.title : "", run: () => { reveal(); cancel.click(); },
      });
      return { items, current: () => current() && session.root?.run_id === run && session.admission.get(id) === admission
        && branch.row.querySelector(".task-cancel-open") === cancel && disabled === cancel?.disabled };
    });
    return task;
  }
}
