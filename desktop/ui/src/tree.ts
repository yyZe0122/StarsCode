import { t } from "./i18n";
import { driverAgent, showAgent, type Agent } from "./agent-mark";
import { candidateNotice } from "./candidate-notice";
import { bindContextMenu, type MenuItem } from "./context-menu";
import { failureCapsule } from "./failure";
import type { DriverSnapshots, ProjectedRoot } from "./projection";
import { starIcon } from "./star-icons";
import { allExecutions, cancelExecution, execution, subtaskProgress, taskLabel, taskStatus, thisExecution } from "./task-labels";
import { element } from "./turn";
import type { TreeNode } from "./types";

const states: Record<string, string> = {
  admitted: t("已准入", "Admitted"),
  queued: t("排队中", "Queued"),
  running: t("运行中", "Running"),
  waiting: t("等待中", "Waiting"),
  children: t("等待子任务", "Waiting for subtasks"),
  approval: t("待审批", "Pending approval"),
  question: t("待回答", "Pending answer"),
  cancelling: t("正在取消", "Cancelling"),
  unknown: t("未知", "Unknown"),
  completed: t("已完成", "Completed"),
  failed: t("失败", "Failed"),
  cancelled: t("已取消", "Cancelled"),
};

export function showState(target: HTMLElement, state: string, failedBeforeStart = false, compact = false, status = state) {
  const label = failedBeforeStart ? t("启动前失败", "Failed before start") : states[status] ?? status;
  if (target.dataset.state === state && target.textContent === label) return;
  target.dataset.state = state;
  if (compact && state === "completed") target.replaceChildren(element("span", label, "visual-label"));
  else target.textContent = label;
}

const tasks = document.querySelector("#tasks")!;
const summary = document.getElementById("subtask-summary")!;
const taskCount = document.querySelector("#task-count")!;
const taskActive = document.querySelector("#task-active")!;
const taskFailed = document.getElementById("task-failed")!;
const taskTotal = document.getElementById("task-total")!;
const branches = new Map<string, ReturnType<typeof addTask>>();

export function taskBranch(id: string) {
  return branches.get(id);
}

export function revealTask(id: string) {
  const branch = branches.get(id)!;
  for (let list = branch.item.closest("ul"); list && list !== tasks; list = list.parentElement!.closest("ul")) {
    list.hidden = false;
    list.parentElement!.querySelector(":scope > .task > .branch")!.setAttribute("aria-expanded", "true");
  }
  branch.state.focus({ preventScroll: true });
  branch.row.scrollIntoView({ block: "nearest" });
}

function renderSnapshots(panel: HTMLDetailsElement, snapshots?: DriverSnapshots) {
  const { context_usage: usage, plan, commands, notification } = snapshots ?? {};
  const lines: HTMLElement[] = [];
  if (usage) {
    lines.push(element("p", t("上下文", "Context") + " · " + usage.used_tokens + " / " + usage.window_tokens + " tokens"));
  }
  if (notification) lines.push(element("p", t("最新通知", "Latest notice") + " · " + notification.level + "\n" + notification.message));
  if (plan?.entries.length) {
    const status = { pending: t("待办", "Pending"), in_progress: t("进行中", "In progress"), completed: t("已完成", "Completed") };
    const list = element("ol", "", "model-plan");
    for (const entry of plan.entries) {
      const item = element("li");
      item.dataset.step = entry.status;
      item.append(element("span", status[entry.status]), element("bdi", [entry.priority, entry.content].filter(Boolean).join(" · ")));
      list.append(item);
    }
    lines.push(element("strong", t("模型计划 · 由模型标记", "Plan · Reported by the model")), list);
  }
  if (commands?.commands.length) {
    lines.push(element("strong", t("程序命令（仅展示）", "Program commands (display only)")),
      ...commands.commands.map(c => element("p", [c.name, c.description, c.input_hint].filter(Boolean).join(" · "))));
  }
  panel.hidden = !lines.length;
  panel.lastElementChild!.replaceChildren(...lines);
}

