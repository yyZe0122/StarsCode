import { t } from "./i18n";
import { fallbackSummary } from "./model-budget";
import { layers, profileProblem } from "./profiles";
import { unknownWrite } from "./stars-edits";
import { element } from "./turn";
import { workflowDetail } from "./workflow-detail";
import { workflowProblem, workflowReport } from "./workflow-diagnostics";
import type { createPresetBatch } from "./workflow-preset-batch";

type Batch = ReturnType<typeof createPresetBatch>;
const states = {
  reused: t("复用", "Reuse"), created: t("已新建", "Created"), rejected: t("已拒绝", "Rejected"),
  unsubmitted: t("未提交", "Not submitted"), unknown: t("结果未知", "Outcome unknown"),
  conflict: t("原请求已完成，当前版本已变化", "Original request completed, current revision changed"),
};

export function results({ steps, saved, report, error, unresolved }: Batch["result"], showFallback = true) {
  const box = element("section", "", "preset-results");
  for (const step of steps) {
    box.append(element("p", [states[step.state], step.kind === "workflow" ? t("星链", "Chain") : t("角色", "Role"),
      layers[step.scope], step.id, step.revision, step.code, step.request].filter(Boolean).join(" · ")));
  }
  if (unresolved) {
    box.append(element("p", unknownWrite + " · " + unresolved.request, "workflow-impact"));
  } else if (error?.code === "run_unresolved" && !steps.some(step => step.state === "unknown")) {
    box.append(element("p", t("请回到原项目核实待处理的写入，切勿重提。", "Return to the original project to verify the pending write. Do not retry.")));
  } else if (error?.code === "write_not_submitted") {
    box.append(element("p", t("本次写入未提交，请重新核对目标和权限。", "Write not submitted. Check the target and permissions.")));
  } else if (error && !steps.some(step => step.state === "unknown")) {
    box.append(error.code?.startsWith("profile_") || error.code === "binding_mismatch"
      ? element("p", profileProblem(error), "workflow-error") : workflowProblem(error));
  }
  if (saved) {
    const { workflow_id, display_name, state } = saved.workflow;
    const view = workflowDetail(saved, { scope: saved.scope, revision: saved.revision, workflow_id, display_name, state });
    if (report) view.output.append(workflowReport(report, saved.workflow, view.locate));
    else view.hint.textContent = t("尚未完成预检，请从有效目录核对。", "Preflight incomplete. Check the effective catalog.");
    const detail = element("details");
    const hint = showFallback && report && fallbackSummary(report);
    detail.append(element("summary", [t("查看星链与预检详情", "Chain and preflight details"), hint].filter(Boolean).join(" · ")), view.body);
    detail.open = !!report?.nodes.some(row => row.state !== "allowed");
    box.append(detail);
  }
  return box;
}
