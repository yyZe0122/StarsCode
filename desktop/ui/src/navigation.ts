import { t, locale } from "./i18n";
import { agentNames, showAgent, statusNames } from "./agent-mark";
import { moveToTrash, trashTitle } from "./archived-sessions";
import { workspacePathKey, type NavigationList, type SessionEntry, type ThreadSession } from "./session";
import { confirmWorktreeCleanup, openWorktreePicker, worktreeLabel } from "./workspace-picker";
import "./navigation.css";
import { iconButton, starIcon } from "./star-icons";
import { element } from "./turn";
import type { WorkspaceProject, WorkspaceSummary } from "./types";

function byId<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

export function projectName(path: string) {
  return path.split(/[\\/]/).filter(Boolean).pop() || path;
}

export function shortId(id: string) {
  return `${id.slice(0, 6)}…${id.slice(-4)}`;
}

const fullTime = new Intl.DateTimeFormat(locale, { dateStyle: "short", timeStyle: "medium", hour12: false });
const clock = new Intl.DateTimeFormat(locale, { hour: "2-digit", minute: "2-digit", hour12: false });
const day = new Intl.DateTimeFormat(locale, { month: "2-digit", day: "2-digit" });

function updated(time: HTMLTimeElement, at: string) {
  time.dateTime = at;
  const date = new Date(at);
  time.title = fullTime.format(date);
  time.textContent = (date.toDateString() === new Date().toDateString() ? clock : day).format(date);
}

function projectRow(open: (path: string) => void, create: (path: string) => void) {
  const item = element("li");
  const button = element("button", "", "quiet project-row");
  const name = element("span", "", "nav-name");
  const count = element("span", "", "tree-count");
  const time = element("time");
  const tools = element("div", "", "project-actions");
  const add = iconButton(element("button", "", "quiet icon"), "plus", t("新对话", "New conversation"));
  button.setAttribute("aria-expanded", "false");
  button.onclick = () => open(button.value);
  add.onclick = () => create(button.value);
  button.append(starIcon("chevron"), name, count);
  tools.append(add);
  item.className = "project-line";
  item.append(button, tools);
  function update(row: WorkspaceSummary) {
    updated(time, row.updated_at);
    name.textContent = projectName(row.workspace);
    button.value = row.workspace;
    add.setAttribute("aria-label", add.title + " · " + row.workspace);
    count.textContent = row.tree_count.toLocaleString(locale);
    button.title = row.workspace;
    const summary = t(`${count.textContent} 个会话`, `Conversations · ${count.textContent}`);
    button.setAttribute("aria-label", [row.workspace, summary, time.title].join(" · "));
  }
  return { item, update };
}

function sessionRow(id: string, open: (id: string) => void, session: ThreadSession) {
  const item = element("li");
  const button = element("button", "", "quiet session-row");
  const name = element("span", "", "nav-name");
  const time = element("time");
  button.value = id;
  button.onclick = () => open(id);
  const info = element("span", "", "session-status");
  const agent = element("span");
  const state = element("span", "", "state");
  info.append(agent, state);
  button.append(name, time, info);

  const mark = element("span", "", "pinned-mark");
  mark.append(starIcon("pin"));
  name.before(mark);
  const tools = element("div", "", "session-quick");
  const pin = iconButton(element("button", "", "quiet"), "pin", t("置顶", "Pin"));
  const archive = iconButton(element("button", "", "quiet"), "archive", moveToTrash);
  pin.dataset.action = "pin";
  archive.dataset.action = "archive";
  tools.append(pin, archive);
  item.append(button, tools);

  function update(row: SessionEntry) {
    updated(time, row.updated_at);
    name.textContent = "title" in row ? row.title : shortId(id);
  }
  function sync() {
    const status = session.statusFor(id);
    const offline = session.connection.status !== "connected";
    const stale = offline || (session.selectedTree === id ? !session.caughtUp : session.sessions?.stale);
    const unresolved = session.unresolvedTree(id);
    const canPin = session.canManage();
    const pinned = session.supports("core") && !!session.pinnedAt(id);
    const busy = status?.state === "running" || status?.state === "waiting";
    button.disabled = offline;
    mark.hidden = !pinned;
    pin.hidden = !canPin || busy || unresolved;
    pin.title = pinned ? t("取消置顶", "Unpin") : t("置顶", "Pin");
    pin.setAttribute("aria-pressed", String(pinned));
    pin.setAttribute("aria-label", pin.title + " · " + name.textContent);
    archive.hidden = !session.canManage();
    archive.title = unresolved ? moveToTrash + t(" · 先核实失租轮次", " · Verify lost turn first") : moveToTrash;
    archive.setAttribute("aria-label", archive.title + " · " + name.textContent);
    tools.hidden = pin.hidden && archive.hidden;
    const current = unresolved ? "unresolved" : status?.state;
    info.hidden = !current || current === "completed" || current === "cancelled";
    let detail = "";
    if (current) {
      showAgent(agent, status?.agent);
      const text = (stale && !unresolved ? t("上次 · ", "Last · ") : "") + statusNames[current];
      state.dataset.state = current;
      if (state.textContent !== text) state.textContent = text;
      detail = [status && agentNames[status.agent], text].filter(Boolean).join(" · ");
    }
    const shortcut = !session.worktreeCleaned && session.supports("core") ? t("F2 重命名", "F2 Rename") : "";
    if (shortcut) button.setAttribute("aria-keyshortcuts", "F2");
    else button.removeAttribute("aria-keyshortcuts");
    button.setAttribute("aria-label", [name.textContent, pinned && t("已置顶", "Pinned"), detail, id, time.title, shortcut]
      .filter(Boolean).join(" · "));
  }
  return { item, update, sync };
}

