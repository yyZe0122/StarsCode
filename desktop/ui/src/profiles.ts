import { validMainConnection, supportsMethod } from "./protocol-helpers";
import { compareBusinessIds } from "./business-id";
import { t, locale } from "./i18n";
import { failureCapsule, failureOf } from "./failure";
import { profile_get, profile_preflight, profiles_list } from "./bridge";
import { budgetText } from "./model-budget";
import type { ProfileDraft } from "./profile-editor";
import { openProfileManagement, type ProfileAction } from "./profile-management";
import { existingPreset, kindNames, limits, presets } from "./profile-presets";
import { profileErrorCodes, profileModelLabels, usesProfileCandidates } from "./profile-types";
import { select } from "./provider-editor";
import type { ThreadSession } from "./session";
import { element, modelHint } from "./turn";
import type {
  BridgeError, Capability, ConnectionState, ProfileKind, ProfileMode, ProfilePermission, ProfilePreflightResult, ProfileRef,
  ProfileScope, ProfileSummary, ProfilesListParams, ProfilesListResult, ProfileV1,
} from "./types";
import { presetLockKey, workflowPresets } from "./workflow-presets";
import { nextWorkflowId } from "./workflow-fields";
import type { createWorkflowStart } from "./workflow-start";
import { ownsResource } from "./workflow-workspace";
import { createStarsDirectory, type RowView } from "./stars-directory";
import "./profiles.css";

export const layers = { global: t("全局", "Global"), workspace: t("工作区", "Workspace"), project: t("项目", "Project") };
const priority = { global: 0, workspace: 1, project: 2 };
const modes: Record<ProfileMode, string> = { plan: t("只读 (plan)", "Read-only (plan)"), agent: t("执行 (agent)", "Execute (agent)") };
const modalities = { text: t("文本", "Text"), image: t("图片", "Image"), video: t("视频", "Video") };
// Bit order follows driver.Permission, not the canonical JSON sort order.
const permissions: [ProfilePermission, string][] = [
  ["file_write", t("写文件", "Write files")], ["shell", "Shell"], ["mcp", "MCP"], ["task", t("分派子任务", "Delegate subtasks")],
];

function permissionMask(profile: ProfileV1) {
  return permissions.reduce((bits, [key], i) => profile.permission_ceiling.includes(key) ? bits | (1 << i) : bits, 0);
}

function matchesDeclaration(profile: ProfileV1, result: ProfilePreflightResult) {
  if (result.permission_ceiling !== permissionMask(profile)) return false;
  const selected = result.selection;
  if (!selected) return true;
  if (selected.role !== profile.role || selected.requested_mode !== profile.mode) return false;
  // Preflight reports a model, not a candidate index or an effort override.
  return profile.binding.slot === "default" || [profile.binding, ...(profile.fallbacks ?? [])]
    .some(b => b.driver === selected.driver && b.model === selected.model);
}

const reasons: Record<ProfilePreflightResult["reason"], string> = {
  supported: t("支持文本输入和输出", "Supports text input and output"),
  parent_required: t("行星需要正在执行的父任务才能完成预检", "Planets need an active parent task to complete preflight"),
  worktree_checkout_required: t("还需检出独立工作目录", "An isolated worktree must still be checked out"),
  invalid_selection: t("模板或模型选择无效", "Invalid template or model selection"),
  unknown_driver: t("后端未注册", "Driver not registered"),
  unknown_provider: t("找不到提供方实例", "Provider instance not found"),
  unknown_model: t("模型未配置", "Model not configured"),
  unknown_role: t("任务职责未声明", "Task role not declared"),
  model_unavailable: modelHint("model_unavailable"),
  profile_candidates_exhausted: modelHint("profile_candidates_exhausted"),
  binding_mismatch: t("模板绑定不匹配", "Template binding mismatch"),
  permission_escalation: t("请求超出了允许的权限", "Requested permissions exceed the allowed limits"),
  strict_plan_unsupported: t("后端无法强制只读模式", "The driver cannot enforce read-only mode"),
  permission_unsupported: t("后端不支持所需权限", "The driver does not support the required permissions"),
  official_permission_unavailable: t("官方后端无法落实权限策略", "The official driver cannot enforce the permission policy"),
  approval_unavailable: t("审批通道不可用", "Approval channel unavailable"),
  resume_unsupported: t("不支持续轮", "Further turns are unsupported"),
  modality_unsupported: t("模板或模型不支持本次文本输入和输出", "The template or model does not support this text input and output"),
  task_parent_mismatch: t("父任务执行记录不匹配", "Parent execution mismatch"),
  tree_depth_limit: t("已达任务深度上限", "Task depth limit reached"),
  tree_node_limit: t("已达任务节点上限", "Task node limit reached"),
  task_budget_exceeded: t("超出任务预算", "Task budget exceeded"),
  rules_error: t("无法合成或投递运行规则", "Cannot combine or deliver runtime rules"),
  worktree_requires_persistent_host: t("独立工作目录需要持久 Core", "Isolated worktrees require a persistent Core"),
  worktree_nested_forbidden: t("独立工作目录不可嵌套", "Isolated worktrees cannot be nested"),
  worktree_binding_mismatch: t("工作目录绑定不匹配", "Working directory binding mismatch"),
  worktree_unresolved: t("工作目录状态待核实", "Working directory status needs verification"),
  worktree_invalid_root: t("工作目录根路径无效", "Invalid working directory root"),
  worktree_invalid_repository: t("工作目录仓库无效", "Invalid repository in the working directory"),
  worktree_invalid_base: t("检出基准无效", "Invalid checkout base"),
  worktree_checkout_failed: t("工作目录检出失败", "Worktree checkout failed"),
  worktree_unavailable: t("工作目录不可用", "Working directory unavailable"),
  step_limit_unsupported: t("不支持指定的步数上限", "The specified step limit is unsupported"),
  config_error: modelHint("config_error"),
  config_invalid: t("配置无效", "Invalid configuration"),
  config_unsafe: t("配置不符合安全要求", "Unsafe configuration"),
  config_io_error: t("无法读取配置", "Cannot read configuration"),
  credential_unavailable: t("凭据不可用", "Credentials unavailable"),
};

