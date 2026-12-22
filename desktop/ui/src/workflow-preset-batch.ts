import { supportsMethod } from "./protocol-helpers";
import { profile_get, profile_save, workflow_get, workflow_save, type WriteGuard } from "./bridge";
import { businessIdHint, validBusinessId } from "./business-id";
import { retainedTargets } from "./edit-queue";
import { completedConflict } from "./edit-receipt";
import { t } from "./i18n";
import { verifyProfile } from "./profile-bindings";
import { limits } from "./profile-presets";
import { dispatchEdit, interrupted, originalReceipt, pendingTemplate, readBack, refused, templateEdit, unknownWrite } from "./stars-edits";
import type { ThreadSession } from "./session";
import type {
  BridgeError, GetCommandReceiptParams, Negotiated, ProfileRef, ProfileScope, ProfileV1, WorkflowGetResult, WorkflowPreflightResult, WorkflowV1,
} from "./types";
import { startPreflight } from "./workflow-start";
import { permissionRequest, presetPermissions, type PermissionRequest } from "./workflow-permissions";
import { sameGraph, type SavedPreset } from "./workflow-preset-matches";
import { presetGraph, presetLockKey, type WorkflowPreset } from "./workflow-presets";
import { missingPermissions, roleMatch, type PresetRole } from "./workflow-preset-roles";
import { ownsResource } from "./workflow-workspace";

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
  update?: SavedPreset;
}

export function presetGuard(session: ThreadSession, current: () => boolean, verify?: Step["kind"]): WriteGuard | undefined {
  const { connection, workspace, generation } = session;
  if (connection.status !== "connected") return;
  const ack = connection.negotiated;
  const instance = ack.instance_id;
  return { ack, current: () => current() && session.workspace === workspace && session.connection === connection
    && generation === session.generation
    && connection.status === "connected" && connection.negotiated === ack && ack.instance_id === instance
    && (!verify || supportsMethod(ack, "get_command_receipt"))
    && (verify === "profile" || supportsMethod(ack, "workflow_get"))
    && (verify === "workflow" || supportsMethod(ack, "profile_get")) };
}

export function presetIssue(plan: PresetPlan, ack: Negotiated) {
  if (!plan.existing && !supportsMethod(ack, "workflow_save")) return t("需要群星管理权限。", "Workflow management access required.");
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
    // Existing, version-pinned custom roles keep their own ceilings. They
    // need not meet the defaults for creating roles from a new preset.
    if (plan.update && selected !== "new") continue;
    if (ids.has(profile.profile_id)) return label + t("请为不同分工使用不同 ID。", "Choose distinct IDs for different roles.");
    ids.add(profile.profile_id);
    if (selected === "new") {
      if (plan.existing) return t("请重新核对引用。", "Recheck the workflow references.");
      if (plan.occupied.has(profile.profile_id)) return label + t("已有此 ID，请改名或复用。", "ID in use. Rename or reuse the role.");
      if (!supportsMethod(ack, "profile_save")) return label + t("新建需要角色管理权限。", "Creating a role requires management access.");
      const missing = missingPermissions(spec, profile);
      if (missing.length) return label + t("缺少必要权限，请核对 · ", "Required permissions missing · ") + limits(missing);
    }
    if (!roleMatch(spec, profile, ack, star)) return label + t("请检查绑定与上级权限。", "Check the binding and parent permissions.");
    star ??= profile;
  }
}

type Outcome = "reused" | "created" | "rejected" | "unsubmitted" | "unknown" | "conflict";
export interface Step {
  kind: "profile" | "workflow";
  id: string;
  scope: ProfileScope;
  state: Outcome;
  revision?: string;
  request?: string;
  code?: string;
}
export type PendingWrite = Step & { workspace: string };
type Locks = Map<string, PendingWrite>;

function lockKey(workspace: string, step: Step) {
  return presetLockKey(workspace, step.scope, step.kind, step.id);
}

function stepEdit(template: WorkflowPreset, workspace: string, step: Step, ack: Negotiated) {
  return templateEdit<{ step: string }>({ workspace, ...step }, ack, "absent", "preset:" + template.key);
}

