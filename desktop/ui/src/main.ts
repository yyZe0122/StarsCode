import { syncRewind } from "./rewind";
import { t, locale, localizePage } from "./i18n";
import { effortLabel } from "./effort";
import { failureSlot } from "./failure";
import { showAgent, statusNames } from "./agent-mark";
import { createCommandPalette } from "./command-palette";
import { installMenuMotion } from "./menu-motion";
import { installSettingsMotion } from "./settings-motion";
import { closeContextMenu, contextMenuInside, installDesktopMenus } from "./context-menu";
import { iconButton, iconReason, installIconHints, starIcon } from "./star-icons";
import { createNavigation, projectName, shortId } from "./navigation";
import { RootOutput } from "./output";
import { MediaViewer } from "./media-view";
import { ThreadSession, workspacePathKey } from "./session";
import { createDesktopNotifications } from "./desktop-notifications";
import { createDesktopUpdate } from "./desktop-update";
import type { UpdateBlocker, UpdateTarget } from "./update-target";
import { sharedUpdateBlockers } from "./shared-context";
import { metadataRefreshReceipts } from "./inspection-updates";
import { createSessionActions, type OpenTreeOptions } from "./session-actions";
import { createTaskCancel } from "./task-cancel";
import { createTaskHistory } from "./task-history";
import { renderTree } from "./tree";
import { permissionSummary } from "./turn";
import type { BridgeError, Capability, ConnectionState, RootView, TreeEvent } from "./types";
import { createWorkflowControls } from "./workflow-controls";
import { createWorkflowProgress } from "./workflow-progress";
import { createWorkspaceStatus } from "./workspace-status";
import { createWorkspacePicker } from "./workspace-picker";

// The desktop packager accepts one entry bundle. All controllers are needed at startup.
import { createComposer } from "./composer";
import { connectProviders } from "./provider-refresh";
import { createControlCenter } from "./control-center";
import { createWorkbench } from "./workbench";
import { createInspector } from "./inspector";
import { createTaskNotebook } from "./task-notebook";
import { createWorkflowStart } from "./workflow-start";
import { createInteractions } from "./interactions";

localizePage();
installDesktopMenus();
installMenuMotion();
installIconHints();
document.querySelectorAll<HTMLButtonElement>('button[popovertargetaction="hide"]').forEach(button => {
  iconButton(button, "close", t("关闭", "Close"));
});

const labels: Record<ConnectionState["status"], string> = {
  connecting: t("正在连接", "Connecting"),
  connected: t("已连接", "Connected"),
  disconnected: t("未连接", "Disconnected"),
  closed: t("连接已关闭", "Connection closed"),
};

const names: Record<Capability, string> = {
  core: t("会话、任务、历史与工作区", "Sessions, tasks, history and workspaces"),
  media: t("媒体上传、读取、生成与导出", "Media upload, reading, generation and export"),
  workflows: t("工作流与人工审核", "Workflows and human review"),
  profiles: t("角色、模型、配置与用量", "Profiles, models, configuration and usage"),
  inspection: t("Git、提供方、官方程序与 MCP 检查", "Git, provider, official CLI and MCP inspection"),
  diagnostics: t("独立诊断日志", "Dedicated diagnostic logs"),
};

function element<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

function message(id: string, text: string) {
  const target = element(id);
  if (target.textContent !== text) target.textContent = text;
  target.hidden = !text;
}