function supportsManagement(connection: ConnectionState) {
  return connection.status === "connected" && supportsMethod(connection.negotiated, "profile_save");
}

function supports(connection: ConnectionState, capability: Capability) {
  return connection.status === "connected" && validMainConnection(connection.negotiated)
    && connection.negotiated.capabilities.includes(capability);
}

// A summary contains display and layering metadata that must never enter a ref.
export function profileRef({ scope, profile_id, revision }: ProfileRef): ProfileRef {
  return { scope, profile_id, revision };
}

export function sameProfile(a: ProfileRef, b: ProfileRef) {
  return a.scope === b.scope && a.profile_id === b.profile_id && a.revision === b.revision;
}

// Apply only to results for one known ID, never to a failed directory page.
export function profileRejected(code?: string) {
  return code === "profile_conflict" || code === "not_found" || code === "profile_invalid"
    || code === "profile_unsafe" || code === "binding_mismatch" || code === "permission_escalation";
}

export interface ProfileDetail {
  ref: ProfileRef;
  profile: ProfileV1;
}

type WatchedProfile = { ref: ProfileRef; invalidate: () => void };
export type WatchProfile = (workspace: string) => WatchedProfile | undefined;

// Bind one page or choice to its owner. The caller retires active on changes
// to its selection, draft or dialog, including a switch away and back.
export function createProfileReader(session: ThreadSession, active: () => boolean, watched?: WatchedProfile, workspace = session.workspace) {
  const { connection, workspace: origin, generation } = session;
  const current = () => active() && session.connection === connection && session.workspace === origin
    && supports(connection, "profiles");
  const canPreflight = () => current() && !!workspace && supports(connection, "profiles");

  function target(scope?: ProfileScope): ProfilesListParams {
    if (!current()) throw { code: "unsupported_command" };
    if (workspace) return scope ? { workspace, scope } : { workspace };
    if (scope === "global") return { scope };
    throw { code: "invalid_workspace" };
  }

  async function list(scope?: ProfileScope, afterId?: string) {
    const params = target(scope);
    if (afterId !== undefined) params.after_id = afterId;
    const page = await profiles_list({ params });
    if (!current()) throw { code: "instance_changed" };
    // Only the covered ID range can establish absence. A physical row can
    // identify a higher winner's scope without disclosing its revision.
    if (watched && compareBusinessIds(watched.ref.profile_id, afterId ?? "") > 0
      && (!page.truncated || compareBusinessIds(watched.ref.profile_id, page.next_after_id) <= 0)) {
      const { ref } = watched;
      const row = page.profiles.find(item => item.profile_id === ref.profile_id);
      if (!row || row.state === "archived") {
        if (!scope || scope === ref.scope) watched.invalidate();
      } else if (row.shadowed_by ? row.shadowed_by !== ref.scope : !sameProfile(row, ref)) watched.invalidate();
    }
    return page;
  }

  async function read(profile_id: string, scope?: ProfileScope): Promise<ProfileDetail> {
    const choice = watched?.ref.profile_id === profile_id ? watched : undefined;
    const result = await profile_get({ params: { ...target(scope), profile_id } }).catch((error: BridgeError) => {
      if (current() && choice && (!scope || scope === choice.ref.scope) && profileRejected(error?.code)) choice.invalidate();
      throw error;
    });
    if (!current()) throw { code: "instance_changed" };
    const { profile } = result;
    if (usesProfileCandidates(profile) && !supports(connection, "profiles")) {
      throw { code: "unsupported_command" };
    }
    const ref = { scope: result.scope, profile_id: profile.profile_id, revision: result.revision };
    if (ref.profile_id !== profile_id || (scope ? ref.scope !== scope : profile.state !== "active")) {
      throw { code: "profile_conflict" };
    }
    if (choice) {
      const higher = profile.state === "active" && priority[ref.scope] > priority[choice.ref.scope];
      const changed = profile.state !== "active" || !sameProfile(choice.ref, ref);
      if (changed && (!scope || scope === choice.ref.scope || higher)) choice.invalidate();
    }
    return { ref, profile };
  }

  // Physical reads also serve graph editing, including planets and media roles.
  async function get(selected: ProfileRef, scope?: ProfileScope): Promise<ProfileDetail> {
    const ref = profileRef(selected);
    if (scope !== undefined && scope !== ref.scope) throw { code: "profile_conflict" };
    const item = await read(ref.profile_id, scope);
    if (!sameProfile(ref, item.ref)) throw { code: "profile_conflict" };
    return item;
  }

  async function preflight(selected: ProfileRef) {
    if (!canPreflight()) throw { code: "unsupported_command" };
    // A physical row can still exist after a higher layer takes precedence.
    const { ref, profile } = await get(selected);
    if (!canPreflight()) throw { code: "instance_changed" };
    const choice = watched && sameProfile(watched.ref, ref) ? watched : undefined;
    const result = await profile_preflight({ params: { workspace, ref, include_budget: true } }).catch((error: BridgeError) => {
      if (current() && profileRejected(error?.code)) choice?.invalidate();
      throw error;
    });
    if (!canPreflight()) throw { code: "instance_changed" };
    if (!sameProfile(result.ref, ref)) throw { code: "profile_conflict" };
    if (!matchesDeclaration(profile, result)) {
      choice?.invalidate();
      throw { code: "invalid_result" };
    }
    if (result.state !== "allowed") choice?.invalidate();
    const canSelect = () => canPreflight() && supports(connection, "core")
      && session.generation === generation && !session.selectedTree && sameProfile(result.ref, ref)
      && profile.kind === "star" && profile.worktree === "inherit" && result.state === "allowed";
    return { ref, profile, result, canSelect };
  }
  return { current, workspace, list, get, effective: (id: string) => read(id), canPreflight, preflight };
}

