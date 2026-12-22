import type { WriteGuard } from "./bridge";
import { setupBusinessIdInput } from "./business-id";
import { t } from "./i18n";
import { catalogModel, resolveCatalogItem, sameModel, type ModelItem } from "./model-candidates";
import { developmentPermissions, kindNames, limits, officialAccessHint, permissionNames, permissionPlans } from "./profile-presets";
import { profileModelLabels } from "./profile-types";
import { layers, profileDescription } from "./profiles";
import { automaticStarHint, element } from "./turn";
import type { CatalogPage, ProfilePermission, ProfileV1 } from "./types";
import { verifyWorkflowModels, type WorkflowPick } from "./workflow-model-choice";
import { verifyOfficialEffort } from "./official-effort";
import type { PresetPlan } from "./workflow-preset-batch";
import { keepRoleLimits, type PermissionDraft } from "./workflow-permissions";
import { roleMatch, type PresetRole } from "./workflow-preset-roles";
import { minimumMode, presetBudget, stageName } from "./workflow-presets";
import { validWorkflowModel } from "./workflow-types";

export interface Task extends PermissionDraft {
  input: string;
  mainModel?: WorkflowPick;
  edit: number;
}

export function field(name: string, input: HTMLElement) {
  const label = element("label", name);
  label.append(input);
  return label;
}

function idField(name: string, value: string, change: (id: string) => void) {
  const input = element("input");
  setupBusinessIdInput(input);
  input.value = value;
  input.oninput = () => change(input.value);
  return field(name, input);
}

export function profileOf(role: PresetRole) {
  return role.selected && role.selected !== "new" ? role.selected.profile : role.draft;
}

function capable(item: ModelItem) {
  return item.driver !== "antigravity" && item.capabilities.host_tasks.state !== "blocked";
}

export function presetModel(star: ProfileV1, task: Task, { ack }: WriteGuard, page?: CatalogPage) {
  const pick = task.mainModel;
  const fixed = !star.binding.slot;
  const catalog = ack.capabilities.includes("profiles");
  const item = !fixed && page ? resolveCatalogItem(page, pick?.model ?? page.main) : undefined;
  // In automatic mode the default may only select among eligible supervisors.
  // Core preflights the actual candidates against the whole workflow.
  const missingModel = !fixed && catalog && !item;
  const invalidPick = pick && (fixed || !validWorkflowModel(pick.model) || !ack.capabilities.includes("workflows")
    || item && (!capable(item) || pick.driver && pick.driver !== item.driver || pick.configured && !item.configured));
  const problem = missingModel || invalidPick
    ? t("本次主模型不可用，请在高级选项中重新核对。", "Check the primary model in Advanced options.")
    : "";
  return {
    problem,
    async confirmMain(current: () => boolean) {
      if (problem || !current()) return false;
      if (pick) return verifyWorkflowModels(ack, "running", current, [{ kind: "star", pick }]);
      if (item) {
        const main = await catalogModel("running", current).catch(() => undefined);
        return !!main && sameModel(item, main) && verifyOfficialEffort({ ack, current }, main);
      }
      if (!star.binding.slot && !star.fallbacks?.length) return verifyOfficialEffort({ ack, current }, { ...star.binding, profile: true });
      return true;
    },
  };
}

