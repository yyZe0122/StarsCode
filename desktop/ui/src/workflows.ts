import { workflow_get, workflow_preflight, workflows_list } from "./bridge";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type {
  BridgeError, Capability, ConnectionState, ProfileScope, WorkflowGetResult, WorkflowRef, WorkflowSummary,
  WorkflowsListParams,
} from "./types";
import { workflowDetail, workflowSource } from "./workflow-detail";
import { diagnosticText, workflowProblem, workflowReport, type WorkflowLocation } from "./workflow-diagnostics";
import { openWorkflowManagement, type WorkflowAction, type WorkflowCheck } from "./workflow-management";
import "./workflows.css";

export interface WorkflowSelection {
  readonly workspace: string;
  readonly scope: ProfileScope | undefined; // undefined for the effective view
  readonly ref: WorkflowRef;
  readonly saved: WorkflowGetResult;
  current(): boolean;
  effective(): Promise<WorkflowGetResult>;
  locate(target: WorkflowLocation): boolean;
}

interface WorkflowDetailActions {
  mount(item: WorkflowSelection, actions: HTMLElement, generation: () => number | undefined, dismiss: () => void): void;
  reset(): void;
}

function byId<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

function target(workspace: string, scope?: ProfileScope): WorkflowsListParams {
  if (workspace) return scope ? { workspace, scope } : { workspace };
  if (scope === "global") return { scope };
  throw { code: "invalid_workspace" };
}

async function read(workspace: string, scope: ProfileScope | undefined, ref: WorkflowRef) {
  if (scope && scope !== ref.scope) throw { code: "workflow_conflict" };
  const saved = await workflow_get({ params: { ...target(workspace, scope), workflow_id: ref.workflow_id } });
  if (saved.scope !== ref.scope || saved.revision !== ref.revision || saved.workflow.workflow_id !== ref.workflow_id
      || (!scope && saved.workflow.state !== "active")) throw { code: "workflow_conflict" };
  return saved;
}

