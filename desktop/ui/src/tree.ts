import { t } from "./i18n";
import { candidateNotice } from "./candidate-notice";
import { shortId } from "./navigation";
import type { ProjectedRoot } from "./projection";
import type { TreeNode } from "./types";

const states: Record<string, string> = {
  admitted: t("已准入", "Admitted"),
  queued: t("排队中", "Queued"),
  running: t("运行中", "Running"),
  waiting: t("等待中", "Waiting"),
  completed: t("已完成", "Completed"),
  failed: t("失败", "Failed"),
  cancelled: t("已取消", "Cancelled"),
};

export function showState(element: HTMLElement, state: string) {
  if (element.dataset.state === state) return;
  element.dataset.state = state;
  element.textContent = states[state] ?? state;
}

const tasks = document.querySelector("#tasks")!;
const taskCount = document.querySelector("#task-count")!;
const taskTotal = document.querySelector("#task-total")!;
const branches = new Map<string, ReturnType<typeof addTask>>();

function addTask(node: TreeNode) {
  const item = document.createElement("li");
  const row = document.createElement("div");
  const toggle = document.createElement("button");
  const identity = document.createElement("details");
  const label = document.createElement("summary");
  const id = document.createElement("code");
  const actions = document.createElement("div");
  const state = document.createElement("span");
  const history = document.createElement("button");
  const children = document.createElement("ul");

  row.className = "task";
  label.textContent = (node.parent_task_id ? t("子任务 ", "Subtask ") : t("根任务 ", "Root task ")) + shortId(node.task_id);
  label.title = t("查看完整任务 ID", "Show full task ID");
  id.textContent = node.task_id;
  id.tabIndex = 0;
  identity.append(label, id);
  state.className = "state";
  toggle.className = "quiet branch";
  toggle.setAttribute("aria-label", t(`任务 ${node.task_id} 的子任务`, `Subtasks of task ${node.task_id}`));
  toggle.setAttribute("aria-expanded", "true");
  toggle.onclick = () => {
    children.hidden = !children.hidden;
    toggle.setAttribute("aria-expanded", String(!children.hidden));
  };
  actions.className = "task-actions";
  if (node.parent_task_id) actions.dataset.taskId = node.task_id;
  history.className = "quiet task-history-open";
  history.textContent = node.parent_task_id ? t("历次调用", "Call history") : t("历轮记录", "Turn history");
  history.dataset.taskId = node.task_id;
  history.setAttribute("aria-label", t(`查看任务 ${node.task_id} 的${history.textContent}`,
    `${history.textContent} for task ${node.task_id}`));
  actions.append(history);
  row.append(toggle, state, identity, actions);
  item.append(row, children);
  return { item, row, children, state };
}

export function renderTree(root: ProjectedRoot | null, previous: ProjectedRoot | null) {
  if (!root || root.run_id !== previous?.run_id || root.tree_id !== previous.tree_id) {
    if (tasks.contains(document.activeElement)) document.getElementById("inspector")!.focus({ preventScroll: true });
    branches.clear();
    tasks.replaceChildren();
    if (!root) return;
  }
  if (root.tree_state === previous?.tree_state && root.candidates === previous?.candidates) return;

  // Within a run, Core admits parents before children and keeps their edges fixed.
  for (const node of root.tree_state) {
    let branch = branches.get(node.task_id);
    if (!branch) {
      branch = addTask(node);
      branches.set(node.task_id, branch);
      const parent = node.parent_task_id ? branches.get(node.parent_task_id)!.children : tasks;
      parent.append(branch.item);
    }
    showState(branch.state, node.state);
    const notice = root.candidates?.get(node.task_id);
    if (notice !== previous?.candidates?.get(node.task_id)) {
      branch.row.querySelector(".candidate-notice")?.remove();
      if (notice) branch.row.append(candidateNotice(notice));
    }
  }

  taskCount.textContent = taskTotal.textContent = String(branches.size);
}
