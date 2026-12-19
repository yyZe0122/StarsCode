import { workflows_list } from "./bridge";
import { compareBusinessIds, validBusinessId } from "./business-id";
import { t } from "./i18n";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { WorkflowRef, WorkflowSummary, WorkflowsListParams } from "./types";
import { diagnosticText } from "./workflow-diagnostics";
import { workflowPresets } from "./workflow-presets";
import { openWorkflowPresets } from "./workflow-preset-library";
import type { createWorkflowStart } from "./workflow-start";
import { workspaceKey } from "./workflow-workspace";

export function createWorkflowHome(session: ThreadSession, starts: ReturnType<typeof createWorkflowStart>,
  newTask: () => void) {
  const launch = document.getElementById("workflow-launch")!;
  const project = element("details");
  const target = element("div");
  project.append(element("summary", t("运行目录", "Run folder")), target);
  const selector = element("select");
  const label = element("label", t("星链", "Chain"));
  const refresh = element("button", t("刷新", "Refresh"), "quiet");
  const bar = element("div", "", "chain-select line");
  label.append(selector);
  bar.append(label, refresh);
  const message = element("p", "", "workflow-muted");
  message.setAttribute("role", "status");
  const host = element("section", "", "workflow-start inline-start");
  launch.append(bar, message, host, project);
  const recent = new Map<string, string>();
  const pending = new Map<string, { host: HTMLElement; form: ReturnType<typeof openWorkflowPresets> }>();
  let active: ReturnType<typeof openWorkflowPresets> | undefined;
  let epoch = 0;
  let signature = "";
  let connection = session.connection;
  let expected: (WorkflowRef & { workspace: string }) | undefined;
  let enabled: WorkflowSummary[] = [];
  const refKey = (ref: WorkflowRef) => ref.scope + "/" + ref.workflow_id;
  const key = () => workspaceKey(session.workspace);

  function detach() {
    starts.reset();
    if (active) {
      for (const cached of pending.values()) if (cached.form === active) cached.host.hidden = true;
      if (!active.retained) {
        active.dismiss();
        for (const [id, cached] of pending) if (cached.form === active) pending.delete(id);
      }
      active = undefined;
    }
    host.replaceChildren();
    host.hidden = true;
  }

  function choose() {
    detach();
    const value = selector.value;
    if (!value) return;
    recent.set(key(), value);
    const item = enabled.find(row => refKey(row) === value);
    host.hidden = false;
    message.textContent = "";
    if (item) {
      if (item.diagnostic) message.textContent = diagnosticText(item.diagnostic);
      else if (expected && expected.workspace === key() && (refKey(expected) !== value || expected.revision !== item.revision)) {
        message.textContent = t("星链版本已变化。请重新选择后核对运行计划。", "Chain revision changed. Select it again to review the plan.");
        selector.value = "";
      } else starts.inline({ scope: item.scope, workflow_id: item.workflow_id, revision: item.revision }, host);
    } else {
      const preset = workflowPresets.find(row => row.key === value)!;
      const id = JSON.stringify([key(), value]);
      const cached = pending.get(id);
      if (cached) {
        cached.host.hidden = false;
        host.append(cached.host);
        active = cached.form;
        active.update();
      } else {
        const box = element("section", "", "quick-preset");
        host.append(box);
        const release = () => {
          pending.delete(id);
          if (active === form) active = undefined;
        };
        const form = openWorkflowPresets(box, session, () => {
          selector.value = "";
          detach();
          selector.focus();
        }, release, starts, release, preset);
        active = form;
        pending.set(id, { host: box, form });
      }
    }
    expected = undefined;
  }

  async function reload() {
    const token = ++epoch;
    const { connection, workspace, generation } = session;
    const current = () => token === epoch && connection === session.connection && workspace === session.workspace
      && generation === session.generation && !launch.hidden;
    detach();
    selector.replaceChildren(new Option(t("选择星链…", "Choose a chain…"), ""));
    target.replaceChildren();
    selector.disabled = true;
    project.open = !workspace;
    refresh.disabled = connection.status !== "connected";
    if (connection.status !== "connected") {
      message.textContent = t("请先连接本机 Core。", "Connect to the local Core first.");
      return;
    }
    message.textContent = t("正在核对可用星链…", "Checking available chains…");
    const global = await starts.targets.preview();
    if (!current()) return;
    target.append(starts.targets.controls(global, current, path => {
      if (current() && starts.targets.use(path) && current()) void reload();
    }).box);
    if (!workspace || !session.allows("workflow_start") || session.worktreeCleaned) {
      message.textContent = !workspace ? t("选择项目或使用全局目录开始。", "Choose a project or use the global folder.")
        : t("此目录或连接无法启动自动化任务。", "This folder or connection cannot start an automation.");
      return;
    }
    enabled = [];
    const physical = starts.targets.globalTarget(workspace);
    let cursor = "";
    try {
      for (;;) {
        const params: WorkflowsListParams = physical ? { scope: "global" } : { workspace };
        if (cursor) params.after_id = cursor;
        const page = await workflows_list({ params });
        if (!current()) return;
        let last = cursor;
        for (const item of page.workflows) {
          if (!validBusinessId(item.workflow_id) || compareBusinessIds(item.workflow_id, last) <= 0
            || !/^[a-f0-9]{64}$/.test(item.revision) || !item.display_name.trim()
            || (physical ? item.scope !== "global" : item.state !== "active" || item.shadowed_by)) throw new Error();
          last = item.workflow_id;
          if (item.state === "active") enabled.push(item);
        }
        if (!page.truncated) break;
        if (last === cursor || page.next_after_id !== last) throw new Error();
        cursor = last;
      }
    } catch {
      if (current()) message.textContent = t("星链目录读取失败，请刷新重试。", "Could not load chains. Refresh to retry.");
      return;
    }
    const saved = element("optgroup");
    saved.label = t("已启用", "Enabled");
    for (const row of enabled) saved.append(new Option(row.display_name + " · " + row.workflow_id, refKey(row)));
    const builtIn = element("optgroup");
    builtIn.label = t("内置预设", "Built-in presets");
    for (const row of workflowPresets) builtIn.append(new Option(row.name, row.key));
    selector.append(saved, builtIn);
    selector.disabled = false;
    selector.value = recent.get(key()) ?? (enabled.length ? refKey(enabled[0]) : workflowPresets[0].key);
    if (!selector.value) {
      message.textContent = t("上次选择的星链已不可用，请重选。任务草稿已保留。", "Chain unavailable. Choose another. Your task draft is safe.");
      expected = undefined;
      return;
    }
    choose();
  }
  selector.onchange = () => { expected = undefined; choose(); };
  refresh.onclick = () => void reload();

  function update(visible: boolean) {
    const next = visible && !session.selectedTree
      ? JSON.stringify([session.generation, session.workspace, session.connection.status, session.worktreeCleaned]) : "";
    launch.hidden = !next;
    if (signature === next && session.connection === connection) return;
    connection = session.connection;
    signature = next;
    if (next) void reload();
    else { epoch++; detach(); }
  }
  function use(ref: WorkflowRef) {
    recent.set(key(), refKey(ref));
    expected = { ...ref, workspace: key() };
    signature = "";
    newTask();
    update(true);
  }
  starts.onUse(use);
  return { update, use, reload };
}
