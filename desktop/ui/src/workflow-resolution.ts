import { t, locale } from "./i18n";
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
  body.append(element("h3", t("处理已中断的轮次", "Resolve interrupted turn")),
    element("p", t("请先核对原轮对文件、命令和外部服务的影响。裁决不能证明进程已回收，也不会补记成功或自动续跑。",
      "Check the effects of the original turn on files, commands and external services. Resolving the turn cannot confirm that processes exited. It will neither record success nor resume automatically."), "control-warning"));
  const running = element("ul");
  const results = element("ul");
  for (const node of view.nodes.values()) {
    if (node.status === "running" || node.status === "waiting") {
      const status = node.status === "waiting" ? t("待审批 #", "Awaiting approval #") + node.interaction_id : t("执行中", "Running");
      const row = element("li", (locale === "zh-CN"
        ? `${node.node_id} · ${status} · 准入 #${node.admission_seq}`
        : `${node.node_id} · ${status} · Admission #${node.admission_seq}`));
      row.append(element("code", node.task_id));
      running.append(row);
    }
    if (node.valid && (node.status !== "running" || node.outputs?.length)) {
      const result = node.status === "approved" ? t("已放行", "Approved") : t("有效结果 · 尝试 #", "Valid result · Attempt #") + (node.output_attempt_no ?? node.attempt_no);
      results.append(element("li", node.node_id + " · " + result));
    } else if (node.status === "changes_requested") {
      results.append(element("li", (locale === "zh-CN"
        ? `${node.node_id} · 审阅 #${node.review_seq} 要求修改`
        : `${node.node_id} · Review #${node.review_seq} requested changes`)));
    }
  }
  body.append(element("strong", t("在途调用", "Calls in progress")), running,
    element("strong", results.childElementCount ? t("已确认的结果与审阅", "Confirmed results and reviews") : t("暂无已确认结果", "No confirmed results yet")), results,
    element("p", t("裁决会收束在途调用、撤销旧审批，保留已确认结果和已扣额度。默认进入新的人工决策。",
      "Resolving the turn closes active calls and revokes old approvals. Confirmed results and attempts already used are kept. By default, another human decision follows.")));

  const label = element("label", t("原轮结局", "Original turn outcome"));
  const state = element("select");
  state.add(new Option(t("请选择", "Select"), ""));
  state.add(new Option(t("记为失败", "Mark as failed"), "failed"));
  state.add(new Option(t("记为取消", "Mark as canceled"), "cancelled"));
  label.append(state);
  body.append(label);
  const checked = checkbox(body, t("我已核对原轮的外部影响", "I checked the external effects of the original turn"));
  const end = checkbox(body, t("同时终止整个实例，放弃后续决策（不可恢复）",
    "Also terminate the entire instance and skip further decisions (irreversible)"));
  function read(): Resolution | string {
    const value = state.value;
    if (value !== "failed" && value !== "cancelled") return t("请选择失败或取消。", "Choose failed or canceled.");
    if (!checked.checked) return t("请先核对外部影响并勾选确认。", "Check the external effects and select the checkbox to confirm.");
    return { state: value, confirmed: true, ...(end.checked && { terminate: true }) };
  }
  return { body, read, terminating: () => end.checked };
}
