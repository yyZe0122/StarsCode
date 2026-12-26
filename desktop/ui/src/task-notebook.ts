import { read_task_notebook } from "./bridge";
import { t } from "./i18n";
import type { createInspector } from "./inspector";
import type { ThreadSession } from "./session";
import { notebookSections } from "./shared-wire";
import { element } from "./turn";
import { createWorkflowSupplement } from "./workflow-supplement";
import type { WorkflowSnapshot } from "./workflow-stream";
import type { ReadTaskNotebookParams, TaskNotebookItem, TaskNotebookPage } from "./types";
import "./task-notebook.css";

type Section = ReadTaskNotebookParams["section"];
const title = t("任务记录", "Task notebook");
const sections = {
  overview: t("概览", "Overview"), requirements: t("用户要求", "Requests"), progress: t("进度", "Progress"),
  plan: t("计划", "Plan"), notes: t("笔记", "Notes"), data: t("重要数据", "Key data"),
};
const kinds = {
  input: t("要求", "Request"), steer: t("引导", "Steering"), supplement: t("补充要求", "Additional request"),
  run: t("轮次", "Turn"), tool: t("工具", "Tool"), child: t("子任务", "Subtask"), decision: t("确认", "Confirmation"),
  node: t("节点", "Node"), report: t("行星报告", "Planet report"), plan: sections.plan, notes: sections.notes, data: sections.data,
  acceptance: t("验收记录", "Acceptance record"),
  followup: t("只读补查", "Read-only follow-up"), decision_request: t("恒星请求人工决定", "Decision requested by the star"),
};
const authors = { user: t("用户", "User"), core: "Core", model: t("模型", "Model") };
const groups = {
  requirements: t("任务要求", "Task requirements"), delivery: t("行星交付", "Planet deliveries"),
  acceptance: t("验收结果", "Acceptance results"), decision: t("人工决定", "Human decisions"),
  records: t("计划与笔记", "Plan and notes"), execution: t("执行细节", "Execution details"),
};
type Group = keyof typeof groups;
const groupFor: Record<TaskNotebookItem["kind"], Group> = {
  input: "requirements", steer: "requirements", supplement: "requirements", node: "delivery", report: "delivery",
  acceptance: "acceptance", followup: "acceptance", decision_request: "decision", decision: "decision",
  run: "execution", tool: "execution", child: "execution", notes: "records", plan: "records", data: "records",
};

function action(label: string, click: () => void) {
  const button = element("button", label, "quiet");
  button.type = "button";
  button.onclick = click;
  return button;
}

function planText(text: string) {
  const body = element("div", "", "notebook-text");
  for (const line of text.split(/\r?\n/)) {
    const match = line.match(/^\s*(?:[-*+]\s+)?\[([ xX/~?-])\]\s+(.+)$/);
    if (!match) {
      body.append(element("div", line || "\n"));
      continue;
    }
    const [, marker, task] = match;
    const [state, label] = marker === " " ? ["todo", t("待办", "To do")]
      : /[xX]/.test(marker) ? ["done", t("已完成", "Done")]
      : marker === "?" ? ["verify", t("待核验", "To verify")] : ["active", t("进行中", "In progress")];
    const row = element("div", "", "notebook-step");
    row.append(element("span", label, state), element("span", task));
    body.append(row);
  }
  return body;
}

function entry({ author, kind, seq, version, text }: TaskNotebookItem) {
  const row = element("li", "", "notebook-entry");
  row.dataset.kind = kind;
  row.dataset.author = author;
  const meta = element("div", "", "notebook-meta");
  meta.append(element("strong", authors[author] + " · " + kinds[kind], author), element("span", "#" + seq + " · v" + version));
  row.append(meta);
  if (kind === "plan") row.append(element("p", t("状态由模型标记。实际执行情况请看「进度」。",
    "The model marks these steps. See Progress for execution records."), "notebook-note"));
  if (kind === "followup") row.append(element("p", t("仅供补充依据，原交付和审查决定保持不变。",
    "Supporting information only. The delivery and review decision are unchanged."), "notebook-note"));
  const body = kind === "plan" ? planText(text) : element("div", text, "notebook-text");
  if (text.length > 480 || text.split("\n").length > 10) {
    const details = element("details");
    details.append(element("summary", [...text].slice(0, 86).join("").trim() + "…"), body);
    row.append(details);
  } else row.append(body);
  return row;
}

