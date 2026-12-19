import { locale, t } from "./i18n";
import type { SessionActionTarget, ThreadSession } from "./session";
import { starIcon } from "./star-icons";
import { element } from "./turn";
import type { SessionSummary } from "./types";
import "./archived-sessions.css";

const dateTime = new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" });
export const moveToTrash = t("归档", "Archive");
export const trashTitle = t("归档会话 · 长期保留", "Archived conversations · Kept indefinitely");

export function retention(at: string) {
  return t("归档时间 · ", "Archived on ") + dateTime.format(new Date(at));
}

interface Actions {
  blocked(id: string): boolean;
  restore(target: SessionActionTarget): void;
  remove(target: SessionActionTarget, title: string): void;
  update(): void;
}

export function createArchivedSessions(session: ThreadSession, actions: Actions) {
  const entry = element("button", "", "quiet");
  entry.id = "settings-archived";
  entry.setAttribute("aria-controls", "archived-page");
  entry.title = trashTitle;
  entry.setAttribute("aria-label", trashTitle);
  entry.append(starIcon("archive"), element("span", t("归档", "Archive")));
  const page = element("section", "", "settings-page");
  page.id = "archived-page";
  page.setAttribute("aria-labelledby", "settings-title");
  page.hidden = true;
  const controls = element("div", "", "line archive-filters");
  const project = element("select");
  project.id = "archive-project";
  const label = element("label", t("项目", "Project"));
  label.htmlFor = project.id;
  const refresh = element("button", t("刷新", "Refresh"));
  const projects = element("button", "", "quiet");
  controls.append(label, project, refresh, projects);
  const feedback = element("p");
  feedback.setAttribute("role", "status");
  const receipts = element("div", "", "archive-receipts");
  const list = element("ul");
  const more = element("button", t("加载更多", "Load more"), "quiet");
  page.append(element("p", t("归档会话长期保留，可随时恢复。只有确认永久删除后才会清理。",
    "Archived conversations are kept indefinitely. Restore at any time, or confirm permanent deletion to remove them.")),
    controls, receipts, feedback, list, more);

  let next = "";
  let busy = false;
  let partial = false;
  let error = "";
  let request = 0;
  let shown: NonNullable<typeof session.projects>["items"] | undefined;
  const rows = new Map<string, ReturnType<typeof makeRow>>();
  const restored = new Set<string>();

  function makeRow(row: SessionSummary) {
    const item = element("li");
    const details = element("div");
    const at = row.archived_at!;
    const archived = element("time", retention(at));
    archived.dateTime = at;
    details.append(element("strong", row.title), archived);
    const restore = element("button", t("恢复", "Restore"), "primary");
    const remove = element("button", t("永久删除…", "Delete permanently…"), "danger-outline");
    remove.setAttribute("aria-haspopup", "dialog");
    for (const button of [restore, remove]) {
      button.setAttribute("aria-label", button.textContent + " · " + row.title);
      button.onclick = event => {
        const { connection, generation } = session;
        const workspace = project.value;
        const tree_id = row.tree_id;
        if (event.detail > 1 || button.disabled || connection.status !== "connected" || actions.blocked(tree_id)) return;
        const target = {
          connection, generation, workspace, tree_id, base_head_seq: row.head_seq,
          current: () => connection === session.connection && generation === session.generation && !page.hidden
            && project.value === workspace && list.contains(item) && session.canManage()
            && !session.isRemoved(tree_id) && (session.root?.tree_id !== tree_id || BigInt(session.root.head_seq) <= BigInt(row.head_seq)),
        };
        if (!target.current()) return void load();
        if (button === restore) actions.restore(target);
        else actions.remove(target, row.title);
      };
    }
    const buttons = element("div", "", "line");
    buttons.append(restore, remove);
    item.append(details, buttons);
    list.append(item);
    return {
      item,
      sync() {
        restore.disabled = remove.disabled = busy || !session.canManage() || actions.blocked(row.tree_id);
      },

    };
  }

  function clear() {
    ++request;
    busy = partial = false;
    error = next = "";
    restored.clear();
    rows.clear();
    list.replaceChildren();
  }

  function retire(id: string) {
    if (busy) restored.add(id);
    rows.get(id)?.item.remove();
    rows.delete(id);
  }

  async function load(after = "") {
    if (!after) clear();
    const workspace = project.value;
    if (!workspace || page.hidden || !session.hasIndex || !session.supports("core")) return sync();
    const ticket = ++request;
    error = "";
    busy = true;
    sync();
    try {
      const result = await session.listArchivedSessions(workspace, after);
      if (ticket !== request) return;
      partial ||= result.partial;
      next = result.next_after_id ?? "";
      for (const row of result.sessions) {
        if (!session.isRemoved(row.tree_id) && !restored.has(row.tree_id)) rows.set(row.tree_id, makeRow(row));
      }
    } catch {
      if (ticket !== request) return;
      error = t("读取归档失败，请重试。", "Could not load Archive. Try again.");
    }
    busy = false;
    sync();
  }

  function sync() {
    if (page.hidden) return;
    const index = session.projects;
    const supported = session.hasIndex && session.supports("core");
    controls.hidden = !supported;
    if (shown !== index?.items) {
      shown = index?.items;
      const previous = project.value;
      const paths = new Set([previous, session.workspace].filter(Boolean));
      for (const row of shown?.values() ?? []) paths.add(row.workspace);
      project.replaceChildren(...Array.from(paths, path => new Option(path, path)));
      if (!previous && project.value) return void load();
    }
    project.disabled = !project.value;
    refresh.disabled = busy || !!index?.busy;
    projects.hidden = !index?.next && !index?.failed;
    projects.disabled = !!index?.busy;
    projects.textContent = index?.failed ? t("重试加载项目", "Retry projects") : t("更多项目", "More projects");
    for (const [id, row] of rows) {
      if (session.isRemoved(id)) retire(id);
      else row.sync();
    }
    more.hidden = !next;
    more.disabled = busy;
    const status = session.connection.status !== "connected" ? t("连接中断，请重新连接本机 Core。", "Disconnected. Reconnect to the local Core.")
      : !supported ? t("本次连接不支持归档或项目索引。", "Archive or the project index is unavailable on this connection.")
      : [index?.failed && t("项目读取失败。", "Could not load projects."),
        (partial || index?.partial) && t("部分记录无法读取。", "Some records could not be read."),
        !session.canManage() && t("缺少会话管理权限，仅可查看。", "Read-only. Conversation management is unavailable."),
        error || (busy || (!project.value && index?.busy) ? t("正在读取…", "Loading…")
          : !project.value ? t("暂无已索引项目。", "No indexed projects.")
          : !rows.size && !next ? t("此项目的归档为空。", "Archive is empty for this project.") : "")]
        .filter(Boolean).join(" ");
    if (feedback.textContent !== status) feedback.textContent = status;
    feedback.hidden = !status;
  }

  function open() {
    clear();
    shown = undefined;
    project.replaceChildren();
    if (session.workspace) project.add(new Option(session.workspace, session.workspace));
    if (session.hasIndex && session.supports("core") && !session.projects?.busy) void session.loadProjects();
    if (session.workspace) void load();
    else sync();


    actions.update();
  }

  function close() {

    clear();
    actions.update();
  }

  refresh.onclick = () => {
    void session.loadProjects();
    void load();
  };
  projects.onclick = () => void session.loadProjects(!!session.projects?.next && session.projects.failed !== "refresh");
  more.onclick = () => { if (next && !busy) void load(next); };
  project.onchange = () => { void load(); actions.update(); };
  return { entry, page, receipts, open, close, sync, retire };
}
