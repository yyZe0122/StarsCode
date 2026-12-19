import { t } from "./i18n";
import { element } from "./turn";
import type { TurnProcessIssue } from "./types";

const kinds = { tool_start: t("调用", "Call"), tool_progress: t("进度", "Progress"), tool_end: t("结果", "Result") };
type Issue = TurnProcessIssue["kind"];
type ToolEvent = { seq: string; run_id: string; admission_seq?: string; type: string; tool?: string; text?: string; issues?: Issue[] };

// BoundTextFor and shell progress retain both ends of long output.
const truncatedLine = /^\.\.\.(?: output truncated | 输出已截断 |\[middle output omitted\])\.\.\.$/m;

export function toolIssues(record: Pick<ToolEvent, "type" | "text" | "tool">): Issue[] {
  if (record.type === "tool_start" || record.tool === "ask_user" || !record.text) return [];
  const text = record.text.trim();
  let failed = /^(?:failed|error|declined|interrupted|cancelled|timed_out|失败|错误|已拒绝|已中断)(?:\b|[：:\s]|$)/i.test(text);
  let unknown = /^(?:unknown|unresolved|outcome_unknown|结果未知)(?:\b|[：:\s]|$)/i.test(text);
  let truncated = /^(?:truncated|已截断)(?:\b|[：:\s]|$)|\[truncated\]$/i.test(text)
    || truncatedLine.test(text);
  if (text.startsWith("{")) {
    try {
      const value = JSON.parse(text);
      unknown = value.status === "outcome_unknown" || value.error === "outcome_unknown";
      failed = !!value.error || value.failed === true || value.status === "failed" || value.success === false || value.is_error === true
        || value.isError === true || (typeof value.exit_code === "number" && value.exit_code !== 0);
      truncated ||= value.truncated === true || (typeof value.result === "string" && truncatedLine.test(value.result.trim()));
    } catch { /* Plain tool output may start with a brace. */ }
  }
  const issues: Issue[] = [];
  if (unknown) issues.push("unknown");
  else if (failed) issues.push(record.type === "tool_end" ? "failed" : "error");
  if (truncated) issues.push("truncated");
  return issues;
}

export const issueLabel = {
  failed: t("失败", "Failed"), error: t("异常", "Error"),
  unknown: t("结果未知", "Result unknown"), truncated: t("已截断", "Truncated"),
};

export function toolBadge(fold: HTMLDetailsElement, locate?: () => boolean) {
  const count = element("span", "", "tool-count");
  const failures = element("button", "", "quiet tool-failures");
  failures.type = "button";
  failures.hidden = count.hidden = true;
  failures.onclick = event => {
    event.preventDefault();
    event.stopPropagation();
    fold.open = true;
    if (locate?.()) return;
    const first = fold.querySelector<HTMLElement>(".tool-failed")!;
    first.closest("details")!.open = true;
    first.focus({ preventScroll: true });
    first.scrollIntoView({ block: "nearest" });
  };
  return { count, failures, update(calls: number, results: number, failed: number) {
    // A page or an isolated warning may contain only one side of a call.
    const n = Math.max(calls, results);
    count.hidden = !n;
    count.textContent = t(`工具 ${n}`, `Tools ${n}`);
    failures.hidden = !failed;
    if (failed) {
      failures.textContent = t(`失败 ${failed}`, `Failed ${failed}`);
      failures.title = t("定位首个失败的工具结果", "Go to the first failed tool result");
      failures.setAttribute("aria-label", failures.textContent + " · " + failures.title);
    }
  } };
}

// The public projection has no call ID. Group adjacent events, never pair
// starts with results. A physical gap may hide a pending item or other task.
export class ToolActivity {
  readonly fold = element("details", "", "output-tools");
  private readonly summary = element("summary");
  private readonly badge = toolBadge(this.fold);
  private readonly action = element("bdi");
  private readonly warning = element("span");
  private readonly rows = element("ol");
  private readonly tools = new Set<string>();
  private readonly counts = { tool_start: 0, tool_progress: 0, tool_end: 0 };
  private failures = 0;
  private last?: ToolEvent;

  constructor() {
    this.summary.append(this.badge.count, this.badge.failures, this.warning, this.action);
    this.fold.append(this.summary, this.rows);
  }

  append(record: ToolEvent) {
    const { seq, run_id, admission_seq, tool, type } = record;
    // Native starts may contain the unvalidated command and arguments.
    const text = type === "tool_start" || tool === "ask_user" ? "" : record.text ?? "";
    const issues = record.issues ?? toolIssues(record);
    const alert = issues.filter(issue => issue !== "failed").map(issue => issueLabel[issue]).join(" · ");
    const last = this.last;
    if (last && (this.isolated || alert || tool === "ask_user" || last.run_id !== run_id || last.admission_seq !== admission_seq
      || BigInt(last.seq) + 1n !== BigInt(seq))) return;
    const name = tool || t("未命名工具", "Unnamed tool");
    const kind = type as keyof typeof kinds;
    this.counts[kind]++;
    let row: HTMLElement;
    if (type === "tool_progress" && !text && last?.type === "tool_progress" && !last.text && last.tool === tool) {
      row = this.rows.lastElementChild as HTMLElement;
      const first = row.dataset.seq!;
      const count = BigInt(seq) - BigInt(first) + 1n;
      row.firstElementChild!.textContent = `#${first}–#${seq} · ${kinds.tool_progress} × ${count}`;
    } else {
      row = element("li");
      row.dataset.seq = seq;
      if (type !== "tool_progress") row.classList.add(type === "tool_start" ? "tool-call" : "tool-result");
      if (issues.includes("failed")) {
        this.failures++;
        row.classList.add("tool-failed");
        row.tabIndex = -1;
      }
      row.append(element("span", "#" + seq + " · " + kinds[kind]), element("bdi", name));
      if (text) {
        const content = element("pre", text);
        content.tabIndex = 0;
        content.dataset.anchor = seq + "-tool";
        row.append(content);
      }
      this.rows.append(row);
    }
    if (this.tools.size < 3) this.tools.add(name.slice(0, 40));
    const names = Array.from(this.tools).join(t("、", ", "));
    const { tool_start: calls, tool_progress: progress, tool_end: results } = this.counts;
    const totals = t(`调用 ${calls} · 进度 ${progress} · 结果 ${results}`, `Calls ${calls} · Progress ${progress} · Results ${results}`);
    this.summary.title = totals + " · " + names;
    this.summary.setAttribute("aria-description", totals);
    this.badge.update(calls, results, this.failures);
    this.warning.textContent = alert;
    this.action.textContent = kinds[kind] + " · " + name;
    if (alert || this.failures) this.fold.classList.add("tool-warning");
    this.last = record;
    return row;
  }

  get isolated() {
    return !!this.warning.textContent || this.last?.tool === "ask_user";
  }
}
