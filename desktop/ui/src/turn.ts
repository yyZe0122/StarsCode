import type { MediaDraft } from "./media-input";
import type { TurnModel } from "./model-candidates";
import { videoMime } from "./types";
import type { ThreadSession } from "./session";
import type { BridgeError, Negotiated, PrepareHandoffParams, ProfileRef, RunParams, StartTurnParams } from "./types";

export const choices = ["driver", "model", "mode", "provider", "role"] as const;
export type Field = "input" | typeof choices[number];
export type HandoffRequest = { input: string; prepare: Omit<PrepareHandoffParams, "body"> };

export function element<K extends keyof HTMLElementTagNameMap>(tag: K, text = "", className = "") {
  const node = document.createElement(tag);
  node.textContent = text;
  node.className = className;
  return node;
}

// Keep the reviewed backend for local admission, never the prompt.
export interface ProfileChoice {
  ref: ProfileRef;
  label: string;
  effectiveMode: string;
  permission: number;
  driver: string;
  model: string;
  ack: Negotiated;
  workspace: string;
  generation: number;
  invalid?: boolean;
}

export interface Draft {
  edits: Partial<Record<Field, { value: string }>>;
  effort?: { driver: string; model: string; value: string };
  profile?: ProfileChoice;
  attachment?: MediaDraft;
  revision?: number;
  sending?: boolean;
  sent?: RunParams & { input: string; previous: string };
  error?: string;
  unresolvedAt?: number;
  cancel?: { run: string; message: string; blocked: boolean };
}

export function profileAck(session: ThreadSession) {
  const { connection } = session;
  if (connection.status !== "connected") return;
  const ack = connection.negotiated;
  if (ack.major === 1 && ack.minor === 7 && ack.capabilities.includes("agent_profiles_read")
    && ack.capabilities.includes("agent_profiles_use") && ack.capabilities.includes("turn_selection")) return ack;
}

export function currentProfile(session: ThreadSession, profile: ProfileChoice) {
  return !profile.invalid && !session.selectedTree && profile.workspace === session.workspace
    && profile.generation === session.generation && profile.ack === profileAck(session);
}

export function modelHint(code?: string) {
  if (code === "session_binding_missing") return "此会话缺少连接身份摘要，历史仅供查看。请点「新对话」继续。";
  if (code === "session_connection_changed") return "会话已暂停。原连接已删除，或服务地址、实际模型、认证范围已变化。请恢复原连接或新建对话，不会自动重发。";
  if (code === "credential_unavailable") return "凭据不可用。请在「设置 → 管理已添加」核对原连接的凭据，进程环境变量优先。";
  if (code === "model_unavailable") return "模型不可用。请在「设置 → 管理已添加」核对模型和凭据。";
  if (code === "profile_candidates_exhausted") return "此模板的首选和备用模型都不可用。请在「恒星与行星」中核对候选顺序，并检查连接和凭据。";
  if (code === "config_error") return "配置检查未通过。请核对所选连接的密钥或登录方式，以及已启用功能的配置。";
  return "";
}

export function writeError(error: unknown) {
  if (!error || typeof error !== "object" || !("code" in error)) return { message: String(error), unknown: false };
  const { code, request_id, detail } = error as BridgeError;
  const hint = modelHint(code);
  const receipt = [code, request_id, detail].filter(Boolean).join(" · ");
  const message = hint ? hint + "\n" + receipt : receipt;
  return { message, unknown: code === "run_unresolved" };
}

export function rootRoleError(requested?: string, current?: string) {
  if (!requested) return;
  if (current && requested !== current) return "续轮须沿用当前根任务职责。";
  if (requested === "web" || !/^[a-z][a-z0-9_-]{0,63}$/.test(requested)) {
    return "请填写 general、explore 或有效的自定义根任务职责。";
  }
}

export function antigravityProblem(ack: Negotiated) {
  if (!ack.capabilities.includes("official_local_auth") || !ack.capabilities.includes("turn_selection")) {
    return "Antigravity CLI 需要 official_local_auth 和 turn_selection，请重新连接。";
  }
}

export function unsupportedHandoff(source: string, target: string) {
  if (source === "antigravity" || target === "antigravity") return "Antigravity CLI 不支持交接";
  if (source === "acp" || target === "acp") return "ACP 不支持交接";
}