const safeCodes = new Set<string>(profileErrorCodes);
export function profileProblem(error: unknown) {
  const failure = error as BridgeError | null;
  const code = failure && safeCodes.has(failure.code) ? failure.code : "command_failed";
  const request = failure?.request_id;
  const message = code === "profile_conflict" || code === "not_found" ? t("模板版本已变化或不再可用，请刷新目录后重新选择。",
    "The template version changed or is unavailable. Refresh the catalog and select it again.")
    : code === "invalid_workspace" ? t("请核对工作区路径。", "Check the workspace path.")
    : code === "unsupported_command" ? t("本次连接不支持此模板声明或操作，请重新连接支持相应能力的 Core。",
      "This connection does not support this template or action. Connect to a Core with the required capabilities.")
    : code === "binding_mismatch" || code === "permission_escalation" ? t("模板覆盖或绑定不符合限制。", "The template override or binding violates the restrictions.")
    : modelHint(code) || t("操作失败，请核对模板和连接后重试。", "The action failed. Check the template and connection before retrying.");
  return [message, code, request && /^[0-9a-f]{32}$/.test(request) ? request : ""].filter(Boolean).join(" · ");
}

function source(row: ProfileSummary) {
  const state = row.state === "archived" ? t("已归档", "Archived") : row.shadowed_by ? (locale === "zh-CN"
    ? `已启用 · 被${layers[row.shadowed_by]}遮蔽`
    : `Active · Overridden by ${layers[row.shadowed_by]}`)
    : row.shadows ? t("已启用 · 遮蔽", "Active · Overrides ") + row.shadows.map(scope => layers[scope]).join(t("、", ", ")) : t("已启用", "Active");
  return `${layers[row.scope]} · ${state}`;
}

const originLabel = t("群星预设来源", "Workflow preset");
const unmarked = t("未标注", "Unmarked");

function presetName(item: ProfileSummary | ProfileV1) {
  return workflowPresets.find(preset => preset.key === item.workflow_preset)?.name ?? unmarked;
}

// Filter summaries only. Core can return short pages to fit the frame budget.
// Look one match ahead, then resume after the last displayed ID.
export async function profileDirectoryPage(list: (after?: string) => Promise<ProfilesListResult>,
  filter: string, after?: string, kind = ""): Promise<ProfilesListResult> {
  if (!filter && !kind) return list(after);
  const profiles: ProfileSummary[] = [];
  for (;;) {
    const page = await list(after);
    for (const row of page.profiles) {
      if (filter && (row.workflow_preset ?? "unmarked") !== filter) continue;
      if (kind && (kind === "archived" ? row.state !== "archived" : row.kind !== kind || row.state !== "active")) continue;
      if (profiles.length === 50) return { profiles, truncated: true, next_after_id: profiles.at(-1)!.profile_id };
      profiles.push(row);
    }
    if (!page.truncated) return { profiles, truncated: false };
    after = page.next_after_id;
  }
}

