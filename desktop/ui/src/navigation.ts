import { t, locale } from "./i18n";
import { agentNames, statusNames } from "./agent-mark";
import { bindContextMenu, copyItem, copyPath, menuButton, type MenuItem } from "./context-menu";
import { moveToTrash, trashTitle } from "./archived-sessions";
import { newestFirst, type NavigationList, type SessionEntry, type ThreadSession } from "./session";
import type { OpenTree } from "./session-actions";
import { confirmWorktreeCleanup, openWorktreePicker, worktreeLabel } from "./workspace-picker";
import "./navigation.css";
import { iconButton, iconReason, starIcon } from "./star-icons";
import { element } from "./turn";
import type { SessionState, SessionSummary, WorkspaceProject } from "./types";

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

export function updated(time: HTMLTimeElement, at: string) {
  time.dateTime = at;
  const date = new Date(at);
  time.title = fullTime.format(date);
  time.textContent = (date.toDateString() === new Date().toDateString() ? clock : day).format(date);
}

export function modelCaption(label: HTMLElement, ref: string | undefined, stale: boolean) {
  const last = stale ? t("上次 · ", "Last · ") : "";
  const key = ref ? last + ref.slice(ref.indexOf("/") + 1) : "";
  if (label.textContent !== key) label.textContent = key;
  label.title = ref ? last + t("模型 · ", "Model · ") + ref : "";
  return label.title;
}

export function sessionMenuLabel(offline: boolean) {
  return offline ? t("会话详情", "Conversation details") : t("会话操作", "Conversation actions");
}

function projectRow(create: (path: string) => void) {
  const item = element("li");
  const button = element("button", "", "quiet project-row");
  button.dataset.visualHint = "";
  const name = element("span", "", "nav-name");
  const count = element("span", "", "tree-count");
  const tools = element("div", "", "project-actions");
  const add = iconButton(element("button", "", "quiet icon"), "plus", t("新对话", "New conversation"));
  button.setAttribute("aria-expanded", "false");
  add.onclick = () => { if (button.isConnected) create(button.value); };
  button.append(starIcon("chevron"), name, count);
  tools.append(add);
  const line = element("div", "", "project-line");
  line.append(button, tools);
  item.append(line);
  return { item, line, button, tools, add, name, count };
}

type BindSession = (row: HTMLButtonElement, more: HTMLButtonElement, archive: HTMLButtonElement,
  pin: HTMLButtonElement, workspace: string) => void;

const statusIcons = {
  running: "activity", waiting: "bell", unresolved: "clock", failed: "issues",
  unknown: "info", completed: "check", cancelled: "close",
} as const satisfies Record<SessionState, Parameters<typeof starIcon>[0]>;