const lastTrees = new Map<string, string>();
const navigation = element("navigation");
const rail = element("navigation-rail");
const session = new ThreadSession(render, (tree) => {
  notifications.forget(tree);
  for (const [path, id] of lastTrees) if (id === tree) lastTrees.delete(path);
  composer.forgetTree(tree);
  starts.forgetTree(tree);
  interactions.forgetTree(tree);
  workbench.removed();
}, (tree) => {
  notifications.forget(tree);
  for (const [path, id] of lastTrees) if (id === tree) lastTrees.delete(path);
  composer.archiveTree(tree);
  if (session.isWorkflow(tree)) workflowFinished(tree);
});
const notifications = createDesktopNotifications(session);
session.notifications = notifications;
const updateSessionActions = createSessionActions(session, openTree);
const updateLists = createNavigation(session, switchProject, path => {
  if (openWorkspace(path, true)) newThread.click();
}, openTree, updateSessionActions.bindRow, trigger => {
  if (!inspector.available()) workbench.agent();
  inspector.openChanges(trigger, session.workspace, true);
});
const taskHistory = createTaskHistory(session);
const updateTaskCancel = createTaskCancel(session);
const media = new MediaViewer(session);
const starts = createWorkflowStart(session, inspectRun);
const composer = createComposer(session, starts.records, media.records);
updateSessionActions.addSharedContext(composer.sharedContext);
const inspector = createInspector(session, taskHistory.leave, composer.insertQuote);
const updateNotebook = createTaskNotebook(session, inspector);
const output = new RootOutput(session, media, composer, inspector);
const interactions = createInteractions(session, media, inspector);
const workflowControls = createWorkflowControls(session);
function workflowFinished(tree: string) {
  interactions.workflowFinished(tree);
  workflowControls.workflowFinished(tree);
  updateNotebook.workflowFinished(tree);
}
const workspaceStatus = createWorkspaceStatus(session, inspector, () => workbench.quotas());
const workspace = element<HTMLInputElement>("workspace");
const workspaceForm = element<HTMLFormElement>("workspace-form");
const openPath = element<HTMLButtonElement>("open-path");
const projectButton = element<HTMLButtonElement>("project");
const picker = element<HTMLButtonElement>("workspace-picker");
const emptyPicker = element<HTMLButtonElement>("empty-picker");
const pickerError = element("workspace-picker-error");
const pickWorkspace = createWorkspacePicker(session, workspace, openWorkspace, () => {
  setNavigation(true);
  editPath(true);
  pickerError.hidden = false;
});
// Only the Agent view publishes a return location. Stars may visit several
// workspaces or show a new task without changing this draft's owner.
const agent = {
  workspace: "", tree: "",
  restore() {
    workspace.value = this.workspace;
    session.restoreAgent(this.workspace, this.tree);
  },
};
const workbench = createWorkbench(session, composer.watchProfile, starts, inspectRun, pickWorkspace, agent => {
  closeContextMenu();
  inspector.update();
  updateNotebook();
  if (!agent) composer.leaveView();
  updateLists.render(!element("stars-navigation").hidden);
}, workspaceStatus.snapshot, agent, updateSessionActions, () => progress.update(), workflowFinished, switchProject);
const updateControlCenter = createControlCenter(session, composer, workbench.manageProfiles, pickWorkspace, {
  dock: inspector.dock, setDock: inspector.setDock, setNavigation: open => setNavigation(open, false),
});
installSettingsMotion();
const newThread = element<HTMLButtonElement>("new-thread");
const retry = element<HTMLButtonElement>("retry");
const empty = element("empty");
const emptyAction = element<HTMLButtonElement>("empty-action");
const narrow = matchMedia("(max-width: 42rem)");
const progress = createWorkflowProgress(session, workflowControls, interactions, workbench.follow, inspector,
  workbench.reference, starts.direct.use, workbench.summary, view => {
    output.workflowTasks(view);
    updateNotebook.progress(view, () => progress.refresh());
  });
function updateBlockers() {
  const blocks: UpdateBlocker[] = [...starts.updateBlockers(), ...workflowControls.updateBlockers(), ...notifications.updateBlockers(),
    ...interactions.updateBlockers(), ...updateSessionActions.updateBlockers(), ...updateTaskCancel.updateBlockers(),
    ...media.updateBlockers(), ...sharedUpdateBlockers(), ...updateNotebook.updateBlockers()];
  if (metadataRefreshReceipts.childElementCount) blocks.push({ location: t("设置", "Settings"),
    target: { kind: "providers", row: () => metadataRefreshReceipts },
    reason: t("请核实公共模型目录刷新结果。", "Verify the public model catalog refresh.") });
  return blocks;
}

