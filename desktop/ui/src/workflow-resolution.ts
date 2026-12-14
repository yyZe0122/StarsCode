import { element } from "./turn";
import type { WorkflowResolveRunParams } from "./types";
import type { WorkflowSnapshot } from "./workflow-stream";

type Resolution = Pick<WorkflowResolveRunParams, "state" | "confirmed" | "terminate">;

function checkbox(body: HTMLElement, text: string) {
  const label = element("label", "", "control-check");
  const box = element("input");
  box.type = "checkbox";
  box.autocomplete = "off";
  label.append(box, element("span", text));
  body.append(label);
  return box;
}

export function resolutionEditor(view: WorkflowSnapshot) {
  const body = element("div");
  body.append(element("h3", "裁决失租轮次"),
    element("p", "请先核对原轮对文件、命令和外部服务的影响。裁决不能证明进程已回收，也不会补记成功或自动续跑。", "control-warning"));
  const running = element("ul");
  const results = element("ul");
  for (const node of view.nodes.values()) {
    if (node.status === "running" || node.status === "waiting") {
      const status = node.status === "waiting" ? "待审批 #" + node.interaction_id : "执行中";
      const row = element("li", `${node.node_id} · ${status} · 准入 #${node.admission_seq}`);
      row.append(element("code", node.task_id));
      running.append(row);
    }
    if (node.valid && (node.status !== "running" || node.outputs?.length)) {
      const result = node.status === "approved" ? "已放行" : "有效结果 · 尝试 #" + (node.output_attempt_no ?? node.attempt_no);
      results.append(element("li", node.node_id + " · " + result));
    } else if (node.status === "changes_requested") {
      results.append(element("li", `${node.node_id} · 审阅 #${node.review_seq} 要求修改`));
    }
  }
  body.append(element("strong", "在途调用"), running,
    element("strong", results.childElementCount ? "已确认的结果与审阅" : "暂无已确认结果"), results,
    element("p", "裁决会收束在途调用、撤销旧审批，保留已确认结果和已扣额度。默认进入新的人工决策。"));

  const label = element("label", "原轮结局");
  const state = element("select");
  state.add(new Option("请选择", ""));
  state.add(new Option("记为失败", "failed"));
  state.add(new Option("记为取消", "cancelled"));
  label.append(state);
  body.append(label);
  const checked = checkbox(body, "我已核对原轮的外部影响");
  const end = checkbox(body, "同时终止整个实例，放弃后续决策（不可恢复）");
  function read(): Resolution | string {
    const value = state.value;
    if (value !== "failed" && value !== "cancelled") return "请选择失败或取消。";
    if (!checked.checked) return "请先核对外部影响并勾选确认。";
    return { state: value, confirmed: true, ...(end.checked && { terminate: true }) };
  }
  return { body, read };
}
