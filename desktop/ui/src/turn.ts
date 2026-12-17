import { businessIdHint, validBusinessId } from "./business-id";
import { t } from "./i18n";
import type { MediaDraft } from "./media-input";
import type { TurnModel } from "./model-candidates";
import { videoMime } from "./types";
import type { ThreadSession } from "./session";
import type { BridgeError, Failure, HandoffContext, HandoffImportPlan, HandoffMetadata, Negotiated, PrepareHandoffParams, ProfileModality, ProfileRef, RunParams, StartTurnParams } from "./types";

export const uncertainWrites = new Set(["run_unresolved", "storage_error", "receipt_too_large", "invalid_result", "deadline_exceeded"]);
export const choices = ["driver", "model", "mode", "provider", "role"] as const;
export type Field = "input" | typeof choices[number];
export type HandoffRequest = {
  input: string;
  prepare: Omit<PrepareHandoffParams, "body" | "context">;
  context?: HandoffContext;
  expected?: "handoff_resume_unverified" | "context_withdrawn";
  // Local recovery only. Neither field belongs to prepare_handoff or start_turn.
  reviewed?: HandoffMetadata & { route?: Omit<HandoffImportPlan, "refs"> };
  editedBody?: string;
};

export function element<K extends keyof HTMLElementTagNameMap>(tag: K, text = "", className = "") {
  const node = document.createElement(tag);
  node.textContent = text;
  node.className = className;
  return node;
}

export const automaticStarHint = t("恒星未指定模型且有多个可用候选时，主模型会根据任务文字节选和候选能力自动选模。首发可能多一次计费请求，不含附件内容。",
  "If the star has no specified model and multiple models qualify, the primary model chooses one using a task excerpt and candidate capabilities. The first turn may cost one extra request. Attachment contents are excluded.");

// An automatic star's preflight model is an example, never a binding.
export interface ProfileChoice {
  ref: ProfileRef;
  label: string;
  automatic: boolean;
  inputs: ProfileModality[];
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
  // A single ordered selection. Omit it when the last item is removed.
  attachment?: MediaDraft[];
  uploadProgress?: string;
  revision?: number;
  sending?: boolean;
  sent?: RunParams & { input: string; previous: string };
  error?: string | { message: string; failure: Failure };
  unresolvedAt?: number;
  cancel?: { run: string; message: string; blocked: boolean; failure?: Failure };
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
  if (code === "handoff_resume_unverified") return t("无法核实原线程末轮，可能已被续写、回退或无法找到。", "Could not verify the last turn. The original thread may have changed, rolled back or become unavailable.");
  if (code === "context_withdrawn") return t("此线程可能已收到撤回的资料，无法抹去外部副本。请核对新线程的资料。", "This thread may have received withdrawn material. External copies cannot be erased. Review the context for a new thread.");
  if (code === "resume_point_missing") return t("缺少可靠的末轮记录，无法确认是否能恢复。", "No reliable last-turn record is available to verify resumption.");
  if (code === "handoff_context_overflow") return t("目标窗口不足，请减少资料或缩短问题。", "The target context window is too small. Select less material or shorten your question.");
  if (code === "handoff_delivery_unconfirmed") return t("投递未知，请核实原回执，勿重发或改投。", "Delivery unknown. Check the original receipt before sending or switching.");
  if (code === "invalid_shared_context") return t("资料已变化或不可共享。请核对授权、选排与全局排除。", "Context changed or cannot be shared. Check access, choices and chat-wide exclusions.");
  if (code === "model_route_failed") return t("自动选模失败，任务未启动。已保留草稿，不会自动重发。选模请求可能已计费。请核对主模型和候选目录。主模型使用 Kimi Code、通用 ACP 或 Antigravity 时，请为恒星指定执行模型。",
    "Automatic selection failed. The task did not start. Your draft is saved and there is no automatic retry. Selection may have been billed. Check the primary model and catalog. For Kimi Code, local ACP commands or Antigravity, choose an execution model for the star.");
  if (code === "resume_unsupported") return t("该程序不支持恢复这段会话。历史已保留，可以选其他模型接手，或新建对话。",
    "The program cannot resume this session. Your history is saved. Switch to another model or start a new conversation.");
  if (code === "runtime_directory_error") return t("无法使用本机 Codex 的运行目录。请检查该目录的访问权限，登录凭据可保持不变。",
    "Codex cannot use its local runtime directory. Check the directory permissions. You can leave your sign-in credentials unchanged.");
  if (code === "official_permission_unavailable") return t("官方 Agent 无法使用所选权限。请核对官方策略。若不允许完全授权，可在「设置 → 提供方 → 编辑实例」中改为「按需审批」。",
    "The official agent could not use the requested permissions. Check its policy. If full access is unavailable, choose Ask for approval under Settings → Providers → Edit instance.");
  if (code === "session_binding_missing") return t("此会话缺少连接身份摘要，历史仅供查看。请点「新对话」继续。",
    "This conversation has no connection fingerprint. History is read-only. Select “New conversation” to continue.");
  if (code === "session_connection_changed") return t("会话已暂停。原连接已删除，或服务地址、实际模型、认证范围已变化。请恢复原连接或新建对话，不会自动重发。",
    "Conversation paused. The original connection was removed or the endpoint, actual model or authentication scope changed. Restore the original connection or start a new conversation. Nothing will resend automatically.");
  if (code === "credential_unavailable") return t("凭据不可用。请在「设置 → 提供方」核对原连接的凭据，进程环境变量优先。",
    "Credentials unavailable. Check the original connection under Settings → Providers. Process environment variables take priority.");
  if (code === "model_unavailable") return t("模型不可用。请在「设置 → 提供方」核对模型和凭据。",
    "Model unavailable. Check the model and credentials under Settings → Providers.");
  if (code === "profile_candidates_exhausted") return t("此模板的首选和备用模型都不可用。请在「恒星与行星」中核对候选顺序，并检查连接和凭据。",
    "The preferred and fallback models for this profile are unavailable. Check candidate order in Stars and planets, then check connections and credentials.");
  if (code === "config_error") return t("配置检查未通过。请核对所选连接的密钥或登录方式，以及已启用功能的配置。",
    "Configuration check failed. Check the key or sign-in method for this connection and the settings for enabled features.");
  return "";
}

