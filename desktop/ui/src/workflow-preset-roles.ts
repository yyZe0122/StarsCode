import { compareBusinessIds, validBusinessId } from "./business-id";
import { bindingProblem, candidateProblem } from "./profile-bindings";
import type { ProfilePreset } from "./profile-presets";
import { createProfileReader, sameProfile, type ProfileDetail } from "./profiles";
import type { ThreadSession } from "./session";
import type { Negotiated, ProfileScope, ProfileSummary, ProfileV1 } from "./types";
import { nextWorkflowId } from "./workflow-fields";
import { workflowProfilePage } from "./workflow-profile-picker";
import { minimumMode, workflowPresets, type WorkflowPreset } from "./workflow-presets";

export interface PresetRole {
  spec: ProfilePreset;
  matches: ProfileDetail[];
  selected: ProfileDetail | "new" | undefined;
  draft: ProfileV1;
}

export function newProfile(spec: ProfilePreset, profile_id: string): ProfileV1 {
  return {
    schema_version: 1, profile_id, display_name: spec.name, state: "active",
    kind: spec.kind, role: spec.role, initial_prompt: spec.prompt, mode: minimumMode(spec),
    binding: { slot: "default" }, permission_ceiling: [...spec.permissions],
    worktree: "inherit", input_modalities: ["text"], output_modalities: ["text"],
  };
}

export function missingPermissions(spec: ProfilePreset, profile: ProfileV1) {
  return spec.permissions.filter(key => !profile.permission_ceiling.includes(key));
}

// A fixed model can change the candidate, never the role's duty or grants.
// Check the binding separately before reusing the profile.
export function exactPresetRole(spec: ProfilePreset, profile: ProfileV1) {
  return profile.state === "active" && profile.kind === spec.kind && profile.role === spec.role
    && spec.prompts.includes(profile.initial_prompt) && profile.mode === minimumMode(spec)
    && profile.worktree === "inherit" && profile.input_modalities.length === 1 && profile.input_modalities[0] === "text"
    && profile.output_modalities.length === 1 && profile.output_modalities[0] === "text"
    && profile.permission_ceiling.length === spec.permissions.length && !missingPermissions(spec, profile).length;
}

// Existing chains keep the same launch suggestions across a prompt update.
// Only unchanged built-ins get those suggestions. A copy keeps the source language.
export function updatedPrompt(spec: ProfilePreset, profile: ProfileV1) {
  for (const prompts of [spec.previous, spec.earlier]) {
    if (prompts && exactPresetRole({ ...spec, prompts }, profile)) {
      return spec.prompts[prompts.indexOf(profile.initial_prompt)];
    }
  }
}

// A name can locate a customized role, but cannot establish its purpose.
// Only the exact bilingual instructions and minimum grants qualify for
// automatic selection. Never replace the stored prompt when reusing a role.
export function roleMatch(spec: ProfilePreset, profile: ProfileV1, ack: Negotiated, parent?: ProfileV1) {
  const { binding, permission_ceiling: permissions } = profile;
  const matches = (role: ProfilePreset) => [role.prompts, role.previous, role.earlier].some(pair => pair?.includes(profile.initial_prompt));
  const samePrompt = matches(spec) || spec.kind === "star" && workflowPresets.some(item => matches(item.roles[0]));
  const named = spec.names.includes(profile.profile_id) || spec.names.includes(profile.display_name);
  // An explicit execution preset uses general for exploration. The built-in
  // explore role itself remains read-only, and broader grants never auto-match.
  const execution = profile.mode === "agent" && profile.role === "general" && permissions.some(key => key !== "task");
  if (profile.state !== "active" || profile.kind !== spec.kind || profile.role !== spec.role && !(spec.role === "explore" && execution)
      || !samePrompt && (!named || !/\P{White_Space}/u.test(profile.initial_prompt))
      || profile.worktree !== "inherit" || !profile.input_modalities.includes("text") || !profile.output_modalities.includes("text")
      || missingPermissions(spec, profile).length || profile.kind === "planet" && permissions.includes("task")
      || profile.mode !== minimumMode(spec) && !execution && !(profile.kind === "star" && profile.mode === "agent")) return;
  if (binding.slot !== "default") {
    const effective = parent ? { ...profile, permission_ceiling: permissions.filter(p => parent.permission_ceiling.includes(p)) } : profile;
    for (const candidate of [binding, ...(profile.fallbacks ?? [])]) {
      if (!["native", "codex", "claude"].includes(candidate.driver)
          || candidateProblem(candidate) || candidate.driver === "native" && bindingProblem(effective, ack, candidate.driver)) return;
    }
  }
  return binding.slot === "default" && !profile.fallbacks?.length && exactPresetRole(spec, profile) ? "automatic" : "explicit";
}

export async function readPresetRoles(session: ThreadSession, ack: Negotiated, current: () => boolean,
  template: WorkflowPreset, scope: ProfileScope, workspace = session.workspace) {
  const source = createProfileReader(session, current, undefined, workspace);
  const reader = {
    ...source,
    async list(layer?: ProfileScope, after?: string) {
      const page = await source.list(layer, after);
      if (typeof page.truncated !== "boolean" || !Array.isArray(page.profiles)
          || (page.truncated ? !validBusinessId(page.next_after_id) || compareBusinessIds(page.next_after_id, after ?? "") <= 0
            : page.next_after_id !== undefined)
          || page.profiles.some(row => !validBusinessId(row.profile_id) || !/^[0-9a-f]{64}$/.test(row.revision)
            || (layer ? row.scope !== layer : row.state !== "active" || row.shadowed_by))) throw { code: "protocol_error" };
      return page;
    },
  };
  const occupied = new Set<string>();
  const effective = new Map<string, ProfileSummary>();
  const priority = { global: 0, workspace: 1, project: 2 };
  let next: string | undefined;
  do {
    const page = await reader.list(workspace ? undefined : "global", next);
    for (const row of page.profiles) {
      if (row.state === "archived") continue;
      if (!Object.hasOwn(priority, row.scope) || effective.has(row.profile_id)) throw { code: "profile_conflict" };
      effective.set(row.profile_id, row);
      occupied.add(row.profile_id);
    }
    next = page.next_after_id;
  } while (next);

  const matches = template.roles.map(() => [] as ProfileDetail[]);
  do {
    const page = await workflowProfilePage(reader, scope, next);
    for (const id of page.occupied) occupied.add(id);
    for (const row of page.rows) {
      const live = effective.get(row.profile_id);
      if (live && priority[live.scope] > priority[scope]) continue;
      if (!live || !sameProfile(row, live)) throw { code: "profile_conflict" };
      effective.delete(row.profile_id);
      const detail = await reader.get(row, row.scope);
      if (detail.profile.state !== "active") throw { code: "profile_conflict" };
      template.roles.forEach((spec, i) => {
        if (roleMatch(spec, detail.profile, ack)) matches[i].push(detail);
      });
    }
    next = page.next;
  } while (next);

  // Every effective ID at or below the ceiling must have been accounted
  // for. A disappearing winner is a conflict, not a newly missing role.
  for (const row of effective.values()) {
    if (priority[row.scope] <= priority[scope]) throw { code: "profile_conflict" };
  }

  const roles = template.roles.map((spec, i): PresetRole => {
    const choices = matches[i];
    const best = choices.filter(item => roleMatch(spec, item.profile, ack) === "automatic");
    return {
      spec, matches: choices, selected: best.length === 1 ? best[0] : "new",
      draft: newProfile(spec, nextWorkflowId(spec.name, [...occupied])),
    };
  });
  return { occupied, roles };
}