export function presetEditor(plan: PresetPlan, guard: WriteGuard, page: CatalogPage | undefined, task: Task,
  change: () => void) {
  const { scope, roles, template, existing } = plan;
  const form = element("details", "", "preset-form");
  form.append(element("summary", t("高级选项", "Advanced options")));
  const order = element("p", "", "preset-order");
  const model = element("div");
  const star = () => profileOf(roles[0]);
  function choose(pick?: WorkflowPick) {
    if (!guard.current()) return;
    if (pick) task.mainModel = pick;
    else delete task.mainModel;
    change();
  }
  function modelField() {
    const title = t("本次主模型", "Primary model for this run");
    const fixed = !star().binding.slot;
    const select = element("select");
    const automatic = t("自动分配", "Automatic") + (page ? " · " + page.main : "");
    select.append(new Option(fixed ? profileModelLabels(star()).join(" → ") : automatic, ""));
    const enabled = !fixed && guard.ack.capabilities.includes("workflows");
    if (enabled && page) {
      for (const item of page.items) {
        if (!item.model || !validWorkflowModel(item.model) || !capable({ ...item, model: item.model })) continue;
        select.append(new Option(item.driver + " · " + item.model, item.model));
      }
    }
    const pick = task.mainModel;
    if (pick && (!enabled || !page?.items.some(item => item.model === pick.model))) select.append(new Option(pick.model, pick.model));
    select.value = pick?.model ?? "";
    select.disabled = !enabled && !pick;
    select.onchange = () => {
      const item = page && select.value && resolveCatalogItem(page, select.value);
      choose(item ? { model: item.model, driver: item.driver, configured: !!item.configured } : undefined);
    };
    if (enabled && !guard.ack.capabilities.includes("profiles")) {
      const input = element("input");
      input.autocomplete = "off";
      input.placeholder = t("留空自动分配，或填 provider/model", "Automatic, or enter provider/model");
      input.value = pick?.model ?? "";
      input.oninput = () => choose(input.value ? { model: input.value } : undefined);
      model.replaceChildren(field(title, input));
    } else model.replaceChildren(field(title, select));
    if (!fixed) model.append(element("p", automaticStarHint, "workflow-muted"));
  }
  function showOrder() {
    const items = roles.filter(role => role.selected === "new").map(role => role.draft.profile_id);
    order.textContent = existing ? [layers[scope], plan.id, existing.revision].join(" · ")
      : t("依次新建 · ", "Create in order · ") + layers[scope] + " · " + [...items, t("工作流 ", "Workflow ") + plan.id].join(" → ");
  }
  function refresh() { showOrder(); change(); }
  if (!existing) {
    form.append(element("p", t("新角色继承目录，自动分配模型，仅处理文本。取消必要权限会阻止启用。",
      "New roles inherit the working directory, use automatic models and handle text only. Removing required permissions prevents activation.")));
    if (plan.workflowIds?.has(template.name)) form.append(element("p",
      t("同名 ID 已占用。原图保留在「我的星链」，新图使用其他 ID。", "This ID is taken. The original stays in My chains. Use a different ID here.")));
    form.append(idField(t("工作流 ID", "Workflow ID"), plan.id, value => { plan.id = value; refresh(); }));
  }
  const budget = presetBudget(template, existing?.workflow);
  form.append(order, model, element("p", t("恒星向每颗行星派发任务摘要。各阶段必经，依次交付文本，最后一步为终点。",
    "The star delegates a task summary to each planet. Each required stage passes text to the next. The final stage is the terminal.")),
    element("p", budget.summary));
  for (const [from, to] of template.returns) {
    const count = budget.reworks(from, to);
    form.append(element("p", stageName(from) + " → " + stageName(to) + t(` · 可返工 ${count} 次`, ` · Rework limit ${count}`)));
  }
  modelField();
  const shortcut = element("select");
  const renderRoles: (() => void)[] = [];
  if (!existing) {
    const original = roles.map(({ spec, selected }) => selected && selected !== "new"
      && roleMatch(spec, selected.profile, guard.ack) === "automatic" ? selected : "new");
    for (const [key, label] of Object.entries(permissionPlans)) {
      const option = new Option(label, key);
      option.disabled = key === "custom";
      shortcut.append(option);
    }
    shortcut.value = roles.every(role => role.selected && roleMatch(role.spec, profileOf(role), guard.ack) === "automatic")
      ? "defaults" : "custom";
    shortcut.onchange = () => {
      if (!guard.current() || shortcut.value === "custom") return;
      const defaults = shortcut.value === "defaults";
      for (const [i, role] of roles.entries()) {
        const { spec, draft } = role;
        if (shortcut.value === "native") keepRoleLimits(task, i ? template.path[i - 1] : "coordinator");
        role.selected = defaults ? original[i] : "new";
        draft.permission_ceiling = defaults ? [...spec.permissions] : developmentPermissions(spec.kind, shortcut.value === "official");
        draft.role = defaults ? spec.role : "general";
        draft.mode = defaults ? minimumMode(spec) : "agent";
        renderRoles[i]();
      }
      modelField();
      refresh();
    };
    form.append(field(t("权限快捷方案", "Permission preset"), shortcut), element("p",
      t("执行方案会为所有阶段新建角色，保留已有角色。只读 explore 会改用 general。", "Execution presets create new roles for every stage, keeping existing roles intact. Read-only explore switches to general.") +
      " " + officialAccessHint, "workflow-impact"));
  } else form.append(element("p", t("要更换权限方案，请选择「另建副本」。", "Choose Create a copy to change permission presets."), "workflow-muted"));
  for (const [i, role] of roles.entries()) {
    const { spec, matches, draft } = role;
    const section = element("section", "", "preset-role");
    const select = element("select");
    select.append(new Option(t("选择角色…", "Choose a role…"), ""), new Option(t("新建", "Create new") + " · " + layers[scope], "new"));
    for (const [i, { ref, profile }] of matches.entries()) {
      select.append(new Option([t("复用", "Reuse"), layers[ref.scope], ref.profile_id, ref.revision.slice(0, 12),
        profile.binding.slot ? t("自动", "Automatic") : t("固定模型", "Fixed model"), limits(profile.permission_ceiling)].join(" · "), String(i)));
    }
    const details = element("div");
    function show() {
      select.value = role.selected === "new" ? "new" : role.selected ? String(matches.indexOf(role.selected)) : "";
      details.replaceChildren();
      if (!role.selected) return;
      if (role.selected !== "new") {
        details.append(profileDescription(role.selected));
        return;
      }
      const description = element("p", [draft.role, draft.mode, spec.prompt].join(" · "));
      details.append(idField(t("角色 ID", "Role ID"), draft.profile_id, value => { draft.profile_id = value; refresh(); }), description);
      const grants = element("div", "", "line");
      const available: ProfilePermission[] = developmentPermissions(spec.kind, true);
      for (const key of available) {
        const check = element("input");
        check.type = "checkbox";
        check.checked = draft.permission_ceiling.includes(key);
        check.onchange = () => {
          shortcut.value = "custom";
          if (!check.checked) keepRoleLimits(task, i ? template.path[i - 1] : "coordinator");
          draft.permission_ceiling = available.filter(k => k === key ? check.checked : draft.permission_ceiling.includes(k));
          const execution = draft.permission_ceiling.some(k => k !== "task");
          draft.role = execution ? "general" : spec.role;
          draft.mode = execution ? "agent" : "plan";
          description.textContent = [draft.role, draft.mode, spec.prompt].join(" · ");
          refresh();
        };
        grants.append(field(permissionNames[key], check));
      }
      details.append(grants);
    }
    renderRoles.push(show);
    select.onchange = () => {
      shortcut.value = "custom";
      role.selected = select.value === "new" ? "new" : select.value ? matches[Number(select.value)] : undefined;
      show();
      if (spec.kind === "star") modelField();
      refresh();
    };
    const title = kindNames[spec.kind] + " · " + spec.name;
    section.append(existing ? element("strong", title) : field(title, select), details);
    form.append(section);
    show();
  }
  showOrder();
  return form;
}
