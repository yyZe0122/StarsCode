import type { ThreadSession } from "./session";
import type { BridgeError, PrepareHandoffParams, RunParams, StartTurnParams } from "./types";

export const choices = ["driver", "model", "mode", "provider", "role"] as const;
export type Field = "input" | typeof choices[number];
export type HandoffRequest = { input: string; prepare: Omit<PrepareHandoffParams, "body"> };

export function element<K extends keyof HTMLElementTagNameMap>(tag: K, text = "", className = "") {
  const node = document.createElement(tag);
  node.textContent = text;
  node.className = className;
  return node;
}

export interface Draft {
  edits: Partial<Record<Field, { value: string }>>;
  sending?: boolean;
  sent?: RunParams & { input: string; previous: string };
  error?: string;
  unresolvedAt?: number;
  cancel?: { run: string; message: string; blocked: boolean };
}

export function writeError(error: unknown) {
  if (!error || typeof error !== "object" || !("code" in error)) return { message: String(error), unknown: false };
  const { code, request_id, detail } = error as BridgeError;
  const message = [code, request_id, detail].filter(Boolean).join(" · ");
  return { message, unknown: code === "run_unresolved" };
}

// An empty selection inherits from Core. Never replace a staged choice with a
// default when reconnecting to an instance that lacks turn_selection.
export function nextTurn(session: ThreadSession, draft: Draft): StartTurnParams | HandoffRequest | string {
  const { connection, workspace, selectedTree, root } = session;
  if (!workspace || connection.status !== "connected") return "连接后才能发送。";
  if (selectedTree ? !session.caughtUp : session.loading) return "核实线程和工作区后才能发送。";
  if (draft.sending) return "正在等待启动回执…";
  if (draft.unresolvedAt !== undefined) return "请先核实上次发送的结果。";
  if (root?.state === "running") return "当前轮次运行中，结束后可手动发送草稿。";
  if (root && root.run_id === draft.sent?.previous) return "已收到启动回执，正在跟随新轮次…";

  const { edits } = draft;
  const params: StartTurnParams = { workspace, input: edits.input?.value ?? "" };
  if (selectedTree) params.session_id = selectedTree;
  for (const key of choices) {
    if (!edits[key]) continue;
    if (!connection.negotiated.capabilities.includes("turn_selection")) {
      return "本次连接不支持轮次选择。请重新连接，或清除选择后使用默认设置。";
    }
    params[key] = edits[key].value;
  }

  const source = root?.selection;
  const driver = params.driver ?? source?.driver ?? "native";
  const mode = params.mode ?? source?.requested_mode ?? "agent";
  const role = params.role ?? source?.role ?? "general";
  if (source && role !== source.role) return "续轮须沿用当前根角色。";
  if (params.role && (role === "web" || !/^[a-z][a-z0-9_-]{0,63}$/.test(role))) {
    return "请填写 general、explore 或有效的自定义根角色。";
  }
  if (params.model) {
    const slash = params.model.indexOf("/");
    const provider = params.model.slice(0, slash);
    const model = params.model.slice(slash + 1);
    if (slash <= 0 || !model || provider.trim() !== provider || model.trim() !== model) {
      return "请填写完整的 provider/model，前后不要留空格。";
    }
  }
  const ref = params.model ?? source?.model;
  if (params.provider && (params.provider.trim() !== params.provider
    || (ref && params.provider !== ref.split("/", 1)[0]))) {
    return "提供方须与完整模型引用的前缀一致。";
  }
  const handoff = source && (source.driver !== driver || (driver !== "native" && ref !== source.model));
  if (handoff && (driver === "acp" || source.driver === "acp")) return "ACP 不支持交接，请沿用原绑定或新建线程。";
  if (driver !== "native" && (mode === "plan" || role === "explore" || (!params.mode && source?.effective_mode === "plan"))) {
    return "该后端不支持严格只读模式，请使用 Native。";
  }
  if (handoff) {
    if (!params.model) return "切换后端需要交接，请填写目标 provider/model。";
    if (!connection.negotiated.capabilities.includes("turn_handoff")) return "本次连接不支持轮次交接。";
    if (root.tree_id !== selectedTree || !source.backend_ref) return "请在最新根轮结束并核实绑定后准备交接。";
    const prepare: HandoffRequest["prepare"] = { workspace, tree_id: selectedTree, driver, model: params.model };
    if (params.provider) prepare.provider = params.provider;
    if (params.mode) prepare.mode = params.mode;
    return { input: params.input, prepare };
  }
  return params;
}
