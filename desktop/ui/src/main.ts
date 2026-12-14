import { createComposer } from "./composer";
import { createDiagnostics } from "./diagnostics";
import { createInspector } from "./inspector";
import { createInteractions } from "./interactions";
import { createNavigation, projectName, shortId } from "./navigation";
import { RootOutput } from "./output";
import { MediaViewer } from "./media-view";
import { createProfiles } from "./profiles";
import { ThreadSession } from "./session";
import { createSessionActions } from "./session-actions";
import { createSettings } from "./settings";
import { createTaskCancel } from "./task-cancel";
import { createTaskHistory } from "./task-history";
import { renderTree, showState } from "./tree";
import type { BridgeError, Capability, ConnectionState, RootView, TreeEvent } from "./types";
import { createWorkflows } from "./workflows";
import { createWorkflowControls } from "./workflow-controls";
import { createWorkflowProgress } from "./workflow-progress";
import { createWorkflowStart } from "./workflow-start";
import { createWorkspacePicker } from "./workspace-picker";

const labels: Record<ConnectionState["status"], string> = {
  connecting: "正在连接",
  connected: "已连接",
  disconnected: "未连接",
  closed: "连接已关闭",
};

const names: Record<Capability, string> = {
  agent_profiles_manage: "管理角色模板",
  agent_profiles_read: "读取角色模板",
  agent_profiles_use: "角色预检与选用",
  profile_model_candidates: "角色首选、备用模型、推理强度与切换记录",
  workflow_model_selection: "选择工作流节点和本次主模型",
  workflows_control: "工作流挂起决策与失租裁决",
  workflows_manage: "管理工作流模板",
  workflows_read: "读取工作流模板",
  workflows_run: "新建并运行工作流",
  workflows_use: "工作流预检",
  workflows_view: "查看和跟随工作流进度",
  config_catalog: "配置与模型目录",
  config_manage: "配置管理",
  provider_probe: "提供方实例检查",
  provider_models_discover: "远端模型发现",
  preset_models_discover: "预置提供方模型发现",
  model_metadata_refresh: "公共模型限额刷新",
  official_cli_check: "官方 CLI 版本检查",
  official_local_auth: "官方程序本机登录",
  official_models_discover: "查询本机官方程序的模型和推理强度",
  model_fallback_notice: "查看 Claude 官方模型回退记录",
  official_setup_check: "添加模型前检查本机程序和配置",
  tree: "任务树",
  root_view: "根线程首屏",
  latest_root: "最近根线程",
  list_roots: "根线程列表",
  media_attachments: "上传图片、查询归属和发送附件",
  media_video_input: "与 media_attachments 同时授权后支持短视频输入、种子和追问",
  media_output: "图片生成与工作流行星绘图",
  media_read: "读取生成图和已授权的待审图片、视频",
  media_export: "将生成图另存为工作区新文件",
  workspace_diff: "只读查看项目的 Git 改动",
  workspace_index: "项目与会话索引",
  session_manage: "会话管理",
  root_history: "根线程历史",
  task_cancel: "取消单次子任务",
  task_history: "任务历史与归档输入",
  turn_selection: "轮次选择",
  human_interactions: "审批与提问",
  turn_handoff: "轮次交接",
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
  if (session.selectedTree === tree && treeInput.value.trim() === tree) treeInput.value = "";
});
const updateLists = createNavigation(session, openWorkspace, openTree);
const updateSessionActions = createSessionActions(session);
const updateTaskHistory = createTaskHistory(session);
const updateTaskCancel = createTaskCancel(session);
const media = new MediaViewer(session);
const output = new RootOutput(session, media);
const starts = createWorkflowStart(session, openTree);
const composer = createComposer(session, starts.records, media.records);
const interactions = createInteractions(session, media);
const profiles = createProfiles(session, composer.watchProfile);
const updateSettings = createSettings(composer.modelLinks, profiles.open, composer.refreshModels);
const workflows = createWorkflows(session, starts);
const diagnostics = createDiagnostics();
const workspace = element<HTMLInputElement>("workspace");
const treeInput = element<HTMLInputElement>("tree-input");
const workspaceForm = element<HTMLFormElement>("workspace-form");
const openPath = element<HTMLButtonElement>("open-path");
const picker = element<HTMLButtonElement>("workspace-picker");
const emptyPicker = element<HTMLButtonElement>("empty-picker");
const pickerError = element("workspace-picker-error");
const treeForm = element<HTMLFormElement>("tree-form");
const newThread = element<HTMLButtonElement>("new-thread");
const retry = element<HTMLButtonElement>("retry");
const empty = element("empty");
const navigation = element("navigation");
const project = element<HTMLButtonElement>("project");
const byId = element<HTMLDetailsElement>("by-id");
const emptyAction = element<HTMLButtonElement>("empty-action");
const narrow = matchMedia("(max-width: 42rem)");
const inspect = element<HTMLButtonElement>("inspect");
const inspector = createInspector(session);
const progress = createWorkflowProgress(session, createWorkflowControls(session), interactions);
const draft = element<HTMLTextAreaElement>("draft");
let connection: ConnectionState | undefined;
let manualWorkspace = "";
let previous: RootView | null = null;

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
  workspaceForm.hidden = !edit;
  project.setAttribute("aria-expanded", String(edit));
  if (edit) workspace.focus();
}