// The parent plan may have been discarded or failed to persist. Its children
// still own their tickets, independently of which files are in the catalog.
export function pendingPresetSteps(template: WorkflowPreset, workspace: string, ack: Negotiated) {
  const steps: PendingWrite[] = [];
  if (!supportsMethod(ack, "get_command_receipt")) return steps;
  for (const kind of ["profile", "workflow"] as const) {
    if (!supportsMethod(ack, kind === "profile" ? "profile_get" : "workflow_get")) continue;
    for (const address of retainedTargets(kind, ack.mode === "persistent")) {
      const { scope, id, draftId } = address;
      if (draftId !== "preset:" + template.key || !validBusinessId(id)
          || (scope !== "global" && !(address.workspace && (scope === "workspace" || scope === "project")))
          || !ownsResource(address.workspace, scope, workspace)) continue;
      const step: PendingWrite = { workspace: address.workspace ? workspace : "", scope, kind, id, state: "unknown" };
      const draft = stepEdit(template, step.workspace, step, ack).read();
      if (draft?.base === "absent" && draft.raw.step === template.key && draft.receipt?.method === kind + "_save"
          && draft.receiptGeneration === draft.generation) {
        steps.push({ ...step, request: draft.receipt.request_id });
      }
    }
  }
  return steps;
}

export function checkPresetStep(template: WorkflowPreset, original: PendingWrite, guard: WriteGuard, locks: Locks,
  done: (outcome?: Step) => void) {
  const { workspace, ...step } = original;
  const edit = stepEdit(template, workspace, step, guard.ack);
  const draft = edit.read();
  const ticket = draft?.receipt;
  if (!ticket || ticket.request_id !== step.request || draft.raw.step !== template.key || draft.base !== "absent"
      || draft.receiptGeneration !== draft.generation || !validBusinessId(step.id)
      || !guard.current() || !supportsMethod(guard.ack, "get_command_receipt") || edit.pending()) return done();
  edit.verify(async ctx => {
    try {
      if (!guard.current() || ctx.generation !== draft.generation || ctx.base !== "absent") return;
      const target = { workspace, ...step };
      const reply = await originalReceipt(ticket, target, "active");
      if (!reply || !guard.current()) return;
      if (reply.receipt) {
        const file = await readBack(target, reply.receipt);
        if (!guard.current()) return;
        step.state = file === "conflict" ? "conflict" : "created";
        step.revision = reply.receipt.revision;
        delete step.code;
        if (step.state === "conflict") ctx.fail(completedConflict);
        else ctx.applied(step.revision);
      } else {
        step.state = "rejected";
        step.code = reply.error;
        ctx.fail(interrupted);
      }
      const key = lockKey(workspace, step);
      if (locks.get(key)?.request === ticket.request_id) locks.delete(key);
      // A child only stores a step key. The parent keeps its user input and
      // original result, including the revision of a conflicted creation.
      if (step.state !== "created") window.setTimeout(() => {
        if (edit.read()?.generation === ctx.generation) edit.discard();
      }, 0);
    } finally {
      if (step.state === "unknown") ctx.unknown(unknownWrite);
      done(step.state === "unknown" ? undefined : step);
    }
  });
}

// Only not_found proves absence. In particular a failed effective read must
// never be treated as permission to create a new shadowing declaration.
async function readTarget(workspace: string, step: Step, layer?: ProfileScope) {
  const target = !workspace ? { scope: "global" } as const : layer ? { workspace, scope: layer } : { workspace };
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
  const [physical, winner] = await Promise.all([
    readTarget(workspace, step, step.scope), workspace ? readTarget(workspace, step) : null,
  ]);
  const effective = workspace ? winner : physical?.state === "active" ? physical : null;
  if (!current()) throw { code: "instance_changed" };
  if (physical && physical.scope !== step.scope || effective && effective.state !== "active"
      || [physical, effective].some(row => row && !/^[0-9a-f]{64}$/.test(row.revision))) throw { code: "protocol_error" };
  return { physical, effective };
}