function listView<T extends { updated_at: string }>(section: string, label: string,
  load: (more: boolean) => void, row: (key: string) => { item: HTMLLIElement; update: (data: T) => void; sync?(): void }) {
  const panel = byId(section);
  const rows = panel.querySelector("ul")!;
  const viewport = rows.closest<HTMLElement>(".nav-scroll")!;
  const rendered = new Map<string, ReturnType<typeof row>>();
  const status = panel.querySelector("p")!;
  const refresh = byId<HTMLButtonElement>("project-refresh");
  const next = panel.querySelector<HTMLButtonElement>(".more")!;
  const source = panel.querySelector<HTMLButtonElement>("#session-source");
  let shown: Map<string, T> | undefined;
  let current: NavigationList<T> | null = null;
  next.onclick = () => { if (current && !current.busy) load(!!current.next && current.failed !== "refresh"); };

  function render(list: NavigationList<T> | null, selected: string, offline: boolean, switchable = false) {
    panel.hidden = !list;
    current = list;
    const active = document.activeElement;
    const focused = active && rows.contains(active) ? active.closest("li") : null;
    const { top, bottom } = viewport.getBoundingClientRect();
    const inView = (node: Element) => {
      const rect = node.getBoundingClientRect();
      return rect.bottom > top && rect.top < bottom;
    };
    const anchor = focused && inView(focused) ? focused
      : viewport.scrollTop && shown !== list?.items ? Array.from(rows.children).find(inView) : null;
    const offset = anchor ? anchor.getBoundingClientRect().top - top : 0;
    if (shown !== list?.items) {
      for (const [key, view] of rendered) {
        if (list?.items.has(key)) continue;
        view.item.remove();
        rendered.delete(key);
      }
      let before = rows.firstElementChild;
      for (const [key, data] of list?.items ?? []) {
        let view = rendered.get(key);
        if (!view) {
          view = row(key);
          rendered.set(key, view);
        }
        if (shown?.get(key) !== data) view.update(data);
        // Move siblings around the focused row to preserve keyboard focus.
        if (view.item !== before && view.item !== focused) rows.insertBefore(view.item, before);
        before = view.item.nextElementSibling;
      }
      shown = list?.items;
    }
    if (!list) return;
    for (const [key, view] of rendered) {
      view.sync?.();
      const button = view.item.querySelector("button")!;
      if (section === "projects") {
        view.item.hidden = workspacePathKey(button.value) === workspacePathKey(selected);
        view.item.querySelectorAll("button").forEach(control => { control.disabled = offline; });
      } else button.setAttribute("aria-current", String(key === selected));
    }
    const size = list.items.size;
    next.disabled = offline;
    next.setAttribute("aria-disabled", String(offline || list.busy));
    if (!list.busy && !list.failed && !list.next && document.activeElement === next) refresh.focus({ preventScroll: true });
    next.hidden = !list.failed && !list.next && document.activeElement !== next;
    next.textContent = list.failed ? (locale === "zh-CN" ? `重试加载${label}` : `Retry loading ${label}`)
      : list.busy ? t("正在加载…", "Loading…")
      : (locale === "zh-CN" ? `加载更多${label}` : `Load more ${label}`);
    const notes: string[] = [];
    if (offline) notes.push(size ? t("连接中断，显示上次核实的会话。", "Disconnected. Showing last verified conversations.")
      : t("连接中断，无法核实会话列表。", "Disconnected. Cannot verify conversations."));
    if (list.busy && !size) notes.push(t("正在读取…", "Reading…"));
    if (list.failed) notes.push(locale === "zh-CN" ? `${label}读取失败。` : `Couldn’t load ${label}.`);
    if (list.partial) notes.push(t("部分记录无法读取。", "Some records could not be read."));
    if (list.truncated) notes.push(list.recent ? t("仅列出最近 50 个会话。", "Only the 50 most recent conversations are listed.")
      : t("未列全，仅对已加载项排序。", "Partial list. Only loaded items are sorted."));
    if (!size && !list.busy && !list.failed && !offline && (section !== "projects" || !selected)) {
      notes.push(list.partial
        ? (locale === "zh-CN" ? `未读到可用${label}。` : `Couldn’t read any usable ${label}.`)
        : (locale === "zh-CN" ? `暂无${label}。` : `No ${label} yet.`));
    }
    const notice = notes.join(t("", " "));
    if (status.textContent !== notice) status.textContent = notice;
    status.hidden = !notes.length;
    if (source) source.hidden = !(switchable && (list.failed || list.recent));
    if (focused && (!focused.isConnected || focused.hidden)) refresh.focus({ preventScroll: true });
    if (anchor?.isConnected && !anchor.hasAttribute("hidden")) {
      viewport.scrollTop += anchor.getBoundingClientRect().top - viewport.getBoundingClientRect().top - offset;
    }
  }
  return { render, sync: (id: string) => rendered.get(id)?.sync?.() };
}

