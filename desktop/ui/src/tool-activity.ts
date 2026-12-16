import { t } from "./i18n";
import { element } from "./turn";

const kinds = { tool_start: t("调用", "Call"), tool_progress: t("进度", "Progress"), tool_end: t("结果", "Result") };
type ToolEvent = { seq: string; run_id: string; admission_seq?: string; type: string; tool?: string; text?: string };

function warning(text: string) {
  let failed = /^(?:failed|error|declined|interrupted|cancelled|timed_out|失败|错误|已拒绝|已中断)(?:\b|[：:\s]|$)/i.test(text);
  let unknown = /^(?:unknown|unresolved|outcome_unknown|结果未知)(?:\b|[：:\s]|$)/i.test(text);
  // BoundText and shell progress retain both ends of long output.
  let truncated = /^(?:truncated|已截断)(?:\b|[：:\s]|$)|\[truncated\]$/i.test(text)
    || /^\.\.\.(?: output truncated |\[middle output omitted\])\.\.\.$/m.test(text);
  if (text.startsWith("{")) {
    try {
      const value = JSON.parse(text);
      unknown = value.status === "outcome_unknown" || value.error === "outcome_unknown";
      failed = !!value.error || value.failed === true || value.status === "failed" || value.success === false || value.is_error === true
        || value.isError === true || (typeof value.exit_code === "number" && value.exit_code !== 0);
      truncated ||= value.truncated === true;
    } catch { /* Plain tool output may start with a brace. */ }
  }
  return [failed && t("异常", "Error"), unknown && t("结果未知", "Result unknown"), truncated && t("已截断", "Truncated")].filter(Boolean).join(" · ");
}

// The public projection has no call ID. Group adjacent events, never pair
// starts with results. A physical gap may hide a pending item or other task.
export class ToolActivity {
  readonly fold = element("details", "", "output-tools");
  private readonly summary = element("summary");
  private readonly rows = element("ol");
  private readonly tools = new Set<string>();
  private readonly counts = { tool_start: 0, tool_progress: 0, tool_end: 0 };
  private last?: ToolEvent;

  constructor() {
    this.fold.append(this.summary, this.rows);
  }

  append(record: ToolEvent) {
    const { seq, run_id, admission_seq, tool, type } = record;
    // Native starts may contain the unvalidated command and arguments.
    const text = type === "tool_start" || tool === "ask_user" ? "" : record.text ?? "";
    const alert = text && warning(text.trim());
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
    this.summary.textContent = [alert, t("工具活动", "Tool activity"), totals].filter(Boolean).join(" · ");
    this.summary.append(element("bdi", names));
    if (alert) this.fold.classList.add("tool-warning");
    this.last = record;
    return row;
  }

  get isolated() {
    return this.fold.classList.contains("tool-warning") || this.last?.tool === "ask_user";
  }
}