export function createWorkflows(session: ThreadSession, extra?: WorkflowDetailActions) {
  const entry = byId<HTMLButtonElement>("open-workflows");
  const panel = byId<HTMLDialogElement>("workflows-panel");
  const path = byId("workflows-workspace");
  const context = byId("workflows-context");
  const close = byId("workflows-close");
  const back = byId("workflows-back");
  const scopes = panel.querySelectorAll<HTMLInputElement>("input[name=workflow-scope]");
  const page = byId("workflows-page");
  const list = byId("workflows-list");
  const detail = byId("workflow-detail");
  const refreshButton = byId<HTMLButtonElement>("workflows-refresh");
  const create = element("button", "新建", "quiet");
  refreshButton.before(create);
  const notice = element("div", "", "line workflow-notice");
  const message = element("p");
  message.setAttribute("role", "status");
  message.tabIndex = 0;
  const resume = element("button", "查看操作");
  notice.append(message, resume);
  notice.hidden = true;
  context.after(notice);
  const prev = byId<HTMLButtonElement>("workflows-prev");
  const next = byId<HTMLButtonElement>("workflows-next");
  const cursors: string[] = [];
  let after: string | undefined;
  let scope: ProfileScope | undefined;
  let workspace = "";
  let connection: ConnectionState | undefined;
  let selected: WorkflowSelection | undefined;
  let epoch = 0;
  let previewEpoch = 0;
  let editGeneration = 0;
  let management: ReturnType<typeof openWorkflowManagement> | undefined;

  function supports(capability: Capability) {
    const live = session.connection;
    return live.status === "connected" && live === connection && workspace === session.workspace
      && live.negotiated.major === 1 && live.negotiated.minor === 7 && live.negotiated.capabilities.includes(capability);
  }

  function controls() {
    entry.disabled = !management && !supports("workflows_read") && !supports("workflows_manage");
    create.hidden = !scope || !supports("workflows_manage");
    create.disabled = !!management;
    detail.querySelectorAll<HTMLButtonElement>(".workflow-actions button").forEach(button => {
      button.disabled = !!management;
    });
  }

  function manage(action: WorkflowAction, trigger: HTMLButtonElement, item?: WorkflowSelection, check?: WorkflowCheck) {
    if (!panel.open || management || !scope || connection?.status !== "connected" || !supports("workflows_manage")) return;
    if (action !== "create" && (!item || item !== selected || !item.current() || item.scope !== scope
        || item.ref.scope !== scope || item.saved.scope !== scope || item.saved.workflow.workflow_id !== item.ref.workflow_id
        || item.saved.revision !== item.ref.revision)) return;
    if (action === "create" && !selected && panel.classList.contains("inspecting")) {
      // Retire an unfinished detail read before it can invalidate the new form.
      reset();
      directory();
    }
    const layer = scope;
    const original = workspace;
    const opened = epoch;
    // The dialog keeps its own physical layer and ID. A new grant covers
    // only the current view of the original workspace, never a later ACK.
    function authorize() {
      if (!panel.open || workspace !== original || connection?.status !== "connected" || !supports("workflows_manage")) return;
      const owner = connection;
      const ack = owner.negotiated;
      const instance = ack.instance_id;
      const token = epoch;
      const current = () => panel.open && token === epoch && workspace === original && connection === owner
        && owner.negotiated === ack && ack.instance_id === instance && supports("workflows_manage");
      return { ack, current };
    }
    ++previewEpoch;
    ++editGeneration;
    detail.querySelector(".workflow-preview")?.replaceChildren();
    management = openWorkflowManagement({
      panel, session, action, scope, workspace, saved: item?.saved, authorize, check,
      suspend(text, focus) {
        message.textContent = text;
        notice.hidden = false;
        if (focus) resume.focus();
      },
      finish(reload) {
        management = undefined;
        notice.hidden = true;
        controls();
        // Don't displace a different selection made while the form was suspended.
        if (panel.open && workspace === original) {
          if (reload && opened === epoch) refresh();
          else if (opened === epoch) return trigger.focus();
          else if (reload && !panel.classList.contains("inspecting") && (!scope || layer === scope)) void load();
        }
        if (panel.open) (refreshButton.disabled ? close : refreshButton).focus();
      },
    });
    controls();
  }
  create.onclick = () => manage("create", create);
  resume.onclick = () => management?.resume();

  function actions(item: WorkflowSelection, view: ReturnType<typeof workflowDetail>, check?: WorkflowCheck) {
    if (!supports("workflows_manage")) return;
    if (!item.scope) {
      const layer = { global: "全局", workspace: "工作区", project: "项目" }[item.ref.scope];
      view.hint.after(element("p", `切到「${layer}」可编辑或撤下此版本。`, "workflow-muted"));
      return;
    }
    const bar = element("div", "", "line workflow-actions");
    function add(action: WorkflowAction, text: string) {
      const button = element("button", text);
      button.disabled = !!management;
      button.onclick = () => manage(action, button, item, check);
      bar.append(button);
    }
    add("save", "编辑");
    if (item.saved.workflow.state === "active") add("archive", "归档…");
    else add("restore", "恢复…");
    add("delete", "永久删除…");
    view.hint.after(bar);
  }

  // A new page, selection or connection retires all requests for the previous
  // view, even if we immediately return to the same workspace and revision.
  function reset() {
    extra?.reset();
    selected = undefined;
    const token = ++epoch;
    management?.update();
    return () => panel.open && token === epoch && supports("workflows_read");
  }

  function unavailable(error: unknown) {
    reset();
    const lostFocus = detail !== document.activeElement && detail.contains(document.activeElement);
    const reload = element("button", "刷新目录");
    reload.onclick = refresh;
    detail.replaceChildren(workflowProblem(error), reload);
    detail.scrollTop = 0;
    if (lostFocus) reload.focus();
  }

  function preview(item: WorkflowSelection, row: WorkflowSummary, view: ReturnType<typeof workflowDetail>) {
    const { workspace, ref: workflow_ref } = item;
    const { hint, actions, output } = view;
    hint.textContent = row.state === "archived" ? "已归档的工作流不能预检。"
      : row.shadowed_by ? "此版本已被遮蔽，请从有效列表重选。"
      : !workspace ? "请先打开项目，再预检有效版本。"
      : !supports("workflows_use") ? "本次连接不支持工作流预检。" : "";
    if (hint.textContent) return;
    hint.textContent = "仅检查当前项目已保存的有效版本，不启动任务。实际准入以运行时为准。";
    const check = element("button", "预检", "primary");
    actions.append(check);
    output.className = "workflow-preview";
    const run: WorkflowCheck = async (valid, destination, locate, diagnostic, expired) => {
      const current = () => valid() && item.current() && supports("workflows_use");
      if (!current()) return;
      destination.textContent = "正在核对有效版本…";
      let verified = false;
      try {
        const saved = await item.effective();
        if (!current() || session.connection.status !== "connected") return;
        verified = true;
        destination.textContent = "正在逐节点预检…";
        const result = await workflow_preflight({
          ack: session.connection.negotiated, params: { workspace, workflow_ref },
          expected_node_ids: saved.workflow.nodes.map(n => n.node_id),
        });
        if (current()) destination.replaceChildren(workflowReport(result, target => current() && locate(target)));
      } catch (error) {
        if (!current()) return;
        const code = (error as BridgeError)?.code;
        if (expired && (code === "workflow_conflict" || code === "not_found" || code === "protocol_error")) return expired(error);
        // An effective read error alone does not identify the graph revision.
        destination.replaceChildren(workflowProblem(error, verified ? diagnostic : undefined));
      }
    };
    check.onclick = async () => {
      if (check.ariaDisabled === "true") return;
      const token = ++previewEpoch;
      check.ariaDisabled = "true";
      await run(() => token === previewEpoch, output, item.locate, view.diagnostic, unavailable);
      check.ariaDisabled = "false";
    };
    return run;
  }

  async function inspect(row: WorkflowSummary, button: HTMLButtonElement, jump: boolean) {
    if (!panel.open || !list.contains(button) || !supports("workflows_read")) return;
    const current = reset();
    const ref = { scope: row.scope, workflow_id: row.workflow_id, revision: row.revision };
    list.querySelector("[aria-current]")?.removeAttribute("aria-current");
    button.setAttribute("aria-current", "true");
    panel.classList.add("inspecting");
    detail.replaceChildren(element("p", "正在读取工作流…", "workflow-muted"));
    detail.scrollTop = 0;
    detail.focus();
    try {
      const saved = await read(workspace, scope, ref);
      if (!current()) return;
      if (saved.workflow.state !== row.state) throw { code: "workflow_conflict" };
      const view = workflowDetail(saved, row);
      // Only hand out the saved graph (including port declarations) after
      // re-resolving the exact revision across all layers of this workspace.
      const effective = async () => {
        if (!current() || !workspace) throw { code: "workflow_conflict" };
        const generation = editGeneration;
        const result = await read(workspace, undefined, ref);
        if (!current() || generation !== editGeneration) throw { code: "workflow_conflict" };
        return result;
      };
      selected = { workspace, scope, ref, saved, current, effective, locate: target => current() && view.locate(target) };
      const check = preview(selected, row, view);
      actions(selected, view, check);
      if (!scope && workspace && !saved.diagnostic) {
        extra?.mount(selected, view.actions, () => current() && !management ? editGeneration : undefined, dismiss);
      }
      detail.replaceChildren(view.body);
      // Referenced profiles can change without changing this graph's revision.
      if (jump && row.diagnostic) {
        const d = saved.diagnostic;
        if (!d || d.field !== row.diagnostic.field || d.reason !== row.diagnostic.reason
            || d.node_id !== row.diagnostic.node_id || d.edge_id !== row.diagnostic.edge_id) {
          view.output.textContent = "目录中的诊断已变化，请核对当前详情。";
        } else if (document.activeElement === detail) selected.locate(d);
      }
    } catch (error) {
      if (current()) unavailable(error);
    }
  }

  function rowItem(row: WorkflowSummary) {
    const item = element("li");
    const button = element("button", "", "quiet workflow-row");
    button.append(element("span", row.display_name), element("code", row.workflow_id),
      element("code", row.revision.slice(0, 12)), element("span", workflowSource(row)));
    button.title = [row.display_name, row.workflow_id, row.revision].join("\n");
    button.onclick = () => void inspect(row, button, false);
    item.append(button);
    if (row.diagnostic) {
      const issue = element("button", diagnosticText(row.diagnostic), "quiet workflow-warning");
      issue.title = row.diagnostic.reason;
      issue.onclick = () => void inspect(row, button, true);
      item.append(issue);
    }
    return item;
  }

  function directory() {
    const row = list.querySelector<HTMLButtonElement>("[aria-current]");
    panel.classList.remove("inspecting");
    row?.removeAttribute("aria-current");
    detail.scrollTop = 0;
    context.textContent = !workspace ? "打开项目后可查看工作区、项目和有效版本，并预检工作流。"
      : scope === "project" ? "项目工作流可随 Git 分享，请勿包含凭据或宿主配置。覆盖同名活动图只能改显示名、布局或降低预算。"
      : !scope && supports("workflows_manage") ? "切到全局、工作区或项目，可新建或编辑该层的工作流。" : "";
    const help = scope ? "可查看此层的归档、被遮蔽或失效版本。"
      : "同一 ID 依次取项目、工作区、全局中首个已启用的版本。";
    detail.replaceChildren(element("h3", "选择工作流查看详情"), element("p", help, "workflow-muted"));
    return row;
  }

  async function load() {
    if (!panel.open) return;
    const focused = document.activeElement;
    const returnFocus = list.contains(focused) || detail.contains(focused) || focused === next || focused === prev || focused === back;
    const readable = supports("workflows_read");
    const current = reset();
    directory();
    controls();
    refreshButton.disabled = !readable;
    if (!readable) close.focus();
    else if (returnFocus) refreshButton.focus();
    list.replaceChildren();
    list.scrollTop = 0;
    prev.disabled = next.disabled = true;
    after = undefined;
    if (!readable) {
      page.textContent = "目录不可用";
      detail.textContent = supports("workflows_manage") ? "本次连接只能新建，不能读取或修改已有工作流。" : entry.title;
      list.append(element("li", detail.textContent, "workflow-muted"));
      return;
    }
    page.textContent = "正在读取…";
    try {
      const params = target(workspace, scope);
      if (cursors.length) params.after_id = cursors[cursors.length - 1];
      const result = await workflows_list({ params });
      if (!current()) return;
      page.textContent = `第 ${cursors.length + 1} 页 · ${result.workflows.length} 项`;
      list.append(...result.workflows.map(rowItem));
      if (!result.workflows.length) list.append(element("li", "本页没有工作流。", "workflow-muted"));
      if (result.truncated) after = result.next_after_id;
      next.disabled = !result.truncated;
    } catch (error) {
      if (!current()) return;
      page.textContent = `第 ${cursors.length + 1} 页读取失败`;
      const retry = element("button", "重试本页");
      retry.onclick = () => void load();
      const item = element("li");
      item.append(workflowProblem(error), retry);
      list.append(item);
    }
    prev.disabled = !cursors.length;
  }

  function refresh() {
    cursors.length = 0;
    void load();
  }

  function begin() {
    path.textContent = path.title = workspace || "未打开项目";
    scope = workspace && supports("workflows_read") ? undefined : "global";
    scopes.forEach(input => {
      input.disabled = (!workspace && input.value !== "global") || (!supports("workflows_read")
        && (!input.value || !supports("workflows_manage")));
      input.checked = input.value === (scope ?? "");
    });
    refresh();
  }

  function dismiss() {
    reset();
    panel.close();
    list.replaceChildren();
    detail.replaceChildren();
    (entry.disabled ? byId("open-settings") : entry).focus();
  }

  entry.onclick = () => {
    if (entry.disabled || panel.open) return;
    panel.showModal();
    begin();
    (notice.hidden ? panel.querySelector<HTMLInputElement>("input:checked:enabled") ?? close : resume).focus();
  };
  close.onclick = dismiss;
  panel.oncancel = event => {
    event.preventDefault();
    dismiss();
  };
  back.onclick = () => {
    reset();
    (directory() ?? refreshButton).focus();
  };
  scopes.forEach(input => {
    input.onchange = () => {
      scope = (input.value || undefined) as ProfileScope | undefined;
      refresh();
    };
  });
  refreshButton.onclick = refresh;
  prev.onclick = () => {
    cursors.pop();
    void load();
  };
  next.onclick = () => {
    if (!after) return;
    cursors.push(after);
    void load();
  };
  list.onkeydown = event => {
    if (event.isComposing || !(event.target instanceof HTMLButtonElement)) return;
    const row = event.target.parentElement!;
    const to = event.key === "ArrowDown" ? row.nextElementSibling : event.key === "ArrowUp" ? row.previousElementSibling
      : event.key === "Home" ? list.firstElementChild : event.key === "End" ? list.lastElementChild : null;
    if (!to) return;
    event.preventDefault();
    to.querySelector("button")!.focus();
  };

  function update() {
    if (connection === session.connection && workspace === session.workspace) return;
    connection = session.connection;
    workspace = session.workspace;
    controls();
    entry.title = connection.status !== "connected" ? "请先连接本机 Core。"
      : !supports("workflows_read") && !supports("workflows_manage") ? "本次连接不支持工作流目录或管理。" : "工作流模板";
    if (panel.open) begin();
    else management?.update();
  }

  return { update, refresh, get workspace() { return workspace; }, get scope() { return scope; },
    // No saved selection is exposed during management. Even a cancelled edit
    // invalidates a confirmation captured before the editor opened.
    get editGeneration() { return management ? undefined : editGeneration; },
    get selected() { return !management && selected?.current() ? selected : undefined; } };
}