function addTask(node: TreeNode, tree: string) {
  const item = document.createElement("li");
  const row = document.createElement("div");
  const toggle = document.createElement("button");
  const identity = document.createElement("details");
  const label = document.createElement("summary");
  const agent = document.createElement("span");
  const id = document.createElement("code");
  const actions = document.createElement("div");
  const state = document.createElement("span");
  const history = document.createElement("button");
  const children = document.createElement("ul");

  row.className = "task";
  const name = taskLabel(tree, node.task_id);
  const executionNumber = element("span", "", "task-execution");
  label.append(starIcon("agent"), element("strong", name), agent, executionNumber);
  label.dataset.visualHint = "";
  id.textContent = node.task_id;
  id.tabIndex = 0;
  identity.append(label, id);
  state.className = "state";
  state.tabIndex = -1;
  toggle.className = "quiet branch";
  toggle.setAttribute("aria-label", t(`展开或收起${name}的子任务`, `Toggle subtasks of ${name}`));
  toggle.setAttribute("aria-expanded", "true");
  toggle.onclick = () => {
    children.hidden = !children.hidden;
    children.classList.toggle("revealed", !children.hidden);
    toggle.setAttribute("aria-expanded", String(!children.hidden));
  };
  actions.className = "task-actions";
  if (node.parent_task_id) actions.dataset.taskId = node.task_id;
  history.className = "quiet task-history-open";
  history.dataset.taskId = node.task_id;
  history.title = name;
  actions.append(history);
  bindContextMenu(row, () => {
    const admission = history.dataset.admission;
    const cancel = actions.querySelector<HTMLButtonElement>(".task-cancel-open");
    const disabled = cancel?.disabled;
    const items: MenuItem[] = [
      { label: history.textContent!, run: () => history.click(),
        disabled: tasks.classList.contains("history-enabled") ? "" : t("当前无法读取任务历史。", "Task history is unavailable.") },
      { label: t("复制任务 ID", "Copy task ID"), run: async () => {
        try {
          await navigator.clipboard.writeText(node.task_id);
        } catch {
          if (!row.isConnected) return;
          identity.open = true;
          id.focus();
          window.getSelection()?.selectAllChildren(id);
        }
      } },
    ];
    if (node.parent_task_id && cancel) items.push({
      label: cancelExecution, separator: true, danger: true,
      disabled: cancel.disabled ? cancel.title : "", run: () => cancel.click(),
    });
    const enabled = tasks.classList.contains("history-enabled");
    return { items, current: () => history.dataset.admission === admission && tasks.classList.contains("history-enabled") === enabled
      && actions.querySelector(".task-cancel-open") === cancel && cancel?.disabled === disabled };
  });
  const snapshots = element("details", "", "driver-snapshots");
  snapshots.hidden = true;
  snapshots.append(element("summary", t("程序动态", "Agent updates")), element("div"));
  row.append(toggle, identity, state, actions, snapshots);
  item.append(row, children);
  return { item, row, children, state, label, history, agent, executionNumber, snapshots };
}

