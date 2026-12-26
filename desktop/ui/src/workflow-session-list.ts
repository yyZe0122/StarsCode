import { bindContextMenu, menuButton } from "./context-menu";
import { moveToTrash } from "./archived-sessions";
import { locale, t } from "./i18n";
import { modelCaption, projectName, sessionMenuLabel, updated } from "./navigation";
import { newestFirst, type ThreadSession } from "./session";
import type { createSessionActions } from "./session-actions";
import { iconButton, iconReason, starIcon } from "./star-icons";
import { element } from "./turn";
import type { WorkflowRef, WorkflowSessionSummary as Row } from "./types";
import type { WorkflowPages } from "./workflow-runs";
import { ended, needsAttention } from "./workflow-summaries";
import "./workflow-session-list.css";

const labels = {
  waiting: t("待处理", "Pending"), lost_run: t("失租待裁决", "Lost turn"),
  needs_decision: t("待决策", "Decision needed"), unknown: t("待核实", "Unverified"),
  running: t("执行中", "Running"), between_turns: t("等待下一轮", "Between turns"),
  completed: t("已完成", "Completed"), terminated: t("已终止", "Terminated"),
};
const icons = { running: "activity", between_turns: "workflow", waiting: "bell", lost_run: "clock",
  needs_decision: "issues", unknown: "info", completed: "check", terminated: "close" } as const;
const project = (row: Row) => row.project_id ?? row.workspace_key;
const root = (row: Row) => row.project_root || row.workspace;
const count = (value: number) => value.toLocaleString(locale);

function byId<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

