import { desktop_notification, list_sessions } from "./bridge";
import { t } from "./i18n";
import { createNotificationSettings, type NotificationPreferences } from "./notification-settings";
import { supportsSessionStatus, validSessionStatus } from "./protocol-helpers";
import type { ThreadSession } from "./session";
import type { ConnectionState, SessionState, SessionSummary, TreeKind, WorkflowSessionSummary } from "./types";
import type { WorkflowSnapshot } from "./workflow-stream";
import type { UpdateBlocker } from "./update-target";
import { ended, graphStatus, permitted, workflowSessionPages } from "./workflow-summaries";

type Status = SessionState | WorkflowSessionSummary["status"];
type Phase = "running" | "unknown" | keyof NotificationPreferences;
type Task = {
  kind: TreeKind;
  workspace: string;
  key: string | undefined;
  head: bigint;
  phase: Phase;
  armed: NotificationPreferences;
  launched: boolean;
};
const off = { finished: false, attention: false };
const interval = 10_000;

function phaseOf(status: Status): Phase {
  switch (status) {
    case "completed": case "failed": case "cancelled": case "terminated": return "finished";
    case "waiting": case "unresolved": case "lost_run": case "needs_decision": return "attention";
    case "between_turns": case "running": return "running";
    case "unknown": return "unknown";
  }
}

export type DesktopNotifications = ReturnType<typeof createDesktopNotifications>;

