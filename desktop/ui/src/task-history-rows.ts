import { t, locale } from "./i18n";
import { bindContextMenu, controlItem, copyItem, disclosureItem } from "./context-menu";
import { candidateNotice } from "./candidate-notice";
import { failureCapsule } from "./failure";
import { modelFallbackNotice } from "./history";
import { readText } from "./history-input";
import { markGuidance, recordedSteer, steerText } from "./steer-card";
import { MarkdownReply } from "./markdown";
import { starIcon } from "./star-icons";
import { execution, taskLabel, thisExecution, turnStart } from "./task-labels";
import { elapsed } from "./reply-activity";
import { ToolActivity, type ToolFolds } from "./tool-activity";
import { showState } from "./tree";
import { element, modelHint } from "./turn";
import { workflowBlockedReasons } from "./workflow-types";
import type { HistoryInput, HistoryInputReadParams, LineageEntry, PlanetFailure, TaskHistoryPage, TaskHistoryRecord } from "./types";

export type Invocation = LineageEntry & { run_id: string };

const encoder = new TextEncoder();
const reasons = {
  cancel_run: t("取消整轮", "Entire turn cancelled"),
  core_closing: t("Core 关闭", "Core shutdown"),
  cancel_subtree: t("取消子树", "Subtree cancelled"),
  deadline: t("已到截止时间", "Deadline reached"),
  failed: t("执行失败", "Execution failed"),
  backend_interrupted: t("后端中断", "Driver interrupted"),
};

function fold(label: string, body: HTMLElement) {
  const details = element("details");
  details.append(element("summary", label), body);
  bindContextMenu(details, () => ({ items: [disclosureItem(details)] }));
  return details;
}

function inputRow(
  input: HistoryInput, target: Omit<HistoryInputReadParams, "offset">,
  current: () => boolean, resize: (change: () => void) => void,
) {
  const label = input.kind === "user" ? t("用户输入", "User input") : t("委派指令", "Delegation instructions");
  if (input.state !== "recorded" && input.state !== "truncated") {
    return element("p", label + (input.state === "withheld" ? t("受限", " restricted") : t("未记录", " not recorded")), "task-note");
  }
  const { bytes, text } = input;
  if (!Number.isInteger(bytes) || bytes < 1 || bytes > (1 << 20)
    || (bytes <= (8 << 10) ? text === undefined || encoder.encode(text).byteLength !== bytes : text !== undefined)) {
    return element("p", label + t("校验失败", " verification failed"), "task-note error");
  }
  const title = label + (input.state === "truncated" ? t(" · 已截断，仅保留开头", " · Truncated, beginning only") : "");
  const body = element("p", text, "task-text");
  if (text !== undefined) {
    const box = element("div", "", "task-input");
    box.append(element("strong", title), body);
    return box;
  }

  const size = bytes.toLocaleString(locale);
  const details = fold(t(`${title} · ${size} 字节`, `${title} · ${size} bytes`), body);
  details.className = "task-input";
  let request = 0;
  details.ontoggle = async () => {
    const id = ++request;
    const valid = () => request === id && details.open && details.isConnected && current();
    body.textContent = "";
    body.classList.remove("sc-busy");
    if (!valid()) return;
    body.classList.add("sc-busy");
    body.textContent = t("正在读取…", "Loading…");
    try {
      const full = await readText(target, bytes, valid);
      if (valid() && full !== undefined) resize(() => { body.textContent = full; });
    } catch {
      if (valid()) resize(() => { body.textContent = t("读取失败，请收起后重新展开。", "Could not load. Collapse and reopen to try again."); });
    } finally {
      if (request === id) body.classList.remove("sc-busy");
    }
  };
  return details;
}

function planetFailureSummary(f: PlanetFailure) {
  switch (f.reason) {
    case "output_truncated": return t("行星输出被截断，未交付完整结果。", "Planet output was truncated before delivery.");
    case "workflow_output_invalid": return t("行星交付不符合要求。请核对格式、输出端口和审核字段。",
      "Invalid planet delivery. Check the format, output ports and review fields.");
    case "task_budget_exceeded": return t("行星已用完本次执行预算。", "The planet exhausted its execution budget.");
  }
}

