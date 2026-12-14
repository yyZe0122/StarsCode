import { element } from "./turn";

const kinds = { tool_start: "调用", tool_progress: "进度", tool_end: "结果" };
type ToolEvent = { seq: string; run_id: string; admission_seq?: string; type: string; tool?: string; text?: string };

function warning(text: string) {
  let failed = /^(?:failed|error|declined|interrupted|cancelled|timed_out|失败|错误|已拒绝|已中断)(?:\b|[：:\s]|$)/i.test(text);
  const unknown = /^(?:unknown|unresolved|结果未知)(?:\b|[：:\s]|$)/i.test(text);
  // BoundText and shell progress retain both ends of long output.
  let truncated = /^(?:truncated|已截断)(?:\b|[：:\s]|$)|\[truncated\]$/i.test(text)
    || /^\.\.\.(?: output truncated |\[middle output omitted\])\.\.\.$/m.test(text);
  if (text.startsWith("{")) {
    try {
      const value = JSON.parse(text);
      failed = !!value.error || value.failed === true || value.success === false || value.is_error === true
        || value.isError === true || (typeof value.exit_code === "number" && value.exit_code !== 0);
      truncated ||= value.truncated === true;
    } catch { /* Plain tool output may start with a brace. */ }
  }
  return [failed && "异常", unknown && "结果未知", truncated && "已截断"].filter(Boolean).join(" · ");
}

// The public projection has no call ID. Group adjacent events, never pair
// starts with results. A physical gap may hide a pending item or other task.
export class ToolActivity {
  readonly fold = element("details", "", "output-tools");
  private readonly summary = element("summary");
  private readonly rows = element("ol");
  private readonly tools = new Set<string>();
  private last?: ToolEvent;

  constructor() {
    this.fold.append(this.summary, this.rows);
  }

  append(record: ToolEvent) {
    const { seq, run_id, admission_seq, tool, type } = record;
    const text = tool === "ask_user" ? "" : record.text ?? "";
    const alert = type !== "tool_start" && warning(text.trim());
    const last = this.last;
    if (last && (alert || tool === "ask_user" || last.run_id !== run_id || last.admission_seq !== admission_seq
      || BigInt(last.seq) + 1n !== BigInt(seq))) return;
    const name = tool || "未命名工具";
    const row = element("li");
    row.dataset.seq = seq;
    row.append(element("span", "#" + seq + " · " + kinds[type as keyof typeof kinds]), element("bdi", name));
    if (text) {
      const content = element("pre", text);
      content.tabIndex = 0;
      content.dataset.anchor = seq + "-tool";
      row.append(content);
    }
    this.rows.append(row);
    if (this.tools.size < 3) this.tools.add(name.slice(0, 40));
    const names = Array.from(this.tools).join("、");
    this.summary.textContent = [alert, "工具活动", this.rows.childElementCount + " 条记录", names].filter(Boolean).join(" · ");
    if (alert) this.fold.classList.add("tool-warning");
    this.last = record;
    return row;
  }

  get isolated() {
    return this.fold.classList.contains("tool-warning") || this.last?.tool === "ask_user";
  }
}