function entries(page: TaskNotebookPage, workflow: boolean, preferred?: Group) {
  // The cursor counts fragments. Join adjacent parts of one record for display only.
  const joined: TaskNotebookItem[] = [];
  for (const item of page.items) {
    const previous = joined.at(-1);
    if (previous && previous.seq === item.seq && previous.kind === item.kind && previous.version === item.version) previous.text += item.text;
    else joined.push({ ...item });
  }
  if (!workflow || !["overview", "requirements", "progress"].includes(page.section)) {
    const list = element("ul");
    list.append(...joined.map(entry));
    return list;
  }
  // Keep Core's page boundaries. Group only fragments visible on this page.
  const result = element("div", "", "notebook-groups");
  for (const key of Object.keys(groups) as Group[]) {
    const rows = joined.filter(row => groupFor[row.kind] === key);
    if (!rows.length) {
      if (key === preferred && joined.length) result.prepend(element("p", groups[key] + t(" · 本页没有可见记录。", " · No visible records on this page."), "notebook-note"));
      continue;
    }
    const details = element("details");
    details.open = preferred ? preferred === key : key !== "execution";
    const list = element("ul");
    list.append(...rows.map(entry));
    details.append(element("summary", groups[key]), list);
    if (preferred === key) result.prepend(details);
    else result.append(details);
  }
  return result;
}

