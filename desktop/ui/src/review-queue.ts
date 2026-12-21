import { t } from "./i18n";
import type { createInteractions } from "./interactions";
import { projectName, shortId } from "./navigation";
import type { ThreadSession } from "./session";
import type { OpenTree } from "./session-actions";
import { element } from "./turn";
import type { WorkflowSessionSummary } from "./types";
import type { createWorkbench } from "./workbench";
import type { createWorkflowProgress } from "./workflow-progress";
import { graphStatus, needsAttention, permitted } from "./workflow-summaries";
import "./review-queue.css";

type Desk = ReturnType<typeof createWorkbench>;
type Go = {
  openTree: OpenTree;
  failed(): void;
  turn(): void;
  progress: ReturnType<typeof createWorkflowProgress>;
  pendingTarget: ReturnType<typeof createInteractions>["pendingTarget"];
  focusLost(): void;
};
export interface LoadedChat {
  path: string;
  project: string;
  label: string;
  detail: string;
  valid: () => boolean;
  summary: WorkflowSessionSummary | undefined;
  statusHead: string;
}

function projectLabel(session: ThreadSession, path: string) {
  const project = session.projectFor(path);
  return [projectName(project?.project_root ?? path), project?.branch].filter(Boolean).join(" · ");
}

export function loadedChats(session: ThreadSession, desk: Desk) {
  const chats = new Map<string, LoadedChat>();
  function add(id: string, label: string, path: string, stars: boolean, statusHead: string,
    current: () => boolean, summary?: WorkflowSessionSummary) {
    const key = session.directoryKey(path);
    const valid = () => !session.isRemoved(id) && (stars ? permitted(session) : session.hasIndex)
      && session.directoryKey(path) === key && current();
    const prior = chats.get(id);
    if (!valid() || prior && BigInt(prior.statusHead) > BigInt(statusHead)) return;
    const project = projectLabel(session, path);
    chats.set(id, { label, path, project, valid, summary, statusHead,
      detail: [stars ? t("群星", "Stars") : "Agent", project, path, id].join(" · ") });
  }
  for (const list of session.loadedSessions) for (const [id, row] of list.items) {
    add(id, "title" in row ? row.title : shortId(id), row.workspace, row.tree_kind === "workflow" || session.isWorkflow(id),
      "head_seq" in row ? row.head_seq : "0",
      () => !list.stale && session.sessionsFor(row.workspace) === list && list.items.get(id) === row && !session.isArchived(id));
  }
  if (permitted(session)) for (const { row, current, statusHead } of desk.conversations()) {
    add(row.tree_id, row.title, row.workspace, true, statusHead, current, row);
  }
  return chats;
}

