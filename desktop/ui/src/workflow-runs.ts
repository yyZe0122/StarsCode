import { list_workflow_runs } from "./bridge";
import { showAgent } from "./agent-mark";
import { locale, t } from "./i18n";
import { shortId } from "./navigation";
import { action, available, metric, panelHome } from "./panel-home";
import { layers } from "./profiles";
import type { ThreadSession } from "./session";
import { starIcon } from "./star-icons";
import { element } from "./turn";
import type { WorkflowRun } from "./types";
import type { WorkflowTab } from "./workflows";
import { createWorkflowHome } from "./workflow-home";
import type { createWorkflowStart } from "./workflow-start";
import { pendingReason } from "./workflow-progress-rows";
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

export function createWorkflowRuns(session: ThreadSession, manage: (tab: WorkflowTab) => void,
  starts: ReturnType<typeof createWorkflowStart>, inspect: (id: string) => void) {
  const enabled = createWorkflowHome(session, starts);
  const home = panelHome(session, "workflow", { mine: () => manage("mine"), presets: () => manage("presets"), enabled: enabled.section }, refresh, render);
  let workspace = "";
  let epoch = 0;
  let runs: WorkflowRun[] = [];
  let graph: WorkflowSnapshot | undefined;
  let verified = false;
  let partial = false;
  let busy = false;
  let stale = false;

  function card(run: WorkflowRun, category: number, name: string) {
    const { tree_id, current, state, pending, workflow_ref } = run;
    const button = element("button", "", "run-card");
    button.dataset.key = tree_id;
    button.dataset.group = String(category);
    const paused = session.connection.status !== "connected" || stale;
    const badge = element("span", (paused ? t("上次 · ", "Last known · ") : "") + status(run, category), "run-status");
    badge.prepend(starIcon(category === 1 ? "issues" : category === 2 ? "activity" : "workflow"));
    const head = element("span", "", "line run-head");
    head.append(element("strong", name), badge);
    const source = element("span", "", "run-source");
    const summary = session.statusFor(tree_id);
    const root = session.root;
    const supervisor = root?.tree_id === tree_id && root.run_id === run.last_run_id && BigInt(root.head_seq) >= BigInt(run.head_seq)
      ? session.currentAgent : summary?.head_seq === run.head_seq ? summary.agent : undefined;
    if (supervisor) {
      const agent = element("span");
      showAgent(agent, supervisor);
      source.append(t("恒星 ", "Star "), agent, " · ");
    }
    source.append(element("bdi", [layers[workflow_ref.scope], workflow_ref.workflow_id, shortId(tree_id)].join(" · ")));
    button.title = [name, workflow_ref.workflow_id, workflow_ref.revision, tree_id].join("\n");
    const step = current?.node_id ?? pending?.node_id ?? state.in_flight;
    const attempt = current?.attempt_no ?? pending?.attempt_no;
    const progress = element("span", "", "run-step");
    const node = step || (pending?.edge_id ? t("连线 ", "Edge ") + pending.edge_id
      : state.completed ? t("已交付", "Delivered") : state.terminated ? t("执行结束", "Execution ended")
      : state.can_seed ? t("准备初始输入", "Preparing inputs") : state.can_complete ? t("已满足完成条件", "Ready to complete")
      : state.run_id ? t("恒星监督中", "Star supervising") : t("本轮结束", "Turn ended"));
    const symbol = current?.status === "waiting" ? "issues" : state.in_flight ? "planet" : "star";
    progress.append(starIcon(symbol), element("bdi", node));
    if (current && current.task_id !== tree_id && current.status !== "waiting") {
      const actor = session.callAgent(tree_id, current.run_id, current.task_id, current.admission_seq);
      if (actor) {
        const agent = element("span");
        showAgent(agent, actor);
        progress.append(agent);
      }
    }
    if (attempt) progress.append(element("span", t("第 ", "Attempt ") + attempt.toLocaleString(locale) + t(" 次", "")));
    button.append(head, source, progress);
    if (pending) button.append(element("span", pendingReason(pending), "run-blocker"));
    const foot = element("span", "", "line run-foot");
    const updated = element("time", time.format(new Date(run.updated_at)));
    updated.dateTime = updated.title = run.updated_at;
    const used = state.total_attempts.toLocaleString(locale);
    const remaining = state.remaining_attempts.toLocaleString(locale);
    foot.append(element("span", t("已尝试 ", "Attempts ") + used + t(" 次 · 剩余 ", " · Left ") + remaining),
      updated, starIcon("chevron"));
    button.append(foot);
    const owner = session.connection;
    button.disabled = paused || busy;
    button.onclick = event => {
      if (event.detail > 1 || !button.isConnected || button.disabled || home.panel.hidden
        || session.workspace !== workspace || session.connection !== owner || session.isRemoved(tree_id)) return;
      inspect(tree_id);
    };
    return button;
  }

  function render() {
    const { query, selected } = home;
    const connected = session.connection.status === "connected";
    const supported = available(session, "list_workflow_runs", "workspace_index", "workflows_view");
    const notice = session.connection.status === "connecting" ? t("正在连接，更新暂停。", "Connecting. Updates paused.")
      : !connected ? t("连接已断开，更新暂停。", "Disconnected. Updates paused.")
      : !workspace ? "" : !supported ? t("本次连接不能读取执行记录。需要工作区索引和群星进度权限。", "Runs require the workflow list, workspace index and workflow view permissions.")
      : busy ? t("正在核实执行记录…", "Checking runs…")
      : stale ? t("读取失败，请刷新重试。", "Could not load runs. Refresh to retry.") : "";
    home.status([notice, verified && (!connected || stale || busy) && t("显示上次核实的记录。", "Showing last verified runs."),
      partial && t("部分会话无法读取，统计仅含可读记录。", "Some conversations are unreadable. Counts cover readable runs only.")].filter(Boolean).join(" "), busy);
    const rows = runs.filter(row => !session.isRemoved(row.tree_id)).map(row => {
      const run = withGraph(row);
      const entry = session.sessions?.items.get(run.tree_id);
      const name = entry && "title" in entry ? entry.title : run.workflow_ref.workflow_id;
      const { root } = session;
      const pending = root && session.caughtUp && root.tree_id === run.tree_id && root.run_id === run.state.run_id
        && BigInt(root.head_seq) >= BigInt(row.head_seq)
        ? root.pending.length > 0
        : row.interaction_pending && row.state.run_id === run.state.run_id;
      const category = group(run, pending);
      return { run, name, category };
    });
    rows.sort((a, b) => a.category - b.category || Date.parse(b.run.updated_at) - Date.parse(a.run.updated_at)
      || a.run.tree_id.localeCompare(b.run.tree_id));
    const counts = [0, 0, 0, 0];
    for (const row of rows) counts[row.category]++;
    const metrics = verified ? [t("等你处理", "Needs you"), t("进行中", "In progress"), t("已结束", "Ended")]
      .map((label, index) => metric(label, counts[index + 1].toLocaleString(locale))) : [];
    const visible = rows.filter(({ category, name, run }) => (!selected || category === selected)
      && (!query || [name, run.tree_id, run.workflow_ref.workflow_id, run.current?.node_id, run.pending?.node_id, run.pending?.edge_id]
        .join(" ").toLocaleLowerCase(locale).includes(query)));
    let empty = "";
    let next: HTMLButtonElement | undefined;
    if (connected && !workspace) {
      empty = t("使用全局目录或选择项目后可查看执行记录。", "Use the global folder or choose a project to see its runs.");
    } else if (connected && !busy && !rows.length) {
      if (stale) next = action("refresh", t("重试", "Retry"), reload);
      empty = !supported ? t("执行记录不可用", "Runs unavailable") : stale || partial
        ? t("未读到可用的执行记录", "No readable runs") : t("此目录还没有执行记录", "No runs in this folder yet");
    }
    home.show(visible.map(({ run, category, name }) => card(run, category, name)), metrics, !!rows.length, empty, next);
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
    if (home.panel.hidden || workspace !== view.workspace) return;
    if ((view.state.completed || view.state.terminated) && prior?.tree_id === view.tree_id
        && !prior.state.completed && !prior.state.terminated) void reload();
    else render();
  }

  async function reload() {
    const token = ++epoch;
    const { connection } = session;
    const online = connection.status === "connected";
    const supported = available(session, "list_workflow_runs", "workspace_index", "workflows_view");
    if (workspace !== session.workspace || online && !supported) {
      runs = [];
      verified = partial = false;
    }
    workspace = session.workspace;
    busy = !!workspace && supported;
    stale = false;
    render();
    if (!busy) return;
    const current = () => token === epoch && connection === session.connection && workspace === session.workspace && !home.panel.hidden;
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
  }

  function refresh() {
    return Promise.all([enabled.reload(), reload()]);
  }

  function reset() {
    if (session.connection.status === "connected" || workspace !== session.workspace) {
      runs = [];
      verified = partial = false;
    } else runs = runs.map(withGraph);
    graph = undefined;
    if (!home.panel.hidden) void refresh();
  }

  return { panel: home.panel, title: home.title, follow, reset, render, reload: refresh,
    enabled, hide() { epoch++; enabled.pause(); starts.reset(); home.hide(); } };
}