function permissionNames(mask: number) {
  const names = permissions.filter((_, i) => mask & (1 << i)).map(([, name]) => name);
  return names.join(t("、", ", ")) || t("四项全禁", "All four denied");
}

export function effects(mask: number) {
  return `${mask} · ${permissionNames(mask)}`;
}

function fields(...pairs: [string, string | HTMLElement][]) {
  const list = element("dl", "", "fields");
  for (const [name, value] of pairs) {
    const item = element("dd");
    if (typeof value === "string") item.textContent = value;
    else item.append(value);
    list.append(element("dt", name), item);
  }
  return list;
}

function technicalDetails(...pairs: Parameters<typeof fields>) {
  const details = element("details");
  details.append(element("summary", t("技术细节", "Technical details")), fields(...pairs));
  return details;
}

export function profileDescription({ ref, profile }: ProfileDetail) {
  const binding = profile.binding.slot === "default"
    ? profile.kind === "star" ? t("自动分配 · 主模型在首发时选择", "Automatic · Chosen by the main model at launch") : t("自动分配 · 上级模型在首次分派时选择", "Automatic · Chosen by the parent on first dispatch")
    : element("div", profileModelLabels(profile).join("\n"), "profile-models");
  const revision = element("code", ref.revision);
  revision.tabIndex = 0;
  revision.onfocus = () => window.getSelection()?.selectAllChildren(revision);
  const prompt = element("pre", profile.initial_prompt || t("（空）", "(Empty)"), "profile-prompt");
  prompt.tabIndex = 0;
  const mask = permissionMask(profile);
  const info = fields(
    [t("来源", "Source"), layers[ref.scope]],
    [originLabel, presetName(profile) + (profile.workflow_preset
      ? t("（仅为来源声明，请核对当前配置和权限）", " (declared origin only, check current settings and permissions)") : "")],
    [t("种类与职责", "Kind and role"), `${profile.kind === "star" ? t("恒星", "Star") : t("行星", "Planet")} · ${profile.role}`],
    [t("模型绑定", "Model binding"), binding], [t("请求模式", "Requested mode"), modes[profile.mode]], [t("权限上限", "Permission limits"), permissionNames(mask)],
    [t("工作目录", "Working directory"), profile.worktree === "inherit" ? t("继承", "Inherited") : t("独立检出", "Isolated worktree")],
    [t("输入 → 输出", "Input → Output"), [profile.input_modalities, profile.output_modalities]
      .map(items => items.map(item => modalities[item]).join(t("、", ", "))).join(" → ")],
  );
  const body = element("div", "", "profile-description");
  body.append(info, technicalDetails([t("角色 ID", "Profile ID"), element("code", ref.profile_id)],
    [t("完整版本", "Full revision"), revision], [t("权限上限掩码", "Permission ceiling mask"), String(mask)]),
    element("h3", t("初始提示词", "Initial prompt")), prompt);
  return body;
}

export function profileReport(result: ProfilePreflightResult, profile: ProfileV1) {
  const report = element("div", "", "profile-report");
  const state = { allowed: t("允许", "Allowed"), conditional: t("有条件", "Conditional"), blocked: t("已拒绝", "Blocked") }[result.state];
  const basis = result.basis === "running" ? t("运行快照", "Running snapshot") : t("配置预览，首次运行时可能变化", "Configuration preview, subject to change on first use");
  report.dataset.state = result.state;
  report.append(element("strong", `${state} · ${basis}`), element("p", reasons[result.reason]));
  if (result.failure) report.append(failureCapsule(result.failure));
  const selected = result.selection;
  const values: [string, string][] = [[t("权限上限", "Permission limits"), permissionNames(result.permission_ceiling)]];
  const technical: [string, string][] = [[t("原因码", "Reason code"), result.reason],
    [t("权限上限掩码", "Permission ceiling mask"), String(result.permission_ceiling)]];
  if (selected) {
    values.push(
      [t("后端", "Driver"), selected.driver], [t("模型", "Model"), selected.model], [t("职责", "Role"), selected.role],
      [t("请求 → 生效", "Requested → Effective"), `${modes[selected.requested_mode]} → ${modes[selected.effective_mode]}`],
      [t("生效权限", "Effective permissions"), permissionNames(selected.effective_permission)],
    );
    technical.push([t("实例 ID", "Instance ID"), selected.provider],
      [t("生效权限掩码", "Effective permission mask"), String(selected.effective_permission)]);
  }
  if (result.budget) values.push([t("预选预算（Token）", "Preselected budget (tokens)"), budgetText(result.budget)]);
  report.append(fields(...values), technicalDetails(...technical));
  if (usesProfileCandidates(profile)) {
    report.append(element("p", t("这里只显示 Core 返回的文本预检结果。候选顺序和强度是模板声明，实际使用情况以执行记录为准。",
      "These are Core’s text preflight results. The template specifies model order and effort. Check the execution history to see what was used.")));
  }
  return report;
}

