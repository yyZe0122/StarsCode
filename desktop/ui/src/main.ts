import { t, locale, localizePage } from "./i18n";
import { failureSlot } from "./failure";
import { showAgent, statusNames } from "./agent-mark";
import { createCommandPalette } from "./command-palette";
import { iconButton, starIcon } from "./star-icons";
import { createComposer } from "./composer";
import { createControlCenter } from "./control-center";
import { createInspector } from "./inspector";
import { createInteractions } from "./interactions";
import { createNavigation, projectName, shortId } from "./navigation";
import { RootOutput } from "./output";
import { MediaViewer } from "./media-view";
import { ThreadSession } from "./session";
import { createSessionActions } from "./session-actions";
import { createTaskCancel } from "./task-cancel";
import { createTaskHistory } from "./task-history";
import { renderTree } from "./tree";
import type { BridgeError, Capability, ConnectionState, RootView, TreeEvent } from "./types";
import { createWorkflowControls } from "./workflow-controls";
import { createWorkflowProgress } from "./workflow-progress";
import { createWorkflowStart } from "./workflow-start";
import { createWorkbench } from "./workbench";
import { createWorkspaceStatus } from "./workspace-status";
import { createWorkspacePicker } from "./workspace-picker";

localizePage();

const labels: Record<ConnectionState["status"], string> = {
  connecting: t("正在连接", "Connecting"),
  connected: t("已连接", "Connected"),
  disconnected: t("未连接", "Disconnected"),
  closed: t("连接已关闭", "Connection closed"),
};

const names: Record<Capability, string> = {
  agent_profiles_manage: t("管理恒星与行星模板", "Manage star and planet profiles"),
  agent_profiles_read: t("读取恒星与行星模板", "Read star and planet profiles"),
  agent_profiles_use: t("恒星与行星预检、恒星选用", "Check profiles and choose a star"),
  profile_usage: t("本机所有项目的角色用量", "Local role usage across all projects"),
  model_usage: t("本机分模型用量与缓存统计", "Local model usage and cache statistics"),
  official_quota_read: t("查询已授权实例的官方配额", "Read official quotas for authorized instances"),
  workspace_git_summary: t("只读查看项目与子仓 Git 摘要", "Read project and subrepository Git summaries"),
  list_workflow_runs: t("当前项目的群星执行概览", "Workflow runs for the current project"),
  profile_model_candidates: t("恒星与行星首选、备用模型、推理强度与切换记录",
    "Primary and backup models, reasoning effort and model switches for stars and planets"),
  workflow_model_selection: t("选择群星系统节点和本次主模型",
    "Choose models for workflow nodes and a main model for this run"),
  workflows_control: t("处理暂停的群星流程和中断的轮次", "Resolve paused workflows and interrupted turns"),
  workflows_manage: t("管理群星系统模板", "Manage workflow templates"),
  workflows_read: t("读取群星系统模板", "Read workflow templates"),
  workflows_run: t("新建并运行群星系统", "Create and run workflows"),
  workflows_use: t("群星系统预检", "Check workflows before running"),
  workflows_view: t("查看和跟随群星进度", "View and follow workflow progress"),
  config_catalog: t("配置与模型目录", "Configuration and model catalog"),
  config_manage: t("配置管理", "Manage configuration"),
  model_rules: t("管理与预览模型提示词", "Manage and preview model prompts"),
  provider_probe: t("提供方实例检查", "Check provider instances"),
  provider_models_discover: t("远端模型发现", "Discover remote models"),
  preset_models_discover: t("预置提供方模型发现", "Discover models from preset providers"),
  model_metadata_refresh: t("公共模型限额刷新", "Refresh public model limits"),
  official_cli_check: t("官方 CLI 版本检查", "Check official CLI versions"),
  official_account_read: t("只读查询官方账户", "Read official account status"),
  official_cli_update_preview: t("预览官方 CLI 更新", "Preview official CLI updates"),
  official_cli_update_apply: t("执行已确认的官方 CLI 更新", "Apply confirmed official CLI updates"),
  acp_local_command: t("配置本机 ACP 程序", "Configure local ACP programs"),
  acp_inspect: t("手动检查已保存的 ACP 程序", "Inspect saved ACP programs on request"),
  official_local_auth: t("官方程序本机登录", "Use local sign-in for official programs"),
  official_models_discover: t("查询本机官方程序的模型和推理强度",
    "Query models and reasoning levels from local official programs"),
  model_fallback_notice: t("查看 Claude 官方模型回退记录", "View official Claude model fallbacks"),
  official_setup_check: t("添加模型前检查本机程序和配置",
    "Check local programs and settings before adding a model"),
  tree: t("任务树", "Task tree"),
  shared_context: t("共享资料与交接计划", "Shared context and handoff plans"),
  root_view: t("根线程首屏", "Initial view of the root thread"),
  latest_root: t("最近根线程", "Most recent root thread"),
  list_roots: t("根线程列表", "List root threads"),
  media_attachments: t("上传图片、查询归属和发送附件", "Upload images, check ownership and send attachments"),
  media_image_chunked: t("与 media_attachments 同时授权后可分块上传单张最大 10 MiB 的图片",
    "With media_attachments, upload images up to 10 MiB each in chunks"),
  media_video_input: t("与 media_attachments 同时授权后支持短视频输入、种子和追问",
    "With media_attachments, use short videos for input, seeds and follow-ups"),
  media_output: t("图片生成与群星系统行星绘图", "Generate images in chat and through workflow planets"),
  media_read: t("读取生成图和已授权的待审图片、视频",
    "Read generated images and authorized images and videos awaiting review"),
  media_export: t("将生成图另存为工作区新文件", "Save a generated image as a new workspace file"),
  workspace_diff: t("只读查看项目的 Git 改动", "View project Git changes (read-only)"),
  workspace_index: t("项目与会话索引", "Project and conversation index"),
  session_agent_status: t("会话的生效 Agent 与最近轮次状态", "Effective agent and latest turn status"),
  session_manage: t("会话管理", "Manage conversations"),
  root_history: t("根线程历史", "Root thread history"),
  task_cancel: t("取消单次子任务", "Cancel one subtask call"),
  task_history: t("任务历史与归档输入", "Task history and archived inputs"),
  turn_selection: t("轮次选择", "Turn selection"),
  turn_steering: t("运行中发送、查看和撤回文字引导", "Send, view and withdraw guidance during a turn"),
  turn_effort: t("本轮推理强度", "Reasoning effort for this turn"),
  human_interactions: t("审批与提问", "Approvals and questions"),
  turn_handoff: t("轮次交接", "Turn handoff"),
};

