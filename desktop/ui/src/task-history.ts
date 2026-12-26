import { t } from "./i18n";
import { task_history } from "./bridge";
import { candidateRows, checkCandidatePages } from "./candidate-notice";
import { bindContextMenu, controlItem, copyItem, disclosureItem } from "./context-menu";
import type { Direction } from "./history";
import type { ThreadSession } from "./session";
import { taskRows, type Invocation } from "./task-history-rows";
import { allExecutions, taskLabel } from "./task-labels";
import { ToolCalls } from "./tool-call";
import { element } from "./turn";
import type { ConnectionState, Sequence, TaskHistoryPage, TaskHistoryParams } from "./types";
import "./task-history.css";

type Cursor = { before_seq: Sequence } | { after_seq: Sequence } | undefined;
type Bookmark = { cursor: Cursor; link: string; offset: number };
interface Location {
  task_id: string;
  call?: Invocation;
  list?: Bookmark;
  resume?: Bookmark;
}

interface Snapshot {
  connection: ConnectionState;
  generation: number;
  base: Pick<TaskHistoryParams, "workspace" | "tree_id" | "head_seq">;
  trigger: HTMLButtonElement;
  scrollTop: number;
}

interface Page {
  cursor: Cursor;
  first: Sequence;
  last: Sequence;
  page: TaskHistoryPage;
  candidates: ReturnType<typeof candidateRows>;
}

// Rust matches the request, physical range and admissions. The run from a
// child link is local navigation state, not a parameter of task_history.
function matches(page: TaskHistoryPage, params: TaskHistoryParams, call?: Invocation) {
  return page.tree_id === params.tree_id && page.head_seq === params.head_seq
    && page.task_id === params.task_id && page.admission_seq === params.admission_seq
    && (!call || page.records.every(row => row.run_id === call.run_id && row.admission_seq === call.admission_seq));
}

// The transcript can point to a call from an earlier turn. Use its original
// admission, never the latest call of the same task in the current tree.
export const openTaskHistory = new WeakMap<ThreadSession,
  (trigger: HTMLButtonElement, task: string, call?: Invocation) => void>();

