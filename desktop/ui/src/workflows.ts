import { validMainConnection } from "./protocol-helpers";
import { createStarsDirectory, type RowView } from "./stars-directory";
import { openContextMenu } from "./context-menu";
import type { createWorkflowRuns } from "./workflow-runs";
import { workflowPresets, type WorkflowPreset } from "./workflow-presets";
import { t } from "./i18n";
import { workflow_get, workflows_list } from "./bridge";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type {
  BridgeError, Capability, ConnectionState, Negotiated, ProfileScope, WorkflowGetResult, WorkflowRef, WorkflowSummary,
  WorkflowsListParams,
} from "./types";
import { workflowDetail } from "./workflow-detail";
import { workflowProblem, workflowReport, type WorkflowLocation } from "./workflow-diagnostics";
import { openWorkflowManagement, type WorkflowAction } from "./workflow-management";
import { openWorkflowPresets, type PresetDraft } from "./workflow-preset-library";
import type { PresetUpgrade } from "./workflow-preset-matches";
import { savedPreflight, type createWorkflowStart } from "./workflow-start";
import { ownsResource } from "./workflow-workspace";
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
  direct: ReturnType<typeof createWorkflowStart>["direct"];
  mount(item: WorkflowSelection, actions: HTMLElement, generation: () => number | undefined, dismiss: () => void): void;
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

