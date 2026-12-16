import { t, locale } from "./i18n";
import { agentNames, showAgent, statusNames } from "./agent-mark";
import type { NavigationList, SessionEntry, ThreadSession } from "./session";
import { element } from "./turn";
import type { WorkspaceSummary } from "./types";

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

function projectRow(open: (path: string) => void) {
  const item = element("li");
  const button = element("button", "", "quiet project-row");
  const name = element("span", "", "nav-name");
  const count = element("span", "", "tree-count");
  const time = element("time");
  const path = element("span", "", "nav-path");
  button.onclick = () => open(button.value);
  button.append(name, count, time, path);
  item.append(button);
  function update(row: WorkspaceSummary) {
    updated(time, row.updated_at);
    name.textContent = projectName(row.workspace);
    path.textContent = button.value = row.workspace;
    count.textContent = row.tree_count.toLocaleString(locale);
    count.title = (locale === "zh-CN" ? `${count.textContent} 个会话` : `Conversations · ${count.textContent}`);
    button.title = `${row.workspace}\n${count.title} · ${time.title}`;
    button.setAttribute("aria-label", button.title);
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

  // Selection works with the normal copy shortcut, without clipboard permissions.
  const reveal = element("button", t("树 ID", "Tree ID"), "quiet reveal-id");
  reveal.title = t("查看树 ID，按 Ctrl+C 复制", "View tree ID and press Ctrl+C to copy");
  reveal.setAttribute("aria-expanded", "false");
  const code = element("code", id);
  code.hidden = true;
  code.tabIndex = 0;
  code.title = t("按 Ctrl+C 复制", "Press Ctrl+C to copy");
  code.onfocus = () => window.getSelection()?.selectAllChildren(code);
  reveal.onclick = () => {
    code.hidden = !code.hidden;
    reveal.setAttribute("aria-expanded", String(!code.hidden));
    if (!code.hidden) code.focus();
  };
  item.onkeydown = (event) => {
    if (event.key !== "Escape" || code.hidden || event.isComposing) return;
    event.stopPropagation();
    reveal.click();
    reveal.focus();
  };
  item.append(button, reveal, code);
  function update(row: SessionEntry) {
    updated(time, row.updated_at);
    const title = "title" in row ? row.title : shortId(id);
    name.textContent = title;
    reveal.setAttribute("aria-label", `${reveal.title} · ${title}`);
  }
  function sync() {
    const status = session.statusFor(id);
    const offline = session.connection.status !== "connected";
    const stale = offline || (session.selectedTree === id ? !session.caughtUp : session.sessions?.stale);
    button.disabled = offline;
    info.hidden = !status;
    let detail = "";
    if (status) {
      showAgent(agent, status.agent);
      const text = (stale ? t("上次 · ", "Last · ") : "") + statusNames[status.state];
      if (state.textContent !== text) {
        state.dataset.state = status.state;
        state.textContent = text;
      }
      detail = agentNames[status.agent] + " · " + text;
    }
    const title = [name.textContent, detail, id, time.title].filter(Boolean).join("\n");
    if (button.title !== title) {
      button.title = title;
      button.setAttribute("aria-label", title);
    }
  }
  return { item, update, sync };
}

function listView<T extends { updated_at: string }>(section: string, label: string,
  load: (more: boolean) => void, row: (key: string) => { item: HTMLLIElement; update: (data: T) => void; sync?(): void }) {
  const panel = byId(section);
  const rows = panel.querySelector("ul")!;
  const viewport = rows.parentElement!;
  const rendered = new Map<string, ReturnType<typeof row>>();
  const status = panel.querySelector("p")!;
  const count = panel.querySelector(".nav-count")!;
  const refresh = panel.querySelector<HTMLButtonElement>(".icon")!;
  const next = panel.querySelector<HTMLButtonElement>(".more")!;
  const source = panel.querySelector<HTMLButtonElement>("#session-source");
  let shown: Map<string, T> | undefined;
  let current: NavigationList<T> | null = null;
  refresh.onclick = () => { if (!current?.busy) load(false); };
  next.onclick = () => { if (current && !current.busy) load(!!current.next && current.failed !== "refresh"); };

  function render(list: NavigationList<T> | null, selected: string, query: string, switchable = false, offline = false) {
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
        // Move siblings around the focused row. Detaching it loses the exact
        // control and the browser's live selection inside the ID.
        if (view.item !== before && view.item !== focused) rows.insertBefore(view.item, before);
        before = view.item.nextElementSibling;
      }
      shown = list?.items;
    }
    if (!list) return;
    let visible = 0;
    rows.querySelectorAll<HTMLButtonElement>("li > button:first-child").forEach((button) => {
      rendered.get(button.value)?.sync?.();
      const hidden = !!query && !button.value.toLowerCase().includes(query)
        && !button.querySelector(".nav-name")!.textContent!.toLowerCase().includes(query);
      button.parentElement!.hidden = hidden;
      button.setAttribute("aria-current", String(button.value === selected));
      if (!hidden) visible++;
    });
    const size = list.items.size;
    count.textContent = (query ? `${visible.toLocaleString(locale)}/${size.toLocaleString(locale)}` : size.toLocaleString(locale)) + (list.truncated ? "+" : "");
    next.disabled = refresh.disabled = offline;
    refresh.setAttribute("aria-disabled", String(offline || list.busy));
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
      : t("未列全，仅已加载项按更新时间排序。", "Partial list. Loaded items are sorted by last update."));
    if (!size && !list.busy && !list.failed && !offline) {
      notes.push(list.partial
        ? (locale === "zh-CN" ? `未读到可用${label}。` : `Couldn’t read any usable ${label}.`)
        : (locale === "zh-CN" ? `暂无${label}。` : `No ${label} yet.`));
    }
    if (size && !visible) notes.push(locale === "zh-CN" ? `已加载的${label}中无匹配项。` : `No matches in loaded ${label}.`);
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

