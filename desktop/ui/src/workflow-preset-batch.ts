import { profile_get, profile_save, workflow_get, workflow_save, type WriteGuard } from "./bridge";
import { businessIdHint, validBusinessId } from "./business-id";
import { t } from "./i18n";
import { verifyProfile } from "./profile-bindings";
import { limits } from "./profile-presets";
import { profileRef } from "./profiles";
import type { ThreadSession } from "./session";
import type {
  BridgeError, Negotiated, ProfileRef, ProfileScope, ProfileV1, WorkflowGetResult, WorkflowPreflightResult, WorkflowV1,
} from "./types";
import { startPreflight } from "./workflow-start";
import { sameGraph } from "./workflow-preset-matches";
import { presetGraph, presetLockKey, type WorkflowPreset } from "./workflow-presets";
import { missingPermissions, roleMatch, type PresetRole } from "./workflow-preset-roles";

export interface PresetPlan {
  template: WorkflowPreset;
  workspace: string;
  scope: ProfileScope;
  id: string;
  name: string;
  roles: PresetRole[];
  occupied: Set<string>;
  workflowIds?: Set<string>;
  existing?: WorkflowGetResult;
}

export function presetGuard(session: ThreadSession, current: () => boolean, verify?: Step["kind"]): WriteGuard | undefined {
  const { connection, workspace, generation } = session;
  if (!workspace || connection.status !== "connected") return;
  const ack = connection.negotiated;
  const instance = ack.instance_id;
  return { ack, current: () => current() && session.workspace === workspace && session.connection === connection
    && generation === session.generation
    && connection.status === "connected" && connection.negotiated === ack && ack.instance_id === instance && ack.major === 1 && ack.minor === 7
    && (verify === "profile" || ack.capabilities.includes("workflows_read"))
    && (verify === "workflow" || ack.capabilities.includes("agent_profiles_read")) };
}

export function presetIssue(plan: PresetPlan, ack: Negotiated) {
  if (!plan.existing && !ack.capabilities.includes("workflows_manage")) return t("需要群星管理权限。", "Workflow management access required.");
  if (!plan.existing && plan.workflowIds?.has(plan.id)) return t("此工作流 ID 已被占用。", "This workflow ID is in use.");
  if (!validBusinessId(plan.id)) return businessIdHint;
  if (!/\P{White_Space}/u.test(plan.name)) return t("请填写名称。", "Enter a name.");
  const ids = new Set<string>();
  let star: ProfileV1 | undefined;
  for (const { spec, selected, draft } of plan.roles) {
    const label = spec.name + " · ";
    if (!selected) return label + t("请选择要使用的角色。", "Choose a role.");
    const profile = selected === "new" ? draft : selected.profile;
    if (!validBusinessId(profile.profile_id)) return label + businessIdHint;
    if (ids.has(profile.profile_id)) return label + t("请为不同分工使用不同 ID。", "Choose distinct IDs for different roles.");
    ids.add(profile.profile_id);
    if (selected === "new") {
      if (plan.existing) return t("请重新核对引用。", "Recheck the workflow references.");
      if (plan.occupied.has(profile.profile_id)) return label + t("已有此 ID，请改名或复用。", "ID in use. Rename or reuse the role.");
      if (!ack.capabilities.includes("agent_profiles_manage")) return label + t("新建需要角色管理权限。", "Creating a role requires management access.");
      const missing = missingPermissions(spec, profile);
      if (missing.length) return label + t("缺少必要权限，请核对 · ", "Required permissions missing · ") + limits(missing);
    }
    if (!roleMatch(spec, profile, ack, star)) return label + t("请检查绑定与上级权限。", "Check the binding and parent permissions.");
    star ??= profile;
  }
}

type Outcome = "reused" | "created" | "rejected" | "unsubmitted" | "unknown";
export interface Step {
  kind: "profile" | "workflow";
  id: string;
  scope: ProfileScope;
  state: Outcome;
  revision?: string;
  request?: string;
  code?: string;
}
type Version = { scope: ProfileScope; revision: string; state: string };
type Evidence = { physical: Version | null; effective: Version | null };
type Locks = Map<string, Step>;