export function writeError(error: unknown) {
  if (!error || typeof error !== "object" || !("code" in error)) return { message: String(error), unknown: false };
  const { code, request_id, detail, failure } = error as BridgeError;
  const hint = modelHint(code);
  const receipt = [code, request_id, failure ? undefined : detail].filter(Boolean).join(" · ");
  const message = hint ? hint + "\n" + receipt : receipt;
  return { message, unknown: code === "run_unresolved" };
}

export function rootRoleError(requested?: string, current?: string) {
  if (requested === undefined) return;
  if (current && requested !== current) return t("续轮须沿用当前根任务职责。", "Keep the current root role when resuming.");
  if (requested === "web") return t("web 职责仅供子任务使用。", "The web role is for subtasks only.");
  if (!validBusinessId(requested)) return t("根任务职责 · ", "Root role · ") + businessIdHint;
}

export function antigravityProblem(ack: Negotiated) {
  if (!ack.capabilities.includes("official_local_auth") || !ack.capabilities.includes("turn_selection")) {
    return t("Antigravity CLI 需要 official_local_auth 和 turn_selection，请重新连接。",
      "Antigravity CLI needs official_local_auth and turn_selection. Reconnect.");
  }
}

// An automatically routed star has no fixed target before admission.
export function attachmentTarget(session: ThreadSession, draft: Draft, main?: TurnModel) {
  const { profile, edits } = draft;
  if (profile?.automatic) return {};
  const source = session.root?.selection;
  const driver = profile?.driver ?? edits.driver?.value ?? source?.driver ?? (edits.model ? "native" : main?.driver);
  const model = profile?.model ?? edits.model?.value ?? source?.model ?? main?.model;
  return { driver, provider: model?.includes("/") ? model.split("/", 1)[0] : undefined };
}

