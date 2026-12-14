import { candidateNotice } from "./candidate-notice";
import { modelFallbackNotice } from "./history";
import { readText } from "./history-input";
import { showState } from "./tree";
import { element } from "./turn";
import type { HistoryInput, HistoryInputReadParams, LineageEntry, TaskHistoryPage, TaskHistoryRecord } from "./types";

export type Invocation = LineageEntry & { run_id: string };

const encoder = new TextEncoder();
const reasons = {
  cancel_run: "取消整轮",
  core_closing: "Core 关闭",
  cancel_subtree: "取消子树",
  deadline: "已到截止时间",
  failed: "执行失败",
  backend_interrupted: "后端中断",
};

function fold(label: string, body: HTMLElement) {
  const details = element("details");
  details.append(element("summary", label), body);
  return details;
}

function inputRow(
  input: HistoryInput, target: Omit<HistoryInputReadParams, "offset">,
  current: () => boolean, resize: (change: () => void) => void,
) {
  const label = input.kind === "user" ? "用户输入" : "委派指令";
  if (input.state !== "recorded" && input.state !== "truncated") {
    return element("p", label + (input.state === "withheld" ? "受限" : "未记录"), "task-note");
  }
  const { bytes, text } = input;
  if (!Number.isInteger(bytes) || bytes < 1 || bytes > (1 << 20)
    || (bytes <= (8 << 10) ? text === undefined || encoder.encode(text).byteLength !== bytes : text !== undefined)) {
    return element("p", label + "校验失败", "task-note error");
  }
  const title = label + (input.state === "truncated" ? " · 已截断，仅保留开头" : "");
  const body = element("p", text, "task-text");
  if (text !== undefined) {
    const box = element("div", "", "task-input");
    box.append(element("strong", title), body);
    return box;
  }

  const details = fold(`${title} · ${bytes.toLocaleString("zh-CN")} 字节`, body);
  details.className = "task-input";
  let request = 0;
  details.ontoggle = async () => {
    const id = ++request;
    const valid = () => request === id && details.open && details.isConnected && current();
    body.textContent = "";
    if (!valid()) return;
    body.textContent = "正在读取…";
    try {
      const full = await readText(target, bytes, valid);
      if (valid() && full !== undefined) resize(() => { body.textContent = full; });
    } catch {
      if (valid()) resize(() => { body.textContent = "读取失败，请收起后重新展开。"; });
    }
  };
  return details;
}

function eventRow(row: Exclude<TaskHistoryRecord, { input: HistoryInput } | { child: LineageEntry }>) {
  switch (row.type) {
    case "candidate.switched":
      return candidateNotice(row.candidate);
    case "delta":
      return element("span", row.text, "task-text");
    case "assistant_end":
      return element("p", row.text, "task-text");
    case "model_fallback":
      return modelFallbackNotice(row.text);
    case "thinking":
      return fold("思考", element("p", row.text, "task-text"));
    case "tool_start":
    case "tool_progress":
    case "tool_end": {
      const action = { tool_start: "调用", tool_progress: "进度", tool_end: "结果" }[row.type];
      const label = action + " · " + (row.tool || "未命名工具");
      return row.tool !== "ask_user" && row.text
        ? fold(label, element("pre", row.text, "task-text")) : element("p", label, "task-note");
    }
    case "task_start":
      return element("p", "开始执行", "task-note");
    case "task.cancel_requested":
      return element("p", "已请求取消 · " + reasons[row.reason], "task-note");
    case "task.state":
    case "run.finished":
    case "task_end": {
      const state = element("p", "", "state");
      showState(state, row.state);
      return state;
    }
  }
}

// Keep disclosures in their original page while either edge of the window moves.
export function taskRows(
  workspace: string, page: TaskHistoryPage, current: () => boolean,
  resize: (change: () => void) => void, visit: (call: Invocation, trigger: HTMLButtonElement) => void,
) {
  const { tree_id, task_id, head_seq } = page;
  const rows = element("div", "", "task-records");
  let previous: TaskHistoryRecord | undefined;
  for (const row of page.records) {
    const { run_id, admission_seq, seq } = row;
    if (!page.admission_seq && previous?.admission_seq !== admission_seq) {
      const heading = element("div", "", "task-invocation");
      heading.dataset.invocation = run_id + "/" + admission_seq;
      const root = task_id === tree_id;
      const time = element("time", new Date(row.at).toLocaleString("zh-CN", { hour12: false }));
      time.dateTime = row.at;
      const only = element("button", root ? "只看这轮" : "只看这次", "quiet");
      only.dataset.link = "only-" + admission_seq;
      only.onclick = () => visit({ task_id, run_id, admission_seq }, only);
      heading.append(element("strong", `${root ? "轮次" : "调用"} #${admission_seq}`), only,
        element("code", run_id), seq === admission_seq ? time : element("span", "接上页"));
      rows.append(heading);
    }
    if (row.type === "thinking" && previous?.type === "thinking") {
      rows.lastElementChild!.querySelector("p")!.append(row.text ?? "");
      continue;
    }
    let node: HTMLElement;
    if (row.type === "child.admitted") {
      const child = element("button", `子任务 #${row.child.admission_seq} ›`, "quiet task-child");
      child.dataset.link = "child-" + seq;
      child.append(element("code", row.child.task_id));
      // The outer admission belongs to this page's task, not its child.
      child.onclick = () => visit({ run_id, ...row.child }, child);
      node = child;
    } else if (row.type === "run.started" || row.type === "task.admitted") {
      node = inputRow(row.input, { workspace, tree_id, run_id, task_id, admission_seq, head_seq }, current, resize);
    } else {
      node = eventRow(row);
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
