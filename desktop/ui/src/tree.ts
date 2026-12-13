import type { RootView, TreeNode } from "./types";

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
const branches = new Map<string, ReturnType<typeof addTask>>();

function addTask(node: TreeNode) {
  const item = document.createElement("li");
  const row = document.createElement("div");
  const toggle = document.createElement("button");
  const id = document.createElement("code");
  const state = document.createElement("span");
  const children = document.createElement("ul");

  row.className = "task";
  id.textContent = node.task_id;
  state.className = "state";
  toggle.className = "quiet";
  toggle.setAttribute("aria-label", `任务 ${node.task_id} 的子任务`);
  toggle.setAttribute("aria-expanded", "true");
  toggle.onclick = () => {
    children.hidden = !children.hidden;
    toggle.setAttribute("aria-expanded", String(!children.hidden));
  };
  row.append(toggle, id, state);
  item.append(row, children);
  return { item, children, state };
}

export function renderTree(root: RootView, previous: RootView | null) {
  if (root.run_id !== previous?.run_id || root.tree_id !== previous.tree_id) {
    branches.clear();
    tasks.replaceChildren();
  }
  if (root.tree_state === previous?.tree_state) return;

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
  }

  taskCount.textContent = String(branches.size);
}