function planetFailureNotes(f: PlanetFailure) {
  const notes: string[] = [];
  if (f.call_seq) notes.push(t("模型调用 #", "Model call #") + f.call_seq);
  if (f.reason === "output_truncated") {
    const tokens = (value?: string) => value === undefined ? t("未上报", "not reported") : BigInt(value).toLocaleString(locale);
    notes.push(t("输出上限 ", "Output limit ") + tokens(f.max_output_tokens) + " tokens",
      t("输出 ", "Output ") + tokens(f.output_tokens),
      t("其中推理 ", "Reasoning included in output ") + tokens(f.reasoning_tokens));
  }
  const lines = notes.length ? [element("p", notes.join(" · "), "task-note")] : [];
  if (f.check_tool_effects) lines.push(element("p", t("本次执行有工具活动。重试前请核实哪些操作已生效。",
    "Tools were used during this attempt. Verify their effects before retrying."), "task-note"));
  return lines;
}

function eventRow(row: Exclude<TaskHistoryRecord, { input: HistoryInput } | { child: LineageEntry }>, start?: TaskHistoryRecord) {
  switch (row.type) {
    case "candidate.switched":
      return candidateNotice(row.candidate);
    case "assistant_end": {
      const reply = new MarkdownReply();
      reply.append(row.seq, row.text ?? "");
      return reply.body;
    }
    case "model_fallback":
      return modelFallbackNotice(row.text);
    case "task_start":
      return element("p", t("开始执行", "Started"), "task-note");
    case "task.cancel_requested":
      return element("p", t("已请求取消 · ", "Cancellation requested · ") + reasons[row.reason], "task-note");
    case "task.state":
    case "run.finished":
    case "task_end": {
      const state = element("p", "", "state");
      showState(state, row.state, row.type === "task.state" && row.state === "failed");
      if (start && start.run_id === row.run_id && start.admission_seq === row.admission_seq
        && (start.type === "run.started" ? row.type === "run.finished" : row.type === "task_end"
          || row.type === "task.state" && (row.state === "cancelled" || row.state === "failed"))) {
        const ms = Date.parse(row.at) - Date.parse(start.at);
        if (ms >= 0) state.append(element("span", t("用时 ", "Elapsed ") + elapsed(ms), "task-duration"));
      }
      if (row.state === "failed" && row.failure) {
        const group = element("div");
        const planet = row.type === "task_end" && row.planet_failure;
        const capsule = planet ? failureCapsule(row.failure, undefined, planetFailureSummary(planet),
          [[t("行星失败原因", "Planet failure"), planet.reason]]) : failureCapsule(row.failure);
        capsule.querySelectorAll("button").forEach((button, i) => { button.dataset.link = "failure-" + row.seq + "-" + i; });
        group.append(state, capsule);
        if (planet) group.append(...planetFailureNotes(planet));
        return group;
      }
      if (row.type === "task.state" && row.state === "failed" && row.reason) {
        const code = row.reason;
        const hint = code === "deadline_exceeded" ? t("启动超时", "Startup timed out")
          : code === "task_start_failed" ? t("未能确认子任务已启动", "Subtask startup could not be confirmed")
          : code === "runtime_directory_error" || code === "official_permission_unavailable" || code === "config_error"
            ? modelHint(code) : workflowBlockedReasons[code];
        state.append(" · ", hint, element("code", code));
      }
      return state;
    }
  }
}

