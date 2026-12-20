import { t } from "./i18n";
import { effortLabel } from "./effort";
import { element, modelHint } from "./turn";
import type { CandidateNotice, CandidateStep, RootHistoryRecord, Sequence, TaskHistoryRecord } from "./types";

const reasons = {
  instance_missing: t("实例不存在", "Instance not found"),
  model_missing: t("模型不存在", "Model not found"),
  credential_missing: t("缺少凭据", "Missing credentials"),
  executable_missing: t("未找到程序", "Program not found"),
  rate_limited: t("服务限流", "Rate limit reached"),
  insufficient_quota: t("配额不足", "Insufficient quota"),
};

function rejected(step: CandidateStep) {
  return step.reason === "rate_limited" || step.reason === "insufficient_quota";
}

function lastRejection(steps: CandidateStep[]) {
  for (let i = steps.length - 1; i >= 0; i--) {
    if (rejected(steps[i])) return i;
  }
  return -1;
}

// Each frame carries a complete prefix. A switch or exhaustion must replace
// the preceding selection with exactly one rejection of the same target.
export function followsCandidate(previous: CandidateNotice, next: CandidateNotice) {
  const last = previous.steps.length - 1;
  return previous.admission_seq === next.admission_seq && lastRejection(next.steps) === last
    && previous.steps.every((step, i) => {
      const current = next.steps[i];
      return step.driver === current.driver && step.model === current.model && step.effort === current.effort
        && (i === last ? step.reason === "selected"
          : step.reason === current.reason && step.duplicate_of === current.duplicate_of);
    });
}

// Keep admissions without notices as boundaries when joining pages.
// A child.admitted link is not a new invocation of the displayed task.
export function candidateRows(records: (RootHistoryRecord | TaskHistoryRecord)[]) {
  return records.flatMap(row => {
    const notice = "candidate" in row ? row.candidate : undefined;
    return notice || row.type === "run.started" || row.type === "task.admitted"
      ? [{ seq: row.seq, run: row.run_id, notice }] : [];
  });
}

export function checkCandidatePages(first: Sequence, rows: ReturnType<typeof candidateRows>) {
  for (let i = 0; i < rows.length; i++) {
    const { run, seq, notice } = rows[i];
    if (!notice || seq === notice.admission_seq) continue;
    const prior = rows[i - 1];
    if (prior ? prior.run !== run || !prior.notice || !followsCandidate(prior.notice, notice)
      : BigInt(notice.admission_seq) >= BigInt(first)) throw new Error(t("历史中的模板候选与调用不符。",
        "The profile candidate in history does not match this call."));
  }
}

export function candidateNotice({ steps }: CandidateNotice) {
  const rejectedAt = lastRejection(steps);
  const exhausted = steps.at(-1)!.reason !== "selected";
  const box = element("div", "", "candidate-notice");
  box.setAttribute("role", "note");
  box.classList.toggle("exhausted", exhausted);
  box.append(element("strong", exhausted ? t("模板候选已耗尽", "No more profile candidates")
    : rejectedAt < 0 ? t("模板初选", "Initial profile selection") : t("模板候选切换", "Profile candidate changed")));
  // Earlier decisions have their own physical records. Show only this transition.
  for (let i = Math.max(rejectedAt, 0); i < steps.length; i++) {
    const step = steps[i];
    const action = step.reason === "selected" ? (rejectedAt < 0 ? t("选用", "Selected") : t("改用", "Switched to"))
      : rejected(step) ? t("被拒", "Rejected") : t("跳过", "Skipped");
    const row = element("div", action + " #" + (i + 1) + " · " + step.driver + " · ");
    row.title = step.reason;
    row.append(element("bdi", step.model), t(" · 强度 ", " · Effort "), element("bdi", step.effort ? effortLabel(step.driver, step.effort) : t("不传", "Not sent")));
    if (step.reason === "duplicate") row.append(t(` · 与 #${step.duplicate_of} 重复`, ` · Duplicate of #${step.duplicate_of}`));
    else if (step.reason !== "selected") row.append(" · " + reasons[step.reason]);
    box.append(row);
  }
  if (exhausted) box.append(element("div", modelHint("profile_candidates_exhausted")));
  return box;
}