// Composer keys fold case. Use the same original path for both the
// conversation title and the eventual navigation request.
function updateWorkspace(path: string) {
  const key = workspacePathKey(path);
  return [session.workspace, ...Array.from(session.projects?.items.values() ?? [], p => p.workspace)]
    .find(p => workspacePathKey(p) === key) ?? path;
}

function locateUpdateTarget(target: UpdateTarget) {
  if (session.connection.status !== "connected") return false;
  if ("mode" in target && target.mode !== session.connection.negotiated.mode) return false;
  if (target.kind === "drafts") return updateControlCenter.locateDraft(target.key);
  const row = "row" in target && target.row?.();
  if (row && !row.isConnected) return false;
  let path = "workspace" in target ? target.workspace : undefined;
  if (path && (target.kind === "conversation" || target.kind === "archive")) path = updateWorkspace(path);
  if (target.kind === "providers" || target.kind === "archive") {
    if (target.kind === "providers" && !metadataRefreshReceipts.childElementCount) return false;
    if (path && path !== session.workspace && !openWorkspace(path, true)) return false;
    const button = element<HTMLButtonElement>(target.kind === "archive" ? "settings-archived" : "settings-manage");
    updateControlCenter.show(button);
    if (!button.hasAttribute("aria-current")) return false;
  } else {
    const { tree } = target;
    if (path) {
      if (!session.canManage(path)) return false;
      if (tree) {
        if (session.isRemoved(tree) || session.isArchived(tree) || session.deletingTree(tree)) return false;
        if (target.kind === "progress" || session.isWorkflow(tree)) {
          if (!session.supports("workflows")) return false;
          inspectRun(tree, path);
          if (target.kind !== "receipts") progress.reveal();
        } else {
          workbench.show("agent", true);
          if (path !== session.workspace || tree !== session.selectedTree) openTree(tree, { workspace: path });
          else focusDraft();
        }
        if (session.workspace !== path || session.selectedTree !== tree) return false;
      } else {
        if (path !== session.workspace && !openWorkspace(path, true)) return false;
        if (target.kind === "conversation") newConversation(path);
      }
    }
    if (target.kind === "receipts") {
      if (row && row.hidden) return false;
      activityPanel.showPopover();
    }
  }
  if (row) {
    if (row.tabIndex < 0) row.tabIndex = -1;
    row.focus();
  }
  return true;
}

const syncDesktopUpdate = createDesktopUpdate(session, () => {
  const state = composer.updateCheckpoint();
  // Label saved conversations from the loaded list. Navigation still uses
  // the original workspace and complete tree ID, even for duplicate titles.
  for (const block of state.blockers) {
    const { target } = block;
    if (target?.kind !== "conversation" || target.mode || !target.tree) continue;
    const row = session.sessionsFor(updateWorkspace(target.workspace))?.items.get(target.tree);
    if (row && "title" in row && row.title) block.location = [row.workspace, row.title, shortId(target.tree)].join(" · ");
  }
  state.blockers.push(...updateBlockers());
  return state;
}, {
  idle: () => !session.loading && composer.updateIdle() && !updateBlockers().length,
  toWorkbench: updateControlCenter.toWorkbench,
  locate: locateUpdateTarget,
});
const draft = element<HTMLTextAreaElement>("draft");
let connection: ConnectionState | undefined;
let previous: RootView | null = null;
let caughtUp = false;
let previousAgent = session.currentAgent;
let panelGeneration = session.generation;

const activityPanel = element("activity-panel");
const connectionFailure = failureSlot("reconnect");
element("problem").after(connectionFailure.host);
const activityTrigger = element<HTMLButtonElement>("activity-trigger");
activityTrigger.append(starIcon("bell"));
const updatePalette = createCommandPalette(session, workbench, updateControlCenter, composer, output, workspaceStatus, {
  openWorkspace: switchProject, openTree, newConversation, focusDraft,
  overview: inspector.showOverview,
  tasks: () => inspector.showTree(element("command-trigger")),
  turn: () => inspector.showTurn(element("command-trigger")),
  failed: () => inspector.showFailure(element("command-trigger")),
  changes: () => inspector.openChanges(element("command-trigger")),
  progress, pendingTarget: interactions.pendingTarget,
  focusLost() { inspector.hide(false); updateSessionActions.focusLost(); },
  openProject(event) { void pickWorkspace(event); },
  enterProjectPath() { setNavigation(true); editPath(true); },
  currentProject() { setNavigation(true); updateLists.expand(true); },
});
const main = document.querySelector("main")!;
const allClear = activityPanel.querySelector<HTMLElement>(".all-clear")!;

