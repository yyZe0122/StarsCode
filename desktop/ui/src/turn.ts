import { supportsMethod, videoMime } from "./protocol-helpers";
import { businessIdHint, validBusinessId } from "./business-id";
import { t } from "./i18n";
import type { MediaDraft } from "./media-input";
import type { TurnModel } from "./model-candidates";
import type { EffortSource } from "./official-effort";
import { maxInputBytes, maxSystemPromptBytes } from "./types";
import { validWorkflowModel } from "./workflow-types";
import { cleanedWorktreeHint, type ThreadSession } from "./session";
import type { BridgeError, Failure, HandoffContext, HandoffImportPlan, HandoffMetadata, HandoffSelection, Negotiated, PermissionRuleSummary, PrepareHandoffParams, ProfileModality, ProfileRef, RunParams, StartTurnParams } from "./types";

export const uncertainWrites = new Set(["run_unresolved", "storage_error", "receipt_too_large", "invalid_result", "deadline_exceeded"]);
export const handoffStatus = {
  pending: t("等待交接回执", "Handoff pending"),
  unconfirmed: t("交接投递未确认", "Handoff unconfirmed"),
  applied: t("交接已生效", "Handoff applied"),
};

export function handoffBinding(state: keyof typeof handoffStatus) {
  return handoffStatus[state] + (state === "applied" ? t(" · 使用目标绑定", " · Target binding")
    : t(" · 仍用原绑定", " · Source binding"));
}

export const verifyHandoff = t("请核实原回执，勿重发或改投。", "Check the original receipt. Do not resend or switch targets.");
export const resumeCheckUnavailable = t("切回时，此后端无法核实原线程末轮。",
  "This driver cannot verify the last turn when switching back to the original thread.");
export const candidateAdvice = t("请在「群星 → 角色」中核对首选和备用模型，并检查连接和凭据。",
  "Check preferred and fallback models in Stars → Roles, then check connections and credentials.");
export const choices = ["driver", "model", "provider", "role"] as const;
export type Field = "input" | typeof choices[number];
export type HandoffRequest = {
  input: string;
  prepare: Omit<PrepareHandoffParams, "body" | "context">;
  context?: HandoffContext;
  expected?: "handoff_resume_unverified" | "handoff_history_unverified" | "context_withdrawn" | "resume_unavailable";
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
  effort?: string;
  ack: Negotiated;
  workspace: string;
  invalid?: boolean;
}

export type TurnOverrides = Pick<StartTurnParams, "system_prompt" | "subagent_model" | "skip_history_media">;

export function overrides({ system_prompt, subagent_model, skip_history_media }: TurnOverrides): TurnOverrides {
  return { ...(system_prompt !== undefined && { system_prompt }), ...(subagent_model && { subagent_model }),
    ...(skip_history_media && { skip_history_media }) };
}

const encoder = new TextEncoder();
export function textProblem(input: string) {
  if (/\p{Cs}/u.test(input)) return t("正文包含无效 Unicode 字符。", "The message contains invalid Unicode.");
  const bytes = encoder.encode(input).length;
  return bytes > maxInputBytes ? t(`正文为 ${bytes} 字节，请缩短到 1 MiB 以内。`,
    `Message is ${bytes} bytes. Shorten it to 1 MiB or less.`) : "";
}

export function overrideProblem(value: TurnOverrides) {
  if (value.system_prompt !== undefined && (/\p{Cs}/u.test(value.system_prompt)
    || encoder.encode(value.system_prompt).length > maxSystemPromptBytes)) {
    return t("临时提示词须为有效的 UTF-8，最多 128 KiB。", "Use valid UTF-8 up to 128 KiB for the temporary prompt.");
  }
  if (value.subagent_model && !validWorkflowModel(value.subagent_model)) {
    return t("临时子任务模型须填写完整的 provider/model。", "Enter a complete provider/model for the temporary subtask model.");
  }
  return "";
}

export interface Draft extends TurnOverrides {
  edits: Partial<Record<Field, { value: string }>>;
  effort?: { driver: string; model: string; value: string; source?: EffortSource };
  takeover?: boolean;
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
  if (supportsMethod(ack, "config_catalog") && supportsMethod(ack, "start_turn")) return ack;
}

