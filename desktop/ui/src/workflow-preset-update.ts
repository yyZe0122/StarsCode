import { workflow_get, type WriteGuard } from "./bridge";
import { openEdit, retainedTargets } from "./edit-queue";
import { t } from "./i18n";
import { limits } from "./profile-presets";
import { profileModelLabels } from "./profile-types";
import { layers } from "./profiles";
import type { ThreadSession } from "./session";
import { safeFields, unknownWrite } from "./stars-edits";
import { element } from "./turn";
import type { ProfileScope, WorkflowGetResult } from "./types";
import { workflowProblem } from "./workflow-diagnostics";
import { permissionRequest, presetPermissions } from "./workflow-permissions";
import { checkPresetStep, createPresetBatch, presetIssue, roleContent, type PresetPlan, type Step } from "./workflow-preset-batch";
import { availableWorkflow, matchSavedPreset, sameGraph, type SavedPreset } from "./workflow-preset-matches";
import { results } from "./workflow-preset-results";
import { exactPresetRole, readPresetRoles, updatedPrompt } from "./workflow-preset-roles";
import { minimumMode, presetBudget } from "./workflow-presets";
import type { createWorkflowStart } from "./workflow-start";
import { sameWorkspace } from "./workflow-workspace";
import "./workflow-preset-update.css";

type Direct = ReturnType<typeof createWorkflowStart>["direct"];
const kind = "workflow-preset-update";

// Persist only IDs, revisions and receipts. Rebuild the proposal from the
// effective source and current catalog, never from locally stored role text.
function progress(workspace: string, scope: ProfileScope, id: string, revision: string, persistent: boolean) {
  return openEdit<{ steps: Step[] }>({ workspace, scope, kind, id, draftId: revision, persistent,
    location: [t("预设更新", "Preset update"), workspace, layers[scope], id].join(" · ") }, revision);
}

function storeSteps(local: ReturnType<typeof progress>, steps: Step[]) {
  const raw = { steps };
  const { safe, missing } = safeFields(raw);
  local.change(raw, safe, { missing });
}

// A child receipt can also be checked from the library when its source is
// no longer visible. Leave the parent ready to resume only the missing steps.
export function settleUpdateStep(workspace: string, persistent: boolean, outcome: Step) {
  if (!outcome.request) return;
  for (const row of retainedTargets(kind, persistent)) {
    if (!sameWorkspace(row.workspace, workspace) || !Object.hasOwn(layers, row.scope)) continue;
    const local = progress(workspace, row.scope as ProfileScope, row.id, row.draftId, persistent);
    const steps = local.read()?.raw.steps;
    if (!Array.isArray(steps)) continue;
    const i = steps.findIndex(step => step?.state === "unknown" && step.request === outcome.request
      && step.kind === outcome.kind && step.scope === outcome.scope && step.id === outcome.id);
    if (i < 0) continue;
    steps[i] = outcome;
    storeSteps(local, steps);
    return;
  }
}

