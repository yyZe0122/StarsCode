import { t } from "./i18n";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { WorkflowRef } from "./types";
import type { createWorkflowStart } from "./workflow-start";

export function createWorkflowHome(session: ThreadSession, starts: ReturnType<typeof createWorkflowStart>,
  newTask: () => void) {
  const launch = document.getElementById("workflow-launch")!;
  const heading = element("h2", "", "workflow-launch-title");
  const target = element("div");
  const message = element("p", "", "workflow-muted");
  message.setAttribute("role", "status");
  const host = element("section", "", "workflow-start inline-start");
  launch.append(heading, target, message, host);
  let selection: { ref: WorkflowRef; workspace: string; name: string } | undefined;
  let epoch = 0;
  let signature = "";
  let owner = session.connection;
  let negotiated = owner.status === "connected" ? owner.negotiated : undefined;

  function reload() {
    const token = ++epoch;
    const item = selection;
    starts.reset();
    target.replaceChildren();
    host.hidden = true;
    heading.textContent = "";
    message.textContent = "";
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
    const { workspace, ref } = item;
    target.append(starts.targets.controls(workspace, host, current, path => {
      if (!current()) return;
      const focus = path && (target.contains(document.activeElement) || document.activeElement === document.body);
      item.workspace = path;
      signature = "";
      update(true);
      if (focus) target.querySelector("select")?.focus({ preventScroll: true });
    }));
    if (!starts.targets.usable(workspace)) return;
    host.hidden = false;
    starts.inline(ref, host, workspace, name => { item.name = heading.textContent = name; });
  }

  function update(visible: boolean) {
    const ack = session.connection.status === "connected" ? session.connection.negotiated : undefined;
    const next = visible && selection
      ? JSON.stringify([session.generation, ack?.instance_id, ack?.mode, ack?.capabilities,
        session.deleteBlocked, starts.targets.usable(selection.workspace)]) : "";
    launch.hidden = !next;
    if (signature === next && session.connection === owner && negotiated === ack) return;
    signature = next;
    owner = session.connection;
    negotiated = ack;
    reload();
  }

  // Entering preparation is an explicit route. Changing its target never
  // selects a session, and a refresh never chooses a replacement definition.
  function use(ref: WorkflowRef, workspace = session.workspace, name = ref.workflow_id) {
    const { scope, workflow_id, revision } = ref;
    selection = { ref: { scope, workflow_id, revision }, workspace: starts.targets.usable(workspace) ? workspace : "", name };
    signature = "";
    newTask();
    update(true);
    if (launch.closest("[hidden]")) return;
    const folder = target.querySelector("select");
    const focus = host.querySelector("textarea") ?? (folder?.disabled ? target.querySelector("button") : folder);
    focus?.focus();
  }
  function clear() {
    selection = undefined;
    update(false);
  }
  starts.onUse(use);
  return { update, use, reload, clear, get preparing() { return !!selection; } };
}
