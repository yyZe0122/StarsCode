import { supportsMethod } from "./protocol-helpers";
import { businessIdHint, setupBusinessIdInput, validBusinessId } from "./business-id";
import type { WriteGuard } from "./bridge";
import { t } from "./i18n";
import { profileModels } from "./profile-models";
import { developmentPermissions, kindNames, officialAccessHint, permissionCheckHint, permissionNames, permissionPlans, type ProfilePreset } from "./profile-presets";
import { input, label, select } from "./provider-editor";
import { createRoleChoice, type RoleDraft } from "./role-choice";
import { element } from "./turn";
import type {
  ProfileKind, ProfileModality, ProfilePermission, ProfileScope, ProfileV1,
} from "./types";
import "./profile-editor.css";

const modalities = { text: t("文本", "Text"), image: t("图片", "Image"), video: t("视频", "Video") };

function row(...items: HTMLElement[]) {
  const node = element("div", "", "profile-editor-row");
  node.append(...items);
  return node;
}

function text(value = "", rows = 1, placeholder = "") {
  const field = element("textarea");
  field.rows = rows;
  field.placeholder = placeholder;
  field.spellcheck = false;
  field.autocomplete = "off";
  field.value = value;
  // A textarea exposes LF even for a lone CR. Keep unedited source text intact.
  let shown = field.value;
  return {
    field, read: () => field.value === shown ? value : field.value,
    clear() { field.value = shown = value = ""; },
  };
}

function checks<T extends string>(title: string, names: Record<T, string>, selected: T[]) {
  const group = element("fieldset", "", "profile-editor-checks");
  group.append(element("legend", title));
  const items = (Object.keys(names) as T[]).map(key => {
    const box = element("input");
    box.type = "checkbox";
    box.checked = selected.includes(key);
    const choice = element("label");
    choice.append(box, names[key]);
    group.append(choice);
    return { key, box };
  });
  return { group, first: items[0].box, items, read: () => items.filter(item => item.box.checked).map(item => item.key).sort() };
}

// A preset has no revision and never participates in editing or restoring a file.
export interface ProfileDraft extends RoleDraft {
  kind: ProfileKind;
  quick?: boolean;
  preset?: ProfilePreset;
}

