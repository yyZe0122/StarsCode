import { openEdit } from "./edit-queue";
import { t } from "./i18n";
import type { Mode, ProfileRef, ProfileScope, ProfileV1 } from "./types";
import type { PresetPlan, Step } from "./workflow-preset-batch";
import type { Task } from "./workflow-preset-editor";
import { newProfile } from "./workflow-preset-roles";
import type { WorkflowPreset } from "./workflow-presets";
import { launchInput } from "./workflow-start";

interface PresetInput {
  id: string;
  name: string;
  task: ReturnType<typeof launchInput>;
  roles: {
    selected?: ProfileRef | "new";
    draft: Pick<ProfileV1, "profile_id" | "permission_ceiling" | "role" | "mode">;
  }[];
  steps: Step[];
}

export function presetInput(plan: PresetPlan, task: Task, steps: Step[] = []): PresetInput {
  const roles = plan.roles.map(({ selected, draft }) => {
    const { profile_id, permission_ceiling, role, mode } = draft;
    const item: PresetInput["roles"][number] = { draft: { profile_id, permission_ceiling, role, mode } };
    if (selected === "new") item.selected = "new";
    else if (selected) {
      const { profile_id, scope, revision } = selected.ref;
      item.selected = { profile_id, scope, revision };
    }
    return item;
  });
  return { id: plan.id, name: plan.name, task: launchInput(task), roles,
    steps: steps.map(({ kind, scope, id, state, request, revision }) => ({
      kind, scope, id, state, ...(request && { request }), ...(revision && { revision }),
    })) };
}

export function presetEdit(template: WorkflowPreset, workspace: string, scope: ProfileScope, mode?: Mode) {
  const edit = openEdit<PresetInput>({ workspace, scope, kind: "workflow-preset", id: template.key,
    persistent: mode === "persistent",
    location: [t("群星预设", "Stars preset"), workspace, scope, template.name].filter(Boolean).join(" · ") }, "absent");
  function restore() {
    const raw = edit.read()?.raw;
    if (!raw || !Array.isArray(raw.roles) || raw.roles.length !== template.roles.length || !Array.isArray(raw.steps)) return;
    // Rebuild built-in fields from this version. Only the original reference
    // can reselect an existing role, after another catalog read.
    const roles = template.roles.map((spec, i) => {
      const { selected, draft: fields } = raw.roles[i];
      const draft = { ...newProfile(spec, fields.profile_id), ...fields };
      return { spec, draft, matches: [], selected: selected && selected !== "new" ? { profile: draft, ref: selected } : selected };
    });
    const plan: PresetPlan = { template, workspace, scope, roles, id: raw.id, name: raw.name, occupied: new Set() };
    return { plan, task: { ...launchInput(raw.task), edit: 0 }, steps: raw.steps };
  }
  return { edit, restore };
}