function lockKey(workspace: string, step: Step) {
  return presetLockKey(workspace, step.scope, step.kind, step.id);
}

// Only not_found proves absence. In particular a failed effective read must
// never be treated as permission to create a new shadowing declaration.
async function readTarget(workspace: string, step: Step, layer?: ProfileScope) {
  const target = layer ? { workspace, scope: layer } : { workspace };
  try {
    if (step.kind === "profile") {
      const { scope, revision, profile } = await profile_get({ params: { ...target, profile_id: step.id } });
      if (profile.profile_id !== step.id) throw { code: "protocol_error" };
      return { scope, revision, state: profile.state, profile };
    }
    const saved = await workflow_get({ params: { ...target, workflow_id: step.id } });
    if (saved.workflow.workflow_id !== step.id) throw { code: "protocol_error" };
    return { scope: saved.scope, revision: saved.revision, state: saved.workflow.state, saved };
  } catch (error) {
    if ((error as BridgeError)?.code === "not_found") return null;
    throw error;
  }
}

async function observe(workspace: string, step: Step, current: () => boolean) {
  if (!current()) throw { code: "instance_changed" };
  const [physical, effective] = await Promise.all([readTarget(workspace, step, step.scope), readTarget(workspace, step)]);
  if (!current()) throw { code: "instance_changed" };
  if (physical && physical.scope !== step.scope || effective && effective.state !== "active"
      || [physical, effective].some(row => row && !/^[0-9a-f]{64}$/.test(row.revision))) throw { code: "protocol_error" };
  return { physical, effective };
}

function roleContent(profile: ProfileV1) {
  return JSON.stringify([profile.kind, profile.role, profile.initial_prompt, profile.mode, profile.worktree,
    [...profile.permission_ceiling].sort(), [...profile.input_modalities].sort(), [...profile.output_modalities].sort(),
    [profile.binding, ...(profile.fallbacks ?? [])].map(b => [b.slot, b.driver, b.model, b.effort])]);
}

async function verifyTarget(workspace: string, step: Step, current: () => boolean, expected?: ProfileV1 | WorkflowV1) {
  const { physical, effective } = await observe(workspace, step, current);
  for (const item of [physical, effective]) {
    if (expected && "profile_id" in expected && item?.profile && roleContent(item.profile) !== roleContent(expected)) {
      throw { code: "profile_conflict" };
    }
    if (expected && "workflow_id" in expected && item?.saved && (item.saved.diagnostic || !sameGraph(item.saved.workflow, expected))) {
      throw { code: "workflow_conflict" };
    }
    if (step.revision ? !item || item.state !== "active" || item.scope !== step.scope || item.revision !== step.revision : item) {
      throw { code: step.kind === "profile" ? "profile_conflict" : "workflow_conflict" };
    }
  }
  return effective && "saved" in effective ? effective.saved : undefined;
}

const uncertain = new Set(["run_unresolved", "receipt_too_large", "invalid_result", "storage_error"]);