function element<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

function message(id: string, text: string) {
  const target = element(id);
  if (target.textContent !== text) target.textContent = text;
  target.hidden = !text;
}

const session = new ThreadSession(render, (tree) => {
  composer.forgetTree(tree);
  starts.forgetTree(tree);
  interactions.forgetTree(tree);
  workbench.removed();
});
const updateLists = createNavigation(session, openWorkspace, openTree);
const updateSessionActions = createSessionActions(session);
const taskHistory = createTaskHistory(session);
const updateTaskCancel = createTaskCancel(session);
const media = new MediaViewer(session);
const starts = createWorkflowStart(session, openTree, path => openWorkspace(path, true));
const composer = createComposer(session, starts.records, media.records);
const inspector = createInspector(session, taskHistory.leave);
const output = new RootOutput(session, media, composer, inspector);
const interactions = createInteractions(session, media, inspector);
const workspaceStatus = createWorkspaceStatus(session, inspector, () => workbench.quotas());
const workbench = createWorkbench(session, composer.watchProfile, starts, inspectRun, () => {
  setNavigation(true);
  editPath(true);
}, () => {
  inspector.hide(false);
  composer.leaveView();
}, workspaceStatus.snapshot);
const updateControlCenter = createControlCenter(session, composer, workbench.manageProfiles);
const workspace = element<HTMLInputElement>("workspace");
const workspaceForm = element<HTMLFormElement>("workspace-form");
const openPath = element<HTMLButtonElement>("open-path");
const picker = element<HTMLButtonElement>("workspace-picker");
const emptyPicker = element<HTMLButtonElement>("empty-picker");
const pickerError = element("workspace-picker-error");
const newThread = element<HTMLButtonElement>("new-thread");
const retry = element<HTMLButtonElement>("retry");
const empty = element("empty");
const navigation = element("navigation");
const emptyAction = element<HTMLButtonElement>("empty-action");
const narrow = matchMedia("(max-width: 42rem)");
const inspect = element<HTMLButtonElement>("inspect");
const progress = createWorkflowProgress(session, createWorkflowControls(session), interactions, workbench.follow, inspector);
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
element("inspect-workflow").append(starIcon("planet"));
iconButton(inspect, "workflow", t("当前轮任务树", "Current task tree"));
iconButton(element("inspect-diff"), "diff", t("项目改动 · 只读", "Project changes · Read only"));
iconButton(retry, "refresh", t("重新连接", "Reconnect"));
element("open-diagnostics").onclick = () => updateControlCenter.show(element("settings-diagnostics"));
createCommandPalette(session, workbench, updateControlCenter, composer, output, workspaceStatus, {
  openWorkspace, openTree, newConversation,
  openProject() { setNavigation(true); editPath(true); },
  currentProject() { setNavigation(true); updateLists.expand(); element("project-toggle").focus(); },
});
const main = document.querySelector("main")!;
const allClear = activityPanel.querySelector<HTMLElement>(".all-clear")!;