export function roleContent(profile: ProfileV1) {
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


// One confirmation owns one immutable set of writes. A subsequent attempt
// must start from freshly read selections, never replay a failed promise.
export function createPresetBatch(plan: PresetPlan, locks: Locks, progress?: () => void, previous?: Step[]) {
  const { workspace, scope, id, name, template, existing, update } = plan;
  const roles = plan.roles.map(({ selected, draft }) => structuredClone(
    selected && selected !== "new" ? selected : { profile: { ...draft, workflow_preset: template.key }, ref: undefined }));
  const steps: Step[] = roles.map(({ ref, profile }, i) => ({
    kind: "profile", scope: ref?.scope ?? update?.roles[i].ref.scope ?? scope, id: profile.profile_id,
    ...(ref ? { state: "reused", revision: ref.revision } : { state: "unsubmitted" }),
  }));
  const graph: Step = { kind: "workflow", scope, id,
    ...(existing ? { state: "reused", revision: existing.revision } : { state: "unsubmitted" }) };
  const stepsInOrder = [...steps, graph];
  const originals: Step[] = update ? [
    { kind: "workflow", id: update.saved.workflow.workflow_id, scope, revision: update.saved.revision, state: "reused" },
    ...update.roles.map(({ ref }): Step => ({ kind: "profile", id: ref.profile_id, scope: ref.scope, revision: ref.revision, state: "reused" })),
  ] : [];
  async function verifySource(current: () => boolean) {
    for (const [i, step] of originals.entries()) {
      await verifyTarget(workspace, step, current, i ? update!.roles[i - 1].profile : update!.saved.workflow);
    }
  }
  let started = !!previous;
  const result: {
    steps: Step[]; saved?: WorkflowGetResult; report?: WorkflowPreflightResult;
    error?: BridgeError; unresolved?: PendingWrite;
  } = { steps: stepsInOrder };

  function lock(step: Step) {
    result.unresolved = { ...step, workspace };
    locks.set(lockKey(workspace, step), result.unresolved);
  }
  if (previous) {
    result.steps = previous;
    const pending = previous.find(step => step.state === "unknown");
    if (pending) lock(pending);
  }

  function checkUnknown(guard: WriteGuard, done: () => void) {
    const original = result.unresolved;
    if (!original || !guard.current()) return;
    const index = result.steps.findIndex(item => item.request === original.request && item.state === "unknown");
    if (index < 0) return;
    checkPresetStep(template, original, guard, locks, outcome => {
      if (outcome) {
        result.steps[index] = outcome;
        delete result.unresolved;
        delete result.error;
        progress?.();
      }
      done();
    });
  }

  async function create(step: Step, guard: WriteGuard, value: ProfileV1 | WorkflowV1,
    readable: () => boolean) {
    const { ack } = guard;
    const edit = stepEdit(template, workspace, step, ack);
    if (edit.pending() || edit.blocked()) throw { code: "run_unresolved" };
    try {
      await dispatchEdit(edit, { step: template.key }, async ctx => {
        const current = () => ctx.current() && guard.current();
        let ticket: GetCommandReceiptParams | undefined;
        const remember = (id: GetCommandReceiptParams) => {
          ctx.remember(id);
          ticket = id;
          step.request = id.request_id;
          step.state = "unknown";
          progress?.();
        };
        try {
          await verifyTarget(workspace, step, current);
          const write = { ack, current, remember };
          const target = !workspace && step.scope === "global" ? { scope: "global" } as const : { workspace, scope: step.scope };
          const receipt = "profile_id" in value
            ? await profile_save({ ...write, params: { ...target, profile_id: step.id, profile: value, expected_revision: "absent" } })
            : await workflow_save({ ...write, params: { ...target, workflow_id: step.id, workflow: value, expected_revision: "absent" } });
          if (!readable()) throw { code: "run_unresolved" };
          const file = await readBack({ workspace, ...step }, receipt);
          if (!readable()) throw { code: "run_unresolved" };
          if (file === "conflict") {
            step.state = "conflict";
            step.revision = receipt.revision;
            throw { code: step.kind + "_conflict" };
          }
          step.state = "created";
          step.revision = receipt.revision;
          ctx.applied(receipt.revision);
        } catch (error) {
          const failure = error as BridgeError;
          if (step.state === "conflict") ctx.fail(completedConflict);
          else if (refused(ticket, failure)) {
            step.state = ticket && failure.code !== "write_not_submitted" ? "rejected" : "unsubmitted";
            ctx.fail(interrupted);
          } else {
            step.state = "unknown";
            lock(step);
            ctx.unknown(unknownWrite);
          }
          step.code = failure.code;
          throw error;
        } finally {
          progress?.();
        }
      });
    } finally {
      if (!edit.read()?.receipt) edit.discard();
    }
  }

  async function confirm(guard: WriteGuard, mainModel?: string, connected: () => boolean = () => true,
    permissions: PermissionRequest = permissionRequest(presetPermissions(template, roles.map(r => r.profile)))) {
    if (started) return;
    started = true;
    const { ack } = guard;
    const creating = roles.some(item => !item.ref);
    const current = () => guard.current() && (!!existing || supportsMethod(ack, "workflow_save"))
      && (!creating || supportsMethod(ack, "profile_save"));
    try {
      if (!current() || presetIssue(plan, ack)) throw { code: "write_not_submitted" };
      for (const step of [...originals, ...stepsInOrder]) {
        const prior = locks.get(lockKey(workspace, step));
        if (prior) {
          // Global lock keys span projects. A new batch must not take over
          // verification of a write issued from a different project.
          if (ownsResource(prior.workspace, prior.scope, workspace)) result.unresolved = prior;
          throw { code: "run_unresolved" };
        }
        if (pendingTemplate({ workspace, ...step })) throw { code: "run_unresolved" };
      }
      // Fail before any side effect on a known conflict or incompatible model.
      if (update) await verifySource(current);
      if (!existing) await verifyTarget(workspace, graph, current);
      for (const [i, { profile }] of roles.entries()) {
        await verifyTarget(workspace, steps[i], current, profile);
        // For an ordered list Core checks the actual usable candidate. A
        // disabled first entry must not veto a later authorized selection.
        if (!profile.binding.slot && !profile.fallbacks?.length) {
          const evidence = [{ configured: false, listedEffort: false }];
          if (await verifyProfile(profile, { ack, current }, evidence, true)) throw { code: "binding_mismatch" };
        }
      }
      const refs: ProfileRef[] = [];
      for (const [i, { profile, ref }] of roles.entries()) {
        if (ref) {
          refs.push(ref);
          continue;
        }
        const step = steps[i];
        await create(step, { ack, current }, profile, () => connected() && supportsMethod(ack, "profile_get"));
        refs.push({ scope: step.scope, profile_id: step.id, revision: step.revision! });
        await verifyTarget(workspace, step, current, profile);
      }
      const workflow = update ? structuredClone(update.saved.workflow) : presetGraph(template, scope, id, name, refs);
      if (update) {
        workflow.workflow_id = id;
        workflow.display_name = name;
        for (const [i, ref] of refs.entries()) {
          const nodeId = i ? template.path[i - 1] : "coordinator";
          workflow.nodes.find(node => node.node_id === nodeId)!.profile_ref = ref;
        }
        await verifySource(current);
      }
      if (!existing) {
        for (const [i, step] of steps.entries()) await verifyTarget(workspace, step, current, roles[i].profile);
        workflow.workflow_preset = template.key;
        await create(graph, { ack, current }, workflow, () => connected() && supportsMethod(ack, "workflow_get"));
      }
      const saved = await verifyTarget(workspace, graph, current, workflow);
      if (!saved) throw { code: "workflow_conflict" };
      result.saved = saved;
      if (workspace && current() && ack.capabilities.includes("workflows")) {
        const ref = { scope, workflow_id: id, revision: saved.revision };
        const report = await startPreflight(ack, workspace, ref, saved.workflow, mainModel, permissions);
        if (current() && ack.capabilities.includes("workflows")) result.report = report;
      }
    } catch (error) {
      result.error = error as BridgeError;
      progress?.();
    }
  }
  return { result, confirm, checkUnknown };
}