function focusDraft() {
  if (narrow.matches) setNavigation(false);
  if (!session.workflowTree) draft.focus();
  else if (!starts.records.hidden) starts.records.focus();
  else {
    const title = element("title");
    title.tabIndex = -1;
    title.focus();
  }
}

function openWorkspace(path: string) {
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
  treeInput.value = "";
  focusDraft();
}

function openTree(id: string) {
  const before = session.generation;
  void session.openTree(id);
  if (session.generation !== before) focusDraft();
}

function describeError({ code, detail, supported_major, request_id }: BridgeError) {
  const hint = code === "not_running" ? "请先启动本机 Core，再重新连接。" : "";
  const major = supported_major === undefined ? "" : `Core 支持的 IPC 主版本为 ${supported_major}。`;
  return [hint || major, code, detail, request_id].filter(Boolean).join("\n");
}

function renderConnection(state: ConnectionState) {
  updateSettings(state);
  pickerError.hidden = true;
  picker.disabled = emptyPicker.disabled = openPath.disabled = state.status !== "connected";
  const status = element("status");
  status.dataset.state = state.status;
  status.textContent = labels[state.status];
  element<HTMLButtonElement>("connection").disabled = state.status !== "connected";
  retry.hidden = state.status !== "disconnected";
  diagnostics.connectionChanged(state);
  const error = state.status === "disconnected" && state.error;
  message("problem", error ? describeError(error) : state.status === "disconnected" ? "已断开与本机 Core 的连接。" : "");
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
  const canList = session.hasIndex || session.hasRecent;
  const current = element("current-workspace");
  const name = projectName(workspace);
  current.textContent = name;
  project.title = workspace;
  project.hidden = !workspace;
  project.setAttribute("aria-label", `切换工作区，当前为 ${workspace}`);
  const entry = session.sessions?.items.get(selectedTree);
  const title = !selectedTree ? "新对话" : entry && "title" in entry ? entry.title : shortId(selectedTree);
  element("title").textContent = workspace ? `${title} / ${name}` : "工作区";
  element("title").title = [workspace, selectedTree && title, selectedTree].filter(Boolean).join("\n");
  treeForm.querySelector("button")!.disabled = !ready;
  newThread.hidden = !workspace;
  newThread.setAttribute("aria-current", String(!!workspace && !selectedTree));
  byId.hidden = !workspace;
  if (ready && !canList && manualWorkspace !== workspace) byId.open = true;
  manualWorkspace = ready && !canList ? workspace : "";

  updateLists();
}

function showOpenAction() {
  emptyAction.textContent = workspace.value.trim() && session.connection.status === "connected" ? "打开输入的路径" : "手动输入路径";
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
    title.textContent = loading ? "正在打开会话…" : "暂时无法读取会话";
    hint.textContent = selectedTree;
    emptyAction.textContent = "重新打开会话";
    emptyAction.onclick = () => openTree(selectedTree);
  } else if (session.workspace) {
    title.textContent = "我们来做些什么？";
    hint.textContent = projectName(session.workspace);
    hint.title = session.workspace;
  } else {
    title.textContent = "从哪个项目开始？";
    hint.textContent = "选择项目文件夹，开始新对话或继续上次的工作。";
    showOpenAction();
    emptyAction.onclick = () => {
      setNavigation(true);
      workspace.focus();
      if (workspace.value.trim() && session.connection.status === "connected") workspaceForm.requestSubmit();
    };
  }
}