function preview(row: ProfileSummary, reader: ReturnType<typeof createProfileReader>, refresh: () => void) {
  const hint = row.state === "archived" ? t("已归档的模板不能预检。", "Archived templates cannot run preflight.")
    : row.shadowed_by ? t("此版本已被遮蔽，请在有效列表中核对当前版本。",
      "Another version overrides this one. Check the Effective list for the current version.")
    : !reader.workspace ? t("请先打开项目，再预检有效版本。", "Open a project before running preflight on the effective version.")
    : !reader.canPreflight() ? t("本次连接不支持模板预检。", "This connection does not support template preflight.") : undefined;
  if (hint !== undefined) return element("p", hint, "profile-hint");

  const area = element("div");
  const controls = element("div", "", "line profile-check");
  const check = element("button", t("刷新预检", "Refresh preflight"));
  controls.append(check, element("span", t("仅检查文本输入和输出，不启动任务。实际准入以运行时为准。",
    "Checks text input and output only. No task will start. Core checks eligibility at runtime.")));
  const output = element("div");
  output.setAttribute("role", "status");
  area.append(controls, output);
  async function run() {
    if (!reader.canPreflight() || check.ariaDisabled === "true") return;
    check.ariaDisabled = "true";
    output.textContent = t("正在核对有效版本…", "Checking the effective version…");
    try {
      const { result, profile } = await reader.preflight(row);
      if (!reader.current()) return;
      output.replaceChildren(profileReport(result, profile));
    } catch (error) {
      if (!reader.current()) return;
      output.replaceChildren(element("p", profileProblem(error), "profile-error"));
      const failure = failureOf(error);
      if (failure) output.append(failureCapsule(failure));
      const code = (error as BridgeError)?.code;
      if (code === "profile_conflict" || code === "not_found") {
        check.textContent = t("刷新目录", "Refresh catalog");
        check.onclick = () => { if (reader.current()) refresh(); };
      }
    }
    check.ariaDisabled = "false";
  }
  check.onclick = run;
  void run();
  return area;
}

function byId<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

type QuickRole = (kind: ProfileKind, scope: ProfileScope, trigger: HTMLButtonElement, ref?: ProfileRef,
  saved?: (ref: ProfileRef) => void, node?: { copy: boolean; current(): boolean }) => void;
const quickEditors = new WeakMap<ThreadSession, QuickRole>();

export function editRole(session: ThreadSession, ...args: Parameters<QuickRole>) {
  quickEditors.get(session)!(...args);
}

