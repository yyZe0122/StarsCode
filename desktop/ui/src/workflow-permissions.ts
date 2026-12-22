import type { WriteGuard } from "./bridge";
import { t } from "./i18n";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { Mode, ProfileV1, WorkflowGetResult, WorkflowPermissionIntent, WorkflowPermissionPlan, WorkflowPreflightParams, WorkflowV1 } from "./types";
import { matchSavedPreset, type SavedPreset } from "./workflow-preset-matches";
import { exactPresetRole, updatedPrompt } from "./workflow-preset-roles";
import type { WorkflowPreset } from "./workflow-presets";

type Intent = WorkflowPermissionIntent["intent"] | "template";
export type PermissionRequest = Pick<WorkflowPreflightParams, "permission_intents" | "share_task_reports" | "review_sharing">;
export interface PermissionDraft {
  permissions?: {
    nodes?: { node_id: string; intent: Intent }[];
  };
  // A form selection is volatile. Only a successful launch can save a preference.
  sharing?: { scope?: string; choice?: boolean; prefilled?: boolean; required?: boolean };
}
export interface PermissionNode {
  id: string;
  label: string;
  suggested: Intent;
  outputs?: string[];
}

export function presetPermissions(template: WorkflowPreset, profiles: ProfileV1[]): PermissionNode[] {
  return template.roles.map((spec, i) => {
    const profile = profiles[i];
    const id = i ? template.path[i - 1] : "coordinator";
    const readOnly = profile.mode === "plan" || profile.role === "explore";
    const suggested = exactPresetRole(spec, profile) || updatedPrompt(spec, profile) ? readOnly ? "prefer_read_only" : "execute"
      : readOnly ? "strict_read_only" : "template";
    return { id, label: profile.profile_id, suggested, ...(i && { outputs: [id] }) };
  });
}

export async function savedPermissions(session: ThreadSession, guard: WriteGuard, saved: WorkflowGetResult, workspace: string,
  compare?: (preset: SavedPreset | undefined) => void) {
  const preset = await matchSavedPreset(session, guard, saved, workspace);
  compare?.(preset);
  if (preset?.exact) return presetPermissions(preset.template, preset.roles.map(item => item.profile));
  // Omission preserves the original ceiling, including hand-written plan
  // and explore restrictions. No catalog or preset marker is required.
  return saved.workflow.nodes.filter(node => node.kind !== "human_gate").map((node): PermissionNode => ({
    id: node.node_id, label: node.profile_ref!.profile_id, suggested: "template",
    ...(node.kind === "planet" && { outputs: (node.outputs ?? []).filter(p => p.modality === "text").map(p => p.port_id) }),
  }));
}

function selected(task: PermissionDraft, id: string) {
  return task.permissions?.nodes?.find(item => item.node_id === id)?.intent;
}

function selectIntent(task: PermissionDraft, node_id: string, intent: Intent) {
  const choices = task.permissions ??= {};
  choices.nodes = [...(choices.nodes ?? []).filter(item => item.node_id !== node_id), { node_id, intent }];
}

// Withdrawing a grant in the role editor must not invite the launch form
// to immediately add it back, even if the new role now matches a preset.
export function keepRoleLimits(task: PermissionDraft, id: string) {
  if (selected(task, id) !== "strict_read_only") selectIntent(task, id, "template");
}

export function permissionRequest(nodes: PermissionNode[], task: PermissionDraft = {}, share?: boolean): PermissionRequest {
  const permission_intents: WorkflowPermissionIntent[] = [];
  for (const { id: node_id, suggested } of nodes) {
    const intent = selected(task, node_id) ?? suggested;
    if (intent !== "template") permission_intents.push({ node_id, intent });
  }
  return {
    ...(permission_intents.length && { permission_intents }),
    ...(share && { share_task_reports: true }),
    ...(share === false && !permission_intents.length && { review_sharing: true }),
  };
}

const labels: Record<Intent, string> = {
  template: t("沿用角色权限", "Use role permissions"),
  strict_read_only: t("严格只读", "Strict read-only"),
  prefer_read_only: t("只读优先", "Prefer read-only"),
  execute: t("正常执行", "Execute"),
};

let shareId = 0;
const windowChoices = new Map<string, boolean>();
const shareKey = (scope: string) => "starscode.workflow-sharing." + scope;

function savedSharing(mode: Mode, scope: string) {
  if (mode === "ephemeral") return windowChoices.get(scope);
  try {
    const value = localStorage.getItem(shareKey(scope));
    if (value === "on" || value === "off") return value === "on";
  } catch { /* No verified preference. */ }
}

export function rememberSharing(mode: Mode, plan: WorkflowPermissionPlan, choice?: boolean) {
  if (choice !== plan.share_task_reports) return;
  if (mode === "ephemeral") windowChoices.set(plan.share_scope, choice);
  else try { localStorage.setItem(shareKey(plan.share_scope), choice ? "on" : "off"); }
  catch { /* The next form checks for an available preference again. */ }
}

