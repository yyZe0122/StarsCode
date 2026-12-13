import { Channel, isTauri } from "@tauri-apps/api/core";
import { connection_state } from "./bridge";
import type { BridgeError, Capability, ConnectionState } from "./types";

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

const status = document.querySelector<HTMLElement>("#status")!;
const details = document.querySelector<HTMLElement>("#details")!;
const version = document.querySelector<HTMLElement>("#version")!;
const instance = document.querySelector<HTMLElement>("#instance")!;
const capabilities = document.querySelector<HTMLUListElement>("#capabilities")!;
const problem = document.querySelector<HTMLElement>("#problem")!;
const retry = document.querySelector<HTMLButtonElement>("#retry")!;

function describeError(reason: unknown): string {
  if (reason instanceof Error) return reason.message;
  if (typeof reason === "string") return reason;
  if (reason && typeof reason === "object" && "code" in reason) {
    const { code, detail, supported_major } = reason as BridgeError;
    const hint = code === "not_running" ? "请先启动本机 Core，再重新连接。" : "";
    const major = supported_major === undefined ? "" : `Core 支持的 IPC 主版本为 ${supported_major}。`;
    return [hint || major, code, detail].filter(Boolean).join("\n");
  }
  return "无法获取本机 Core 的连接状态。";
}

function showStatus(state: ConnectionState["status"], message = "") {
  status.dataset.state = state;
  status.textContent = labels[state];
  details.hidden = state !== "connected";
  problem.hidden = !message;
  problem.textContent = message;
  retry.hidden = state !== "disconnected";
}

function render(state: ConnectionState) {
  if (state.status === "connected") {
    const ack = state.negotiated;
    version.textContent = `${ack.major}.${ack.minor}`;
    instance.textContent = ack.instance_id;
    capabilities.replaceChildren(...ack.capabilities.map((name) => {
      const item = document.createElement("li");
      const code = document.createElement("code");
      code.textContent = name;
      item.append(names[name], code);
      return item;
    }));
  }
  const error = state.status === "disconnected" && state.error;
  showStatus(state.status, error ? describeError(error) : "");
}

let observer: Channel<ConnectionState> | undefined;

async function connect() {
  retry.disabled = true;
  showStatus("connecting");
  // Each native sender starts its own message sequence. Retire the old handler
  // before retrying and let Tauri release the callback when the sender drops.
  if (observer) observer.onmessage = () => {};
  let receivedOutcome = false;
  try {
    if (!isTauri()) throw new Error("请在 StarsCode 桌面应用中打开此页。");
    observer = new Channel<ConnectionState>((state) => {
      // The initial idle state and connecting notification are provisional.
      receivedOutcome ||= state.status === "connected" || state.status === "closed"
        || (state.status === "disconnected" && state.error !== null);
      render(state);
    });
    const snapshot = await connection_state({ connection_changed: observer });
    // A disconnect can arrive before the initial command reply.
    if (!receivedOutcome) render(snapshot);
  } catch (error) {
    if (!receivedOutcome) showStatus("disconnected", describeError(error));
  } finally {
    retry.disabled = false;
  }
}

retry.addEventListener("click", connect);
void connect();