export function createProfiles(session: ThreadSession, watchProfile: WatchProfile,
  direct: ReturnType<typeof createWorkflowStart>["direct"], roleUsage: () => void) {
  const entry = byId<HTMLButtonElement>("manage-profiles");
  const panel = byId("profiles-panel");
  const detail = byId("profile-detail");
  const library = byId("profile-library");
  const kinds = ["star", "planet"] as const;
  const origin = select({ "": t("全部来源", "All origins"), unmarked, ...Object.fromEntries(workflowPresets.map(p => [p.key, p.name])) });
  origin.setAttribute("aria-label", originLabel);
  origin.title = originLabel;
  const notice = element("div", "", "line profile-notice");
  const message = element("p");
  message.setAttribute("role", "status");
  message.tabIndex = 0;
  const resume = element("button", t("查看操作", "View action"));
  notice.append(message, resume);
  notice.hidden = resume.hidden = true;
  panel.prepend(notice);
  let connection: ConnectionState | undefined;
  let workspace = "";
  let epoch = 0;
  let selected: (ProfileDetail & { current: () => boolean }) | undefined;
  let management: ReturnType<typeof openProfileManagement> | undefined;
  let libraryScope: ProfileScope = "global";
  const canManage = () => connection === session.connection && workspace === session.workspace && supportsManagement(session.connection);
  const directory = createStarsDirectory<ProfileSummary>(session, {
    kind: "profiles", panel, direct, filter: origin, canWrite: canManage, busy: () => !!management, switchTo,
    async page(scope, after, current) {
      const reader = createProfileReader(session, current, watchProfile(workspace));
      const page = await reader.list(scope, after);
      if (page.truncated !== !!page.next_after_id) throw { code: "protocol_error" };
      for (const row of page.profiles) {
        if (!row.kind && row.state === "active") row.kind = (await reader.get(row, scope)).profile.kind;
      }
      return { rows: page.profiles, next: page.next_after_id };
    },
    open: (row, button, mode) => switchTo(() => void inspect(row, button, mode)),
    menu(scope, trigger) {
      const disabled = canManage() ? "" : t("需要角色管理权限。", "Role management access required.");
      return [
        ...kinds.map(kind => ({ label: newTitle(kind), disabled,
          run: () => switchTo(() => manage("create", trigger, undefined, { kind }, scope)) })),
        { label: t("内置角色预设", "Built-in role presets"), run: () => switchTo(() => void loadLibrary(scope)) },
      ];
    },
    changed(row, receipt) {
      const watched = watchProfile(workspace);
      if (watched?.ref.profile_id === row.profile_id && (!receipt || receipt.scope === watched.ref.scope
          || receipt.state === "active" && priority[receipt.scope] > priority[watched.ref.scope])) watched.invalidate();
      if (!library.hidden) void loadLibrary(libraryScope);
    },
    clear,
  });

  function updateEntry() {
    const read = supports(session.connection, "profiles");
    const write = supportsManagement(session.connection);
    entry.disabled = !read && !write && !management;
    entry.title = session.connection.status !== "connected" ? t("请先连接本机 Core。", "Connect to the local Core first.")
      : entry.disabled ? t("本次连接不支持管理或查看恒星与行星。", "This connection cannot manage or view stars and planets.") : t("恒星与行星模板", "Star and planet templates");
    byId<HTMLButtonElement>("settings-ceiling").disabled = entry.disabled;
    byId("settings-profile-state").textContent = management ? t("有待核实的模板操作。", "A template action needs verification.")
      : entry.disabled ? entry.title : !read ? t("仅可新建。", "Create only.") : write ? ""
      : workspace && supports(session.connection, "profiles") ? t("可查看和预检。", "View and run preflight.") : t("仅可查看。", "View only.");
  }

  function announce(text: string, pending = false) {
    message.textContent = text;
    notice.hidden = !text;
    resume.hidden = !pending;
    notice.classList.toggle("pending", pending);
  }

  function clear() {
    ++epoch;
    selected = undefined;
    directory.select();
    detail.hidden = false;
    library.hidden = true;
    library.replaceChildren();
    detail.replaceChildren(element("h3", t("选择恒星或行星", "Choose a star or planet")),
      element("p", workspace ? t("从左侧选择角色，或在「新建」中使用内置角色预设。", "Select a role or choose a built-in preset under New.")
        : t("未打开项目，可在此管理全局角色。", "No project open. Manage global roles here."), "profile-hint"));
    const usage = element("button", t("角色用量", "Role usage"), "quiet");
    usage.onclick = roleUsage;
    detail.append(usage);
  }

  function switchTo(next: () => void) {
    if (panel.hidden || directory.busy) return;
    if (!management) return next();
    const original = workspace;
    const owner = connection;
    management.leave(() => {
      if (original === workspace && owner === connection && !management) next();
    });
  }

  function manage(action: ProfileAction, trigger: HTMLButtonElement, item?: typeof selected, draft?: ProfileDraft,
    scope: ProfileScope = item?.ref.scope ?? "global") {
    if (management || directory.busy || panel.hidden || !canManage() || connection?.status !== "connected") return;
    if (action !== "create" && (!item || item !== selected || !item.current() || item.ref.scope !== scope
        || item.profile.profile_id !== item.ref.profile_id)) return;
    if (item && direct.locks.has(presetLockKey(workspace, scope, "profile", item.ref.profile_id))) {
      return announce(t("请先核实角色写入回执。", "Verify the pending role write first."));
    }
    const token = epoch;
    const owner = connection;
    const target = workspace;
    const original = item && profileRef(item.ref);
    const watched = watchProfile(target);
    const sameDirectory = () => !panel.hidden && owner === connection && target === workspace && canManage();
    const current = () => sameDirectory() && token === epoch
      && (!item || (item === selected && item.current() && sameProfile(item.ref, original!)));
    announce("");
    management = openProfileManagement({
      panel, session, action, scope, workspace, ack: owner.negotiated, item, current, sameDirectory,
      pending: id => direct.locks.has(presetLockKey(target, scope, "profile", id)),
      draft: draft ?? { kind: item!.profile.kind },
      describe: profileDescription, problem: profileProblem,
      suspend(text, focus) {
        announce(text, true);
        updateEntry();
        if (focus) resume.focus();
      },
      onWritten(receipt) {
        if (!watched || receipt.profile_id !== watched.ref.profile_id) return;
        const ref = watched.ref;
        const replaced = receipt.scope === ref.scope && (receipt.state !== "active" || receipt.revision !== ref.revision);
        const shadowed = receipt.state === "active" && priority[receipt.scope] > priority[ref.scope];
        if (replaced || shadowed) watched.invalidate();
      },
      finish(reload, focus, result) {
        management = undefined;
        updateEntry();
        announce("");
        if (panel.hidden) return;
        if (result && sameDirectory()) announce(result.summary);
        if (reload && ownsResource(target, scope, workspace) && session.allows("profile_get")) {
          void directory.reload(directory.active);
          if (!library.hidden) void loadLibrary(libraryScope);
        }
        if (focus) (trigger.isConnected ? trigger : directory.search).focus({ preventScroll: true });
      },
    });
  }

  function newTitle(kind: ProfileKind) {
    return kind === "star" ? t("新建恒星", "New star") : t("新建行星", "New planet");
  }
  function createButton(kind: ProfileKind, scope: ProfileScope) {
    const button = element("button", newTitle(kind), "quiet");
    button.onclick = event => {
      if (event.detail <= 1 && button.isConnected) manage("create", button, undefined, { kind }, scope);
    };
    return button;
  }

  async function loadLibrary(scope: ProfileScope) {
    const token = ++epoch;
    selected = undefined;
    directory.select();
    libraryScope = scope;
    library.hidden = false;
    detail.hidden = true;
    const current = () => !panel.hidden && !library.hidden && epoch === token;
    const reader = createProfileReader(session, current, watchProfile(workspace));
    const heading = element("div", "", "line");
    const title = element("h3", t("预设库", "Presets"));
    const reload = element("button", t("刷新", "Refresh"), "quiet");
    reload.onclick = () => void loadLibrary(scope);
    const layer = select(workspace ? layers : { global: layers.global });
    layer.setAttribute("aria-label", t("保存范围", "Save in"));
    layer.value = scope;
    layer.onchange = () => void loadLibrary(layer.value as ProfileScope);
    heading.append(title, layer, reload);
    const hint = element("p", !canManage() ? t("当前连接只能浏览。", "This connection is read-only.")
      : scope === "project" ? t("项目角色可随 Git 分享，仅供手选或群星使用。", "Project roles can be shared via Git and used manually or in workflows.")
      : t("同名角色保留原配置，也可从当前预设另建角色。", "Keep saved roles with matching names or create a separate role from the current preset."), "profile-hint");
    hint.prepend(t("预设默认关闭，自动分配模型。", "Presets start disabled with automatic models. "));
    const status = element("p", "", "profile-hint");
    status.setAttribute("role", "status");
    const groups = element("div");
    library.replaceChildren(heading, hint, status, groups);
    library.scrollTop = 0;
    const rows: ProfileSummary[] = [];
    function render() {
      for (const kind of kinds) {
        const section = element("section");
        const heading = element("div", "", "line");
        heading.append(element("h4", kindNames[kind]));
        if (canManage()) heading.append(createButton(kind, scope));
        const grid = element("div", "", "profile-preset-grid");
        for (const preset of presets.filter(p => p.kind === kind)) {
          const row = existingPreset(preset, rows);
          const card = element("article");
          card.append(element("strong", preset.name), element("span", preset.prompt),
            element("span", preset.role + " · " + (preset.permissions.length ? limits(preset.permissions) : t("只读", "Read-only"))));
          if (row) {
            const action = element("button", t("查看已有配置", "View saved role"), "quiet");
            card.append(element("bdi", row.display_name + " · " + row.profile_id), element("span", source(row)), action);
            action.onclick = event => {
              if (event.detail > 1 || !reader.current() || management) return;
              void inspect(row, action, "select");
            };
          }
          if (canManage()) {
            const action = element("button", row ? t("从预设另建…", "Create from preset…") : t("启用预设…", "Enable preset…"), "quiet");
            action.onclick = event => {
              if (event.detail > 1 || !current()) return;
              const name = nextWorkflowId(preset.name, rows.map(item => item.profile_id));
              manage("create", action, undefined, { kind, preset: { ...preset, name } }, scope);
            };
            card.append(action);
          }
          grid.append(card);
        }
        section.append(heading, grid);
        groups.append(section);
      }

    }
    if (!reader.current()) {
      status.textContent = canManage() ? t("无法读取已有角色。仅可按新 ID 创建，冲突时不会覆盖。", "Saved roles are not readable. Only unused IDs can be created. Conflicts never overwrite a file.") : entry.title;
      render();
      return;
    }
    status.textContent = t("正在核对本层角色…", "Checking roles in this scope…");
    try {
      // Summaries only. A name or an archived file on a later page must
      // still be treated as existing. Read its body only on explicit open.
      let after: string | undefined;
      do {
        const result = await reader.list(scope, after);
        if (!reader.current()) return;
        if (result.truncated && compareBusinessIds(result.next_after_id, after ?? "") <= 0) throw { code: "protocol_error" };
        rows.push(...result.profiles);
        after = result.next_after_id;
      } while (after);
      status.textContent = "";
      render();
    } catch (error) {
      if (reader.current()) {
        status.className = "profile-error";
        status.textContent = profileProblem(error);
      }
    }
  }
  resume.onclick = () => management?.resume();

  async function inspect(row: ProfileSummary, button: HTMLButtonElement, mode: RowView) {
    const token = ++epoch;
    selected = undefined;
    if (!management) announce("");
    library.hidden = true;
    library.replaceChildren();
    detail.hidden = false;
    directory.select(row);
    const reader = createProfileReader(session, () => !panel.hidden && token === epoch, watchProfile(workspace));
    detail.scrollTop = 0;
    detail.replaceChildren(element("p", t("正在读取角色…", "Loading role…"), "profile-hint"));
    try {
      const item = await reader.get(row, row.scope);
      if (!reader.current()) return;
      if (item.profile.state !== row.state || row.kind && item.profile.kind !== row.kind ||
          item.profile.workflow_preset !== row.workflow_preset) throw { code: "profile_conflict" };
      const choice = selected = { ...item, current: reader.current };
      const actions = element("div", "", "line profile-actions");
      const edit = element("button", t("编辑", "Edit"));
      edit.onclick = () => manage("save", edit, choice);
      const restore = element("button", t("恢复启用…", "Reactivate…"));
      restore.onclick = () => manage("restore", restore, choice);
      const locked = direct.locks.has(presetLockKey(workspace, row.scope, "profile", row.profile_id));
      if (canManage() && !locked) {
        actions.append(edit);
        if (row.state === "archived") actions.append(restore);
      }
      const usage = element("button", t("角色用量", "Role usage"), "quiet");
      usage.onclick = roleUsage;
      actions.append(usage);
      const description = profileDescription(item);
      description.querySelector("details")!.open = mode === "source";
      detail.replaceChildren(element("h3", item.profile.display_name, "profile-name"), element("p", source(row), "profile-hint"),
        actions, description, preview(row, reader, () => void directory.reload(row)));
      if (mode === "source") description.querySelector("summary")!.focus();
      if (!locked && (mode === "edit" || mode === "restore")) manage(mode === "edit" ? "save" : "restore", button, choice);
    } catch (error) {
      if (reader.current()) detail.replaceChildren(element("p", profileProblem(error), "profile-error"));
    }
  }

  function open(target?: ProfileScope | ProfileSummary) {
    panel.hidden = false;
    switchTo(() => {
      clear();
      directory.reset(typeof target === "object" ? target.scope : target);
      if (typeof target === "object") void inspect(target, entry, canManage() ? "edit" : "select");
      else if (target) void loadLibrary(target);
      else directory.search.focus();
    });
  }

  function update() {
    if (connection === session.connection && workspace === session.workspace) return;
    connection = session.connection;
    workspace = session.workspace;
    updateEntry();
    if (!panel.hidden) {
      clear();
      directory.reset();
    }
    management?.update();
  }

  // Quick edits use the same writer, receipt lock and revision guards as the directory.
  quickEditors.set(session, async (kind, layer, trigger, ref, saved, node) => {
    if (directory.busy || ref && direct.locks.has(presetLockKey(session.workspace, layer, "profile", ref.profile_id))) return;
    if (management) {
      const pending = panel.querySelector<HTMLDialogElement>("dialog[open]");
      if (pending) {
        entry.click();
        pending.focus();
      } else management.resume();
      return;
    }
    const { workspace, generation, connection } = session;
    if (connection.status !== "connected" || !session.allows("profile_save")) return;
    const sameDirectory = () => session.workspace === workspace && session.connection === connection && generation === session.generation;
    const current = () => sameDirectory() && !management && trigger.isConnected && (!node || node.current());
    const watch = watchProfile(workspace);
    trigger.disabled = true;
    let item: ProfileDetail | undefined;
    try {
      if (ref) {
        item = await createProfileReader(session, current, watch).get(ref, layer);
        if (item.profile.state !== "active" || item.profile.kind !== kind) throw { code: "profile_conflict" };
      }
    } catch (error) {
      if (current()) trigger.textContent = profileProblem(error);
      return;
    } finally {
      trigger.disabled = false;
    }
    if (!current()) return;
    // A copy borrows only the verified declaration. No original ref or
    // revision enters the creation path, including after a conflict.
    const draft: ProfileDraft = { kind, quick: true,
      ...(trigger.dataset.roleDraft && { draftId: trigger.dataset.roleDraft }) };
    if (node?.copy && item) {
      draft.copy = item.profile;
      item = undefined;
    }
    let written: ProfileRef | undefined;
    const editor = openProfileManagement({
      session, panel: document.body, action: item ? "save" : "create", scope: layer, workspace,
      pending: id => direct.locks.has(presetLockKey(workspace, layer, "profile", id)),
      ack: connection.negotiated, item, draft, sameDirectory,
      current: sameDirectory, describe: profileDescription, problem: profileProblem,
      suspend(text) { announce(text, true); updateEntry(); },
      onWritten(receipt) {
        if (receipt.profile_id === watch?.ref.profile_id) watch.invalidate();
        if (receipt.state !== "active") return;
        written = profileRef(receipt);
        // A late receipt can rebind the original node, but must never reopen
        // the agent's role picker over whatever the user is doing now.
        if (node && current()) saved?.(written);
      },
      finish(_reload, _focus, result) {
        management = undefined;
        announce("");
        updateEntry();
        if (!panel.hidden) void directory.reload(directory.active);
        if (current()) trigger.focus();
        if (result && written && current()) saved?.(written);
      },
    });
    management = editor;
    updateEntry();
  });

  function refresh() {
    if (directory.busy) return;
    void directory.reload(management ? undefined : directory.active);
    if (!management && !library.hidden) void loadLibrary(libraryScope);
  }
  return { open, update, refresh, get scope() { return directory.scope; }, get selected() { return selected; } };
}