export function createWorkflowSessionList(session: ThreadSession,
  actions: ReturnType<typeof createSessionActions>["workflowActions"],
  prepare: (ref: WorkflowRef, workspace: string, name: string) => void,
  refresh: () => void, more: (view: "ended" | "archived") => void, filterChains?: (archived: boolean) => void) {
  const sidebar = byId("runs-list");
  const home = byId("tasks-list");
  const search = byId<HTMLInputElement>("runs-search");
  const filter = byId<HTMLButtonElement>("tasks-filter");
  filter.dataset.visualHint = "";
  const archive = iconButton(byId("stars-archive"), "archive", t("查看已归档星链和任务", "View archived chains and tasks"));
  const refreshHome = iconButton(byId("tasks-refresh"), "refresh", t("刷新任务", "Refresh tasks"));
  const badge = byId("workflow-pending");
  const seen = new Map<string, bigint>();
  const collapsed = new Set<string>();
  const searchCollapsed = new Set<string>();
  let origin = "";
  let local = false;
  let archived = false;
  let loadedArchives = false;
  let query = "";
  let draw = () => {};

  filter.onclick = () => { local = !local; draw(); };
  refreshHome.onclick = refresh;
  function filterList() {
    query = search.value.trim().toLocaleLowerCase(locale);
    searchCollapsed.clear();
    archive.setAttribute("aria-pressed", String(archived));
    byId("runs-heading").textContent = archived ? t("已归档任务", "Archived tasks") : t("任务", "Tasks");
    filterChains?.(archived);
    draw();
  }
  function resetFilter() {
    if (!search.value && !archived) return;
    search.value = "";
    archived = false;
    filterList();
  }
  archive.onclick = () => {
    archived = !archived;
    filterList();
    if (archived && !loadedArchives) more("archived");
  };
  search.oninput = filterList;
  search.onkeydown = event => {
    if (event.key !== "Escape" || event.isComposing || event.keyCode === 229 || !search.value) return;
    event.preventDefault();
    event.stopPropagation();
    search.value = "";
    filterList();
  };

  const unavailableReason = (allowed: boolean) => session.connection.status !== "connected"
    ? t("已离线，记录可能已过期。", "Offline. Records may be out of date.")
    : !allowed ? t("需要会话和工作流权限。", "Session and workflow access required.") : "";

  function notice(pages: WorkflowPages, allowed: boolean) {
    loadedArchives = !!pages.archived.pages;
    // Refresh can begin before a new page is ready to replace the old list.
    if (pages.active.loading || !allowed) home.querySelector(".overview-empty")?.remove();
    const unavailable = unavailableReason(allowed);
    const text = (views: (keyof WorkflowPages)[]) => {
      const items = views.map(view => pages[view]);
      return unavailable || [
        items.some(page => page.failed) && t("读取失败，请刷新重试。", "Couldn’t load. Refresh to retry."),
        items.some(page => page.partial) && t("部分记录不可读。", "Some records are unavailable."),
        items.some(page => page.loading) ? t("读取中…", "Loading…")
          : items.some(page => page.next) && t("尚未列全。", "More available."),
        query && views.some(view => view !== "active") && t("仅搜索已加载项。", "Searching loaded items only."),
      ].filter(Boolean).join(" ");
    };
    byId("tasks-notice").textContent = text(["active"]);
    byId("runs-notice").textContent = text(archived ? ["archived"] : ["active", "ended"]);
    refreshHome.setAttribute("aria-busy", String(allowed && pages.active.loading));
    refreshHome.disabled = !allowed;
    search.disabled = archive.disabled = !allowed && !session.supports("workflows");
    iconReason(refreshHome, unavailable);
  }

  function render(pages: WorkflowPages, summaries: Map<string, Row>, allowed: boolean, current: (row: Row, writing: boolean) => boolean) {
    const all = [...summaries].sort(newestFirst<Row>(true)).map(([, row]) => row);
    const tasks = [...summaries].filter(([, row]) => !ended(row.status) && !row.archived_at)
      .sort(newestFirst<Row>(false)).map(([, row]) => row);
    const projects = new Map<string, Set<string>>();
    for (const row of all) {
      const name = projectName(root(row));
      if (!projects.has(name)) projects.set(name, new Set());
      projects.get(name)!.add(project(row));
    }
    const projectLabel = (row: Row) => {
      const path = root(row);
      const name = projectName(path);
      return projects.get(name)!.size > 1 ? path : name;
    };
    const pending = tasks.filter(row => needsAttention(row.status)).length;
    badge.hidden = !pending;
    badge.textContent = pending ? count(pending) : "";
    badge.setAttribute("aria-label", t("待处理 ", "Pending · ") + count(pending));

    function item(row: Row, detailed = false) {
      const { tree_id: id, title, status, workflow_name, workflow_ref: ref, workspace } = row;
      const line = element("li", "", "workflow-session");
      const button = element("button", "", "quiet run-link");
      button.dataset.visualHint = "";
      const cleaned = row.worktree_state === "cleaned";
      const branch = [row.branch, cleaned && t("已清理 · 只读", "Cleaned · Read-only")].filter(Boolean).join(" · ");
      const state = element("span", "", "session-indicator");
      state.dataset.state = status;
      state.append(starIcon(icons[status]));
      state.title = (allowed ? "" : t("上次 · ", "Last · ")) + labels[status];
      const time = element("time");
      updated(time, row.archived_at || row.updated_at);
      const selected = session.selectedTree === id && session.workflowTree;
      const previous = seen.get(id);
      const unread = !selected && previous !== undefined && previous < BigInt(row.head_seq);
      const pin = row.pinned_at && t("已置顶", "Pinned");
      const model = element("span", "", "chat-model");
      const modelRef = !detailed && session.showSessionModels ? session.sidebarModel(workspace, row) : undefined;
      const modelTitle = modelCaption(model, modelRef, !allowed);
      button.value = id;
      button.title = [title, workflow_name, [projectLabel(row), branch].filter(Boolean).join(" · "), state.title, pin,
        modelTitle, unread && t("有新动态", "New activity"), time.title].filter(Boolean).join("\n");
      button.setAttribute("aria-label", button.title);
      button.setAttribute("aria-current", String(selected));
      button.disabled = !allowed;
      button.classList.toggle("unread", unread);
      button.append(state);
      if (pin) button.append(starIcon("pin"));
      const caption = element("bdi", title);
      if (!detailed) caption.append(element("span", workflow_name, "chat-workflow"), model);
      button.append(caption);
      if (detailed) {
        button.append(element("bdi", workflow_name, "flow-name"),
          element("bdi", [projectLabel(row), branch].filter(Boolean).join(" · "), "flow-project"),
          element("span", state.title, "flow-status"));
      } else if (branch) button.append(element("bdi", branch, "flow-branch"));
      button.append(time);
      line.dataset.group = needsAttention(status) ? "attention" : ended(status) ? "ended" : "running";
      const { connection } = session;
      const offline = connection.status !== "connected";
      const more = menuButton(sessionMenuLabel(offline) + " · " + title);
      const quick = element("div", "", "run-quick");
      const visible = (writing: boolean) => line.isConnected && !line.closest("[hidden]") && current(row, writing);
      const menu = () => {
        const result = actions(row, visible);
        if (!result.open) return result;
        if (ref && !cleaned) {
          result.items.splice(1, 0, { label: t("准备同类任务", "Prepare a similar task"),
            disabled: session.allows("workflow_start") ? "" : t("需要启动权限", "Launch permission required"),
            run: () => {
              if (result.current() && session.allows("workflow_start")) prepare(ref, workspace, workflow_name);
            } });
        }
        return result;
      };
      button.onclick = () => menu().open?.();
      if (!row.archived_at && ended(status)) {
        const label = t("归档会话 · ", "Archive · ") + title;
        const archive = iconButton(element("button", "", "quiet icon"), "archive", label);
        const readOnly = cleaned ? t("工作树已清理，只能查看。", "Cleaned worktree. Read-only.")
          : t("当前目录不可写或权限不足。", "Directory is read-only or access is missing.");
        const availability = (reason: string) => {
          archive.disabled = !!reason;
          iconReason(archive, reason);
        };
        function check() {
          if (!allowed || cleaned || !session.canManage(workspace)) return availability(readOnly);
          const target = menu();
          availability(target.archive ? "" : target.items.find(item => item.label === moveToTrash)?.disabled
            || t("会话已变化，请刷新后重试。", "Conversation changed. Refresh to retry."));
        }
        availability(allowed && !cleaned && session.canManage(workspace) ? "" : readOnly);
        line.addEventListener("pointerenter", check);
        line.addEventListener("focusin", check);
        archive.onclick = event => {
          if (event.detail <= 1) menu().archive?.();
          check();
        };
        quick.append(archive);
      }
      more.disabled = !allowed && !offline;
      if (!allowed) iconReason(more, unavailableReason(allowed));
      quick.append(more);
      line.append(button, quick);
      bindContextMenu(line, () => offline ? {
        titleFrom: button, items: [{ label: t("关闭", "Close"), run() {} }],
        current: () => session.connection === connection && !session.isRemoved(id),
      } : { ...menu(), titleFrom: button }, more);
      return line;
    }

    function overview() {
      const key = local && (session.projectFor(origin)?.project_id ?? session.directoryKey(origin));
      filter.hidden = !origin;
      filter.setAttribute("aria-pressed", String(local));
      filter.textContent = local ? projectName(session.projectFor(origin)?.project_root || origin) : t("全部项目", "All projects");
      filter.title = local ? t("查看全部项目", "Show all projects")
        : t("只看进入群星时的项目 · ", "Only show the original Agent project · ") + origin;
      filter.setAttribute("aria-label", filter.title);
      const visible = local ? tasks.filter(row => project(row) === key) : tasks;
      const complete = allowed && pages.active.pages && !pages.active.loading && !pages.active.next
        && !pages.active.partial && !pages.active.failed;
      if (!visible.length && complete && home.querySelector(".overview-empty")?.getAttribute("data-project") === String(key)) return;
      home.replaceChildren();
      for (const attention of [true, false]) {
        const group = visible.filter(row => needsAttention(row.status) === attention);
        if (!group.length) continue;
        const label = attention ? t("待处理", "Pending") : group.some(row => row.status === "between_turns")
          ? t("进行中的任务", "Active tasks") : t("正在执行", "Running");
        const list = element("ul");
        for (const row of group) list.append(item(row, true));
        const heading = element("h3");
        heading.dataset.group = attention ? "attention" : "running";
        heading.append(starIcon(attention ? "bell" : "activity"), (allowed ? "" : t("上次 · ", "Last · ")) + label,
          element("span", count(group.length)));
        home.append(heading, list);
      }
      if (visible.length || !complete) return;
      const empty = element("div", "", "overview-empty");
      empty.dataset.project = String(key);
      const browse = element("button", "", "primary");
      browse.append(starIcon("workflow"), t("选择星链", "Choose a chain"));
      browse.onclick = () => {
        if (byId("navigation").hidden) byId("expand").click();
        if (byId("workflows-directory").hidden) byId("manage-workflows").click();
        resetFilter();
        search.focus();
      };
      const start = element("button", t("从预设开始", "Start from a preset"), "quiet start-from-preset");
      start.setAttribute("aria-haspopup", "menu");
      const actions = element("div", "", "line");
      actions.append(browse, start);
      const sky = element("div", "", "chain-orbits");
      sky.setAttribute("aria-hidden", "true");
      sky.append(starIcon("star"), starIcon("planet"), starIcon("planet"));
      empty.append(sky, element("strong", local ? t("当前项目暂无活动任务。", "No active tasks in this project.")
        : t("暂无待处理或正在执行的任务。", "No tasks need attention or are running.")),
        element("p", t("选择一条星链，或从预设中挑选分工，再指定运行项目。",
          "Choose a chain or explore preset roles, then select a project to run it in.")), actions);
      home.append(empty);
    }

    function history() {
      const groups = new Map<string, Row[]>();
      const matches = all.filter(row => !query || [row.title, row.tree_id, row.workspace, row.branch, root(row),
        row.workflow_name, row.workflow_ref?.workflow_id].some(value => value?.toLocaleLowerCase(locale).includes(query)));
      for (const row of matches) {
        if (!!row.archived_at !== archived) continue;
        const key = project(row);
        if (!groups.has(key)) groups.set(key, []);
        groups.get(key)!.push(row);
      }
      sidebar.replaceChildren();
      const folded = query ? searchCollapsed : collapsed;
      function section(title: string, rows: Row[], key: string) {
        const head = element("button", "", "quiet run-group");
        head.dataset.visualHint = "";
        const open = !folded.has(key);
        head.setAttribute("aria-expanded", String(open));
        head.title = root(rows[0]);
        head.append(starIcon("chevron"), element("bdi", title));
        const waiting = rows.filter(row => needsAttention(row.status)).length;
        if (waiting) {
          const mark = element("span", count(waiting), "run-attention");
          mark.setAttribute("aria-label", t("待处理 ", "Pending · ") + count(waiting));
          head.append(mark);
        }
        const list = element("ul");
        list.hidden = !open;
        for (const row of rows) list.append(item(row));
        head.onclick = () => {
          const expand = list.hidden;
          list.hidden = !expand;
          head.setAttribute("aria-expanded", String(expand));
          if (expand) folded.delete(key);
          else folded.add(key);
        };
        sidebar.append(head, list);
        return list;
      }
      function loadMore(view: "ended" | "archived", host: HTMLElement) {
        const page = pages[view];
        if (!page.next && !page.failed) return;
        const button = element("button", page.failed ? t("重试", "Retry") : t("加载更多", "Load more"), "quiet more");
        button.disabled = !allowed || page.loading;
        button.onclick = () => more(view);
        host.append(button);
      }
      for (const [key, rows] of groups) section(projectLabel(rows[0]), rows, JSON.stringify([archived, key]));
      if (!groups.size && (!byId("runs-notice").textContent || query)) {
        sidebar.append(element("p", query ? t("无匹配任务", "No matching tasks")
          : archived ? t("暂无已归档任务", "No archived tasks") : t("暂无任务", "No tasks yet"), "stars-status"));
      }
      loadMore(archived ? "archived" : "ended", sidebar);
    }

    draw = () => {
      const focused = document.activeElement;
      const host = sidebar.contains(focused) ? sidebar : home.contains(focused) ? home : undefined;
      const id = focused?.closest(".workflow-session")?.querySelector<HTMLButtonElement>(".run-link")?.value;
      notice(pages, allowed);
      overview();
      history();
      if (id && host && !host.closest("[hidden]")) {
        Array.from(host.querySelectorAll<HTMLButtonElement>(".run-link")).find(button => button.value === id)?.focus({ preventScroll: true });
      }
    };
    draw();
  }

  return { render, notice, resetFilter,
    enter(path: string) { origin = path; local = false; },
    clear() { seen.clear(); collapsed.clear(); resetFilter(); },
    viewed(id: string, head: string) { seen.set(id, BigInt(head)); },
    get archived() { return archived; } };
}