export const antigravityImageHint = t("Antigravity Headless 仅支持文本，发送图片请使用支持图片的 ACP 会话。",
  "Antigravity Headless supports text only. Use an image-capable ACP session for images.");

export function attachmentProblem(session: ThreadSession, draft: Draft, item: MediaDraft, main?: TurnModel) {
  const { profile, edits } = draft;
  const video = videoMime(item.file.type);
  if (profile) {
    if (!currentProfile(session, profile)) return t("请重新核对并选用恒星。", "Check and select the star again.");
    if (!profile.inputs.includes(video ? "video" : "image")) return video
      ? t("所选恒星不接受视频。", "The selected star does not accept video.")
      : t("所选恒星不接受图片。", "The selected star does not accept images.");
    if (profile.automatic) return "";
  }
  const source = session.root?.selection;
  const { driver } = attachmentTarget(session, draft, main);
  if (source && (source.driver !== driver || driver !== "native" && edits.model && edits.model.value !== source.model)) {
    return t("换模交接只转交文字。请移除附件，或保留当前绑定。",
      "Handoff transfers text only. Remove the attachment or keep the current binding.");
  }
  if (driver === "antigravity") return antigravityImageHint;
  if (video && driver && driver !== "native") return t("短视频需要支持 videoInput 的 Native Gemini 模型。",
    "Short video requires a Native Gemini model with videoInput.");
  return "";
}