export function renderTree(root: ProjectedRoot | null, previous: ProjectedRoot | null,
  admissions?: ReadonlyMap<string, string>, currentAgent?: Agent) {
  if (!root || root.run_id !== previous?.run_id || root.tree_id !== previous.tree_id) {
    if (tasks.contains(document.activeElement)) document.getElementById("inspector")!.focus({ preventScroll: true });
    branches.clear();
    tasks.replaceChildren();
    if (!root) {
      summary.hidden = true;
      summary.title = "";
      summary.removeAttribute("aria-label");
      taskTotal.title = "";
      taskTotal.textContent = taskCount.textContent = taskActive.textContent = taskFailed.textContent = "";
      return;
    }
  }
  if (root.tree_state === previous?.tree_state && root.pending === previous?.pending && root.candidates === previous?.candidates
    && root.state === previous?.state && root.cancelRequests === previous?.cancelRequests && root.waitingForChildren === previous?.waitingForChildren
    && root.snapshots === previous?.snapshots
    && root.taskDrivers === previous?.taskDrivers && root.taskFailures === previous?.taskFailures
    && branches.get(root.tree_id)?.agent.dataset.agent === currentAgent) return;

  for (const node of root.tree_state) {
    let branch = branches.get(node.task_id);
    if (!branch) {
      branch = addTask(node, root.tree_id);
      branches.set(node.task_id, branch);
      const parent = node.parent_task_id ? branches.get(node.parent_task_id)!.children : tasks;
      parent.append(branch.item);
    }
    const early = node.state === "failed" && root.failedBeforeStart?.has(node.task_id) === true;
    const child = !!node.parent_task_id;
    const status = taskStatus(root, node.task_id, node.state);
    if (branch.row.dataset.status !== status) branch.row.dataset.status = status;
    showState(branch.state, node.state, early, child, status);
    const notice = root.candidates?.get(node.task_id);
    const admission = child ? admissions?.get(node.task_id) : undefined;
    const displayed = child ? admission ?? notice?.admission_seq : undefined;
    const name = taskLabel(root.tree_id, node.task_id, displayed);
    branch.label.title = [name, branch.state.textContent, t("查看完整任务 ID", "Show full task ID")].join(" · ");
    branch.label.setAttribute("aria-description", branch.state.textContent!);
    branch.state.title = name + " · " + branch.state.textContent;
    branch.state.setAttribute("aria-label", branch.state.title);
    const driver = root.taskDrivers?.get(node.task_id);
    showAgent(branch.agent, !child ? currentAgent : driver ? driverAgent(driver) : undefined);
    if (!branch.agent.hidden) {
      const actor = child ? t("子代理", "Subagent") : t("主 Agent", "Lead agent");
      branch.agent.title = actor + " · " + branch.agent.textContent;
      branch.agent.setAttribute("aria-label", branch.agent.title);
    }
    if (child) {
      branch.history.dataset.admission = admission ?? "";
      const seq = displayed ? execution + " #" + displayed : "";
      if (branch.executionNumber.textContent !== seq) branch.executionNumber.textContent = seq;
    }
    const action = !child ? t("历轮记录", "Turn history") : admission ? thisExecution : allExecutions;
    if (branch.history.textContent !== action || branch.history.title !== name) {
      branch.history.title = name;
      branch.history.textContent = action;
      branch.history.setAttribute("aria-label", branch.history.title + " · " + action);
    }
    const snapshots = root.snapshots?.get(node.task_id);
    if (snapshots !== previous?.snapshots?.get(node.task_id)) renderSnapshots(branch.snapshots, snapshots);
    const failure = root.taskFailures?.get(node.task_id);
    if (failure !== previous?.taskFailures?.get(node.task_id)) {
      branch.row.querySelector(".failure-capsule")?.remove();
      if (failure && node.state === "failed") branch.row.append(failureCapsule(failure));
    }
    if (notice !== previous?.candidates?.get(node.task_id)) {
      branch.row.querySelector(".candidate-notice")?.remove();
      if (notice) branch.row.append(candidateNotice(notice));
    }
  }

  const { total, completed, failed, totalLabel, activity, failure, summary: progress, breakdown } = subtaskProgress(root);
  if (!total && document.activeElement === summary) document.getElementById("output-scroll")!.focus({ preventScroll: true });
  summary.hidden = !total;
  summary.dataset.visualHint = "";
  summary.classList.toggle("all-completed", !!total && completed === total);
  taskCount.textContent = totalLabel;
  taskActive.textContent = activity;
  if (taskFailed.textContent !== failure) taskFailed.textContent = failure;
  const open = failed ? t("定位首个失败子任务", "Go to first failed subtask") : t("打开任务树", "Open task tree");
  taskTotal.textContent = total ? " · " + progress : "";
  taskTotal.title = total ? [progress, breakdown].filter(Boolean).join(" · ") : "";
  summary.title = total ? open + " · " + taskTotal.title : "";
  summary.setAttribute("aria-label", summary.title);
  summary.classList.toggle("has-failures", !!failed);
}