// Receipts and bridge errors can arrive independently of a tree render.
function updateActivity() {
  const agent = main.dataset.panel !== "usage";
  const problem = activityPanel.querySelector("#problem:not([hidden]), #notification-problem:not([hidden]), #update-problem:not([hidden])");
  const receipt = activityPanel.querySelector(".operation-receipt, .project-records button:not([hidden])")
    || agent && activityPanel.querySelector(".session-receipt:not([hidden]), #interaction-receipts > :not([hidden])");
  const notice = agent && activityPanel.querySelector("#notice:not([hidden]), #history-status:not(:empty)");
  const label = problem ? t("告警", "Alerts") : receipt ? t("回执", "Receipts")
    : notice ? t("提示", "Notices") : t("动态", "Updates");
  activityTrigger.title = t("通知与回执 · ", "Notifications and receipts · ") + label;
  activityTrigger.setAttribute("aria-label", activityTrigger.title);
  const populated = !!(problem || receipt || notice);
  activityTrigger.classList.toggle("info-dot", populated);
  activityTrigger.classList.toggle("alert-dot", !!problem);
  if (allClear.hidden !== populated) allClear.hidden = populated;
}
const activityObserver = new MutationObserver(updateActivity);
activityObserver.observe(activityPanel, { subtree: true, childList: true, attributeFilter: ["hidden"] });
activityObserver.observe(main, { attributeFilter: ["data-panel"] });
updateActivity();

function setNavigation(open: boolean, remember = true) {
  const expand = element("expand");
  const wasOpen = !navigation.hidden;
  if (open !== wasOpen) {
    const from = open ? rail : navigation;
    if (contextMenuInside(from)) closeContextMenu();
    if (!open && workspaceForm.matches(":popover-open")) workspaceForm.hidePopover();
    const focused = document.activeElement;
    const lost = focused instanceof HTMLElement && from.contains(focused);
    // Keep one copy of the controls and their live state in both layouts.
    const panels = element("panel-switch"), tools = element("nav-tools");
    navigation.hidden = !open;
    rail.hidden = expand.hidden = open;
    if (open) {
      element("panel-nav").prepend(panels);
      navigation.append(tools);
    } else rail.append(panels, tools);
    for (const button of [element("open-agent"), element("open-workflows")]) {
      button.title = open ? "" : button.querySelector("span")!.textContent!;
    }
    if (lost) (panels.contains(focused) || tools.contains(focused) ? focused : open ? element("collapse") : expand)
      .focus({ preventScroll: true });
  }
  if (remember) updateControlCenter.preferences?.navigation(open);
}

function collapseNavigation() {
  setNavigation(false);
  element("expand").focus();
}

function editPath(edit: boolean) {
  pickerError.hidden = true;
  if (edit) {
    if (!workspaceForm.matches(":popover-open")) workspaceForm.showPopover();
    workspace.focus();
  } else if (workspaceForm.matches(":popover-open")) workspaceForm.hidePopover();
}

function focusDraft() {
  if (narrow.matches) setNavigation(false);
  if (workbench.workflow) {
    if (!element("catalog").hidden) return workbench.focus();
    if (session.selectedTree) element("runs-title").focus();
    else if (!element("workflow-overview").hidden) element("tasks-heading").focus();
    else element("workflow-launch").querySelector<HTMLElement>("textarea, select")?.focus();
  } else draft.focus();
}