async function copyPlan(session: ThreadSession, guard: WriteGuard, workspace: string, source: SavedPreset, steps: Step[]): Promise<PresetPlan> {
  const { saved, template } = source;
  const { scope, workflow: { workflow_id } } = saved;
  const current = await workflow_get({ params: workspace ? { workspace, workflow_id } : { scope: "global", workflow_id } });
  if (!guard.current() || current.scope !== scope || current.revision !== saved.revision
      || !sameGraph(current.workflow, saved.workflow)) throw { code: "workflow_conflict" };
  const update = await matchSavedPreset(session, guard, current, workspace);
  if (!update || update.template.key !== template.key || update.roles.some(({ profile }, i) =>
    roleContent(profile) !== roleContent(source.roles[i].profile))) throw { code: "profile_conflict" };

  const graph = steps.at(-1);
  if (steps.length && (steps.length !== update.roles.length + 1 || graph?.kind !== "workflow" || graph.scope !== scope
      || steps.some(step => step.state === "unknown" || step.state === "conflict"))) throw { code: "workflow_conflict" };
  const available = await availableWorkflow(workspace, scope, guard.current, undefined, template.name + t(" · 新版", " · Updated"));
  // A competing create may take an ID before its first successful save.
  // Offer a free ID on the next preview only for definitively missing items.
  const missing = (step: Step) => step.state === "rejected" || step.state === "unsubmitted";
  const id = graph && !(missing(graph) && available.occupied.has(graph.id)) ? graph.id : available.id;
  const { roles, occupied } = await readPresetRoles(session, guard.ack, guard.current, template, scope, workspace);
  for (const [i, role] of roles.entries()) {
    const old = update.roles[i];
    const prompt = updatedPrompt(role.spec, old.profile);
    if (!prompt) {
      role.selected = old;
      continue;
    }
    const step = steps[i];
    const profile_id = step && !(missing(step) && occupied.has(step.id)) ? step.id : role.draft.profile_id;
    const draft = role.draft = { ...old.profile, profile_id, initial_prompt: prompt };
    // An explicit binding is copied with its ordered fallbacks. Only a
    // unique automatic match with the same language and layer can replace it.
    const compatible = role.matches.filter(item => item.ref.scope === old.ref.scope && roleContent(item.profile) === roleContent(draft));
    if (step && (step.state === "created" || step.state === "reused")) {
      role.selected = compatible.find(({ ref }) => ref.profile_id === step.id && ref.revision === step.revision && ref.scope === step.scope);
      if (!role.selected) throw { code: "profile_conflict" };
    } else {
      role.selected = !step && draft.binding.slot && compatible.length === 1 ? compatible[0] : "new";
    }
  }
  const plan: PresetPlan = { update, workspace, scope, template, id, name: id, roles, occupied, workflowIds: available.occupied };
  if (graph && (graph.state === "created" || graph.state === "reused")) {
    const copy = await workflow_get({ params: workspace ? { workspace, workflow_id: id } : { scope: "global", workflow_id: id } });
    if (!guard.current() || copy.scope !== graph.scope || copy.workflow.workflow_id !== id
        || copy.revision !== graph.revision || copy.diagnostic || copy.workflow.state !== "active") throw { code: "workflow_conflict" };
    plan.existing = copy;
  }
  return plan;
}

