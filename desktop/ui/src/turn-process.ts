import { t } from "./i18n";
import { issueLabel, toolIssues } from "./tool-activity";
import { element } from "./turn";
import type { RootHistoryRecord, TurnProcessIssue, TurnProcessSummary } from "./types";

// A live turn can start on either side of H. Keep the server counts immutable
// and add only process records from the subscribed suffix.
export function processSummary(prefix: TurnProcessSummary | undefined, rows: RootHistoryRecord[], continuing: boolean) {
  const result: TurnProcessSummary = {
    item_count: 0, thinking_blocks: 0, tool_calls: 0, tool_progress: 0, tool_results: 0,
    ...prefix, issues: prefix?.issues.map(issue => ({ ...issue })) ?? [],
  };
  for (const row of rows) {
    const { type } = row;
    if (type === "thinking") {
      if (!continuing) {
        result.thinking_blocks++;
        result.item_count++;
      }
      continuing = true;
      continue;
    }
    continuing = false;
    if (type === "tool_start") result.tool_calls++;
    else if (type === "tool_progress") result.tool_progress++;
    else if (type === "tool_end") result.tool_results++;
    else continue;
    for (const kind of toolIssues(row)) {
      const issue = result.issues.find(item => item.kind === kind);
      if (issue) issue.count++;
      else result.issues.push({ kind, count: 1, first_seq: row.seq, first_item_index: String(result.item_count) });
    }
    result.item_count++;
  }
  return result;
}

export function processLabel(summary: TurnProcessSummary, duration?: string) {
  const thinking = summary.thinking_blocks;
  const tools = Math.max(summary.tool_calls, summary.tool_results);
  const progress = summary.tool_progress;
  return [t("执行过程", "Execution"), thinking && t(`思考 ${thinking} 段`, `Thinking ${thinking}`),
    tools ? t(`工具 ${tools} 次`, `Tools ${tools}`) : progress && t(`进度 ${progress} 条`, `Progress ${progress}`),
    duration].filter(Boolean).join(" · ");
}

export function issueButtons(host: HTMLElement, summary: TurnProcessSummary, locate: (issue: TurnProcessIssue) => void) {
  for (const issue of summary.issues) {
    const label = issueLabel[issue.kind] + " " + issue.count;
    const button = element("button", label + t(" · 定位", " · Locate"), "quiet process-issue");
    button.type = "button";
    button.dataset.anchor = issue.first_seq + "-" + issue.kind + "-locate";
    button.title = label + t(" · 跳转到首条记录", " · Go to first occurrence");
    button.onclick = event => {
      event.preventDefault();
      event.stopPropagation();
      locate(issue);
    };
    host.append(button);
  }
}