// A continuation inherits its root binding. On a new root Core defaults to
// Native even for an official main model, so supply the catalog binding.
export function nextTurn(session: ThreadSession, draft: Draft, profiled: boolean,
  main?: TurnModel): StartTurnParams | HandoffRequest | string {
  const { connection, workspace, selectedTree, root } = session;
  if (session.workflowTree) return t("群星系统由恒星监督，不能发送普通续轮、选择模型或交接。结束当前轮次不代表群星系统已完成。",
    "A star supervises this workflow. Regular messages, model selection and handoff are unavailable. Ending this turn does not complete the workflow.");
  if (!workspace || connection.status !== "connected") return t("连接后才能发送。", "Connect before sending.");
  if (selectedTree ? !session.caughtUp : session.loading) return t("核实线程和工作区后才能发送。",
    "Verify the conversation and workspace before sending.");
  if (draft.uploadProgress) return draft.uploadProgress;
  if (draft.sending) return t("正在等待启动回执…", "Waiting for the start receipt…");
  if (draft.unresolvedAt !== undefined) return t("请先核实上次发送的结果。", "Verify the last send result first.");
  if (root?.state === "running") return t("当前轮次运行中，结束后可手动发送草稿。", "This turn is active. Send your draft manually once it ends.");
  if (root && root.run_id === draft.sent?.previous) return t("已收到启动回执，正在跟随新轮次…", "Start receipt received. Following the new turn…");

  const { edits, profile, attachment } = draft;
  for (const item of attachment ?? []) {
    const problem = attachmentProblem(session, draft, item, main);
    if (problem) return problem;
  }
  const params: StartTurnParams = { workspace, input: edits.input?.value ?? "" };
  if (attachment && !/\P{White_Space}/u.test(params.input)) params.input = "";
  if (profile) {
    if (!currentProfile(session, profile)) return t("恒星选择已失效，请重新核对并选用，或清除恒星。",
      "Star selection expired. Check and select it again or clear it.");
    if (draft.effort || choices.some(key => edits[key])) return t("恒星模板与手动选择不能同时使用，请先清除选择。",
      "A star profile and manual settings cannot be used together. Clear your selection first.");
    if (!profile.automatic && profile.driver === "antigravity") {
      const error = antigravityProblem(connection.negotiated);
      if (error) return error;
    }
    return { ...params, profile_ref: profile.ref };
  }
  if (selectedTree) params.session_id = selectedTree;
  for (const key of choices) {
    if (!edits[key]) continue;
    if (!connection.negotiated.capabilities.includes("turn_selection")) {
      return t("本次连接不支持轮次选择。请重新连接，或清除选择后使用默认设置。",
        "This connection cannot change turn settings. Reconnect or clear your selection to use the defaults.");
    }
    params[key] = edits[key].value;
  }
  if (!selectedTree && !params.model && main) {
    if (params.driver && params.driver !== main.driver) return t("后端与主模型不符，请选择对应模型或恢复继承。",
      "Driver does not match the main model. Choose a matching model or restore the inherited setting.");
    if (connection.negotiated.capabilities.includes("turn_selection")) {
      params.driver = main.driver;
      params.model = main.model;
      params.provider ??= main.provider;
    } else if (main.driver !== "native") return t("使用官方主模型需要 turn_selection，请重新连接。",
      "The official main model requires turn_selection. Reconnect.");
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
    if (!source && !params.model) return t("请填写 Antigravity CLI 的完整模型引用。", "Enter the full Antigravity CLI model reference.");
  }
  if (params.model) {
    const slash = params.model.indexOf("/");
    const provider = params.model.slice(0, slash);
    const model = params.model.slice(slash + 1);
    if (slash <= 0 || !model || provider.trim() !== provider || model.trim() !== model) {
      return t("请填写完整的 provider/model，前后不要留空格。", "Enter the full provider/model without leading or trailing spaces.");
    }
    if (driver === "antigravity" && (/\p{Cc}/u.test(model) || model.startsWith("-"))) {
      return t("Antigravity CLI 模型名不能以 - 开头或含控制字符。",
        "Antigravity CLI model names cannot start with a hyphen or contain control characters.");
    }
  }
  const ref = params.model ?? source?.model;
  if (draft.effort) {
    const { capabilities } = connection.negotiated;
    if (!capabilities.includes("turn_effort") || !capabilities.includes("turn_selection") || !capabilities.includes("config_catalog")) {
      return t("缺少强度权限，请重连或恢复默认。", "Missing effort permission. Reconnect or restore the default.");
    }
    if (profiled || selectedTree && root?.effort_locked !== false) return t("强度已锁定或未核实，请恢复默认。", "Effort locked or unverified. Restore the default.");
    if (driver !== draft.effort.driver || ref !== draft.effort.model) return t("目标模型已变化，草稿已保留。请重新选择强度。",
      "Target model changed. Your draft is safe. Choose an effort again.");
    params.driver = driver;
    params.model = ref;
    params.effort = draft.effort.value;
  }
  if (params.provider && (params.provider.trim() !== params.provider
    || (ref && params.provider !== ref.split("/", 1)[0]))) {
    return t("提供方须与完整模型引用的前缀一致。", "Provider must match the prefix of the full model reference.");
  }
  const handoff = source && (source.driver !== driver || (driver !== "native" && ref !== source.model));
  if (profiled && source && (mode !== source.requested_mode || (!handoff && ref !== source.model))) {
    return t("此会话沿用已绑定恒星的请求模式，普通续轮须保留当前模型。请清除选择或新建对话。",
      "This conversation uses the star's requested mode. Keep the current model for regular turns. Clear your selection or start a new conversation.");
  }
  if (driver !== "native" && (mode === "plan" || role === "explore" || (!params.mode && source?.effective_mode === "plan"))) {
    return t("该后端不支持严格只读模式，请使用 Native。", "This driver does not support strict read-only mode. Use Native.");
  }
  if (handoff) {
    if (!params.model) return t("切换后端需要交接，请填写目标 provider/model。",
      "Prepare a handoff to switch drivers. Enter the target provider/model.");
    if (!connection.negotiated.capabilities.includes("turn_handoff")) return t("本次连接不支持轮次交接。", "This connection does not support turn handoff.");
    if (root.tree_id !== selectedTree || !source.backend_ref) return t("请在最新根轮结束并核实绑定后准备交接。",
      "Prepare the handoff after the latest root turn ends and the binding is verified.");
    const prepare: HandoffRequest["prepare"] = { workspace, tree_id: selectedTree, driver, model: params.model };
    if (params.provider) prepare.provider = params.provider;
    if (params.mode) prepare.mode = params.mode;
    if (params.effort) prepare.effort = params.effort;
    return { input: params.input, prepare };
  }
  return params;
}