function openWorkspace(path: string, deferFocus = false, tree = "") {
  if (session.connection.status !== "connected") return;
  const before = session.generation;
  workspace.value = path;
  // Resolve the destination before rendering. An intermediate empty thread
  // would consume the project default and then invalidate its async check.
  const last = !deferFocus && !tree && !workbench.workflow && lastTrees.get(workspacePathKey(path));
  session.openWorkspace(path, last && !session.isRemoved(last) ? last : tree);
  if (session.generation === before) {
    setNavigation(true);
    editPath(true);
    return;
  }
  editPath(false);
  if (!deferFocus) {
    if (workbench.workflow) workbench.show("workflow");
    focusDraft();
  }
  return true;
}

function switchProject(path: string) {
  openWorkspace(path);
}

let explicitTree = "";
function openTree(id: string, { workspace: path = session.workspace, preserveSidebar = false }: OpenTreeOptions = {}) {
  if (session.isRemoved(id) || session.connection.status !== "connected") return;
  if (session.isWorkflow(id)) return inspectRun(id, path);
  explicitTree = id;
  if (session.sessionsFor(path)?.items.has(id) || path !== session.workspace) workbench.show("agent", true);
  const before = session.generation;
  if (path !== session.workspace) openWorkspace(path, true, id);
  else void session.openTree(id);
  if (session.generation !== before && !preserveSidebar) focusDraft();
}

function inspectRun(id: string, path = session.workspace) {
  if (session.isRemoved(id) || session.connection.status !== "connected") return;
  session.markWorkflowTree(id);
  workbench.show("workflow", true);
  if (narrow.matches) setNavigation(false);
  if (path !== session.workspace) openWorkspace(path, true, id);
  else if (session.selectedTree !== id || (!session.loading && !session.root)) void session.openTree(id);
  if (session.selectedTree === id) element("runs-title").focus({ preventScroll: true });
}

const connectionHints = new Map([
  ["not_running", t("请先启动本机 Core，再重新连接。", "Start the local Core, then reconnect.")],
  ["startup_failed", t("本机 Core 启动失败，请查看下方错误详情。",
    "Couldn’t start the local Core. See the error details below.")],
  ["invalid_config_directory", t("请核对本机配置目录和访问权限。", "Check the local configuration directory and permissions.")],
  ["invalid_config", t("请核对本机配置文件和访问权限。", "Check the local configuration file and permissions.")],
  ["identity_mismatch", t("无法核实本机 Core 身份。", "Couldn’t verify the local Core’s identity.")],
  ["unsupported_command", t("本机 Core 不支持桌面端所需的协议或能力。",
    "The local Core lacks a protocol version or capability required by the desktop app.")],
  ["protocol_error", t("本机 Core 的响应未通过校验。", "The local Core’s response failed validation.")],
  ["transport_error", t("与本机 Core 的通信中断。", "Communication with the local Core was interrupted.")],
  ["core_closing", t("本机 Core 正在关闭。", "The local Core is shutting down.")],
  ["closed", t("连接已关闭。", "Connection closed.")],
]);

function describeError({ code, detail, supported_major, request_id, failure }: BridgeError) {
  const hint = supported_major === undefined
    ? connectionHints.get(code) ?? t("无法连接本机 Core。", "Can’t connect to the local Core.")
    : locale === "zh-CN" ? `Core 支持的 IPC 主版本为 ${supported_major}。` : `Core supports IPC major version ${supported_major}.`;
  return [hint, code, failure ? undefined : detail, request_id].filter(Boolean).join("\n");
}