export function createTaskNotebook(session: ThreadSession, inspector: ReturnType<typeof createInspector>) {
  const trigger = document.getElementById("notebook-trigger")!;
  const panel = document.getElementById("task-notebook")!;
  const records = document.getElementById("workflow-records")!;
  const decision = document.getElementById("workflow-request")!;
  const available = () => inspector.available() && !!session.root && session.root.tree_id === session.selectedTree
    && !session.loading && session.caughtUp && !session.deleteBlocked && !session.isRemoved(session.selectedTree)
    && session.allows("read_task_notebook") && (!session.workflowTree || session.supports("workflows"));
  let sync: (() => void) | undefined;
  let showRequests: (() => void) | undefined;
  let showGroup: ((group: Group) => void) | undefined;
  let graph: WorkflowSnapshot | undefined;
  const supplement = createWorkflowSupplement(session, available);

  function canInspect() {
    return session.workflowTree && graph?.tree_id === session.selectedTree && graph.workspace === session.workspace
      && session.connection.status === "connected" && session.connection.negotiated.instance_id === graph.instance_id && available();
  }
  function inspect(origin: HTMLElement, group: Group) {
    if (!canInspect() || origin.hidden) return;
    if (!sync) open(origin);
    showGroup?.(group);
  }
  for (const group of ["requirements", "delivery", "acceptance"] as const) {
    const button = action(groups[group], () => inspect(button, group));
    button.setAttribute("aria-controls", "task-notebook");
    records.append(button);
  }
  decision.textContent = t("查看问题、依据和拟改范围", "Review issue, evidence and scope");
  decision.onclick = () => inspect(decision, "decision");

  trigger.onclick = () => {
    if (sync) return inspector.hide(true);
    open(trigger);
  };
  supplement.trigger.onclick = () => {
    if (!sync) open(supplement.trigger);
    showRequests?.();
  };

  function open(origin: HTMLElement) {
    if (!available() || session.connection.status !== "connected") return;
    const ack = session.connection.negotiated;
    const sameSelection = session.selectionGuard();
    const tabs = element("div", "", "notebook-tabs");
    tabs.setAttribute("role", "tablist");
    tabs.setAttribute("aria-label", title);
    const body = element("div", "", "notebook-page");
    body.id = "notebook-page";
    body.setAttribute("role", "tabpanel");
    body.tabIndex = 0;
    const status = element("p", "", "notebook-note");
    status.setAttribute("role", "status");
    const content = element("div");
    body.append(status, content);
    let section: Section = "overview";
    let preferred: Group | undefined;
    let head = session.root!.head_seq;
    let version: string | undefined;
    let offsets = [0];
    let request = 0;
    let timer: number | undefined;

    function clear(message: string) {
      if (content.contains(document.activeElement)) body.focus();
      content.replaceChildren();
      body.scrollTop = 0;
      status.classList.remove("sc-busy");
      status.textContent = message;
    }

    async function load() {
      window.clearTimeout(timer);
      const token = ++request;
      const params = { workspace: session.workspace, tree_id: session.selectedTree, head_seq: head, section, offset: offsets.at(-1)! };
      const current = () => token === request && available() && sameSelection() && session.root!.head_seq === params.head_seq;
      clear(t("正在读取…", "Loading…"));
      status.classList.add("sc-busy");
      try {
        const page = await read_task_notebook({ params, ack, current });
        if (!current()) return;
        if (version !== undefined && page.version !== version) throw { code: "invalid_result" };
        version = page.version;
        status.classList.remove("sc-busy");
        status.textContent = page.items.length ? "" : t("此分区暂无可见记录。", "No records to show in this section.");
        content.append(entries(page, session.workflowTree, preferred));
        const next = page.next_offset;
        if (next !== undefined || offsets.length > 1) {
          const pager = element("div", "", "notebook-pager");
          const previous = action(t("上一页", "Previous"), () => { offsets.pop(); void load(); });
          previous.disabled = offsets.length === 1;
          const more = action(t("下一页", "Next"), () => { offsets.push(next!); void load(); });
          more.disabled = next === undefined;
          pager.append(previous, element("span", t("第 " + offsets.length + " 页", "Page " + offsets.length)), more);
          content.append(pager);
        }
      } catch {
        if (!current()) return;
        clear(t("暂时无法读取任务记录。", "Task notebook is unavailable."));
        content.append(action(t("重新读取", "Retry"), () => select(section, preferred)));
      }
    }

    function select(key: Section, group?: Group) {
      section = key;
      preferred = group;
      offsets = [0];
      version = undefined;
      buttons.forEach((button, index) => {
        const selected = notebookSections[index] === key;
        button.setAttribute("aria-selected", String(selected));
        button.tabIndex = selected ? 0 : -1;
        if (selected) {
          body.setAttribute("aria-labelledby", button.id);
          button.focus();
        }
      });
      void load();
    }

    const buttons = notebookSections.map((key, index) => {
      const button = action(sections[key], () => select(key));
      button.id = "notebook-" + key;
      button.setAttribute("role", "tab");
      button.setAttribute("aria-controls", body.id);
      button.onkeydown = event => {
        const count = notebookSections.length;
        const target = event.key === "Home" ? 0 : event.key === "End" ? count - 1
          : event.key === "ArrowLeft" ? (index + count - 1) % count : event.key === "ArrowRight" ? (index + 1) % count : -1;
        if (target < 0) return;
        event.preventDefault();
        select(notebookSections[target]);
      };
      return button;
    });
    tabs.append(...buttons);
    const editor = session.workflowTree ? supplement.mount() : undefined;
    if (editor) {
      panel.append(editor.element);
      showGroup = group => select(group === "requirements" ? "requirements" : "progress", group);
      showRequests = () => {
        select("requirements");
        editor.focus();
      };
    }
    panel.append(tabs, body);
    inspector.show(panel, origin, title, () => {
      ++request;
      window.clearTimeout(timer);
      sync = undefined;
      showRequests = undefined;
      showGroup = undefined;
      editor?.close();
      content.replaceChildren();
      panel.replaceChildren();
    });
    sync = () => {
      if (trigger.hidden || !sameSelection()) return inspector.hide();
      if (head === session.root!.head_seq) return;
      // Purge on every advance, including live deltas, but only reread a settled head.
      head = session.root!.head_seq;
      ++request;
      offsets = [0];
      version = undefined;
      window.clearTimeout(timer);
      clear(t("会话正在更新…", "Conversation is updating…"));
      timer = window.setTimeout(load, 300);
    };
    if (origin === trigger) select(section);
  }

  function updateRecords() {
    records.hidden = !canInspect();
    decision.hidden = records.hidden || graph?.pending?.reason !== "supervisor_request";
    if (decision.hidden && document.activeElement === decision || records.hidden && records.contains(document.activeElement)) {
      document.getElementById("runs-title")!.focus({ preventScroll: true });
    }
  }

  function update() {
    trigger.hidden = !available();
    sync?.();
    supplement.update();
    updateRecords();
  }
  function progress(view: WorkflowSnapshot | undefined, reload: () => void) {
    graph = view;
    supplement.progress(view, reload);
    updateRecords();
  }
  const { workflowFinished, updateBlockers } = supplement;
  return Object.assign(update, { progress, workflowFinished, updateBlockers });
}