function comparison(plan: PresetPlan) {
  const { saved, roles } = plan.update!;
  const { workflow } = saved;
  const box = element("div", "", "preset-comparison");
  const budget = presetBudget(plan.template, workflow);
  function versionLabel(scope: ProfileScope, id: string, revision?: string) {
    const label = element("p", [layers[scope], id, revision?.slice(0, 12)].filter(Boolean).join(" · "), "workflow-muted");
    if (revision) label.title = revision;
    return label;
  }
  box.append(element("strong", workflow.display_name + " → " + plan.name),
    versionLabel(saved.scope, workflow.workflow_id, saved.revision),
    element("p", [budget.summary, ...plan.template.returns.map(([from, to]) => from + " → " + to + " × " + budget.reworks(from, to))].join(" · ")),
    element("p", t("仅更新与原预设完全一致的提示。保留自定义角色、模型、权限和预算。原星链、共享角色和运行中的任务不变。",
      "Only exact earlier presets get new prompts. Custom roles, models, permissions and budgets stay intact. The original chain, shared roles and active runs stay unchanged.")));
  if (saved.scope === "project") box.append(element("p", t("项目模板可随 Git 分享。", "Project templates can be shared via Git."), "workflow-impact"));
  for (const [i, { ref, profile }] of roles.entries()) {
    const { spec, selected, draft } = plan.roles[i];
    const node = workflow.nodes.find(n => n.node_id === (i ? plan.template.path[i - 1] : "coordinator"))!;
    const changed = updatedPrompt(spec, profile);
    const latest = exactPresetRole(spec, profile);
    const next = selected && selected !== "new" ? selected : undefined;
    const section = element("section");
    const action = changed ? next ? t("复用新版", "Reuse updated role") : t("另建角色", "Create role")
      : latest ? t("已是新版", "Up to date") : t("保留自定义角色", "Keep custom role");
    section.append(element("strong", [profile.display_name, node.node_id, action].join(" · ")),
      element("p", [node.model, ...profileModelLabels(profile, true), node.max_retries !== undefined &&
        t("重试 ", "Retries ") + node.max_retries].filter(Boolean).join(" · "), "workflow-muted"));
    const columns = element("div", "", "preset-comparison-columns");
    for (const side of [false, true]) {
      const target = side ? next?.profile ?? draft : profile;
      const version = side ? next?.ref : ref;
      const col = element("div");
      col.append(element("strong", side ? t("新版副本", "Updated copy") : t("当前版本", "Current")),
        versionLabel(ref.scope, target.profile_id, version?.revision),
        element("p", [target.role, target.mode, limits(target.permission_ceiling)].join(" · ")),
        element("p", target.initial_prompt || t("（空）", "(Empty)")));
      columns.append(col);
    }
    section.append(columns);
    if (!changed && !latest) {
      const defaults = element("details");
      defaults.append(element("summary", t("查看新版预设（不采用）", "View preset defaults (not applied)")),
        element("p", [spec.name, spec.role, minimumMode(spec), limits(spec.permissions)].join(" · ")),
        element("p", spec.prompt));
      section.append(defaults);
    }
    box.append(section);
  }
  return box;
}

