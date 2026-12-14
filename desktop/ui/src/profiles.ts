import { profile_get, profile_preflight, profiles_list } from "./bridge";
import { openProfileManagement, type ProfileAction } from "./profile-management";
import { profileErrorCodes, profileModelLabels, usesProfileCandidates } from "./profile-types";
import type { ThreadSession } from "./session";
import { element, modelHint } from "./turn";
import type {
  BridgeError, Capability, ConnectionState, ProfileMode, ProfilePermission, ProfilePreflightResult, ProfileRef,
  ProfileScope, ProfileSummary, ProfilesListParams, ProfileV1,
} from "./types";
import "./profiles.css";

const layers = { global: "全局", workspace: "工作区", project: "项目" };
const priority = { global: 0, workspace: 1, project: 2 };
const modes: Record<ProfileMode, string> = { plan: "只读 (plan)", agent: "执行 (agent)" };
const modalities = { text: "文本", image: "图片", video: "视频" };
// Bit order follows driver.Permission, not the canonical JSON sort order.
const permissions: [ProfilePermission, string][] = [
  ["file_write", "写文件"], ["shell", "Shell"], ["mcp", "MCP"], ["task", "子任务"],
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
  supported: "支持文本输入和输出",
  parent_required: "行星需要活动的父调用才能完成预检",
  worktree_checkout_required: "还需检出独立工作目录",
  invalid_selection: "角色或模型选择无效",
  unknown_driver: "后端未注册",
  unknown_provider: "找不到提供方实例",
  unknown_model: "模型未配置",
  unknown_role: "任务角色未声明",
  model_unavailable: modelHint("model_unavailable"),
  profile_candidates_exhausted: modelHint("profile_candidates_exhausted"),
  binding_mismatch: "角色绑定不匹配",
  permission_escalation: "请求超出了允许的权限",
  strict_plan_unsupported: "后端无法强制只读模式",
  permission_unsupported: "后端不支持所需权限",
  approval_unavailable: "审批通道不可用",
  resume_unsupported: "不支持续轮",
  modality_unsupported: "角色或模型不支持本次文本输入和输出",
  task_parent_mismatch: "父调用不匹配",
  tree_depth_limit: "已达任务深度上限",
  tree_node_limit: "已达任务节点上限",
  task_budget_exceeded: "超出任务预算",
  rules_error: "无法合成或投递运行规则",
  worktree_requires_persistent_host: "独立工作目录需要持久 Core",
  worktree_nested_forbidden: "独立工作目录不可嵌套",
  worktree_binding_mismatch: "工作目录绑定不匹配",
  worktree_unresolved: "工作目录状态待核实",
  worktree_invalid_root: "工作目录根路径无效",
  worktree_invalid_repository: "工作目录仓库无效",
  worktree_invalid_base: "检出基准无效",
  worktree_checkout_failed: "工作目录检出失败",
  worktree_unavailable: "工作目录不可用",
  step_limit_unsupported: "不支持指定的步数上限",
  config_error: modelHint("config_error"),
  config_invalid: "配置无效",
  config_unsafe: "配置不符合安全要求",
  config_io_error: "无法读取配置",
  credential_unavailable: "凭据不可用",
};

