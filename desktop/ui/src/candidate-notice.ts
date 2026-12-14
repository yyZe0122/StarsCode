import { element, modelHint } from "./turn";
import type { CandidateNotice, CandidateStep, RootHistoryRecord, Sequence, TaskHistoryRecord } from "./types";

const reasons = {
  instance_missing: "实例不存在",
  model_missing: "模型不存在",
  credential_missing: "缺少凭据",
  executable_missing: "未找到程序",
  rate_limited: "服务限流",
  insufficient_quota: "配额不足",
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
      : BigInt(notice.admission_seq) >= BigInt(first)) throw new Error("历史中的角色候选与调用不符。");
  }
}

export function candidateNotice({ steps }: CandidateNotice) {
  const rejectedAt = lastRejection(steps);
  const exhausted = steps.at(-1)!.reason !== "selected";
  const box = element("div", "", "candidate-notice");
  box.setAttribute("role", "note");
  box.classList.toggle("exhausted", exhausted);
  box.append(element("strong", exhausted ? "角色候选已耗尽" : rejectedAt < 0 ? "角色初选" : "角色候选切换"));
  // Earlier decisions have their own physical records. Show only this transition.
  for (let i = Math.max(rejectedAt, 0); i < steps.length; i++) {
    const step = steps[i];
    const action = step.reason === "selected" ? (rejectedAt < 0 ? "选用" : "改用")
      : rejected(step) ? "被拒" : "跳过";
    const row = element("div", action + " #" + (i + 1) + " · " + step.driver + " · ");
    row.title = step.reason;
    row.append(element("bdi", step.model), " · 强度 ", element("bdi", step.effort || "不传"));
    if (step.reason === "duplicate") row.append(" · 与 #" + step.duplicate_of + " 重复");
    else if (step.reason !== "selected") row.append(" · " + reasons[step.reason]);
    box.append(row);
  }
  if (exhausted) box.append(element("div", modelHint("profile_candidates_exhausted")));
  return box;
}