// A continuation inherits its root binding. On a new root Core defaults to
// Native even for an official main model, so supply the catalog binding.
export function nextTurn(session: ThreadSession, draft: Draft, profiled: boolean,
  main?: TurnModel): StartTurnParams | HandoffRequest | string {
  const { connection, workspace, selectedTree, root } = session;
  if (session.workflowTree) return "群星系统由恒星监督，不能发送普通续轮、选择模型或交接。结束当前轮次不代表群星系统已完成。";
  if (!workspace || connection.status !== "connected") return "连接后才能发送。";
  if (selectedTree ? !session.caughtUp : session.loading) return "核实线程和工作区后才能发送。";
  if (draft.sending) return draft.attachment ? "正在核对附件并等待启动回执…" : "正在等待启动回执…";
  if (draft.unresolvedAt !== undefined) return "请先核实上次发送的结果。";
  if (root?.state === "running") return "当前轮次运行中，结束后可手动发送草稿。";
  if (root && root.run_id === draft.sent?.previous) return "已收到启动回执，正在跟随新轮次…";

  const { edits, profile, attachment } = draft;
  const params: StartTurnParams = { workspace, input: edits.input?.value ?? "" };
  if (attachment && !/\P{White_Space}/u.test(params.input)) params.input = "";
  if (profile) {
    if (!currentProfile(session, profile)) return "恒星选择已失效，请重新核对并选用，或清除恒星。";
    if (draft.effort || choices.some(key => edits[key])) return "恒星模板与手动选择不能同时使用，请先清除选择。";
    if (profile.driver === "antigravity") {
      const error = antigravityProblem(connection.negotiated);
      if (error) return error;
      if (attachment) return "Antigravity CLI 只支持文本，请移除附件。";
    }
    return { ...params, profile_ref: profile.ref };
  }
  if (selectedTree) params.session_id = selectedTree;
  for (const key of choices) {
    if (!edits[key]) continue;
    if (!connection.negotiated.capabilities.includes("turn_selection")) {
      return "本次连接不支持轮次选择。请重新连接，或清除选择后使用默认设置。";
    }
    params[key] = edits[key].value;
  }
  if (!selectedTree && !params.model && main) {
    if (params.driver && params.driver !== main.driver) return "后端与主模型不符，请选择对应模型或恢复继承。";
    if (connection.negotiated.capabilities.includes("turn_selection")) {
      params.driver = main.driver;
      params.model = main.model;
      params.provider ??= main.provider;
    } else if (main.driver !== "native") return "使用官方主模型需要 turn_selection，请重新连接。";
  }

  const source = root?.selection;
  const driver = params.driver ?? source?.driver ?? "native";
  const mode = params.mode ?? source?.requested_mode ?? "agent";
  const role = params.role ?? source?.role ?? "general";
  const roleError = rootRoleError(params.role, source?.role);
  if (roleError) return roleError;
  if (driver === "antigravity") {
    const error = antigravityProblem(connection.negotiated);
    if (error) return error;
    if (!source && !params.model) return "请填写 Antigravity CLI 的完整模型引用。";
  }
  if (params.model) {
    const slash = params.model.indexOf("/");
    const provider = params.model.slice(0, slash);
    const model = params.model.slice(slash + 1);
    if (slash <= 0 || !model || provider.trim() !== provider || model.trim() !== model) {
      return "请填写完整的 provider/model，前后不要留空格。";
    }
    if (driver === "antigravity" && (/\p{Cc}/u.test(model) || model.startsWith("-"))) {
      return "Antigravity CLI 模型名不能以 - 开头或含控制字符。";
    }
  }
  const ref = params.model ?? source?.model;
  if (draft.effort) {
    const { capabilities } = connection.negotiated;
    if (!capabilities.includes("turn_effort") || !capabilities.includes("turn_selection") || !capabilities.includes("config_catalog")) {
      return "缺少强度权限，请重连或恢复默认。";
    }
    if (profiled || selectedTree && root?.effort_locked !== false) return "强度已锁定或未核实，请恢复默认。";
    if (driver !== draft.effort.driver || ref !== draft.effort.model) return "目标模型已变化，草稿已保留。请重新选择强度。";
    params.driver = driver;
    params.model = ref;
    params.effort = draft.effort.value;
  }
  if (params.provider && (params.provider.trim() !== params.provider
    || (ref && params.provider !== ref.split("/", 1)[0]))) {
    return "提供方须与完整模型引用的前缀一致。";
  }
  const handoff = source && (source.driver !== driver || (driver !== "native" && ref !== source.model));
  if (handoff && attachment) return "交接只转交确认后的文字。请先移除附件，或保留当前绑定。";
  if (attachment && driver !== "native") return videoMime(attachment.file.type)
    ? "短视频需要支持 videoInput 的 Native Gemini 模型。" : "图片需要支持 imageInput 的 Native Chat 或 Responses 模型。";
  if (profiled && source && (mode !== source.requested_mode || (!handoff && ref !== source.model))) {
    return "此会话沿用已绑定恒星的请求模式，普通续轮须保留当前模型。请清除选择或新建对话。";
  }
  const blocked = handoff && unsupportedHandoff(source.driver, driver);
  if (blocked) return blocked + "，请沿用原绑定或新建线程。";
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
    if (params.effort) prepare.effort = params.effort;
    return { input: params.input, prepare };
  }
  return params;
}