function sessionRow(id: string, workspace: string, open: OpenTree, session: ThreadSession, bind: BindSession) {
  const item = element("li");
  const button = element("button", "", "quiet session-row");
  button.dataset.visualHint = "";
  const name = element("span", "", "nav-name");
  const caption = element("span", "", "chat-caption");
  const agent = element("span", "", "chat-agent");
  const model = element("span", "", "chat-model");
  let indexed: SessionSummary | undefined;
  caption.append(name, agent, model);
  const time = element("time");
  button.value = id;
  button.onclick = () => {
    if (item.isConnected && session.sessionsFor(workspace)?.items.has(id)) open(id, { workspace });
  };
  const branch = element("span", "", "session-branch nav-name");
  const state = element("span", "", "session-indicator");
  state.setAttribute("aria-hidden", "true");
  button.append(state, caption, branch, time);

  const mark = element("span", "", "pinned-mark");
  mark.append(starIcon("pin"));
  caption.before(mark);
  const tools = element("div", "", "session-quick");
  const more = menuButton(sessionMenuLabel(false));
  const archive = iconButton(element("button", "", "quiet icon"), "archive", moveToTrash);
  const pin = iconButton(element("button", "", "quiet icon"), "pin", t("置顶", "Pin"));
  tools.append(archive, pin, more);
  item.append(button, tools);
  bind(button, more, archive, pin, workspace);

  function update(row: SessionEntry, branchLabel: string, unread: boolean) {
    indexed = "head_seq" in row ? row : undefined;
    if (time.dateTime !== row.updated_at) updated(time, row.updated_at);
    const text = "title" in row ? row.title : shortId(id);
    if (name.textContent !== text) name.textContent = text;
    if (branch.textContent !== branchLabel) branch.textContent = branchLabel;
    branch.hidden = !branchLabel;
    button.classList.toggle("unread", unread);
    button.setAttribute("aria-current", String(session.selectedTree === id
      && session.directoryKey(workspace) === session.directoryKey(session.workspace)));
    sync();
  }
  function sync() {
    const status = session.statusFor(id, workspace);
    const offline = session.connection.status !== "connected";
    const stale = offline || (session.selectedTree === id ? !session.caughtUp : session.sessionsFor(workspace)?.stale);
    state.classList.toggle("stale", !!stale);
    const unresolved = session.unresolvedTree(id, workspace);
    const pinned = !!session.pinnedAt(id, workspace);
    button.disabled = offline;
    mark.hidden = !pinned;
    more.title = sessionMenuLabel(offline);
    more.setAttribute("aria-label", more.title + " · " + name.textContent);
    const current = unresolved ? "unresolved" : status?.state;
    const busy = current === "running" || current === "waiting";
    archive.hidden = !session.canManage(workspace);
    archive.disabled = busy;
    archive.title = unresolved ? moveToTrash + t(" · 先核实失租轮次", " · Verify lost turn first")
      : busy ? t("请等待本轮结束后归档", "Wait for the turn to finish before archiving") : moveToTrash;
    archive.setAttribute("aria-label", archive.title + " · " + name.textContent);
    pin.hidden = archive.hidden || unresolved;
    pin.disabled = busy;
    const recent = session.selectedTree !== id && session.sessionsFor(workspace)?.recent;
    pin.title = busy ? t("请等待本轮结束后更改置顶", "Wait for the turn to finish before changing pins")
      : recent ? t("切换置顶", "Toggle pin")
      : pinned ? t("取消置顶", "Unpin") : t("置顶", "Pin");
    pin.setAttribute("aria-label", pin.title + " · " + name.textContent);
    if (recent) pin.removeAttribute("aria-pressed");
    else pin.setAttribute("aria-pressed", String(pinned));
    state.hidden = !current;
    const assistant = status ? agentNames[status.agent] : "";
    if (agent.textContent !== assistant) agent.textContent = assistant;
    const ref = session.showSessionModels && indexed ? session.sidebarModel(workspace, indexed) : undefined;
    const modelTitle = modelCaption(model, ref, !!stale);
    let detail = "";
    if (current) {
      const text = (stale && !unresolved ? t("上次 · ", "Last · ") : "") + statusNames[current];
      if (state.dataset.state !== current) {
        state.dataset.state = current;
        state.replaceChildren(starIcon(statusIcons[current]));
      }
      detail = [assistant, text].filter(Boolean).join(" · ");
    }
    state.title = detail;
    const shortcut = session.canManage(workspace) && !busy && !unresolved ? t("F2 重命名", "F2 Rename") : "";
    if (shortcut) button.setAttribute("aria-keyshortcuts", "F2");
    else button.removeAttribute("aria-keyshortcuts");
    button.title = [name.textContent, button.classList.contains("unread") && t("有新动态", "New activity"),
      pinned && t("已置顶", "Pinned"), detail, modelTitle, branch.textContent, workspace, time.title, shortcut].filter(Boolean).join(" · ");
    button.setAttribute("aria-label", button.title + " · " + id);
  }
  return { item, workspace, update, sync };
}

// Keep the focused row (including an inline title editor) mounted when
// another directory finishes loading or a pin changes the sort order.
function placeRows(host: HTMLElement, items: HTMLElement[]) {
  let before = host.firstElementChild;
  for (const item of items) {
    if (item !== before && !item.contains(document.activeElement)) host.insertBefore(item, before);
    before = item.nextElementSibling;
  }
}

function listNotice(list: NavigationList<{ updated_at: string }> | undefined | null, project = false) {
  if (!list) return "";
  const notes: string[] = [];
  if (list.busy && !list.items.size) notes.push(t("正在读取…", "Reading…"));
  if (list.failed) notes.push(project ? t("项目读取失败。", "Couldn’t load projects.") : t("会话读取失败。", "Couldn’t load conversations."));
  if (list.partial) notes.push(t("部分记录无法读取。", "Some records could not be read."));
  if (list.truncated) notes.push(list.recent ? t("仅列出最近 50 个会话。", "Only the 50 most recent conversations are listed.")
    : t("未列全，仅对已加载项排序。", "Partial list. Only loaded items are sorted."));
  return notes.join(t("", " "));
}

