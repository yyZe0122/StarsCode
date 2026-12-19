import { list_workflow_runs } from "./bridge";
import { locale, t } from "./i18n";
import { shortId } from "./navigation";
import { available } from "./panel-home";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { WorkflowRun } from "./types";
import type { WorkflowSnapshot } from "./workflow-stream";

const time = new Intl.DateTimeFormat(locale, { dateStyle: "short", timeStyle: "short", hour12: false });

function group(run: WorkflowRun, pending: boolean) {
  if (run.state.completed || run.state.terminated) return 3;
  if (run.pending || run.current?.status === "waiting" || pending) return 1;
  return 2;
}

function status(run: WorkflowRun, category: number) {
  if (run.state.completed) return t("已完成", "Completed");
  if (run.state.terminated) return t("已终止", "Terminated");
  if (run.pending?.kind === "lost_run") return t("执行中断 · 待核实", "Run interrupted · Check results");
  if (run.pending) return t("待决策", "Decision needed");
  if (run.current?.status === "waiting") return t("等待审批", "Approval needed");
  if (category === 1) return t("等你处理", "Needs you");
  if (run.state.complete_requested) return t("正在结算", "Finishing");
  if (!run.state.run_id) return t("等待下一轮", "Between turns");
  return t("进行中", "In progress");
}

export function createWorkflowRuns(session: ThreadSession, inspect: (id: string) => void, loaded: () => void) {
  const panel = document.getElementById("workflow-history")!;
  const list = document.getElementById("runs-list")!;
  const notice = document.getElementById("runs-notice")!;
  let workspace = "";
  let epoch = 0;
  let runs: WorkflowRun[] = [];
  let graph: WorkflowSnapshot | undefined;
  let verified = false;
  let partial = false;
  let busy = false;
  let stale = false;

  function render() {
    const supported = available(session, "workflows", "core");
    const descriptions = [t("待处理", "Needs you"), t("运行中", "Running"), t("已完成", "Finished")];
    const rows = new Map<string, { name: string; category: number; info: string; at: string }>();
    for (const [id, row] of session.sessions?.items ?? []) {
      if (row.tree_kind !== "workflow" || session.isRemoved(id)) continue;
      const state = session.statusFor(id)?.state;
      const category = state === "unresolved" || state === "waiting" ? 1 : state === "running" ? 2 : 3;
      rows.set(id, { name: "title" in row ? row.title : shortId(id), category, at: row.updated_at,
        info: t("待核实", "Unverified") });
    }
    for (const row of runs) {
      if (session.isRemoved(row.tree_id)) continue;
      const run = withGraph(row);
      const root = session.root;
      const pending = root && session.caughtUp && root.tree_id === run.tree_id && root.run_id === run.state.run_id
        && BigInt(root.head_seq) >= BigInt(row.head_seq) ? root.pending.length > 0
        : row.interaction_pending && row.state.run_id === run.state.run_id;
      const category = group(run, pending);
      const name = rows.get(run.tree_id)?.name ?? run.workflow_ref.workflow_id;
      const info = [status(run, category), run.current?.node_id ?? run.pending?.node_id].filter(Boolean).join(" · ");
      rows.set(run.tree_id, { name, category, at: run.updated_at, info });
    }
    const focused = list.querySelector<HTMLButtonElement>("button:focus")?.value;
    const sorted = [...rows].sort(([, a], [, b]) => Date.parse(b.at) - Date.parse(a.at));
    list.replaceChildren();
    descriptions.forEach((label, i) => {
      const group = sorted.filter(([, row]) => row.category === i + 1);
      if (!group.length) return;
      list.append(element("h3", label + " · " + group.length));
      for (const [id, row] of group) {
        const button = element("button", "", "quiet run-link");
        button.append(element("strong", row.name), element("span", row.info));
        button.title = [row.name, time.format(new Date(row.at)), id].join("\n");
        button.value = id;
        button.dataset.group = String(i + 1);
        button.setAttribute("aria-current", String(session.selectedTree === id));
        button.disabled = !session.supports("core");
        button.onclick = () => {
          if (!panel.hidden && session.workspace === workspace && button.isConnected && !session.isRemoved(id)) inspect(id);
        };
        list.append(button);
        if (id === focused) button.focus({ preventScroll: true });
      }
    });
    notice.textContent = [
      session.connection.status !== "connected" ? t("已断开，显示上次核实的记录。", "Disconnected. Showing last known runs.")
        : !supported ? t("本次连接无法读取执行图。", "Workflow progress unavailable.")
        : busy ? t("正在读取任务…", "Loading runs…")
        : stale ? t("读取失败，请刷新项目。", "Could not read runs. Refresh the project.")
        : !rows.size ? t("还没有自动化任务。", "No automations yet.") : "",
      partial && t("部分记录不可读。", "Some runs are unreadable."),
    ].filter(Boolean).join(" ");
  }

  // Only the selected tree has a graph subscription. A list page can trail
  // its cursor, so never overwrite a newer graph with an older summary.
  function withGraph(row: WorkflowRun): WorkflowRun {
    if (!graph || graph.workspace !== workspace || graph.tree_id !== row.tree_id ||
        BigInt(graph.state_seq) <= BigInt(row.state_seq)) return row;
    const { state, pending, state_seq, head_seq } = graph;
    const next = { ...row, state, state_seq, head_seq };
    if (pending) next.pending = pending;
    else delete next.pending;
    if (state.run_id) {
      const id = state.in_flight ?? graph.graph.nodes.find(n => n.kind === "star")!.node_id;
      next.current = graph.nodes.get(id)!;
      next.last_run_id = state.run_id;
    } else delete next.current;
    return next;
  }

  function follow(view: WorkflowSnapshot) {
    if (view.workspace !== session.workspace || view.tree_id !== session.selectedTree) return;
    const prior = graph;
    graph = view;
    if (panel.hidden || workspace !== view.workspace) return;
    if ((view.state.completed || view.state.terminated) && prior?.tree_id === view.tree_id
        && !prior.state.completed && !prior.state.terminated) void reload();
    else render();
  }

  async function reload() {
    const token = ++epoch;
    const { connection } = session;
    const online = connection.status === "connected";
    const supported = available(session, "workflows", "core");
    if (workspace !== session.workspace || online && !supported) {
      runs = [];
      verified = partial = false;
    }
    workspace = session.workspace;
    busy = !!workspace && supported;
    stale = false;
    render();
    if (!busy) return;
    const current = () => token === epoch && connection === session.connection && workspace === session.workspace && !panel.hidden;
    const items = new Map<string, WorkflowRun>();
    let after_id = "";
    let incomplete = false;
    try {
      for (;;) {
        const page = await list_workflow_runs({ params: after_id ? { workspace, after_id } : { workspace } });
        if (!current()) return;
        for (const row of page.runs) items.set(row.tree_id, row);
        incomplete ||= page.partial;
        if (!page.next_after_id) break;
        if (page.next_after_id <= after_id) throw new Error();
        after_id = page.next_after_id;
      }
      runs = [...items.values()];
      verified = true;
      partial = incomplete;
    } catch {
      if (!current()) return;
      stale = true;
    }
    busy = false;
    render();
    loaded();
  }

  function reset() {
    if (session.connection.status === "connected" || workspace !== session.workspace) {
      runs = [];
      verified = partial = false;
    } else runs = runs.map(withGraph);
    graph = undefined;
    ++epoch;
    if (!panel.hidden) void reload();
  }

  function reference(tree: string) {
    if (workspace === session.workspace && verified) return runs.find(run => run.tree_id === tree)?.workflow_ref;
  }

  return { follow, reference, reset, render, reload };
}