export function createTaskHistory(session: ThreadSession) {
  const card = document.querySelector<HTMLDetailsElement>("#task-card")!;
  const inspector = document.getElementById("inspector")!;
  const title = inspector.querySelector("h2")!;
  const tasks = document.getElementById("tasks")!;
  const history = element("section");
  history.id = "task-history";
  history.hidden = true;
  const navigation = element("div", "", "task-history-nav");
  const tree = element("button", t("当前任务树", "Current task tree"), "quiet");
  const parent = element("button", t("返回父级", "Back to parent"), "quiet");
  const all = element("button", "", "quiet");
  navigation.append(tree, parent, all);
  const scope = element("details");
  const summary = element("summary");
  const ids = element("div");
  scope.append(summary, ids);
  const viewport = element("div", "", "task-history-scroll");
  viewport.tabIndex = 0;
  viewport.setAttribute("role", "region");
  viewport.setAttribute("aria-label", t("任务历史记录", "Task history"));
  const footer = element("div", "", "task-history-pages");
  const older = element("button", t("更早", "Older"), "quiet");
  const newer = element("button", t("更晚", "Newer"), "quiet");
  const status = element("span");
  status.setAttribute("role", "status");
  footer.append(older, status, newer);
  history.append(navigation, scope, viewport, footer);
  inspector.append(history);

  let snapshot: Snapshot | undefined;
  let location: Location;
  const parents: Location[] = [];
  const pages: Page[] = [];
  const inputs = new Map<string, HTMLElement>();
  const open = new Set<string>();
  let busy = false;
  let earlier = false;
  let later = false;

  function available() {
    const { connection, root } = session;
    return session.subscribed && connection.status === "connected"
      && connection.negotiated.capabilities.includes("core") && root?.tree_id === session.selectedTree;
  }

  function current() {
    return card.open && snapshot !== undefined
      && snapshot.connection === session.connection && snapshot.generation === session.generation
      && snapshot.base.workspace === session.workspace && snapshot.base.tree_id === session.selectedTree && available();
  }

  bindContextMenu(scope, () => {
    const selected = location;
    const items = [disclosureItem(scope), copyItem(t("复制任务 ID", "Copy task ID"), selected.task_id)];
    if (selected.call) items.push(copyItem(t("复制轮次 ID", "Copy turn ID"), selected.call.run_id), controlItem(all));
    if (!parent.hidden) items.push(controlItem(parent));
    return { items, current: () => current() && location === selected };
  });

  function leave() {
    if (!snapshot) return;
    const { trigger, scrollTop } = snapshot;
    const inside = history.contains(document.activeElement);
    const restore = card.contains(trigger) && snapshot.generation === session.generation;
    snapshot = undefined;
    parents.length = pages.length = 0;
    inputs.clear();
    open.clear();
    viewport.replaceChildren();
    ids.replaceChildren();
    history.hidden = true;
    inspector.classList.remove("reading-history");
    title.textContent = t("任务树", "Task tree");
    inspector.scrollTop = restore ? scrollTop : 0;
    if (inside && card.open) {
      const target = restore && available() ? trigger : card.querySelector("summary")!;
      target.focus();
    }
  }

  function show(next: Location) {
    location = next;
    inputs.clear();
    open.clear();
    pages.length = 0;
    earlier = later = false;
    viewport.replaceChildren();
    const { tree_id, head_seq } = snapshot!.base;
    const root = next.task_id === tree_id;
    parent.hidden = !parents.length;
    all.hidden = !next.call;
    all.textContent = root ? t("全部轮次", "All turns") : allExecutions;
    const label = taskLabel(tree_id, next.task_id, next.call?.admission_seq);
    summary.textContent = [label, !next.call && all.textContent, t("截至 #", "As of #") + head_seq].filter(Boolean).join(" · ");
    ids.replaceChildren(t("任务 ID", "Task ID"), element("code", next.task_id));
    if (next.call) ids.append(t("轮次 ID", "Turn ID"), element("code", next.call.run_id));
    scope.open = false;
    viewport.focus({ preventScroll: true });
    if (busy) controls(t("正在读取…", "Loading…"));
    else void read("first");
  }

  function controls(message: string, error = false) {
    status.textContent = message;
    status.classList.toggle("sc-busy", busy);
    status.setAttribute("aria-busy", String(busy));
    status.classList.toggle("error", error);
    older.textContent = !busy && !pages.length ? t("重试", "Retry") : t("更早", "Older");
    older.disabled = busy || (!!pages.length && !earlier);
    newer.disabled = busy || !later;
  }

  function offset(node: HTMLElement) {
    return node.getBoundingClientRect().top - viewport.getBoundingClientRect().top;
  }

  function anchor() {
    const top = viewport.getBoundingClientRect().top;
    // A continuation heading can disappear when the preceding page arrives.
    return Array.from(viewport.querySelectorAll<HTMLElement>("[data-seq]"))
      .find(node => {
        if (node.matches(".output-body, details[open]") && node.querySelector("[data-seq]")) {
          const summary = node.querySelector("summary");
          return summary && summary.getBoundingClientRect().bottom > top;
        }
        return node.getBoundingClientRect().bottom > top;
      });
  }

  function resize(change: () => void, prepend = false) {
    const node = anchor();
    const before = node ? offset(node) : 0;
    change();
    const target = node && (node.isConnected ? node : viewport.querySelector<HTMLElement>(`[data-seq="${node.dataset.seq}"]`));
    if (target) viewport.scrollTop += offset(target) - before;
    else viewport.scrollTop = prepend ? viewport.scrollHeight : 0;
  }

  // A trail retains only the clicked link and the original request cursor,
  // never parent pages, expanded input text or live task references.
  function visit(call: Invocation, trigger: HTMLButtonElement) {
    const seq = BigInt(trigger.closest<HTMLElement>("[data-seq]")!.dataset.seq!);
    const { cursor } = pages.find(page => BigInt(page.first) <= seq && seq <= BigInt(page.last))!;
    const bookmark = { cursor, link: trigger.dataset.link!, offset: offset(trigger) };
    if (call.task_id === location.task_id) {
      show({ task_id: call.task_id, call, list: bookmark });
    } else {
      parents.push({ ...location, resume: bookmark });
      show({ task_id: call.task_id, call });
    }
  }

  function insert(page: TaskHistoryPage, cursor: Cursor, direction: Direction, requested?: HTMLElement) {
    const first = page.next_before_seq!;
    const last = page.next_after_seq!;
    const prepend = direction === "older";
    const evict = pages.length === 3 ? pages[prepend ? 2 : 0] : undefined;
    const evicted = (node?: HTMLElement) => node && evict && BigInt(node.dataset.seq!) >= BigInt(evict.first)
      && BigInt(node.dataset.seq!) <= BigInt(evict.last);
    if (evicted(anchor()) && !evicted(requested)) {
      return t("阅读位置已变，请重新翻页。", "Reading position changed. Try paging again.");
    }
    const candidates = candidateRows(page.records);
    if (pages.length) {
      const prior = pages.flatMap(p => p.candidates);
      checkCandidatePages(prepend ? first : pages[0].first, prepend ? candidates.concat(prior) : prior.concat(candidates));
    }
    const calls = new ToolCalls(BigInt(prepend || !pages.length ? first : pages[0].first));
    const loaded = pages.map(entry => entry.page);
    for (const part of prepend ? [page, ...loaded] : [...loaded, page]) {
      for (const row of part.records) {
        if ("tool_call_seq" in row) calls.accept(row, row.seq, row.run_id + "/" + row.admission_seq, row.admission_seq);
      }
    }
    const rows = element("div", "", "task-pages");
    // Returning to a parent can start from a previously read interior page.
    if (direction === "first") {
      earlier = first !== (page.admission_seq ?? "1");
      later = last !== page.head_seq;
    }
    if (cursor && "after_seq" in cursor) later = page.has_more;
    else earlier = page.has_more;
    resize(() => {
      const focus = document.activeElement;
      const focused = focus instanceof HTMLElement && viewport.contains(focus) && focus !== viewport ? focus : undefined;
      const seq = focused?.closest<HTMLElement>("[data-seq]")?.dataset.seq;
      const offsets = new Map<string, number>();
      viewport.querySelectorAll<HTMLElement>("pre, .md-table").forEach(pre => {
        if (pre.scrollLeft) offsets.set(pre.dataset.anchor!, pre.scrollLeft);
      });
      viewport.querySelectorAll<HTMLDetailsElement>("details[data-seq]").forEach(fold => {
        const remember = (id: string) => fold.open ? open.add(id) : open.delete(id);
        if (fold.dataset.toolCall) return remember("tool-" + fold.dataset.toolCall);
        remember(fold.dataset.seq!);
        fold.querySelectorAll<HTMLElement>("[data-seq]").forEach(item => remember(item.dataset.seq!));
      });
      if (evict) {
        for (const row of evict.page.records) inputs.delete(row.seq);
        if (prepend) {
          pages.pop();
          later = true;
        } else {
          pages.shift();
          earlier = true;
        }
      }
      const entry = { first, last, cursor, page, candidates };
      if (prepend) pages.unshift(entry);
      else pages.push(entry);
      const joined = { ...page, records: pages.flatMap(item => item.page.records) };
      rows.append(taskRows(snapshot!.base.workspace, joined, current, resize, visit, inputs));
      viewport.replaceChildren(rows);
      rows.querySelectorAll<HTMLDetailsElement>("details[data-seq]").forEach(fold => {
        fold.open = fold.dataset.toolCall ? open.has("tool-" + fold.dataset.toolCall)
          : open.has(fold.dataset.seq!) || Array.from(fold.querySelectorAll<HTMLElement>("[data-seq]"))
          .some(item => open.has(item.dataset.seq!));
      });
      let restore: HTMLElement | undefined;
      rows.querySelectorAll<HTMLElement>("pre, .md-table").forEach(pre => {
        const key = pre.dataset.anchor!;
        if (offsets.has(key)) pre.scrollLeft = offsets.get(key)!;
        if (key && key === focused?.dataset.anchor) restore = pre;
      });
      if (focused) {
        if (focused.dataset.link) restore = rows.querySelector<HTMLElement>(`[data-link="${focused.dataset.link}"]`) ?? undefined;
        else if (!restore && seq) restore = rows.querySelector<HTMLElement>(`[data-seq="${seq}"]`)?.closest("details")?.querySelector("summary") ?? undefined;
        (restore ?? viewport).focus({ preventScroll: true });
      }
    }, prepend);
    if (direction === "first") {
      const mark = location.resume;
      const link = mark && rows.querySelector<HTMLElement>(`[data-link="${mark.link}"]`);
      viewport.scrollTop = viewport.scrollHeight;
      if (link && mark) {
        viewport.scrollTop += offset(link) - mark.offset;
        if (document.activeElement === viewport) link.focus({ preventScroll: true });
      }
    }
    return page.records.length ? `#${pages[0].first} – #${pages.at(-1)!.last}` : t(`#${first} – #${last} 无匹配记录`, `#${first} – #${last} No matching records`);
  }

  async function read(direction: Direction) {
    if (busy || !current()) return;
    const target = location;
    // A physical page at the head may contain only unrelated shell events.
    // Enter a pinned call at its admission, even if it never started.
    const base = snapshot!.base;
    const child = target.task_id !== base.tree_id;
    let cursor: Cursor = direction === "older" ? { before_seq: pages[0].first }
      : direction === "newer" ? { after_seq: pages.at(-1)!.last } : target.resume ? target.resume.cursor
      : child && target.call ? { after_seq: (BigInt(target.call.admission_seq) - 1n).toString() } : undefined;
    const requested = anchor();
    if (document.activeElement === older || document.activeElement === newer) viewport.focus({ preventScroll: true });
    busy = true;
    controls(t("正在读取…", "Loading…"));
    let message = "";
    let failed = false;
    try {
      // A cold snapshot has no admission numbers. On an explicit child
      // history click, skip unrelated trailing pages at this fixed head.
      for (;;) {
        const params: TaskHistoryParams = { ...base, task_id: target.task_id, ...cursor };
        if (target.call) params.admission_seq = target.call.admission_seq;
        if (child && session.workflowTree && session.allows("workflow_view")) params.include_planet_failure = true;
        const page = await task_history({ params });
        if (!current() || target !== location) return;
        if (!matches(page, params, target.call) || !page.next_before_seq || !page.next_after_seq) {
          throw new Error(t("任务历史页与请求不符。", "Task history page does not match the request."));
        }
        if (direction === "first" && child && !target.call && !target.resume && !page.records.length && page.has_more) {
          cursor = { before_seq: page.next_before_seq };
          continue;
        }
        message = insert(page, cursor, direction, requested);
        break;
      }
    } catch {
      failed = true;
      message = t("读取失败，请重试。", "Could not load. Try again.");
    } finally {
      busy = false;
      if (current()) {
        if (target === location) controls(message, failed);
        else void read("first");
      }
    }
  }

  function openHistory(trigger: HTMLButtonElement, task_id: string, call?: Invocation) {
    if (!trigger.isConnected || !card.open || !available()) return;
    const { connection, generation, workspace, root } = session;
    const { tree_id, head_seq } = root!;
    snapshot = { connection, generation, base: { workspace, tree_id, head_seq }, trigger, scrollTop: inspector.scrollTop };
    inspector.classList.add("reading-history");
    title.textContent = t("任务历史 · 只读", "Task history · Read-only");
    history.hidden = false;
    show(call ? { task_id, call } : { task_id });
    history.scrollIntoView({ block: "nearest" });
  }
  openTaskHistory.set(session, openHistory);
  tasks.addEventListener("click", event => {
    const trigger = (event.target as Element).closest<HTMLButtonElement>(".task-history-open");
    if (!trigger || !session.root) return;
    const task_id = trigger.dataset.taskId!;
    const admission_seq = task_id !== session.root.tree_id && session.admission.get(task_id);
    openHistory(trigger, task_id, admission_seq ? { run_id: session.root.run_id, task_id, admission_seq } : undefined);
  });
  tree.onclick = leave;
  parent.onclick = () => show(parents.pop()!);
  all.onclick = () => show({ task_id: location.task_id, ...(location.list && { resume: location.list }) });
  older.onclick = () => void read(pages.length ? "older" : "first");
  newer.onclick = () => void read("newer");
  viewport.onkeydown = event => {
    if (event.key === "PageUp" && viewport.scrollTop <= 1 && !older.disabled) {
      event.preventDefault();
      older.click();
    } else if (event.key === "PageDown" && viewport.scrollTop + viewport.clientHeight >= viewport.scrollHeight - 1
      && !newer.disabled) {
      event.preventDefault();
      newer.click();
    }
  };
  card.addEventListener("toggle", () => { if (!card.open) leave(); });

  function update() {
    tasks.classList.toggle("history-enabled", available());
    if (snapshot && !current()) leave();
  }
  return { update, leave };
}
