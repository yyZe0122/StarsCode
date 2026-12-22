import { validBusinessId } from "./business-id";
import type {
  ProfilePermission, WorkflowNodePermission, WorkflowPreflightParams, WorkflowPreflightResult, WorkflowStartParams,
} from "./types";
import { validWorkflowModel } from "./workflow-types";

const digest = (value: unknown) => typeof value === "string" && /^[0-9a-f]{64}$/.test(value);
const intents = ["strict_read_only", "prefer_read_only", "execute"];

export function validWorkflowPermissions(params: WorkflowPreflightParams | WorkflowStartParams, expected?: Set<string>) {
  if ("review_sharing" in params && typeof params.review_sharing !== "boolean") return false;
  if ("share_task_reports" in params && typeof params.share_task_reports !== "boolean") return false;
  if ("accepted_permission_digest" in params && !digest(params.accepted_permission_digest)) return false;
  if (!("permission_intents" in params)) return true;
  const items = params.permission_intents;
  if (!Array.isArray(items) || items.length > 64) return false;
  if ("input" in params && items.length && !params.accepted_permission_digest) return false;
  const seen = new Set<string>();
  for (const item of items) {
    if (!item || Object.keys(item).length !== 2 || !validBusinessId(item.node_id) || !intents.includes(item.intent)
        || seen.has(item.node_id) || expected && !expected.has(item.node_id)) return false;
    seen.add(item.node_id);
  }
  return true;
}

const effects: ProfilePermission[] = ["file_write", "mcp", "shell", "task"];
function ordered(values: ProfilePermission[], allowed: ProfilePermission[]) {
  return Array.isArray(values) && values.every((key, i) => allowed.includes(key) && (!i || values[i - 1] < key));
}

function official(driver: string) { return driver === "codex" || driver === "claude"; }

// Match the exact preflight request and the ordered, non-gate rows. Never
// allow a missing or contradictory delta to suppress the consent step.
export function validPermissionPlan(request: WorkflowPreflightParams, result: WorkflowPreflightResult) {
  const requested = !!request.review_sharing || !!request.share_task_reports || !!request.permission_intents?.length;
  const blocked = result.nodes.some(row => row.state === "blocked");
  if (!("permission_plan" in result)) return !requested || blocked;
  const plan = result.permission_plan;
  if (!requested || blocked || !plan || Object.keys(plan).length !== 5 || !digest(plan.digest) || !digest(plan.share_scope)
      || plan.share_task_reports !== !!request.share_task_reports || !Array.isArray(plan.nodes)) return false;
  const choices = new Map(request.permission_intents?.map(item => [item.node_id, item.intent]));
  let star: WorkflowNodePermission | undefined;
  let expanded = false;
  let officialChild = false;
  let index = 0;
  for (const row of result.nodes) {
    if (row.reason === "human_approval_required") continue;
    const node = plan.nodes[index++];
    if (!node || Object.keys(node).length !== (choices.has(row.node_id) ? 8 : 7) || node.node_id !== row.node_id
        || node.driver !== row.driver || !["native", "codex", "claude"].includes(node.driver) || !validWorkflowModel(node.model)
        || node.intent !== choices.get(node.node_id) || !ordered(node.permissions, effects)
        || !ordered(node.added_permissions, node.permissions) || node.added_permissions.includes("task")
        || (row.state === "allowed") !== node.permissions.includes("task")) return false;
    choices.delete(node.node_id);
    const isOfficial = official(node.driver);
    if (row.state === "allowed") {
      if (star || request.main_model && request.main_model !== node.model) return false;
      star = node;
    } else if (isOfficial) officialChild = true;
    if (node.added_permissions.length) {
      if (!node.intent || node.mode !== "agent" || !isOfficial &&
          !(node === star && node.driver === "native" && node.intent === "execute")) return false;
      expanded = true;
    }
    if (node.mode === "plan") {
      if (node.read_only !== "enforced" || isOfficial || node.permissions.some(p => p !== "task")) return false;
    } else if (node.mode !== "agent" || node.intent === "strict_read_only"
        || isOfficial && !effects.slice(0, 3).every(p => node.permissions.includes(p))
        || (node.intent === "prefer_read_only" ? !isOfficial || node.read_only !== "instruction" : node.read_only !== "none")) return false;
  }
  return !!star && !choices.size && index === plan.nodes.length && expanded === plan.requires_confirmation
    && (star.driver !== "native" || !star.added_permissions.length || officialChild)
    && plan.nodes.every(node => ordered(node.permissions, star!.permissions));
}
