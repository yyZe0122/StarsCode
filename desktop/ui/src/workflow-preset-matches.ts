import { workflow_get, workflows_list, type WriteGuard } from "./bridge";
import { compareBusinessIds, validBusinessId } from "./business-id";
import { createProfileReader, type ProfileDetail } from "./profiles";
import type { ThreadSession } from "./session";
import type { ProfileRef, ProfileScope, WorkflowGetResult, WorkflowV1 } from "./types";
import { initialReworks } from "./workflow-edges";
import { nextWorkflowId } from "./workflow-fields";
import { roleMatch, updatedPrompt } from "./workflow-preset-roles";
import { presetGraph, workflowPresets, type WorkflowPreset } from "./workflow-presets";

// Mirror Core's canonical graph. Retain every declaration, including optional
// models, layout, budgets and port types. Origin is descriptive only.
function canonical(graph: WorkflowV1) {
  const copy = structuredClone(graph);
  delete copy.workflow_preset;
  copy.nodes.sort((a, b) => compareBusinessIds(a.node_id, b.node_id));
  for (const node of copy.nodes) {
    if (node.kind !== "star" && node.required === undefined) node.required = true;
    if (node.kind === "planet" && node.max_retries === undefined) node.max_retries = copy.limits.default_node_retries;
    for (const key of ["inputs", "outputs"] as const) {
      if (node[key]?.length === 0) delete node[key];
      else node[key]?.sort((a, b) => compareBusinessIds(a.port_id, b.port_id));
    }
  }
  copy.edges.sort((a, b) => compareBusinessIds(a.edge_id, b.edge_id));
  copy.terminal_ids.sort(compareBusinessIds);
  return JSON.stringify(copy, (_, value) => value && typeof value === "object" && !Array.isArray(value)
    ? Object.fromEntries(Object.keys(value).sort().map(k => [k, value[k]])) : value);
}

export function sameGraph(a: WorkflowV1, b: WorkflowV1) {
  return canonical(a) === canonical(b);
}

const priority = { global: 0, workspace: 1, project: 2 };
export interface PresetMatch {
  saved: WorkflowGetResult;
  roles: ProfileDetail[];
  automatic: boolean;
}
export interface SavedPreset {
  template: WorkflowPreset;
  saved: WorkflowGetResult;
  roles: ProfileDetail[];
  exact: boolean;
}

export function hasPromptUpdate({ template, roles }: SavedPreset) {
  return roles.some(({ profile }, i) => updatedPrompt(template.roles[i], profile));
}
export interface PresetUpgrade {
  saved: WorkflowGetResult;
  workflow: WorkflowV1;
}

function presetShape(template: WorkflowPreset, { workflow, scope }: WorkflowGetResult) {
  const ids = ["coordinator", ...template.path];
  if (workflow.nodes.length !== ids.length) return;
  const refs: ProfileRef[] = [];
  for (const id of ids.slice(0, template.roles.length)) {
    const ref = workflow.nodes.find(node => node.node_id === id)?.profile_ref;
    if (!ref) return;
    if (!validBusinessId(ref.profile_id) || !/^[0-9a-f]{64}$/.test(ref.revision)
        || Object.keys(ref).length !== 3 || !Object.hasOwn(priority, ref.scope) || priority[ref.scope] > priority[scope]) throw { code: "profile_conflict" };
    refs.push(ref);
  }
  const expected = presetGraph(template, scope, workflow.workflow_id, workflow.display_name, refs);
  return { refs, expected };
}

// For a single effective graph, read just the referenced versions. A label
// or source tag never identifies a preset. Callers check each role's content
// separately before suggesting any changes to its original permissions.
export async function matchSavedPreset(session: ThreadSession, guard: WriteGuard, saved: WorkflowGetResult, workspace: string): Promise<SavedPreset | undefined> {
  if (saved.diagnostic || saved.workflow.state !== "active" || !guard.ack.capabilities.includes("profiles")) return;
  for (const template of workflowPresets) {
    const shape = presetShape(template, saved);
    if (!shape) continue;
    const exact = sameGraph(saved.workflow, shape.expected);
    if (!exact && !sameRoute(saved.workflow, shape.expected)) continue;
    const reader = createProfileReader(session, guard.current, undefined, workspace);
    const roles = await Promise.all(shape.refs.map(ref => reader.get(ref, workspace ? undefined : "global")));
    if (roles.some(({ profile }, i) => profile.state !== "active" || profile.kind !== template.roles[i].kind)) throw { code: "profile_conflict" };
    return { template, saved, roles, exact };
  }
}

// A title or origin tag alone cannot authorize replacing a user's graph.
// Compare the route separately from the stricter automatic-reuse check.
function sameRoute(workflow: WorkflowV1, expected: WorkflowV1) {
  const shape = structuredClone(workflow);
  shape.limits = expected.limits;
  for (const node of shape.nodes) {
    delete node.layout;
    delete node.model;
    delete node.max_retries;
  }
  for (const edge of shape.edges) if (edge.kind === "rework") edge.max_reworks = initialReworks(expected);
  return sameGraph(shape, expected);
}