export function currentProfile(session: ThreadSession, profile: ProfileChoice) {
  return !profile.invalid && !session.selectedTree && profile.workspace === session.workspace
    && profile.ack === profileAck(session);
}

export function permissionSummary(rules: PermissionRuleSummary) {
  const summary = rules.denied_tools ? t("禁用工具 ", "Blocked tools ") + rules.denied_tools.split(",").join(", ")
    : rules.restricted ? t("有拒绝或审批规则", "Deny or approval rules apply")
    : rules.sha256 === "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
      ? t("无自定义权限规则", "No custom permission rules") : t("权限规则仅含放行项", "Permission rules only grant access");
  return summary + " · SHA-256 " + rules.sha256.slice(0, 12);
}

export function modelHint(code?: string) {
  if (code === "worktree_cleaned") return cleanedWorktreeHint;
  if (code === "invalid_result" || code === "protocol_error") return t("无法核实 Core 的响应。请重新连接后核对会话状态。",
    "Could not verify the Core response. Reconnect and check the conversation status.");
  if (code === "permission_escalation") return t("当前实例或角色限制了此操作。请核对实例设置和角色权限。",
    "The instance or role restricts this action. Check its settings and permissions.");
  if (code === "handoff_resume_unverified") return t("无法核实原线程末轮，可能已被续写、回退或无法找到。", "Could not verify the last turn. The original thread may have changed, rolled back or become unavailable.");
  if (code === "handoff_history_unverified") return t("上次交接已送达 Codex。原线程历史未通过核验，已停止续写。请勿重发原问题，核对资料后可确认新开线程。", "Codex received the handoff. History verification failed, so this thread cannot continue. Do not resend the original question. Review the context before confirming a new thread.");
  if (code === "context_withdrawn") return t("此线程可能已收到撤回的资料，无法抹去外部副本。请核对新线程的资料。", "This thread may have received withdrawn material. External copies cannot be erased. Review the context for a new thread.");
  if (code === "resume_point_missing") return t("缺少可靠的末轮记录，无法确认是否能恢复。", "No reliable last-turn record is available to verify resumption.");
  if (code === "resume_unavailable") return t("本轮未发送。无法恢复原会话，即使继续使用同一模型，也须新开后端线程。",
    "Nothing was sent. The original session cannot resume. Even the same model needs a new backend thread.");
  if (code === "handoff_context_overflow") return t("目标窗口不足，请减少资料或缩短问题。", "The target context window is too small. Select less material or shorten your question.");
  if (code === "handoff_not_sent") return t("交接在发送前失败，请重新预览并确认。", "The handoff failed before sending. Preview and confirm again.");
  if (code === "handoff_delivery_unconfirmed") return handoffStatus.unconfirmed + t("。", ". ") + verifyHandoff;
  if (code === "invalid_shared_context") return t("资料已变化或不可共享。请核对授权、选排与全局排除。", "Context changed or cannot be shared. Check access, choices and chat-wide exclusions.");
  if (code === "model_route_failed") return t("自动选模失败，任务未启动。已保留草稿，不会自动重发。选模请求可能已计费。请核对主模型和候选目录。主模型使用 Kimi Code、通用 ACP 或 Antigravity 时，请为恒星指定执行模型。",
    "Automatic selection failed. The task did not start. Your draft is saved and there is no automatic retry. Selection may have been billed. Check the primary model and catalog. For Kimi Code, local ACP commands or Antigravity, choose an execution model for the star.");
  if (code === "resume_unsupported") return t("该程序不支持恢复这段会话。历史已保留，可以选其他模型接手，或新建对话。",
    "The program cannot resume this session. Your history is saved. Switch to another model or start a new conversation.");
  if (code === "runtime_directory_error") return t("无法使用本机 Codex 的运行目录。请检查该目录的访问权限，登录凭据可保持不变。",
    "Codex cannot use its local runtime directory. Check the directory permissions. You can leave your sign-in credentials unchanged.");
  if (code === "official_permission_unavailable") return t("官方后端无法落实所选权限或自定义规则。请核对连接的权限上限和官方策略，或改用 Native。",
    "The official driver cannot enforce the selected permissions or custom rules. Check connection limits and official policy, or use Native.");
  if (code === "session_binding_missing" || code === "session_connection_changed") return t("原连接已删除、变更或无法核实。草稿已保留，可选择新模型接手历史。",
    "The original connection changed or cannot be verified. Your draft is safe. Choose a model to take over the history.");
  if (code === "credential_unavailable") return t("凭据不可用。请在「设置 → 模型与连接」核对原连接的凭据，进程环境变量优先。",
    "Credentials unavailable. Check the original connection under Settings → Models & connections. Process environment variables take priority.");
  if (code === "model_unavailable") return t("模型不可用。请在「设置 → 模型与连接」核对模型和凭据。",
    "Model unavailable. Check the model and credentials under Settings → Models & connections.");
  if (code === "profile_candidates_exhausted") return t("角色候选已耗尽。", "Role candidates exhausted. ") + candidateAdvice;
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

export function rootRoleError(requested?: string, handoffRole?: string) {
  if (requested === undefined) return;
  if (requested === "web") return t("web 职责仅供子任务使用。", "The web role is for subtasks only.");
  if (!validBusinessId(requested)) return t("主任务职责 · ", "Main task role · ") + businessIdHint;
  if (handoffRole && requested !== handoffRole) return t("交接须保留当前职责。请将切换职责和交接分两轮进行。",
    "Handoff keeps the current role. Change the role and hand off in separate turns.");
}

// A previous explore turn alone does not make the template read-only.
export function requiresPlan(draft: Draft, source: HandoffSelection | undefined, profiled: boolean) {
  return (draft.edits.role?.value ?? source?.role) === "explore" || draft.profile?.effectiveMode === "plan"
    || profiled && (source?.requested_mode === "plan" || source?.effective_mode === "plan" && source.role !== "explore");
}

export function antigravityProblem(ack: Negotiated) {
  if (!(ack?.mode === "persistent") || !ack.capabilities.includes("core")) {
    return t("Antigravity CLI 需要持久模式和 core 权限，请重新连接。",
      "Antigravity CLI needs persistent mode and core access. Reconnect.");
  }
}

// An automatically routed star has no fixed target before admission.
export function attachmentTarget(session: ThreadSession, draft: Draft, main?: TurnModel) {
  const { profile, edits } = draft;
  if (profile?.automatic && !edits.model) return {};
  const source = session.root?.selection;
  const driver = edits.driver?.value ?? profile?.driver ?? source?.driver ?? (edits.model ? "native" : main?.driver);
  const model = edits.model?.value ?? profile?.model ?? source?.model ?? main?.model;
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
    if (profile.automatic && !edits.model) return "";
  }
  const source = session.root?.selection;
  const { driver } = attachmentTarget(session, draft, main);
  if (source && (source.driver !== driver || (draft.takeover || driver !== "native") && edits.model && edits.model.value !== source.model)) {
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
  main?: TurnModel, replaceSame = false): StartTurnParams | HandoffRequest | string {
  const { connection, workspace, selectedTree, root } = session;
  if (session.worktreeCleaned) return cleanedWorktreeHint;
  if (session.workflowTree) return t("群星系统由恒星监督，不能发送普通续轮、选择模型或交接。结束当前轮次不代表群星系统已完成。",
    "A star supervises this workflow. Regular messages, model selection and handoff are unavailable. Ending this turn does not complete the workflow.");
  if (!workspace || connection.status !== "connected") return t("连接后才能发送。", "Connect before sending.");
  if (selectedTree ? !session.caughtUp : session.loading) return t("核实线程和工作区后才能发送。",
    "Verify the conversation and workspace before sending.");
  if (draft.uploadProgress) return draft.uploadProgress;
  if (draft.sending) return t("正在等待启动回执…", "Waiting for the start receipt…");
  if (draft.unresolvedAt !== undefined) return t("请先核实上次发送的结果。", "Verify the last send result first.");
  if (root?.state === "running") return t("本轮进行中，可排队或保留草稿。", "Turn in progress. Queue a message or keep the draft.");
  if (root && root.run_id === draft.sent?.previous) return t("已收到启动回执，正在跟随新轮次…", "Start receipt received. Following the new turn…");

  const { edits, profile, attachment } = draft;
  for (const item of attachment ?? []) {
    const problem = attachmentProblem(session, draft, item, main);
    if (problem) return problem;
  }
  const params: StartTurnParams = { workspace, input: edits.input?.value ?? "", ...overrides(draft) };
  const problem = textProblem(params.input) || overrideProblem(draft);
  if (problem) return problem;
  if (attachment && !/\P{White_Space}/u.test(params.input)) params.input = "";
  if (profile) {
    if (!currentProfile(session, profile)) return t("恒星选择已失效，请重新核对并选用，或清除恒星。",
      "Star selection expired. Check and select it again or clear it.");
    params.profile_ref = profile.ref;
  } else if (!selectedTree) {
    // Only a new unprofiled root needs an explicit default. On continuation
    // Core renews ordinary access or reapplies the frozen template ceiling.
    const explore = edits.role?.value === "explore";
    params.permission_tier = explore ? "plan" : "full";
    params.mode = explore ? "plan" : "agent";
  }
  if (selectedTree) params.session_id = selectedTree;
  for (const key of choices) {
    if (!edits[key]) continue;
    if (!connection.negotiated.capabilities.includes("core")) {
      return t("本次连接不支持轮次选择。请重新连接，或清除选择后使用默认设置。",
        "This connection cannot change turn settings. Reconnect or clear your selection to use the defaults.");
    }
    params[key] = edits[key].value;
  }
  if (!selectedTree && !profile && !params.model && main) {
    if (params.driver && params.driver !== main.driver) return t("后端与主模型不符，请选择对应模型或恢复继承。",
      "Driver does not match the main model. Choose a matching model or restore the inherited setting.");
    if (connection.negotiated.capabilities.includes("core")) {
      params.driver = main.driver;
      params.model = main.model;
      params.provider ??= main.provider;
    } else if (main.driver !== "native") return t("使用官方主模型需要 core，请重新连接。",
      "The official main model requires core. Reconnect.");
  }

  const source = root?.selection;
  const binding = source ?? (profile?.automatic ? undefined : profile);
  const driver = params.driver ?? (params.model && !source ? "native" : binding?.driver ?? "native");
  const ref = params.model ?? binding?.model;
  const replace = replaceSame && !draft.takeover && !profiled && !root?.effort_locked && source?.driver === driver && ref === source.model;
  const handoff = source && (replace || source.driver !== driver || ((draft.takeover || driver !== "native") && ref !== source.model));
  const roleError = rootRoleError(params.role, handoff ? source.role : undefined);
  if (roleError) return roleError;
  if (driver === "antigravity") {
    const error = antigravityProblem(connection.negotiated);
    if (error) return error;
    if (!ref) return t("请填写 Antigravity CLI 的完整模型引用。", "Enter the full Antigravity CLI model reference.");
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
  if (draft.effort) {
    const { capabilities } = connection.negotiated;
    if (!capabilities.includes("core") || !capabilities.includes("profiles")) {
      return t("缺少强度权限，请重连或恢复默认。", "Missing effort permission. Reconnect or restore the default.");
    }
    if (selectedTree && root?.effort_locked !== false) return t("强度已锁定或未核实，请恢复默认。", "Effort locked or unverified. Restore the default.");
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
  if (driver !== "native" && requiresPlan(draft, source, profiled)) {
    return t("该后端不支持严格只读模式，请使用 Native。", "This driver does not support strict read-only mode. Use Native.");
  }
  if (draft.takeover && !handoff) return t("请选择不同的模型接手历史。", "Choose a different model for the handoff.");
  if (handoff) {
    if (!params.model) return t("切换后端需要交接，请填写目标 provider/model。",
      "Prepare a handoff to switch drivers. Enter the target provider/model.");
    if (!connection.negotiated.capabilities.includes("core")) return t("本次连接不支持轮次交接。", "This connection does not support turn handoff.");
    if (root.tree_id !== selectedTree || !source.backend_ref) return t("请在最新轮次结束并核实绑定后准备交接。",
      "Prepare the handoff after the latest turn ends and the binding is verified.");
    const prepare: HandoffRequest["prepare"] = { workspace, tree_id: selectedTree, driver, model: params.model, ...overrides(params) };
    if (params.provider) prepare.provider = params.provider;
    if (params.effort) prepare.effort = params.effort;
    return { input: params.input, prepare, ...(replace && { expected: "resume_unavailable" }) };
  }
  return params;
}