function renderConnection(state: ConnectionState) {
  pickerError.hidden = true;
  projectButton.disabled = picker.disabled = emptyPicker.disabled = openPath.disabled = state.status !== "connected";
  const reason = projectButton.disabled ? labels[state.status] : "";
  iconReason(projectButton, reason);
  iconReason(openPath, reason);
  const status = element("status");
  status.dataset.state = state.status;
  status.textContent = labels[state.status];
  element("connection").title = [labels[state.status], state.status === "connected" && shortId(state.negotiated.instance_id),
    t("本机 Core 握手详情", "Local Core handshake details")].filter(Boolean).join(" · ");
  element("connection").setAttribute("aria-label", element("connection").title);
  element<HTMLButtonElement>("connection").disabled = state.status !== "connected";
  retry.hidden = state.status !== "disconnected";
  element("connection").hidden = !retry.hidden;
  const error = state.status === "disconnected" && state.error;
  connectionFailure.show(error ? error.failure : undefined);
  message("problem", error ? describeError(error) : state.status === "disconnected" ? t("已断开与本机 Core 的连接。", "Disconnected from the local Core.") : "");
  if (state.status !== "connected") {
    const details = element("details");
    if (details.matches(":popover-open")) details.hidePopover();
    return;
  }
  const ack = state.negotiated;
  element("version").textContent = `${ack.major}.${ack.minor}`;
  element("instance").textContent = ack.instance_id;
  element("capabilities").replaceChildren(...ack.capabilities.map((name) => {
    const item = document.createElement("li");
    const code = document.createElement("code");
    code.textContent = name;
    item.append(names[name], code);
    return item;
  }));
}

function renderNavigation() {
  const { connection, workspace, selectedTree } = session;
  if (selectedTree && (session.root || session.workflowTree || session.sessions?.items.has(selectedTree))) {
    if (workbench.workflow !== session.workflowTree || explicitTree === selectedTree && element("open-usage").hasAttribute("aria-current")) {
      workbench.show(session.workflowTree ? "workflow" : "agent", true);
    }
    explicitTree = "";
    if (!session.workflowTree && !session.root?.archived_at && !session.isArchived(selectedTree) && !session.isRemoved(selectedTree)) {
      lastTrees.set(workspacePathKey(workspace), selectedTree);
    }
  }
  if (!workbench.workflow && !session.workflowTree && (!selectedTree || session.root || session.sessions?.items.has(selectedTree))) {
    agent.workspace = workspace;
    agent.tree = selectedTree;
  }
  if (selectedTree !== explicitTree) explicitTree = "";
  const ready = connection.status === "connected" && !!workspace;
  const project = session.workspaceProject;
  const name = [projectName(project?.project_root ?? workspace), project?.branch].filter(Boolean).join(" · ");
  const entry = session.sessions?.items.get(selectedTree);
  const title = !selectedTree ? t("新对话", "New conversation") : entry && "title" in entry ? entry.title : shortId(selectedTree);
  element("title").textContent = workspace ? `${title} / ${name}` : t("工作区", "Workspace");
  element("title").title = workspace ? title : "";
  newThread.disabled = !ready || session.worktreeCleaned;
  updateLists.render(!element("stars-navigation").hidden);
}

function showOpenAction() {
  emptyAction.textContent = workspace.value.trim() && session.connection.status === "connected" ? t("打开输入的路径", "Open the entered path") : t("手动输入路径", "Enter path manually");
}

function renderEmpty() {
  const title = element("empty-title");
  const hint = element("empty-hint");
  const { selectedTree, loading } = session;
  title.classList.toggle("sc-busy", !!selectedTree && loading && session.connection.status === "connected");
  hint.removeAttribute("title");
  emptyPicker.hidden = !!session.workspace;
  emptyAction.classList.toggle("quiet", !session.workspace);
  emptyAction.hidden = selectedTree ? loading || session.isRemoved(selectedTree) : !!session.workspace;
  emptyAction.disabled = !!session.workspace && session.connection.status !== "connected";
  if (selectedTree) {
    title.textContent = loading ? t("正在打开会话…", "Opening conversation…") : t("暂时无法读取会话", "Can’t read this conversation right now");
    hint.textContent = !loading && session.notice ? session.notice : selectedTree;
    emptyAction.textContent = t("重新打开会话", "Reopen conversation");
    emptyAction.onclick = () => openTree(selectedTree);
  } else if (session.workspace) {
    title.textContent = t("我们来做些什么？", "What would you like to do?");
    const project = session.workspaceProject;
    if (session.worktreeCleaned) title.textContent = t("工作树已清理", "Worktree cleaned up");
    hint.textContent = [projectName(project?.project_root ?? session.workspace), project?.branch].filter(Boolean).join(" · ");
    hint.title = session.workspace;
  } else {
    title.textContent = t("从哪个项目开始？", "Which project would you like to open?");
    hint.textContent = t("选择项目文件夹，开始新对话或继续上次的工作。",
      "Select a project folder to start a conversation or pick up where you left off.");
    showOpenAction();
    emptyAction.onclick = () => {
      setNavigation(true);
      editPath(true);
      if (workspace.value.trim() && session.connection.status === "connected") workspaceForm.requestSubmit();
    };
  }
}