function recommendedBudget(saved: WorkflowGetResult, expected: WorkflowV1): PresetUpgrade | undefined {
  const old = saved.workflow.limits;
  if (old.default_node_retries !== 0 && old.max_total_attempts !== 64 && old.max_reworks_per_edge !== 1) return;
  const workflow = structuredClone(saved.workflow);
  if (old.default_node_retries === 0) {
    workflow.limits.default_node_retries = expected.limits.default_node_retries;
    // Core materializes inherited defaults on each planet when saving.
    for (const node of workflow.nodes) {
      if (node.kind === "planet" && node.max_retries === 0) node.max_retries = expected.limits.default_node_retries;
    }
  }
  if (old.max_total_attempts === 64) workflow.limits.max_total_attempts = expected.limits.max_total_attempts;
  if (old.max_reworks_per_edge === 1 && expected.limits.max_reworks_per_edge) {
    workflow.limits.max_reworks_per_edge = expected.limits.max_reworks_per_edge;
    for (const edge of workflow.edges) {
      if (edge.kind === "rework" && edge.max_reworks === 1) edge.max_reworks = initialReworks(expected);
    }
  }
  if (!sameGraph(workflow, saved.workflow)) return { saved, workflow };
}

async function* workflowRows(workspace: string, current: () => boolean, scope?: ProfileScope) {
  let after_id: string | undefined;
  do {
    if (!current()) throw { code: "instance_changed" };
    const target = workspace ? { workspace, ...(scope && { scope }) } : { scope: "global" } as const;
    const page = await workflows_list({ params: { ...target, ...(after_id && { after_id }) } });
    if (!current()) throw { code: "instance_changed" };
    if (typeof page.truncated !== "boolean" || !Array.isArray(page.workflows)
        || (page.truncated ? !validBusinessId(page.next_after_id) || compareBusinessIds(page.next_after_id, after_id ?? "") <= 0
          : page.next_after_id !== undefined)) throw { code: "protocol_error" };
    for (const row of page.workflows) {
      if (!workspace && !scope && row.state === "archived") continue;
      if (!validBusinessId(row.workflow_id) || !/^[0-9a-f]{64}$/.test(row.revision) || !Object.hasOwn(priority, row.scope)
          || (scope ? scope !== row.scope : row.state !== "active" || row.shadowed_by)) throw { code: "workflow_conflict" };
      yield row;
    }
    after_id = page.next_after_id;
  } while (after_id);
}

export async function findPresetGraphs(session: ThreadSession, { ack, current }: WriteGuard, template: WorkflowPreset, workspace = session.workspace) {
  const reader = createProfileReader(session, current, undefined, workspace);
  const matches: PresetMatch[] = [];
  const upgrades: PresetUpgrade[] = [];
  const updates: SavedPreset[] = [];
  const ids = new Set<string>();
  for await (const row of workflowRows(workspace, current)) {
    const { workflow_id, scope, revision } = row;
    if (!current() || ids.has(workflow_id)) throw { code: "workflow_conflict" };
    ids.add(workflow_id);
    const saved = await workflow_get({ params: workspace ? { workspace, workflow_id } : { scope: "global", workflow_id } });
    if (!current()) throw { code: "instance_changed" };
    if (saved.scope !== scope || saved.revision !== revision || saved.workflow.workflow_id !== workflow_id
        || saved.workflow.state !== "active") throw { code: "workflow_conflict" };
    const shape = presetShape(template, saved);
    if (!shape) continue;
    const { refs, expected } = shape;
    const exact = sameGraph(saved.workflow, expected);
    if (!exact) {
      if (row.diagnostic || saved.diagnostic || !sameRoute(saved.workflow, expected)) continue;
      const upgrade = recommendedBudget(saved, expected);
      if (upgrade) upgrades.push(upgrade);
    }
    if (row.diagnostic || saved.diagnostic) throw { code: "workflow_conflict" };
    const roles: ProfileDetail[] = [];
    for (const ref of refs) roles.push(await reader.get(ref, workspace ? undefined : "global"));
    const match = { saved, roles, template, exact };
    if (hasPromptUpdate(match)) updates.push(match);
    if (!exact) continue;
    const kinds = roles.map(({ profile }, i) => roleMatch(template.roles[i], profile, ack, i ? roles[0].profile : undefined));
    if (kinds.every(Boolean)) matches.push({ saved, roles, automatic: kinds.every(kind => kind === "automatic") });
  }
  return { ids, matches, upgrades, updates };
}

// Archived physical entries are absent from the effective list, but still
// occupy their IDs. Only scan this layer when creating a new workflow.
export async function availableWorkflow(workspace: string, scope: ProfileScope, current: () => boolean, ids: Set<string> | undefined, name: string) {
  if (!ids) {
    ids = new Set();
    for await (const row of workflowRows(workspace, current)) ids.add(row.workflow_id);
  }
  const occupied = new Set(ids);
  for await (const row of workflowRows(workspace, current, scope)) {
    if (row.state === "active" && !ids.has(row.workflow_id)) throw { code: "workflow_conflict" };
    occupied.add(row.workflow_id);
  }
  return { id: nextWorkflowId(name, [...occupied]), occupied };
}