export function createWorkflows(session: ThreadSession, extra: WorkflowDetailActions, onStarted: () => void,
  runs: ReturnType<typeof createWorkflowRuns>, inspectRun: (id: string) => void,
  desk?: { edit(): void; closed(): void; browse(): void }) {
  const entry = byId<HTMLButtonElement>("manage-workflows");
  const panel = byId("workflows-panel");
  const host = byId("workflow-presets-host");
  const detail = byId("workflow-detail");
  const notice = element("div", "", "line workflow-notice");
  const message = element("p");
  message.setAttribute("role", "status");
  const resume = element("button", t("查看操作", "View action"));
  notice.append(message, resume);
  notice.hidden = true;
  panel.prepend(notice);
  let workspace = "";
  let connection: ConnectionState | undefined;
  let negotiated: Negotiated | undefined;
  let access = "";
  let selected: WorkflowSelection | undefined;
  let epoch = 0;
  let previewEpoch = 0;
  let editGeneration = 0;
  let management: ReturnType<typeof openWorkflowManagement> | undefined;
  let presets: ReturnType<typeof openWorkflowPresets> | undefined;
  const presetDrafts = new Map<string, PresetDraft>();

  function supports(capability: Capability) {
    const live = session.connection;
    return live.status === "connected" && live === connection && live.negotiated === negotiated
      && workspace === session.workspace
      && validMainConnection(live.negotiated) && live.negotiated.capabilities.includes(capability);
  }

  function canManage() {
    return supports("workflows") && session.allows("workflow_save");
  }

  const directory = createStarsDirectory<WorkflowSummary>(session, {
    kind: "workflows", panel, direct: extra.direct, canWrite: canManage, busy: () => !!management || !!presets, switchTo,
    beforeCreate: () => desk?.browse(),
    feedback: desk ? byId("workflows-directory") : panel,
    unfinished: runs.unfinished, loadingRuns: () => runs.loading, inspectRun,
    async page(scope, after) {
      const params = target(workspace, scope);
      if (after) params.after_id = after;
      const page = await workflows_list({ params });
      if (page.truncated !== !!page.next_after_id) throw { code: "protocol_error" };
      return { rows: page.workflows, next: page.next_after_id };
    },
    menu(scope, trigger) {
      const create = (basic: boolean) => switchTo(() => manage("create", trigger, undefined, undefined, scope, basic));
      const disabled = canManage() ? "" : t("需要工作流管理权限", "Workflow management access required");
      return [
        { label: t("空白星链", "Blank chain"), disabled, run: () => create(false) },
        { label: t("基础星链", "Basic chain"), disabled, run: () => create(true) },
        ...presetItems(scope),
      ];
    },
    open(row, button, view) {
      if (management) desk?.edit();
      if (view !== "copy" && management?.reselect(row, view === "source")) return;
      switchTo(() => void inspect(row, button, view));
    },
    run(row) {
      if (row.state !== "active") return;
      reset();
      extra.direct.use({ scope: row.scope, workflow_id: row.workflow_id, revision: row.revision },
        row.scope === "global" ? undefined : workspace, row.display_name);
    },
    changed(row) {
      if (selected?.ref.workflow_id === row.workflow_id && selected.ref.scope === row.scope) clear();
    },
    clear,
  });

  extra.direct.onCopy?.(() => void directory.reload(directory.active));

  function reset() {
    selected = undefined;
    ++previewEpoch;
    const token = ++epoch;
    return () => !panel.hidden && host.hidden && token === epoch && supports("workflows");
  }

  function clear() {
    reset();
    if (!management && !presets) {
      notice.hidden = true;
      resume.hidden = false;
    }
    directory.select();
    detail.hidden = false;
    host.hidden = true;
    emptyDetail();
  }

  // A guarded switch may immediately open another editor or start preparation.
  // Only return to tasks when the old editor actually closed without a successor.
  function closed() {
    const token = epoch;
    if (desk) queueMicrotask(() => {
      if (epoch === token && !management && !presets) desk.closed();
    });
  }

  function emptyDetail() {
    detail.replaceChildren(element("h3", t("选择星链", "Choose a chain")),
      element("p", t("从左侧选择星链准备任务，或点 ＋ 选择预设。", "Choose a chain on the left to prepare a task, or use + to pick a preset."), "workflow-muted"));
  }

  // This is the single boundary for replacing the central view. The active
  // form owns its draft and decides whether a selection can proceed.
  function switchTo(next: () => void) {
    if (directory.busy || panel.hidden) return;
    const original = workspace;
    const owner = connection;
    const proceed = () => {
      if (!panel.hidden && original === workspace && owner === connection && !management && !presets) next();
    };
    if (management || presets) desk?.edit();
    if (management) return management.leave(proceed);
    if (presets) {
      if (!presets.dismiss()) return;
      presets = undefined;
      clear();
      closed();
    }
    proceed();
  }

  function manage(action: WorkflowAction, trigger: HTMLButtonElement, item?: WorkflowSelection,
    upgrade?: PresetUpgrade, layer: ProfileScope = upgrade?.saved.scope ?? item?.ref.scope ?? "global", basic = false) {
    if (panel.hidden || directory.busy || management || presets || connection?.status !== "connected" || !canManage()) return;
    const copy = action === "create" && !!item;
    if ((action !== "create" || copy) && !upgrade && (!item || item !== selected || !item.current() || item.ref.scope !== layer
        || item.saved.scope !== layer || item.saved.workflow.workflow_id !== item.ref.workflow_id || item.saved.revision !== item.ref.revision)) return;
    const saved = upgrade?.saved ?? item?.saved;
    if (saved && extra.direct.writePending(workspace, saved)) {
      message.textContent = t("请先核实星链或关联角色的写入回执。", "Verify the pending chain or role write first.");
      notice.hidden = false;
      resume.hidden = true;
      return;
    }
    notice.hidden = true;
    resume.hidden = false;
    if (action === "create") {
      desk?.edit();
      clear();
    }
    const original = workspace;
    const opened = epoch;
    function authorize() {
      if (panel.hidden || !ownsResource(original, layer, workspace) || connection?.status !== "connected" || !canManage()) return;
      const owner = connection;
      const viewing = workspace;
      const ack = owner.negotiated;
      const instance = ack.instance_id;
      const token = epoch;
      const current = () => !panel.hidden && token === epoch && workspace === viewing && connection === owner
        && owner.negotiated === ack && ack.instance_id === instance && canManage();
      return { ack, current };
    }
    ++previewEpoch;
    ++editGeneration;
    emptyDetail();
    management = openWorkflowManagement({
      panel, session, action, scope: layer, workspace, saved, basic,
      ...(copy && saved && { copy: directory.duplicate(saved.workflow.workflow_id, saved.workflow.display_name) }),
      ...(upgrade && { budget: upgrade.workflow }), authorize,
      summary: () => directory.active,
      run: (ref, name) => extra.direct.use(ref, ref.scope === "global" ? undefined : original, name),
      written(file) {
        // Reload only the sidebar. Reopening its row would discard the live canvas.
        selected = undefined;
        ++editGeneration;
        const { workflow_id, display_name, state } = file.workflow;
        const previous = directory.active;
        const same = previous?.scope === file.scope && previous.workflow_id === workflow_id;
        directory.select({ scope: file.scope, revision: file.revision, workflow_id, display_name, state,
          ...(same && previous.shadowed_by && { shadowed_by: previous.shadowed_by }),
          ...(same && previous.shadows && { shadows: previous.shadows }) });
        void directory.reload();
      },
      pending: (scope, workflow) => extra.direct.writePending(original, { scope, workflow }),
      suspend(text, focus) {
        message.textContent = text;
        notice.hidden = false;
        if (focus) resume.focus();
      },
      finish(reload) {
        selected = undefined;
        management = undefined;
        closed();
        notice.hidden = true;
        if (!panel.hidden && ownsResource(original, layer, workspace)) {
          if (reload) void directory.reload(directory.active);
          else {
            directory.select();
            if (opened === epoch && trigger.isConnected) trigger.focus({ preventScroll: true });
            else directory.search.focus({ preventScroll: true });
          }
        }
      },
    });
  }

  function unavailable(error: unknown) {
    reset();
    const reload = element("button", t("刷新目录", "Refresh catalog"));
    reload.onclick = () => void directory.reload(directory.active);
    detail.replaceChildren(workflowProblem(error), reload);
    detail.scrollTop = 0;
  }

  function preview(item: WorkflowSelection, row: WorkflowSummary, view: ReturnType<typeof workflowDetail>) {
    const { workspace } = item;
    const { hint, actions, output } = view;
    const blocked = row.state === "archived" ? t("已归档的群星系统不能预检。", "Archived workflows cannot run preflight.")
      : row.shadowed_by ? t("此版本已被遮蔽，请在管理中将星链来源切回「当前生效」。",
        "This version is overridden. Select Effective under Manage.")
      : !workspace ? t("请先打开项目，再预检有效版本。", "Open a project before running preflight on the effective version.")
      : !supports("workflows") ? t("本次连接不支持群星系统预检。", "This connection does not support workflow preflight.") : undefined;
    if (blocked !== undefined) {
      hint.textContent = blocked;
      return;
    }
    hint.textContent = t("仅检查当前项目已保存的有效版本，不启动任务。实际准入以运行时为准。",
      "Checks only the saved effective version for this project. No task will start. Core checks eligibility at runtime.");
    const check = element("button", t("刷新预检", "Refresh preflight"), "quiet");
    actions.append(check);
    output.className = "workflow-preview";
    async function refreshPreview() {
      if (!item.current() || check.ariaDisabled === "true") return;
      const token = ++previewEpoch;
      const current = () => token === previewEpoch && item.current() && supports("workflows");
      check.ariaDisabled = "true";
      check.classList.add("sc-busy");
      output.textContent = t("正在核对有效版本…", "Checking the effective version…");
      let verified = false;
      try {
        const saved = await item.effective();
        if (!current() || session.connection.status !== "connected") return;
        verified = true;
        const result = await savedPreflight(session, { ack: session.connection.negotiated, current }, workspace, saved);
        if (current()) output.replaceChildren(workflowReport(result, saved.workflow, item.locate));
      } catch (error) {
        if (!current()) return;
        const code = (error as BridgeError)?.code;
        if (code === "workflow_conflict" || code === "not_found" || code === "protocol_error") return unavailable(error);
        output.replaceChildren(workflowProblem(error, verified ? view.diagnostic : undefined));
      } finally {
        check.classList.remove("sc-busy");
        check.ariaDisabled = "false";
      }
    }
    check.onclick = refreshPreview;
    if (!item.saved.diagnostic) void refreshPreview();
  }

  async function inspect(row: WorkflowSummary, button: HTMLButtonElement, mode: RowView) {
    if (!supports("workflows")) return;
    desk?.edit();
    const current = reset();
    const ref = { scope: row.scope, workflow_id: row.workflow_id, revision: row.revision };
    directory.select(row);
    detail.replaceChildren(element("p", t("正在读取星链…", "Loading chain…"), "workflow-muted sc-busy"));
    detail.scrollTop = 0;
    try {
      const saved = await read(workspace, row.scope, ref);
      if (!current()) return;
      if (saved.workflow.state !== row.state) throw { code: "workflow_conflict" };
      const effective = async () => {
        if (!current() || !workspace) throw { code: "workflow_conflict" };
        const generation = editGeneration;
        const result = await read(workspace, undefined, ref);
        if (!current() || generation !== editGeneration) throw { code: "workflow_conflict" };
        return result;
      };
      const locked = extra.direct.writePending(workspace, saved);
      const editable = row.state === "active" && canManage() && !locked;
      // Construct the long declaration only on explicit request or for a read-only row.
      const view = editable && mode !== "source" ? undefined : workflowDetail(saved, row);
      const item: WorkflowSelection = { workspace, scope: row.scope, ref, saved, current, effective,
        locate: target => current() && !!view && view.locate(target) };
      selected = item;
      if (mode === "copy" && editable) return manage("create", button, item);
      if (!view) return manage("save", button, item);

      const technical = element("details", "", "workflow-group");
      view.metadata.before(technical);
      technical.append(element("summary", t("来源和版本", "Source and revision")), view.metadata);
      technical.open = mode === "source";
      preview(item, row, view);
      if (editable) {
        const edit = element("button", t("编辑", "Edit"));
        edit.onclick = () => manage("save", edit, item);
        view.actions.append(edit);
      } else {
        const reason = row.state === "archived" ? t("已归档 · 只读，恢复后可编辑。", "Archived · Read-only until restored.")
          : locked ? t("只读 · 请先核实星链或关联角色的写入回执。", "Read-only · Verify the pending chain or role write first.")
          : t("只读 · 当前连接没有工作流管理权限。", "Read-only · Workflow management access required.");
        view.body.prepend(element("p", reason, "workflow-impact"));
        if (row.state === "archived" && canManage() && !locked) {
          const restore = element("button", t("恢复", "Restore"));
          restore.onclick = () => { if (current()) directory.restore(row); };
          view.actions.append(restore);
        }
      }
      if (row.state === "active" && !row.shadowed_by && !saved.diagnostic) {
        extra.mount(item, view.actions, () => current() && !management && !directory.busy ? editGeneration : undefined, onStarted);
      }
      detail.replaceChildren(view.body);
      if (mode === "source") technical.querySelector("summary")!.focus();
    } catch (error) {
      if (current()) unavailable(error);
    }
  }

  function presetItems(scope: ProfileScope) {
    return workflowPresets.map((template, i) => ({ label: template.name, separator: i === 0,
      run: () => switchTo(() => showPreset(template, scope)) }));
  }
  byId("tasks-list").addEventListener("click", event => {
    const trigger = (event.target as Element).closest<HTMLButtonElement>(".start-from-preset");
    if (!trigger || event.detail > 1) return;
    const { generation, connection } = session;
    const scope = directory.scope ?? "global";
    openContextMenu(trigger, {
      items: presetItems(scope),
      current: () => !runs.loading && !directory.busy && supports("workflows") && session.generation === generation
        && session.connection === connection && (directory.scope ?? "global") === scope,
    });
  });

  function showPreset(template: WorkflowPreset, scope: ProfileScope) {
    desk?.edit();
    reset();
    ++editGeneration;
    directory.select();
    notice.hidden = true;
    resume.hidden = false;
    detail.replaceChildren();
    detail.hidden = true;
    host.hidden = false;
    host.scrollTop = 0;
    const finish = (reload: boolean, upgrade?: PresetUpgrade) => {
      presets = undefined;
      notice.hidden = true;
      clear();
      if (reload) void directory.reload();
      if (upgrade) manage("save", directory.create, undefined, upgrade);
      else { directory.create.focus(); closed(); }
    };
    const instance = openWorkflowPresets(host, session, () => switchTo(() => {}), finish,
      extra, () => { finish(true); onStarted(); }, template, { scope, drafts: presetDrafts, written: () => void directory.reload() });
    presets = instance;
  }

  resume.onclick = () => management?.resume();

  function open(focus = true) {
    panel.hidden = false;
    clear();
    directory.reset();
    if (focus) directory.search.focus();
  }

  function update() {
    const ack = session.connection.status === "connected" ? session.connection.negotiated : undefined;
    const rights = ack ? [ack.instance_id, ack.major, ack.minor, ack.mode, ...ack.capabilities].join(" ") : "";
    if (connection === session.connection && workspace === session.workspace && negotiated === ack && access === rights) return;
    connection = session.connection;
    negotiated = ack;
    access = rights;
    workspace = session.workspace;
    entry.disabled = !desk && !management && !presets && !supports("workflows");
    entry.title = connection.status !== "connected" ? t("请先连接本机 Core。", "Connect to the local Core first.")
      : !supports("workflows") ? t("本次连接不支持工作流目录或管理。", "This connection cannot browse or manage workflows.") : t("星链", "Chains");
    if (panel.hidden) return;
    reset();
    directory.reset();
    management?.update();
    if (presets) presets.update();
    else clear();
  }

  function refresh() {
    // Re-entering the catalog retires the previous launch view even if
    // the selected Agent project and connection stayed the same.
    presets?.update();
    management?.refresh();
    if (!directory.busy) void directory.reload(management || presets ? undefined : directory.active);
  }

  return { open, update, refresh, filter: directory.filter, switchTo,
    leaveView() { if (!management && !presets) reset(); },
    get hasEditor() { return !!management || !!presets; },
    get editGeneration() { return management || presets ? undefined : editGeneration; },
    get selected() { return !management && selected?.current() ? selected : undefined; } };
}