function supports(connection: ConnectionState, capability: Capability) {
  return connection.status === "connected" && connection.negotiated.major === 1 && connection.negotiated.minor === 7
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
export function createProfileReader(session: ThreadSession, active: () => boolean, watched?: WatchedProfile) {
  const { connection, workspace, generation } = session;
  const current = () => active() && session.connection === connection && session.workspace === workspace
    && supports(connection, "agent_profiles_read");
  const canPreflight = () => current() && !!workspace && supports(connection, "agent_profiles_use");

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
    if (watched && watched.ref.profile_id > (afterId ?? "")
      && (!page.truncated || watched.ref.profile_id <= page.next_after_id)) {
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
    if (usesProfileCandidates(profile) && !supports(connection, "profile_model_candidates")) {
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
    const result = await profile_preflight({ params: { workspace, ref } }).catch((error: BridgeError) => {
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
    const canSelect = () => canPreflight() && supports(connection, "turn_selection")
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
  const message = code === "profile_conflict" || code === "not_found" ? "角色版本已变化或不再可用，请刷新目录后重新选择。"
    : code === "invalid_workspace" ? "请核对工作区路径。"
    : code === "unsupported_command" ? "本次连接不支持此角色声明或操作，请重新连接支持相应能力的 Core。"
    : code === "binding_mismatch" || code === "permission_escalation" ? "角色覆盖或绑定不符合限制。"
    : modelHint(code) || "操作失败，请核对角色和连接后重试。";
  return [message, code, request && /^[0-9a-f]{32}$/.test(request) ? request : ""].filter(Boolean).join(" · ");
}

function source(row: ProfileSummary) {
  const state = row.state === "archived" ? "已归档" : row.shadowed_by ? `已启用 · 被${layers[row.shadowed_by]}遮蔽`
    : row.shadows ? "已启用 · 遮蔽" + row.shadows.map(scope => layers[scope]).join("、") : "已启用";
  return `${layers[row.scope]} · ${state}`;
}

function effects(mask: number) {
  const names = permissions.filter((_, i) => mask & (1 << i)).map(([, name]) => name);
  return `${mask} · ${names.join("、") || "四项全禁"}`;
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

export function profileDescription({ ref, profile }: ProfileDetail) {
  const binding = profile.binding.slot === "default"
    ? profile.kind === "star" ? "默认主模型" : "默认子任务模型，可回退到父模型"
    : element("div", profileModelLabels(profile).join("\n"), "profile-models");
  const revision = element("code", ref.revision);
  revision.tabIndex = 0;
  revision.onfocus = () => window.getSelection()?.selectAllChildren(revision);
  const prompt = element("pre", profile.initial_prompt || "（空）", "profile-prompt");
  prompt.tabIndex = 0;
  const info = fields(
    ["来源", `${layers[ref.scope]} · ${ref.profile_id}`], ["版本", revision],
    ["种类与职责", `${profile.kind === "star" ? "恒星" : "行星"} · ${profile.role}`],
    ["模型绑定", binding], ["请求模式", modes[profile.mode]], ["权限上限", effects(permissionMask(profile))],
    ["工作目录", profile.worktree === "inherit" ? "继承" : "独立检出"],
    ["输入 → 输出", [profile.input_modalities, profile.output_modalities]
      .map(items => items.map(item => modalities[item]).join("、")).join(" → ")],
  );
  const body = element("div", "", "profile-description");
  body.append(info, element("h3", "初始提示词"), prompt);
  return body;
}

export function profileReport(result: ProfilePreflightResult, profile: ProfileV1) {
  const report = element("div", "", "profile-report");
  const state = { allowed: "允许", conditional: "有条件", blocked: "已拒绝" }[result.state];
  const basis = result.basis === "running" ? "运行快照" : "配置预览，首次运行时可能变化";
  report.dataset.state = result.state;
  report.append(element("strong", `${state} · ${basis}`),
    element("p", `${reasons[result.reason]}（${result.reason}）`));
  const selected = result.selection;
  const values: [string, string][] = [["权限上限", effects(result.permission_ceiling)]];
  if (selected) {
    values.push(
      ["后端与实例", `${selected.driver} · ${selected.provider}`], ["模型", selected.model], ["职责", selected.role],
      ["请求 → 生效", `${modes[selected.requested_mode]} → ${modes[selected.effective_mode]}`],
      ["生效权限", effects(selected.effective_permission)],
    );
  }
  report.append(fields(...values));
  if (usesProfileCandidates(profile)) {
    report.append(element("p", "这里只显示 Core 返回的文本预检结果。候选顺序和强度是角色声明，实际使用情况以执行记录为准。"));
  }
  return report;
}

function preview(row: ProfileSummary, reader: ReturnType<typeof createProfileReader>, refresh: () => void) {
  const hint = row.state === "archived" ? "已归档的角色不能预检。"
    : row.shadowed_by ? "此版本已被遮蔽，请在有效列表中核对当前版本。"
    : !reader.workspace ? "请先打开项目，再预检有效版本。"
    : !reader.canPreflight() ? "本次连接不支持角色预检。" : "";
  if (hint) return element("p", hint, "profile-hint");

  const area = element("div");
  const controls = element("div", "", "line profile-check");
  const check = element("button", "预检");
  controls.append(check, element("span", "仅检查文本输入和输出，不启动任务。实际准入以运行时为准。"));
  const output = element("div");
  output.setAttribute("role", "status");
  area.append(controls, output);
  check.onclick = async () => {
    if (!reader.canPreflight() || check.ariaDisabled === "true") return;
    check.ariaDisabled = "true";
    output.textContent = "正在核对有效版本…";
    try {
      const { result, profile } = await reader.preflight(row);
      if (!reader.current()) return;
      output.replaceChildren(profileReport(result, profile));
    } catch (error) {
      if (!reader.current()) return;
      output.replaceChildren(element("p", profileProblem(error), "profile-error"));
      const code = (error as BridgeError)?.code;
      if (code === "profile_conflict" || code === "not_found") {
        check.textContent = "刷新目录";
        check.onclick = () => { if (reader.current()) refresh(); };
      }
    }
    check.ariaDisabled = "false";
  };
  return area;
}

function byId<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

export function createProfiles(session: ThreadSession, watchProfile: WatchProfile) {
  const entry = byId<HTMLButtonElement>("open-profiles");
  const settingsEntry = byId<HTMLButtonElement>("settings-profiles");
  const panel = byId<HTMLDialogElement>("profiles-panel");
  const back = byId<HTMLButtonElement>("profiles-back");
  const close = byId<HTMLButtonElement>("profiles-close");
  const path = byId("profiles-workspace");
  const scopes = panel.querySelectorAll<HTMLInputElement>("input[name=profile-scope]");
  const page = byId("profiles-page");
  const list = byId("profiles-list");
  const detail = byId("profile-detail");
  const refreshButton = byId<HTMLButtonElement>("profiles-refresh");
  const create = element("button", "新建", "quiet profile-create");
  refreshButton.before(create);
  const notice = element("div", "", "line profile-notice");
  const message = element("p");
  message.setAttribute("role", "status");
  message.tabIndex = 0;
  const resume = element("button", "查看操作");
  notice.append(message, resume);
  notice.hidden = resume.hidden = true;
  panel.querySelector("header")!.after(notice);
  const prev = byId<HTMLButtonElement>("profiles-prev");
  const next = byId<HTMLButtonElement>("profiles-next");
  const cursors: (string | undefined)[] = [undefined];
  let index = 0;
  let scope: ProfileScope | undefined;
  let connection: ConnectionState | undefined;
  let workspace = "";
  let pageEpoch = 0;
  let epoch = 0;
  let inspected: ProfileSummary | undefined;
  let selected: (ProfileDetail & { workspace: string; current: () => boolean }) | undefined;
  let management: ReturnType<typeof openProfileManagement> | undefined;
  let returnToSettings: (() => void) | undefined;

  function updateEntry() {
    const read = supports(session.connection, "agent_profiles_read");
    const write = supports(session.connection, "agent_profiles_manage");
    entry.disabled = !read && !write;
    entry.title = session.connection.status !== "connected" ? "请先连接本机 Core。"
      : entry.disabled ? "本次连接不支持角色目录或管理。" : "角色模板";
    const focused = settingsEntry === document.activeElement;
    settingsEntry.disabled = entry.disabled && !management;
    if (focused && settingsEntry.disabled) byId("settings-title").focus();
    byId("settings-profile-state").textContent = management ? "有待核实的角色操作。"
      : entry.disabled ? entry.title : !read ? "仅可新建。" : write ? ""
      : workspace && supports(session.connection, "agent_profiles_use") ? "可查看和预检。" : "仅可查看。";
  }

  function canManage() {
    return scope !== undefined && (scope === "global" || !!workspace)
      && supports(session.connection, "agent_profiles_manage");
  }

  function controls() {
    create.hidden = !canManage();
    create.disabled = !!management;
    detail.querySelectorAll<HTMLButtonElement>(".profile-actions button").forEach(button => {
      button.hidden = !canManage();
      button.disabled = !!management;
    });
  }

  function announce(text: string, pending = false) {
    message.textContent = text;
    notice.hidden = !text;
    resume.hidden = !pending;
    notice.classList.toggle("pending", pending);
  }

  // Reload the physical directory and independently resolve this ID in the
  // effective view. The new winner is informational, never a selection.
  async function refreshed(id: string, summary: string) {
    if (inspected && inspected.profile_id !== id) void load(index, id);
    else refresh();
    announce(summary);
    if (!workspace || !supports(session.connection, "agent_profiles_read")) return;
    const token = pageEpoch;
    const current = () => panel.open && token === pageEpoch && !management && !notice.hidden;
    const reader = createProfileReader(session, current, watchProfile(workspace));
    try {
      const { ref } = await reader.effective(id);
      if (reader.current()) announce(`${summary} 当前生效版本来自${layers[ref.scope]}层 · ${ref.revision.slice(0, 12)}。`);
    } catch (error) {
      if (reader.current()) announce(summary + ((error as BridgeError)?.code === "not_found"
        ? " 当前没有同 ID 的有效角色。" : " 有效版本读取失败，请刷新有效列表。"));
    }
  }

  function manage(action: ProfileAction, trigger: HTMLButtonElement, item?: typeof selected) {
    if (management || !panel.open || !scope || !canManage() || connection?.status !== "connected"
      || connection !== session.connection || workspace !== session.workspace) return;
    if (action !== "create" && (!item || item !== selected || !item.current() || item.ref.scope !== scope
      || item.profile.profile_id !== item.ref.profile_id)) return;
    const token = epoch;
    const owner = connection;
    const layer = scope;
    const target = workspace;
    const original = item && profileRef(item.ref);
    const watched = watchProfile(target);
    const sameDirectory = () => panel.open && layer === scope && owner === connection && owner === session.connection
      && target === workspace && target === session.workspace && canManage();
    const current = () => sameDirectory() && token === epoch
      && (!item || (item === selected && item.current() && sameProfile(item.ref, original!)));
    announce("");
    management = openProfileManagement({
      panel, session, action, scope, workspace, ack: owner.negotiated, item, current, sameDirectory,
      describe: profileDescription, problem: profileProblem,
      suspend(text, focus) {
        announce(text, true);
        updateEntry();
        if (focus) resume.focus();
      },
      onWritten(receipt) {
        // The draft can outlive the panel that initiated this write.
        if (!watched || receipt.profile_id !== watched.ref.profile_id) return;
        const ref = watched.ref;
        const replaced = receipt.scope === ref.scope && (receipt.state !== "active" || receipt.revision !== ref.revision);
        const shadowed = receipt.state === "active" && priority[receipt.scope] > priority[ref.scope];
        if (replaced || shadowed) watched.invalidate();
      },
      finish(reload, focus, result) {
        const returnFocus = focus || notice.contains(document.activeElement);
        management = undefined;
        updateEntry();
        controls();
        announce("");
        if (!panel.open) return;
        if (result && sameDirectory()) void refreshed(result.profile_id, result.summary);
        else if (current()) {
          if (reload) refresh();
          else return trigger.focus();
        }
        if (returnFocus) (refreshButton.disabled ? close : refreshButton).focus();
      },
    });
    controls();
  }

  create.onclick = () => manage("create", create);
  resume.onclick = () => management?.resume();

  function actions(item: NonNullable<typeof selected>) {
    if (!scope && supports(session.connection, "agent_profiles_manage")) {
      return element("p", `切到「${layers[item.ref.scope]}」可管理此版本。`, "profile-hint");
    }
    const bar = element("div", "", "line profile-actions");
    if (!canManage()) return bar;
    function add(action: ProfileAction, text: string) {
      const button = element("button", text);
      button.disabled = !!management;
      button.onclick = () => manage(action, button, item);
      bar.append(button);
    }
    add("save", "编辑");
    if (item.profile.state === "active") add("archive", "归档…");
    else add("restore", "恢复…");
    add("delete", "永久删除…");
    return bar;
  }

  function resetSelection(row?: ProfileSummary) {
    inspected = row;
    selected = undefined;
    return ++epoch;
  }

  async function inspect(row: ProfileSummary, button: HTMLButtonElement) {
    if (!panel.open || !list.contains(button)) return;
    if (!management) announce("");
    const token = resetSelection(row);
    const reader = createProfileReader(session, () => panel.open && token === epoch, watchProfile(workspace));
    list.querySelector("[aria-current]")?.removeAttribute("aria-current");
    button.setAttribute("aria-current", "true");
    detail.scrollTop = 0;
    detail.replaceChildren(element("p", "正在读取角色详情…", "profile-hint"));
    detail.focus();
    try {
      const item = await reader.get(row, scope);
      if (!reader.current()) return;
      selected = { ...item, workspace, current: reader.current };
      detail.replaceChildren(element("h3", item.profile.display_name, "profile-name"),
        element("p", source(row), "profile-hint"), actions(selected), preview(row, reader, refresh), profileDescription(item));
    } catch (error) {
      if (reader.current()) detail.replaceChildren(element("p", profileProblem(error), "profile-error"));
    }
  }

  function rowButton(row: ProfileSummary) {
    const item = element("li");
    const button = element("button", "", "quiet");
    button.append(element("span", row.display_name), element("code", row.profile_id),
      element("span", source(row)), element("code", row.revision.slice(0, 12)));
    button.title = `${row.profile_id}\n${row.revision}`;
    button.value = row.profile_id;
    if (inspected && sameProfile(row, inspected)) button.setAttribute("aria-current", "true");
    button.onclick = () => void inspect(row, button);
    item.append(button);
    return item;
  }

  function resetPage(position: number, readable: boolean, hint: string) {
    if (!management) announce("");
    resetSelection();
    index = position;
    cursors.length = index + 1;
    const focused = document.activeElement;
    if (focused === prev || focused === next || list.contains(focused) || detail.contains(focused)) {
      (readable ? refreshButton : close).focus();
    }
    prev.disabled = next.disabled = true;
    refreshButton.disabled = !readable;
    controls();
    list.replaceChildren();
    list.scrollTop = detail.scrollTop = 0;
    detail.replaceChildren(element("p", "选择角色查看详情", "profile-name"), element("p", hint, "profile-hint"));
  }

  function listedButton(id: string) {
    return Array.from(list.querySelectorAll("button")).find(button => button.value === id);
  }

  async function load(position: number, writtenId?: string) {
    if (!panel.open) return;
    // Browsing another row retires its detail read, not a pending page refresh.
    const token = ++pageEpoch;
    const reader = createProfileReader(session, () => panel.open && token === pageEpoch, watchProfile(workspace));
    const hint = !workspace ? "打开项目后可查看工作区、项目和有效角色。"
      : !scope && supports(session.connection, "agent_profiles_manage") ? "切到全局、工作区或项目，可新建和管理该层的角色。"
      : scope === "project" ? "项目角色可随 Git 分享，请勿包含凭据或本机配置。"
      : "同名角色优先使用项目层，其次为工作区和全局。归档只撤下所在层。";
    if (!writtenId) resetPage(position, reader.current(), hint);
    if (!reader.current()) {
      page.textContent = "目录不可用";
      detail.textContent = canManage() ? "本次连接仅支持新建角色，不能读取或修改已有角色。" : entry.title;
      return;
    }
    page.textContent = "正在读取…";
    try {
      const result = await reader.list(scope, cursors[index]);
      if (!reader.current()) return;
      cursors.length = index + 1;
      if (result.truncated) cursors.push(result.next_after_id);
      next.disabled = !result.truncated;
      const focused = document.activeElement;
      const focusId = focused instanceof HTMLButtonElement && list.contains(focused) ? focused.value : "";
      const scroll = list.scrollTop;
      list.replaceChildren(...result.profiles.map(rowButton));
      list.scrollTop = scroll;
      if (focusId) (listedButton(focusId) ?? refreshButton).focus({ preventScroll: true });
      // A truncated page cannot prove that a row pushed past its end is gone.
      if (inspected && !list.querySelector("[aria-current]")
        && (!result.truncated || inspected.profile_id <= result.next_after_id)) {
        resetSelection();
        if (detail.contains(focused)) detail.focus({ preventScroll: true });
        detail.replaceChildren(element("p", profileProblem({ code: "profile_conflict" }), "profile-error"));
      }
      page.textContent = `第 ${index + 1} 页 · ${result.profiles.length} 项`;
      if (!result.profiles.length) detail.replaceChildren(element("p", "本页没有角色。"), element("p", hint, "profile-hint"));
    } catch (error) {
      if (!reader.current()) return;
      page.textContent = `第 ${index + 1} 页读取失败`;
      if (writtenId) {
        const stale = listedButton(writtenId);
        if (stale === document.activeElement) refreshButton.focus({ preventScroll: true });
        stale?.parentElement!.remove();
        return;
      }
      const retry = element("button", "重试本页");
      retry.onclick = () => void load(position);
      detail.replaceChildren(element("p", profileProblem(error), "profile-error"), retry);
    }
    prev.disabled = !index;
  }

  function refresh() {
    void load(0);
  }

  function begin() {
    if (entry.disabled) close.focus();
    path.textContent = path.title = workspace || "未打开项目";
    scope = workspace && supports(session.connection, "agent_profiles_read") ? undefined : "global";
    scopes.forEach(input => {
      input.disabled = entry.disabled || (!workspace && input.value !== "global")
        || (!input.value && !supports(session.connection, "agent_profiles_read"));
      input.checked = input.value === (scope ?? "");
    });
    refresh();
  }

  function dismiss(goBack = false) {
    const returning = returnToSettings;
    returnToSettings = undefined;
    pageEpoch++;
    resetSelection();
    panel.close();
    list.replaceChildren();
    detail.replaceChildren();
    if (goBack && returning) returning();
    else if (document.activeElement === document.body) (returning || entry.disabled ? byId("open-settings") : entry).focus();
  }

  function open(onBack?: () => void) {
    if ((entry.disabled && !management) || panel.open) return;
    returnToSettings = onBack;
    back.hidden = !onBack;
    panel.showModal();
    begin();
    if (management) resume.focus();
    else panel.querySelector<HTMLInputElement>("input:checked")!.focus();
  }
  entry.onclick = () => open();
  back.onclick = () => dismiss(true);
  close.onclick = () => dismiss();
  panel.oncancel = event => {
    event.preventDefault();
    dismiss(true);
  };
  scopes.forEach(input => {
    input.onchange = () => {
      scope = (input.value || undefined) as ProfileScope | undefined;
      refresh();
    };
  });
  refreshButton.onclick = refresh;
  prev.onclick = () => void load(index - 1);
  next.onclick = () => void load(index + 1);
  list.onkeydown = event => {
    if (!(event.target instanceof HTMLButtonElement) || event.isComposing) return;
    const item = event.target.parentElement!;
    const to = event.key === "ArrowDown" ? item.nextElementSibling : event.key === "ArrowUp" ? item.previousElementSibling
      : event.key === "Home" ? list.firstElementChild : event.key === "End" ? list.lastElementChild : null;
    if (!to) return;
    event.preventDefault();
    to.querySelector("button")!.focus();
  };

  function update() {
    if (connection === session.connection && workspace === session.workspace) return;
    connection = session.connection;
    workspace = session.workspace;
    updateEntry();
    if (panel.open) begin();
    management?.update();
  }

  return { open, update, refresh, get scope() { return scope; }, get selected() { return selected; } };
}