function renderThread(root: RootView) {
  if (previous?.run_id !== root.run_id || previous.tree_id !== root.tree_id) {
    element("current-run").textContent = shortId(root.run_id);
    element("tree-id").textContent = root.tree_id;
    element("run-id").textContent = root.run_id;
  }
  message("stream", session.connection.status !== "connected" ? t("跟随已暂停", "Live updates paused")
    : session.caughtUp ? t("实时跟随任务状态", "Following task status") : session.loading || session.subscribed ? t("正在同步…", "Syncing…") : t("未订阅", "Not subscribed"));
  const state = element("run-state");
  const latest = session.currentState;
  state.classList.toggle("live", session.caughtUp && latest === "running");
  const label = (session.caughtUp ? "" : t("上次 · ", "Last · ")) + statusNames[latest];
  if (state.textContent !== label) {
    state.dataset.state = latest;
    state.textContent = state.title = label;
  }
  showAgent(element("active-agent"), session.currentAgent);
  if (root.selection !== previous?.selection || root.effort !== previous?.effort || root.effort_locked !== previous?.effort_locked) {
    const selection = root.selection;
    element("model").textContent = selection.model;
    const active = element("active-model");
    const strength = root.effort ? " · " + effortLabel(selection.driver, root.effort) : "";
    active.textContent = selection.model + strength;
    active.title = (locale === "zh-CN"
      ? `当前 · ${selection.driver} · ${selection.model}${strength} · 职责 ${selection.role}`
      : `Current · ${selection.driver} · ${selection.model}${strength} · Role ${selection.role}`) + (root.effort_locked ? t(" · 强度已锁定", " · Effort locked") : "");
    const rules = permissionSummary(selection.permission_rules);
    const limited = selection.permission_tier !== "full" || selection.permission_rules.restricted || selection.effective_permission !== 15;
    element("effective-mode").hidden = !limited;
    element("effective-mode").textContent = selection.effective_mode === "plan" ? t("只读", "Read only") : t("受限", "Restricted");
    element("effective-mode").title = rules;
    element("selection").textContent =
      (locale === "zh-CN"
        ? `后端 ${selection.driver} · ${rules} · 职责 ${selection.role}`
        : `Backend ${selection.driver} · ${rules} · Role ${selection.role}`);
    element("provider").textContent = selection.provider;
    element("mode").textContent = selection.requested_mode;
    element("permission").textContent = String(selection.effective_permission);
    element("backend").textContent = selection.backend_ref ?? t("无", "None");
  }
  renderTree(root, previous, session.admission, session.currentAgent);
}