export function permissionFields(task: PermissionDraft, mode: Mode, creating: boolean, editable: () => boolean, change: () => void) {
  const fields = element("section", "", "workflow-permissions");
  const list = element("div", "", "workflow-permission-nodes");
  const scope = element("p", "", "workflow-muted");
  const share = element("div", "", "workflow-share");
  const title = t("共享行星简报和文本产物", "Share planet reports and text outputs");
  share.setAttribute("role", "radiogroup");
  share.setAttribute("aria-label", title);
  const heading = element("strong", title);
  const state = element("span", "", "workflow-share-state");
  const effect = element("span", "", "workflow-share-effect");
  effect.id = "workflow-share-effect-" + ++shareId;
  state.setAttribute("aria-live", "polite");
  function option(enabled: boolean, name: string) {
    const label = element("label");
    const input = element("input");
    input.type = "radio";
    input.name = effect.id;
    input.setAttribute("aria-label", name);
    input.setAttribute("aria-describedby", effect.id);
    input.onclick = input.onchange = () => {
      if (!editable() || input.disabled || !input.checked) return updateSharing();
      if (task.sharing?.choice === enabled && !task.sharing.prefilled) return;
      const scope = task.sharing?.scope;
      task.sharing = { ...(scope && { scope }), choice: enabled };
      updateSharing();
      change();
    };
    label.append(input, name);
    share.append(label);
    return input;
  }
  heading.append(state);
  share.append(heading);
  const on = option(true, t("共享", "Share"));
  const off = option(false, t("不共享", "Don't share"));
  share.append(effect);
  // This choice belongs only to this form. Never put it in a draft, preflight or permission preference.
  const acceptance = element("label", "", "workflow-strict-acceptance");
  const strict = element("input");
  strict.type = "checkbox";
  strict.autocomplete = "off";
  strict.checked = false;
  const strictLabel = t("严格验收", "Strict acceptance");
  const help = element("span", t("仅本次启动。证据不足时暂停，须补证或由你同意接受缺口。",
    "This run only. Missing evidence pauses completion until it is supplied or you accept the gaps."), "workflow-muted");
  help.id = "workflow-strict-help-" + shareId;
  strict.setAttribute("aria-label", strictLabel);
  strict.setAttribute("aria-describedby", help.id);
  acceptance.append(strict, element("strong", strictLabel), help);
  const value = () => task.sharing?.choice ?? (creating ? true : undefined);
  const request = (nodes: PermissionNode[]) => permissionRequest(nodes, task, value() === true);
  const explicit = () => task.sharing?.prefilled ? undefined : task.sharing?.choice;
  const required = () => !!task.sharing?.required;
  let checking = !creating && !task.sharing?.scope;
  function updateSharing() {
    const choice = checking ? undefined : value();
    on.disabled = off.disabled = checking || !creating && !task.sharing?.scope;
    on.checked = choice === true;
    off.checked = choice === false;
    share.dataset.pending = String(choice === undefined);
    state.textContent = checking ? t("正在核对范围", "Checking scope")
      : on.disabled ? t("范围待核实", "Scope unavailable")
      : required() ? t("范围已变化，请重新选择", "Scope changed. Choose again")
      : task.sharing?.prefilled ? t("已按上次选择预填", "Last choice prefilled")
      : creating && task.sharing?.choice === undefined ? t("新预设默认共享", "On by default for new presets")
      : choice === undefined ? t("请选择，未选时不共享", "Choose an option. Off if unselected")
      : choice ? t("已开启", "On") : t("已关闭", "Off");
    effect.textContent = choice === false
      ? t("恒星仍可见状态和引用，收不到简报和产物正文。下游交付不变。", "The star sees status and references only. No reports or output text are shared. Downstream delivery is unchanged.")
      : t("开启后，恒星可接收简报和短文，长文按需读取。需逐次审批时不自动发送。预算内的只读补查会额外调用模型，可能产生费用。",
        "When sharing is on, the star can receive reports and short text, then read longer outputs on demand. Per-request approval prevents automatic delivery. Read-only follow-ups use extra model calls within budget and may incur charges.");
  }
  function pending() {
    checking = true;
    updateSharing();
  }
  function review(plan?: WorkflowPermissionPlan) {
    checking = false;
    const scope = plan?.share_scope;
    if (!scope) task.sharing = { required: true };
    else if (!task.sharing) {
      const choice = savedSharing(mode, scope);
      task.sharing = choice === undefined ? { scope } : { scope, choice, prefilled: true };
    } else if (scope !== task.sharing.scope) task.sharing = { scope, required: true };
    updateSharing();
  }
  fields.append(element("strong", t("本次节点权限", "Node permissions for this run")), list, element("p",
    t("沿用角色权限时，plan 和 explore 仍严格只读。只读优先会尽量强制只读，无法强制时仅靠指令约束。新增权限须确认，原角色不变。",
      "Role permissions keep plan and explore strictly read-only. Prefer read-only uses enforcement where available and instructions otherwise. Extra permissions require confirmation. Roles stay unchanged."), "workflow-muted"), scope);
  let key = "";
  function update(nodes: PermissionNode[]) {
    updateSharing();
    const next = JSON.stringify(nodes);
    if (next !== key) {
      key = next;
      list.replaceChildren();
      for (const { id, label } of nodes) {
        const row = element("label");
        const input = element("select");
        for (const [value, name] of Object.entries(labels)) input.append(new Option(name, value));
        input.onchange = () => {
          if (!editable() || !list.contains(input)) return;
          selectIntent(task, id, input.value as Intent);
          change();
        };
        row.append(element("bdi", label === id ? id : label + " · " + id), input);
        list.append(row);
      }
      const recipients = nodes.filter(item => item.outputs).map(({ id, outputs }) =>
        id + (outputs!.length ? " (" + outputs!.join(", ") + ")" : ""));
      scope.textContent = t("简报节点与文本端口 · ", "Report nodes and text ports · ") + recipients.join(" · ");
    }
    const options = list.querySelectorAll("select");
    nodes.forEach(({ id, suggested }, i) => { options[i].value = selected(task, id) ?? suggested; });
  }
  return { fields, share, acceptance, strict, update, request, pending, review, explicit, required };
}

export function nodeLabel(graph: WorkflowV1, id: string) {
  const label = graph.nodes.find(n => n.node_id === id)?.profile_ref?.profile_id;
  if (!label) return id;
  return graph.nodes.some(n => n.node_id !== id && n.profile_ref?.profile_id === label) ? label + " (" + id + ")" : label;
}