export function createDesktopNotifications(session: ThreadSession) {
  const problem = document.getElementById("notification-problem")!;
  const settings = createNotificationSettings(configure);
  const known = new Map<string, Task>();
  const active = new Set<string>();
  let mergeWorkflows: ((rows: WorkflowSessionSummary[]) => void) | undefined;
  let connection: ConnectionState | undefined;
  let instance = "";
  let preferences = off;
  let graphTree = "";
  let timer: number | undefined;
  let polling = false;
  let epoch = 0;

  function enabled() {
    return preferences.finished || preferences.attention;
  }

  function allowed(kind: TreeKind) {
    return session.connection === connection && connection.status === "connected"
      && (kind === "workflow" ? permitted(session) : supportsSessionStatus(connection.negotiated));
  }

  function followed(id: string, kind: TreeKind) {
    return session.selectedTree === id && session.caughtUp && (kind === "agent" || graphTree === id);
  }

  function viewing(id: string) {
    return session.selectedTree === id && document.visibilityState !== "hidden" && document.hasFocus()
      && !document.querySelector("#settings-panel[open]") && document.getElementById("thread")!.getClientRects().length > 0;
  }

  async function send(kind: keyof NotificationPreferences | "clear") {
    const token = epoch;
    try {
      await desktop_notification(kind);
      // A successful sibling notification cannot retract another failure.
      if (kind === "clear" && token === epoch) problem.hidden = true;
    } catch {
      if (token !== epoch || !problem.hidden) return;
      problem.textContent = t("Windows 桌面通知操作失败。请在工作台查看任务状态。",
        "Windows desktop notifications failed. Check task status in the workbench.");
      problem.hidden = false;
    }
  }

  function stop() {
    ++epoch;
    if (timer !== undefined) window.clearTimeout(timer);
    timer = undefined;
  }

  function configure(next: NotificationPreferences) {
    const wasEnabled = enabled();
    stop();
    preferences = next;
    // A dormant background task needs a fresh sample for a newly enabled
    // category. Other enabled categories keep their existing baselines.
    for (const [id, task] of known) {
      task.armed = followed(id, task.kind) ? next : {
        finished: task.armed.finished && next.finished, attention: task.armed.attention && next.attention,
      };
    }
    if (wasEnabled && !enabled()) void send("clear");
    schedule();
  }

  function forget(id: string) {
    known.delete(id);
    active.delete(id);
    schedule();
  }

  function baseline(id: string) {
    const task = known.get(id);
    if (!task) return;
    task.armed = off;
    task.launched = false;
  }

  function sample(kind: TreeKind, workspace: string, id: string, seq: string, status: Status, live = true,
    row?: SessionSummary | WorkflowSessionSummary) {
    if (!allowed(kind) || session.isRemoved(id) || session.isArchived(id)) return;
    const previous = known.get(id);
    const head = BigInt(seq);
    const key = row && "workspace_key" in row ? row.workspace_key : session.indexedKey(workspace);
    if (previous && (previous.kind !== kind || head < previous.head
      || previous.key && key && previous.key !== key
      || previous.launched && head === previous.head
      || previous.phase === "finished" && (kind === "workflow" || head === previous.head))) return;
    // Missing evidence cannot end a wait or establish a new one.
    const phase = status === "unknown" && previous && previous.phase !== "finished" ? previous.phase : phaseOf(status);
    // The root and graph can report the same head in either order. The
    // graph alone cannot clear a root interaction at that head.
    if (previous?.head === head && phase === "running" && previous.phase === "attention") return;
    if (row && (session.root?.tree_id === id && BigInt(session.root.head_seq) > head || !session.rememberHead(row))) return;
    const armed = status === "unknown" ? previous?.armed ?? off : preferences;
    known.set(id, { kind, workspace, key: key ?? previous?.key, head, phase, armed, launched: false });
    if (phase === "finished") active.delete(id);
    else active.add(id);
    if ((phase === "finished" || phase === "attention") && previous && previous.phase !== phase
      && (live || previous.launched) && previous.armed[phase] && preferences[phase] && !viewing(id)) {
      void send(phase);
    }
    schedule();
    return true;
  }

  // A confirmed launch may finish before selection or indexing. A receipt
  // arriving after a newer page or stream update must not restart that task.
  function started(kind: TreeKind, workspace: string, id: string, base = "0") {
    if (!allowed(kind) || session.isRemoved(id) || session.isArchived(id)) return;
    const head = BigInt(base);
    const previous = known.get(id);
    if (previous && previous.head > head) return;
    known.set(id, { kind, workspace, key: session.indexedKey(workspace), head, phase: "running", armed: preferences, launched: true });
    active.add(id);
    schedule();
  }

  function agent(row: SessionSummary & { workspace: string }) {
    if (row.tree_kind === "workflow" || !row.state) return;
    const project = session.projectFor(row.workspace);
    if (row.project_id && project && (row.project_id !== project.project_id || row.worktree_id !== project.worktree_id)) return;
    return sample("agent", row.workspace, row.tree_id, row.head_seq, row.state, true, row);
  }

  function workflow(row: WorkflowSessionSummary) {
    if (row.archived_at) return forget(row.tree_id);
    return sample("workflow", row.workspace, row.tree_id, row.head_seq, row.status, true, row);
  }

  function graph(view: WorkflowSnapshot | undefined, live: boolean) {
    graphTree = "";
    if (view && connection?.status === "connected" && view.instance_id === connection.negotiated.instance_id
      && session.workspace === view.workspace && session.selectedTree === view.tree_id && allowed("workflow")) {
      graphTree = view.tree_id;
      sample("workflow", view.workspace, view.tree_id, view.head_seq, graphStatus(view, session), live);
    }
    schedule();
  }

  function sync(live: boolean) {
    if (connection !== session.connection) {
      stop();
      connection = session.connection;
      graphTree = "";
      if (connection.status === "closed") {
        known.clear();
        active.clear();
        if (enabled()) void send("clear");
        return;
      }
      if (connection.status !== "connected") return;
      const { instance_id, mode } = connection.negotiated;
      for (const [id, task] of known) {
        if (instance !== instance_id || !allowed(task.kind)) {
          known.delete(id);
          active.delete(id);
        } else baseline(id);
      }
      instance = instance_id;
      settings.select(mode);
    }
    const root = session.root;
    if (root && session.caughtUp && !root.archived_at) {
      // A workflow turn ending says nothing about the whole workflow. The
      // root still supplies questions and approvals outside the graph.
      if (!session.workflowTree || root.state === "running") {
        sample(session.workflowTree ? "workflow" : "agent", session.workspace, root.tree_id,
          root.head_seq, session.currentState, live);
      }
    }
    if (session.selectedTree !== graphTree) graphTree = "";
    schedule();
  }

  function needed(id: string) {
    const task = known.get(id);
    return !!task && active.has(id) && allowed(task.kind) && !followed(id, task.kind)
      && !session.isRemoved(id) && !session.isArchived(id);
  }

  function schedule() {
    if (polling || !enabled() || connection?.status !== "connected") return;
    for (const id of active) {
      if (!needed(id)) continue;
      timer ??= window.setTimeout(poll, interval);
      return;
    }
    if (timer !== undefined) window.clearTimeout(timer);
    timer = undefined;
  }

  // Keep the UI's navigation cursors and selections untouched. Only sample
  // IDs known at the start of this pass, stopping once their range is covered.
  async function poll() {
    timer = undefined;
    polling = true;
    const token = epoch;
    const models = session.showSessionModels;
    const current = () => token === epoch && session.connection === connection && models === session.showSessionModels && enabled();
    const directories = new Map<string, { workspace: string; ids: Set<string> }>();
    const stars = new Set<string>();
    for (const id of active) {
      if (!needed(id)) continue;
      const { kind, workspace } = known.get(id)!;
      if (kind === "workflow") stars.add(id);
      else {
        const key = session.directoryKey(workspace);
        const group = directories.get(key) ?? { workspace, ids: new Set<string>() };
        group.ids.add(id);
        directories.set(key, group);
      }
    }
    try {
      for (const [key, { workspace, ids }] of directories) {
        let after = "";
        try {
          while (current() && [...ids].some(id => id > after && needed(id))) {
            const page = await list_sessions({ params: { workspace, ...(after && { after_id: after }),
              ...(models && { include_model: true }) } });
            if (!current()) return;
            if (session.directoryKey(workspace) !== key) break;
            if (page.truncated && (!page.next_after_id || page.next_after_id <= after
              || page.next_after_id !== page.sessions.at(-1)?.tree_id)) break;
            const accepted: SessionSummary[] = [];
            for (const row of page.sessions) {
              if (!ids.delete(row.tree_id) || !needed(row.tree_id) || row.archived_at || !validSessionStatus(row, true)) continue;
              const task = known.get(row.tree_id)!;
              if (task.kind !== "agent" || session.directoryKey(task.workspace) !== key || task.key && task.key !== key) continue;
              if (agent({ ...row, workspace })) accepted.push(row);
            }
            if (accepted.length) session.mergeAgentRows(workspace, accepted);
            if (!page.truncated) break;
            after = page.next_after_id;
          }
        } catch {
          // A failed directory is independent of other tasks. Retry next pass.
        }
      }
      for (const view of ["active", "ended"] as const) {
        const more = () => current() && [...stars].some(needed);
        for await (const page of workflowSessionPages(session, view, more)) {
          if (!current()) return;
          const accepted: WorkflowSessionSummary[] = [];
          for (const row of page.workflow_sessions) {
            if (!stars.delete(row.tree_id) || !needed(row.tree_id) || row.archived_at || ended(row.status) !== (view === "ended")) continue;
            const task = known.get(row.tree_id)!;
            const key = task.key ?? session.indexedKey(task.workspace);
            if (task.kind !== "workflow" || !session.knownDirectory(row.workspace, row.workspace_key)
              || !session.knownDirectory(task.workspace, row.workspace_key)
              || (key ? key !== row.workspace_key : session.directoryKey(task.workspace) !== session.directoryKey(row.workspace))) continue;
            if (workflow(row)) accepted.push(row);
          }
          if (accepted.length) mergeWorkflows?.(accepted);
          const next = page.next_after_id;
          if (!next || ![...stars].some(id => id > next && needed(id))) break;
        }
      }
    } catch {
      // Neither a gap nor a failed page is a terminal observation.
    } finally {
      polling = false;
      schedule();
    }
  }

  // Samples include launches and hidden projects even when Windows notices
  // are disabled. Only a known active task blocks here. Native code still
  // waits for the paired Core process to exit.
  function updateBlockers() {
    const blockers: UpdateBlocker[] = [];
    const root = session.root;
    if (root && (root.state === "running" || root.pending.length)
        && (!active.has(root.tree_id) || known.get(root.tree_id)!.phase === "unknown")) blockers.push({
      location: session.workspace + " · " + root.tree_id,
      target: { kind: session.workflowTree ? "progress" : "conversation", workspace: session.workspace, tree: root.tree_id },
      reason: t("请完成待处理项并等待当前轮次结束。", "Resolve pending items and wait for the current turn to finish."),
    });
    for (const id of active) {
      const task = known.get(id)!;
      if (task.phase === "unknown" || session.isRemoved(id) || session.isArchived(id)) continue;
      blockers.push({
        location: [task.kind === "workflow" ? t("群星", "Stars") : "Agent", task.workspace, id].join(" · "),
        target: { kind: task.kind === "workflow" ? "progress" : "conversation", workspace: task.workspace, tree: id },
        reason: task.phase === "attention" ? t("请打开会话完成待处理项，或刷新列表核实状态。",
          "Open the conversation to handle pending items or refresh the list to check its status.")
          : t("请等待任务结束，再打开会话或刷新列表核实。", "Wait for the task to finish, then open the conversation or refresh the list."),
      });
    }
    return blockers;
  }
  return { settings: settings.group, sync, forget, baseline, agent, workflow, started, graph, updateBlockers,
    onWorkflows(merge: (rows: WorkflowSessionSummary[]) => void) { mergeWorkflows = merge; } };
}