// Group records across page boundaries only within this exact invocation.
export function taskRows(
  workspace: string, page: TaskHistoryPage, current: () => boolean,
  resize: (change: () => void) => void, visit: (call: Invocation, trigger: HTMLButtonElement) => void,
  inputs = new Map<string, HTMLElement>(),
) {
  const { tree_id, task_id, head_seq } = page;
  const rows = element("div", "", "task-records");
  const delivered = new Set<string>();
  let start: TaskHistoryRecord | undefined;
  let previous: TaskHistoryRecord | undefined;
  let activity: ToolActivity | undefined;
  const calls: ToolFolds = new Map();
  let reply: MarkdownReply | undefined;
  for (const row of page.records) {
    const { run_id, admission_seq, seq } = row;
    if (row.type === "steer.applied") {
      if (task_id !== tree_id || delivered.has(row.steer_id)) continue;
      delivered.add(row.steer_id);
    }
    if (!page.admission_seq && previous?.admission_seq !== admission_seq) {
      const heading = element("div", "", "task-invocation");
      heading.dataset.seq = seq;
      const root = task_id === tree_id;
      const time = taskTime(row.at);
      const only = element("button", root ? t("只看这轮", "This turn only") : thisExecution, "quiet");
      only.setAttribute("aria-label", only.textContent + " · " + taskLabel(tree_id, task_id, admission_seq));
      only.dataset.link = "only-" + admission_seq;
      only.onclick = () => visit({ task_id, run_id, admission_seq }, only);
      const identity = element("details");
      identity.dataset.seq = "call-" + admission_seq;
      identity.append(element("summary", (root ? turnStart : execution) + " #" + admission_seq), t("轮次 ID", "Turn ID"), element("code", run_id));
      bindContextMenu(heading, () => ({ current, items: [
        controlItem(only), disclosureItem(identity), copyItem(t("复制轮次 ID", "Copy turn ID"), run_id),
        copyItem(t("复制任务 ID", "Copy task ID"), task_id),
      ] }));
      heading.append(identity, seq === admission_seq ? time : element("span", t("接上页", "Continued")), only);
      rows.append(heading);
    }
    if (row.type === "tool_start" || row.type === "tool_progress" || row.type === "tool_end") {
      if (!activity?.append(row)) {
        activity = new ToolActivity(calls);
        activity.fold.dataset.seq = seq;
        activity.append(row);
        rows.append(activity.fold);
      }
      if (activity.isolated) activity = undefined;
      previous = row;
      continue;
    }
    activity = undefined;
    if (row.type === "thinking" || row.type === "delta") {
      if (!reply || previous?.type !== row.type || previous.run_id !== run_id || previous.admission_seq !== admission_seq) {
        reply = new MarkdownReply();
        const block = row.type === "thinking" ? fold(t("思考", "Thinking"), reply.body) : reply.body;
        block.dataset.seq = seq;
        rows.append(block);
      }
      const line = reply.append(seq, row.text ?? "");
      line.dataset.seq ??= seq;
      previous = row;
      continue;
    }
    let node: HTMLElement;
    if (row.type === "child.admitted") {
      const child = element("button", "", "quiet task-child");
      child.dataset.link = "child-" + seq;
      const label = taskLabel(tree_id, row.child.task_id, row.child.admission_seq);
      child.title = t("进入子任务", "Open subtask") + " · " + label;
      child.setAttribute("aria-label", child.title);
      child.append(starIcon("agent"), element("strong", label), taskTime(row.at), starIcon("chevron"));
      // The outer admission belongs to this page's task, not its child.
      child.onclick = () => visit({ run_id, ...row.child }, child);
      bindContextMenu(child, () => ({ current, items: [
        controlItem(child, child.title), copyItem(t("复制任务 ID", "Copy task ID"), row.child.task_id),
      ] }));
      node = child;
    } else if (row.type === "steer.applied") {
      node = recordedSteer(row.input)
        ? inputRow(row.input, { workspace, tree_id, run_id, task_id, admission_seq, head_seq }, current, resize)
        : element("p", steerText(row.input), "task-note");
      markGuidance(node, seq, false);
    } else if (row.type === "run.started" || row.type === "task.admitted") {
      start = row;
      node = inputs.get(seq) ?? inputRow(row.input, { workspace, tree_id, run_id, task_id, admission_seq, head_seq }, current, resize);
      inputs.set(seq, node);
      if (task_id === tree_id && row.type === "run.started" && row.steered) markGuidance(node, seq, true);
    } else {
      node = eventRow(row, start)!;
    }
    if (row.type !== "candidate.switched" && "candidate" in row && row.candidate) {
      const group = element("div");
      const notice = candidateNotice(row.candidate);
      if (row.type === "run.started" || row.type === "task.admitted") group.append(node, notice);
      else group.append(notice, node);
      node = group;
    }
    node.dataset.seq = seq;
    rows.append(node);
    previous = row;
  }
  return rows;
}

export function taskTime(at: string) {
  const date = new Date(at);
  if (!Number.isFinite(date.getTime())) return "";
  const time = element("time", date.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit", hour12: false }));
  time.dateTime = at;
  time.title = date.toLocaleString(locale);
  return time;
}