export function presetUpdateButton(session: ThreadSession, guard: WriteGuard, workspace: string, source: SavedPreset,
  direct: Direct, onUse: (copy: WorkflowGetResult) => void) {
  const { saved, template } = source;
  const { scope, revision, workflow: { workflow_id } } = saved;
  const trigger = element("button", t("查看预设更新", "View preset update"), "quiet preset-update-trigger");
  const original = direct.draftFor(workspace, { scope, revision, workflow_id });
  const blocked = () => direct.locked(original) || direct.writePending(workspace, saved);
  trigger.disabled = blocked();
  trigger.onclick = () => {
    if (!trigger.isConnected || !guard.current() || blocked() || trigger.disabled) return;
    trigger.disabled = true;
    const { ack } = guard;
    const dialog = element("dialog", "", "workflow-start preset-update-dialog");
    const title = t("预设更新", "Preset update") + " · " + template.name;
    dialog.setAttribute("aria-label", title);
    const header = element("header");
    header.append(element("h2", title), element("p", workspace || layers[scope], "workflow-muted"));
    const body = element("div", "", "workflow-start-body");
    body.tabIndex = 0;
    const footer = element("footer", "", "line");
    const keep = element("button", t("沿用当前版本", "Keep current version"));
    const action = element("button", "", "primary");
    const status = element("p");
    status.setAttribute("role", "status");
    footer.append(status, keep, action);
    dialog.append(header, body, footer);
    trigger.after(dialog);
    let busy = false;
    const current = () => guard.current() && dialog.open && dialog.isConnected && !trigger.closest("[hidden]") && !blocked()
      && session.allows("workflow_get") && session.allows("profile_get");
    const local = progress(workspace, scope, workflow_id, revision, ack.mode === "persistent");
    let steps = local.read()?.raw.steps ?? [];
    const remember = () => storeSteps(local, steps);
    const wait = (value: boolean) => { busy = action.disabled = keep.disabled = value; };
    keep.onclick = () => { if (!busy) dialog.close(); };
    dialog.oncancel = event => { if (busy) event.preventDefault(); };
    dialog.onclose = () => {
      dialog.remove();
      trigger.disabled = blocked();
      if (guard.current()) trigger.focus();
    };
    async function preview() {
      wait(false);
      action.hidden = true;
      body.replaceChildren();
      if (local.blocked() || !Array.isArray(steps) || steps.some(step => !step?.id)) {
        status.textContent = local.problem() ?? t("更新记录不完整，请先核对本机草稿。", "Incomplete update record. Check local drafts first.");
        return;
      }
      const unknown = steps.find(step => step.state === "unknown");
      if (unknown) {
        body.append(results({ steps }));
        status.textContent = unknownWrite;
        action.hidden = false;
        action.textContent = t("查询原请求回执", "Check original receipt");
        action.onclick = () => {
          if (!current() || busy) return;
          wait(true);
          checkPresetStep(template, { ...unknown, workspace }, { ack, current }, direct.locks, outcome => {
            wait(false);
            if (outcome) {
              steps[steps.indexOf(unknown)] = outcome;
              remember();
            } else {
              // The original in-flight save may have settled in another view.
              const latest = local.read()?.raw.steps;
              if (!latest || latest.some(step => step.state === "unknown")) return;
              steps = latest;
            }
            if (current()) void preview();
          });
        };
        return;
      }
      status.textContent = t("正在核对版本…", "Checking revisions…");
      try {
        const plan = await copyPlan(session, { ack, current }, workspace, source, steps);
        if (!current()) return;
        body.append(comparison(plan));
        if (steps.length) body.append(results({ steps }));
        const elsewhere = retainedTargets(kind, ack.mode === "persistent").some(row => row.scope === scope && row.id === workflow_id
          && row.draftId === revision && scope === "global" && !sameWorkspace(row.workspace, workspace));
        const issue = elsewhere ? t("请回到原项目核实更新进度。", "Return to the original project to verify the update.") : presetIssue(plan, ack);
        status.textContent = issue ?? t("逐项保存，失败时保留已建项。不会启动任务。", "Saves one item at a time. Completed saves are kept. No task will start.");
        action.hidden = false;
        action.disabled = !!issue;
        action.textContent = plan.existing ? t("核对已保存副本", "Verify saved copy") : t("另存新版副本", "Save updated copy");
        action.onclick = async () => {
          if (!current() || busy || action.disabled || issue) return;
          wait(true);
          status.textContent = t("正在核对并保存…", "Checking and saving…");
          const batch = createPresetBatch(plan, direct.locks, remember);
          steps = batch.result.steps;
          remember();
          const profiles = plan.roles.map(r => r.selected && r.selected !== "new" ? r.selected.profile : r.draft);
          const permissions = source.exact ? permissionRequest(presetPermissions(template, profiles), original) : {};
          await batch.confirm({ ack, current }, original.mainModel?.model,
            () => session.connection.status === "connected" && session.connection.negotiated === ack, permissions);
          const { saved: copy, unresolved } = batch.result;
          if (batch.result.steps.some(step => step.state === "created")) direct.copied();
          if (copy && !batch.result.error) local.discard();
          wait(false);
          if (!current()) return;
          body.replaceChildren(results(batch.result));
          body.scrollTop = 0;
          if (!copy) {
            if (unresolved && steps.some(s => s.state === "unknown")) return void preview();
            status.textContent = t("已停止。重新核对后只补缺项。", "Stopped. Review again to save only missing items.");
            action.textContent = t("重新核对", "Review again");
            action.onclick = () => { if (current() && !busy) void preview(); };
            return;
          }
          status.textContent = t("已保存副本，未启动任务。", "Copy saved. No task started.");
          action.textContent = t("使用新版副本", "Use updated copy");
          action.onclick = () => {
            if (!current()) return;
            if (batch.result.error) local.discard();
            dialog.close();
            onUse(copy);
          };
        };
      } catch (error) {
        if (current()) {
          status.textContent = "";
          body.append(workflowProblem(error));
        }
      }
    }
    dialog.showModal();
    void preview();
  };
  return trigger;
}