function pageButton(button: HTMLButtonElement, list: NavigationList<{ updated_at: string }> | undefined | null,
  offline: boolean, label: string) {
  button.hidden = !list?.failed && !list?.next;
  button.disabled = offline;
  button.setAttribute("aria-busy", String(!offline && !!list?.busy));
  button.setAttribute("aria-disabled", String(offline || !!list?.busy));
  button.textContent = list?.failed ? t("重试加载", "Retry loading ") + label
    : list?.busy ? t("正在加载…", "Loading…") : t("加载更多", "Load more ") + label;
}


function branchName(row: WorkspaceProject) {
  const kind = row.worktree_id ? "Worktree" : t("主目录", "Main directory");
  return [kind, row.branch, row.worktree_state === "cleaned" && t("已清理", "Cleaned")].filter(Boolean).join(" · ");
}

interface Directory extends WorkspaceProject {
  workspace: string;
  workspace_key: string;
}
interface Project {
  root: string;
  directories: Directory[];
}

// Group only for presentation. Each directory owns its real path, server
// cursor and independent pin scan, even when branches arrive on later pages.
function groupedProjects(session: ThreadSession) {
  const groups = new Map<string, Project>();
  function include(row: Directory) {
    const id = row.project_id ?? row.workspace_key;
    const root = row.project_root ?? row.workspace;
    let group = groups.get(id);
    if (!group) groups.set(id, group = { root, directories: [] });
    if (!group.directories.some(d => d.workspace_key === row.workspace_key)) group.directories.push(row);
  }
  if (session.workspace) include({ workspace: session.workspace, workspace_key: session.directoryKey(session.workspace), ...session.workspaceProject });
  for (const row of session.projects?.items.values() ?? []) include({ ...row, ...session.projectFor(row.workspace) });
  return groups;
}

