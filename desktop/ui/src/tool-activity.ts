import { t } from "./i18n";
import { bindContextMenu, controlItem, copyItem, disclosureItem } from "./context-menu";
import { starIcon } from "./star-icons";
import { element } from "./turn";
import { hiddenToolText, recallTool, toolCallLabel, toolResultNote, uncertainCall } from "./tool-call";
import type { TurnProcessIssue } from "./types";

const kinds = { tool_start: t("工具调用", "Tool call"), tool_progress: t("进度", "Progress"), tool_end: t("结果", "Result") };
type Issue = TurnProcessIssue["kind"];
type ToolEvent = { seq: string; run_id: string; task_id?: string; admission_seq?: string; type: string; tool?: string; tool_call_seq?: string; text?: string; issues?: Issue[] };

// BoundTextFor and shell progress retain both ends of long output.
const truncatedLine = /^\.\.\.(?: output truncated | 输出已截断 |\[middle output omitted\])\.\.\.$/m;

export function toolIssues(record: Pick<ToolEvent, "type" | "text" | "tool">): Issue[] {
  if (hiddenToolText(record.type, record.tool) || !record.text) return [];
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

export function toolBadge(fold: HTMLDetailsElement, locate?: () => boolean, extra?: () => HTMLButtonElement[]) {
  const count = element("span", "", "tool-count");
  const failures = element("button", "", "quiet tool-failures");
  failures.type = "button";
  failures.hidden = count.hidden = true;
  bindContextMenu(fold, () => {
    const items = [disclosureItem(fold)];
    if (!failures.hidden) items.push(controlItem(failures, failures.title));
    for (const button of extra?.() ?? []) items.push(controlItem(button, button.title));
    return { items };
  });
  failures.onclick = event => {
    event.preventDefault();
    event.stopPropagation();
    if (locate?.()) return;
    locateRow(fold, fold.querySelector<HTMLElement>(".tool-failed")!);
  };
  return { count, failures, update(calls: number, failed: number) {
    count.hidden = !calls;
    count.textContent = t(`工具调用 ${calls}`, `Tool calls ${calls}`);
    failures.hidden = !failed;
    if (failed) {
      failures.textContent = t(`失败 ${failed}`, `Failed ${failed}`);
      failures.title = t("定位首个失败的工具结果", "Go to the first failed tool result");
      failures.setAttribute("aria-label", failures.textContent + " · " + failures.title);
    }
  } };
}

function locateRow(fold: HTMLDetailsElement, row: HTMLElement) {
  fold.open = true;
  row.focus({ preventScroll: true });
  row.scrollIntoView({ block: "nearest" });
}

// Use the public tool name only. In particular, the shell command, search
// terms and arguments are never needed to describe an action.
function taskToolName(name: string) {
  return name.replace(/^mcp__starscode__(task|task_batch)$/, "$1");
}

export function liveToolLabel(name?: string) {
  if (!name) return name;
  const tool = taskToolName(name);
  return tool === "task" || tool === "task_batch" ? actionName(tool) + " (" + tool + ")" : tool;
}

function actionName(tool: string) {
  switch (tool.toLowerCase().replace(/^mcp__starscode__/, "")) {
    case "shell": case "execute": case "bash": case "powershell": return t("运行命令", "Run command");
    case "read": return t("读取文件", "Read file");
    case "write": return t("写入文件", "Write file");
    case "edit": case "notebookedit": return t("编辑文件", "Edit file");
    case "delete": return t("删除", "Delete");
    case "move": return t("移动", "Move");
    case "glob": case "grep": case "search": return t("搜索", "Search");
    case "web": case "web_search": case "websearch": return t("搜索网页", "Search web");
    case "fetch": case "web_extract": case "webfetch": return t("获取网页", "Fetch page");
    case "view_image": return t("查看图片", "View image");
    case "generate_image": return t("生成图片", "Generate image");
    case "task": return t("分派子任务", "Delegate subtask");
    case "task_batch": return t("批量分派子任务", "Delegate subtasks in a batch");
    case "mcp": return t("调用 MCP", "Call MCP");
    case "switch_mode": return t("切换模式", "Switch mode");
    case "think": return t("思考", "Think");
    case "other": return t("其他工具", "Other tool");
    case "list_models": return t("查看模型", "List models");
    case "recall_context": return t("查回资料", "Recall context");
    case "task_notebook": return t("任务记录", "Task notebook");
    case "ask_user": return t("提问", "Question");
    default: return tool || t("工具", "Tool");
  }
}

type Counts = { tool_start: number; tool_progress: number; tool_end: number };
function actionLabel(name: string, counts: Counts) {
  const { tool_start: calls, tool_progress: progress, tool_end: results } = counts;
  if (calls) return t(`${name} ${calls} 次`, `${name} × ${calls}`);
  if (results) return t(`${name}结果 ${results} 条`, `${name} · ${results} ${results === 1 ? "result" : "results"}`);
  return t(`${name}进度 ${progress} 条`, `${name} · ${progress} progress ${progress === 1 ? "update" : "updates"}`);
}

// Keep disjoint pieces in event order. Only a numbered call can link
// disclosures across another call, a reply, or a page boundary.
type LinkedCall = { folds: HTMLDetailsElement[]; waiting?: HTMLElement };
export type ToolFolds = Map<string, LinkedCall>;

export class ToolActivity {
  readonly fold = element("details", "", "output-tools");
  private readonly summary = element("summary");
  private readonly badge = toolBadge(this.fold, undefined, () => this.warning.hidden ? [] : [this.warning]);
  private readonly icon = element("span", "", "tool-icon");
  private readonly identity = element("span", "", "tool-identity");
  private readonly action = element("bdi", "", "tool-action");
  private readonly warning = element("button", "", "quiet tool-issue");
  private readonly outcome = element("span", "", "tool-outcome");
  private readonly rows = element("ol");
  private readonly actions = new Map<string, Counts>();
  private readonly counts = { tool_start: 0, tool_progress: 0, tool_end: 0 };
  private failures = 0;
  private completed = 0;
  private last?: { seq: string; key: string; type: string; tool: string };
  private call?: LinkedCall;

  constructor(private readonly calls: ToolFolds = new Map()) {
    this.warning.type = "button";
    this.warning.hidden = true;
    this.summary.append(this.icon, this.identity, this.action, this.outcome, this.badge.failures, this.warning, starIcon("chevron"));
    this.fold.append(this.summary, this.rows);
  }

  append(record: ToolEvent) {
    const { seq, run_id, task_id, admission_seq, tool = "", tool_call_seq: call, type } = record;
    const key = [run_id, task_id, admission_seq, call].join("/");
    // Native starts may contain the unvalidated command and arguments.
    const hidden = hiddenToolText(type, tool);
    const text = hidden ? "" : record.text ?? "";
    const note = toolResultNote(type, tool, text);
    const issues = hidden ? [] : type === "tool_end" && !text.trim() && !note ? ["unknown" as const]
      : record.issues ?? toolIssues(record);
    const alert = issues.filter(issue => issue !== "failed").map(issue => issueLabel[issue]).join(" · ");
    const last = this.last;
    if (last && (this.isolated || alert || tool === "ask_user" || recallTool(tool) !== recallTool(last.tool)
      || last.key !== key || call && (last.type === "tool_end" || type === "tool_start" || last.tool !== tool)
      || BigInt(last.seq) + 1n !== BigInt(seq))) return;
    if (!last) {
      this.identity.textContent = call ? toolCallLabel(call) : uncertainCall;
      if (call) {
        this.fold.dataset.toolCall = call;
        const linked: LinkedCall = this.call = this.calls.get(key) ?? { folds: [] };
        this.calls.set(key, linked);
        const fold = this.fold;
        if (linked.folds.length) fold.open = linked.folds[0].open;
        linked.folds.push(fold);
        fold.ontoggle = () => {
          if (!fold.isConnected) return;
          for (const part of linked.folds) if (part.open !== fold.open) part.open = fold.open;
        };
        if (type === "tool_start") linked.waiting = this.outcome;
      }
    }
    if (type === "tool_end" && this.call?.waiting) {
      this.call.waiting.textContent = "";
      delete this.call.waiting;
    }
    const name = taskToolName(tool) || t("未命名工具", "Unnamed tool");
    const kind = type as keyof typeof kinds;
    this.counts[kind]++;
    const action = actionName(tool);
    const counts = this.actions.get(action) ?? { tool_start: 0, tool_progress: 0, tool_end: 0 };
    counts[kind]++;
    this.actions.set(action, counts);
    const row = element("li");
    row.dataset.seq = seq;
    row.dataset.anchor = seq + "-event";
    if (type !== "tool_progress") row.classList.add(type === "tool_start" ? "tool-call" : "tool-result");
    if (issues.includes("failed")) {
      this.failures++;
      this.badge.failures.dataset.anchor ??= seq + "-failed";
      row.classList.add("tool-failed");
      row.tabIndex = -1;
    }
    row.append(element("span", [t("事件 #", "Event #") + seq, kinds[kind], note].filter(Boolean).join(" · ")), element("bdi", name));
    if (text) {
      const content = element("pre", text);
      content.tabIndex = 0;
      content.dataset.anchor = seq + "-tool";
      row.append(content);
      if (type === "tool_end") bindContextMenu(row, () => ({
        items: [copyItem(t("复制可见结果", "Copy visible result"), text), disclosureItem(this.fold)],
        current: () => this.fold.open && !this.fold.parentElement?.closest("details:not([open])"),
      }));
    }
    this.rows.append(row);
    if (alert) {
      row.classList.add("tool-alert");
      row.tabIndex = -1;
      this.warning.hidden = false;
      this.warning.dataset.anchor = seq + "-issue";
      this.warning.textContent = alert;
      this.warning.title = t("定位记录", "Locate record") + " · " + alert;
      this.warning.onclick = event => {
        event.preventDefault();
        event.stopPropagation();
        locateRow(this.fold, row);
      };
    }
    if (type === "tool_end" && text === "completed" && !issues.length) {
      this.completed++;
      row.classList.add("tool-completed");
      row.firstElementChild!.append(" · " + t("已完成", "Completed"));
    }
    const { tool_start: calls, tool_progress: progress, tool_end: results } = this.counts;
    if (this.failures) this.fold.dataset.result = "failed";
    else if (type === "tool_end" && this.completed === results && calls <= results) this.fold.dataset.result = "completed";
    else delete this.fold.dataset.result;
    const totals = t(`调用 ${calls} · 进度 ${progress} · 结果 ${results}`, `Calls ${calls} · Progress ${progress} · Results ${results}`);
    if (!last || this.actions.size > 1 && this.icon.dataset.kind !== "tool") {
      const icon = this.actions.size > 1 ? "tool" : tool === "ask_user" ? "question"
        : action === actionName("shell") ? "terminal" : action === actionName("search") || action === actionName("web") ? "search" : "tool";
      this.icon.dataset.kind = icon;
      this.icon.replaceChildren(starIcon(icon));
    }
    this.action.textContent = Array.from(this.actions, ([name, counts]) => actionLabel(name, counts)).join(t("、", ", "));
    this.outcome.textContent = this.call?.waiting === this.outcome ? t("未见结果", "No result shown")
      : this.completed ? t(`已完成 ${this.completed}`, `${this.completed} completed`) : note;
    this.summary.title = [this.identity.textContent, this.action.textContent, totals].join(" · ");
    this.summary.setAttribute("aria-description", totals);
    this.badge.update(calls, this.failures);
    if (alert || this.failures) this.fold.classList.add("tool-warning");
    this.last = { seq, key, type, tool };
    return row;
  }

  get isolated() {
    return !this.warning.hidden || this.last?.tool === "ask_user";
  }
}