function render(event?: TreeEvent) {
  syncRewind();
  updateNotebook();
  const { root } = session;
  if (panelGeneration !== session.generation) output.rememberPosition();
  if (panelGeneration !== session.generation || connection !== session.connection) {
    closeContextMenu();
    panelGeneration = session.generation;
    main.querySelectorAll<HTMLElement>(".status-panel:popover-open").forEach(panel => panel.hidePopover());
  }
  const live = !!event && caughtUp && session.caughtUp;
  caughtUp = session.caughtUp;
  // A calibration can update the tree or expire a form even on a delta.
  // Only skip unchanged controls after checking the applied projection.
  if (live && event?.type === "driver.event" && !event.candidate && root?.state === "running"
      && !session.workflowTree && root.run_id === previous?.run_id && root.tree_state === previous.tree_state
      && root.pending === previous.pending && root.effort === previous.effort && root.effort_locked === previous.effort_locked
      && session.currentAgent === previousAgent) {
    const { type } = (event.payload as { event: { type: string } }).event;
    if (type === "delta" || type === "thinking" || type === "message_preview" || type === "tool_progress") {
      output.render(event, true);
      composer.followOutput();
      previous = root;
      return;
    }
  }
  notifications.sync(live);
  if (event) updateLists.syncSelected();
  if (!event) {
    if (connection !== session.connection) {
      connection = session.connection;
      connectProviders(connection.status === "connected" ? connection.negotiated : undefined);
      renderConnection(connection);
      syncDesktopUpdate();
    }
    renderNavigation();
    starts.update();
    updateControlCenter();
    message("notice", session.notice);
    element("run-state").hidden = element("context").hidden = !root;
    if (!root && previous) element<HTMLDetailsElement>("binding").open = false;
    const selected = !!session.selectedTree;
    empty.hidden = !!root;
    element("thread").hidden = !selected;
    if (!root) {
      if (selected && empty.parentElement !== element("output-scroll")) element("transcript").before(empty);
      if (!selected && empty.parentElement !== element("compose-stage")) element("compose-stage").prepend(empty);
      renderEmpty();
    }
  }
  inspector.update();
  if (root) renderThread(root);
  else if (previous) renderTree(null, previous);
  taskHistory.update();
  updateTaskCancel();
  updateSessionActions();
  output.render(event, live);
  composer.update(event);
  interactions.update();
  progress.update();
  workbench.update(event?.type === "run.finished", event?.type);
  updatePalette();
  workspaceStatus.update(event?.type === "run.finished");
  media.update();
  previous = root;
  previousAgent = session.currentAgent;
}

// Native dialogs restore their opener unless it expired or belonged to a
// popover which was closed by showModal().
document.addEventListener("close", event => {
  if (!(event.target instanceof HTMLDialogElement) || document.activeElement !== document.body) return;
  const parent = document.querySelector<HTMLDialogElement>("dialog:modal");
  (parent ?? activityTrigger).focus({ preventScroll: true });
}, true);

// A held key must not accept a confirmation that just replaced its trigger.
document.addEventListener("keydown", event => {
  if (event.key === "Escape" && (event.repeat || event.isComposing || event.keyCode === 229)) event.preventDefault();
  if (event.repeat && event.key === "Enter" && event.target instanceof HTMLButtonElement) event.preventDefault();
}, true);
document.addEventListener("click", event => {
  // A quick second tap can close a readout. Keep protecting action buttons
  // that might have moved under the pointer after the first tap.
  if (event.detail > 1 && (event.target as Element).closest(":is(#pending-view, #turn-tools, .send-group, .steer-strip, #drawer, dialog, .status-panel) button:not([data-reading-toggle])")) {
    event.preventDefault();
    event.stopPropagation();
  }
}, true);

projectButton.onclick = picker.onclick = emptyPicker.onclick = pickWorkspace;
workspaceForm.onsubmit = (event) => {
  event.preventDefault();
  openWorkspace(workspace.value.trim());
};
workspace.oninput = () => {
  pickerError.hidden = true;
  if (!session.workspace) showOpenAction();
};
workspaceForm.onbeforetoggle = event => {
  if (event.newState === "open") pickerError.hidden = true;
};
element("expand").onclick = () => {
  setNavigation(true);
  workbench.focus();
};
element("collapse").onclick = collapseNavigation;
navigation.onkeydown = (event) => {
  if (event.key !== "Escape" || event.defaultPrevented || event.isComposing || event.keyCode === 229
    || (event.target as Element).closest("dialog, :popover-open")) return;
  collapseNavigation();
};
retry.onclick = () => void session.connect();
function newConversation(path: string) {
  if (newThread.disabled || path !== session.workspace || session.worktreeCleaned) return;
  const fromStars = workbench.workflow;
  workbench.show("agent", true);
  lastTrees.delete(workspacePathKey(path));
  updateLists.expand();
  if (session.selectedTree || fromStars) session.newThread();
  focusDraft();
}
newThread.onclick = () => newConversation(session.workspace);
window.addEventListener("pagehide", () => session.close());
void session.connect();