// Receipts and bridge errors can arrive independently of a tree render.
function updateActivity() {
  const agent = main.dataset.panel === "agent";
  const problem = activityPanel.querySelector("#problem:not([hidden]), #workspace-picker-error:not([hidden])");
  const receipt = activityPanel.querySelector(".project-records button:not([hidden])")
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

function setNavigation(open: boolean) {
  navigation.hidden = !open;
  element("expand").hidden = open;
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
  if (!session.workflowTree) draft.focus();
  else if (!starts.records.hidden) activityTrigger.focus();
  else {
    const title = element("title");
    title.tabIndex = -1;
    title.focus();
  }
}

function openWorkspace(path: string, fromWorkflow = false) {
  if (session.connection.status !== "connected") return;
  const before = session.generation;
  workspace.value = path;
  session.openWorkspace(path);
  if (session.generation === before) {
    setNavigation(true);
    editPath(true);
    return;
  }
  editPath(false);
  if (!fromWorkflow) focusDraft();
}

function openTree(id: string) {
  workbench.agent();
  const before = session.generation;
  void session.openTree(id);
  if (session.generation !== before) focusDraft();
}

function inspectRun(id: string) {
  workbench.agent();
  if (narrow.matches) setNavigation(false);
  if (session.selectedTree !== id || (!session.loading && !session.root)) void session.openTree(id);
  // Selection is synchronous. Progress can still be verified independently
  // when root_view is unavailable, including during lost lease resolution.
  if (session.selectedTree === id) progress.open();
}

const connectionHints = new Map([
  ["not_running", t("请先启动本机 Core，再重新连接。", "Start the local Core, then reconnect.")],
  ["startup_failed", t("本机 Core 启动失败，请核对桌面版与 Core 是否配套。",
    "Couldn’t start the local Core. Check that the desktop app and Core are a matching pair.")],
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
  picker.disabled = emptyPicker.disabled = openPath.disabled = state.status !== "connected";
  const status = element("status");
  status.dataset.state = state.status;
  status.textContent = labels[state.status];
  element("connection").title = labels[state.status] + " · " + t("本机 Core 握手详情", "Local Core handshake details");
  element("connection").setAttribute("aria-label", element("connection").title);
  element<HTMLButtonElement>("connection").disabled = state.status !== "connected";
  retry.hidden = state.status !== "disconnected";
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
  const ready = connection.status === "connected" && !!workspace;
  const name = projectName(workspace);
  const entry = session.sessions?.items.get(selectedTree);
  const title = !selectedTree ? t("新对话", "New conversation") : entry && "title" in entry ? entry.title : shortId(selectedTree);
  element("title").textContent = workspace ? `${title} / ${name}` : t("工作区", "Workspace");
  element("title").title = [workspace, selectedTree && title, selectedTree].filter(Boolean).join("\n");
  newThread.disabled = !ready;
  updateLists.render();
}

function showOpenAction() {
  emptyAction.textContent = workspace.value.trim() && session.connection.status === "connected" ? t("打开输入的路径", "Open the entered path") : t("手动输入路径", "Enter path manually");
}

function renderEmpty() {
  const title = element("empty-title");
  const hint = element("empty-hint");
  const { selectedTree, loading } = session;
  hint.removeAttribute("title");
  emptyPicker.hidden = !!session.workspace;
  emptyAction.classList.toggle("quiet", !session.workspace);
  emptyAction.hidden = selectedTree ? loading : !!session.workspace;
  emptyAction.disabled = !!session.workspace && session.connection.status !== "connected";
  if (selectedTree) {
    title.textContent = loading ? t("正在打开会话…", "Opening conversation…") : t("暂时无法读取会话", "Can’t read this conversation right now");
    hint.textContent = selectedTree;
    emptyAction.textContent = t("重新打开会话", "Reopen conversation");
    emptyAction.onclick = () => openTree(selectedTree);
  } else if (session.workspace) {
    title.textContent = t("我们来做些什么？", "What would you like to do?");
    hint.textContent = projectName(session.workspace);
    hint.title = session.workspace;
  } else {
    title.textContent = t("从哪个项目开始？", "Which project would you like to open?");
    hint.textContent = t("选择项目文件夹，开始新对话或继续上次的工作。",
      "Select a project folder to start a conversation or pick up where you left off.");
    showOpenAction();
    emptyAction.onclick = () => {
      setNavigation(true);
      workbench.agent();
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
    const strength = root.effort ? " · " + root.effort : "";
    active.textContent = selection.model + strength;
    active.title = (locale === "zh-CN"
      ? `当前 · ${selection.driver} · ${selection.model}${strength} · 职责 ${selection.role}`
      : `Current · ${selection.driver} · ${selection.model}${strength} · Role ${selection.role}`) + (root.effort_locked ? t(" · 强度已锁定", " · Effort locked") : "");
    element("effective-mode").textContent = selection.effective_mode;
    element("selection").textContent =
      (locale === "zh-CN"
        ? `后端 ${selection.driver} · 生效模式 ${selection.effective_mode} · 职责 ${selection.role}`
        : `Backend ${selection.driver} · Effective mode ${selection.effective_mode} · Role ${selection.role}`);
    element("provider").textContent = selection.provider;
    element("mode").textContent = selection.requested_mode;
    element("permission").textContent = String(selection.effective_permission);
    element("backend").textContent = selection.backend_ref ?? t("无", "None");
  }
  renderTree(root, previous, session.admission, session.currentAgent);
}

function render(event?: TreeEvent) {
  const { root } = session;
  if (panelGeneration !== session.generation) output.rememberPosition();
  if (panelGeneration !== session.generation || connection !== session.connection) {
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
    if (type === "delta" || type === "thinking" || type === "tool_progress") {
      output.render(event, true);
      composer.followOutput();
      previous = root;
      return;
    }
  }
  if (event) updateLists.syncSelected();
  if (!event) {
    if (connection !== session.connection) {
      connection = session.connection;
      renderConnection(connection);
    }
    renderNavigation();
    starts.update();
    updateControlCenter();
    message("notice", session.notice);
    inspect.hidden = element("run-state").hidden = element("context").hidden = !root;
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
  interactions.update(live && event?.type === "interaction.requested");
  progress.update();
  workbench.update(event?.type === "run.finished");
  inspect.classList.toggle("alert-dot", !!root?.pending.length || !!root?.tree_state.some(node => node.state === "failed"));
  inspect.classList.toggle("info-dot", root?.state === "running");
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
  if (event.detail > 1 && (event.target as Element).closest(":is(#pending-view, #turn-tools, #drawer, dialog, .status-panel) button")) {
    event.preventDefault();
    event.stopPropagation();
  }
}, true);

picker.onclick = emptyPicker.onclick = createWorkspacePicker(session, picker, openWorkspace);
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
  if (event.key !== "Escape" || event.defaultPrevented || event.isComposing
    || (event.target as Element).closest("dialog, :popover-open")) return;
  collapseNavigation();
};
retry.onclick = () => void session.connect();
function newConversation() {
  if (newThread.disabled) return;
  updateLists.expand();
  if (session.selectedTree) session.newThread();
  focusDraft();
}
newThread.onclick = newConversation;
window.addEventListener("pagehide", () => session.close());
void session.connect();