export function createProfileEditor(scope: ProfileScope, saved: ProfileV1 | undefined, draft: ProfileDraft,
  restoring: boolean, guard: WriteGuard) {
  const { ack } = guard;
  const fields = element("fieldset", "", "profile-editor");
  const preset = saved ? undefined : draft.preset;
  const id = input(saved?.profile_id ?? preset?.name);
  setupBusinessIdInput(id);
  id.readOnly = !!saved;
  let customId = !!saved;
  const name = text(saved?.display_name ?? preset?.name);
  name.field.oninput = () => {
    if (!customId) id.value = /[\r\n]/.test(name.read()) ? "" : name.read();
  };
  id.oninput = () => { customId = true; };
  const kind = select(kindNames);
  kind.value = saved?.kind ?? draft.kind;
  kind.disabled = !!draft.quick;
  const prompt = text(saved?.initial_prompt ?? preset?.prompt, 4, t("可留空", "Optional"));
  const mode = select({ plan: t("只读 · plan", "Read-only · plan"), agent: t("执行 · agent", "Execute · agent") });
  const initialMode = saved?.mode ?? (preset && !preset.permissions.length ? "plan" : "agent");
  mode.value = initialMode;
  const worktree = select({ inherit: t("继承工作目录", "Inherit working directory"), isolated: t("独立检出", "Isolated worktree") });
  worktree.value = saved?.worktree ?? "inherit";
  const initialGrants = saved?.permission_ceiling ?? preset?.permissions ?? developmentPermissions(draft.kind, false);
  const ceiling = checks<ProfilePermission>(t("权限上限", "Permission limits"), permissionNames, initialGrants);
  const { defaults, ...executionPlans } = permissionPlans;
  const plan = select({ ...(saved || preset ? { defaults: saved ? t("保留已保存的权限", "Use saved permissions") : defaults } : {}), ...executionPlans,
    readonly: t("Native 只读", "Native read-only") });
  plan.value = saved || preset ? "defaults" : "native";
  const accessHint = element("p", "", "profile-editor-warning");
  accessHint.setAttribute("role", "status");
  const inputs = checks<ProfileModality>(t("输入", "Input"), modalities, saved?.input_modalities ?? ["text"]);
  const outputs = checks<ProfileModality>(t("输出", "Output"), modalities, saved?.output_modalities ?? ["text"]);
  const state = select({ archived: t("停用 · 归档", "Disabled · Archived"), active: t("启用", "Enabled") });
  state.value = restoring ? "active" : saved?.state ?? "active";
  state.disabled = !!saved;
  const advanced = element("details");
  const access = element("div", "", "profile-permissions");
  const restrictions = element("p", "", "profile-editor-warning");
  const error = element("p", "", "profile-error");
  error.setAttribute("role", "alert");
  error.hidden = true;
  let role = saved?.role ?? preset?.role ?? "general";
  let switchedExplorer = false;
  let generation = 0;
  let closed = false;
  const current = () => !closed && !fields.disabled && guard.current();
  const requirements = () => ({
    role, kind: kind.value as ProfileKind, initial_prompt: prompt.read(), mode: mode.value as ProfileV1["mode"],
    permission_ceiling: ceiling.read(), worktree: worktree.value as ProfileV1["worktree"],
  });
  const roleChoice = createRoleChoice({
    ack, owner: draft, current, value: () => role, allowWeb: () => kind.value === "planet",
    onPick(value) {
      if (!current() || value === "web" && kind.value !== "planet") return;
      role = value;
      switchedExplorer = false;
      plan.value = "custom";
      if (value === "explore") mode.value = "plan";
      change();
    },
  });
  const roleField = element("div", "", "profile-role");
  roleField.append(element("span", t("职责", "Role")), roleChoice.root);
  const roleHint = element("p", t("本次连接无法核实已保存的自定义职责。", "This connection cannot verify the saved custom role."));
  roleField.append(roleHint);
  const models = profileModels(saved, { ack, current }, requirements, change);
  kind.oninput = () => { plan.value = "custom"; models.refresh(); };
  mode.oninput = ceiling.group.oninput = () => { plan.value = "custom"; };
  plan.onchange = () => {
    if (!current()) return;
    if (plan.value === "custom") return adjust();
    const defaults = plan.value === "defaults";
    const readonly = plan.value === "readonly";
    const permissions = defaults ? initialGrants : readonly ? [] : developmentPermissions(kind.value as ProfileKind, plan.value === "official");
    mode.value = defaults ? initialMode : readonly ? "plan" : "agent";
    if (switchedExplorer && (defaults || readonly)) {
      role = "explore";
      switchedExplorer = false;
    } else if (!defaults && !readonly && role === "explore") {
      role = "general";
      switchedExplorer = true;
    }
    if (role === "explore") mode.value = "plan";
    for (const { key, box } of ceiling.items) box.checked = permissions.includes(key);
    roleChoice.refresh();
    change();
  };
  const stateField = label(t("启用状态", "Status"), state);
  const stateRow = element("div", "", "profile-state");
  stateRow.append(stateField);
  if (saved) stateRow.append(element("p", restoring ? t("确认后恢复原版本，可先调整权限。", "Review permissions before reactivating this version.")
    : t("在角色详情中停用或恢复。", "Disable or restore from role details.")));
  else stateRow.append(element("p", t("保存前需确认。停用时保留归档，不参与派发。", "Confirm before saving. Disabled roles stay archived and are excluded from dispatch.")));
  access.append(ceiling.group, restrictions);
  const media = element("details");
  media.append(element("summary", t("输入与输出", "Inputs and outputs")), row(inputs.group, outputs.group),
    element("p", t("输入和输出各至少选一项。", "Choose at least one input and one output.")));
  const identifier = label(saved ? t("模板 ID · 只读", "Template ID · Read-only") : t("模板 ID", "Template ID"), id);
  advanced.append(element("summary", t("高级设置", "Advanced")), saved ? row(identifier, label(t("种类", "Kind"), kind)) : identifier,
    label(t("工作目录", "Working directory"), worktree),
    access, models.fallbacks, media);
  fields.append(row(label(t("名称", "Name"), name.field), roleField), models.root,
    label(t("初始提示词", "Initial prompt"), prompt.field),
    row(label(t("权限快捷方案", "Permission preset"), plan), label(t("请求模式", "Requested mode"), mode)),
    accessHint, stateRow, advanced, error);
  if (scope === "project") fields.append(element("p",
    t("项目模板可随 Git 分享，仅供手选和群星。勿填凭据、环境或文件引用、本机路径、启动参数及提供方配置。覆盖宿主时须保留种类、职责、模型顺序与强度及目录策略，模式与权限只能收窄。",
      "Project templates can be shared via Git and are for manual use or workflows only. Omit secrets, environment or file references, paths, arguments and provider settings. Overrides must preserve kind, role, models, order, effort and worktree, and may only narrow mode and permissions."),
    "profile-editor-warning"));

  function update() {
    const p = requirements();
    roleHint.hidden = supportsMethod(ack, "config_apply") || ["general", "explore", "web"].includes(role);
    mode.disabled = role === "explore" && p.mode === "plan";
    worktree.options[1].disabled = p.kind === "star" && p.worktree !== "isolated";
    const readonly = p.mode === "plan" || role === "explore";
    for (const option of Array.from(plan.options)) {
      if (option.value === "native" || option.value === "official") option.disabled = p.worktree === "isolated";
    }
    accessHint.textContent = [
      p.permission_ceiling.includes("mcp") && !readonly && officialAccessHint,
      plan.value === "official" && permissionCheckHint,
      (role === "explore" || switchedExplorer)
        && t("执行方案会将只读的 explore 职责切换为 general。", "Execution presets switch the read-only explore role to general."),
      p.worktree === "isolated" && t("使用执行方案前，请先改为继承工作目录。", "Inherit the working directory to use execution presets."),
    ].filter(Boolean).join(" ");
    accessHint.hidden = !accessHint.textContent;
    for (const { key, box } of ceiling.items) {
      // Existing ceilings stay visible and removable even when inactive.
      box.disabled = !box.checked && (readonly && key !== "task" || p.worktree === "isolated" && (key === "shell" || key === "mcp"));
    }
    const hints = [
      readonly && t("只读模式或 explore 禁写文件、Shell 和 MCP。", "Read-only mode or explore blocks file writes, Shell and MCP."),
      !readonly && !p.permission_ceiling.some(key => key !== "task") && t("缺少可写权限，将按只读执行。", "No write permissions. Execution will be read-only."),
      p.kind === "star" && t("为下级预选的写入与 Shell 也授权恒星自身。", "Write and Shell permissions for descendants also apply to the star."),
      p.kind === "planet" && t("独立检出仅供可写的 Native 行星，禁用 Shell 和 MCP。", "Isolated worktrees require a writable Native planet and disable Shell and MCP."),
      t("Shell 可改写文件。实际权限受祖先、项目覆盖和后端限制。", "Shell can modify files. Ancestors, project overrides and drivers can further limit permissions."),
      !readonly && !["file_write", "shell", "mcp"].every(key => p.permission_ceiling.some(value => value === key))
        && t("官方后端无法执行部分授权，不会自动补权。", "Official drivers cannot enforce partial grants. Missing permissions will not be added."),
    ];
    restrictions.textContent = hints.filter(Boolean).join(" ");
  }
  update();

  function closeDirectory() {
    roleChoice.close();
    models.close();
  }
  const changes = element("p", t("当前角色有未保存的编辑。保存后才能用新版本预检或切换到其他角色。",
    "Save your changes to check the new version or switch roles."), "profile-editor-warning");
  changes.hidden = true;
  fields.append(changes);
  function change() {
    generation++;
    closeDirectory();
    error.hidden = true;
    changes.hidden = false;
    update();
  }
  fields.oninput = change;

  // Reverting a field clears the dirty state but retires pending choices.
  const snapshot = () => JSON.stringify([id.value, name.read(), state.value, requirements(), inputs.read(), outputs.read()]);
  const initial = snapshot();
  function reject(message: string, field?: HTMLElement) {
    error.textContent = message;
    error.hidden = false;
    if (field) {
      let section = field.closest("details");
      while (section) {
        section.open = true;
        section = section.parentElement?.closest("details") ?? null;
      }
      field.focus();
      if (field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement || field instanceof HTMLSelectElement) {
        field.setCustomValidity(message);
        field.reportValidity();
        field.setCustomValidity("");
      }
    }
    return undefined;
  }

  function read(base = saved): ProfileV1 | undefined {
    if (!current()) return;
    const profile_id = saved?.profile_id ?? id.value;
    if (!/\P{White_Space}/u.test(name.read())) return reject(t("请填写名称。", "Enter a name."), name.field);
    if (!validBusinessId(profile_id)) return reject(t("模板 ID · ", "Template ID · ") + businessIdHint, id);
    if (!validBusinessId(role) || role === "web" && kind.value !== "planet") {
      return reject(t("请重新选择职责，web 仅供行星。", "Choose another role. Only planets support web."), roleChoice.trigger);
    }
    const p = requirements();
    if (p.worktree === "isolated" && (p.kind !== "planet" || p.mode !== "agent" || role === "explore" || !p.permission_ceiling.includes("file_write"))) {
      return reject(t("独立检出需要可写的 Native 行星。", "An isolated worktree requires a writable Native planet."), worktree);
    }
    const input_modalities = inputs.read();
    const output_modalities = outputs.read();
    if (!input_modalities.length) return reject(t("请至少选择一种输入。", "Select at least one input."), inputs.first);
    if (!output_modalities.length) return reject(t("请至少选择一种输出。", "Select at least one output."), outputs.first);
    const candidates = models.read(reject);
    if (!candidates) return;
    const profile: ProfileV1 = {
      schema_version: 1, profile_id, display_name: name.read(), state: state.value as ProfileV1["state"],
      ...p, binding: candidates[0] ?? { slot: "default" },
      ...(candidates.length > 1 && { fallbacks: candidates.slice(1) }), input_modalities, output_modalities,
      ...(base?.workflow_preset && { workflow_preset: base.workflow_preset }),
    };
    // Core escapes these five characters as six ASCII bytes in canonical JSON.
    const raw = JSON.stringify(profile);
    const normalized = JSON.stringify({ ...profile, initial_prompt: profile.initial_prompt.replace(/\r+\n/g, "\n") });
    const encoder = new TextEncoder();
    const limit = 128 * 1024;
    if (encoder.encode(raw).length > limit || encoder.encode(normalized.replace(/[<>&\u2028\u2029]/g, "\\u0000")).length > limit) {
      return reject(t("恒星与行星模板总大小不能超过 128 KiB，请缩短内容。", "Shorten the template to fit within 128 KiB."), prompt.field);
    }
    return profile;
  }

  function close() {
    closed = true;
    generation++;
    fields.oninput = null;
    closeDirectory();
    delete draft.roleRegistration;
    name.clear();
    prompt.clear();
    fields.replaceChildren();
  }

  function adjust() {
    advanced.open = true;
    (ceiling.items.find(item => !item.box.disabled)?.box ?? worktree).focus();
  }
  return {
    fields, read, focus: () => name.field.focus(), closeDirectory, evidence: models.evidence,
    dirty: () => !!draft.roleRegistration || snapshot() !== initial || models.dirty(), generation: () => generation, close,
    adjust,
  };
}