export function createNavigation(session: ThreadSession, switchProject: (path: string) => void,
  newProjectThread: (path: string) => void, openTree: OpenTree, bindSession: BindSession,
  showBaseline: (trigger: HTMLElement) => void) {
  const create = iconButton(byId("create-worktree"), "branch", worktreeLabel);
  create.onclick = () => void openWorktreePicker(session, newProjectThread);
  const branchLabel = t("分支操作", "Branch actions");
  const archived = iconButton(byId("agent-archive"), "archive", trashTitle);
  archived.setAttribute("aria-haspopup", "dialog");
  archived.setAttribute("aria-controls", "settings-panel");
  archived.onclick = () => byId("settings-archived").click();
  const search = byId<HTMLInputElement>("session-search");
  const searchInfo = byId("session-search-info");
  const projectList = byId("project-list");
  const projectInfo = byId("project-info");
  const projectMore = byId<HTMLButtonElement>("project-more");
  const currentTools = byId("current-project-actions");
  const expanded = new Set<string>();
  const searchCollapsed = new Set<string>();
  const rendered = new Map<string, ReturnType<typeof projectView>>();
  const seen = new Map<string, bigint>();
  let searchText = "";
  let selected = "";
  let path = "";
  let tree = "";
  let groupSerial = 0;
  let stars = false;
  const treeView = byId("project-tree");
  const refreshLabel = t("刷新项目和会话", "Refresh projects and chats");
  const refresh = iconButton(byId("project-refresh"), "refresh", refreshLabel);
  iconButton(byId("project"), "plus", t("打开项目", "Open project"));
  const editor = iconButton(byId("open-editor"), "editor", t("在外部编辑器中打开", "Open in external editor"));
  const newLabel = t("新对话", "New conversation");
  const add = iconButton(byId("new-thread"), "plus", newLabel);
  refresh.onclick = () => {
    if (session.projects?.busy) return;
    void session.loadProjects();
    for (const [id, group] of groupedProjects(session)) {
      if (!expanded.has(id) && selected !== id) continue;
      for (const { workspace } of group.directories) {
        if (!session.sessionsFor(workspace)?.busy) void session.loadDirectory(workspace);
      }
    }
  };
  projectMore.onclick = () => {
    const index = session.projects;
    if (index && !index.busy) void session.loadProjects(!!index.next && index.failed !== "refresh");
  };
  search.oninput = () => {
    searchText = search.value.trim().toLowerCase();
    searchCollapsed.clear();
    render(stars);
  };
  search.onkeydown = event => {
    if (event.key !== "Escape" || !search.value || event.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    event.stopPropagation();
    search.value = searchText = "";
    render(stars);
  };
  const reconnect = t("请先重新连接本机 Core。", "Reconnect to the local Core first.");
  const unsupported = t("本次连接不支持独立工作树。", "Worktrees are unavailable on this connection.");
  const newChatReason = () => !add.disabled ? "" : session.worktreeCleaned ? t("工作树已清理。", "Worktree cleaned up.") : reconnect;
  const newChat = (): MenuItem => ({ label: newLabel, run: () => add.click(), disabled: newChatReason() });
  function menuScope() {
    const { connection, generation, workspace } = session;
    return () => session.connection === connection && session.generation === generation && session.workspace === workspace;
  }
  function bindProject(line: HTMLElement, button: HTMLButtonElement, id: string, more: HTMLButtonElement) {
    bindContextMenu(line, () => {
      const current = menuScope();
      const active = selected === id;
      const path = button.value;
      const key = session.directoryKey(path);
      const items: MenuItem[] = [
        active ? newChat() : { label: newLabel, run: () => newProjectThread(path), disabled: !session.canManage(path) ? reconnect : "" },
        { label: worktreeLabel, run: () => create.click(), disabled: !active
          ? t("请先打开此项目。", "Open this project first.") : create.disabled ? unsupported : "" },
      ];
      if (!active) items.unshift({ label: t("切换到此项目", "Switch to this project"), run: () => switchProject(path),
        disabled: session.hasIndex ? "" : reconnect });
      if (active && !editor.hidden) items.push({ label: editor.title, run: () => editor.click() });
      if (path) items.push(copyPath(path));
      if (!refresh.hidden) items.push({ label: refreshLabel, separator: true, run: () => refresh.click(),
        disabled: refresh.disabled ? reconnect : refresh.ariaDisabled === "true" ? t("正在刷新…", "Refreshing…") : "" });
      return { items, current: () => current() && active === (selected === id) && path === button.value
        && key === session.directoryKey(path) };
    }, more);
  }

  function branchMenu(path: string, project: WorkspaceProject, selected: boolean, branchMore: HTMLButtonElement) {
    const current = menuScope();
    const key = session.directoryKey(path);
    const { worktree_id, worktree_state, base_oid, branch } = project;
    const items: MenuItem[] = [selected ? newChat() : {
      label: t("切换到此分支", "Switch to this branch"), run: () => switchProject(path),
      disabled: session.connection.status === "connected" ? "" : reconnect,
    }];
    if (!selected && session.canManage(path)) items.push({ label: newLabel, run: () => newProjectThread(path) });
    items.push(copyPath(path));
    if (branch) items.push(copyItem(t("复制分支名", "Copy branch name"), branch));
    // The existing diff and cleanup controllers operate on the open worktree.
    function useBranch(action: () => void) {
      if (!selected) switchProject(path);
      const target = session.workspaceProject;
      if (path === session.workspace && target?.worktree_state === "active"
          && target.worktree_id === worktree_id && target.base_oid === base_oid) action();
    }
    if (worktree_state === "active" && worktree_id) {
      items.push({
        label: selected ? t("基线 Diff", "Baseline diff") : t("切换并查看基线 Diff", "Switch and view baseline diff"),
        run: () => useBranch(() => showBaseline(branchMore)),
        disabled: !base_oid ? t("缺少工作树基线。", "Missing worktree baseline.") : session.allows("root_worktree_diff") ? "" : unsupported,
      }, {
        label: selected ? t("安全清理…", "Clean up…") : t("切换并安全清理…", "Switch and clean up…"),
        run: () => useBranch(() => confirmWorktreeCleanup(session)), danger: true, separator: true,
        disabled: session.allows("root_worktree_clean") ? "" : unsupported,
      });
    }
    return { items, current: () => current() && key === session.directoryKey(path)
      && session.projectFor(path)?.branch === branch && session.projectFor(path)?.worktree_id === worktree_id
      && session.projectFor(path)?.worktree_state === worktree_state && session.projectFor(path)?.base_oid === base_oid };
  }
  function directoryView(workspace: string) {
    const line = element("div", "", "branch-line");
    const branch = element("button", "", "quiet branch-name");
    branch.dataset.visualHint = "";
    const name = element("span", "", "nav-name");
    const more = menuButton(branchLabel);
    branch.append(name);
    branch.value = workspace;
    branch.onclick = () => { if (line.isConnected && !isSelected()) switchProject(workspace); };
    line.append(branch, more);
    const isSelected = () => session.directoryKey(workspace) === session.directoryKey(session.workspace);
    bindContextMenu(line, () => branchMenu(workspace, session.projectFor(workspace) ?? {}, isSelected(), more), more);

    const footer = element("div", "", "directory-status");
    const status = element("p");
    status.setAttribute("role", "status");
    const source = element("button", "", "quiet session-source");
    const next = element("button", "", "quiet more");
    footer.append(status, source, next);
    const list = () => session.sessionsFor(workspace);
    source.onclick = () => {
      if (footer.isConnected && !list()?.busy) void session.loadDirectory(workspace, false, !list()?.recent);
    };
    next.onclick = () => {
      const current = list();
      if (footer.isConnected && !current?.busy) void session.loadDirectory(workspace, !!current?.next && current.failed !== "refresh");
    };
    function update(dir: Directory, multiple: boolean) {
      const selected = isSelected();
      const current = list();
      const offline = !session.hasIndex;
      const title = branchName(dir);
      line.hidden = !multiple && !dir.branch && !dir.worktree_id;
      line.classList.toggle("workspace-branches", selected);
      branch.setAttribute("aria-current", String(selected));
      branch.title = [title, workspace, dir.base_ref, dir.base_oid].filter(Boolean).join("\n");
      branch.setAttribute("aria-label", title + " · " + workspace);
      branch.disabled = offline;
      if (name.textContent !== title) name.textContent = title;
      more.setAttribute("aria-label", branchLabel + " · " + title + " · " + workspace);
      const label = multiple ? title : t("会话", "conversations");
      const note = listNotice(current);
      status.hidden = !note;
      status.textContent = note && multiple ? title + " · " + note : note;
      source.hidden = !current || !(current.failed || current.recent) || offline || dir.worktree_state === "cleaned";
      source.textContent = current?.recent ? t("切回标题列表", "Show titles") : t("改看最近会话", "Show recent conversations");
      if (multiple) source.textContent += " · " + title;
      pageButton(next, current, offline, label);
      if (!current && !offline) {
        next.hidden = false;
        next.textContent = t("加载", "Load ") + label;
      }
      footer.hidden = status.hidden && next.hidden && source.hidden;
    }
    return { line, footer, update };
  }

  function projectView(id: string) {
    const view = projectRow(newProjectThread);
    const { item, button, line, tools, count, name } = view;
    const children = element("div", "", "project-children");
    children.id = "project-children-" + ++groupSerial;
    button.setAttribute("aria-controls", children.id);
    const more = menuButton(t("项目操作", "Project actions"));
    tools.append(more);
    bindProject(line, button, id, more);
    const branches = element("div", "", "branch-siblings");
    const roots = element("ul", "", "session-rows");
    const pages = element("div", "", "directory-pages");
    const empty = element("p", t("暂无普通会话。", "No Agent conversations yet."));
    children.append(branches, roots, pages, empty);
    item.append(children);
    const directories = new Map<string, ReturnType<typeof directoryView>>();
    const rows = new Map<string, ReturnType<typeof sessionRow>>();
    button.onclick = () => {
      const set = searchText ? searchCollapsed : expanded;
      if (set.has(id)) set.delete(id);
      else set.add(id);
      render(stars);
    };

    function update(group: Project, duplicate: boolean, query: string) {
      const active = selected === id;
      const folded = query ? searchCollapsed.has(id) : !expanded.has(id);
      const { root, directories: dirs } = group;
      const multiple = dirs.length > 1 || !!dirs[0].worktree_id;
      const matchesProject = root.toLowerCase().includes(query);
      const chats = new Map<string, SessionEntry>();
      let matched = matchesProject;
      let complete = true;
      for (const dir of dirs) {
        const { workspace } = dir;
        const match = matchesProject || [workspace, dir.branch].some(value => value?.toLowerCase().includes(query));
        matched ||= match;
        const list = session.sessionsFor(workspace);
        if (!list || list.truncated || list.failed || list.partial || list.stale || list.busy) complete = false;
        const needsPage = () => session.showSessionModels && list && !list.recent && !list.models
          || !searchText && workspace !== session.workspace && (!list || list.stale && !list.busy && !list.failed);
        if (!folded && !stars && session.hasIndex && needsPage()) {
          // Defer until the entire group is mounted. loadDirectory publishes
          // its busy state synchronously and can cause a nested render.
          const connection = session.connection;
          queueMicrotask(() => {
            if (connection === session.connection && item.isConnected && !children.hidden && !stars
              && session.sessionsFor(workspace) === list && needsPage()) {
              void session.loadDirectory(workspace);
            }
          });
        }
        for (const [tree, row] of list?.items ?? []) {
          if ((row.tree_kind ?? "agent") !== "agent" || session.isRemoved(tree)) continue;
          if (match || tree.includes(query) || "title" in row && row.title.toLowerCase().includes(query)) chats.set(tree, row);
        }
      }
      item.hidden = !matched && !chats.size;
      const text = duplicate ? root : projectName(root);
      if (name.textContent !== text) name.textContent = text;
      button.title = button.value = root;
      button.setAttribute("aria-label", root);
      button.setAttribute("aria-expanded", String(!folded));
      button.setAttribute("aria-current", String(active));
      more.setAttribute("aria-label", more.title + " · " + root);
      view.add.disabled = !session.canManage(root);
      view.add.setAttribute("aria-label", newLabel + " · " + root);
      iconReason(view.add, view.add.disabled ? reconnect : "");
      view.add.hidden = active;
      if (active && currentTools.parentElement !== tools) more.before(currentTools);
      count.hidden = !chats.size;
      count.textContent = chats.size.toLocaleString(locale) + (complete ? "" : "+");
      count.title = t("已加载普通会话", "Loaded Agent conversations");
      children.hidden = folded;
      // Even folded groups must retire removed rows and old path bindings.
      for (const [key, row] of rows) {
        if (chats.get(key)?.workspace === row.workspace) continue;
        row.item.remove();
        rows.delete(key);
      }
      if (folded || item.hidden) return { size: chats.size, complete };
      const lines: HTMLElement[] = [];
      const footers: HTMLElement[] = [];
      const paths = new Set(dirs.map(dir => dir.workspace));
      if (multiple && !dirs.some(dir => !dir.worktree_id)) paths.add(root);
      for (const [key, dir] of directories) {
        if (paths.has(key)) continue;
        dir.line.remove();
        dir.footer.remove();
        directories.delete(key);
      }
      for (const workspace of paths) {
        const dir = dirs.find(dir => dir.workspace === workspace);
        let sub = directories.get(workspace);
        if (!sub) {
          sub = directoryView(workspace);
          directories.set(workspace, sub);
        }
        sub.update(dir ?? { workspace, workspace_key: session.directoryKey(workspace) }, multiple);
        lines.push(sub.line);
        if (dir) footers.push(sub.footer);
      }
      placeRows(branches, lines);
      placeRows(pages, footers);
      empty.hidden = !complete || !!chats.size || !!query;
      const sorted = [...chats].sort(newestFirst<SessionEntry>(true));
      placeRows(roots, sorted.map(([tree, entry]) => {
        let row = rows.get(tree);
        if (!row) {
          row = sessionRow(tree, entry.workspace, openTree, session, bindSession);
          rows.set(tree, row);
        }
        const dir = session.projectFor(entry.workspace) ?? {};
        const previous = seen.get(tree);
        const unread = tree !== session.selectedTree && previous !== undefined && "head_seq" in entry && BigInt(entry.head_seq) > previous;
        row.update(entry, dir.worktree_state === "cleaned" ? branchName(dir) : dir.branch || (multiple ? branchName(dir) : ""), unread);
        return row.item;
      }));
      return { size: chats.size, complete };
    }
    return { item, button, update, sync: (id: string) => rows.get(id)?.sync() };
  }

  function markViewed() {
    const root = session.root;
    if (root && !stars && session.caughtUp && document.querySelector("main")!.dataset.panel === "agent"
      && document.visibilityState !== "hidden") seen.set(root.tree_id, BigInt(root.head_seq));
  }
  function render(workflows: boolean) {
    stars = workflows;
    if (!session.hasIndex) seen.clear();
    if (stars) return;
    markViewed();
    const { workspace, selectedTree, projects } = session;
    const offline = !session.hasIndex;
    const currentRow = '.project-children:not([hidden]) .session-row[aria-current="true"]';
    const previous = !offline && tree && selectedTree && tree !== selectedTree && workspace === path
      && !matchMedia("(prefers-reduced-motion: reduce)").matches
      ? projectList.querySelector(currentRow)?.getBoundingClientRect() : undefined;
    const active = document.activeElement;
    const focused = active && projectList.contains(active) ? active.closest("li") : null;
    const anchor = focused ?? (treeView.scrollTop ? Array.from(projectList.children).find(item =>
      !item.hasAttribute("hidden") && item.getBoundingClientRect().bottom > treeView.getBoundingClientRect().top) : undefined);
    const top = anchor?.getBoundingClientRect().top;
    refresh.hidden = !session.hasIndex;
    refresh.disabled = offline;
    refresh.setAttribute("aria-busy", String(!offline && !!projects?.busy));
    refresh.setAttribute("aria-disabled", String(!!projects?.busy));
    iconReason(refresh, offline ? reconnect : projects?.busy ? t("正在刷新…", "Refreshing…") : "");
    create.disabled = !session.allows("root_worktree_create");
    iconReason(create, create.disabled ? offline ? reconnect : unsupported : "");
    iconReason(add, newChatReason());
    archived.hidden = !session.supports("core");
    currentTools.hidden = !workspace;
    if (!workspace && currentTools.parentElement !== treeView) treeView.prepend(currentTools);
    const query = searchText;
    const id = session.workspaceProject?.project_id ?? session.directoryKey(workspace);
    if (id && (id !== selected || workspace !== path || selectedTree !== tree)) expanded.add(id);
    path = workspace;
    tree = selectedTree;
    selected = id;
    const groups = groupedProjects(session);
    const names = new Set<string>();
    const duplicate = new Set<string>();
    for (const { root } of groups.values()) {
      const name = projectName(root).toLowerCase();
      if (names.has(name)) duplicate.add(name);
      names.add(name);
    }
    for (const [id, group] of rendered) if (!groups.has(id)) {
      group.item.remove();
      rendered.delete(id);
    }
    let complete = !!projects && !projects.truncated && !projects.partial && !projects.failed && !projects.busy && !projects.stale;
    let matches = 0;
    const items: HTMLElement[] = [];
    for (const [id, group] of groups) {
      let view = rendered.get(id);
      if (!view) {
        view = projectView(id);
        rendered.set(id, view);
      }
      const result = view.update(group, duplicate.has(projectName(group.root).toLowerCase()), query);
      matches += result.size;
      complete &&= result.complete;
      items.push(view.item);
    }
    placeRows(projectList, items);
    const note = offline ? t("连接中断，仅显示上次核实的记录。", "Offline. Showing last verified records.")
      : listNotice(projects, true) || (!groups.size && !projects?.busy ? t("暂无项目。", "No projects yet.") : "");
    projectInfo.hidden = !note;
    projectInfo.textContent = note;
    searchInfo.hidden = !query;
    searchInfo.textContent = !query ? "" : [t(`匹配 ${matches} 个会话`, `${matches} matching chats`),
      !complete && t("未列全，仅搜索已加载会话。", "Partial list. Searching loaded chats only.")].filter(Boolean).join(" · ");
    pageButton(projectMore, projects, offline, t("项目", "projects"));
    if (focused && (!focused.isConnected || focused.closest("[hidden]"))) {
      (rendered.get(selected)?.button ?? refresh).focus({ preventScroll: true });
    }
    if (anchor?.isConnected && top !== undefined && !anchor.closest("[hidden]") && treeView.scrollTop) {
      treeView.scrollTop += anchor.getBoundingClientRect().top - top;
    }
    if (previous?.height) {
      const next = projectList.querySelector(currentRow);
      if (next) {
        const dy = previous.top - next.getBoundingClientRect().top;
        if (dy && Math.abs(dy) < treeView.clientHeight) {
          next.animate([{ translate: "0 " + dy + "px" }, { translate: "0 0" }],
            { pseudoElement: "::before", duration: 150, easing: "cubic-bezier(.2,0,0,1)" });
        }
      }
    }
  }
  return { render, expand: (reveal = false) => {
    if (reveal) {
      search.value = searchText = "";
    }
    if (selected) expanded.add(selected);
    render(stars);
    if (reveal) rendered.get(selected)?.button.focus();
  }, syncSelected: () => {
    markViewed();
    rendered.get(selected)?.sync(session.selectedTree);
  } };
}