export function createReviewQueue(session: ThreadSession, desk: Desk, go: Go, canNavigate: () => boolean) {
  const main = document.querySelector("main")!;
  let afterOpen: (() => void) | undefined;
  function interrupt() { afterOpen = undefined; }

  function available(id: string, path: string, stars: boolean) {
    return !!id && session.canManage(path) && !session.isRemoved(id) && !session.deletingTree(id)
      && !session.isArchived(id) && (!stars || permitted(session));
  }

  function openLoaded(id: string, path: string, state: WorkflowSessionSummary["status"] | "unresolved" | "failed") {
    const stars = session.isWorkflow(id);
    go.openTree(id, { workspace: path });
    if (session.selectedTree !== id || session.workspace !== path || !available(id, path, stars) || session.workflowTree !== stars) return;
    if (stars) go.progress.reveal();
    else document.getElementById("output-scroll")!.focus({ preventScroll: true });
    if (stars && state !== "waiting") return;

    // A list has no request ID. Only the initial sync can hand focus from
    // this navigation to the first verified card or the lost-turn notice.
    const { connection, generation } = session;
    const key = session.directoryKey(path);
    const origin = document.activeElement;
    afterOpen = () => {
      if (connection !== session.connection || generation !== session.generation || session.selectedTree !== id
        || session.workspace !== path || session.directoryKey(path) !== key || session.workflowTree !== stars
        || !available(id, path, stars) || session.root?.archived_at || document.activeElement !== origin || document.querySelector("dialog:modal")
        || document.visibilityState === "hidden" || main.dataset.panel !== (stars ? "workflow" : "agent")) return interrupt();
      if (session.loading || session.subscribed && !session.caughtUp) return;
      afterOpen = undefined;
      if (state === "waiting") pending(id, undefined, true)?.open();
      else if (state === "failed") {
        const root = session.root;
        if (session.caughtUp && root?.state === "failed" && currentHead(root)) go.turn();
      } else if (session.unresolvedTree(id)) go.focusLost();
    };
  }

  // Check the head of the actual target. A newer confirmed head can
  // outlive its list page, while a missing row alone retires nothing.
  function currentHead(source: Pick<WorkflowSessionSummary, "tree_id" | "head_seq">, path = session.workspace) {
    return session.actionTarget(path, source, () => true)?.current();
  }

  // The workflow list may already have observed a later graph than the
  // subscription we are currently opening, even with the same status.
  function currentWorkflow(id: string, row?: WorkflowSessionSummary, chat?: LoadedChat) {
    const latest = row && chat?.summary === row && chat.valid() ? chat.statusHead : row?.head_seq;
    const view = go.progress.current;
    const graph = view?.tree_id === id && (!latest || BigInt(view.head_seq) >= BigInt(latest)) ? view : undefined;
    return { graph, head: graph?.head_seq ?? latest };
  }

  const reasons = {
    waiting: t("待处理", "Pending"),
    needs_decision: t("待决策", "Decision needed"),
    lost_run: t("失租待裁决", "Lost turn"),
    unknown: t("待核实", "Check status"),
    unresolved: t("轮次待核实", "Check turn status"),
  };

  function pending(id: string, chat?: LoadedChat, firstCard = false) {
    const here = id === session.selectedTree;
    const path = here ? session.workspace : chat?.path ?? "";
    const stars = session.isWorkflow(id);
    if (!available(id, path, stars)) return;
    if (!here) {
      if (!chat?.valid()) return;
      if (stars) {
        const row = chat.summary;
        if (!row || row.archived_at || !needsAttention(row.status)
          || !currentHead({ tree_id: id, head_seq: chat.statusHead }, path)) return;
        return { key: row, wrap: false, reason: reasons[row.status], open: () => openLoaded(id, path, row.status) };
      }
      const status = session.statusFor(id, path);
      if (!status || !currentHead({ tree_id: id, head_seq: status.head_seq }, path)) return;
      const { state, head_seq } = status;
      if (state !== "waiting" && state !== "unresolved") return;
      return { key: state + head_seq, wrap: false, reason: reasons[state], open: () => openLoaded(id, path, state) };
    }
    if (session.root?.archived_at) return;
    // A newer summary can retire the displayed graph or card before either
    // subscription catches up. The palette's original row may already be gone.
    const row = stars ? desk.summary(id) : undefined;
    if (row && (row.archived_at || row.workspace_key !== session.directoryKey(path))) return;
    const { graph, head } = stars ? currentWorkflow(id, row, chat) : { graph: undefined, head: undefined };
    const root = session.caughtUp ? session.root : null;
    const live = root && (!head || BigInt(root.head_seq) >= BigInt(head));
    if (live && root.pending.length && currentHead(root)) {
      const card = go.pendingTarget(firstCard);
      if (card) {
        const questions = root.pending.filter(item => item.kind === "question").length;
        const approvals = root.pending.length - questions;
        const reason = [approvals && t(`待审批 ${approvals}`, `Pending approval ${approvals}`),
          questions && t(`待回答 ${questions}`, `Pending answer ${questions}`)].filter(Boolean).join(" · ");
        return { ...card, reason };
      }
    }
    if (firstCard) return;
    if (!stars) {
      if (session.loading || session.sessions?.stale || !session.unresolvedTree(id)) return;
      const status = session.statusFor(id);
      if (status && !currentHead({ tree_id: id, head_seq: status.head_seq })) return;
      return { key: "unresolved", wrap: true, reason: reasons.unresolved, open: go.focusLost };
    }
    if (!graph && (!chat?.valid() || chat.summary !== row)) return;
    const state = graph ? graphStatus(graph, session) : row?.status;
    if (!state || !head || !needsAttention(state) || state === "waiting" && live) return;
    // Unknown offers only the existing status check, with no decision to target.
    if (state !== "unknown" && !currentHead({ tree_id: id, head_seq: head })) return;
    const panel = document.getElementById("workflow-progress")!;
    return { key: graph ?? row, reason: reasons[state], wrap: !panel.hidden && !!panel.getClientRects().length, open: go.progress.reveal };
  }

  function nextPending(chats: Map<string, LoadedChat>) {
    const id = session.selectedTree;
    const local = pending(id, chats.get(id));
    if (!local || local.wrap) {
      const ids = [...chats.keys()];
      const start = ids.indexOf(id) + 1;
      for (let i = 0; i < ids.length; i++) {
        const next = ids[(start + i) % ids.length];
        if (next === id) continue;
        const chat = chats.get(next)!;
        const item = pending(next, chat);
        if (item) return { id: next, key: item.key, detail: chat.project + " · " + chat.label };
      }
    }
    if (local) return { id, key: local.key, detail: t("当前会话", "Current conversation") };
  }

  function failure(id: string, chat?: LoadedChat) {
    const here = id === session.selectedTree;
    const path = here ? session.workspace : chat?.path ?? "";
    const stars = session.isWorkflow(id);
    if (!available(id, path, stars) || !here && !chat?.valid()) return;
    if (stars) {
      // A supervisor turn can end while the workflow continues. Only an
      // explicit node failure in the synchronized graph is evidence here.
      if (!here || session.root?.archived_at) return;
      const row = desk.summary(id);
      if (row && (row.archived_at || row.workspace_key !== session.directoryKey(path))) return;
      const { graph } = currentWorkflow(id, row, chat);
      if (!graph || !currentHead(graph)) return;
      const failed = [...graph.nodes.values()].filter(node => node.status === "failed");
      if (failed.length) return { key: graph, reason: t("失败节点 ", "Failed nodes ") + failed.length,
        open: () => go.progress.reveal(true) };
      return;
    }
    const status = session.statusFor(id, path);
    if (!status || !currentHead({ tree_id: id, head_seq: status.head_seq }, path)) return;
    const root = here && session.caughtUp ? session.root : null;
    if (here && (!root || root.archived_at || root.head_seq !== status.head_seq)) return;
    const tasks = root && root.tree_state.filter(node => node.task_id !== id && node.parent_task_id && node.state === "failed");
    const turn = status.state === "failed";
    if (!turn && !tasks?.length) return;
    const reason = [turn && t("轮次失败", "Turn failed"), tasks?.length && t(`${tasks.length} 个子任务失败`,
      tasks.length === 1 ? "1 failed subtask" : `${tasks.length} failed subtasks`)]
      .filter(Boolean).join(" · ");
    return { key: status.head_seq, reason, open: !here ? () => openLoaded(id, path, "failed") : tasks?.length ? go.failed : go.turn };
  }

  const title = t("待办与失败清单", "Review queue");
  const scope = t("仅限已加载的项目和会话", "Attention and failures in loaded chats");
  const trigger = element("button", title + " ›", "quiet review-open");
  const activity = document.getElementById("activity-panel")!;
  activity.append(trigger);
  const dialog = element("dialog", "", "review-queue");
  const heading = element("h2", title);
  const close = element("button", t("关闭", "Close"), "quiet");
  const header = element("header", "", "line");
  header.append(heading, close);
  const note = element("p", t("仅显示已加载的项目和会话。提问按组计数，子任务和节点失败仅限当前已同步的视图。",
    "Loaded projects and chats only. Each question group counts once. Subtask and node failures require a synced view."));
  const list = element("div", "", "review-items");
  dialog.setAttribute("aria-label", title);
  dialog.append(header, note, list);
  document.body.append(dialog);
  close.onclick = () => dialog.close();
  dialog.onclose = () => list.replaceChildren();

  function render() {
    const { connection, generation, workspace, selectedTree } = session;
    const chats = loadedChats(session, desk);
    const ids = new Set(chats.keys());
    if (selectedTree) ids.add(selectedTree);
    const projects = new Map<string, HTMLElement>();
    const focused = list.contains(document.activeElement) ? (document.activeElement as HTMLElement).dataset.target : undefined;
    let restore: HTMLElement | undefined;
    for (const id of ids) {
      const chat = chats.get(id);
      const path = id === selectedTree ? workspace : chat!.path;
      const key = session.directoryKey(path);
      const row = element("div", "", "review-item");
      const name = chat && session.directoryKey(chat.path) === key ? chat.label : shortId(id);
      row.append(element("bdi", name), element("span", (session.isWorkflow(id) ? t("群星", "Stars") : "Agent") + " · " + shortId(id)));
      const actions = element("div", "", "line");
      for (const query of [pending, failure]) {
        const target = query(id, chat);
        if (!target) continue;
        const failed = query === failure;
        const button = element("button", target.reason + " ›", failed ? "quiet status-failed" : "quiet status-pending");
        button.dataset.target = id + (failed ? "/failure" : "/attention");
        if (button.dataset.target === focused) restore = button;
        button.onclick = () => {
          if (!dialog.open || !button.isConnected || document.visibilityState === "hidden") return;
          const current = query(id, chat);
          if (connection !== session.connection || generation !== session.generation || session.selectedTree !== selectedTree
            || workspace !== session.workspace || key !== session.directoryKey(path) || !current || current.key !== target.key) {
            render();
            return;
          }
          dialog.close();
          if (!canNavigate()) return;
          if (id === selectedTree) desk.show(session.workflowTree ? "workflow" : "agent", true);
          current.open();
        };
        actions.append(button);
      }
      if (!actions.childElementCount) continue;
      if (!projects.has(key)) {
        const group = element("section");
        group.append(element("h3", projectLabel(session, path)), element("bdi", path));
        projects.set(key, group);
      }
      row.append(actions);
      projects.get(key)!.append(row);
    }
    list.replaceChildren(...projects.values());
    if (!projects.size) list.append(element("p", t("已加载的会话中暂无待办或失败。", "No items in the loaded chats.")));
    if (focused) (restore ?? close).focus({ preventScroll: true });
  }

  function open() {
    if (!session.hasIndex || !canNavigate() || dialog.open) return;
    if (activity.matches(":popover-open")) activity.hidePopover();
    render();
    dialog.showModal();
    close.focus();
  }
  trigger.onclick = open;
  function update() {
    trigger.hidden = !session.hasIndex;
    if (dialog.open) {
      if (!session.hasIndex) dialog.close();
      else render();
    }
    afterOpen?.();
  }
  update();
  return { title, scope, open, update, interrupt, nextPending, pending };
}
