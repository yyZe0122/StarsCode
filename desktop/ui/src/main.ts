import { createComposer } from "./composer";
import { createInteractions } from "./interactions";
import { RootOutput } from "./output";
import { ThreadSession } from "./session";
import { renderTree, showState } from "./tree";
import type { BridgeError, Capability, ConnectionState, ListRootsResult, RootSummary, RootView, TreeEvent } from "./types";

const labels: Record<ConnectionState["status"], string> = {
  connecting: "正在连接",
  connected: "已连接",
  disconnected: "未连接",
  closed: "连接已关闭",
};

const names: Record<Capability, string> = {
  tree: "任务树",
  root_view: "根线程首屏",
  latest_root: "最近根线程",
  list_roots: "根线程列表",
  root_history: "根线程历史",
  turn_selection: "轮次选择",
  human_interactions: "审批与提问",
  turn_handoff: "轮次交接",
};

function element<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

function message(id: string, text: string) {
  const target = element(id);
  target.textContent = text;
  target.hidden = !text;
}

const session = new ThreadSession(render);
const output = new RootOutput(session);
const updateComposer = createComposer(session);
const updateInteractions = createInteractions(session);
const workspace = element<HTMLInputElement>("workspace");
const treeInput = element<HTMLInputElement>("tree-input");
const workspaceForm = element<HTMLFormElement>("workspace-form");
const treeForm = element<HTMLFormElement>("tree-form");
const refresh = element<HTMLButtonElement>("refresh");
const newThread = element<HTMLButtonElement>("new-thread");
const retry = element<HTMLButtonElement>("retry");
const roots = element("roots");
let connection: ConnectionState | undefined;
let list: ListRootsResult | null = null;
let previous: RootView | null = null;

function describeError({ code, detail, supported_major, request_id }: BridgeError) {
  const hint = code === "not_running" ? "请先启动本机 Core，再重新连接。" : "";
  const major = supported_major === undefined ? "" : `Core 支持的 IPC 主版本为 ${supported_major}。`;
  return [hint || major, code, detail, request_id].filter(Boolean).join("\n");
}

function renderConnection(state: ConnectionState) {
  const status = element("status");
  status.dataset.state = state.status;
  status.textContent = labels[state.status];
  element<HTMLButtonElement>("connection").disabled = state.status !== "connected";
  retry.hidden = state.status !== "disconnected";
  const error = state.status === "disconnected" && state.error;
  message("problem", error ? describeError(error) : "");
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

function rootItem({ root_id, updated_at }: RootSummary) {
  const item = document.createElement("li");
  const button = document.createElement("button");
  const id = document.createElement("code");
  const time = document.createElement("time");
  id.textContent = root_id;
  time.dateTime = time.title = updated_at;
  time.textContent = new Date(updated_at).toLocaleString("zh-CN", { hour12: false });
  button.value = root_id;
  button.onclick = () => void session.openTree(root_id);
  button.append(id, time);
  item.append(button);
  return item;
}

function renderNavigation() {
  const { connection, workspace, root, loading } = session;
  const ready = connection.status === "connected" && !!workspace;
  const canList = ready && connection.negotiated.capabilities.includes("list_roots");
  const current = element("current-workspace");
  current.textContent = current.title = workspace;
  workspaceForm.querySelector("button")!.disabled = connection.status !== "connected";
  treeForm.querySelector("button")!.disabled = !ready;
  refresh.disabled = !canList;
  newThread.disabled = !workspace || !(session.selectedTree || loading || session.notice);

  const result = session.roots;
  if (list !== result) {
    list = result;
    roots.replaceChildren(...(list?.roots.map(rootItem) ?? []));
    element("count").textContent = list ? String(list.roots.length) : "";
  }
  roots.querySelectorAll("button").forEach((button) => {
    button.disabled = !canList;
    button.setAttribute("aria-current", String(button.value === root?.tree_id));
  });
  let info = "";
  if (ready && !canList) info = "本次连接不支持列表，请按树 ID 打开。";
  else if (list) {
    if (!list.roots.length) info = "没有找到线程。";
    if (list.truncated) info += "仅列出最近 50 个线程。";
    if (list.partial) info += "部分记录无法读取。";
  }
  message("list-info", info);
}

function renderEmpty() {
  if (session.loading) {
    element("empty-title").textContent = "正在读取…";
    element("empty-hint").textContent = session.workspace;
  } else if (session.selectedTree) {
    element("empty-title").textContent = "暂时无法读取线程";
    element("empty-hint").textContent = `请重新打开线程 ${session.selectedTree}，或选择“新建草稿”开始其他任务。`;
  } else if (session.workspace) {
    element("empty-title").textContent = "空白草稿";
    element("empty-hint").textContent = "发送后将创建新线程。也可以在左侧打开已有线程。";
  } else {
    element("empty-title").textContent = "打开工作区";
    element("empty-hint").textContent = "输入项目目录的绝对路径，查看最近线程和任务进度。";
  }
}

function renderThread(root: RootView) {
  if (previous?.run_id !== root.run_id || previous.tree_id !== root.tree_id) {
    if (previous?.tree_id !== root.tree_id) document.querySelector("main")!.scrollTop = 0;
    element("tree-id").textContent = root.tree_id;
    element("run-id").textContent = root.run_id;
  }
  showState(element("run-state"), root.state);
  if (root.selection !== previous?.selection) {
    const selection = root.selection;
    element("model").textContent = selection.model;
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
    message("notice", session.notice);
    element("empty").hidden = !!root;
    element("thread").hidden = !root;
    if (!root) renderEmpty();
    element("stream").textContent = session.connection.status !== "connected" ? "跟随已暂停"
      : session.subscribed ? "实时跟随任务状态" : session.loading ? "正在读取…" : "未订阅";
  }
  if (root) renderThread(root);
  output.render(event);
  updateComposer();
  updateInteractions();
  previous = root;
}

workspaceForm.onsubmit = (event) => {
  event.preventDefault();
  void session.openWorkspace(workspace.value);
};
treeForm.onsubmit = (event) => {
  event.preventDefault();
  void session.openTree(treeInput.value);
};
for (const id of ["tree-id", "run-id"]) {
  const code = element(id);
  code.onfocus = () => window.getSelection()?.selectAllChildren(code);
}
retry.onclick = () => void session.connect();
newThread.onclick = () => session.newThread();
refresh.onclick = () => void session.refreshRoots();
window.addEventListener("pagehide", () => session.close());
void session.connect();