export function createNavigation(session: ThreadSession, openWorkspace: (path: string) => void, openTree: (id: string) => void) {
  const search = byId<HTMLInputElement>("nav-search");
  const source = byId<HTMLButtonElement>("session-source");
  const projects = listView<WorkspaceSummary>("projects", t("项目", "projects"),
    (more) => void session.loadProjects(more), () => projectRow(openWorkspace));
  const sessions = listView<SessionEntry>("sessions", t("会话", "conversations"),
    (more) => void session.loadSessions(more), (id) => sessionRow(id, openTree, session));
  let path = "";
  source.onclick = () => {
    byId("refresh").focus();
    void session.loadSessions(false, !session.sessions?.recent);
  };
  search.oninput = render;
  search.onkeydown = (event) => {
    if (event.key === "Escape" && search.value && !event.isComposing) event.stopPropagation();
  };

  function render() {
    const { workspace, selectedTree, hasIndex, hasRecent } = session;
    search.hidden = !hasIndex && !(workspace && hasRecent);
    search.placeholder = !workspace ? t("搜索已加载项目", "Search loaded projects") : hasIndex ? t("搜索已加载项目与会话", "Search loaded items") : t("搜索最近会话的树 ID", "Search recent tree IDs");
    if (path !== workspace || search.hidden) search.value = "";
    path = workspace;
    const query = search.value.trim().toLowerCase();
    projects.render(session.projects, workspace, query);
    sessions.render(session.sessions, selectedTree, query, hasIndex && hasRecent, session.connection.status !== "connected");
    const recent = session.sessions?.recent;
    byId("session-label").textContent = recent ? t("最近会话", "Recent conversations") : t("会话", "Conversations");
    source.textContent = recent ? t("切回标题列表", "Show titles") : t("改看最近会话", "Show recent conversations");
    byId("manual-info").hidden = !workspace || session.connection.status !== "connected" || hasIndex || hasRecent;
  }
  return { render, syncSelected: () => sessions.sync(session.selectedTree) };
}
