import { t } from "./i18n";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { WorkflowRef } from "./types";
import type { createWorkflowStart } from "./workflow-start";

export function createWorkflowHome(session: ThreadSession, starts: ReturnType<typeof createWorkflowStart>,
  newTask: () => void) {
  const launch = document.getElementById("workflow-launch")!;
  const heading = element("h2", "", "workflow-launch-title");
  const steps = element("div", "", "workflow-steps");
  const target = element("div", "", "workflow-start-options");
  const message = element("p", "", "workflow-muted");
  message.setAttribute("role", "status");
  const host = element("section", "", "workflow-start inline-start");
  launch.append(heading, steps, target, message, host);
  let selection: { ref: WorkflowRef; workspace: string | undefined; name: string } | undefined;
  let preparedWorkspace = "";
  let epoch = 0;
  let signature = "";
  let owner = session.connection;
  let negotiated = owner.status === "connected" ? owner.negotiated : undefined;

  async function reload(focus?: "project" | "task") {
    const token = ++epoch;
    const item = selection;
    preparedWorkspace = "";
    starts.reset();
    target.replaceChildren();
    steps.replaceChildren();
    host.hidden = true;
    heading.textContent = "";
    message.textContent = "";
    message.classList.remove("sc-busy");
    message.setAttribute("aria-busy", "false");
    if (!item || launch.hidden) return;
    const { connection, generation } = session;
    if (connection.status !== "connected" || !session.allows("workflow_get") || !session.allows("workflow_start")) {
      message.textContent = connection.status === "connected"
        ? t("当前连接没有启动工作流的权限。", "This connection cannot start workflows.")
        : t("请先连接本机 Core。", "Connect to the local Core first.");
      return;
    }
    heading.textContent = item.name;
    if (session.deleteBlocked) {
      message.textContent = t("请先核实删除结果。", "Verify the deletion first.");
      return;
    }
    const ack = connection.negotiated;
    const current = () => epoch === token && selection === item && !launch.closest("[hidden]")
      && session.generation === generation && session.connection === connection && connection.negotiated === ack
      && session.allows("workflow_start") && !session.deleteBlocked;
    const previous = document.activeElement;
    message.classList.add("sc-busy");
    message.setAttribute("aria-busy", "true");
    message.textContent = t("正在读取项目…", "Loading projects…");
    const data = await starts.targets.resolve(current, item.workspace);
    if (!data || !current()) return;
    message.classList.remove("sc-busy");
    message.setAttribute("aria-busy", "false");
    message.textContent = "";
    const { workspace } = data;
    target.append(starts.targets.controls(data, host, current, path => {
      if (!current()) return;
      const refocus = target.contains(document.activeElement) || document.activeElement === document.body;
      item.workspace = path;
      void reload(refocus ? "project" : undefined);
    }));
    if (workspace) {
      preparedWorkspace = workspace;
      host.hidden = false;
      starts.inline(item.ref, host, workspace, name => { item.name = heading.textContent = name; }, { steps, target });
    }
    if (focus && (document.activeElement === previous || document.activeElement === document.body)) {
      const field = focus === "task" && workspace ? host.querySelector("textarea") : target.querySelector("select");
      field?.focus({ preventScroll: true });
    }
  }

  function update(visible: boolean) {
    const ack = session.connection.status === "connected" ? session.connection.negotiated : undefined;
    const next = visible && selection
      ? JSON.stringify([session.generation, ack?.instance_id, ack?.mode, ack?.capabilities,
        session.deleteBlocked, !!preparedWorkspace && !starts.targets.usable(preparedWorkspace)]) : "";
    launch.hidden = !next;
    if (signature === next && session.connection === owner && negotiated === ack) return;
    signature = next;
    owner = session.connection;
    negotiated = ack;
    void reload("task");
  }

  // Entering preparation is an explicit route. Changing its target never
  // selects a session, and a refresh never chooses a replacement definition.
  function use(ref: WorkflowRef, workspace?: string, name = ref.workflow_id) {
    const { scope, workflow_id, revision } = ref;
    selection = { ref: { scope, workflow_id, revision }, workspace, name };
    signature = "";
    newTask();
    update(true);
  }
  function clear() {
    selection = undefined;
    update(false);
  }
  starts.onUse(use);
  return { update, use, reload, clear, get preparing() { return !!selection; } };
}