// One confirmation owns one immutable set of writes. A subsequent attempt
// must start from freshly read selections, never replay a failed promise.
export function createPresetBatch(plan: PresetPlan, locks: Locks) {
  const { workspace, scope, id, name, template, existing } = plan;
  const roles = plan.roles.map(({ selected, draft }) => structuredClone(
    selected && selected !== "new" ? selected : { profile: { ...draft, workflow_preset: template.key }, ref: undefined }));
  const steps: Step[] = roles.map(({ ref, profile }) => ({
    kind: "profile", scope: ref?.scope ?? scope, id: profile.profile_id,
    ...(ref ? { state: "reused", revision: ref.revision } : { state: "unsubmitted" }),
  }));
  const graph: Step = { kind: "workflow", scope, id,
    ...(existing ? { state: "reused", revision: existing.revision } : { state: "unsubmitted" }) };
  const stepsInOrder = [...steps, graph];
  let started = false;
  const result: {
    steps: Step[]; saved?: WorkflowGetResult; report?: WorkflowPreflightResult;
    error?: BridgeError; unresolved?: Step; evidence?: Evidence;
  } = { steps: stepsInOrder };

  async function checkUnknown(guard: WriteGuard) {
    if (!result.unresolved) return;
    delete result.evidence;
    const evidence = await observe(workspace, result.unresolved, guard.current);
    if (guard.current()) result.evidence = evidence;
  }

  function acknowledge() {
    if (!result.unresolved || !result.evidence) return;
    locks.delete(lockKey(workspace, result.unresolved));
    delete result.unresolved;
  }

  async function confirm(guard: WriteGuard, mainModel?: string) {
    if (started) return;
    started = true;
    const { ack } = guard;
    const creating = roles.some(item => !item.ref);
    const current = () => guard.current() && (!!existing || ack.capabilities.includes("workflows_manage"))
      && (!creating || ack.capabilities.includes("agent_profiles_manage"));
    let writing: Step | undefined;
    try {
      if (!current() || presetIssue(plan, ack)) throw { code: "write_not_submitted" };
      for (const step of stepsInOrder) {
        const prior = locks.get(lockKey(workspace, step));
        if (prior) {
          result.unresolved = prior;
          throw { code: "run_unresolved" };
        }
      }
      // Fail before any side effect on a known conflict or incompatible model.
      if (!existing) await verifyTarget(workspace, graph, current);
      for (const [i, { profile }] of roles.entries()) {
        await verifyTarget(workspace, steps[i], current, profile);
        if (!profile.binding.slot) {
          const evidence = [profile.binding, ...(profile.fallbacks ?? [])].map(() => ({ configured: false, listedEffort: false }));
          if (await verifyProfile(profile, { ack, current }, evidence)) throw { code: "binding_mismatch" };
        }
      }
      const refs: ProfileRef[] = [];
      for (const [i, { profile, ref }] of roles.entries()) {
        if (ref) {
          refs.push(ref);
          continue;
        }
        const step = steps[i];
        await verifyTarget(workspace, step, current);
        writing = step;
        const receipt = await profile_save({ ack, current,
          params: { workspace, scope, profile_id: step.id, profile, expected_revision: "absent" } });
        writing = undefined;
        step.state = "created";
        step.revision = receipt.revision;
        refs.push(profileRef(receipt));
        await verifyTarget(workspace, step, current, profile);
      }
      const workflow = presetGraph(template, scope, id, name, refs);
      if (!existing) {
        for (const [i, step] of steps.entries()) await verifyTarget(workspace, step, current, roles[i].profile);
        await verifyTarget(workspace, graph, current);
        workflow.workflow_preset = template.key;
        writing = graph;
        const receipt = await workflow_save({ ack, current,
          params: { workspace, scope, workflow_id: id, workflow, expected_revision: "absent" } });
        writing = undefined;
        graph.state = "created";
        graph.revision = receipt.revision;
      }
      const saved = await verifyTarget(workspace, graph, current, workflow);
      if (!saved) throw { code: "workflow_conflict" };
      result.saved = saved;
      if (current() && ack.capabilities.includes("workflows_use")) {
        const ref = { scope, workflow_id: id, revision: saved.revision };
        const report = await startPreflight(ack, workspace, ref, saved.workflow, mainModel);
        if (current() && ack.capabilities.includes("workflows_use")) result.report = report;
      }
    } catch (error) {
      const failure = error as BridgeError;
      result.error = failure;
      if (writing && failure?.code !== "write_not_submitted") {
        writing.state = !failure?.request_id || uncertain.has(failure.code) ? "unknown" : "rejected";
        if (failure?.request_id) writing.request = failure.request_id;
        writing.code = failure?.code ?? "run_unresolved";
        if (writing.state === "unknown") {
          result.unresolved = writing;
          locks.set(lockKey(workspace, writing), writing);
        }
      }
      if (result.unresolved && guard.current()) await checkUnknown(guard).catch(() => {});
    }
  }
  return { result, confirm, checkUnknown, acknowledge };
}
