import { t } from "./i18n";
import type { ProjectedRoot } from "./projection";

export const turnStart = t("轮次起始", "Turn start");
export const attemptStart = t("尝试起始", "Attempt start");
export const execution = t("执行", "Execution");
export const allExecutions = t("历次执行", "Execution history");
export const thisExecution = t("本次执行", "This execution");
export const cancelExecution = t("取消本次执行", "Cancel this execution");

// Display only. Keep the full IDs and decimal sequences for actions and lookups.
export function taskLabel(tree: string, task: string, admission?: string) {
  const main = task === tree;
  const name = main ? t("主任务", "Main task") : t("子任务 ", "Subtask ") + task.slice(0, 8) + "…";
  return admission ? name + " · " + (main ? turnStart : execution) + " #" + admission : name;
}

export function taskStatus(root: ProjectedRoot, id: string, state: string) {
  if (["completed", "failed", "cancelled"].includes(state)) return state;
  if (root.state !== "running") return "unknown";
  if (root.cancelRequests?.has(id)) return "cancelling";
  const pending = root.pending.find(item => item.task_id === id);
  if (pending) return pending.kind;
  if (state === "waiting" && root.waitingForChildren?.get(id)?.size) return "children";
  return state;
}

// The current turn replaces the node on readmission. Never count history,
// earlier executions or the main task as additional subtasks.
export function subtaskProgress(root: ProjectedRoot) {
  const children = new Map<string, string>();
  for (const node of root.tree_state) {
    if (node.parent_task_id && node.task_id !== root.tree_id) children.set(node.task_id, node.state);
  }
  const counts = new Map<string, number>();
  let beforeStart = 0;
  for (const [id, state] of children) {
    const status = taskStatus(root, id, state);
    counts.set(status, (counts.get(status) ?? 0) + 1);
    if (state === "failed" && root.failedBeforeStart?.has(id)) beforeStart++;
  }
  const count = (key: string) => counts.get(key) ?? 0;
  const total = children.size, completed = count("completed"), failed = count("failed"), cancelled = count("cancelled");
  const active = total - completed - failed - cancelled - count("unknown");
  const totalLabel = t(`${total} 个子任务`, total === 1 ? "1 subtask" : `${total} subtasks`);
  const activity = t(`已完成 ${completed} · 活动 ${active}`, `${completed} completed · ${active} active`);
  const failure = !failed ? "" : beforeStart === failed ? t(`启动前失败 ${failed}`, `${failed} failed before start`)
    : t(`失败 ${failed}`, `${failed} failed`);
  const summary = [t("本轮 " + totalLabel, totalLabel + " this turn"), activity, failure,
    cancelled && t(`已取消 ${cancelled}`, `${cancelled} cancelled`)].filter(Boolean).join(" · ");
  const breakdown = [
    ["running", "运行中", "running"], ["queued", "排队中", "queued"], ["admitted", "已准入", "admitted"],
    ["children", "等待子任务", "waiting for subtasks"], ["approval", "待审批", "awaiting approval"],
    ["question", "待回答", "awaiting an answer"], ["waiting", "等待中", "waiting"], ["cancelling", "正在取消", "cancelling"],
    ["unknown", "未知", "unknown"],
  ].flatMap(([key, zh, en]) => count(key) ? [t(zh + " " + count(key), count(key) + " " + en)] : []).join(" · ");
  return { total, completed, active, failed, totalLabel, activity, failure, summary, breakdown };
}
