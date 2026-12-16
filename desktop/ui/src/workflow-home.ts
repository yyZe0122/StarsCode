import { workflows_list, type WorkflowWorkspace } from "./bridge";
import { compareBusinessIds, validBusinessId } from "./business-id";
import { t } from "./i18n";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { WorkflowSummary, WorkflowsListParams } from "./types";
import { workflowSource } from "./workflow-detail";
import { diagnosticText } from "./workflow-diagnostics";
import type { createWorkflowStart } from "./workflow-start";

export function createWorkflowHome(session: ThreadSession, starts: ReturnType<typeof createWorkflowStart>) {
  const { targets } = starts;
  const section = element("section", "", "enabled-workflows");
  const heading = element("h3", t("已启用工作流", "Enabled workflows"));
  heading.tabIndex = -1;
  const target = element("div");
  const list = element("ul");
  const message = element("p", "", "workflow-muted");
  message.setAttribute("role", "status");
  const more = element("button", t("显示更多", "Show more"), "quiet");
  section.append(target, heading, list, message, more);
  let epoch = 0;
  let chooseProject: ((event: MouseEvent) => void) | undefined;

  function row(item: WorkflowSummary, global: WorkflowWorkspace | undefined, current: () => boolean) {
    const { workflow_id, revision, scope, display_name, diagnostic } = item;
    const entry = element("li");
    const text = element("div");
    text.append(element("strong", display_name), element("code", workflow_id), element("span", workflowSource(item)));
    if (diagnostic) text.append(element("p", diagnosticText(diagnostic), "workflow-start-warning"));
    const run = element("button", t("运行…", "Run…"), "primary");
    run.setAttribute("aria-haspopup", "dialog");
    run.setAttribute("aria-label", [run.textContent, display_name, workflow_id].join(" · "));
    const allowed = () => session.connection.status === "connected" && session.connection.negotiated.capabilities.includes("workflows_run");
    run.disabled = !!diagnostic || !allowed() || !global && targets.globalTarget(session.workspace);
    if (!allowed()) run.title = t("本次连接缺少启动权限。", "Workflow launch access required.");
    run.onclick = event => {
      if (event.detail > 1 || run.disabled || !list.contains(run) || !current() || !allowed()) return;
      void starts.openHome({ workflow_id, revision, scope }, run, current);
    };
    entry.append(text, run);
    return entry;
  }

  async function reload() {
    const token = ++epoch;
    const { connection, workspace } = session;
    if (section.contains(document.activeElement)) heading.focus();
    more.hidden = true;
    list.replaceChildren();
    target.replaceChildren();
    chooseProject = undefined;
    if (connection.status !== "connected") {
      message.textContent = t("连接本机 Core 后查看已启用工作流。", "Connect to the local Core to see enabled workflows.");
      return;
    }
    const ack = connection.negotiated;
    const instance = ack.instance_id;
    const current = () => token === epoch && session.workspace === workspace && session.connection === connection
      && connection.status === "connected" && connection.negotiated === ack && instance === ack.instance_id;
    message.textContent = t("正在读取工作流…", "Loading workflows…");
    const global = await targets.preview();
    if (!current()) return;
    const controls = targets.controls(global, current, path => {
      if (targets.use(path) && current()) void reload();
    });
    chooseProject = controls.chooseProject;
    target.append(controls.box);
    const readable = () => current() && ack.capabilities.includes("workflows_read");
    if (!readable()) {
      message.textContent = t("本次连接没有工作流读取权限。", "This connection cannot read workflows.");
      return;
    }
    const physical = targets.globalTarget(workspace);
    let cursor = "";
    async function load() {
      if (!readable()) return;
      more.disabled = true;
      try {
        // A physical page can contain only archived rows. Advance with the
        // original ID from Core even when there is nothing to render yet.
        for (;;) {
          const params: WorkflowsListParams = physical ? { scope: "global" } : { workspace };
          if (cursor) params.after_id = cursor;
          const page = await workflows_list({ params });
          if (!readable()) return;
          let last = cursor;
          if (typeof page.truncated !== "boolean" || !Array.isArray(page.workflows)) throw new Error();
          for (const item of page.workflows) {
            if (!validBusinessId(item.workflow_id) || compareBusinessIds(item.workflow_id, last) <= 0
                || !/^[a-f0-9]{64}$/.test(item.revision) || !item.display_name.trim()
                || (physical ? item.scope !== "global" || !["active", "archived"].includes(item.state)
                  : !["global", "workspace", "project"].includes(item.scope) || item.state !== "active" || item.shadowed_by)) {
              throw new Error();
            }
            last = item.workflow_id;
          }
          if (page.truncated ? last === cursor || page.next_after_id !== last : page.next_after_id !== undefined) throw new Error();
          const rows = page.workflows.filter(item => item.state === "active").map(item => row(item, global, readable));
          list.append(...rows);
          cursor = last;
          if (page.truncated && !rows.length) continue;
          more.hidden = !page.truncated;
          more.disabled = false;
          message.textContent = list.children.length ? "" : t("还没有已启用的工作流。可从预设开始。",
            "No enabled workflows yet. Start with a preset.");
          if (more.hidden && document.activeElement === more) heading.focus();
          break;
        }
      } catch {
        if (!readable()) return;
        more.hidden = true;
        message.textContent = t("工作流读取失败，请刷新重试。", "Could not load workflows. Refresh to retry.");
      }
    }
    more.onclick = () => { if (!more.disabled && !more.hidden) void load(); };
    await load();
  }

  return { section, reload, chooseProject(event: MouseEvent) { chooseProject?.(event); }, pause() { epoch++; } };
}