function branchName(row: WorkspaceProject) {
  const kind = row.worktree_id ? "Worktree" : t("主目录", "Main directory");
  return [kind, row.branch, row.worktree_state === "cleaned" && t("已清理", "Cleaned")].filter(Boolean).join(" · ");
}

// Keep the server cursor per directory. Only the display groups loaded rows.
function groupedProjects(rows: Map<string, WorkspaceSummary>) {
  const groups = new Map<string, WorkspaceSummary>();
  for (const item of rows.values()) {
    const id = item.project_id ?? item.workspace_key;
    const group = groups.get(id);
    if (group) group.tree_count += item.tree_count;
    else groups.set(id, { ...item, workspace: item.project_root ?? item.workspace });
  }
  return groups;
}

export function createNavigation(session: ThreadSession, switchProject: (path: string) => void,
  newProjectThread: (path: string) => void, openTree: (id: string) => void, showBaseline: (trigger: HTMLElement) => void) {
  const toggle = byId<HTMLButtonElement>("project-toggle");
  toggle.prepend(starIcon("chevron"));
  const children = byId("project-children");
  const branches = element("div", "", "workspace-branches");
  const create = element("button", "+ " + worktreeLabel, "quiet worktree-new");
  create.setAttribute("aria-haspopup", "dialog");
  create.onclick = () => void openWorktreePicker(session, newProjectThread);
  const currentBranch = element("strong", "", "branch-name");
  const tools = element("div", "", "branch-tools");
  const diff = element("button", t("基线 Diff", "Baseline diff"), "quiet");
  diff.setAttribute("aria-controls", "diff-panel");
  diff.onclick = () => showBaseline(diff);
  const clean = element("button", t("安全清理", "Clean up"), "quiet");
  clean.setAttribute("aria-haspopup", "dialog");
  clean.onclick = () => confirmWorktreeCleanup(session);
  tools.append(diff, clean);
  branches.append(create, currentBranch, tools);
  children.prepend(branches);
  const siblings = element("div", "", "branch-siblings");
  children.append(siblings);
  const archived = element("button", t("归档 ›", "Archive ›"), "quiet archived-link");
  archived.title = trashTitle;
  archived.setAttribute("aria-label", trashTitle);
  archived.setAttribute("aria-haspopup", "dialog");
  archived.setAttribute("aria-controls", "settings-panel");
  archived.onclick = () => byId("settings-archived").click();
  children.append(archived);
  const viewport = children.closest(".nav-scroll")!;
  const refresh = iconButton(byId("project-refresh"), "refresh", t("刷新项目和会话", "Refresh projects and chats"));
  iconButton(byId("project"), "plus", t("打开项目", "Open project"));
  iconButton(byId("open-editor"), "editor", t("在外部编辑器中打开", "Open in external editor"));
  iconButton(byId("new-thread"), "plus", t("新对话", "New conversation"));
  function expand(open: boolean) {
    children.hidden = !open;
    toggle.setAttribute("aria-expanded", String(open));
  }
  toggle.onclick = () => expand(children.hidden);
  refresh.onclick = () => {
    if (!session.projects?.busy && !session.sessions?.busy) session.refreshRoots();
  };
  const source = byId<HTMLButtonElement>("session-source");
  const projects = listView<WorkspaceSummary>("projects", t("项目", "projects"),
    (more) => void session.loadProjects(more), () => projectRow(switchProject, newProjectThread));
  const sessions = listView<SessionEntry>("sessions", t("会话", "conversations"),
    (more) => void session.loadSessions(more), (id) => sessionRow(id, openTree, session));
  let path = "";
  source.onclick = () => {
    refresh.focus();
    void session.loadSessions(false, !session.sessions?.recent);
  };
  let tree = "";
  let loaded: Map<string, WorkspaceSummary> | undefined;
  let grouped = new Map<string, WorkspaceSummary>();
  let branchKey = "";
  function renderBranches(root: string, project: WorkspaceProject, offline: boolean) {
    const enabled = session.allows("root_worktree_create") || !!project.worktree_id;
    const changed = loaded !== session.projects?.items;
    if (changed) {
      loaded = session.projects?.items;
      grouped = loaded ? groupedProjects(loaded) : new Map();
    }
    projects.render(session.projects && { ...session.projects, items: grouped }, root, offline);
    branches.hidden = siblings.hidden = !enabled;
    children.classList.toggle("with-branches", enabled);
    if (!enabled) return;
    create.disabled = !session.allows("root_worktree_create");
    currentBranch.textContent = branchName(project);
    currentBranch.title = currentBranch.textContent + "\n" + session.workspace;
    tools.hidden = project.worktree_state !== "active";
    clean.disabled = diff.disabled = create.disabled;
    diff.title = [project.base_ref, project.base_oid].filter(Boolean).join(" · ");
    const key = [root, session.workspace, project.project_id, offline].join("\0");
    if (branchKey === key && !changed) return;
    branchKey = key;
    siblings.replaceChildren();
    const rows = Array.from(loaded?.values() ?? []).filter(row => project.project_id
      ? row.project_id === project.project_id : workspacePathKey(row.project_root ?? row.workspace) === workspacePathKey(root));
    function sibling(path: string, row: WorkspaceProject) {
      if (workspacePathKey(path) === workspacePathKey(session.workspace)) return;
      const button = element("button", "", "quiet branch-name");
      button.append(starIcon("chevron"), element("span", branchName(row), "nav-name"));
      button.title = branchName(row) + "\n" + path;
      button.disabled = offline;
      button.setAttribute("aria-expanded", "false");
      button.onclick = () => switchProject(path);
      siblings.append(button);
    }
    sibling(root, rows.find(row => !row.worktree_id) ?? {});
    for (const row of rows) if (row.worktree_id) sibling(row.workspace, row);
  }
  let sourceItems: Map<string, SessionEntry> | undefined;
  let chats = new Map<string, SessionEntry>();
  function render(workflows: boolean) {
    const { workspace, selectedTree, hasIndex, hasRecent } = session;
    const offline = session.connection.status !== "connected";
    refresh.hidden = !hasIndex && !(hasRecent && workspace);
    refresh.disabled = offline;
    refresh.setAttribute("aria-disabled", String(!!(session.projects?.busy || session.sessions?.busy)));
    byId("current-project").hidden = !workspace;
    archived.hidden = !workspace || !session.supports("core");
    const project = session.workspaceProject ?? {};
    const root = project.project_root ?? workspace;
    toggle.title = root;
    toggle.setAttribute("aria-label", root);
    byId("current-workspace").textContent = projectName(root);
    if (sourceItems !== session.sessions?.items) {
      sourceItems = session.sessions?.items;
      chats = new Map([...sourceItems ?? []].filter(([, item]) => (item.tree_kind ?? "agent") !== "workflow"));
    }
    byId("workflow-history").hidden = !workflows;
    byId("new-thread").hidden = workflows;
    byId("projects").classList.toggle("automations", workflows);
    const size = workflows || !sourceItems ? undefined : chats.size;
    const recent = session.sessions?.recent;
    const count = byId("count");
    count.textContent = size === undefined ? "" : size.toLocaleString(locale) + (session.sessions?.truncated ? "+" : "");
    count.title = recent ? t("最近会话", "Recent conversations") : t("已加载会话", "Loaded conversations");
    if (workspace !== path || selectedTree !== tree) expand(true);
    if (workspace !== path) viewport.scrollTop = 0;
    path = workspace;
    tree = selectedTree;
    renderBranches(root, project, offline);
    sessions.render(!workflows && session.sessions ? { ...session.sessions, items: chats } : null, selectedTree, offline, hasIndex && hasRecent && !session.worktreeCleaned);
    source.textContent = recent ? t("切回标题列表", "Show titles") : t("改看最近会话", "Show recent conversations");
    byId("manual-info").hidden = workflows || !workspace || session.connection.status !== "connected" || hasIndex || hasRecent;
  }
  return { render, expand: () => expand(true), syncSelected: () => sessions.sync(session.selectedTree) };
}
