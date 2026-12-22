import { t } from "./i18n";
import type { Sequence } from "./types";

export const uncertainCall = t("关联不确定", "Association uncertain");
export function toolCallLabel(call?: Sequence) {
  return t("工具调用", "Tool call") + (call ? " #" + call : " · " + uncertainCall);
}

export function recallTool(name?: string) {
  return name === "recall_context" || name === "mcp__starscode__recall_context"
    || name === "task_notebook" || name === "mcp__starscode__task_notebook";
}

export function hiddenToolText(type: string, name?: string) {
  return type === "tool_start" || name === "ask_user" || recallTool(name);
}

export function toolResultNote(type: string, name?: string, text?: string) {
  if (type !== "tool_end") return "";
  if (recallTool(name)) return t("内容已隐藏", "Content hidden");
  // Hosted delegation reports child outcomes through the task tree.
  if (!text && (name === "mcp__starscode__task" || name === "mcp__starscode__task_batch" || name === "task_batch")) {
    return t("未附分派明细", "No delegation details attached");
  }
  return "";
}

type ToolRow = { type: string; tool?: string; tool_call_seq?: Sequence };

// Validate across frames after byte fragments have been assembled. A missing
// start is possible only before the first event covered by this view.
export class ToolCalls {
  private readonly calls = new Map<Sequence, { owner: string; tool: string; ended: boolean }>();

  constructor(private readonly first: bigint) {}

  accept({ type, tool = "", tool_call_seq: call }: ToolRow, seq: Sequence, owner: string, admission: Sequence) {
    if (call === undefined) return;
    const prior = this.calls.get(call);
    if (!tool || typeof call !== "string" || !/^[1-9]\d{0,18}$/.test(call) || BigInt(call) > 9223372036854775807n
      || BigInt(call) <= BigInt(admission)
      || (type === "tool_start" ? call !== seq || !!prior
        : type !== "tool_progress" && type !== "tool_end" || BigInt(call) >= BigInt(seq) || !prior && BigInt(call) >= this.first)
      || prior && (prior.ended || prior.owner !== owner || prior.tool !== tool)) {
      throw new Error(t("工具调用编号与记录不符。", "Tool call number does not match the record."));
    }
    // A later reference inside the covered range requires an open start.
    if (type === "tool_end" && BigInt(call) >= this.first) this.calls.delete(call);
    else this.calls.set(call, { owner, tool, ended: type === "tool_end" });
  }
}
