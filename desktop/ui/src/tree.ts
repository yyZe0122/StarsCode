import { candidateNotice } from "./candidate-notice";
import { shortId } from "./navigation";
import type { ProjectedRoot } from "./projection";
import type { TreeNode } from "./types";

const states: Record<string, string> = {
  admitted: "已准入",
  queued: "排队中",
  running: "运行中",
  waiting: "等待中",
  completed: "已完成",
  failed: "失败",
  cancelled: "已取消",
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
  label.textContent = (node.parent_task_id ? "子任务 " : "根任务 ") + shortId(node.task_id);
  label.title = "查看完整任务 ID";
  id.textContent = node.task_id;
  id.tabIndex = 0;
  identity.append(label, id);
  state.className = "state";
  toggle.className = "quiet branch";
  toggle.setAttribute("aria-label", `任务 ${node.task_id} 的子任务`);
  toggle.setAttribute("aria-expanded", "true");
  toggle.onclick = () => {
    children.hidden = !children.hidden;
    toggle.setAttribute("aria-expanded", String(!children.hidden));
  };
  actions.className = "task-actions";
  if (node.parent_task_id) actions.dataset.taskId = node.task_id;
  history.className = "quiet task-history-open";
  history.textContent = node.parent_task_id ? "历次调用" : "历轮记录";
  history.dataset.taskId = node.task_id;
  history.setAttribute("aria-label", `查看任务 ${node.task_id} 的${history.textContent}`);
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