function renderThread(root: RootView) {
  if (previous?.run_id !== root.run_id || previous.tree_id !== root.tree_id) {
    element("task-run").textContent = element("current-run").textContent = shortId(root.run_id);
    element("tree-id").textContent = root.tree_id;
    element("run-id").textContent = root.run_id;
  }
  message("stream", session.connection.status !== "connected" ? "跟随已暂停"
    : session.caughtUp ? "实时跟随任务状态" : session.loading || session.subscribed ? "正在同步…" : "未订阅");
  showState(element("run-state"), root.state);
  if (root.selection !== previous?.selection) {
    const selection = root.selection;
    element("model").textContent = selection.model;
    const active = element("active-model");
    active.textContent = selection.model;
    active.title = `当前 · ${selection.driver} · ${selection.model} · 职责 ${selection.role}`;
    element("effective-mode").textContent = selection.effective_mode;
    element("selection").textContent =
      `后端 ${selection.driver} · 生效模式 ${selection.effective_mode} · 角色 ${selection.role}`;
    element("provider").textContent = selection.provider;
    element("mode").textContent = selection.requested_mode;
    element("permission").textContent = String(selection.effective_permission);
    element("backend").textContent = selection.backend_ref ?? "无";
  }
  renderTree(root, previous);
}

function render(event?: TreeEvent) {
  const { root } = session;
  if (!event) {
    if (connection !== session.connection) {
      connection = session.connection;
      renderConnection(connection);
    }
    renderNavigation();
    profiles.update();
    starts.update();
    workflows.update();
    message("notice", session.notice);
    inspect.hidden = element("run-state").hidden = element("context").hidden = !root;
    if (!root && previous) element<HTMLDetailsElement>("binding").open = false;
    const selected = !!session.selectedTree;
    empty.hidden = !!root;
    element("thread").hidden = !selected;
    element("history-actions").hidden = element("history-search").hidden = !root;
    if (!root) {
      if (selected && empty.parentElement !== element("output-scroll")) element("transcript").before(empty);
      if (!selected && empty.parentElement !== element("compose-stage")) element("compose-stage").prepend(empty);
      renderEmpty();
    }
  }
  inspector.update();
  if (root) renderThread(root);
  else if (previous) renderTree(null, previous);
  updateTaskHistory();
  updateTaskCancel();
  updateSessionActions();
  output.render(event);
  composer.update();
  interactions.update();
  progress.update();
  media.update();
  previous = root;
}

// A held key must not accept a confirmation that just replaced its trigger.
const cards = element("conversation-cards");
cards.addEventListener("keydown", event => {
  if (event.repeat && event.key === "Enter" && event.target instanceof HTMLButtonElement) event.preventDefault();
}, true);
cards.addEventListener("click", event => {
  if (event.detail > 1 && (event.target as Element).closest("button")) {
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
treeForm.onsubmit = (event) => {
  event.preventDefault();
  openTree(treeInput.value);
};
project.onclick = () => editPath(workspaceForm.hidden);
element("expand").onclick = () => {
  setNavigation(true);
  (workspaceForm.hidden ? project : workspace).focus();
};
element("collapse").onclick = collapseNavigation;
navigation.onkeydown = (event) => {
  if (event.key !== "Escape" || event.isComposing) return;
  if (workspaceForm.contains(event.target as Node) && session.workspace) {
    editPath(false);
    project.focus();
  } else if (byId.open && byId.contains(event.target as Node)) {
    byId.open = false;
    byId.querySelector("summary")!.focus();
  } else collapseNavigation();
};
retry.onclick = () => void session.connect();
newThread.onclick = () => {
  if (session.selectedTree) session.newThread();
  focusDraft();
};
window.addEventListener("pagehide", () => session.close());
void session.connect();
